package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledgerexport"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// Export reads a valid saved evidence chapter while the live Core retains its
// real resident Secret and unchanged projection. No fabricated producer state
// is fed to agents replay, and no check or provider is launched.
func exportEvidenceStore(t *testing.T, colony uuid.UUID, events string) (*ledgerstore.Store, string, string) {
	t.Helper()
	reader, err := ledger.OpenReader(filepath.Join("..", "..", "..", "contract", "ledger", "testdata", "f2", "20", "log"), ledger.ReadOptions{Colony: uuid.MustParse("019a1700-0000-7000-8000-000000000001"), Through: 106, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	var records []ledger.Record
	for {
		commit, e := reader.Next()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		records = append(records, commit.Records...)
	}
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	finish, err := ledger.DecodeValidationAttemptFinished(records[73].Payload)
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{"events": events, "stderr": "not-chosen-stderr\n", "stdout": "chosen-safe-output\n"}
	bodies := map[ledger.Digest]string{}
	finish.Artifacts = nil
	records[73].BodyRefs = nil
	var safe string
	for _, kind := range []string{"events", "stderr", "stdout"} {
		text := texts[kind]
		digest := ledger.Digest(sha256.Sum256([]byte(text)))
		if kind == "stdout" {
			safe = digest.String()
		}
		bodies[digest] = text
		finish.Artifacts = append(finish.Artifacts, ledger.ValidationArtifact{Kind: kind, SHA256: digest, Bytes: int64(len(text)), Complete: true})
		records[73].BodyRefs = append(records[73].BodyRefs, digest)
	}
	slices.SortFunc(records[73].BodyRefs, func(a, b ledger.Digest) int { return strings.Compare(a.String(), b.String()) })
	records[73].Payload, err = finish.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for i, record := range records {
		if record.Type == ledger.TypeWorkspaceRegistered {
			p, err := ledger.DecodeWorkspaceRegistered(record.Payload)
			if err != nil {
				t.Fatal(err)
			}
			p.CommonDir = "C:/export-private-local-path/.git"
			records[i].Payload, err = p.Encode()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	root := filepath.Join(t.TempDir(), "evidence")
	store, err := ledgerstore.CreateWithID(root, ledger.Defined(), colony)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	chain := ledger.Genesis()
	for start := 0; start < len(records); {
		end := start + records[start].CommitCount
		drafts := make([]ledger.Draft, end-start)
		for i, r := range records[start:end] {
			drafts[i] = r.Draft
		}
		encoded, next, err := ledger.EncodeCommit(chain, ledger.CommitHeader{ColonyID: colony, CommitID: records[start].CommitID, EventTimeNS: records[start].EventTimeNS}, drafts)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, encoded...)
		chain = next
		start = end
	}
	if err = os.WriteFile(filepath.Join(root, "log", ledger.SegmentName(1)), raw, 0600); err != nil {
		t.Fatal(err)
	}
	store, _, err = ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, text := range bodies {
		if _, _, err = store.PublishBody(context.Background(), strings.NewReader(text)); err != nil {
			t.Fatal(err)
		}
	}
	return store, root, safe
}

func TestExportRealOwnerTerminalPrivacyAndExclusivity(t *testing.T) {
	ctx := context.Background()
	root, settings, _ := compositionFixture(t)
	h, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	if failure = h.Start(ctx, Configuration{Load: func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return settings, false, nil
	}}); failure != nil {
		t.Fatal(failure)
	}
	resident := inspectionClient(t, h, root)
	sessions, err := resident.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	view := resident.Open(sessions.Rows)
	snapshot, err := view.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	live := h.composition.Store
	liveBefore := inspectionTree(t, root)
	height := live.Durable()
	const fakeKey = "synthetic-host-test-only"
	event := func(output string) string {
		raw, _ := json.Marshal(map[string]string{"Action": "output", "Output": output})
		return string(raw) + "\n"
	}
	// Place half the key before raw body offset 16,384 and half after it.
	eventPrefix := strings.Index(event(fakeKey), fakeKey)
	for _, tc := range []struct{ name, text string }{
		{"chunk_boundary", event(strings.Repeat("x", ledgerexport.MaxBodyChunk-eventPrefix-len(fakeKey)/2) + fakeKey)},
		{"json_escape", "{\"Action\":\"output\",\"Output\":\"synthetic-host-test-\\u006fnly\"}\n"},
		{"split_events", event("synthetic-host-") + event("test-only")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, evidenceRoot, safeDigest := exportEvidenceStore(t, live.Colony(), tc.text)
			h.mu.Lock()
			h.composition.Store = store
			h.mu.Unlock()
			t.Cleanup(func() { h.mu.Lock(); h.composition.Store = live; h.mu.Unlock() })
			before := inspectionTree(t, evidenceRoot)
			client := inspectionClient(t, h, root)
			outdir := t.TempDir()
			ordinary := filepath.Join(outdir, "ordinary.jsonl")
			diagnostic := filepath.Join(outdir, "diagnostic.jsonl")
			chosen := []launcher.ExportBodySelector{{SourceSequence: 74, Artifact: "events"}, {SourceSequence: 74, Artifact: "stdout"}}
			landing := uuid.MustParse("019a2000-0000-7000-8000-000000000066")
			command := func(selector map[string]any, path string, diagnostic bool) string {
				raw, err := json.Marshal(map[string]any{"selector": selector, "out": path, "diagnostic": diagnostic, "bodies": chosen})
				if err != nil {
					t.Fatal(err)
				}
				return "/export " + string(raw) + "\n"
			}
			at := int64(1793000824000000000)
			input := "/diagnostic on\n" + command(map[string]any{"kind": "agent", "agent_id": "0199c000-0000-7000-8000-0000000000a1", "from": time.Unix(0, at).UTC().Format(time.RFC3339Nano), "until": time.Unix(0, at+1).UTC().Format(time.RFC3339Nano)}, ordinary, false) + command(map[string]any{"kind": "landing", "id": landing}, diagnostic, true) + command(map[string]any{"kind": "landing", "id": landing}, diagnostic, true)
			var output bytes.Buffer
			err = terminal.Run(ctx, terminal.Config{Format: terminal.Log, ColonyRoot: root, Connection: terminal.Connection{Inspector: client, HostID: client.Welcome.HostID, Done: client.Done(), Err: client.Err}, Input: strings.NewReader(input), Output: &output})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output.String(), "export_exists") || strings.Contains(output.String(), fakeKey) {
				t.Fatalf("terminal export: %s", output.String())
			}
			for _, path := range []string{ordinary, diagnostic} {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				decoder := ledgerexport.NewDecoder(bytes.NewReader(raw))
				var selected, support, all []uint64
				var decoded []byte
				var records uint64
				var footer *ledgerexport.Footer
				statuses := map[string]string{}
				var sealedDescriptors int
				for {
					line, e := decoder.Next()
					if e == io.EOF {
						break
					}
					if e != nil {
						t.Fatal(e)
					}
					if r := line.Record; r != nil {
						records++
						all = append(all, r.Sequence)
						if r.Role == "selected" {
							selected = append(selected, r.Sequence)
						} else {
							support = append(support, r.Sequence)
							if r.SupportForSequence == 0 {
								t.Fatal("unlabelled support")
							}
						}
					}
					if b := line.Body; b != nil {
						if b.SourceSequence == 74 {
							sealedDescriptors++
						}
						statuses[b.SourceSHA256] = b.Status
						if b.Status == "included" && (b.SourceSequence != 74 || b.SourceSHA256 != safeDigest) {
							t.Fatalf("unchosen body included: %+v", b)
						}
					}
					if line.Chunk != nil {
						decoded = append(decoded, line.Chunk.Data...)
					}
					if line.Footer != nil {
						footer = line.Footer
					}
				}
				if footer.Records != records || !slices.Contains(all, uint64(73)) || !slices.Contains(all, uint64(76)) {
					t.Fatal("footer counts or commit companions")
				}
				if bytes.Contains(raw, []byte(fakeKey)) || bytes.Contains(decoded, []byte(fakeKey)) {
					t.Fatal("real resident Secret escaped")
				}
				eventsDigest := ledger.Digest(sha256.Sum256([]byte(tc.text))).String()
				if path == ordinary {
					if !reflect.DeepEqual(selected, []uint64{73, 74, 75, 76}) || !slices.Contains(support, uint64(63)) {
						t.Fatalf("agent/time source order: %v", selected)
					}
					if bytes.Contains(raw, []byte("export-private-local-path")) || len(decoded) != 0 || footer.BodiesIncluded != 0 || footer.BodiesWithheld != 0 || sealedDescriptors != 0 {
						t.Fatal("ordinary export inherited diagnostic detail")
					}
					stderrDigest := ledger.Digest(sha256.Sum256([]byte("not-chosen-stderr\n"))).String()
					for _, digest := range []string{eventsDigest, safeDigest, stderrDigest} {
						if bytes.Contains(raw, []byte(digest)) {
							t.Fatal("ordinary sealed export disclosed an artifact digest")
						}
					}
				} else {
					if !reflect.DeepEqual(selected, []uint64{54, 56, 57, 63, 64, 68, 71, 74, 75, 78, 81}) {
						t.Fatalf("landing source order: %v", selected)
					}
					if !bytes.Contains(raw, []byte("export-private-local-path")) || string(decoded) != "chosen-safe-output\n" || statuses[eventsDigest] != "content_withheld" || footer.BodiesIncluded != 1 || footer.BodiesWithheld != 2 {
						t.Fatalf("diagnostic selection/veto: statuses=%v footer=%+v", statuses, footer)
					}
					page, err := client.Export(ctx, launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "landing", ID: landing}, Bodies: chosen, Diagnostic: true}, nil)
					if err != nil {
						t.Fatal(err)
					}
					var expected bytes.Buffer
					for {
						if page.Export != nil {
							expected.Write(page.Export.Data)
						}
						if !page.Next {
							break
						}
						page, err = client.InspectionNext(ctx, page.QueryID, nil)
						if err != nil {
							t.Fatal(err)
						}
					}
					if !bytes.Equal(raw, expected.Bytes()) {
						t.Fatal("existing destination was changed")
					}
				}
			}
			if store.Durable() != 106 || !reflect.DeepEqual(before, inspectionTree(t, evidenceRoot)) {
				t.Fatal("export changed saved evidence")
			}
		})
	}
	if live.Durable() != height || !reflect.DeepEqual(liveBefore, inspectionTree(t, root)) {
		t.Fatal("export changed live colony storage")
	}
	after, err := view.Snapshot(ctx)
	if err != nil || !reflect.DeepEqual(snapshot, after) {
		t.Fatal("export changed live context projection", err)
	}
}

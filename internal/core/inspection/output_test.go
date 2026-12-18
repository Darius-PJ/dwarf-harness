package inspection

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

type inspectionBodies struct {
	*ledgerstore.Store
	bodies string
}

func outputFixture(t *testing.T, chapter string, height, sequence uint64, events string, kinds ...string) (inspectionBodies, ledger.Digest) {
	t.Helper()
	records := chapterRecords(t, savedChapter(t, chapter, height))
	draft := records[sequence-1].Draft
	artifacts := []ledger.ValidationArtifact{}
	bodies := map[ledger.Digest][]byte{}
	var first ledger.Digest
	for _, entry := range []struct{ kind, text string }{{"events", events}, {"stderr", "stderr-last\n"}, {"stdout", "stdout-only\n"}} {
		if len(kinds) != 0 && !slices.Contains(kinds, entry.kind) {
			continue
		}
		digest := ledger.Digest(sha256.Sum256([]byte(entry.text)))
		if entry.kind == "events" {
			first = digest
		}
		bodies[digest] = []byte(entry.text)
		artifacts = append(artifacts, ledger.ValidationArtifact{Kind: entry.kind, SHA256: digest, Bytes: int64(len(entry.text)), Complete: true})
	}
	var err error
	if draft.Type == ledger.TypeValidationAttemptFinished {
		finish, e := ledger.DecodeValidationAttemptFinished(draft.Payload)
		if e != nil {
			t.Fatal(e)
		}
		finish.Artifacts = artifacts
		draft.Payload, err = finish.Encode()
	} else {
		finish, e := ledger.DecodeValidationMidTurnCheckFinished(draft.Payload)
		if e != nil {
			t.Fatal(e)
		}
		finish.Attempt.Artifacts = artifacts
		draft.Payload, err = finish.Encode()
	}
	if err != nil {
		t.Fatal(err)
	}
	draft.BodyRefs = nil
	for _, a := range artifacts {
		draft.BodyRefs = append(draft.BodyRefs, a.SHA256)
	}
	slices.SortFunc(draft.BodyRefs, func(a, b ledger.Digest) int { return strings.Compare(a.String(), b.String()) })
	records[sequence-1].Draft = draft
	drafts := make([]ledger.Draft, len(records))
	for i, r := range records {
		drafts[i] = r.Draft
	}
	root := filepath.Join(t.TempDir(), "colony")
	colony := uuid.NewV7()
	store, err := ledgerstore.CreateWithID(root, ledger.Defined(), colony)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "log")
	var raw []byte
	chain := ledger.Genesis()
	for start := 0; start < len(records); {
		end := start + records[start].CommitCount
		encoded, next, e := ledger.EncodeCommit(chain, ledger.CommitHeader{ColonyID: colony, CommitID: uuid.NewV7(), EventTimeNS: records[start].EventTimeNS}, drafts[start:end])
		if e != nil {
			t.Fatal(e)
		}
		raw = append(raw, encoded...)
		chain = next
		start = end
	}
	if err = os.WriteFile(filepath.Join(dir, ledger.SegmentName(1)), raw, 0600); err != nil {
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
	for _, body := range bodies {
		if _, _, err = store.PublishBody(context.Background(), strings.NewReader(string(body))); err != nil {
			t.Fatal(err)
		}
	}
	if store.Durable() != chain.Seq {
		t.Fatal("fixture height changed")
	}
	return inspectionBodies{store, filepath.Join(root, "bodies")}, first
}
func outputRows(t *testing.T, store BodyStore, selection launcher.InspectOutput, diagnostic bool, veto Veto) []launcher.TimelineRow {
	t.Helper()
	q, err := NewOutput(store, selection, diagnostic, veto)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var rows []launcher.TimelineRow
	for {
		page, err := q.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, page.Rows...)
		if !page.Next {
			return rows
		}
	}
}
func TestOutputRetainedPagesAndBodyStates(t *testing.T) {
	t.Parallel()
	events := "{\"Action\":\"output\",\"Package\":\"example\",\"Output\":\"package-first\\n\"}\n"
	store, digest := outputFixture(t, "f4/152", 378, 143, events)
	selection := launcher.InspectOutput{Sequence: 143, Artifact: "diagnostic"}
	ordinary := outputRows(t, store, selection, false, cleanVeto)
	if ordinary[0].Text != "" || ordinary[0].Output.Availability != "withheld_local_content" {
		t.Fatalf("ordinary output leaked: %+v", ordinary)
	}
	rows := outputRows(t, store, selection, true, cleanVeto)
	var text string
	for _, row := range rows {
		text += row.Text
		if row.Purpose != "mid_turn" {
			t.Fatalf("lost midturn provenance: %+v", row)
		}
	}
	if text != "package-first\nstderr-last\n" {
		t.Fatalf("reducer order: %q", text)
	}
	selection.Artifact = "events"
	for _, condition := range []string{"artifact_corrupt", "artifact_missing"} {
		switch condition {
		case "artifact_corrupt":
			if err := os.WriteFile(filepath.Join(store.bodies, digest.String()[:2], digest.String()), []byte("wrong"), 0600); err != nil {
				t.Fatal(err)
			}
		case "artifact_missing":
			if err := os.Remove(filepath.Join(store.bodies, digest.String()[:2], digest.String())); err != nil {
				t.Fatal(err)
			}
		}
		got := outputRows(t, store, selection, true, cleanVeto)
		if got[0].Output.Availability != condition || got[0].Text != "" {
			t.Fatalf("%s: %+v", condition, got)
		}
	}
}
func TestOutputCollectedBodyIsNotCorruption(t *testing.T) {
	t.Parallel()
	if got := bodyFailure(&ledgerstore.BodyUnavailableError{Seq: 42}); got != "artifact_unavailable" {
		t.Fatalf("collected body reported %s", got)
	}
}
func TestOutputSealedSelectorCannotBypassMode(t *testing.T) {
	t.Parallel()
	store, _ := outputFixture(t, "f2/20", 106, 74, "{\"Action\":\"output\",\"Output\":\"sealed-text\\n\"}\n", "events", "stderr")
	selection := launcher.InspectOutput{Sequence: 74, Artifact: "events"}
	ordinary := outputRows(t, store, selection, false, cleanVeto)
	if ordinary[0].Output.Availability != "sealed" || ordinary[0].Text != "" {
		t.Fatalf("hand selector bypassed seal: %+v", ordinary)
	}
	audit := outputRows(t, store, selection, true, cleanVeto)
	if audit[0].Text != "sealed-text\n" {
		t.Fatalf("explicit audit unavailable: %+v", audit)
	}
	t.Run("unrecorded_stdout", func(t *testing.T) {
		t.Parallel()
		selection := launcher.InspectOutput{Sequence: 74, Artifact: "stdout"}
		row := outputRows(t, store, selection, false, cleanVeto)[0]
		if row.Status != "sealed" || row.Visibility != "sealed" || row.Reason != "" || row.CheckName != "" || row.TestName != "" || row.AttemptID != (uuid.UUID{}) || row.Text != "" || row.Output.Availability != "sealed" || row.Output.SHA256 != "" || row.Output.Bytes != 0 {
			t.Fatalf("unrecorded kind bypassed seal: %+v", row)
		}
		records := chapterRecords(t, savedStore{store.Colony(), store.LogDir(), store.Durable()})
		finish, err := ledger.DecodeValidationAttemptFinished(records[73].Payload)
		if err != nil {
			t.Fatal(err)
		}
		audit := outputRows(t, store, selection, true, cleanVeto)[0]
		if audit.Output.Availability != "not_recorded" || audit.Status != finish.Outcome || audit.Reason != finish.Reason || audit.AttemptID != finish.AttemptID {
			t.Fatalf("explicit audit changed: %+v", audit)
		}
	})
}

package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func (f *turnFixture) files(t *testing.T, prefix string) (workspace.Scratch, uuid.UUID) {
	t.Helper()
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	ws, registered := privateWorkspace(t, f.serviceFixture)
	f.workspace = ws
	t.Cleanup(func() { _ = f.service.Close() })
	scratch, err := ws.Scratch(context.Background(), f.origin.ContextID, registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	grant := uuid.NewV7()
	capacity := paidPhysicalCapacity()
	capacity.MaxOperationBytes = 4 << 20
	_, err = f.service.IssueGrant(context.Background(), bindingOf(f.origin), GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(f.service.p.authority), Spec: GrantSpec{GrantID: grant, Grantee: bindingOf(f.origin), Operations: []string{"file.read", "file.search", "file.write", "file.edit"}, Resources: []ledger.Resource{{Kind: "workspace", Binding: ledger.Binding(bindingOf(f.origin)), WorkspaceID: registered.ID, PathPrefix: prefix}}, DataClass: "workspace", Recipients: []Binding{bindingOf(f.origin)}, Limits: capacity, Lifetime: "until_revoked"}})
	if err != nil {
		t.Fatal(err)
	}
	return scratch, grant
}
func (f *turnFixture) toolResults(t *testing.T, events []session.Event) []loopToolEnvelope {
	t.Helper()
	var results []loopToolEnvelope
	for _, event := range events {
		result, ok := event.Data.(ledger.RuntimeToolResult)
		if !ok {
			continue
		}
		raw, err := f.service.readLoopObject(context.Background(), f.origin, result.ResultObject)
		if err != nil {
			t.Fatal(err)
		}
		var value loopToolEnvelope
		if json.Unmarshal(raw, &value) != nil {
			t.Fatal("invalid tool result object")
		}
		results = append(results, value)
	}
	return results
}

// taskFileWorkspace registers committed inputs, without creating any scratch.
func taskFileWorkspace(t *testing.T, f *turnFixture) workspace.Workspace {
	t.Helper()
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	repo := testRoot(t)
	writeTestFile(t, filepath.Join(repo, "seed.txt"), []byte("canonical first-use sentinel\n"))
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "core.autocrlf", "false"},
		{"add", "seed.txt"},
		{"-c", "user.name=Scratch Test", "-c", "user.email=scratch@example.invalid", "-c", "commit.gpgsign=false", "commit", "-m", "seed"},
		{"checkout", "--detach"},
	} {
		taskFileGit(t, repo, args...)
	}
	proposal, err := workspace.Inspect(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	f.workspace, _, err = workspace.Open(context.Background(), f.store, f.root, workspace.Config{Capacity: &workspace.CapacityProfile{MaxFiles: 100, MaxBytes: 1 << 20, BytesInFlight: 2 << 20, CheckpointsPerPair: 4, GenerationWindow: 4}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.workspace.Close() })
	t.Cleanup(func() { _ = f.service.Close() })
	registered, err := f.workspace.Register(context.Background(), proposal)
	if err != nil {
		t.Fatal(err)
	}
	return registered
}

func taskFileGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v: %v %s", args, err, out)
	}
	return string(out)
}

func taskFileGrant(t *testing.T, f *turnFixture, registered workspace.Workspace, grantee, target Binding, prefix string) uuid.UUID {
	t.Helper()
	grant := uuid.NewV7()
	capacity := paidPhysicalCapacity()
	capacity.MaxOperationBytes = 4 << 20
	if _, err := f.service.IssueGrant(context.Background(), bindingOf(f.origin), GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(f.service.p.authority), Spec: GrantSpec{GrantID: grant, Grantee: grantee, Operations: []string{"file.edit", "file.read", "file.search", "file.write"}, Resources: []ledger.Resource{{Kind: "workspace", WorkspaceID: registered.ID, Binding: ledger.Binding(target), PathPrefix: prefix}}, DataClass: "workspace", Recipients: []Binding{grantee}, Limits: capacity, Lifetime: "until_revoked"}}); err != nil {
		t.Fatal(err)
	}
	return grant
}

func taskScratchRecords(t *testing.T, f *turnFixture) []ledger.ScratchCreated {
	t.Helper()
	var created []ledger.ScratchCreated
	if err := f.service.scan(context.Background(), 0, f.store.Durable(), func(c ledger.Commit) error {
		for _, record := range c.Records {
			if record.Type == ledger.TypeScratchCreated {
				created = append(created, scopedDecode(t, ledger.DecodeScratchCreated, record.Payload))
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return created
}

func assertNoTaskScratch(t *testing.T, f *turnFixture, registered workspace.Workspace) {
	t.Helper()
	if created := taskScratchRecords(t, f); len(created) != 0 {
		t.Fatalf("refused first use recorded scratch: %+v", created)
	}
	dirs, err := os.ReadDir(filepath.Join(f.root, "scratch"))
	if err != nil || len(dirs) != 0 {
		t.Fatalf("refused first use left directories: %v %v", dirs, err)
	}
	refs := taskFileGit(t, filepath.Dir(registered.CommonDir), "for-each-ref", "--format=%(refname)", "refs/heads/dwarf-harness/", "refs/dwarf-harness/anchors/")
	if strings.TrimSpace(refs) != "" {
		t.Fatalf("refused first use left branches or anchors: %s", refs)
	}
}

func taskFileResults(t *testing.T, f *turnFixture, binding Binding, events []session.Event) []loopToolEnvelope {
	t.Helper()
	local, paid := *f, *f.paidFixture
	paid.origin.ContextID = binding.ContextID
	local.paidFixture = &paid
	return local.toolResults(t, events)
}

func TestTurnLoopTaskScratchFirstUse(t *testing.T) {
	t.Parallel()
	var calls []struct{ ID, Name, Arguments string }
	var posts atomic.Int64
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		if posts.Add(1)%2 == 1 {
			_, _ = io.WriteString(w, turnAnthropic(model, calls, ""))
		} else {
			if !bytes.Contains(raw, []byte("first-use written value")) {
				t.Error("continuation did not receive the real written bytes")
			}
			_, _ = io.WriteString(w, turnAnthropic(model, nil, "first use complete"))
		}
	}, nil)
	registered := taskFileWorkspace(t, f)
	settings := []LoopContextSettings{
		f.workSetting(t, 81000, "Read first"),
		f.workSetting(t, 81010, "Search first"),
		f.workSetting(t, 81020, "Write first"),
	}
	for _, setting := range settings {
		taskFileGrant(t, f, registered, setting.Binding, setting.Binding, "")
	}
	assertNoTaskScratch(t, f, registered)
	f.enable(t, settings...)
	run := func(setting LoopContextSettings) {
		start, err := f.view.Do(context.Background(), turnMessage(setting.Binding.ContextID, "Use the task files"))
		if err != nil {
			t.Fatal(err)
		}
		result, events := f.finished(t, start.TurnID)
		if result.Outcome != "finished" || result.ToolDispatches != int64(len(calls)) {
			t.Fatalf("first-use turn failed: %+v", result)
		}
		results := taskFileResults(t, f, setting.Binding, events)
		if len(results) != len(calls) {
			t.Fatalf("first-use results missing: %d", len(results))
		}
		for i, result := range results {
			if result.Status != "ok" {
				t.Fatalf("first-use file refused: %+v", result)
			}
			raw := modelJSON(result.Data)
			switch calls[i].Name {
			case "file_read_v1":
				var file struct {
					Path string  `json:"path"`
					Text *string `json:"text"`
				}
				if json.Unmarshal(raw, &file) != nil || file.Text == nil {
					t.Fatalf("read did not return content: %s", raw)
				}
				want := "canonical first-use sentinel\n"
				if file.Path == "written.txt" {
					want = "first-use written value"
				}
				if *file.Text != want {
					t.Fatalf("read returned wrong bytes: %q", *file.Text)
				}
			case "file_search_v1":
				var search loopSearchResult
				if json.Unmarshal(raw, &search) != nil || len(search.Matches) != 1 || search.Matches[0].Path != "seed.txt" || search.Matches[0].Text == nil || *search.Matches[0].Text != "canonical first-use sentinel" {
					t.Fatalf("search did not return the committed match: %s", raw)
				}
			}
		}
	}
	read := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"seed.txt","max_bytes":1024}`, registered.ID)
	search := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"","mode":"text","query":"canonical first-use sentinel","max_bytes":4096}`, registered.ID)
	write := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"written.txt","expected_sha256":"absent","text":"first-use written value"}`, registered.ID)
	readWritten := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"written.txt","max_bytes":1024}`, registered.ID)
	for i, setting := range settings {
		calls = []struct{ ID, Name, Arguments string }{
			{"read", "file_read_v1", read},
			{"search", "file_search_v1", search},
			{"write", "file_write_v1", write},
		}
		calls[0], calls[i] = calls[i], calls[0]
		calls = append(calls, struct{ ID, Name, Arguments string }{"read-written", "file_read_v1", readWritten})
		run(setting)
		created := taskScratchRecords(t, f)
		if len(created) != i+1 || created[i].ContextID != setting.Binding.ContextID || created[i].ParentScratchID != (uuid.UUID{}) {
			t.Fatalf("first-use creation identities: %+v", created)
		}
		scratch, err := f.workspace.OpenScratch(context.Background(), created[i].ScratchID)
		if err != nil || string(readTestFile(t, filepath.Join(scratch.Dir, "written.txt"))) != "first-use written value" {
			t.Fatalf("first use lost written bytes: %v", err)
		}
	}
	before := taskScratchRecords(t, f)
	deps := f.service.deps
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.service, _, err = openPaidService(context.Background(), f.store, f.root, DefaultLimits(), PaidOptions{Limits: DefaultPaidLimits()}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.BindCredential(context.Background(), bindingOf(f.origin), CredentialBinding{CommandID: uuid.NewV7(), ScopeID: f.credential.ScopeID, ExpectedVersion: f.credential.Version, Provider: f.route.Profile.Provider, CredentialVersion: uuid.NewV7(), SourceKind: "environment", SourceLocator: paidTestEnvironment, RevokePreviousVersion: f.credential.CredentialVersion}); err != nil {
		t.Fatal(err)
	}
	f.workspace, _, err = workspace.Open(context.Background(), f.store, f.root, workspace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	f.enable(t, settings...)
	calls = turnCalls("file_read_v1", readWritten)
	run(settings[0])
	after := taskScratchRecords(t, f)
	if len(after) != len(before) || after[0].ScratchID != before[0].ScratchID {
		t.Fatalf("restart created a replacement: before=%+v after=%+v", before, after)
	}
}

func TestTurnLoopTaskScratchRefused(t *testing.T) {
	t.Parallel()
	var calls []struct{ ID, Name, Arguments string }
	var posts atomic.Int64
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		if bytes.Contains(raw, []byte("canonical first-use sentinel")) {
			t.Error("refused file content reached provider")
		}
		if posts.Add(1)%2 == 1 {
			_, _ = io.WriteString(w, turnAnthropic(model, calls, ""))
		} else {
			_, _ = io.WriteString(w, turnAnthropic(model, nil, "refusal observed"))
		}
	}, nil)
	registered := taskFileWorkspace(t, f)
	settings := make([]LoopContextSettings, 5)
	for i := range settings {
		settings[i] = f.workSetting(t, 82000+i*10, fmt.Sprintf("Refusal %d", i))
	}
	foreign := registerPrivate(t, f.service, 82100)
	taskFileGrant(t, f, registered, settings[1].Binding, settings[1].Binding, "allowed")
	taskFileGrant(t, f, registered, settings[2].Binding, foreign, "")
	taskFileGrant(t, f, registered, settings[3].Binding, settings[0].Binding, "")
	revoke := taskFileGrant(t, f, registered, settings[4].Binding, settings[4].Binding, "")
	var revoked atomic.Bool
	f.service.deps.beforeScratchPreflight = func() {
		if revoked.Swap(true) {
			return
		}
		dirs, err := os.ReadDir(filepath.Join(f.root, "scratch"))
		if err != nil || len(dirs) != 1 {
			t.Errorf("revocation did not reach materialized candidate: %v %v", dirs, err)
			return
		}
		f.service.mu.Lock()
		authority := uint64(f.service.p.authority)
		f.service.mu.Unlock()
		if _, err := f.service.RevokeGrant(context.Background(), bindingOf(f.origin), GrantRevocation{CommandID: uuid.NewV7(), RevokeGrantID: revoke, ExpectedVersion: 1, ExpectedAuthorityVersion: authority}); err != nil {
			t.Errorf("revoke candidate authority: %v", err)
		}
	}
	f.enable(t, settings...)
	for i, name := range []string{"no_grant", "outside_prefix", "another_agent", "sibling_before_parent", "revoked_before_record"} {
		t.Run(name, func(t *testing.T) {
			target := settings[i].Binding
			if i == 2 {
				target = foreign
			} else if i == 3 {
				target = settings[0].Binding
			}
			args := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"task_context_id":%q,"path":"seed.txt","expected_sha256":"absent","text":"must not appear"}`, registered.ID, target.ContextID)
			calls = turnCalls("file_write_v1", args)
			start, err := f.view.Do(context.Background(), turnMessage(settings[i].Binding.ContextID, "Attempt the bounded file operation"))
			if err != nil {
				t.Fatal(err)
			}
			result, events := f.finished(t, start.TurnID)
			results := taskFileResults(t, f, settings[i].Binding, events)
			code := "denied"
			if i == 3 {
				code = "file_scratch_required"
			}
			if result.Outcome != "finished" || len(results) != 1 || results[0].Error == nil || results[0].Error.Code != code || results[0].Data != nil {
				t.Fatalf("first-use refusal lost: turn=%+v tools=%+v", result, results)
			}
			assertNoTaskScratch(t, f, registered)
		})
	}
	if !revoked.Load() {
		t.Fatal("first-use revocation hook was not reached")
	}
}

func TestTurnLoopScopedFiles(t *testing.T) {
	t.Parallel()
	t.Run("write_edit_read_search", func(t *testing.T) {
		t.Parallel()
		var calls []struct{ ID, Name, Arguments string }
		var posts atomic.Int64
		f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
			model, raw := turnRequest(t, r)
			w.Header().Set("Content-Type", "text/event-stream")
			if posts.Add(1) == 1 {
				_, _ = io.WriteString(w, turnAnthropic(model, calls, ""))
			} else {
				if !bytes.Contains(raw, []byte("after synthetic edit")) {
					t.Error("actual edited file result absent from continuation")
				}
				_, _ = io.WriteString(w, turnAnthropic(model, nil, "answer"))
			}
		}, nil)
		scratch, _ := f.files(t, "safe")
		if err := os.Mkdir(filepath.Join(scratch.Dir, "safe"), 0700); err != nil {
			t.Fatal(err)
		}
		base := fmt.Sprintf(`"workspace_id":%q,"path":"safe/value.txt"`, scratch.WorkspaceID)
		before := "before synthetic edit"
		calls = []struct{ ID, Name, Arguments string }{
			{"write-one", "file_write_v1", fmt.Sprintf(`{"schema":1,%s,"expected_sha256":"absent","text":%q}`, base, before)},
			{"edit-one", "file_edit_v1", fmt.Sprintf(`{"schema":1,%s,"expected_sha256":%q,"old_text":"before","new_text":"after"}`, base, ledger.Digest(sha256.Sum256([]byte(before))).String())},
			{"read-one", "file_read_v1", fmt.Sprintf(`{"schema":1,%s,"max_bytes":1024}`, base)},
			{"search-one", "file_search_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"safe","mode":"text","query":"synthetic","max_bytes":4096}`, scratch.WorkspaceID)},
		}
		f.enable(t)
		_, start := f.send(t)
		result, events := f.finished(t, start.TurnID)
		if result.Outcome != "finished" || result.ToolDispatches != 4 || posts.Load() != 2 {
			t.Fatalf("file turn: %s/%s tools=%d", result.Outcome, result.Reason, result.ToolDispatches)
		}
		actual, err := os.ReadFile(filepath.Join(scratch.Dir, "safe", "value.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if string(actual) != "after synthetic edit" {
			t.Fatal("rooted file edit did not occur")
		}
		for _, value := range f.toolResults(t, events) {
			if value.Status != "ok" {
				t.Fatalf("concrete file operation refused: %v", value.Error)
			}
		}
		for _, event := range events {
			value, ok := event.Data.(ledger.RuntimeToolResult)
			if !ok {
				continue
			}
			f.service.mu.Lock()
			record, found, err := f.service.sourceRecord(context.Background(), nil, value.EffectReceiptSequence, f.service.p.through)
			f.service.mu.Unlock()
			if err != nil || !found || record.Type != ledger.TypeRuntimeScopedReceipt || record.TurnID != start.TurnID {
				t.Fatal("file result did not name a real local ending")
			}
			receipt, err := ledger.DecodeRuntimeScopedReceipt(record.Payload)
			if err != nil || receipt.Submission.Operation != "local.end" {
				t.Fatal("file effect selected admission rather than its actual ending")
			}
		}
		observed, err := f.workspace.Scratch(context.Background(), f.origin.ContextID, scratch.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		if observed.ObservationID == (uuid.UUID{}) || observed.TipCommit == scratch.TipCommit {
			t.Fatal("writer was not observed at turn end")
		}
	})
	for _, kind := range []string{"git_component", "link", "foreign_prefix"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			var args string
			var posts atomic.Int64
			f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
				model, raw := turnRequest(t, r)
				w.Header().Set("Content-Type", "text/event-stream")
				if bytes.Contains(raw, []byte("outside synthetic sentinel")) {
					t.Error("out-of-scope file content reached a model")
				}
				if posts.Add(1) == 1 {
					_, _ = io.WriteString(w, turnAnthropic(model, turnCalls("file_read_v1", args), ""))
				} else {
					_, _ = io.WriteString(w, turnAnthropic(model, nil, "answer"))
				}
			}, nil)
			scratch, _ := f.files(t, "safe")
			if err := os.MkdirAll(filepath.Join(scratch.Dir, "safe"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(scratch.Dir, "outside"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(scratch.Dir, "outside", "sentinel.txt"), []byte("outside synthetic sentinel"), 0600); err != nil {
				t.Fatal(err)
			}
			path := "outside/sentinel.txt"
			if kind == "git_component" {
				if err := os.MkdirAll(filepath.Join(scratch.Dir, "safe", ".GiT"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(scratch.Dir, "safe", ".GiT", "sentinel.txt"), []byte("outside synthetic sentinel"), 0600); err != nil {
					t.Fatal(err)
				}
				path = "safe/.GiT/sentinel.txt"
			} else if kind == "link" {
				if err := loopTestDirectoryLink(filepath.Join(scratch.Dir, "safe", "linked"), filepath.Join(scratch.Dir, "outside")); err != nil {
					t.Skip("native link fixture unavailable; rooted refusal still required")
				}
				path = "safe/linked/sentinel.txt"
			}
			args = fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":%q,"max_bytes":4096}`, scratch.WorkspaceID, path)
			f.enable(t)
			_, start := f.send(t)
			result, events := f.finished(t, start.TurnID)
			if result.Outcome != "finished" || posts.Load() != 2 {
				t.Fatalf("refusal did not continue correctly: %s/%s", result.Outcome, result.Reason)
			}
			results := f.toolResults(t, events)
			code := "denied"
			if kind == "git_component" {
				code = "invalid_argument"
			}
			if len(results) != 1 || results[0].Status != "error" || results[0].Error == nil || results[0].Error.Code != code {
				t.Fatal("scoped file escape did not produce a nondisclosing refusal")
			}
		})
	}
}

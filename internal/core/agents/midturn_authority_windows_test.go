package agents

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestMidTurnCaptureCollision(t *testing.T) {
	t.Parallel()
	var f *validationFixture
	var posts atomic.Int64
	f = newValidationFixture(t, []string{"package check\n"}, false, func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		if posts.Add(1) == 1 {
			fmt.Fprint(w, turnAnthropic(model, turnCalls("checks_run_v1", midTurnArguments(f.registered.ID, false)), ""))
			return
		}
		fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
	})
	f.capacity.Validation.MidTurnChecks = midTurnBounds(1, 900000)
	f.activate(t)
	midTurnGrant(t, f, bindingOf(f.origin), f.registered.ID)
	const sentinel = "not a validation capture"
	f.service.deps.afterLoopCommit = func(receipt ledger.RuntimeLoopReceipt) {
		if receipt.Submission.Operation != "tool.begin" {
			return
		}
		loop := f.service.loop
		loop.mu.Lock()
		id := loop.turns[receipt.Submission.TurnID].tools[0].effectID
		loop.mu.Unlock()
		if err := os.WriteFile(midTurnRoot(f.service.validation, id), []byte(sentinel), 0600); err != nil {
			t.Error(err)
		}
	}
	midTurnEnable(t, f, validationSeedRoot(t))
	_, start := f.send(t)
	_, events := f.finished(t, start.TurnID)
	f.service.mu.Lock()
	runs := midTurnReplaySnapshot(f.service.p)
	f.service.mu.Unlock()
	if len(runs) != 1 {
		t.Fatalf("missing run: %v", f.toolResults(t, events))
	}
	for id, run := range runs {
		if run.capture != nil || run.ending == nil || run.ending.Reason != "subject_unavailable" || run.ending.ResourceState != "not_started" {
			t.Fatalf("expected refusal before capture: %+v", run.ending)
		}
		data, err := os.ReadFile(midTurnRoot(f.service.validation, id))
		if err != nil || string(data) != sentinel {
			t.Fatalf("capture refusal changed an unrelated file: %q %v", data, err)
		}
	}
}

func TestMidTurnChecksAuthorityScratch(t *testing.T) {
	t.Parallel()
	const own = "package check\nfunc Value() int { return 1 }\n"
	const foreign = "package check\nfunc Value() int { return 999 }\n"
	const source = "package check\nimport \"testing\"\nfunc TestRequired(t *testing.T){if Value()!=1 {t.Fatal(\"foreign or unedited source captured\")}}\n"
	var f *validationFixture
	var root workspace.Scratch
	var posts, launches atomic.Int64
	f = newValidationFixture(t, []string{source}, false, func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		if posts.Add(1) == 1 {
			args := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"subject.go","expected_sha256":%q,"text":%q}`, f.registered.ID, ledger.Digest(sha256.Sum256([]byte("package check\n"))).String(), own)
			fmt.Fprint(w, turnAnthropic(model, []struct{ ID, Name, Arguments string }{{"write-own", "file_write_v1", args}, {"check-own", "checks_run_v1", midTurnArguments(f.registered.ID, false)}}, ""))
			return
		}
		result := midTurnModelResult(t, raw, "check-own")
		var data midTurnToolResult
		if result.Status != "ok" || json.Unmarshal(modelJSON(result.Data), &data) != nil || len(data.Checks) != 1 || data.Checks[0].Outcome != "passed" {
			t.Errorf("own-source check: %s", modelJSON(result))
		}
		f.service.mu.Lock()
		for _, run := range f.service.p.midturn {
			if run.capture == nil || run.capture.ScratchID != root.ID || run.capture.ParentScratchID != (uuid.UUID{}) {
				t.Error("check selected another context's temporary scratch")
			}
		}
		f.service.mu.Unlock()
		fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
	})
	f.capacity.Validation.MidTurnChecks = midTurnBounds(1, 900000)
	f.activate(t)
	var err error
	root, err = f.workspace.Scratch(t.Context(), f.origin.ContextID, f.registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	other := scopedWorkContext(t, f.service, bindingOf(f.origin), 800, 801)
	writer, err := f.workspace.BeginWrite(t.Context(), workspace.WriteBinding{WriterID: uuid.NewV7(), ContextID: other.ContextID, AgentID: other.AgentID, TaskAgentID: f.origin.AgentID, TaskScratchID: root.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	temporary := writer.Scratch()
	if temporary.ID == root.ID || temporary.ParentScratchID != root.ID || temporary.ContextID != other.ContextID {
		t.Fatal("foreign temporary precondition missing")
	}
	release, err := writer.Lease(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(temporary.Dir, "subject.go"), []byte(foreign), 0600)
	release()
	if err != nil {
		t.Fatal(err)
	}
	midTurnFileGrant(t, f, bindingOf(f.origin), f.registered.ID)
	f.service.deps.midTurnStarted = func(uuid.UUID, int64, int) { launches.Add(1) }
	midTurnEnable(t, f, validationSeedRoot(t))
	_, start := f.send(t)
	ended, _ := f.finished(t, start.TurnID)
	if ended.Outcome != "finished" || posts.Load() != 2 || launches.Load() != 1 {
		t.Fatalf("own-root turn: %+v posts=%d launches=%d", ended, posts.Load(), launches.Load())
	}
	if writer.Scratch() != temporary || string(readTestFile(t, filepath.Join(temporary.Dir, "subject.go"))) != foreign || string(readTestFile(t, filepath.Join(root.Dir, "subject.go"))) != own {
		t.Fatal("check selected, changed or closed the foreign writer")
	}
	t.Log("real_check_launches=1")
}

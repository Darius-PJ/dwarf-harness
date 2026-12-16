package agents

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestMidTurnChecksCurrentScratch(t *testing.T) {
	t.Parallel()
	const bad = "package check\nfunc Value() int { return 0 }\n"
	const good = "package check\nfunc Value() int { return 1 }\n"
	const test = `package check
import "testing"
func TestUnrelated(t *testing.T) { t.Log("unrelated passing output") }
func TestRequired(t *testing.T) { if Value()!=1 { t.Fatal("required fault diagnostic") } }
`
	var f *validationFixture
	var arguments, fileArgs string
	var posts, launches atomic.Int64
	var writer *workspace.Writer
	var tree string
	var canonicalRefs []byte
	var canonicalState func(...string) []byte
	var observationCount, hookCount int
	var scratch workspace.Scratch
	f = newValidationFixture(t, []string{test, validationPassing}, true, func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		switch posts.Add(1) {
		case 1:
			calls := []struct{ ID, Name, Arguments string }{
				{"write-fault", "file_write_v1", fmt.Sprintf(`{"schema":1,%s,"expected_sha256":%q,"text":%q}`, fileArgs, ledger.Digest(sha256.Sum256([]byte("package check\n"))).String(), bad)},
				{"check-fault", "checks_run_v1", arguments},
			}
			fmt.Fprint(w, turnAnthropic(model, calls, ""))
		case 2, 3:
			callID := "check-fault"
			if posts.Load() == 3 {
				callID = "check-fixed"
			}
			result := midTurnModelResult(t, raw, callID)
			var data struct {
				Checks []struct {
					Name, Outcome, Output string
				}
			}
			if result.Status != "ok" || json.Unmarshal(modelJSON(result.Data), &data) != nil {
				t.Errorf("checks result unavailable: %+v", result)
			}
			f.service.mu.Lock()
			var latest *midTurnRun
			for _, run := range f.service.p.midturn {
				if latest == nil || run.sequence > latest.sequence {
					latest = run.clone()
				}
			}
			f.service.mu.Unlock()
			if latest == nil || latest.capture == nil || latest.ending == nil {
				t.Error("continuation preceded the completed capture")
				fmt.Fprint(w, turnAnthropic(model, nil, "stop"))
				return
			}
			f.service.loop.mu.Lock()
			currentWriter := f.service.loop.turns[latest.turn].writers[scratch.ID]
			f.service.loop.mu.Unlock()
			if currentWriter == nil || writer != nil && writer != currentWriter {
				t.Error("capture replaced or closed the turn's existing writer")
			}
			writer = currentWriter
			if serviceCountRecords(t, f.service, "workspace.scratch_changed") != observationCount || serviceCountRecords(t, f.service, ledger.TypeValidationRequested) != hookCount {
				t.Error("check boundary created an observation or hook")
			}
			if got := canonicalState("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads"); !bytes.Equal(canonicalRefs, got) {
				t.Errorf("check boundary changed refs: before=%q after=%q", canonicalRefs, got)
			}
			if posts.Load() == 2 {
				if len(data.Checks) != 2 || data.Checks[0].Outcome != "failed" || data.Checks[1].Outcome != "passed" {
					t.Errorf("ordinary failure lost the passing suffix: %+v", data)
				} else if failed, unrelated := strings.Index(data.Checks[0].Output, "required fault diagnostic"), strings.Index(data.Checks[0].Output, "unrelated passing output"); failed < 0 || unrelated < failed {
					t.Error("required failure output did not precede unrelated output")
				}
				tree = latest.capture.Tree
				calls := []struct{ ID, Name, Arguments string }{
					{"edit-fix", "file_edit_v1", fmt.Sprintf(`{"schema":1,%s,"expected_sha256":%q,"old_text":"return 0","new_text":"return 1"}`, fileArgs, ledger.Digest(sha256.Sum256([]byte(bad))).String())},
					{"check-fixed", "checks_run_v1", midTurnArguments(f.registered.ID, false)},
				}
				fmt.Fprint(w, turnAnthropic(model, calls, ""))
			} else {
				if len(data.Checks) != 1 || data.Checks[0].Outcome != "passed" {
					t.Errorf("new capture missed the fix: %+v", data)
				}
				cmd := exec.CommandContext(t.Context(), "git", "-C", scratch.Dir, "diff", "--name-only", tree, latest.capture.Tree)
				changed, err := cmd.CombinedOutput()
				if err != nil || string(changed) != "subject.go\n" {
					t.Errorf("capture delta: %q %v", changed, err)
				}
				fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
			}
		default:
			t.Error("unexpected continuation")
			fmt.Fprint(w, turnAnthropic(model, nil, "stop"))
		}
	})
	f.checks.Checks[0].Inventory = append(f.checks.Checks[0].Inventory, ledger.ValidationInventoryNode{Package: "example.test/check", Name: "TestUnrelated", Expected: "passed"})
	f.capacity.Validation.MidTurnChecks = midTurnBounds(2, 1800000)
	f.activate(t)
	var err error
	scratch, err = f.workspace.Scratch(t.Context(), f.origin.ContextID, f.registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	midTurnFileGrant(t, f, bindingOf(f.origin), f.registered.ID)
	arguments = midTurnArguments(f.registered.ID, true)
	fileArgs = fmt.Sprintf(`"workspace_id":%q,"path":"subject.go"`, f.registered.ID)
	f.service.deps.midTurnStarted = func(uuid.UUID, int64, int) { launches.Add(1) }
	observationCount = serviceCountRecords(t, f.service, "workspace.scratch_changed")
	hookCount = serviceCountRecords(t, f.service, ledger.TypeValidationRequested)
	canonicalState = func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", scratch.Dir}, args...)...)
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("canonical state: %s %v", raw, err)
		}
		return raw
	}
	canonical := canonicalState("show", "refs/heads/main:subject.go")
	canonicalRefs = canonicalState("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")
	refs := canonicalState("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/main")
	accepted := serviceCountRecords(t, f.service, ledger.TypePromotionAccepted)
	grants := serviceCountRecords(t, f.service, ledger.TypeRuntimeGrantIssued)
	midTurnEnable(t, f, validationSeedRoot(t))
	_, start := f.send(t)
	ended, events := f.finished(t, start.TurnID)
	if ended.Outcome != "finished" || posts.Load() != 3 || launches.Load() != 3 {
		f.service.mu.Lock()
		var runs []*midTurnRun
		for _, run := range f.service.p.midturn {
			runs = append(runs, run.clone())
		}
		f.service.mu.Unlock()
		for _, run := range runs {
			t.Logf("ending: %+v", run.ending)
			midTurnLogFailure(t, f, run)
		}
		t.Logf("tool results: %+v", f.toolResults(t, events))
		t.Fatalf("scratch turn: %+v posts=%d launches=%d", ended, posts.Load(), launches.Load())
	}
	if got := canonicalState("show", "refs/heads/main:subject.go"); !bytes.Equal(canonical, got) {
		t.Errorf("canonical content changed: before=%q after=%q", canonical, got)
	}
	if got := canonicalState("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/main"); !bytes.Equal(refs, got) {
		t.Errorf("canonical refs changed: before=%q after=%q", refs, got)
	}
	if got := serviceCountRecords(t, f.service, ledger.TypePromotionAccepted); got != accepted {
		t.Errorf("acceptance count changed: before=%d after=%d", accepted, got)
	}
	if got := serviceCountRecords(t, f.service, ledger.TypeRuntimeGrantIssued); got != grants {
		t.Errorf("grant count changed: before=%d after=%d", grants, got)
	}
	if got := string(readTestFile(t, filepath.Join(scratch.Dir, "subject.go"))); got != good {
		t.Errorf("final edited file: want=%q got=%q", good, got)
	}
	t.Log("real_check_launches=3")
}

func midTurnFileGrant(t *testing.T, f *validationFixture, binding Binding, workspaceID uuid.UUID) {
	t.Helper()
	limits := paidPhysicalCapacity()
	limits.MaxOperationBytes = 4 << 20
	_, err := f.service.IssueGrant(t.Context(), bindingOf(f.origin), GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(f.service.p.authority), Spec: GrantSpec{GrantID: uuid.NewV7(), Grantee: bindingOf(f.origin), Operations: []string{"file.read", "file.write", "file.edit"}, Resources: []ledger.Resource{{Kind: "workspace", Binding: ledger.Binding(binding), WorkspaceID: workspaceID}}, DataClass: "workspace", Recipients: []Binding{bindingOf(f.origin)}, Limits: limits, Lifetime: "until_revoked"}})
	if err != nil {
		t.Fatal(err)
	}
}

func midTurnModelResult(t *testing.T, raw []byte, callID string) loopToolEnvelope {
	t.Helper()
	var wire map[string]json.RawMessage
	if json.Unmarshal(raw, &wire) != nil {
		t.Fatal("invalid provider request")
	}
	var messages []struct {
		Content []struct {
			Type      string                  `json:"type"`
			ToolUseID string                  `json:"tool_use_id"`
			Content   []struct{ Text string } `json:"content"`
		} `json:"content"`
	}
	if json.Unmarshal(wire["messages"], &messages) != nil {
		t.Fatal("invalid provider messages")
	}
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == "tool_result" && block.ToolUseID == callID && len(block.Content) == 1 {
				var result loopToolEnvelope
				if json.Unmarshal([]byte(block.Content[0].Text), &result) != nil {
					t.Fatal("cut tool-result JSON")
				}
				return result
			}
		}
	}
	t.Fatalf("matching tool-result block absent: %s", callID)
	return loopToolEnvelope{}
}

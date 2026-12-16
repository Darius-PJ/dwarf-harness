package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestMidTurnChecksOutput(t *testing.T) {
	t.Parallel()
	const prefix, suffix = "checks-diagnostic-prefix λ界", "checks-diagnostic-distant-suffix"
	secret := os.Getenv(paidTestEnvironment)
	if len(secret) < 2 {
		t.Fatal("credential fixture missing")
	}
	outputSource := fmt.Sprintf("package check\nimport(\"strings\";\"testing\")\nfunc TestRequired(t *testing.T){t.Fatal(%q+strings.Repeat(%q,2000)+%q)}\n", prefix, "λ界\\\"", suffix)
	secretSource := fmt.Sprintf("package check\nimport(\"fmt\";\"strings\";\"testing\")\nfunc TestRequired(t *testing.T){fmt.Print(strings.Join([]string{%q,%q},\"\"))}\n", secret[:len(secret)/2], secret[len(secret)/2:])
	var f *validationFixture
	var posts, launches atomic.Int64
	var artifact ledger.ArtifactRef
	f = newValidationFixture(t, []string{outputSource, secretSource}, false, func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		switch posts.Add(1) {
		case 1:
			fmt.Fprint(w, turnAnthropic(model, []struct{ ID, Name, Arguments string }{{"bounded-check", "checks_run_v1", midTurnArguments(f.registered.ID, false)}}, ""))
		case 2:
			result := midTurnModelResult(t, raw, "bounded-check")
			var data midTurnToolResult
			if result.Status != "ok" || json.Unmarshal(modelJSON(result.Data), &data) != nil || len(data.Checks) != 1 {
				t.Errorf("bounded result shape: %s", modelJSON(result))
			} else {
				row := data.Checks[0]
				if row.Outcome != "failed" || !row.Truncated || !utf8.ValidString(row.Output) || !strings.Contains(row.Output, prefix) || strings.Contains(row.Output, suffix) || len(modelJSON(result)) > 512 {
					t.Errorf("bounded diagnostic: %s", modelJSON(result))
				}
			}
			midTurnOnlyMatchedOutput(t, raw, "bounded-check", prefix)
			f.service.mu.Lock()
			authority := uint64(f.service.p.authority)
			for _, run := range f.service.p.midturn {
				if run.attempts[0].finish != nil {
					for _, body := range run.attempts[0].finish.Attempt.Artifacts {
						if body.Kind == "events" {
							artifact = ledger.ArtifactRef{SourceSequence: run.attempts[0].sequence, SHA256: body.SHA256, Bytes: body.Bytes}
						}
					}
				}
			}
			f.service.mu.Unlock()
			if artifact.SourceSequence == 0 {
				t.Error("completed run has no diagnostic audit body")
				fmt.Fprint(w, turnAnthropic(model, nil, "stop"))
				return
			}
			capacity := paidPhysicalCapacity()
			capacity.MaxOperationBytes = 4 << 20
			_, err := f.service.IssueGrant(t.Context(), bindingOf(f.origin), GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: authority, Spec: GrantSpec{GrantID: uuid.NewV7(), Grantee: bindingOf(f.origin), Operations: []string{"artifact.read"}, Resources: []ledger.Resource{{Kind: "artifact", Artifact: artifact}}, DataClass: "artifact", Recipients: []Binding{bindingOf(f.origin)}, Limits: capacity, Lifetime: "until_revoked"}})
			if err != nil {
				t.Error("artifact grant precondition:", err)
			}
			arguments := fmt.Sprintf(`{"schema":1,"tool_path":"core.artifact.read","operation_schema":1,"arguments":{"schema":1,"artifact":%s,"max_bytes":%d}}`, modelJSON(artifact), artifact.Bytes)
			fmt.Fprint(w, turnAnthropic(model, []struct{ ID, Name, Arguments string }{{"raw-read", "tools_invoke_v1", arguments}}, ""))
		case 3:
			result := midTurnModelResult(t, raw, "raw-read")
			if result.Status != "error" || result.Error == nil || result.Error.Code != "denied" {
				t.Errorf("raw mid-turn artifact became readable: %s", modelJSON(result))
			}
			fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
		case 4:
			fmt.Fprint(w, turnAnthropic(model, []struct{ ID, Name, Arguments string }{{"facts-too-large", "checks_run_v1", midTurnArguments(f.registered.ID, true)}}, ""))
		case 5:
			result := midTurnModelResult(t, raw, "facts-too-large")
			if result.Status != "error" || result.Error == nil || result.Error.Code != "checks_result_bound" || result.Error.Field != "turn_policy.max_result_bytes" || launches.Load() != 1 {
				t.Errorf("facts bound launched or lost its refusal: %s launches=%d", modelJSON(result), launches.Load())
			}
			fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
		case 6:
			args := fmt.Sprintf(`{"schema":1,"checks":[%q]}`, f.registered.ID.String()+":second")
			fmt.Fprint(w, turnAnthropic(model, []struct{ ID, Name, Arguments string }{{"secret-check", "checks_run_v1", args}}, ""))
		case 7:
			result := midTurnModelResult(t, raw, "secret-check")
			if result.Status != "error" || result.Data != nil || result.Error == nil || result.Error.Code != "unavailable" || result.Error.Field != "" || result.Error.Allowed != "" || bytes.Contains(raw, []byte(secret)) {
				t.Errorf("credential rejection was not the fixed refusal: status=%s", result.Status)
			}
			fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
		default:
			t.Error("unexpected provider continuation")
			fmt.Fprint(w, turnAnthropic(model, nil, "stop"))
		}
	})
	f.capacity.Validation.MidTurnChecks = midTurnBounds(1, 900000)
	f.setting.Policy.MaxResultBytes = 512
	f.activate(t)
	midTurnGrant(t, f, bindingOf(f.origin), f.registered.ID)
	f.service.deps.midTurnStarted = func(uuid.UUID, int64, int) { launches.Add(1) }
	midTurnEnable(t, f, validationSeedRoot(t))
	_, first := f.send(t)
	snapshot, subscription, err := f.view.LiveText(t.Context(), first.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()
	ended, events := f.finished(t, first.TurnID)
	if ended.Outcome != "finished" || posts.Load() != 3 || launches.Load() != 1 {
		t.Fatalf("bounded turn: %+v posts=%d launches=%d", ended, posts.Load(), launches.Load())
	}
	live := snapshot.Text
	for delta := range subscription.Deltas {
		live += delta.Text
	}
	if strings.Contains(live, prefix) || strings.Contains(live, suffix) {
		t.Fatal("check output entered the live text channel")
	}
	for _, event := range events {
		if notice, ok := event.Data.(session.ChecksNotice); ok && strings.Contains(string(modelJSON(notice)), prefix) {
			t.Fatal("check output entered an owner notice")
		}
	}
	before := serviceCountRecords(t, f.service, ledger.TypeValidationMidTurnRequested)
	_, second := f.send(t)
	ended, events = f.finished(t, second.TurnID)
	if ended.Outcome != "finished" || launches.Load() != 1 || serviceCountRecords(t, f.service, ledger.TypeValidationMidTurnRequested) != before {
		t.Fatal("facts-only overflow acquired a run")
	}
	for _, event := range events {
		if result, ok := event.Data.(ledger.RuntimeToolResult); ok && result.Outcome != "too_large" {
			t.Errorf("facts-only outcome: %s", result.Outcome)
		}
	}
	_, third := f.send(t)
	ended, _ = f.finished(t, third.TurnID)
	if ended.Outcome != "finished" || posts.Load() != 7 || launches.Load() != 2 {
		t.Fatalf("guard turn: %+v posts=%d launches=%d", ended, posts.Load(), launches.Load())
	}
	f.service.mu.Lock()
	var rejected *midTurnRun
	for _, run := range f.service.p.midturn {
		if run.turn == third.TurnID {
			rejected = run.clone()
		}
	}
	f.service.mu.Unlock()
	if rejected == nil || rejected.ending == nil || rejected.ending.Reason != "checks_content_invalid" || rejected.attempts[0].finish == nil {
		t.Fatal("credential rejection lacked its durable incomplete outcome")
	}
	finish := rejected.attempts[0].finish
	if finish.Outcome != "incomplete" || finish.Reason != "checks_content_invalid" || finish.Attempt.Outcome != finish.Outcome || finish.Attempt.Reason != finish.Reason || len(finish.Attempt.Artifacts) != 0 || len(finish.Artifacts) != 0 || finish.PinID != (uuid.UUID{}) {
		t.Fatal("credential rejection retained collected-data references or ordinary pass/fail")
	}
	loopNoPersistedValue(t, f.root, secret)
	t.Log("real_check_launches=2")
}

func midTurnOnlyMatchedOutput(t *testing.T, raw []byte, callID, text string) {
	t.Helper()
	var request map[string]any
	if json.Unmarshal(raw, &request) != nil {
		t.Fatal("invalid provider request")
	}
	messages, _ := request["messages"].([]any)
	removed := 0
	for _, value := range messages {
		message, _ := value.(map[string]any)
		content, _ := message["content"].([]any)
		for _, value := range content {
			block, _ := value.(map[string]any)
			if block["type"] == "tool_result" && block["tool_use_id"] == callID {
				delete(block, "content")
				removed++
			}
		}
	}
	if removed != 1 || strings.Contains(string(modelJSON(request)), text) {
		t.Fatal("diagnostics were not confined to the matching tool-result block")
	}
}

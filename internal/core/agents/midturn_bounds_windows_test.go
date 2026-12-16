package agents

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestMidTurnChecksBounds(t *testing.T) {
	t.Parallel()
	var seededBudget int64
	for _, timed := range []bool{false, true} {
		t.Run(fmt.Sprintf("deadline_%t", timed), func(t *testing.T) {
			var arguments string
			var posts, launches atomic.Int64
			notices := make(chan midTurnNativeNotice, 2)
			source := validationPassing
			if timed {
				source = midTurnHeld
			}
			f := newValidationFixture(t, []string{source}, false, func(w http.ResponseWriter, r *http.Request) {
				model, _ := turnRequest(t, r)
				w.Header().Set("Content-Type", "text/event-stream")
				if post := posts.Add(1); post <= 2 {
					calls := turnCalls("checks_run_v1", arguments)
					calls[0].ID = fmt.Sprintf("call-%d", post)
					fmt.Fprint(w, turnAnthropic(model, calls, ""))
				} else {
					fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
				}
			})
			f.capacity.Validation.MidTurnChecks = midTurnBounds(1, 1800000)
			if timed {
				// The first real run publishes the shared seed and converter. Its
				// observed whole-run charge gives this seeded path a conservative
				// loaded-runner budget; the floor leaves two minutes for startup.
				f.capacity.Validation.MidTurnChecks = midTurnBounds(8, max(seededBudget, 120000))
			}
			f.activate(t)
			midTurnGrant(t, f, bindingOf(f.origin), f.registered.ID)
			arguments = midTurnArguments(f.registered.ID, false)
			f.service.deps.midTurnStarted = func(run uuid.UUID, ordinal int64, pid int) {
				launches.Add(1)
				notices <- midTurnNativeNotice{run, ordinal, pid}
			}
			midTurnEnable(t, f, validationSeedRoot(t))
			_, start := f.send(t)
			ended, events := f.finished(t, start.TurnID)
			run := midTurnForTurn(t, f, start.TurnID)
			finish := run.attempts[0].finish
			if run.ending == nil || finish == nil || finish.Attempt == nil {
				t.Fatalf("real run did not finish: %+v", run)
			}
			if launches.Load() != 1 {
				midTurnLogFailure(t, f, run)
				t.Fatalf("bound did not exercise one native check: launches=%d finish=%+v", launches.Load(), finish)
			}
			native := midTurnNative(t, notices)
			quarantined := timed && (finish.NativeState == "quarantined" || finish.Attempt.ClosureProof == "unconfirmed")
			if native.run != run.request.RunID || native.ordinal != 1 || run.attempts[0].start == nil || !quarantined && (finish.NativeState != "closed" || finish.Attempt.ClosureProof != "live") {
				t.Fatalf("missing real start or positive closure: native=%+v finish=%+v", native, finish)
			}
			token, field := "checks_run_bound", "mid_turn_checks.max_runs_per_turn"
			if timed {
				token, field = "checks_time_bound", "mid_turn_checks.total_ms"
				if quarantined {
					if finish.Attempt.ClosureProof != "unconfirmed" || finish.Outcome != "incomplete" || finish.Reason != "recovery_pending" || finish.NativeState != "closed" && finish.NativeState != "quarantined" || run.ending.Outcome != "unavailable" || run.ending.Reason != "checks_time_bound" || run.ending.ResourceState != "quarantined" {
						t.Fatalf("unconfirmed deadline closure was not quarantined: finish=%+v ending=%+v", finish, run.ending)
					}
				} else if finish.Outcome == "passed" || run.ending.Outcome != "unavailable" || run.ending.Reason != "checks_time_bound" {
					t.Fatalf("running check escaped deadline cut: finish=%+v ending=%+v", finish, run.ending)
				}
				t.Logf("deadline_closure=%s/%s", finish.NativeState, finish.Attempt.ClosureProof)
			} else {
				if finish.Outcome != "passed" || run.ending.Outcome != "finished" {
					midTurnLogFailure(t, f, run)
					t.Fatalf("first check failed: finish=%+v ending=%+v", finish, run.ending)
				}
				seededBudget = run.ending.ChargedMS
			}
			results := f.toolResults(t, events)
			if ended.Outcome != "finished" || len(results) != 2 || results[1].Status != "error" || results[1].Error == nil || results[1].Error.Code != token || results[1].Error.Field != field {
				t.Fatalf("next call did not expose named bound: ending=%+v results=%+v", ended, results)
			}
			refused := false
			for _, event := range events {
				if result, ok := event.Data.(ledger.RuntimeToolResult); ok && result.Outcome == "unavailable" && result.EffectReceiptSequence == 0 {
					refused = true
				}
			}
			if !refused {
				t.Fatal("bound refusal lacks its unavailable tool result")
			}
			for _, typ := range []string{ledger.TypeValidationMidTurnRequested, ledger.TypeValidationMidTurnCaptured, ledger.TypeValidationMidTurnCheckStarted, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded} {
				if count := serviceCountRecords(t, f.service, typ); count != 1 {
					t.Fatalf("bound refusal wrote another %s: %d", typ, count)
				}
			}
			midTurnRetry(t, f, run, arguments)
			if launches.Load() != 1 {
				t.Fatal("same-ID retry launched a second check")
			}
			t.Log("real_check_launches=1")
		})
	}
}

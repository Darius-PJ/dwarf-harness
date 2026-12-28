package agents

import (
	"bytes"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestTaskListStopsForAnswer(t *testing.T) {
	t.Parallel()
	var f *listFixture
	var work LoopContextSettings
	f = newListFixture(t, func(n int, body []byte) listCalls {
		if n == 1 {
			return f.action(t, work, "wait")
		}
		if n != 2 || !bytes.Contains(body, []byte(`Owner input:\nUse the second option.`)) {
			t.Error("unexpected request or missing answer", n)
		}
		return f.action(t, work, "submit")
	}, nil)
	work = f.task(t, 1, false, true)
	f.enable(t, work)
	on := f.on()
	on.Limits.MaxTurns = 1
	f.set(t, on)
	v := f.stopped(t, "answer_needed")
	turn, _ := f.finished(t, v.LastTurn.TurnID)
	if turn.Outcome != "yielded" || turn.Reason != "task_boundary" || turn.FinalMessageObject != nil || f.posts.Load() != 1 {
		t.Fatalf("wait did not yield: %+v", turn)
	}
	origin := f.origin
	origin.ContextID = work.Binding.ContextID
	status, err := f.view.Do(t.Context(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: origin.ContextID, Operation: "context.status", Arguments: session.ContextStatus{}})
	if err != nil {
		t.Fatal(err)
	}
	answer := ledger.LauncherMessageSend{TurnID: uuid.NewV7(), Text: "Use the second option.", Artifacts: []ledger.ArtifactRef{}}
	result, err := f.service.SubmitLauncher(t.Context(), launcherPrincipal(), ledger.LauncherMeaning{
		Version: ledger.LauncherMeaningVersion, Origin: origin, CommandID: uuid.NewV7(), Operation: "message.send",
		Expected: ledger.LauncherTarget{Kind: "context", ID: origin.ContextID, Revision: int64(status.Data.(session.ContextView).Revision)}, Arguments: answer,
	})
	if err != nil || result.Outcome != "applied" {
		t.Fatal(result, err)
	}
	turn, _ = f.finished(t, answer.TurnID)
	if turn.Outcome != "yielded" || turn.Reason != "task_boundary" {
		t.Fatalf("owner answer did not submit: %+v", turn)
	}
	f.command(t, "resume")
	done := f.stopped(t, "list_done")
	if done.Change.TurnsStarted != 1 || done.SettledMicros != v.SettledMicros || f.posts.Load() != 2 {
		t.Fatal("the owner's answer or completion consumed a list turn or money")
	}
}

func TestTaskBoundaryOnlyAfterOn(t *testing.T) {
	t.Parallel()
	var f *listFixture
	var work LoopContextSettings
	f = newListFixture(t, func(n int, _ []byte) listCalls {
		if n == 1 {
			return f.action(t, work, "submit")
		}
		return nil
	}, nil)
	work = f.task(t, 1, false, true)
	f.enable(t, work)
	binding := work.TaskBinding
	_, err := f.service.TransitionTask(t.Context(), work.Binding, TaskMutation{CommandID: uuid.NewV7(), TaskID: binding.TaskID, ExpectedVersion: 1, ExpectedAssignmentID: binding.AssignmentID, ExpectedGeneration: 1, Action: "start"})
	if err != nil {
		t.Fatal(err)
	}
	start, err := f.view.Do(t.Context(), turnMessage(work.Binding.ContextID, "Complete the assignment."))
	if err != nil {
		t.Fatal(err)
	}
	result, _ := f.finished(t, start.TurnID)
	view, err := f.service.TaskStatus(t.Context(), TaskLookup{TaskID: binding.TaskID})
	if err != nil || view.Task.State != "submitted" || result.Outcome != "failed" || result.Reason != "authority_lost" || result.FinalMessageObject != nil || f.posts.Load() != 1 {
		t.Fatalf("never-enabled submission ending changed: %+v task %s, %v", result, view.Task.State, err)
	}
}

func TestTaskListMoneyLimit(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, nil, nil)
	work := f.task(t, 1, false, true)
	f.enable(t, work)
	q := f.on()
	q.Limits.AllowanceMicros = 200096
	f.set(t, q)
	v := f.stopped(t, "money_limit")
	result, _ := f.finished(t, v.LastTurn.TurnID)
	admissions := loopPaidAdmissions(t, f.service)
	status, err := f.service.ServiceStatus(t.Context(), f.origin.AgentID)
	if err != nil || status.State != "available" || len(status.Pending) != 0 || f.posts.Load() != 1 || len(admissions) != 1 || admissions[0].Quote.MaximumMicros != q.Limits.AllowanceMicros || result.Outcome != "yielded" || result.Reason != "money_limit" || v.Change.TurnsStarted != 2 || v.HeldMicros != "0" || v.SettledMicros != "120" {
		t.Fatalf("full quote guard: %+v, ending %+v, posts %d, admissions %d, service %+v: %v", v, result, f.posts.Load(), len(admissions), status, err)
	}
}

func TestTaskListTurnAndTimeLimits(t *testing.T) {
	t.Parallel()
	var advance atomic.Int64
	f := newListFixture(t, nil, func(deps *serviceDeps) {
		deps.reviewClock = func() (int64, error) { return time.Now().UnixNano() + advance.Load(), nil }
	})
	work := f.task(t, 1, false, true)
	f.enable(t, work)
	q := f.on()
	q.Limits.MaxTurns = 1
	f.set(t, q)
	v := f.stopped(t, "turn_limit")
	if v.Change.TurnsStarted != 1 || f.posts.Load() != 1 {
		t.Fatal("wrong turn count at limit", v)
	}
	// Occupy the only context until the list's deadline passes. Releasing
	// the native work wakes the scheduler without an artificial timer.
	origin := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: work.Binding.ContextID}
	grant, err := f.service.loopGrant(t.Context(), origin, "turn.start", []ledger.Resource{listTurnTarget(origin)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	turn := uuid.NewV7()
	_, err = scopedBound(t, f.service, work.Binding).StartTurn(t.Context(), TurnAdmission{CommandID: uuid.NewV7(), GrantID: grant, TurnID: turn, TaskBinding: work.TaskBinding})
	if err != nil {
		t.Fatal(err)
	}
	q = f.on()
	q.Limits.DurationNS = int64(time.Minute)
	f.set(t, q)
	advance.Add(int64(2 * time.Minute))
	_, err = f.service.EndTurn(t.Context(), TurnEnding{CommandID: uuid.NewV7(), TurnID: turn, ExpectedVersion: 1, Outcome: "released"})
	if err != nil {
		t.Fatal(err)
	}
	v = f.stopped(t, "time_limit")
	if v.Change.TurnsStarted != 0 || f.posts.Load() != 1 {
		t.Fatal("expired list started a turn", v)
	}
}

// Keep the paid call in flight until the test chooses the owner's operation.
func gatedList(t *testing.T, next func(int, []byte) listCalls) (*listFixture, LoopContextSettings, func()) {
	t.Helper()
	entered, gate := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	f := newListFixture(t, func(n int, body []byte) listCalls {
		if n == 1 {
			close(entered)
			<-gate
		}
		if next != nil {
			return next(n, body)
		}
		return nil
	}, nil)
	t.Cleanup(release)
	work := f.task(t, 1, false, true)
	f.enable(t, work)
	f.set(t, f.on())
	<-entered
	return f, work, release
}

func (f *listFixture) dispatchCount(t *testing.T, turn uuid.UUID) int {
	t.Helper()
	count := 0
	err := f.service.scan(t.Context(), 0, f.store.Durable(), func(c ledger.Commit) error {
		for _, r := range c.Records {
			if r.Type == ledger.TypeRuntimePaidDispatchIntent && r.TurnID == turn {
				count++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func TestTaskListOffAndStop(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"off", "stop"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			f, _, release := gatedList(t, func(n int, _ []byte) listCalls {
				if n == 1 {
					return turnCalls("core_status_v1", `{"schema":1,"subject":"context"}`)
				}
				return nil
			})
			id := f.status(t).LastTurn.TurnID
			out := f.command(t, action)
			atReturn := f.dispatchCount(t, id)
			release()
			result, _ := f.finished(t, id)
			v := f.stopped(t, "owner_"+action)
			if !out.TurnRunning || atReturn != 1 || v.Change.TurnsStarted != 1 {
				t.Fatalf("wrong live list at %s: %+v, intents %d", action, out, atReturn)
			}
			if action == "off" {
				if result.Outcome != "finished" || f.posts.Load() != 2 {
					t.Fatalf("off cut off the turn: %+v, posts %d", result, f.posts.Load())
				}
			} else if result.Outcome != "cancelled" || f.posts.Load() != 1 || f.dispatchCount(t, id) != atReturn {
				t.Fatalf("stop left a dispatch: %+v, posts %d", result, f.posts.Load())
			}
		})
	}
}

func TestTaskListOwnerMessageFirst(t *testing.T) {
	t.Parallel()
	var f *listFixture
	var work LoopContextSettings
	var release func()
	f, work, release = gatedList(t, func(n int, body []byte) listCalls {
		if n == 2 && !bytes.Contains(body, []byte(`Owner input:\nTake my correction.`)) {
			t.Error("automatic turn overtook the owner")
		}
		if n == 3 {
			return f.action(t, work, "submit")
		}
		return nil
	})
	msg := turnMessage(work.Binding.ContextID, "Take my correction.")
	_, err := f.view.Do(t.Context(), msg)
	var busy *BusyError
	if !errors.As(err, &busy) || busy.Reason != "continuing_turn_active" {
		t.Fatalf("message not held: %v", err)
	}
	first := f.status(t).LastTurn.TurnID
	release()
	f.finished(t, first)
	if v := f.status(t); !v.Holding || f.posts.Load() != 1 {
		t.Fatal("owner lost the floor", v)
	}
	start, err := f.view.Do(t.Context(), msg)
	if err != nil {
		t.Fatal(err)
	}
	f.finished(t, start.TurnID)
	v := f.stopped(t, "list_done")
	if v.Change.TurnsStarted != 2 || f.posts.Load() != 3 || v.SettledMicros != "240" {
		t.Fatal("continuation did not resume independently of owner spend", v)
	}
}

func TestTaskListRestartStaysPaused(t *testing.T) {
	t.Parallel()
	var f *listFixture
	var work LoopContextSettings
	entered, gate := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	f = newListFixture(t, func(n int, _ []byte) listCalls {
		if n == 1 {
			close(entered)
			<-gate
			return nil
		}
		return f.action(t, work, "submit")
	}, nil)
	t.Cleanup(release)
	work = f.task(t, 1, false, true)
	f.enable(t, work)
	q := f.on()
	first := f.set(t, q)
	<-entered
	before := f.status(t)
	reopenIntegratedFixture(t, f.turnFixture, work)
	release()
	duplicate := f.set(t, q)
	paused := f.status(t)
	if !first.ColonyUpgraded || !duplicate.ColonyUpgraded || !duplicate.Duplicate || duplicate.Receipt.EffectSequence != first.Receipt.EffectSequence || paused.Armed || paused.Change.State != "on" || paused.HeldMicros != "200096" || before.HeldMicros != paused.HeldMicros || f.posts.Load() != 1 {
		t.Fatalf("replay changed held spend or armed: before %+v paused %+v", before, paused)
	}
	f.command(t, "resume")
	v := f.stopped(t, "list_done")
	if v.LastTurn.TurnID == before.LastTurn.TurnID || v.Change.TurnsStarted != 2 || v.HeldMicros != before.HeldMicros || f.posts.Load() != 2 {
		t.Fatalf("resume reused the turn or released its hold: %+v", v)
	}
}

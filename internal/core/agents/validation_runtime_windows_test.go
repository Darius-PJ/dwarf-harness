package agents

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestValidationHook(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing_definition_%t", missing), func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int64
			var args string
			handler := func(w http.ResponseWriter, r *http.Request) {
				model, _ := turnRequest(t, r)
				w.Header().Set("Content-Type", "text/event-stream")
				if calls.Add(1) == 1 {
					fmt.Fprint(w, turnAnthropic(model, turnCalls("file_write_v1", args), ""))
				} else {
					fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
				}
			}
			f := newValidationFixture(t, []string{validationPassing}, true, handler)
			f.activate(t)
			f.finishBusyFiles(t, f.registered, bindingOf(f.origin))
			args = finishBusyWrite(f.registered.ID, "hook")
			if missing {
				digest := f.checks.Checks[0].DefiningFiles[0].SHA256.String()
				if err := os.Remove(filepath.Join(f.root, "bodies", digest[:2], digest)); err != nil {
					t.Fatal(err)
				}
			}
			f.attach(t, true)
			h := validationTerminal(t, f)
			_, turn := f.send(t)
			ended, _ := f.finished(t, turn.TurnID)
			if ended.Outcome != "finished" || calls.Load() != 2 {
				t.Fatalf("hook changed turn outcome: %+v provider_calls=%d", ended, calls.Load())
			}
			scratch, err := f.workspace.Scratch(t.Context(), f.origin.ContextID, f.registered.ID)
			if err != nil || scratch.ObservationID == (uuid.UUID{}) {
				t.Fatalf("turn did not commit the write observation: scratch=%+v err=%v", scratch, err)
			}
			f.service.mu.Lock()
			ids := []uuid.UUID{}
			for id, r := range f.service.p.validation.requests {
				if r.request.Trigger.Kind == "hook" {
					ids = append(ids, id)
				}
			}
			hookCount := len(f.service.p.validation.hooks)
			hookFailure := f.service.validation.failure
			f.service.mu.Unlock()
			if missing {
				if len(ids) != 0 || hookCount != 1 || serviceCountRecords(t, f.service, ledger.TypeValidationHookRefused) != 1 {
					t.Fatalf("missing definition: jobs=%d hook_keys=%d hook_failure=%v", len(ids), hookCount, hookFailure)
				}
				h.wait(t, 0, "hook=after_write", "reason=definition_unavailable")
			} else {
				if len(ids) != 1 || hookCount != 1 {
					t.Fatalf("hook repeated or missing: jobs=%d keys=%d hook_failure=%v", len(ids), hookCount, hookFailure)
				}
				view := validationWait(t, f, ids[0])
				if view.Gate != "passed" {
					t.Fatalf("observed tree check: %+v", view)
				}
				h.wait(t, 0, "id="+ids[0].String(), "state=finished", "required_gate=passed")
			}
			h.send(t, "/quit")
			if err := <-h.done; err != nil {
				t.Fatal(err)
			}
			before := f.store.Durable()
			if err := f.service.Close(); err != nil {
				t.Fatal(err)
			}
			f.service, _, err = Open(t.Context(), f.store, f.root, DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			if err := f.service.AttachValidations(t.Context(), ValidationOptions{Workspace: f.workspace, Capacity: &f.capacity, SeedRoot: validationSeedRoot(t)}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.ReconcileValidations(t.Context()); err != nil {
				t.Fatal(err)
			}
			if f.store.Durable() != before || calls.Load() != 2 {
				t.Fatal("reopen launched a hook or changed its completed turn")
			}
		})
	}
}

const validationBlocking = `package check
import("os"; "testing"; "time")
func TestRequired(t *testing.T) {
 if err:=os.WriteFile("entered",nil,0600);err!=nil {t.Fatal(err)}
 for { time.Sleep(time.Second) }
}
`

func validationEntered(t *testing.T, f *validationFixture, id uuid.UUID) {
	t.Helper()
	f.service.mu.Lock()
	run := f.service.p.validation.requests[id].attempts[0].queued.RunID.String()
	live := f.service.validation.live[id]
	f.service.mu.Unlock()
	runs := filepath.Join(f.root, "validation", "runs", "v"+run, "n", "runs")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	timer := time.NewTicker(20 * time.Millisecond)
	defer timer.Stop()
	for {
		if entries, err := os.ReadDir(runs); err == nil && len(entries) == 1 {
			marker := filepath.Join(runs, entries[0].Name(), "work", "s", "entered")
			if _, err := os.Stat(marker); err == nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-live.done:
			f.service.mu.Lock()
			attempt := f.service.p.validation.requests[id].clone().attempts[0]
			f.service.mu.Unlock()
			if attempt.finished != nil {
				for _, a := range attempt.finished.Artifacts {
					if a.Kind == "events" {
						data, _ := f.store.ReadBody(t.Context(), a.SHA256)
						t.Logf("events: %s", data)
					}
				}
			}
			t.Fatalf("attempt ended before entering required test: %+v", attempt.finished)
		case <-timer.C:
		}
	}
}

func TestValidationCancelOnStarted(t *testing.T) {
	t.Parallel()
	f := newValidationFixture(t, []string{validationPassing}, false, nil)
	f.activate(t)
	own := f.observe(t, f.origin)
	var suspended atomic.Int64
	f.service.deps.validationStarted = func(pid int, cancel context.CancelFunc) {
		suspended.Store(int64(pid))
		cancel()
	}
	f.attach(t, true)
	args := session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: own.ID}}
	result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", args))
	if err != nil {
		t.Fatal(err)
	}
	id := result.Data.(session.ValidationView).ValidationID
	s := f.service
	s.mu.Lock()
	live := s.validation.live[id]
	s.mu.Unlock()
	if live != nil {
		select {
		case <-live.done:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	s.mu.Lock()
	r := s.p.validation.requests[id].clone()
	free := s.validation.live[id] == nil && s.validation.reconciled && s.validation.recoveryPending == 0
	failure := s.validation.failure
	s.mu.Unlock()
	a := r.attempts[0]
	finish := a.finished
	if !free || failure != nil || r.ending == nil || r.ending.Outcome != "cancelled" || !a.closed || finish == nil || finish.Reason != "cancelled" || finish.Execution == nil || finish.Execution.Sandbox != "not_run" || suspended.Load() == 0 || finish.RootPID != suspended.Load() || !finish.IOJoined || finish.ClosureProof != "live" || finish.InputIntegrity != "unavailable" {
		t.Fatalf("suspended cancellation: free=%t err=%v ending=%+v finish=%+v", free, failure, r.ending, finish)
	}
	if _, err := os.Lstat(validationRunRoot(s.validation, r.request, a)); !os.IsNotExist(err) {
		t.Fatalf("closed attempt not retired: %v", err)
	}
}

func TestValidationQueue(t *testing.T) {
	t.Parallel()
	f := newValidationFixture(t, []string{validationBlocking}, false, nil)
	f.activate(t)
	own := f.observe(t, f.origin)
	f.attach(t, true)
	args := session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: own.ID}}
	command := validationCommand(f.origin.ContextID, "validation.request", args)
	result, err := f.view.Do(t.Context(), command)
	if err != nil {
		t.Fatal(err)
	}
	id := result.Data.(session.ValidationView).ValidationID
	validationEntered(t, f, id)
	before := f.store.Durable()
	busy, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", args))
	var refusal *ValidationRefusal
	if !errors.As(err, &refusal) || refusal.Class != "busy" || f.store.Durable() != before {
		t.Fatalf("full queue allocated work: %+v %v", busy, err)
	}
	retry, err := f.view.Do(t.Context(), command)
	if err != nil || retry.Data.(session.ValidationView).ValidationID != id || f.store.Durable() != before {
		t.Fatalf("retry consumed a slot: %+v %v", retry, err)
	}
	cancel := validationCommand(f.origin.ContextID, "validation.cancel", session.ValidationCancel{ValidationID: id})
	if _, err := f.view.Do(t.Context(), cancel); err != nil {
		t.Fatal(err)
	}
	view := validationWait(t, f, id)
	if view.State != "cancelled" {
		t.Fatalf("cancelled process: %+v", view)
	}
	before = f.store.Durable()
	if _, err := f.view.Do(t.Context(), cancel); err != nil || f.store.Durable() != before {
		t.Fatalf("cancel retry appended: %v", err)
	}
	var stopping, finished, ended uint64
	err = f.service.scan(t.Context(), 0, before, func(c ledger.Commit) error {
		for _, r := range c.Records {
			switch r.Type {
			case ledger.TypeValidationRequestChanged:
				p, e := ledger.DecodeValidationRequestChanged(r.Payload)
				if e != nil {
					return e
				}
				if p.ValidationID == id && p.State == "stopping" {
					stopping = r.Seq
				}
			case ledger.TypeValidationAttemptFinished:
				p, e := ledger.DecodeValidationAttemptFinished(r.Payload)
				if e != nil {
					return e
				}
				if p.ValidationID == id {
					finished = r.Seq
				}
			case ledger.TypeValidationRequestEnded:
				p, e := ledger.DecodeValidationRequestEnded(r.Payload)
				if e != nil {
					return e
				}
				if p.ValidationID == id {
					ended = r.Seq
				}
			}
		}
		return nil
	})
	if err != nil || stopping == 0 || stopping >= finished || finished >= ended {
		t.Fatalf("stop/close ordering: stop=%d finish=%d end=%d %v", stopping, finished, ended, err)
	}
}

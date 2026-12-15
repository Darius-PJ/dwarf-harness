package agents

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestMidTurnChecksPriority(t *testing.T) {
	t.Parallel()
	var arguments [5]string
	var calls [5]int
	var callsMu sync.Mutex
	var launches atomic.Int64
	notices := make(chan midTurnNativeNotice, 3)
	f := newValidationFixture(t, []string{midTurnHeld, validationPassing}, false, func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		index := -1
		for i := range arguments {
			if bytes.Contains(raw, fmt.Appendf(nil, "priority_context_%d", i)) {
				index = i
				break
			}
		}
		if index < 0 {
			t.Error("provider call has no synthetic context label")
			http.Error(w, "missing context", 500)
			return
		}
		callsMu.Lock()
		calls[index]++
		first := calls[index] == 1
		callsMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if first {
			fmt.Fprint(w, turnAnthropic(model, turnCalls("checks_run_v1", arguments[index]), ""))
		} else {
			fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
		}
	})
	f.capacity.Validation.QueuedJobs = 5
	f.capacity.Validation.MidTurnChecks = midTurnBounds(8, 1800000)
	f.activate(t)
	second := midTurnSecondWorkspace(t, f)
	observed := second.observe(t, f.origin)
	settings := []LoopContextSettings{f.setting}
	grants := []uuid.UUID{midTurnGrant(t, f, f.setting.Binding, f.registered.ID)}
	for i := 1; i < 5; i++ {
		setting := f.contextSetting(t, registerPrivate(t, f.service, 1200+10*i))
		settings = append(settings, setting)
		grants = append(grants, midTurnGrant(t, f, setting.Binding, f.registered.ID))
	}
	capacity := paidPhysicalCapacity()
	capacity.TurnSlots, capacity.BufferBytes, capacity.MaxOperationBytes = 5, 512<<20, 4<<20
	scope := ledger.ScopeKey{Kind: "colony"}
	if _, err := f.service.ConfigureCapacity(t.Context(), bindingOf(f.origin), CapacitySpec{CommandID: uuid.NewV7(), ExpectedVersion: uint64(f.service.p.book.accounts[scope].version), Scope: scope, Limits: capacity}); err != nil {
		t.Fatal(err)
	}
	for i := range arguments {
		arguments[i] = midTurnArguments(f.registered.ID, i == 0)
	}
	f.service.deps.midTurnStarted = func(run uuid.UUID, ordinal int64, pid int) {
		launches.Add(1)
		notices <- midTurnNativeNotice{run, ordinal, pid}
	}
	midTurnEnable(t, f, validationSeedRoot(t), settings[1:]...)
	views := []session.Session{f.view}
	for _, setting := range settings[1:] {
		view, err := f.service.OpenSession(t.Context(), setting.Binding)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(view.Close)
		views = append(views, view)
	}
	starts := make([]session.CommandResult, 5)
	runs := make([]*midTurnRun, 5)
	for i := range starts {
		var err error
		starts[i], err = views[i].Do(t.Context(), turnMessage(settings[i].Binding.ContextID, fmt.Sprintf("priority_context_%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		runs[i] = midTurnForTurn(t, f, starts[i].TurnID)
		if i == 0 {
			first := midTurnNative(t, notices)
			if first.run != runs[0].request.RunID || first.ordinal != 1 {
				t.Fatal("initial run did not start its first declared check")
			}
		}
	}
	f.service.mu.Lock()
	full := len(f.service.validation.pending) == 5 && len(f.service.validation.live) == 1
	f.service.mu.Unlock()
	if !full {
		t.Fatal("priority precondition: mid-turn window is not full")
	}
	command := validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: second.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: observed.ID}})
	accepted, err := f.view.Do(t.Context(), command)
	if err != nil {
		t.Fatalf("full mid-turn window denied owner validation: %v", err)
	}
	highID := accepted.Data.(session.ValidationView).ValidationID
	// The earliest waiter is revoked before the high request can run. It must
	// be declined at capture after that request ends, leaving the next waiter
	// as the row's second and final native mid-turn launch.
	f.revoke(t, grants[1])
	midTurnReleaseHeld(t, f, midTurnNativeNotice{run: runs[0].request.RunID, ordinal: 1})
	firstEnd, _ := f.finished(t, starts[0].TurnID)
	runs[0] = midTurnCopy(t, f.service, runs[0].request.RunID)
	if firstEnd.Outcome != "finished" || runs[0].ending.Reason != "checks_priority_waiting" || len(runs[0].ending.NotRunCheckIDs) != 1 || runs[0].ending.NotRunCheckIDs[0] != "second" || runs[0].attempts[0].finish.Outcome != "passed" || runs[0].attempts[1].start != nil {
		midTurnLogFailure(t, f, runs[0])
		t.Fatalf("high priority did not cut just the suffix: %+v", runs[0].ending)
	}
	high := validationWait(t, f, highID)
	if high.Gate != "passed" {
		t.Fatalf("real owner validation failed: %+v", high)
	}
	_, revokedEvents := f.finishedFor(t, views[1], starts[1].TurnID)
	runs[1] = midTurnCopy(t, f.service, runs[1].request.RunID)
	if runs[1].ending.Outcome != "unavailable" || runs[1].ending.Reason != "checks_read_scope" || runs[1].capture != nil || runs[1].attempts[0].start != nil || len(runs[1].ending.NotRunCheckIDs) != 1 || runs[1].ending.NotRunCheckIDs[0] != "first" {
		t.Fatalf("revoked waiter captured or ran: %+v", runs[1])
	}
	denied := false
	for _, event := range revokedEvents {
		if result, ok := event.Data.(ledger.RuntimeToolResult); ok {
			denied = result.Outcome == "denied" && result.EffectReceiptSequence == runs[1].endingReceipt
		}
	}
	if !denied {
		t.Fatal("revoked disclosure lost the actual ending receipt")
	}
	if _, err := os.Stat(filepath.Join(f.root, "validation", "runs", "m"+runs[1].request.RunID.String())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revoked waiter left a capture root: %v", err)
	}
	third := midTurnNative(t, notices)
	if third.run != runs[2].request.RunID || third.ordinal != 1 {
		t.Fatalf("oldest eligible waiter was bypassed: %+v", third)
	}
	var highStart, highEnd, waiterStart uint64
	if err := f.service.scan(t.Context(), 0, f.store.Durable(), func(commit ledger.Commit) error {
		for _, record := range commit.Records {
			switch record.Type {
			case ledger.TypeValidationMidTurnCheckStarted:
				value, err := ledger.DecodeValidationMidTurnCheckStarted(record.Payload)
				if err != nil {
					return err
				}
				if value.RunID == runs[2].request.RunID {
					waiterStart = record.Seq
				}
			case ledger.TypeValidationAttemptStarted:
				value, err := ledger.DecodeValidationAttemptStarted(record.Payload)
				if err != nil {
					return err
				}
				if value.ValidationID == highID {
					highStart = record.Seq
				}
			case ledger.TypeValidationRequestEnded:
				value, err := ledger.DecodeValidationRequestEnded(record.Payload)
				if err != nil {
					return err
				}
				if value.ValidationID == highID {
					highEnd = record.Seq
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	runs[2] = midTurnCopy(t, f.service, runs[2].request.RunID)
	if highStart <= uint64(runs[0].endingReceipt) || highEnd <= highStart || waiterStart <= highEnd || runs[1].endingReceipt <= int64(highEnd) {
		t.Fatalf("priority order: first_end=%d high_start=%d high_end=%d revoked_end=%d waiter_start=%d", runs[0].endingReceipt, highStart, highEnd, runs[1].endingReceipt, waiterStart)
	}
	// Keep the last launched check held until every remaining queued turn has
	// its stop. Cancelling it afterwards cannot accidentally launch a fourth.
	for _, i := range []int{3, 4, 2} {
		_, err := views[i].Do(t.Context(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: settings[i].Binding.ContextID, Operation: "turn.cancel", Arguments: session.TurnCancel{TurnID: starts[i].TurnID}})
		if err != nil {
			t.Fatal(err)
		}
		f.finishedFor(t, views[i], starts[i].TurnID)
		run := midTurnCopy(t, f.service, runs[i].request.RunID)
		if run.ending == nil || run.ending.Outcome != "cancelled" || i != 2 && (run.capture != nil || run.attempts[0].start != nil) {
			t.Fatalf("stop did not drain the selected turn: %+v", run)
		}
	}
	if launches.Load() != 2 || serviceCountRecords(t, f.service, ledger.TypeValidationAttemptStarted) != 1 {
		t.Fatalf("priority row exceeded its three launches: native=%d", launches.Load())
	}
	t.Log("real_check_launches=3 (2 mid-turn, 1 landing)")
}

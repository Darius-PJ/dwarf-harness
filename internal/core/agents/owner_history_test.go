package agents

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestAbsentContinuationHistoryRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bound, release := make(chan uuid.UUID, 1), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, turnAnthropic(model, nil, "Recovered answer."))
	}, func(deps *serviceDeps) {
		deps.afterLoopCommit = func(receipt ledger.RuntimeLoopReceipt) {
			if receipt.Submission.Operation == "loop.bind" {
				bound <- receipt.Submission.TurnID
				<-release
			}
		}
	})
	t.Cleanup(free)
	f.enable(t)
	done := make(chan error, 1)
	go func() {
		_, err := f.view.Do(ctx, turnMessage(f.origin.ContextID, "history request"))
		done <- err
	}()
	var turn uuid.UUID
	select {
	case turn = <-bound:
	case err := <-done:
		t.Fatalf("message.send returned before binding: %v", err)
	}

	// This reader has accepted loop.bind but no owner.initialize. A missing
	// directory must not turn that legitimate absence into an invalid record
	// while refresh installs the writer's subsequent continuation commits.
	observer, _, err := Open(ctx, f.store, f.root, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	damageHistoryCache(observer, "disabled")
	free()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if result, _ := f.finished(t, turn); result.Outcome != "finished" {
		t.Fatalf("writer did not finish the turn: %+v", result)
	}

	snapshot, err := observer.ServiceStatusSnapshot(ctx)
	if err != nil {
		_, nextErr := observer.ServiceStatus(ctx, f.origin.AgentID)
		t.Fatalf("refresh rejected a sound continuation history: %v; subsequent query: %v", err, nextErr)
	}
	if snapshot.ThroughSequence != f.store.Durable() {
		t.Fatalf("snapshot missed committed turn history: got %d, want %d", snapshot.ThroughSequence, f.store.Durable())
	}
	owner, err := observer.currentContinuation(ctx, f.origin, turn)
	if err != nil || owner.Snapshot.State != "terminal" {
		t.Fatalf("refreshed continuation lost its terminal state: %+v, %v", owner, err)
	}
}

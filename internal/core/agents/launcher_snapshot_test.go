package agents

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestAuthorizedViewSnapshot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	turnB := uuid.NewV7()
	bound, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	var posts atomic.Int64
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		posts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, turnAnthropic(model, nil, "Snapshot answer."))
	}, func(deps *serviceDeps) {
		deps.afterLoopCommit = func(receipt ledger.RuntimeLoopReceipt) {
			if receipt.Submission.Operation == "loop.bind" && receipt.Submission.TurnID == turnB {
				close(bound)
				<-release
			}
		}
	})
	t.Cleanup(free)
	f.enable(t)
	view := f.view.(*loopSession)
	_, startA := f.send(t)
	resultA, eventsA := f.finished(t, startA.TurnID)
	if resultA.Outcome != "finished" || posts.Load() != 1 {
		t.Fatalf("turn A did not finish once: %+v posts=%d", resultA, posts.Load())
	}
	var endingA uint64
	for _, event := range eventsA {
		if event.Type == "turn.finished" {
			endingA = event.Sequence
		}
	}
	commandB := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: f.origin.ContextID, Operation: "message.send", Arguments: session.MessageSend{TurnID: turnB, Text: "Second snapshot turn."}}
	sent := make(chan error, 1)
	go func() { _, err := f.view.Do(ctx, commandB); sent <- err }()
	select {
	case <-bound:
	case err := <-sent:
		t.Fatalf("turn B did not stop at its binding: %v", err)
	}
	head := f.store.Durable()
	snapshot, err := view.Snapshot(ctx)
	if err != nil || snapshot.ThroughSequence != head || len(snapshot.Contexts) != 1 {
		t.Fatalf("bound snapshot: %+v %v", snapshot, err)
	}
	row := snapshot.Contexts[0]
	if row.AgentID != f.origin.AgentID || row.ExecutionSessionID != f.origin.SessionID || row.ContextID != f.origin.ContextID || row.Title != f.setting.DisplayTitle || row.View.ContextID != row.ContextID || row.View.ThroughSequence != head {
		t.Fatalf("snapshot lost its bound origin or height: %+v", row)
	}
	if len(row.View.Turns) != 1 || row.View.Turns[0].TurnID != turnB || row.View.Turns[0].BoundSequence == 0 || row.View.Turns[0].BoundSequence > head || row.View.Turns[0].Result != nil {
		t.Fatalf("snapshot did not retain bound turn B: %+v", row.View.Turns)
	}
	if row.LastTurn == nil || row.LastTurn.TurnID != startA.TurnID || row.LastTurn.Sequence != endingA || !reflect.DeepEqual(row.LastTurn.Result, resultA) {
		t.Fatalf("snapshot lost turn A's ending: %+v", row.LastTurn)
	}
	if f.store.Durable() != head || posts.Load() != 1 {
		t.Fatal("snapshot appended or dispatched work")
	}

	// The bound turn has no owner yet, so status needs a historical fold.
	// Finish that same turn while the capture's cold round is unlocked.
	damageHistoryCache(f.service, "empty")
	arrived, resume := stopColdHistory(f.service, needCommit)
	defer resume()
	type answer struct {
		snapshot session.Snapshot
		err      error
	}
	captured := make(chan answer, 1)
	go func() { value, err := view.Snapshot(ctx); captured <- answer{value, err} }()
	select {
	case <-arrived:
	case got := <-captured:
		t.Fatalf("capture did not enter its unlocked history round: %+v %v", got.snapshot, got.err)
	}
	free()
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	resultB, _ := f.finished(t, turnB)
	if resultB.Outcome != "finished" || posts.Load() != 2 {
		t.Fatalf("turn B did not finish once: %+v posts=%d", resultB, posts.Load())
	}
	page, err := f.view.Since(ctx, snapshot.ThroughSequence, 128)
	if err != nil {
		t.Fatal(err)
	}
	var endingB uint64
	endings := 0
	for _, event := range page.Events {
		if event.Sequence <= snapshot.ThroughSequence {
			t.Fatalf("tail repeated the captured prefix: %+v", event)
		}
		if _, ok := event.Data.(ledger.RuntimeTurnResult); ok {
			if event.TurnID != turnB {
				t.Fatalf("tail repeated another turn's ending: %+v", event)
			}
			endings++
			endingB = event.Sequence
		}
	}
	if endings != 1 || page.ThroughSequence != f.store.Durable() {
		t.Fatalf("tail did not deliver B's ending once: %+v endings=%d", page, endings)
	}
	resume()
	got := <-captured
	if got.err != nil || got.snapshot.ThroughSequence != page.ThroughSequence || len(got.snapshot.Contexts) != 1 {
		t.Fatalf("capture retained the old height: %+v %v", got.snapshot, got.err)
	}
	row = got.snapshot.Contexts[0]
	if row.View.ThroughSequence != got.snapshot.ThroughSequence || len(row.View.Turns) != 0 || row.LastTurn == nil || row.LastTurn.TurnID != turnB || row.LastTurn.Sequence != endingB || !reflect.DeepEqual(row.LastTurn.Result, resultB) {
		t.Fatalf("capture mixed its old head with the new ending: %+v", row)
	}
	status, err := f.view.Do(ctx, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: f.origin.ContextID, Operation: "context.status", Arguments: session.ContextStatus{}})
	if err != nil || !reflect.DeepEqual(status.Data, row.View) {
		t.Fatalf("capture differs from status at the same head: %+v %+v %v", row.View, status.Data, err)
	}
	empty, err := f.view.Since(ctx, got.snapshot.ThroughSequence, 128)
	if err != nil || len(empty.Events) != 0 || empty.ThroughSequence != got.snapshot.ThroughSequence || posts.Load() != 2 {
		t.Fatalf("catch-up repeated the captured ending or dispatched: %+v %v posts=%d", empty, err, posts.Load())
	}

	f.service.mu.Lock()
	authority := uint64(f.service.p.authority)
	f.service.mu.Unlock()
	if _, err := f.service.RevokeGrant(ctx, bindingOf(f.origin), GrantRevocation{CommandID: uuid.NewV7(), RevokeGrantID: f.privateGrant, ExpectedVersion: 1, ExpectedAuthorityVersion: authority}); err != nil {
		t.Fatal(err)
	}
	head = f.store.Durable()
	denied, err := view.Snapshot(ctx)
	if err != nil || denied.ThroughSequence != head || len(denied.Contexts) != 1 {
		t.Fatalf("revocation removed the context row: %+v %v", denied, err)
	}
	row = denied.Contexts[0]
	if row.ContextID != f.origin.ContextID || len(row.View.Turns) != 0 || row.LastTurn != nil || row.View.Eligibility == nil || row.View.Service == nil {
		t.Fatalf("revoked inspection retained turn facts or lost safe context state: %+v", row)
	}
	if posts.Load() != 2 || f.store.Durable() != head {
		t.Fatal("revoked snapshot appended or dispatched work")
	}
}

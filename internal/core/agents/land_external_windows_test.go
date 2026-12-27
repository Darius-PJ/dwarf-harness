package agents_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// Run the real host in this process so the lookup test can hold its context gate.
func startLandingHost(t *testing.T, f agents.TerminalHostFixture) (*agents.Service, func()) {
	t.Helper()
	h, failure := host.NewCandidate(f.Root)
	if failure != nil {
		t.Fatal(failure)
	}
	var service *agents.Service
	bindings := func(ctx context.Context, s *agents.Service, settings terminal.Settings) (terminal.Settings, error) {
		service = s
		return f.Bindings(ctx, s, settings)
	}
	if failure := h.Start(t.Context(), host.Configuration{Load: f.Load(), Bindings: bindings}); failure != nil {
		t.Fatal(failure)
	}
	stop := sync.OnceFunc(func() {
		h.ShutdownSignal()
		if err := h.Wait(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return service, stop
}

func landRead(id uuid.UUID, attempt *session.PromotionAttempt) session.Command {
	return session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: id, Operation: "promotion.prepare", Arguments: session.PromotionPrepare{Attempt: attempt}}
}

func landPrepare(t *testing.T, view session.Session, id uuid.UUID, attempt *session.PromotionAttempt) session.PromotionPrepareResult {
	t.Helper()
	result, err := view.Do(t.Context(), landRead(id, attempt))
	if err != nil {
		t.Fatal(err)
	}
	p := result.Data.(session.PromotionPrepareResult)
	if p.ScratchState != "one" || p.Target == nil {
		t.Fatalf("missing landing target: %+v", p)
	}
	return p
}

func landRequest(id uuid.UUID, p session.PromotionPrepareResult, idle bool) session.Command {
	return session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: id, Operation: "promotion.request",
		Expected:  &session.ExpectedEntity{Kind: "context", ID: id, Revision: p.ContextRevision},
		Arguments: session.PromotionRequest{WorkspaceID: p.Target.WorkspaceID, Head: p.Target.Head, RestartFrom: p.Target.RestartFrom, RequireIdle: idle}}
}

func waitLanding(t *testing.T, view session.Session, ready func() bool) {
	t.Helper()
	var cursor uint64
	for {
		page, err := view.Since(t.Context(), cursor, 128)
		if err != nil {
			t.Fatal(err)
		}
		if ready() {
			return
		}
		cursor = page.ThroughSequence
		<-page.Wake
	}
}

func TestPromotionLandGuard(t *testing.T) {
	t.Parallel()
	provider := &terminalProvider{calls: make(chan *terminalStream, 1)}
	f := agents.NewLandingFixture(t, provider.serve)
	startLandingHost(t, f)
	client, _, rows := terminalClient(t, t.Context(), f)
	view := client.Open(rows)
	t.Cleanup(view.Close)
	a, b := f.Settings.Contexts[0].ContextID, f.Settings.Contexts[1].ContextID
	before := landPrepare(t, view, a, nil)
	turn := uuid.NewV7()
	message := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: a, Operation: "message.send",
		Expected:  &session.ExpectedEntity{Kind: "context", ID: a, Revision: before.ContextRevision},
		Arguments: session.MessageSend{TurnID: turn, Text: "Hold this turn until released."}}
	if _, err := view.Do(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	stream := <-provider.calls
	finish := sync.OnceFunc(func() { close(stream.finish) })
	t.Cleanup(finish)
	active := landPrepare(t, view, a, nil)
	if !active.Working {
		t.Fatal("held turn reported idle")
	}
	guarded := landRequest(a, active, true)
	_, _, height := agents.TerminalRequestRecords(t, f, guarded.CommandID, turn)
	_, err := view.Do(t.Context(), guarded)
	var refusal *launcherclient.Refusal
	if !errors.As(err, &refusal) || refusal.Code != launcher.Busy || refusal.Reason != "land_turn_active" {
		t.Fatalf("held turn: %+v", refusal)
	}
	if _, _, after := agents.TerminalRequestRecords(t, f, guarded.CommandID, turn); after != height {
		t.Fatalf("guarded refusal moved ledger from %d to %d", height, after)
	}

	other := landPrepare(t, view, b, nil)
	request := landRequest(b, other, true)
	if result, err := view.Do(t.Context(), request); other.Working || err != nil || result.Outcome != "accepted" || result.ReceiptSequence == 0 {
		t.Fatalf("held turn blocked another context: %+v %+v %v", other, result, err)
	}
	if next := landPrepare(t, view, b, nil); next.Target.Head != request.CommandID {
		t.Fatalf("next landing omitted admitted head: %+v", next.Target)
	}
	waitLanding(t, view, func() bool { return !landPrepare(t, view, b, nil).LandingRunning })
	if result, err := view.Do(t.Context(), landRequest(a, active, false)); err != nil || result.Outcome != "accepted" || result.ReceiptSequence == 0 {
		t.Fatalf("unguarded admission during turn: %+v %v", result, err)
	}
	select {
	case stream.chunks <- "Done.":
	case <-stream.done:
		t.Fatal("held turn ended before release")
	}
	finish()
	var after session.PromotionPrepareResult
	waitLanding(t, view, func() bool {
		after = landPrepare(t, view, a, nil)
		return !after.Working && !after.LandingRunning
	})
	stale := landRequest(a, after, true)
	stale.Expected.Revision = before.ContextRevision
	if _, err := view.Do(t.Context(), stale); !errors.As(err, &refusal) || refusal.Code != launcher.StaleRevision {
		t.Fatalf("old preparation survived a completed turn: %v", err)
	}
}

func TestPromotionLandLookup(t *testing.T) {
	t.Parallel()
	f := agents.NewLandingFixture(t, nil)
	service, stop := startLandingHost(t, f)
	a, b := f.Settings.Contexts[0].ContextID, f.Settings.Contexts[1].ContextID
	source, _, rows := terminalClient(t, t.Context(), f)
	original := source.Open(rows)
	t.Cleanup(original.Close)
	observer, _, rows := terminalClient(t, t.Context(), f)
	view := observer.Open(rows)
	t.Cleanup(view.Close)
	p := landPrepare(t, original, a, nil)
	request := landRequest(a, p, true)
	attempt := &session.PromotionAttempt{RequestID: request.CommandID, ConnectionID: source.Welcome.ConnectionID}

	// Bind a different ID but fail before admission. The binding is not a receipt.
	p.Target.Head = uuid.NewV7()
	stale := landRequest(a, p, true)
	var refusal *launcherclient.Refusal
	if _, err := original.Do(t.Context(), stale); !errors.As(err, &refusal) || refusal.Reason != "land_changed" {
		t.Fatalf("stale predecessor: %v, %+v", err, refusal)
	}
	refused := &session.PromotionAttempt{RequestID: stale.CommandID, ConnectionID: source.Welcome.ConnectionID}
	release := f.HoldLanding(t, service)
	finished := make(chan error, 1)
	go func() {
		_, err := original.Do(t.Context(), request)
		finished <- err
	}()
	waitLanding(t, view, func() bool {
		bindings, _, _ := agents.TerminalRequestRecords(t, f, request.CommandID, uuid.UUID{})
		return bindings == 1
	})
	source.Close()
	if err := <-finished; err == nil {
		t.Fatal("blocked submission received an answer")
	}
	if got := landPrepare(t, view, a, attempt); got.AttemptState != "deciding" {
		t.Fatalf("lost connection with worker still alive: %+v", got)
	}
	release()
	waitLanding(t, view, func() bool {
		got := landPrepare(t, view, a, attempt)
		return got.AttemptState != "deciding" && !got.LandingRunning
	})
	if got := landPrepare(t, view, a, attempt); got.AttemptState != "admitted" {
		t.Fatalf("released submission: %+v", got)
	}
	if _, err := view.Do(t.Context(), landRead(b, attempt)); !errors.As(err, &refusal) || refusal.Code != launcher.Unauthorized {
		t.Fatalf("foreign receipt lookup: %v", err)
	}
	observer.Close()
	stop()
	// The original credential was already revoked on the first start.
	f.Settings.CredentialBindings[0].RevokePreviousVersion = uuid.UUID{}
	startLandingHost(t, f)
	restarted, _, rows := terminalClient(t, t.Context(), f)
	fresh := restarted.Open(rows)
	t.Cleanup(fresh.Close)
	if got := landPrepare(t, fresh, a, refused); got.AttemptState != "not_admitted" {
		t.Fatalf("refused request after worker drain: %+v", got)
	}
	if got := landPrepare(t, fresh, a, attempt); got.AttemptState != "admitted" || got.Target.Head != request.CommandID {
		t.Fatalf("lost admission after restart: %+v", got)
	}
	if count := agents.PromotionTerminalRecords(t, f)[ledger.TypePromotionReceipt]; count != 1 {
		t.Fatalf("lost answer produced %d receipts", count)
	}
}

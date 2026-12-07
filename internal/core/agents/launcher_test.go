package agents

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func launcherPrincipal() ledger.LauncherPrincipal {
	uid := int64(1)
	return ledger.LauncherPrincipal{Kind: "unix_uid", UID: &uid}
}

func launcherMessage(t *testing.T, f *turnFixture) ledger.LauncherMeaning {
	t.Helper()
	result, err := f.view.Do(context.Background(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: f.origin.ContextID, Operation: "context.status", Arguments: session.ContextStatus{}})
	if err != nil {
		t.Fatal(err)
	}
	return ledger.LauncherMeaning{Version: ledger.LauncherMeaningVersion, Origin: f.origin, CommandID: uuid.NewV7(), Operation: "message.send", Expected: ledger.LauncherTarget{Kind: "context", ID: f.origin.ContextID, Revision: int64(result.Data.(session.ContextView).Revision)}, Arguments: ledger.LauncherMessageSend{TurnID: uuid.NewV7(), Text: "Perform the bounded launcher task."}}
}

func TestLauncherSubmit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var posts atomic.Int32
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		model, _ := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, turnAnthropic(model, nil, "launcher completed"))
	}, nil)
	f.enable(t)
	request := launcherMessage(t, f)
	before := f.store.Durable()
	result, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), request)
	if err != nil || result.State != "resolved" || result.Outcome != "applied" || result.BindingSequence <= before || result.ReceiptSequence <= result.BindingSequence || result.EffectSequence <= result.BindingSequence {
		t.Fatal("message was not bound and applied", result, err)
	}
	f.finished(t, request.Arguments.(ledger.LauncherMessageSend).TurnID)
	through := f.store.Durable()
	retry, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), request)
	if err != nil || retry != result || f.store.Durable() != through {
		t.Fatal("retry did not return the original native receipt", retry, err)
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := Open(ctx, f.store, f.root, f.service.limits)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	retry, err = reopened.SubmitLauncher(ctx, launcherPrincipal(), request)
	if err != nil || retry != result || f.store.Durable() != through {
		t.Fatal("reopened retry did not retain the result", retry, err)
	}
	if posts.Load() != 1 || eligibilityCount(t, reopened, before, ledger.TypeRuntimeWorkAdmitted) != 1 || eligibilityCount(t, reopened, before, ledger.TypeLauncherCommandBound) != 1 {
		t.Fatal("retry repeated admission or provider work")
	}
}

func TestLauncherSubmitRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	arrived, release := make(chan struct{}), make(chan struct{})
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		close(arrived)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, turnAnthropic(model, nil, "completed"))
	}, nil)
	defer close(release)
	f.enable(t)
	request := launcherMessage(t, f)
	stale := request
	stale.CommandID = uuid.NewV7()
	stale.Expected.Revision++
	before := f.store.Durable()
	if _, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), stale); !errors.Is(err, ErrRevision) || f.store.Durable() != before {
		t.Fatal("stale message admitted work", err)
	}
	if _, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), request); err != nil {
		t.Fatal(err)
	}
	<-arrived
	changed := request
	args := request.Arguments.(ledger.LauncherMessageSend)
	args.Text = "different request"
	changed.Arguments = args
	before = f.store.Durable()
	if _, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), changed); !errors.Is(err, ErrCommandMismatch) || f.store.Durable() != before {
		t.Fatal("changed meaning was not refused without append", err)
	}
	if _, err := f.service.EndTurn(ctx, TurnEnding{CommandID: request.CommandID, TurnID: args.TurnID, ExpectedVersion: 1, Outcome: "released"}); err == nil || f.store.Durable() != before {
		t.Fatal("promised request ID was accepted by an unrelated native command", err)
	}
	owner, err := f.service.currentContinuation(ctx, f.origin, args.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	cancel := ledger.LauncherMeaning{Version: ledger.LauncherMeaningVersion, Origin: f.origin, CommandID: uuid.NewV7(), Operation: "turn.cancel", Expected: ledger.LauncherTarget{Kind: "continuation", ID: args.TurnID, Revision: owner.Snapshot.Version + 1}, Arguments: ledger.LauncherTurnCancel{TurnID: args.TurnID}}
	before = f.store.Durable()
	if _, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), cancel); !errors.Is(err, ErrRevision) || f.store.Durable() != before {
		t.Fatal("wrong owner version was not refused", err)
	}
	cancel.CommandID = uuid.NewV7()
	cancel.Expected.Revision = owner.Snapshot.Version
	accepted, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), cancel)
	if err != nil || accepted.Outcome != "accepted" {
		t.Fatal("live cancellation was not accepted", accepted, err)
	}
	f.finished(t, args.TurnID)
	cancel.CommandID = uuid.NewV7()
	late, err := f.service.SubmitLauncher(ctx, launcherPrincipal(), cancel)
	if err != nil || late.Outcome != "too_late" {
		t.Fatal("ended turn cancellation was not too late", late, err)
	}
}

func TestLauncherHeldAgent(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	f := newTurnFixture(t, "anthropic", func(http.ResponseWriter, *http.Request) { posts.Add(1) }, nil)
	f.enable(t)
	request := launcherMessage(t, f)
	holdEligibility(t, f.service, f.origin.AgentID)
	before := f.store.Durable()
	result, err := f.service.SubmitLauncher(context.Background(), launcherPrincipal(), request)
	var held *EligibilityHeldError
	if !errors.As(err, &held) || held.EligibilityView.State == "" || result.BindingSequence != 0 || f.store.Durable() != before || posts.Load() != 0 {
		t.Fatal("held agent crossed launcher admission", result, err)
	}
}

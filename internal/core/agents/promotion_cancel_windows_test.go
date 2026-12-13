package agents

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestPromotionCancellation(t *testing.T) {
	t.Parallel()
	t.Run("before_intent", func(t *testing.T) {
		t.Parallel()
		source, calls := promotionCheckBarrier(t)
		f := newPromotionFixture(t, []string{source, validationPassing})
		foreign := createPrivate(t, f.service, bindingOf(f.origin), 29000)
		other := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: foreign.ContextID}
		f.edit(t, f.origin, "subject.go", "package check\n// cancelled\n")
		f.edit(t, other, "other.go", "package check\n// survivor\n")
		baseline := promotionMainRef(t, f.registered.CommonDir)
		a := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
		_ = promotionNextCheck(t, f, calls, a.CommandID)
		validationID := promotionValidationID(t, f, a.CommandID)
		f.service.mu.Lock()
		live := f.service.validation.live[validationID]
		f.service.mu.Unlock()
		f.edit(t, f.origin, "child.go", "package check\n// cancelled suffix\n")
		child := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID, Head: a.CommandID})
		b := f.submit(t, other, session.PromotionRequest{WorkspaceID: f.registered.ID})
		command := validationCommand(f.origin.ContextID, "promotion.cancel", session.PromotionCancel{RequestID: a.CommandID})
		result, err := f.view.Do(t.Context(), command)
		if err != nil || result.Outcome != "cancelled" {
			t.Fatalf("pre-intent cancellation: %+v %v", result, err)
		}
		promotionWaitSignal(t, live.done, "cancelled validation closure", promotionBarrierTimeout)
		f.service.mu.Lock()
		run := f.service.p.validation.requests[validationID].clone()
		f.service.mu.Unlock()
		if run.ending == nil || run.ending.Outcome != "cancelled" || run.ending.Reason != "promotion_cancelled" || run.attempts[0].finished == nil || !run.attempts[0].finished.TreeClosed || !run.attempts[0].finished.IOJoined || !run.attempts[0].finished.RootExited {
			t.Fatalf("cancelled promotion lacks a durable closed run: %+v", run)
		}
		childView := f.wait(t, child.CommandID, true)
		f.service.mu.Lock()
		childValidation := f.service.p.promotions[child.CommandID].validationID
		f.service.mu.Unlock()
		if childView.State != "dependency_failed" || childView.FailedRequestID != a.CommandID || childValidation != (uuid.UUID{}) {
			t.Fatalf("cancelled local suffix ran or lost its failed predecessor: %+v validation=%s", childView, childValidation)
		}
		if main := promotionMainRef(t, f.registered.CommonDir); main != baseline {
			t.Fatalf("pre-intent cancellation changed main: %s -> %s", baseline, main)
		}
		next := promotionNextCheck(t, f, calls, b.CommandID)
		if strings.Contains(next.source, "cancelled") {
			t.Fatal("survivor validated the cancelled capture")
		}
		through := f.store.Durable()
		if again, err := f.view.Do(t.Context(), command); err != nil || again.Outcome != "cancelled" || f.store.Durable() != through {
			t.Fatalf("repeat cancellation wrote another effect: %+v %v", again, err)
		}
		var ended, requested uint64
		if err := f.service.scan(t.Context(), 0, f.store.Durable(), func(commit ledger.Commit) error {
			for _, record := range commit.Records {
				switch record.Type {
				case ledger.TypeValidationRequestEnded:
					value, err := ledger.DecodeValidationRequestEnded(record.Payload)
					if err != nil {
						return err
					}
					if value.ValidationID == validationID {
						ended = record.Seq
					}
				case ledger.TypeValidationRequested:
					value, err := ledger.DecodeValidationRequested(record.Payload)
					if err != nil {
						return err
					}
					if value.Subject.RequestID == b.CommandID {
						requested = record.Seq
					}
				}
			}
			return nil
		}); err != nil || ended == 0 || requested <= ended {
			t.Fatalf("survivor started before cancelled run ended: end=%d next=%d err=%v", ended, requested, err)
		}
		next.reply <- ""
		if view := f.waitContext(t, other.ContextID, b.CommandID, true); view.State != "accepted" {
			t.Fatalf("foreign survivor: %+v", view)
		}
	})
	t.Run("intent_is_too_late", func(t *testing.T) {
		t.Parallel()
		f := newPromotionFixture(t, []string{validationPassing, validationPassing})
		intended := make(chan struct{}, 1)
		f.ledger.after = func(drafts []ledger.Draft) {
			for _, draft := range drafts {
				if draft.Type == ledger.TypeFinalizationIntended {
					// Signal only: CancelPromotion must never be called from
					// this callback while workspace owns its append mutex.
					select {
					case intended <- struct{}{}:
					default:
					}
				}
			}
		}
		f.edit(t, f.origin, "subject.go", "package check\n// one landing\n")
		request := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
		promotionWaitSignal(t, intended, "finalization intent", promotionStateTimeout)
		command := validationCommand(f.origin.ContextID, "promotion.cancel", session.PromotionCancel{RequestID: request.CommandID})
		result, err := f.view.Do(t.Context(), command)
		if err != nil || result.Outcome != "too_late" {
			t.Fatalf("intent was reversed: %+v %v", result, err)
		}
		if view := f.wait(t, request.CommandID, true); view.State != "accepted" {
			t.Fatalf("intent did not land: %+v", view)
		}
		through := f.store.Durable()
		if again, err := f.view.Do(t.Context(), command); err != nil || again.Outcome != "too_late" || f.store.Durable() != through {
			t.Fatalf("repeated too-late cancellation wrote: %+v %v", again, err)
		}
		if serviceCountRecords(t, f.service, ledger.TypeFinalizationIntended) != 1 || serviceCountRecords(t, f.service, ledger.TypePromotionAccepted) != 1 || !strings.Contains(f.canonical(t, "subject.go"), "one landing") {
			t.Fatal("intended request did not land exactly once")
		}
	})
	t.Run("turn_view_and_later_edits", func(t *testing.T) {
		t.Parallel()
		source, calls := promotionCheckBarrier(t)
		providerEntered := make(chan struct{})
		var once sync.Once
		fixture := newValidationFixture(t, []string{source, validationPassing}, false, func(w http.ResponseWriter, r *http.Request) {
			model, _ := turnRequest(t, r)
			once.Do(func() { close(providerEntered) })
			<-r.Context().Done()
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, turnAnthropic(model, nil, "cancelled"))
		})
		f := startPromotionFixture(t, fixture)
		f.edit(t, f.origin, "subject.go", "package check\n// captured\n")
		request := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
		held := promotionNextCheck(t, f, calls, request.CommandID)
		_, turn := f.send(t)
		promotionWaitSignal(t, providerEntered, "submitting turn provider", promotionBarrierTimeout)
		if _, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "turn.cancel", session.TurnCancel{TurnID: turn.TurnID})); err != nil {
			t.Fatal(err)
		}
		f.finished(t, turn.TurnID)
		f.view.Close()
		var err error
		f.view, err = f.service.OpenSession(t.Context(), bindingOf(f.origin))
		if err != nil {
			t.Fatal(err)
		}
		if view := f.wait(t, request.CommandID, false); view.State != "pending" || view.Phase != "validating" {
			t.Fatalf("view or turn cancellation cancelled a promotion: %+v", view)
		}
		f.edit(t, f.origin, "subject.go", "package check\n// later scratch edit\n")
		held.reply <- ""
		if view := f.wait(t, request.CommandID, true); view.State != "accepted" {
			t.Fatalf("independent promotion did not finish: %+v", view)
		}
		if got := f.canonical(t, "subject.go"); got != "package check\n// captured\n" {
			t.Fatalf("post-admission scratch edit leaked into validation or landing: %q", got)
		}
	})
}

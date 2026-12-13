package agents

import (
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestPromotionFailureSuffixAndNoChange(t *testing.T) {
	t.Parallel()
	source, calls := promotionCheckBarrier(t)
	f := newPromotionFixture(t, []string{source, validationPassing})
	foreign := createPrivate(t, f.service, bindingOf(f.origin), 22000)
	other := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: foreign.ContextID}
	f.edit(t, f.origin, "subject.go", "package check\n// rejected parent\n")
	f.edit(t, other, "other.go", "package check\n// survivor\n")
	baseline := strings.TrimSpace(promotionMainRef(t, f.registered.CommonDir))
	a := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	held := promotionNextCheck(t, f, calls, a.CommandID)
	f.edit(t, f.origin, "child.go", "package check\n// local suffix\n")
	child := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID, Head: a.CommandID})
	b := f.submit(t, other, session.PromotionRequest{WorkspaceID: f.registered.ID})
	held.reply <- "required check failed"
	if view := f.wait(t, a.CommandID, true); view.State != "rejected" || view.Reason != "required_check_failed" {
		t.Fatalf("leader ending: %+v", view)
	}
	if view := f.wait(t, child.CommandID, true); view.State != "dependency_failed" || view.FailedRequestID != a.CommandID {
		t.Fatalf("local suffix did not end with its failed predecessor: %+v", view)
	}
	next := promotionNextCheck(t, f, calls, b.CommandID)
	if strings.Contains(next.source, "rejected parent") {
		t.Fatal("foreign survivor retained the rejected predecessor")
	}
	next.reply <- ""
	if view := f.waitContext(t, other.ContextID, b.CommandID, true); view.State != "accepted" {
		t.Fatalf("foreign survivor: %+v", view)
	}
	if serviceCountRecords(t, f.service, ledger.TypeValidationRequested) != 2 || serviceCountRecords(t, f.service, ledger.TypeValidationAttemptFinished) != 4 {
		t.Fatal("failed local suffix ran a validation")
	}
	var accepted []ledger.PromotionAccepted
	if err := f.service.scan(t.Context(), 0, f.store.Durable(), func(commit ledger.Commit) error {
		for _, record := range commit.Records {
			if record.Type == ledger.TypePromotionAccepted {
				value, err := ledger.DecodePromotionAccepted(record.Payload)
				if err != nil {
					return err
				}
				accepted = append(accepted, value)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(accepted) != 1 || accepted[0].RequestID != b.CommandID || accepted[0].PredecessorCommit != baseline {
		t.Fatalf("failed predecessor changed canonical history: %+v", accepted)
	}
	if paths := accepted[0].ChangedPaths; len(paths) != 1 || paths[0] != "other.go" {
		t.Fatalf("successor changed paths are not predecessor-to-target: %v", paths)
	}
	fresh := createPrivate(t, f.service, bindingOf(f.origin), 23000)
	origin := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: fresh.ContextID}
	if _, err := f.workspace.Scratch(t.Context(), origin.ContextID, f.registered.ID); err != nil {
		t.Fatal(err)
	}
	beforeRuns := serviceCountRecords(t, f.service, ledger.TypeValidationRequested)
	beforeIntents := serviceCountRecords(t, f.service, ledger.TypeFinalizationIntended)
	beforeAccepted := serviceCountRecords(t, f.service, ledger.TypePromotionAccepted)
	unchanged := f.submit(t, origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	if view := f.waitContext(t, origin.ContextID, unchanged.CommandID, true); view.State != "no_change" {
		t.Fatalf("equal tree did not end without a validation: %+v", view)
	}
	if serviceCountRecords(t, f.service, ledger.TypeValidationRequested) != beforeRuns || serviceCountRecords(t, f.service, ledger.TypeFinalizationIntended) != beforeIntents || serviceCountRecords(t, f.service, ledger.TypePromotionAccepted) != beforeAccepted {
		t.Fatal("no-change fabricated checks, an intent, or an acceptance")
	}
	through := f.store.Durable()
	if result, err := f.view.Do(t.Context(), validationCommand(origin.ContextID, "promotion.cancel", session.PromotionCancel{RequestID: unchanged.CommandID})); err != nil || result.Outcome != "already_terminal" || f.store.Durable() != through {
		t.Fatalf("terminal cancellation changed the ledger: %+v %v", result, err)
	}
	f.edit(t, origin, "fresh.go", "package check\n// fresh change\n")
	changed := f.submit(t, origin, session.PromotionRequest{WorkspaceID: f.registered.ID, Head: unchanged.CommandID})
	last := promotionNextCheck(t, f, calls, changed.CommandID)
	last.reply <- ""
	if view := f.waitContext(t, origin.ContextID, changed.CommandID, true); view.State != "accepted" {
		t.Fatalf("fresh changed request: %+v", view)
	}
	if serviceCountRecords(t, f.service, ledger.TypeValidationAttemptFinished) != 6 {
		t.Fatal("fresh change skipped an unchanged required check")
	}
	if got := f.canonical(t, "fresh.go"); !strings.Contains(got, "fresh change") {
		t.Fatalf("accepted fresh change missing: %q", got)
	}
	if serviceCountRecords(t, f.service, ledger.TypeRuntimePaidResult) != 0 {
		t.Fatal("promotion invoked a paid provider")
	}
}

func promotionValidationID(t *testing.T, f *promotionFixture, request uuid.UUID) uuid.UUID {
	t.Helper()
	f.service.mu.Lock()
	defer f.service.mu.Unlock()
	id := f.service.p.promotions[request].validationID
	if id == (uuid.UUID{}) {
		t.Fatal("promotion has no committed validation identity")
	}
	return id
}

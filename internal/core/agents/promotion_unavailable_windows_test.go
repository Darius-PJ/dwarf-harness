package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestPromotionGateUnavailableWindows(t *testing.T) {
	t.Parallel()
	t.Run("missing_check", func(t *testing.T) {
		t.Parallel()
		f := newPromotionFixture(t, []string{validationPassing})
		f.edit(t, f.origin, "subject.go", "package check\n// candidate\n")
		digest := f.checks.Checks[0].DefiningFiles[0].SHA256.String()
		if err := os.Remove(filepath.Join(f.root, "bodies", digest[:2], digest)); err != nil {
			t.Fatal(err)
		}
		promotionUnavailable(t, f.turnFixture, f.registered, f.ledger.promotionCaptureCounter, "definition_unavailable")
	})
	t.Run("capacity_and_exact_retry", func(t *testing.T) {
		t.Parallel()
		source, calls := promotionCheckBarrier(t)
		f := newPromotionFixture(t, []string{source}, func(f *validationFixture) {
			f.capacity.Validation.QueuedJobs = 1
			f.capacity.Validation.JobsPerPair = 1
		})
		f.edit(t, f.origin, "subject.go", "package check\n// A\n")
		a := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
		held := promotionNextCheck(t, f, calls, a.CommandID)
		f.edit(t, f.origin, "subject.go", "package check\n// B\n")
		meaning := launcherMessage(t, f.turnFixture)
		meaning.Operation = "promotion.request"
		meaning.Arguments = ledger.LauncherPromotionRequest{WorkspaceID: f.registered.ID, Head: a.CommandID}
		if _, result, err := f.service.bindLauncher(t.Context(), launcherPrincipal(), meaning, false); err != nil || result.State != "bound" {
			t.Fatalf("bind promotion: %+v %v", result, err)
		}
		expected := session.ExpectedEntity(meaning.Expected)
		command := session.Command{Schema: 1, CommandID: meaning.CommandID, ContextID: f.origin.ContextID, Operation: "promotion.request", Expected: &expected, Arguments: session.PromotionRequest{WorkspaceID: f.registered.ID, Head: a.CommandID}}
		through, captured := f.store.Durable(), f.ledger.published.Load()
		_, err := f.view.Do(t.Context(), command)
		var refusal *ValidationRefusal
		if !errors.As(err, &refusal) || refusal.Class != "busy" || f.store.Durable() != through || f.ledger.published.Load() != captured {
			t.Fatalf("capacity refusal captured or spent ID: %v", err)
		}
		held.reply <- ""
		if view := f.wait(t, a.CommandID, true); view.State != "accepted" {
			t.Fatalf("capacity holder: %+v", view)
		}
		result, err := f.view.Do(t.Context(), command)
		if err != nil || result.Outcome != "admitted" {
			t.Fatalf("refused ID could not retry after capacity release: %+v %v", result, err)
		}
		admissions := serviceCountRecords(t, f.service, ledger.TypePromotionAdmitted)
		receipts := serviceCountRecords(t, f.service, ledger.TypePromotionReceipt)
		var retryBodies atomic.Int64
		retryContext := context.WithValue(t.Context(), promotionBodyCounterKey{}, &retryBodies)
		retry, err := f.view.Do(retryContext, command)
		if err != nil || retry.Outcome != result.Outcome || retry.ReceiptSequence != result.ReceiptSequence || retry.EffectSequence != result.EffectSequence {
			t.Fatalf("exact ID retry lost its original receipt: %+v %v", retry, err)
		}
		changed := command
		changed.Arguments = session.PromotionRequest{WorkspaceID: f.registered.ID, Head: uuid.NewV7()}
		if _, err := f.view.Do(retryContext, changed); !errors.Is(err, ErrCommandMismatch) {
			t.Fatalf("changed head was not a mismatch: %v", err)
		}
		// The coordinator may advance while these calls run. Only another
		// admission/receipt or a body published by these callers is a retry write.
		if serviceCountRecords(t, f.service, ledger.TypePromotionAdmitted) != admissions || serviceCountRecords(t, f.service, ledger.TypePromotionReceipt) != receipts || retryBodies.Load() != 0 {
			t.Fatal("exact retry or changed-head mismatch captured, published, or wrote another admission receipt")
		}
		bound, err := f.service.LauncherRequestStatus(t.Context(), launcherPrincipal(), f.origin, command.CommandID)
		if err != nil || bound.State != "resolved" || bound.Outcome != "accepted" || bound.ReceiptSequence != result.ReceiptSequence || bound.EffectSequence != result.EffectSequence {
			t.Fatalf("launcher admission witness: %+v %v", bound, err)
		}
	})
}

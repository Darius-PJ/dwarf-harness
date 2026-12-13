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
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type promotionCaptureCounter struct {
	*ledgerstore.Store
	published atomic.Int64
}

func (s *promotionCaptureCounter) PublishBody(ctx context.Context, body io.Reader) (ledger.Digest, int64, error) {
	s.published.Add(1)
	return s.Store.PublishBody(ctx, body)
}

func promotionUnavailableFixture(t *testing.T, attach bool) (*turnFixture, workspace.Workspace, *promotionCaptureCounter) {
	t.Helper()
	f := newTurnFixture(t, "anthropic", func(http.ResponseWriter, *http.Request) { t.Error("promotion called a provider") }, nil)
	registered := f.finishBusyWorkspace(t)
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	store := &promotionCaptureCounter{Store: f.store}
	capacity := workspace.ProvisionalCapacityProfile()
	capacity.Validation = &workspace.ValidationCapacity{Lanes: 1, QueuedJobs: 1, JobsPerPair: 1, MaterializedBytes: 1 << 24, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2, PerJob: workspace.ValidationResources{MaterializedBytes: 1 << 24, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2}}
	var err error
	f.workspace, _, err = workspace.Open(t.Context(), store, f.root, workspace.Config{Capacity: &capacity})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.workspace.Close() })
	if _, err := f.workspace.Scratch(t.Context(), f.origin.ContextID, registered.ID); err != nil {
		t.Fatal(err)
	}
	if attach {
		if err := f.service.AttachValidations(t.Context(), ValidationOptions{Workspace: f.workspace, Capacity: &capacity}); err != nil {
			t.Fatal(err)
		}
	}
	f.enable(t)
	return f, registered, store
}

func promotionUnavailable(t *testing.T, f *turnFixture, registered workspace.Workspace, store *promotionCaptureCounter, reason string) {
	t.Helper()
	through, published := f.store.Durable(), store.published.Load()
	command := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: f.origin.ContextID, Operation: "promotion.request", Arguments: session.PromotionRequest{WorkspaceID: registered.ID}}
	result, err := f.view.Do(t.Context(), command)
	var refusal *ValidationRefusal
	if !errors.As(err, &refusal) || refusal.Operation != "promotion.request" || refusal.Class != "unavailable" || refusal.Reason != reason || result.ReceiptSequence != 0 || result.EffectSequence != 0 {
		t.Fatalf("promotion refusal: %+v %v", result, err)
	}
	if f.store.Durable() != through || store.published.Load() != published {
		t.Fatal("unavailable runner captured or admitted a promotion")
	}
}

func TestPromotionGateUnavailable(t *testing.T) {
	t.Parallel()
	f, registered, store := promotionUnavailableFixture(t, false)
	promotionUnavailable(t, f, registered, store, "validation_disabled")
}

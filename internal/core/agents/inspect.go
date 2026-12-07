package agents

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
)

var errInspectionReadOnly = errors.New("agents: inspection is read-only")

type inspectionReader interface {
	ReadBody(context.Context, ledger.Digest) ([]byte, error)
	LogDir() string
	Colony() uuid.UUID
	Durable() uint64
}

// The adapter makes any accidental replay write fail before reaching storage.
// The inspection never returns it or the enclosed Service to callers.
type inspectionStore struct{ inspectionReader }

func (inspectionStore) Submit(context.Context, ledger.Draft, []ledger.Draft) (ledgerstore.Receipt, error) {
	return ledgerstore.Receipt{}, errInspectionReadOnly
}
func (inspectionStore) SubmitAt(context.Context, uint64, ledger.Draft, []ledger.Draft) (ledgerstore.Receipt, error) {
	return ledgerstore.Receipt{}, errInspectionReadOnly
}
func (inspectionStore) PublishBody(context.Context, io.Reader) (ledger.Digest, int64, error) {
	return ledger.Digest{}, 0, errInspectionReadOnly
}

// Inspection is an owner-only frozen view, with no mutation entrance. It borrows
// the caller's locked ledger inspection and never creates a paid runtime.
type Inspection struct{ service *Service }

// Inspect reuses native replay and verifies private objects/materializations
// without completing missing or stale files. It starts no scheduler or timer.
func Inspect(ctx context.Context, store inspectionReader, colonyDir string, limits Limits) (*Inspection, Reconciliation, error) {
	if store == nil {
		return nil, Reconciliation{}, ErrInvalid
	}
	s, report, err := openServiceMode(ctx, inspectionStore{store}, colonyDir, limits, serviceDeps{}, false)
	if err != nil {
		return nil, report, err
	}
	return &Inspection{service: s}, report, nil
}

func (i *Inspection) OwnerSetupSnapshot(ctx context.Context) (SetupSnapshot, error) {
	return i.service.OwnerSetupSnapshot(ctx)
}
func (i *Inspection) Snapshot(ctx context.Context, binding ReadBinding) (Snapshot, error) {
	return i.service.Snapshot(ctx, binding)
}
func (i *Inspection) Close() error { return i.service.Close() }

// Grants returns current owner-visible grant chains. No paid runtime is needed.
func (i *Inspection) Grants(ctx context.Context) ([]GrantView, error) {
	s := i.service
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) ([]GrantView, error) {
		ids := make([]uuid.UUID, 0, len(s.p.grants))
		for id := range s.p.grants {
			ids = append(ids, id)
		}
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		out := make([]GrantView, 0, len(ids))
		for _, id := range ids {
			view, err := s.grantView(ctx, reads, s.p.grants[id])
			if err != nil {
				return nil, err
			}
			out = append(out, view)
		}
		return out, nil
	})
}

// SetupGrant uses the same chain and resource authorization as the turn loop,
// without admission, reservations, secret resolution or clock sampling.
func (i *Inspection) SetupGrant(ctx context.Context, binding Binding, operation string, targets []ledger.Resource, size int64) (GrantView, error) {
	s := i.service
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (GrantView, error) {
		agent, ok := s.p.agents[binding.AgentID]
		if !ok || s.p.contexts[binding.ContextID] != binding.AgentID {
			return GrantView{}, ErrNotBound
		}
		origin := ledger.Origin{AgentID: binding.AgentID, SessionID: agent.session, ContextID: binding.ContextID}
		id, err := s.loopGrantLocked(ctx, reads, origin, operation, targets, size)
		if err != nil {
			return GrantView{}, err
		}
		grant, found, err := s.loadGrant(ctx, reads, id, s.p.through)
		if err != nil {
			return GrantView{}, err
		}
		if !found {
			return GrantView{}, ErrUnavailable
		}
		return s.grantView(ctx, reads, grant)
	})
}

func (i *Inspection) CapacityStatus(ctx context.Context, request CapacityLookup) (CapacityView, error) {
	return i.service.CapacityStatus(ctx, request)
}
func (i *Inspection) PaidBudgetStatus(ctx context.Context, request PaidBudgetLookup) (PaidBudgetView, error) {
	return i.service.PaidBudgetStatus(ctx, request)
}
func (i *Inspection) TaskStatus(ctx context.Context, request TaskLookup) (TaskView, error) {
	return i.service.TaskStatus(ctx, request)
}
func (i *Inspection) Eligibility(ctx context.Context, agentID uuid.UUID) (string, error) {
	view, err := i.service.EligibilityStatus(ctx, agentID)
	return view.State, err
}
func (i *Inspection) PendingPaid(ctx context.Context) ([]PaidAttemptView, error) {
	return queryHistory(ctx, i.service, nil, func(*historyReadSet) ([]PaidAttemptView, error) {
		return i.service.pendingPaidViews()
	})
}

func loopPreparationBudget(policy TurnPolicy) budgetPreparation {
	return budgetPreparation{hold: [4]int64{0, 0, 10*policy.MaxLiveBytes + loopTextSubscribers*loopTextQueue*loopTextChunk + 24*providers.RequestLimit + 4*maxObjectBytes, 0}}
}

// SetupCapacity checks the actual turn preparation and slot against current
// ancestry and exposures. It neither reserves nor samples a paid clock.
func (i *Inspection) SetupCapacity(ctx context.Context, setting LoopContextSettings, grantID uuid.UUID) error {
	s := i.service
	_, err := queryHistory(ctx, s, nil, func(reads *historyReadSet) (struct{}, error) {
		agent, ok := s.p.agents[setting.Binding.AgentID]
		if !ok || s.p.contexts[setting.Binding.ContextID] != setting.Binding.AgentID {
			return struct{}{}, ErrNotBound
		}
		origin := ledger.Origin{AgentID: setting.Binding.AgentID, SessionID: agent.session, ContextID: setting.Binding.ContextID}
		chain, err := s.currentChain(ctx, reads, origin, grantID, s.p.through)
		if err != nil {
			return struct{}{}, err
		}
		scopes, err := chainScopes(origin, chain)
		if err != nil {
			return struct{}{}, err
		}
		budget := loopPreparationBudget(setting.Policy)
		budget.hold[0] = 1
		return struct{}{}, s.p.book.checkPreparation(scopes, budget, true)
	})
	return err
}

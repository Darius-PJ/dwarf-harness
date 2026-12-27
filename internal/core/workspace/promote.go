package workspace

import (
	"context"
	"os"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// RequestPromotion returns an admitted ID's state or admits one native request.
// Without Native it refuses no_validator, without capture or admission.
func (s *Service) RequestPromotion(ctx context.Context, r Request) (RequestState, error) {
	if err := s.start(); err != nil {
		return RequestState{}, err
	}
	defer s.ops.Done()
	plan, token, state, err := s.beginRequest(ctx, r)
	if err != nil || token == nil {
		return state, err
	}
	if r.Native == nil {
		token.release()
		return RequestState{}, &UnavailableError{Reason: "no_validator"}
	}
	return s.admit(ctx, plan, token)
}

// LandingTarget names the next request's predecessor only when exactly one
// dedicated scratch is open. ScratchCount is capped at two.
type LandingTarget struct {
	ScratchCount                   int
	WorkspaceID, Head, RestartFrom uuid.UUID
}

// LandingTarget reads the latest admission, not the latest ending. It neither
// opens a scratch nor runs Git. Admission rechecks the tuple under this lock.
func (s *Service) LandingTarget(contextID uuid.UUID) (LandingTarget, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usableLocked(); err != nil {
		return LandingTarget{}, err
	}
	var target LandingTarget
	for pair, id := range s.pairs {
		if pair.context != contextID {
			continue
		}
		if target.ScratchCount == 1 {
			return LandingTarget{ScratchCount: 2}, nil
		}
		target.ScratchCount, target.WorkspaceID = 1, pair.workspace
		head := s.scratches[id].head
		if s.requests[head].ending == ledger.TypePromotionFailed {
			target.RestartFrom = head
		} else {
			target.Head = head
		}
	}
	return target, nil
}

// PromotionSnapshot contains copied record facts for Core's coordinator.
// It is not a disclosure authorization or a validation verdict.
type PromotionSnapshot struct {
	State           RequestState
	Native          bool
	GenerationID    uuid.UUID
	IntentPending   bool
	RecoveryPending bool
}

// PromotionState reads an admitted request without Git, bodies or validation.
func (s *Service) PromotionState(requestID uuid.UUID) (PromotionSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usableLocked(); err != nil {
		return PromotionSnapshot{}, err
	}
	r, ok := s.requests[requestID]
	if !ok {
		return PromotionSnapshot{}, ErrUnknownRequest
	}
	result := PromotionSnapshot{State: r.state, Native: r.native, IntentPending: r.intent != nil && r.ending == "", RecoveryPending: s.recoveryPending[r.admission.WorkspaceID]}
	if r.generation != nil {
		result.GenerationID = r.generation.GenerationID
	}
	return result, nil
}

func (s *Service) workspaceReady(ctx context.Context, w workspaceState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.inputsError != "" {
		return &UnavailableError{Reason: w.inputsError, Detail: w.inputsDetail}
	}
	info, err := os.Stat(w.CommonDir)
	if err != nil || !info.IsDir() {
		return &UnavailableError{Reason: "workspace_unverified"}
	}
	marker, err := s.git.readBlob(ctx, s.colony, w.CommonDir, "refs/dwarf-harness/colony")
	if err != nil && ctx.Err() != nil {
		return err
	}
	if err != nil || string(marker) != "dwarf-harness colony "+s.store.Colony().String()+"\n" {
		return &UnavailableError{Reason: "workspace_unverified"}
	}
	return nil
}

func (s *Service) captureReady(ctx context.Context, w workspaceState, scratch Scratch) error {
	if s.git.unavailable != nil {
		return &UnavailableError{Reason: "git_unavailable", Detail: s.git.unavailable.Error()}
	}
	if w.inputsError != "" {
		return &UnavailableError{Reason: w.inputsError, Detail: w.inputsDetail}
	}
	if err := s.git.checkInputsVersion(w.inputs.GitVersion); err != nil {
		return err
	}
	if err := s.workspaceReady(ctx, w); err != nil {
		return err
	}
	info, err := os.Lstat(scratch.Dir)
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return &UnavailableError{Reason: "scratch_missing"}
	}
	anchor, err := s.git.readRef(ctx, s.colony, w.CommonDir, scratch.worktree().AnchorRef, oidLength(w.ObjectFormat))
	if err != nil && ctx.Err() != nil {
		return err
	}
	if err != nil || anchor != scratch.BaseCommit {
		return &UnavailableError{Reason: "anchor_missing"}
	}
	return nil
}

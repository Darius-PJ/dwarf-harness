package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/gitprocess"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
)

// MidTurnRecovery reports content-free startup facts. Directory is a host-derived
// colony-relative retained root, never a path supplied by a check.
type MidTurnRecovery struct {
	RunID                    uuid.UUID
	State, Reason, Directory string
}

// MidTurnStartupReason reports the optional capability independently of recovery.
func (s *Service) MidTurnStartupReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.validation != nil && s.validation.midTurnFailure != nil {
		return "checks_recording_failed"
	}
	if s.validation == nil || s.validation.capacity == nil || s.validation.capacity.MidTurnChecks == nil {
		return "checks_disabled"
	}
	if s.validation.engine == nil {
		return "unsupported_platform"
	}
	return ""
}

func (s *Service) midTurnRecoveryReport(id uuid.UUID, state, reason, directory string) MidTurnRecovery {
	if directory != "" {
		directory, _ = filepath.Rel(s.colony, directory)
		directory = filepath.ToSlash(directory)
	}
	return MidTurnRecovery{RunID: id, State: state, Reason: reason, Directory: directory}
}

func reconcileMidTurnHost(ctx context.Context, root string) error {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return ErrUnavailable
	}
	owner, _, err := gitprocess.Open(ctx, root, gitprocess.Options{MaxConcurrent: 1, RequireTree: true})
	if err != nil {
		return err
	}
	report, err := owner.Reconcile(ctx)
	err = errors.Join(err, owner.Close())
	if len(report.Pending) != 0 || report.Reservations != 0 {
		err = errors.Join(err, gitprocess.ErrUnconfirmed)
	}
	return err
}

// ReconcileMidTurnChecks runs before loop recovery even when checks are disabled.
// It never populates the dispatch map, launches a check, or visits shared seeds.
// A host Owner that cannot prove closure holds only its own tool and context;
// native uncertainty is terminal, retained, and never a capacity reservation.
func (s *Service) ReconcileMidTurnChecks(ctx context.Context) ([]MidTurnRecovery, error) {
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.active.Done()
	s.mu.Lock()
	runtime := s.validation
	if runtime == nil || len(runtime.live) != 0 || len(runtime.pending) != 0 {
		s.mu.Unlock()
		return nil, ErrInvalid
	}
	runtime.midTurnReconciled = false
	ids := make([]uuid.UUID, 0, len(s.p.midturn))
	for id := range s.p.midturn {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	s.mu.Unlock()
	var reports []MidTurnRecovery
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return reports, err
		}
		s.mu.Lock()
		run := s.p.midturn[id].clone()
		s.mu.Unlock()
		root := midTurnRoot(runtime, id)
		if run.ending != nil {
			if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
				continue
			}
		}
		if run.ending != nil && run.ending.ResourceState != "cleanup_pending" {
			if run.ending.ResourceState == "quarantined" {
				reports = append(reports, s.midTurnRecoveryReport(id, "quarantined", "checks_native_quarantined", root))
			}
			continue
		}
		// Do the complete host walk before the first finish of this run. One
		// uncertain root means no record for it is written during this start.
		held := false
		for _, a := range run.attempts {
			if a.start == nil || a.finish != nil {
				continue
			}
			paths := validation.MidTurnLayout(root, a.start.ExecutionID)
			for _, host := range paths.HostOwners {
				if err := reconcileMidTurnHost(ctx, host); err != nil {
					held = true
					reports = append(reports, s.midTurnRecoveryReport(id, "recovery_pending", "checks_host_recovery_pending", host))
				}
			}
		}
		if held {
			continue
		}
		quarantined, cleanupPending := false, false
		for i, a := range run.attempts {
			if a.start == nil {
				continue
			}
			if a.finish != nil && (a.finish.NativeState == "quarantined" || a.finish.Attempt != nil && a.finish.Attempt.ClosureProof == "unconfirmed") {
				quarantined = true
				continue
			}
			paths := validation.MidTurnLayout(root, a.start.ExecutionID)
			if a.finish != nil {
				// A finished check already has closure facts. Missing directories
				// are successful prior cleanup, not a new quarantine.
				if _, err := os.Lstat(paths.Native); errors.Is(err, os.ErrNotExist) {
					continue
				}
			}
			native := validation.MidTurnRecovery{RootID: a.start.NativeRootID, State: "quarantined", Directory: paths.Native}
			if info, err := os.Lstat(paths.Native); err == nil && info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
				var err error
				native, err = validation.RecoverMidTurn(ctx, paths.Native, a.start.NativeRootID)
				if err != nil {
					native.State = "quarantined"
				}
			}
			if a.finish != nil {
				// The recorded finish already proves closure. Unreadable root
				// metadata can obstruct cleanup, not revoke that proof.
				cleanupPending = cleanupPending || native.State != "closed"
				continue
			}
			state := "quarantined"
			if native.State == "closed" || native.State == "cleanup_pending" {
				state = "closed"
			}
			quarantined = quarantined || state == "quarantined"
			cleanupPending = cleanupPending || native.State == "cleanup_pending"
			finish := ledger.MidTurnFinishArguments{RunID: id, Ordinal: int64(i + 1), CheckID: a.start.CheckID, Outcome: "interrupted", Reason: "interrupted", NativeState: state, NativeRootID: a.start.NativeRootID, Artifacts: []ledger.ValidationArtifact{}}
			if _, err := s.midTurnTransition(ctx, id, "finish", finish, nil, false); err != nil {
				s.midTurnFailed(runtime, err)
				return reports, err
			}
		}
		if !quarantined && !cleanupPending {
			cleanupPending = removeValidationRoot(root) != nil
		}
		if run.ending != nil && !quarantined && !cleanupPending {
			continue
		}
		resources := "released"
		if cleanupPending {
			resources = "cleanup_pending"
		}
		if run.ending == nil {
			s.mu.Lock()
			current := s.p.midturn[id]
			a := midTurnEndArguments(current, "interrupted", "interrupted", resources, nil)
			s.mu.Unlock()
			if _, err := s.midTurnTransition(ctx, id, "end", a, nil, false); err != nil {
				s.midTurnFailed(runtime, err)
				return reports, err
			}
		}
		state, reason, retained := "interrupted", "checks_interrupted", ""
		if quarantined {
			state, reason, retained = "quarantined", "checks_native_quarantined", root
		} else if cleanupPending {
			state, reason, retained = "cleanup_pending", "checks_cleanup_failed", root
		}
		reports = append(reports, s.midTurnRecoveryReport(id, state, reason, retained))
	}
	s.mu.Lock()
	runtime.midTurnReconciled = true
	s.mu.Unlock()
	return reports, nil
}

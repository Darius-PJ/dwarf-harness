package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/gitprocess"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// ReconcileValidations never executes a check, hashes a toolchain, or dispatches
// the replayed queue. Positive Owner closure permits interruption bookkeeping;
// uncertainty keeps the request and its capacity reservation quarantined.
func (s *Service) ReconcileValidations(ctx context.Context) ([]session.ValidationView, error) {
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.active.Done()
	s.mu.Lock()
	runtime := s.validation
	if runtime == nil || len(runtime.live) != 0 {
		s.mu.Unlock()
		return nil, ErrInvalid
	}
	runtime.reconciled = false
	var ids []uuid.UUID
	for id, r := range s.p.validation.requests {
		if r.ending == nil {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	s.mu.Unlock()
	var views []session.ValidationView
	var failures []error
	pending := map[uuid.UUID]bool{}
	pendingRoots := map[string]bool{}
	// Reconcile every unclosed attempt before deleting any root: a recorded
	// run's short directory suffix can have been reused by a later attempt.
	for _, id := range ids {
		s.mu.Lock()
		r := s.p.validation.requests[id]
		if r.state != "stopping" {
			_, err := s.validationTransitionLocked(ctx, id, "reconcile", ledger.ValidationReconcileArguments{ValidationID: id, Changed: &ledger.ValidationReconcileChanged{Reason: "interrupted", ClosedAttempts: []ledger.ValidationClosedAttempt{}}})
			if err != nil {
				s.mu.Unlock()
				pending[id] = true
				failures = append(failures, err)
				continue
			}
		}
		attempts := slices.Clone(s.p.validation.requests[id].attempts)
		s.mu.Unlock()
		for _, a := range attempts {
			if a.started == nil || a.finished != nil && a.closed {
				continue
			}
			report, err := s.reconcileValidationOwner(ctx, runtime, a)
			if err != nil {
				pendingRoots[validationRunRoot(runtime, a)] = true
				pending[id] = true
				continue
			}
			args := ledger.ValidationReconcileArguments{ValidationID: id}
			if a.finished != nil {
				proof := ""
				for _, closed := range report.Closed {
					if closed.RunID == a.finished.ProcessRunID && closed.RootExited && closed.TreeClosed && closed.IOJoined && (closed.Proof == "retained_job" || closed.Proof == "name_absent") {
						proof = closed.Proof
					}
				}
				if proof == "" {
					pendingRoots[validationRunRoot(runtime, a)], pending[id] = true, true
					continue
				}
				args.Changed = &ledger.ValidationReconcileChanged{Reason: "closure_confirmed", ClosedAttempts: []ledger.ValidationClosedAttempt{{AttemptID: a.queued.AttemptID, ProcessRunID: a.finished.ProcessRunID, Proof: proof}}}
			} else {
				finish, err := s.validationInterruptedFinish(ctx, r.request, a, report)
				if err != nil {
					pending[id] = true
					continue
				}
				args.AttemptFinished = &finish
			}
			s.mu.Lock()
			_, err = s.validationTransitionLocked(ctx, id, "reconcile", args)
			s.mu.Unlock()
			if err != nil {
				pending[id] = true
				failures = append(failures, err)
			}
		}
	}
	s.mu.Lock()
	blockedRoots := map[string]bool{}
	for _, r := range s.p.validation.requests {
		for _, a := range r.attempts {
			if a.started != nil && !a.closed {
				blockedRoots[validationRunRoot(runtime, a)] = true
			}
		}
	}
	s.mu.Unlock()
	cleanedRoots := map[string]error{}
	for _, id := range ids {
		s.mu.Lock()
		r := s.p.validation.requests[id]
		attempts := slices.Clone(r.attempts)
		origin := submissionIDs{r.request.Origin.AgentID, r.request.Origin.ExecutionSessionID, r.request.Origin.ContextID}
		s.mu.Unlock()
		if !pending[id] {
			for _, a := range attempts {
				root := validationRunRoot(runtime, a)
				if blockedRoots[root] {
					continue
				}
				err, cleaned := cleanedRoots[root]
				if !cleaned {
					err = removeValidationRoot(root)
					cleanedRoots[root] = err
				}
				if err != nil {
					pendingRoots[root], pending[id] = true, true
				}
			}
		}
		s.mu.Lock()
		r = s.p.validation.requests[id]
		if pending[id] && r.reason != "closure_unconfirmed" {
			_, err := s.validationTransitionLocked(ctx, id, "reconcile", ledger.ValidationReconcileArguments{ValidationID: id, Changed: &ledger.ValidationReconcileChanged{Reason: "closure_unconfirmed", ClosedAttempts: []ledger.ValidationClosedAttempt{}}})
			if err != nil {
				failures = append(failures, err)
			}
			r = s.p.validation.requests[id]
		}
		if !pending[id] && r.ending == nil {
			e := validationEndingArguments(s.p.validation, r, "interrupted", "interrupted")
			_, err := s.validationTransitionLocked(ctx, id, "reconcile", ledger.ValidationReconcileArguments{ValidationID: id, Ended: &ledger.ValidationReconcileEnded{Outcome: e.Outcome, Reason: e.Reason, EvidenceIDs: e.EvidenceIDs, NotLaunchedCheckIDs: e.NotLaunchedCheckIDs}})
			if err != nil {
				pending[id] = true
				failures = append(failures, err)
			}
		}
		view := s.validationViewLocked(origin, s.p.validation.requests[id])
		if pending[id] {
			view.State, view.Reason = "recovery_pending", "closure_unconfirmed"
			for _, a := range attempts {
				if pendingRoots[validationRunRoot(runtime, a)] {
					view.Reason = "process_recovery_pending"
				}
			}
		}
		views = append(views, view)
		s.mu.Unlock()
	}
	s.mu.Lock()
	runtime.recoveryPending, runtime.reconciled = len(pendingRoots), len(pendingRoots) == 0
	s.mu.Unlock()
	return views, errors.Join(failures...)
}

func validationRunRoot(runtime *validationRuntime, a validationAttempt) string {
	id := a.queued.RunID.String()
	return filepath.Join(runtime.runsRoot, id[len(id)-8:])
}

func removeValidationRoot(root string) error {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return ErrUnavailable
	}
	current, err := os.Lstat(root)
	if err != nil || !os.SameFile(info, current) {
		return ErrUnavailable
	}
	return os.RemoveAll(root)
}

func (s *Service) reconcileValidationOwner(ctx context.Context, runtime *validationRuntime, a validationAttempt) (gitprocess.Report, error) {
	root := validationRunRoot(runtime, a)
	for _, path := range []string{root, filepath.Join(root, "processes")} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return gitprocess.Report{}, ErrUnavailable
		}
	}
	root = filepath.Join(root, "processes")
	owner, _, err := gitprocess.Open(ctx, root, gitprocess.Options{MaxConcurrent: 1, RequireTree: true})
	if err != nil {
		return gitprocess.Report{}, err
	}
	report, err := owner.Reconcile(ctx)
	err = errors.Join(err, owner.Close())
	if len(report.Pending) != 0 || report.Reservations != 0 {
		err = errors.Join(err, gitprocess.ErrUnconfirmed)
	}
	return report, err
}

func (s *Service) validationInterruptedFinish(ctx context.Context, r ledger.ValidationRequested, a validationAttempt, report gitprocess.Report) (ledger.ValidationAttemptFinished, error) {
	body, err := s.store.ReadBody(ctx, r.CheckPolicyHash)
	if err != nil {
		return ledger.ValidationAttemptFinished{}, err
	}
	checks, _, err := ledger.LoadWorkspaceChecks(body)
	if err != nil {
		return ledger.ValidationAttemptFinished{}, err
	}
	var check ledger.CheckSpec
	for _, candidate := range checks.Checks {
		preimage, err := candidate.CheckPreimage()
		if err == nil && ledger.Digest(sha256.Sum256(preimage)) == a.queued.CheckSHA256 {
			check = candidate
			break
		}
	}
	if check.CheckID == "" {
		return ledger.ValidationAttemptFinished{}, ErrUnavailable
	}
	f := ledger.ValidationAttemptFinished{ValidationID: a.queued.ValidationID, AttemptID: a.queued.AttemptID, RunID: a.queued.RunID, Outcome: "incomplete", Reason: "interrupted", ClosureProof: "not_started", Canary: ledger.ValidationCanaryResult{State: "not_run", TemplateSHA256: check.Canary.TemplateSHA256, CanarySHA256: a.started.CanarySHA256, NonceSHA256: a.started.NonceSHA256}, RequiredResults: []ledger.ValidationRequiredResult{}, Artifacts: []ledger.ValidationArtifact{}, InputIntegrity: "unavailable"}
	if len(report.Closed) > 1 {
		return f, ErrInconsistent
	}
	if len(report.Closed) == 1 {
		closed := report.Closed[0]
		f.Started, f.RootExited, f.TreeClosed, f.IOJoined = true, closed.RootExited, closed.TreeClosed, closed.IOJoined
		f.ProcessRunID, f.ClosureProof = closed.RunID, closed.Proof
		f.Canary.State, f.RunnerSuspect = "missing", true
		for _, node := range check.Inventory {
			f.RequiredResults = append(f.RequiredResults, ledger.ValidationRequiredResult{Package: node.Package, Name: node.Name, Outcome: "missing"})
		}
	}
	return f, nil
}

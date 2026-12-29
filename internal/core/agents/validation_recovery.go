package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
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
	if runtime == nil || runtime.recovering || len(runtime.live) != 0 {
		s.mu.Unlock()
		return nil, ErrInvalid
	}
	runtime.reconciled = false
	runtime.recovering = true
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
	scanned := map[string]os.FileInfo{}
	profileWarning := map[uuid.UUID]bool{}
	// Legacy suffixes may coincide. Complete all owner walks before deleting
	// any such directory. New roots are fully bound by the queued ID.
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
			root := validationRunRoot(runtime, r.request, a)
			info, err := validationDirectory(root)
			if err != nil || info == nil && a.started != nil && !a.closed {
				pendingRoots[root], pending[id] = true, true
				continue
			}
			if info == nil {
				continue
			}
			scanned[root] = info
			check, err := s.recordedCheck(ctx, r.request.CheckPolicyHash, a.queued.CheckSHA256)
			if err != nil {
				pendingRoots[root], pending[id] = true, true
				continue
			}
			var recovered checkRecovery
			if r.request.Backend == ledger.ValidationSandboxBackend {
				if err := checkAttemptLayout(root, a.queued.AttemptID, a.started != nil, a.closed); err != nil {
					pendingRoots[root], pending[id] = true, true
					continue
				}
				var outstanding *ledger.ValidationAttemptFinished
				if !a.closed {
					outstanding = a.finished
				}
				paths := validation.CheckLayout(runtime.runsRoot, a.queued.RunID)
				recovered, err = recoverCheckRoots(ctx, paths, a.queued.AttemptID, a.queued.RunID, check.Processes, outstanding, uuid.UUID{})
				profileWarning[id] = profileWarning[id] || recovered.unboundProfile
			} else {
				recovered, err = recoverLegacyValidation(ctx, root, a, check)
			}
			if err != nil {
				pendingRoots[root], pending[id] = true, true
				continue
			}
			if a.started == nil || a.closed {
				continue
			}
			args := ledger.ValidationReconcileArguments{ValidationID: id}
			if a.finished != nil {
				args.Changed = &ledger.ValidationReconcileChanged{Reason: "closure_confirmed", ClosedAttempts: []ledger.ValidationClosedAttempt{{AttemptID: a.queued.AttemptID, ProcessRunID: recovered.process, Proof: recovered.proof}}}
			} else {
				finish := validationInterruptedFinish(r.request, a, check, recovered)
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
				blockedRoots[validationRunRoot(runtime, r.request, a)] = true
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
				root := validationRunRoot(runtime, r.request, a)
				if blockedRoots[root] || pendingRoots[root] {
					pending[id] = true
					continue
				}
				err, cleaned := cleanedRoots[root]
				if !cleaned {
					info, statErr := validationDirectory(root)
					switch {
					case statErr != nil:
						err = statErr
					case info == nil:
						// Already retired.
					case scanned[root] == nil || !os.SameFile(info, scanned[root]):
						err = ErrUnavailable
					default:
						if r.request.Backend == ledger.ValidationSandboxBackend {
							err = checkAttemptLayout(root, a.queued.AttemptID, a.started != nil, a.closed)
							if err == nil {
								err = winexec.ReleaseCheck(ctx, filepath.Join(root, "n"), a.queued.RunID)
							}
						}
						if err == nil {
							err = os.RemoveAll(root)
						}
					}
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
		if profileWarning[id] {
			view.Reason = "checks_profile_unbound"
		}
		if pending[id] {
			view.State, view.Reason = "recovery_pending", "closure_unconfirmed"
			for _, a := range attempts {
				if pendingRoots[validationRunRoot(runtime, r.request, a)] {
					view.Reason = "process_recovery_pending"
				}
			}
		}
		views = append(views, view)
		s.mu.Unlock()
	}
	s.mu.Lock()
	runtime.recovering = false
	runtime.recoveryPending = len(pending) + runtime.midTurnPending
	runtime.reconciled = runtime.recoveryPending == 0
	s.mu.Unlock()
	return views, errors.Join(failures...)
}

func validationRunRoot(runtime *validationRuntime, request ledger.ValidationRequested, a validationAttempt) string {
	if request.Backend == ledger.ValidationSandboxBackend {
		return validation.CheckLayout(runtime.runsRoot, a.queued.RunID).Attempt
	}
	id := a.queued.RunID.String()
	return filepath.Join(runtime.runsRoot, id[len(id)-8:])
}

func validationInterruptedFinish(r ledger.ValidationRequested, a validationAttempt, check ledger.CheckSpec, recovered checkRecovery) ledger.ValidationAttemptFinished {
	f := ledger.ValidationAttemptFinished{ValidationID: a.queued.ValidationID, AttemptID: a.queued.AttemptID, RunID: a.queued.RunID, Outcome: "incomplete", Reason: "interrupted", ClosureProof: "not_started", Canary: ledger.ValidationCanaryResult{State: "not_run", TemplateSHA256: check.Canary.TemplateSHA256, CanarySHA256: a.started.CanarySHA256, NonceSHA256: a.started.NonceSHA256}, RequiredResults: []ledger.ValidationRequiredResult{}, Artifacts: []ledger.ValidationArtifact{}, InputIntegrity: "unavailable"}
	if r.Backend == ledger.ValidationSandboxBackend {
		f.Execution = &ledger.ValidationExecution{Sandbox: "unknown", HostBuild: "unknown"}
		if check.Adapter == "python-unittest" {
			f.Execution.HostBuild = "not_run"
		}
	}
	if recovered.process != (uuid.UUID{}) && closureProof(recovered.proof) {
		f.Started, f.RootExited, f.TreeClosed, f.IOJoined = true, true, true, true
		f.ProcessRunID, f.ClosureProof = recovered.process, recovered.proof
		f.Canary.State, f.RunnerSuspect = "missing", true
		for _, node := range check.Inventory {
			f.RequiredResults = append(f.RequiredResults, ledger.ValidationRequiredResult{Package: node.Package, Name: node.Name, Outcome: "missing"})
		}
	}
	return f
}

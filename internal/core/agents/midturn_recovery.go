package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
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

// F4-152 cannot revise a quarantine after the fact. If it recorded an
// unconfirmed native run, preserve its closure across interrupted release.
func reconcileMidTurnSlot(ctx context.Context, paths validation.MidTurnPaths, start *ledger.ValidationMidTurnCheckStarted, finish *ledger.ValidationMidTurnCheckFinished, processes int64) (checkRecovery, error) {
	var outstanding *ledger.ValidationAttemptFinished
	var nativeRun uuid.UUID
	if finish != nil {
		if finish.Attempt != nil && finish.Attempt.ClosureProof == "unconfirmed" {
			outstanding = finish.Attempt
		}
		if finish.NativeState == "quarantined" {
			nativeRun = finish.NativeRunID
		}
	}
	if outstanding != nil && pendingHostStage(outstanding) == "" {
		if nativeRun != (uuid.UUID{}) && nativeRun != outstanding.ProcessRunID {
			return checkRecovery{}, ErrIntegrity
		}
		nativeRun = outstanding.ProcessRunID
	}
	claim := hostClosure{Attempt: start.AttemptID, Execution: start.ExecutionID, Process: nativeRun, Stage: "n"}
	if nativeRun != (uuid.UUID{}) {
		if err := claim.load(paths.Attempt); err != nil {
			return checkRecovery{}, err
		}
		if claim.Proof != "" {
			outstanding, nativeRun = nil, uuid.UUID{}
		}
	}
	result, err := recoverCheckRoots(ctx, paths, start.AttemptID, start.ExecutionID, processes, outstanding, nativeRun)
	if err == nil && nativeRun != (uuid.UUID{}) {
		if result.process != nativeRun || !closureProof(result.proof) {
			return result, ErrUnavailable
		}
		err = claim.persist(paths.Attempt, result.proof)
	}
	return result, err
}

// The capture contains its export and the recorded attempts. A crash
// before Prepared can also leave one private copy. Old attempts could
// already contain the native directory at that point.
func checkCaptureLayout(root string, run *midTurnRun) error {
	attempts := make(map[string]midTurnAttempt)
	needSubject := false
	for _, a := range run.attempts {
		if a.start != nil {
			paths := validation.MidTurnLayout(root, a.start.ExecutionID, a.start.NativeRootID)
			attempts[filepath.Base(paths.Attempt)] = a
			needSubject = needSubject || a.start.ExecutionID == a.start.NativeRootID && a.finish == nil
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	unrecorded := false
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return ErrUnavailable
		}
		name := entry.Name()
		if name == "subject" {
			needSubject = false
			continue
		}
		if name == "export" && run.capture == nil {
			continue
		}
		if a, ok := attempts[name]; ok {
			if err := checkAttemptLayout(filepath.Join(root, name), a.start.AttemptID, true, a.finish != nil); err != nil {
				return err
			}
			continue
		}
		if unrecorded || run.capture == nil || len(attempts) >= len(run.request.Checks) {
			return ErrUnavailable
		}
		if len(name) != 9 || name[0] != 'a' || strings.Trim(name[1:], "0123456789abcdef") != "" {
			id, err := uuid.Parse(name[1:])
			if err != nil || name != "v"+id.String() || id[6]>>4 != 7 || id[8]&0xc0 != 0x80 {
				return ErrUnavailable
			}
		}
		if err := checkAttemptLayout(filepath.Join(root, name), uuid.UUID{}, false, false); err != nil {
			return err
		}
		unrecorded = true
	}
	if needSubject {
		return ErrUnavailable
	}
	return nil
}

// ReconcileMidTurnChecks runs before loop recovery even when checks are disabled.
// It never populates the dispatch map, launches a check, or visits shared seeds.
// An unresolved check slot keeps admission fenced. Historical, unnamed native
// Jobs keep their original quarantine rules.
func (s *Service) ReconcileMidTurnChecks(ctx context.Context) ([]MidTurnRecovery, error) {
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.active.Done()
	s.mu.Lock()
	runtime := s.validation
	if runtime == nil || runtime.recovering || len(runtime.live) != 0 || len(runtime.pending) != 0 {
		s.mu.Unlock()
		return nil, ErrInvalid
	}
	runtime.midTurnReconciled = false
	runtime.recovering = true
	defer func() {
		s.mu.Lock()
		runtime.recovering = false
		s.mu.Unlock()
	}()
	pending := 0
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
		if run.ending != nil && run.ending.ResourceState != "cleanup_pending" && run.ending.ResourceState != "quarantined" {
			continue
		}
		// Reconcile every stage before consuming any durable proof.
		capture, err := validationDirectory(root)
		held := err != nil || capture != nil && checkCaptureLayout(root, run) != nil
		current, legacyHeld := false, false
		scanned := map[string]os.FileInfo{}
		for i, a := range run.attempts {
			if held || a.start == nil {
				continue
			}
			paths := validation.MidTurnLayout(root, a.start.ExecutionID, a.start.NativeRootID)
			if a.start.ExecutionID != a.start.NativeRootID {
				// Historical jobs had no check slot. Walk unfinished host
				// owners with their original limits; a missing native root
				// is handled by the quarantine pass below.
				if a.finish == nil {
					for _, host := range paths.HostOwners {
						var recovered checkRecovery
						if err := recovered.owner(ctx, paths.Attempt, host, 0, nil); err != nil {
							reports = append(reports, s.midTurnRecoveryReport(id, "recovery_pending", "checks_host_recovery_pending", host))
							legacyHeld = true
						}
					}
				}
				continue
			}
			current = true
			info, err := validationDirectory(paths.Attempt)
			if err != nil || info == nil && a.finish == nil {
				held = true
				continue
			}
			if info == nil {
				continue
			}
			scanned[paths.Attempt] = info
			check, err := s.recordedCheck(ctx, run.request.CheckPolicyHash, run.request.Checks[i].CheckSHA256)
			if err != nil {
				held = true
				continue
			}
			recovered, err := reconcileMidTurnSlot(ctx, paths, a.start, a.finish, check.Processes)
			if recovered.unboundProfile {
				reports = append(reports, s.midTurnRecoveryReport(id, "interrupted", "checks_profile_unbound", ""))
			}
			held = err != nil
		}
		if held {
			pending++
			reports = append(reports, s.midTurnRecoveryReport(id, "recovery_pending", "checks_recovery_pending", root))
			continue
		}
		if legacyHeld {
			continue
		}
		quarantined, cleanupPending := false, false
		for i, a := range run.attempts {
			if a.start == nil {
				continue
			}
			if a.start.ExecutionID == a.start.NativeRootID {
				paths := validation.CheckLayout(root, a.start.ExecutionID)
				if a.finish == nil {
					finish := ledger.MidTurnFinishArguments{RunID: id, Ordinal: int64(i + 1), CheckID: a.start.CheckID, Outcome: "interrupted", Reason: "interrupted", NativeState: "closed", NativeRootID: a.start.NativeRootID, Artifacts: []ledger.ValidationArtifact{}}
					if _, err := s.midTurnTransition(ctx, id, "finish", finish, nil, false); err != nil {
						s.midTurnFailed(runtime, err)
						return reports, err
					}
				}
				info, err := validationDirectory(paths.Attempt)
				if err != nil || info != nil && (!os.SameFile(info, scanned[paths.Attempt]) || winexec.ReleaseCheck(ctx, paths.Native, a.start.ExecutionID) != nil) {
					cleanupPending = true
				}
				continue
			}
			if a.finish != nil && (a.finish.NativeState == "quarantined" || a.finish.Attempt != nil && a.finish.Attempt.ClosureProof == "unconfirmed") {
				quarantined = true
				continue
			}
			paths := validation.MidTurnLayout(root, a.start.ExecutionID, a.start.NativeRootID)
			if a.finish != nil {
				// A finished check already has closure facts. Missing directories
				// are successful prior cleanup, not a new quarantine.
				if _, err := os.Lstat(paths.Native); errors.Is(err, os.ErrNotExist) {
					continue
				}
			}
			native := validation.MidTurnRecovery{RootID: a.start.NativeRootID, State: "quarantined", Directory: paths.Native}
			if info, err := os.Lstat(paths.Native); err == nil && info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
				native, _ = validation.RecoverMidTurn(ctx, paths.Native, a.start.NativeRootID)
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
			info, err := validationDirectory(root)
			cleanupPending = err != nil || info != nil && (!os.SameFile(info, capture) || checkCaptureLayout(root, run) != nil || os.RemoveAll(root) != nil)
		}
		if run.ending != nil && !quarantined && !cleanupPending {
			continue
		}
		resources := "released"
		if cleanupPending {
			if current {
				pending++
			}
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
			reports = append(reports, s.midTurnRecoveryReport(id, "interrupted", "checks_interrupted", ""))
		}
		if quarantined {
			reports = append(reports, s.midTurnRecoveryReport(id, "quarantined", "checks_native_quarantined", root))
		} else if cleanupPending {
			reports = append(reports, s.midTurnRecoveryReport(id, "cleanup_pending", "checks_cleanup_failed", root))
		}
	}
	s.mu.Lock()
	runtime.midTurnPending = pending
	runtime.midTurnReconciled = pending == 0
	s.mu.Unlock()
	return reports, nil
}

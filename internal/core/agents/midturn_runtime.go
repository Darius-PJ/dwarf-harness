package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

var errMidTurnRecording = errors.New("checks: recording failed")

func midTurnRoot(runtime *validationRuntime, id uuid.UUID) string {
	return filepath.Join(runtime.runsRoot, "m"+id.String())
}

func (s *Service) midTurnGuard(ctx context.Context, reads *historyReadSet, run *midTurnRun) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := s.guardedContinuation(ctx, reads, run.origin, run.turn, "midturn_checks", run.request.RunID, run.request.RunID, s.p.through); err != nil {
		return err
	}
	if err := s.guardEligibility(run.origin, eligibilityWork{turn: run.turn}, s.p.through); err != nil {
		return err
	}
	if err := s.midTurnReadAuthority(ctx, reads, run.origin, run.request, s.p.through); err != nil {
		if isHistoryNeed(err) {
			return err
		}
		return midTurnRefuse("checks_read_scope", run.request.ReadGrantID.String())
	}
	witnesses, err := s.validationWitnesses(ctx, reads, run.request.WorkspaceID, run.turn, s.p.through)
	if err != nil {
		return err
	}
	if validationRecordHash(witnesses[ledger.TypePolicyActivated]) != run.request.ActivationRecordHash {
		return midTurnRefuse("checks_policy_changed", "checks")
	}
	return nil
}

func (s *Service) midTurnTransition(ctx context.Context, id uuid.UUID, operation string, arguments any, refs []ledger.Digest, guard bool) (ledger.ValidationMidTurnReceipt, error) {
	s.mu.Lock()
	run := s.p.midturn[id]
	if run == nil {
		s.mu.Unlock()
		return ledger.ValidationMidTurnReceipt{}, ErrUnavailable
	}
	ids := submissionIDs{run.origin.AgentID, run.origin.SessionID, run.origin.ContextID}
	s.mu.Unlock()
	release, err := s.acquireScope(ctx, keyFor(ids, "context"))
	if err != nil {
		return ledger.ValidationMidTurnReceipt{}, err
	}
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	var guardErr error
	receipt, err := s.commitMidTurnLocked(ctx, uuid.NewV7(), func(reads *historyReadSet) (ledger.MidTurnSubmission, []ledger.Digest, error) {
		run := s.p.midturn[id]
		if run == nil || run.ending != nil {
			return ledger.MidTurnSubmission{}, nil, ErrContinuationStale
		}
		if guard {
			guardErr = s.midTurnGuard(ctx, reads, run)
			if guardErr != nil {
				return ledger.MidTurnSubmission{}, nil, guardErr
			}
		}
		return ledger.MidTurnSubmission{Schema: 14, Actor: "core", Origin: run.origin, TurnID: run.turn, Operation: "checks." + operation, ExpectedVersion: run.version, Arguments: arguments}, refs, nil
	})
	if err != nil && guardErr == nil && ctx.Err() == nil {
		err = errors.Join(errMidTurnRecording, err)
	}
	return receipt, err
}

type midTurnCapture struct {
	root    string
	info    os.FileInfo
	scratch *workspace.CapturedScratch
}

func (s *Service) midTurnCapture(runtime *validationRuntime, plan validationPlan) (*midTurnCapture, error) {
	m := plan.midturn
	ids := submissionIDs{m.turn.origin.AgentID, m.turn.origin.SessionID, m.turn.origin.ContextID}
	release, err := s.acquireScope(m.ctx, keyFor(ids, "context"))
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	err = s.prepareHistoryLocked(m.ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		return s.midTurnGuard(m.ctx, reads, s.p.midturn[m.request.RunID])
	})
	s.mu.Unlock()
	release()
	if err != nil {
		return nil, err
	}
	// Only this turn's quantum owns the writers map. This lane runs while its
	// quantum waits, and must join before the turn can perform its observation.
	writer := m.turn.writers[m.request.RootScratchID]
	if writer == nil {
		writer, err = runtime.workspace.BeginWrite(m.ctx, workspace.WriteBinding{WriterID: uuid.NewV7(), AgentID: ids.agent, ContextID: ids.context, TaskAgentID: ids.agent, TaskScratchID: m.request.RootScratchID})
		if err != nil {
			return nil, err
		}
		defer writer.Close()
	}
	root := midTurnRoot(runtime, m.request.RunID)
	if err := os.Mkdir(root, 0700); err != nil {
		return nil, err
	}
	// Load the file ID now: Windows otherwise resolves it lazily at cleanup.
	info, err := validationDirectory(root)
	if err != nil || info == nil || !os.SameFile(info, info) {
		return nil, ErrUnavailable
	}
	owned := &midTurnCapture{root: root, info: info}
	captured, err := writer.CaptureForValidation(m.ctx, root, runtime.capacity.PerJob.MaterializedBytes)
	if err != nil {
		return owned, err
	}
	owned.scratch = captured
	if err := s.publishMidTurnBodies(m.ctx, m.turn.credential, []loopContent{{raw: captured.RawManifest()}, {raw: captured.MaterializedManifest()}}); err != nil {
		return owned, err
	}
	capture := ledger.MidTurnCaptureArguments{RunID: m.request.RunID, CaptureID: uuid.NewV7(), ScratchID: captured.ScratchID(), ParentScratchID: captured.ParentScratchID(), ObjectFormat: captured.ObjectFormat(), Tree: captured.Tree(), CaptureInputsRevision: int64(captured.InputsRevision()), CaptureInputsSHA256: captured.InputsSHA256(), RawManifestSHA256: captured.RawManifestSHA256(), MaterializedManifestSHA256: captured.MaterializedManifestSHA256(), PinID: uuid.NewV7()}
	_, err = s.midTurnTransition(m.ctx, m.request.RunID, "capture", capture, nil, true)
	return owned, err
}

func midTurnRunnerDigest(ctx context.Context) (ledger.Digest, error) {
	path, err := os.Executable()
	if err != nil {
		return ledger.Digest{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return ledger.Digest{}, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	err = errors.Join(err, f.Close(), ctx.Err())
	var digest ledger.Digest
	copy(digest[:], h.Sum(nil))
	return digest, err
}

func (s *Service) midTurnAttempt(runtime *validationRuntime, plan validationPlan, captured *workspace.CapturedScratch, ordinal int) (validation.Result, ledger.ValidationMidTurnCheckFinished, error) {
	m, check, environment := plan.midturn, plan.checks[ordinal], plan.environments[ordinal]
	selected := m.request.Checks[ordinal]
	attempt, execution := uuid.NewV7(), uuid.NewV7()
	runner, err := midTurnRunnerDigest(m.ctx)
	adapter, adapterErr := validation.AdapterDigest(runner, check.Adapter, check.AdapterVersion)
	var result validation.Result
	var started *ledger.ValidationMidTurnCheckStarted
	if err == nil && adapterErr == nil {
		result, err = runtime.engine.RunMidTurn(m.ctx, validation.MidTurnAttempt{Captured: captured, ValidationID: m.request.RunID, AttemptID: attempt, RunID: execution, Check: check, Environment: environment, CheckSHA256: selected.CheckSHA256, EnvironmentSHA256: selected.EnvironmentSHA256, InventorySHA256: selected.InventorySHA256, RunnerSHA256: runner, AdapterSHA256: adapter, DependencyRoot: filepath.Join(s.colony, "validation", "dependencies", environment.DependencyManifestSHA256.String()[:16]), Deadline: m.deadline, StopGrace: time.Duration(m.request.Bounds.StopGraceMS) * time.Millisecond,
			Bind: func(ctx context.Context, facts validation.MidTurnBinding) (ledger.Digest, error) {
				start := ledger.ValidationMidTurnCheckStarted{RunID: m.request.RunID, AttemptID: attempt, ExecutionID: execution, Ordinal: int64(ordinal + 1), CheckID: check.CheckID, RunnerSHA256: facts.RunnerSHA256, AdapterSHA256: facts.AdapterSHA256, Backend: midTurnBackend, NativeRootID: facts.NativeRootID, WallMS: facts.WallMS, StopGraceMS: facts.StopGraceMS}
				s.mu.Lock()
				run := s.p.midturn[m.request.RunID]
				binding := midTurnBinding(s.store.Colony(), run, start)
				s.mu.Unlock()
				raw, err := binding.Encode()
				return sha256.Sum256(raw), err
			},
		}, validation.MidTurnNotices{
			Prepared: func(ctx context.Context, inputs validation.MidTurnInputs) error {
				if err := s.publishMidTurnBodies(ctx, m.turn.credential, []loopContent{{raw: inputs.MaterializedManifest}, {raw: inputs.OverlayManifest}}); err != nil {
					return err
				}
				start := ledger.ValidationMidTurnCheckStarted{RunID: m.request.RunID, AttemptID: attempt, ExecutionID: execution, Ordinal: int64(ordinal + 1), CheckID: check.CheckID, RunnerSHA256: inputs.RunnerSHA256, AdapterSHA256: inputs.AdapterSHA256, BindingSHA256: inputs.BindingSHA256, Backend: midTurnBackend, NativeRootID: inputs.NativeRootID, WallMS: inputs.WallMS, StopGraceMS: inputs.StopGraceMS}
				_, err := s.midTurnTransition(ctx, m.request.RunID, "start", ledger.MidTurnStartArguments(start), nil, true)
				if err == nil {
					started = &start
				}
				return err
			},
			Started: func(pid int) {
				if s.deps.midTurnStarted != nil {
					s.deps.midTurnStarted(m.request.RunID, int64(ordinal+1), pid)
				}
			},
		})
	} else {
		err = errors.Join(err, adapterErr)
	}
	finish := result.Finish()
	facts, observed := result.MidTurn()
	if finish.ValidationID == (uuid.UUID{}) {
		finish = ledger.ValidationAttemptFinished{ValidationID: m.request.RunID, AttemptID: attempt, RunID: execution, Outcome: "infra_failure", Reason: "environment_unavailable", ClosureProof: "not_started", Canary: ledger.ValidationCanaryResult{State: "not_run", TemplateSHA256: check.Canary.TemplateSHA256}, RequiredResults: []ledger.ValidationRequiredResult{}, Artifacts: []ledger.ValidationArtifact{}, InputIntegrity: "unavailable"}
	}
	// Started attempts are the engine's facts, not an interpretation of its
	// diagnostic error. Before a start, map only context/capacity cuts and our
	// Prepared guard refusal. Other engine errors retain their own finish;
	// unsupported adapters are screened at admission.
	if !finish.Started {
		var refusal *midTurnRefusal
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			finish.Outcome, finish.Reason = "incomplete", "timeout"
		case errors.Is(err, context.Canceled):
			finish.Outcome, finish.Reason = "incomplete", "checks_cancelled"
		case errors.Is(err, validation.ErrNativeCapacity):
			finish.Outcome, finish.Reason = "infra_failure", "checks_staging_capacity"
		case errors.As(err, &refusal):
			finish.Outcome, finish.Reason = "incomplete", refusal.reason
		}
	}
	out := ledger.ValidationMidTurnCheckFinished{RunID: m.request.RunID, Ordinal: int64(ordinal + 1), CheckID: check.CheckID, Outcome: finish.Outcome, Reason: finish.Reason, Attempt: &finish, NativeState: "not_started", Artifacts: []ledger.ValidationArtifact{}}
	if observed {
		elapsed := max(int64(0), int64(facts.Elapsed))
		out.ElapsedNS = &elapsed
		if started != nil {
			out.NativeState, out.NativeRootID, out.NativeRunID = facts.State, facts.RootID, facts.RunID
			if facts.State != "not_started" && len(facts.Receipt) != 0 {
				out.Artifacts = append(out.Artifacts, ledger.ValidationArtifact{Kind: "native_receipt", SHA256: sha256.Sum256(facts.Receipt), Bytes: int64(len(facts.Receipt)), Complete: facts.ReceiptComplete})
			}
		}
	}
	if finish.Outcome == "passed" && (started == nil || !observed || facts.State != "closed" || facts.RootID != started.NativeRootID || facts.RunID == (uuid.UUID{}) || !facts.ReceiptComplete || len(out.Artifacts) == 0) {
		return result, out, ErrIntegrity
	}
	if len(out.Artifacts) != 0 || len(finish.Artifacts) != 0 {
		out.PinID = uuid.NewV7()
	}
	return result, out, err
}

func (s *Service) publishMidTurnBodies(ctx context.Context, credential uuid.UUID, bodies []loopContent) error {
	publishing := false
	err := s.withLoopContent(credential, bodies, func() error {
		publishing = true
		for _, body := range bodies {
			if _, _, err := s.store.PublishBody(ctx, bytes.NewReader(body.raw)); err != nil {
				if ctx.Err() == nil {
					return errors.Join(errMidTurnRecording, err)
				}
				return err
			}
		}
		return nil
	})
	if err != nil && !publishing {
		return midTurnRefuse("checks_content_invalid", "")
	}
	return err
}

func (s *Service) midTurnRecordFinish(m *midTurnPlan, result validation.Result, finish *ledger.ValidationMidTurnCheckFinished) error {
	bodies := result.Bodies()
	if facts, ok := result.MidTurn(); ok && len(finish.Artifacts) != 0 {
		bodies[sha256.Sum256(facts.Receipt)] = facts.Receipt
	}
	var refs []ledger.Digest
	var raw []loopContent
	for digest, body := range bodies {
		plain := false
		for _, artifact := range finish.Attempt.Artifacts {
			plain = plain || artifact.SHA256 == digest && (artifact.Kind == "stdout" || artifact.Kind == "stderr")
		}
		refs = append(refs, digest)
		raw = append(raw, loopContent{raw: body, text: plain})
	}
	if err := s.publishMidTurnBodies(context.Background(), m.turn.credential, raw); err != nil {
		var refusal *midTurnRefusal
		if !errors.As(err, &refusal) || refusal.reason != "checks_content_invalid" {
			return err
		}
		// No member of the set was published. Retain process/status evidence,
		// but no receipt can refer back to a rejected collected-data body.
		finish.Outcome, finish.Reason = "incomplete", "checks_content_invalid"
		finish.Attempt.Outcome, finish.Attempt.Reason = finish.Outcome, finish.Reason
		finish.Attempt.Artifacts = []ledger.ValidationArtifact{}
		finish.Artifacts = []ledger.ValidationArtifact{}
		finish.PinID, refs = uuid.UUID{}, nil
	}
	_, err := s.midTurnTransition(context.Background(), m.request.RunID, "finish", ledger.MidTurnFinishArguments(*finish), refs, false)
	return err
}

func (s *Service) midTurnFailed(runtime *validationRuntime, err error) {
	type failed struct {
		live  *loopLive
		cause session.ChecksCause
	}
	var affected []failed
	s.mu.Lock()
	runtime.midTurnFailure = errors.Join(runtime.midTurnFailure, err)
	for id, plan := range runtime.pending {
		run := s.p.midturn[id]
		if plan.midturn == nil || run == nil || run.ending != nil {
			continue
		}
		cause := midTurnCause("checks_recording_failed", "")
		cause.RunID = id
		for _, attempt := range run.attempts {
			if attempt.start != nil && attempt.finish == nil {
				cause.CheckName = run.request.WorkspaceID.String() + ":" + attempt.start.CheckID
				break
			}
		}
		affected = append(affected, failed{plan.midturn.turn.live, cause})
	}
	s.mu.Unlock()
	for _, item := range affected {
		item.live.close("discarded", nil, &session.ChecksError{Cause: item.cause, Err: ErrUnavailable})
	}
}

func midTurnStopReason(m *midTurnPlan, err error) (string, string) {
	if errors.Is(err, context.DeadlineExceeded) || !time.Now().Before(m.deadline) {
		return "unavailable", "checks_time_bound"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrContinuationStale) {
		return "cancelled", "checks_cancelled"
	}
	var refusal *midTurnRefusal
	if errors.As(err, &refusal) {
		return "unavailable", refusal.reason
	}
	var busy *workspace.BusyError
	if errors.As(err, &busy) && busy.Reason == "context_busy" {
		return "unavailable", "checks_capture_busy"
	}
	return "unavailable", "subject_unavailable"
}

// Never release the subject or remove its parent through a replacement.
func (c *midTurnCapture) release(removeRoot bool) error {
	sameRoot := func() bool {
		info, err := validationDirectory(c.root)
		return err == nil && info != nil && os.SameFile(c.info, info)
	}
	if c.scratch != nil {
		if !sameRoot() {
			return ErrUnavailable
		}
		if err := c.scratch.Release(); err != nil {
			return err
		}
	}
	if removeRoot {
		if !sameRoot() {
			return ErrUnavailable
		}
		return os.Remove(c.root)
	}
	return nil
}

func midTurnEndArguments(run *midTurnRun, outcome, reason, resources string, elapsed *int64) ledger.MidTurnEndArguments {
	a := ledger.MidTurnEndArguments{RunID: run.request.RunID, Outcome: outcome, Reason: reason, CapturedSequence: run.captureSequence, FinishedSequences: []int64{}, NotRunCheckIDs: []string{}, ResourceState: resources, ElapsedNS: elapsed, ChargedMS: run.request.BudgetMS}
	started, quarantine := false, false
	for i, attempt := range run.attempts {
		started = started || attempt.start != nil
		if attempt.finish == nil {
			a.NotRunCheckIDs = append(a.NotRunCheckIDs, run.request.Checks[i].CheckID)
		} else {
			a.FinishedSequences = append(a.FinishedSequences, attempt.sequence)
			quarantine = quarantine || attempt.finish.NativeState == "quarantined" || attempt.finish.Attempt != nil && attempt.finish.Attempt.ClosureProof == "unconfirmed"
		}
	}
	if quarantine {
		a.ResourceState = "quarantined"
	}
	if run.capture == nil && !started {
		a.ResourceState = "not_started"
	}
	if elapsed != nil {
		a.ChargedMS = *elapsed / int64(time.Millisecond)
		if *elapsed%int64(time.Millisecond) != 0 {
			a.ChargedMS++
		}
	}
	return a
}

func (s *Service) finishMidTurn(runtime *validationRuntime, plan validationPlan, outcome, reason, resources string) error {
	m := plan.midturn
	ids := submissionIDs{m.turn.origin.AgentID, m.turn.origin.SessionID, m.turn.origin.ContextID}
	release, err := s.acquireScope(context.Background(), keyFor(ids, "context"))
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	defer func() {
		s.mu.Unlock()
		if err != nil {
			s.midTurnFailed(runtime, err)
		}
	}()
	_, err = s.commitMidTurnLocked(context.Background(), uuid.NewV7(), func(*historyReadSet) (ledger.MidTurnSubmission, []ledger.Digest, error) {
		run := s.p.midturn[m.request.RunID]
		if run == nil || run.ending != nil {
			return ledger.MidTurnSubmission{}, nil, ErrContinuationStale
		}
		if m.stopOutcome != "" {
			outcome, reason = m.stopOutcome, m.stopReason
		}
		elapsed := max(int64(0), int64(time.Since(m.admitted)))
		a := midTurnEndArguments(run, outcome, reason, resources, &elapsed)
		return ledger.MidTurnSubmission{Schema: 14, Actor: "core", Origin: run.origin, TurnID: run.turn, Operation: "checks.end", ExpectedVersion: run.version, Arguments: a}, nil, nil
	})
	if err != nil {
		return err
	}
	id := m.request.RunID
	if state := s.p.midturn[id].ending.ResourceState; state == "quarantined" || state == "cleanup_pending" {
		runtime.recoveryPending++
		runtime.reconciled = false
		if live := runtime.live[id]; live != nil {
			live.quarantined = true
		}
	} else {
		delete(runtime.live, id)
		delete(runtime.pending, id)
	}
	s.dispatchValidationsLocked()
	return nil
}

func (s *Service) runMidTurn(runtime *validationRuntime, plan validationPlan, live *validationLive) {
	m := plan.midturn
	defer func() {
		m.cancel()
		close(live.done)
		s.signalPromotions()
	}()
	captured, err := s.midTurnCapture(runtime, plan)
	if errors.Is(err, errMidTurnRecording) {
		s.midTurnFailed(runtime, err)
		return
	}
	outcome, reason := "finished", "completed"
	cleanupPending, quarantined := false, false
	if err != nil {
		outcome, reason = midTurnStopReason(m, err)
	} else {
		for i := range plan.checks {
			s.mu.Lock()
			highWaiting := i > 0 && s.validationHighQueuedLocked()
			stopping := runtime.stopping || m.stopOutcome != ""
			s.mu.Unlock()
			if stopping || m.ctx.Err() != nil {
				outcome, reason = midTurnStopReason(m, m.ctx.Err())
				break
			}
			if highWaiting {
				outcome, reason = "unavailable", "checks_priority_waiting"
				break
			}
			if time.Until(m.deadline) <= time.Duration(m.request.Bounds.StopGraceMS)*time.Millisecond {
				outcome, reason = "unavailable", "checks_time_bound"
				break
			}
			result, finish, runErr := s.midTurnAttempt(runtime, plan, captured.scratch, i)
			if errors.Is(runErr, errMidTurnRecording) || errors.Is(runErr, ErrIntegrity) {
				s.midTurnFailed(runtime, runErr)
				return
			}
			if err := s.midTurnRecordFinish(m, result, &finish); err != nil {
				s.midTurnFailed(runtime, err)
				return
			}
			quarantined = finish.NativeState == "quarantined" || finish.Attempt.ClosureProof == "unconfirmed"
			if _, exists := result.MidTurn(); exists && result.Release() != nil {
				cleanupPending = true
			}
			s.mu.Lock()
			hasStart := s.p.midturn[m.request.RunID].attempts[i].start != nil
			s.mu.Unlock()
			// The engine reserves stop grace before the outer deadline.
			// A timeout at that inner boundary is the run's cut, not a
			// relabelled attempt: keep the engine finish and wrap its ending.
			if finish.Reason == "timeout" && time.Until(m.deadline).Milliseconds() <= m.request.Bounds.StopGraceMS {
				outcome, reason = "unavailable", "checks_time_bound"
				break
			}
			if m.ctx.Err() != nil || errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) || finish.Reason == "checks_time_bound" {
				outcome, reason = midTurnStopReason(m, errors.Join(m.ctx.Err(), runErr))
				break
			}
			if !hasStart || quarantined || finish.Outcome != "passed" && finish.Outcome != "failed" {
				outcome, reason = "unavailable", finish.Reason
				break
			}
		}
	}
	if !quarantined && captured != nil && captured.release(!cleanupPending) != nil {
		cleanupPending = true
	}
	resources := "released"
	if cleanupPending {
		resources = "cleanup_pending"
	}
	_ = s.finishMidTurn(runtime, plan, outcome, reason, resources)
}

// Called without any scope, Service or loop lock. A queued finalizer claims
// its plan under mu without acquiring a lane or a resource reservation.
func (s *Service) stopMidTurn(ctx context.Context, id uuid.UUID, outcome, reason string) (uint64, error) {
	s.mu.Lock()
	run := s.p.midturn[id]
	if run == nil {
		s.mu.Unlock()
		return 0, nil
	}
	if run.ending != nil {
		receipt := uint64(run.endingReceipt)
		s.mu.Unlock()
		return receipt, nil
	}
	runtime := s.validation
	if runtime == nil || runtime.pending[id].midturn == nil {
		s.mu.Unlock()
		return 0, &BusyError{Reason: "child_unended"}
	}
	plan := runtime.pending[id]
	m := plan.midturn
	if m.stopOutcome == "" {
		m.stopOutcome, m.stopReason = outcome, reason
	}
	m.cancel()
	finalize := runtime.live[id] == nil && !m.finalizing
	if finalize {
		m.finalizing = true
	}
	s.mu.Unlock()
	if finalize {
		err := s.finishMidTurn(runtime, plan, outcome, reason, "not_started")
		close(m.done)
		if err != nil {
			return 0, err
		}
	} else {
		select {
		case <-m.done:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if run := s.p.midturn[id]; run != nil && run.ending != nil {
		return uint64(run.endingReceipt), nil
	}
	return 0, midTurnRefuse("checks_recording_failed", "checks")
}

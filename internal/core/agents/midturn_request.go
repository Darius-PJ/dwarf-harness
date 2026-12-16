package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"slices"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
)

type midTurnRefusal struct{ outcome, reason, name, allowed string }

func (e *midTurnRefusal) Error() string { return "checks.run: " + e.reason }
func midTurnRefuse(reason, name string) error {
	outcome := "unavailable"
	switch reason {
	case "checks_read_scope":
		outcome = "denied"
	case "checks_undeclared":
		outcome = "invalid_argument"
	case "checks_queue_full":
		outcome = "busy"
	case "checks_result_bound":
		outcome = "too_large"
	}
	return &midTurnRefusal{outcome: outcome, reason: reason, name: name}
}

// Only a process-local admitted plan may enter the shared dispatcher. Replayed
// runs have no plan, so neither recovery holds nor old quarantines reserve it.
// Mutable fields are protected by Service.mu. The deadline never restarts.
type midTurnPlan struct {
	request                 ledger.ValidationMidTurnRequested
	turn                    *loopTurn
	admitted, deadline      time.Time
	ctx                     context.Context
	cancel                  context.CancelFunc
	done                    chan struct{}
	stopOutcome, stopReason string
	finalizing              bool // serializes cancellation of a queued run without taking a lane
}

func (s *Service) midTurnToolAuthority(t *loopTurn, inv *loopInvocation) error {
	if inv.normalized.Target == nil {
		return ErrDenied
	}
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	release, err := s.acquireScope(t.ctx, keyFor(ids, "context"))
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepareHistoryLocked(t.ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		inv.grant = uuid.UUID{}
		grants := make([]uuid.UUID, 0, len(s.p.grants))
		for id, grant := range s.p.grants {
			if grant.definition.Grantee == ledger.Binding(bindingOf(t.origin)) {
				grants = append(grants, id)
			}
		}
		slices.SortFunc(grants, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		for _, id := range grants {
			_, _, err := s.midTurnReadScope(t.ctx, reads, t.origin, *inv.normalized.Target, id)
			if err == nil {
				inv.grant = id
				return nil
			}
			if isHistoryNeed(err) {
				return err
			}
		}
		return ErrDenied
	})
}

func (s *Service) midTurnReadScope(ctx context.Context, reads *historyReadSet, origin ledger.Origin, target ledger.Resource, grant uuid.UUID) (uuid.UUID, int64, error) {
	if target.Kind != "workspace" || target.Binding != ledger.Binding(bindingOf(origin)) || target.PathPrefix != "" {
		return uuid.UUID{}, 0, ErrDenied
	}
	g, found, err := s.loadGrant(ctx, reads, grant, s.p.through)
	if err != nil {
		return uuid.UUID{}, 0, err
	}
	if !found || g.definition.Grantee != target.Binding {
		return uuid.UUID{}, 0, ErrDenied
	}
	if _, err := s.authorize(ctx, reads, origin, grant, "file.read", []ledger.Resource{target}, nil, 0, s.p.through); err != nil {
		return uuid.UUID{}, 0, err
	}
	if err := s.workspaceReady(ctx, reads, target, s.p.through); err != nil {
		return uuid.UUID{}, 0, err
	}
	for id, scratch := range s.p.scratches {
		if !scratch.closed && scratch.WorkspaceID == target.WorkspaceID && scratch.ContextID == origin.ContextID && scratch.ParentScratchID == (uuid.UUID{}) {
			return id, int64(g.sequence), nil
		}
	}
	return uuid.UUID{}, 0, ErrDenied
}

func (s *Service) midTurnBody(ctx context.Context, reads *historyReadSet, workspaceID uuid.UUID, digest ledger.Digest, purpose string) ([]byte, error) {
	return readHistory(ctx, reads, 0, s.p.through, directoryHistoryKey{ID: workspaceID, Selection: directoryReadSelection{Purpose: purpose + digest.String()}}, func(ctx context.Context) ([]byte, error) {
		body, err := s.store.ReadBody(ctx, digest)
		if err == nil && ledger.Digest(sha256.Sum256(body)) != digest {
			err = ErrIntegrity
		}
		return body, err
	})
}

// Every precondition is recomputed during both phases, including after an
// unlocked history read. No old tail or queue decision survives that read.
func (s *Service) midTurnAdmission(ctx context.Context, reads *historyReadSet, t *loopTurn, inv *loopInvocation, promised bool) (validationPlan, error) {
	var plan validationPlan
	runtime := s.validation
	if runtime == nil || runtime.capacity == nil || runtime.capacity.MidTurnChecks == nil {
		return plan, midTurnRefuse("checks_disabled", "validation_capacity.mid_turn_checks")
	}
	if inv.normalized.Target == nil {
		return plan, midTurnRefuse("checks_read_scope", inv.grant.String())
	}
	target := *inv.normalized.Target
	root, grantSequence, err := s.midTurnReadScope(ctx, reads, t.origin, target, inv.grant)
	if err != nil {
		if isHistoryNeed(err) {
			return plan, err
		}
		return plan, midTurnRefuse("checks_read_scope", inv.grant.String())
	}
	kind, id := "tool", inv.id
	if promised {
		kind, id = "midturn_checks", inv.effectID
	}
	if err := s.guardedContinuation(ctx, reads, t.origin, t.id, kind, id, inv.effectID, s.p.through); err != nil {
		return plan, err
	}
	if err := s.guardEligibility(t.origin, eligibilityWork{turn: t.id}, s.p.through); err != nil {
		return plan, err
	}
	work, found, err := s.loadWork(ctx, reads, t.id, s.p.through)
	if err != nil {
		return plan, err
	}
	if !found || work.ended || work.origin != t.origin || ctx.Err() != nil {
		return plan, ErrContinuationStale
	}
	witnesses, err := s.validationWitnesses(ctx, reads, target.WorkspaceID, t.id, s.p.through)
	if err != nil {
		return plan, err
	}
	activation := witnesses[ledger.TypePolicyActivated]
	active, err := ledger.DecodePolicyActivated(activation.Payload)
	if err != nil {
		return plan, err
	}
	requested := ledger.ValidationMidTurnRequested{RunID: inv.effectID, ToolID: inv.id, ToolStartedSequence: int64(inv.started.first + 1), RequestSHA256: inv.normalized.SHA256, RootScratchID: root, WorkspaceID: target.WorkspaceID, ReadGrantID: inv.grant, ReadGrantSequence: grantSequence, TurnBoundSequence: int64(t.binding.first + 1), TurnPolicySHA256: t.binding.bound.PolicyObject.SHA256, ActivationRecordHash: validationRecordHash(activation), Checks: []ledger.MidTurnCheck{}, RunOrdinal: 1}
	for _, policy := range active.WorkspacePolicies {
		if policy.WorkspaceID == target.WorkspaceID {
			requested.CheckPolicyHash, requested.EnvironmentPolicyHash = policy.CheckPolicyHash, policy.EnvironmentPolicyHash
		}
	}
	body, err := s.midTurnBody(ctx, reads, target.WorkspaceID, requested.CheckPolicyHash, "midturn-checks-policy:")
	if err != nil {
		return plan, err
	}
	checks, _, err := ledger.LoadWorkspaceChecks(body)
	if err != nil || checks.WorkspaceID != target.WorkspaceID {
		return plan, midTurnRefuse("definition_unavailable", "checks")
	}
	var args struct {
		Schema int      `json:"schema"`
		Checks []string `json:"checks"`
	}
	if decodeLoopJSON(inv.normalized.Arguments, &args) != nil {
		return plan, ErrInvalid
	}
	selected := make(map[string]bool, len(args.Checks))
	for _, name := range args.Checks {
		selected[name[37:]] = true
		declared := false
		for _, check := range checks.Checks {
			declared = declared || check.CheckID == name[37:]
		}
		if !declared {
			return plan, &midTurnRefusal{outcome: "invalid_argument", reason: "checks_undeclared", name: name, allowed: midTurnAllowed(t, inv, "checks_undeclared", name, checks)}
		}
	}
	if !midTurnFactsFit(t, inv, checks, selected) {
		return plan, midTurnRefuse("checks_result_bound", "turn_policy.max_result_bytes")
	}
	if runtime.engine == nil {
		return plan, midTurnRefuse("unsupported_platform", "")
	}
	for _, check := range checks.Checks {
		if !selected[check.CheckID] {
			continue
		}
		if (check.Adapter != "go-test-json" && check.Adapter != "python-unittest") || check.AdapterVersion != 1 {
			return plan, midTurnRefuse("checks_adapter_unsupported", target.WorkspaceID.String()+":"+check.CheckID)
		}
		plan.checks = append(plan.checks, check)
	}
	b := *runtime.capacity.MidTurnChecks
	requested.Bounds = ledger.MidTurnBounds{MaxRunsPerTurn: b.MaxRunsPerTurn, TotalMS: b.TotalMS, StopGraceMS: b.StopGraceMS}
	for _, prior := range s.p.midturn {
		if prior.turn != t.id {
			continue
		}
		if prior.ending == nil {
			return plan, midTurnRefuse("checks_queue_full", "validation_capacity.jobs_per_pair")
		}
		requested.Bounds = prior.request.Bounds
		if requested.RunOrdinal == math.MaxInt64 || prior.ending.ChargedMS > math.MaxInt64-requested.SpentMS {
			return plan, midTurnRefuse("checks_time_bound", "mid_turn_checks.total_ms")
		}
		requested.RunOrdinal++
		requested.SpentMS += prior.ending.ChargedMS
	}
	if requested.RunOrdinal > requested.Bounds.MaxRunsPerTurn {
		return plan, midTurnRefuse("checks_run_bound", "mid_turn_checks.max_runs_per_turn")
	}
	remaining := requested.Bounds.TotalMS - requested.SpentMS
	if remaining <= requested.Bounds.StopGraceMS {
		return plan, midTurnRefuse("checks_time_bound", "mid_turn_checks.total_ms")
	}
	left := time.Until(time.Unix(0, t.policy.DeadlineUTCNS)).Milliseconds()
	if left <= requested.Bounds.StopGraceMS {
		return plan, midTurnRefuse("checks_time_bound", "turn.deadline_utc_ns")
	}
	requested.BudgetMS = min(remaining, left)
	jobs, pair := int64(0), int64(0)
	for id, p := range runtime.pending {
		if id == inv.effectID || p.midturn == nil || s.p.midturn[id] != nil && s.p.midturn[id].ending != nil {
			continue
		}
		jobs++
		if p.midturn.turn.origin.ContextID == t.origin.ContextID && p.midturn.request.WorkspaceID == target.WorkspaceID {
			pair++
		}
	}
	if jobs >= runtime.capacity.QueuedJobs {
		return plan, midTurnRefuse("checks_queue_full", "validation_capacity.queued_jobs")
	}
	if pair >= runtime.capacity.JobsPerPair {
		return plan, midTurnRefuse("checks_queue_full", "validation_capacity.jobs_per_pair")
	}
	body, err = s.midTurnBody(ctx, reads, target.WorkspaceID, requested.EnvironmentPolicyHash, "midturn-environment-policy:")
	if err != nil {
		return plan, err
	}
	environments, _, err := ledger.LoadEnvironmentPolicy(body)
	if err != nil || environments.WorkspaceID != target.WorkspaceID {
		return plan, midTurnRefuse("environment_unavailable", "checks")
	}
	plan.resources = runtime.capacity.PerJob
	for _, check := range plan.checks {
		var environment ledger.EnvironmentSpec
		for _, e := range environments.Environments {
			if e.EnvironmentID == check.EnvironmentID {
				environment = e
				break
			}
		}
		checkBytes, checkErr := check.CheckPreimage()
		environmentBytes, environmentErr := environment.EnvironmentPreimage()
		inventoryBytes, inventoryErr := check.InventoryPreimage()
		if checkErr != nil || environmentErr != nil || inventoryErr != nil {
			return plan, midTurnRefuse("definition_unavailable", target.WorkspaceID.String()+":"+check.CheckID)
		}
		requested.Checks = append(requested.Checks, ledger.MidTurnCheck{CheckID: check.CheckID, CheckSHA256: sha256.Sum256(checkBytes), EnvironmentSHA256: sha256.Sum256(environmentBytes), InventorySHA256: sha256.Sum256(inventoryBytes)})
		plan.environments = append(plan.environments, environment)
		if check.Adapter == "python-unittest" {
			manifest, err := s.midTurnBody(ctx, reads, target.WorkspaceID, environment.ToolchainManifestSHA256, "midturn-toolchain:")
			if err != nil {
				return plan, err
			}
			template, err := validation.CanaryTemplate(check.Adapter, check.AdapterVersion)
			if err != nil {
				return plan, err
			}
			// This is only what admission knows: the interpreter and template
			// bytes, three run files and three directory seeds. The engine checks
			// the complete driver, plan, canary and current subject before Prepared.
			files, size, over := int64(6), int64(len(template)), false
			_, err = ledger.LoadFileManifest(bytes.NewReader(manifest), int64(runtime.profile.MaxFiles), func(file ledger.ValidationFile) error {
				files++
				if file.Bytes > runtime.capacity.PerJob.MaterializedBytes-size {
					over = true
				} else {
					size += file.Bytes
				}
				return nil
			})
			if err != nil || over || size > runtime.capacity.PerJob.MaterializedBytes || files > int64(runtime.profile.MaxFiles) {
				return plan, midTurnRefuse("checks_native_capacity", "validation_capacity.per_job.materialized_bytes")
			}
		}
	}
	if runtime.midTurnFailure != nil {
		return plan, midTurnRefuse("checks_recording_failed", "checks")
	}
	if runtime.stopping {
		return plan, midTurnRefuse("checks_stopping", "")
	}
	if !runtime.reconciled || !runtime.midTurnReconciled {
		return plan, midTurnRefuse("checks_recovery_pending", "")
	}
	plan.midturn = &midTurnPlan{request: requested, turn: t}
	return plan, nil
}

func (r *loopRuntime) checks(t *loopTurn, inv *loopInvocation) (any, uint64, error) {
	s := r.service
	if err := s.enter(t.ctx); err != nil {
		return nil, 0, midTurnPromisedError(err)
	}
	defer s.active.Done()
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	release, err := s.acquireScope(t.ctx, keyFor(ids, "context"))
	if err != nil {
		return nil, 0, midTurnPromisedError(err)
	}
	// The scope spans the promise, request and sourced promise. owner.stop
	// cannot snapshot a source-zero promise after its request has committed.
	s.mu.Lock()
	var plan validationPlan
	var prior *midTurnRun
	var promised bool
	err = s.prepareHistoryLocked(t.ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		prior = s.p.midturn[inv.effectID]
		if prior != nil {
			if prior.origin != t.origin || prior.turn != t.id || prior.request.ToolID != inv.id || prior.request.RequestSHA256 != inv.normalized.SHA256 {
				return ErrCommandMismatch
			}
			plan = s.validation.pending[inv.effectID]
			return nil
		}
		owner, err := s.loadContinuation(t.ctx, reads, t.id, s.p.through)
		if err != nil {
			return err
		}
		promised = slices.ContainsFunc(owner.Snapshot.Pending, func(p ledger.ContinuationPending) bool {
			return p.Kind == "midturn_checks" && p.ID == inv.effectID
		})
		plan, err = s.midTurnAdmission(t.ctx, reads, t, inv, promised)
		return err
	})
	if err == nil && prior == nil {
		// A requestless plan reserves only the queue and pair place. The
		// dispatcher requires its durable request before it can select it.
		s.validation.pending[inv.effectID] = plan
	}
	s.mu.Unlock()
	if err != nil {
		release()
		if promised {
			err = midTurnPromisedError(err)
		}
		return nil, 0, err
	}
	defer func() {
		s.mu.Lock()
		if s.p.midturn[inv.effectID] == nil && s.validation != nil {
			delete(s.validation.pending, inv.effectID)
		}
		s.mu.Unlock()
	}()
	if prior == nil {
		promise := ledger.ContinuationPending{Kind: "midturn_checks", ID: inv.effectID, CommandID: inv.effectID, ExpectedVersion: 1}
		if !promised {
			owner, err := r.recordPending(t, promise)
			if err != nil {
				release()
				return nil, 0, midTurnPromisedError(err)
			}
			inv.token = owner.token(inv.id)
		}
		pin := uuid.NewV7()
		s.mu.Lock()
		_, err = s.commitMidTurnLocked(t.ctx, inv.effectID, func(reads *historyReadSet) (ledger.MidTurnSubmission, []ledger.Digest, error) {
			var err error
			plan, err = s.midTurnAdmission(t.ctx, reads, t, inv, true)
			if err != nil {
				return ledger.MidTurnSubmission{}, nil, err
			}
			plan.midturn.request.PinID = pin
			plan.midturn.admitted = time.Now()
			plan.midturn.deadline = plan.midturn.admitted.Add(time.Duration(plan.midturn.request.BudgetMS) * time.Millisecond)
			return ledger.MidTurnSubmission{Schema: 14, Actor: "core", Origin: t.origin, TurnID: t.id, Operation: "checks.run", Arguments: ledger.MidTurnRunArguments(plan.midturn.request)}, nil, nil
		})
		if err == nil {
			prior = s.p.midturn[inv.effectID]
			plan.midturn.ctx, plan.midturn.cancel = context.WithDeadline(t.ctx, plan.midturn.deadline)
			plan.midturn.done = make(chan struct{})
			s.validation.pending[inv.effectID] = plan
			promise.SourceSequence = int64(prior.sequence)
		}
		s.mu.Unlock()
		if err != nil {
			release()
			return nil, 0, midTurnPromisedError(err)
		}
		owner, err := r.recordPending(t, promise)
		if err == nil {
			inv.token = owner.token(inv.id)
		}
		s.mu.Lock()
		runtime := s.validation
		if err == nil {
			s.dispatchValidationsLocked()
		}
		s.mu.Unlock()
		if err != nil {
			release()
			s.midTurnFailed(runtime, err)
			return nil, 0, &BusyError{Reason: "child_unended"}
		}
	}
	release()
	if prior.ending == nil {
		if plan.midturn == nil {
			return nil, 0, &BusyError{Reason: "child_unended"}
		}
		select {
		case <-plan.midturn.done:
		case <-plan.midturn.ctx.Done():
			outcome, reason := "cancelled", "checks_cancelled"
			if errors.Is(plan.midturn.ctx.Err(), context.DeadlineExceeded) {
				outcome, reason = "unavailable", "checks_time_bound"
			}
			if _, err := s.stopMidTurn(context.Background(), inv.effectID, outcome, reason); err != nil {
				return nil, 0, midTurnPromisedError(err)
			}
		}
	}
	s.mu.Lock()
	current := s.p.midturn[inv.effectID]
	if current == nil || current.ending == nil {
		s.mu.Unlock()
		return nil, 0, &BusyError{Reason: "child_unended"}
	}
	current = current.clone()
	stopping := s.validation != nil && s.validation.stopping
	s.mu.Unlock()
	if stopping || current.ending.Reason == "checks_interrupted" {
		if err := r.noteStop(t, "shutdown"); err != nil {
			return nil, 0, err
		}
		return nil, 0, &BusyError{Reason: "child_unended"}
	}
	if current.ending.Reason == "checks_content_invalid" {
		return nil, uint64(current.endingReceipt), midTurnRefuse("checks_content_invalid", "")
	}
	out, err := s.midTurnResult(context.Background(), current, t.policy.MaxResultBytes)
	return out, uint64(current.endingReceipt), err
}

// A promise remains a child until the ordinary stop/reconciliation path ends
// it. Refusing a second admission phase cannot turn it into a tool result.
func midTurnPromisedError(err error) error {
	if errors.Is(err, ErrDenied) || loopBusy(err) || errors.Is(err, session.ErrEligibilityHeld) {
		return err
	}
	var refusal *midTurnRefusal
	if errors.As(err, &refusal) && refusal.reason == "checks_read_scope" {
		return ErrDenied
	}
	return &BusyError{Reason: "child_unended"}
}

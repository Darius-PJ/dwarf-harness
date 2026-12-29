package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// AttachValidations configures inert startup state. ReconcileValidations must
// complete before admission; replay never populates this runtime's dispatch map.
func (s *Service) AttachValidations(ctx context.Context, options ValidationOptions) error {
	if err := s.enter(ctx); err != nil {
		return err
	}
	defer s.active.Done()
	if options.Workspace == nil {
		return ErrInvalid
	}
	r := &validationRuntime{workspace: options.Workspace, live: map[uuid.UUID]*validationLive{}, pending: map[uuid.UUID]validationPlan{}, runsRoot: filepath.Join(s.colony, "validation", "runs")}
	if options.Capacity != nil && options.Capacity.Validation != nil {
		r.profile = *options.Capacity
		capacity := *options.Capacity.Validation
		if capacity.MidTurnChecks != nil {
			bounds := *capacity.MidTurnChecks
			capacity.MidTurnChecks = &bounds
		}
		if err := capacity.Validate(); err != nil {
			return &ValidationRefusal{Operation: "validation.attach", Class: "invalid", Reason: "invalid_capacity", Name: "validation_capacity"}
		}
		r.capacity, r.profile.Validation = &capacity, &capacity
		store, ok := s.store.(*ledgerstore.Store)
		if !ok {
			return ErrInvalid
		}
		engine, err := validation.New(validation.Config{ColonyRoot: s.colony, Workspace: options.Workspace, Store: store, RunsRoot: r.runsRoot, SeedRoot: options.SeedRoot, Capacity: r.profile})
		// New is inert. Detect unsupported platforms before creating any
		// validation directory; a supported runner needs its root to exist.
		if errors.Is(err, validation.ErrInvalid) {
			if err := os.MkdirAll(r.runsRoot, 0700); err != nil {
				return &ValidationRefusal{Operation: "validation.attach", Class: "unavailable", Reason: "runner_unavailable", Name: "validation_capacity"}
			}
			engine, err = validation.New(validation.Config{ColonyRoot: s.colony, Workspace: options.Workspace, Store: store, RunsRoot: r.runsRoot, SeedRoot: options.SeedRoot, Capacity: r.profile})
		}
		if err != nil && !errors.Is(err, validation.ErrUnsupported) {
			return &ValidationRefusal{Operation: "validation.attach", Class: "unavailable", Reason: "runner_unavailable", Name: "validation_capacity"}
		}
		r.engine = engine
	}
	r.environmentNames = make(map[ledger.Digest]string)
	s.mu.Lock()
	// StartPromotions can resume a pending landing before the first window.
	// Only a new request, not a grant or a successful result, upgrades the colony.
	legacy := s.p.validation.firstSandboxTrigger == ""
	if legacy && r.engine != nil {
		for _, request := range s.p.promotions {
			if request.receipt != nil && request.endedSequence == 0 {
				r.startupLanding = true
				break
			}
		}
	}
	policies := map[ledger.Digest]bool{}
	for _, definition := range s.p.validation.definitions {
		policies[definition.EnvironmentPolicyHash] = true
	}
	s.mu.Unlock()
	if legacy && r.engine != nil {
		if active, err := r.workspace.ActivePolicy(ctx, ledger.ActorOwner); err == nil {
			for _, policy := range active.Target.WorkspacePolicies {
				body, err := s.store.ReadBody(ctx, policy.CheckPolicyHash)
				if err != nil {
					continue
				}
				if checks, _, err := ledger.LoadWorkspaceChecks(body); err == nil && len(checks.Hooks) != 0 {
					r.automaticHooks = true
					break
				}
			}
		}
	}
	for digest := range policies {
		raw, err := s.store.ReadBody(ctx, digest)
		if err != nil {
			continue
		}
		policy, _, err := ledger.LoadEnvironmentPolicy(raw)
		if err != nil {
			continue
		}
		for _, environment := range policy.Environments {
			raw, err := environment.EnvironmentPreimage()
			if err == nil {
				r.environmentNames[ledger.Digest(sha256.Sum256(raw))] = environment.EnvironmentID
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.validation != nil || s.closed {
		return ErrInvalid
	}
	r.midTurnReconciled = len(s.p.midturn) == 0
	s.validation = r
	return nil
}

// ValidationStartupReason reports the attached runner's capability, independently
// of recovery and shutdown gates. An empty reason means execution is supported.
func (s *Service) ValidationStartupReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.validation == nil || s.validation.capacity == nil {
		return "validation_disabled"
	}
	if s.validation.engine == nil {
		return "unsupported_platform"
	}
	return ""
}

func (s *Service) validationCapacityLocked(ids submissionIDs, workspaceID uuid.UUID, resources workspace.ValidationResources, excludePromotion ...uuid.UUID) error {
	runtime := s.validation
	if runtime == nil || runtime.capacity == nil {
		return validationRefuse("unavailable", "validation_disabled", "validation_capacity")
	}
	capacity := runtime.capacity
	jobs, pair := int64(0), int64(0)
	used := workspace.ValidationResources{}
	over := false
	add := func(total *int64, resource, limit int64) {
		if resource > limit-*total {
			over = true
		} else {
			*total += resource
		}
	}
	charge := func(contextID, sourceWorkspace uuid.UUID, resource workspace.ValidationResources) {
		jobs++
		if contextID == ids.context && sourceWorkspace == workspaceID {
			pair++
		}
		add(&used.MaterializedBytes, resource.MaterializedBytes, capacity.MaterializedBytes)
		add(&used.OutputBytes, resource.OutputBytes, capacity.OutputBytes)
		add(&used.MemoryBytes, resource.MemoryBytes, capacity.MemoryBytes)
		add(&used.Processes, resource.Processes, capacity.Processes)
		add(&used.CPUUnits, resource.CPUUnits, capacity.CPUUnits)
	}
	var excluded uuid.UUID
	if len(excludePromotion) != 0 {
		excluded = excludePromotion[0]
	}
	s.validationReservationsLocked(excluded, func(_ uuid.UUID, contextID, workspaceID uuid.UUID, resources workspace.ValidationResources) {
		charge(contextID, workspaceID, resources)
	})
	if jobs >= capacity.QueuedJobs {
		return validationRefuse("busy", "queue_full", "validation_capacity.queued_jobs")
	}
	if pair >= capacity.JobsPerPair {
		return validationRefuse("busy", "pair_limit", "validation_capacity.jobs_per_pair")
	}
	if over {
		return validationRefuse("busy", "capacity_reserved", "validation_capacity")
	}
	for _, dimension := range []struct {
		used, requested, limit int64
		name                   string
	}{
		{used.MaterializedBytes, resources.MaterializedBytes, capacity.MaterializedBytes, "materialized_bytes"}, {used.OutputBytes, resources.OutputBytes, capacity.OutputBytes, "output_bytes"}, {used.MemoryBytes, resources.MemoryBytes, capacity.MemoryBytes, "memory_bytes"}, {used.Processes, resources.Processes, capacity.Processes, "processes"}, {used.CPUUnits, resources.CPUUnits, capacity.CPUUnits, "cpu_units"},
	} {
		if dimension.used > dimension.limit-dimension.requested {
			return validationRefuse("busy", "capacity_reserved", "validation_capacity."+dimension.name)
		}
	}
	return nil
}

// High admission and low-priority dispatch consume the same reservation facts.
// Mid-turn queue entries never reserve this window.
func (s *Service) validationReservationsLocked(excluded uuid.UUID, visit func(uuid.UUID, uuid.UUID, uuid.UUID, workspace.ValidationResources)) {
	runtime := s.validation
	for id, request := range s.p.validation.requests {
		if request.ending != nil && runtime.live[id] == nil {
			continue
		}
		resource := runtime.capacity.PerJob
		if plan, ok := runtime.pending[id]; ok {
			resource = plan.resources
		}
		visit(id, request.request.Origin.ContextID, request.request.Subject.WorkspaceID, resource)
	}
	for id, plan := range runtime.pending {
		if plan.midturn == nil && s.p.validation.requests[id] == nil {
			p := s.p.promotions[plan.request.Subject.RequestID]
			if plan.request.Trigger.Kind != "promotion" || p.endedSequence != 0 || p.receipt == nil {
				visit(id, plan.request.Origin.ContextID, plan.request.Subject.WorkspaceID, plan.resources)
			}
		}
	}
	for id, admission := range s.promotion.admissions {
		if id != excluded {
			visit(id, admission.origin.ContextID, admission.workspaceID, runtime.capacity.PerJob)
		}
	}
	for id, request := range s.p.promotions {
		if id != excluded && request.receipt != nil && request.endedSequence == 0 && request.validationID == (uuid.UUID{}) {
			visit(id, request.origin.ContextID, request.admission.WorkspaceID, runtime.capacity.PerJob)
		}
	}
}

func (s *Service) validationHighQueuedLocked() bool {
	queued := false
	s.validationReservationsLocked(uuid.UUID{}, func(id, _, _ uuid.UUID, _ workspace.ValidationResources) {
		queued = queued || s.p.validation.requests[id] != nil && s.p.validation.requests[id].state == "queued" && s.validation.live[id] == nil
	})
	return queued
}

func (s *Service) validationRoomLocked(midturn bool, resource workspace.ValidationResources) bool {
	runtime, capacity := s.validation, s.validation.capacity
	left := workspace.ValidationResources{MaterializedBytes: capacity.MaterializedBytes, OutputBytes: capacity.OutputBytes, MemoryBytes: capacity.MemoryBytes, Processes: capacity.Processes, CPUUnits: capacity.CPUUnits}
	fits := true
	charge := func(r workspace.ValidationResources) {
		for _, dimension := range []struct {
			left *int64
			n    int64
		}{
			{&left.MaterializedBytes, r.MaterializedBytes}, {&left.OutputBytes, r.OutputBytes},
			{&left.MemoryBytes, r.MemoryBytes}, {&left.Processes, r.Processes}, {&left.CPUUnits, r.CPUUnits},
		} {
			if dimension.n > *dimension.left {
				fits = false
			} else {
				*dimension.left -= dimension.n
			}
		}
	}
	charge(resource)
	for id := range runtime.live {
		plan := runtime.pending[id]
		if !midturn || plan.midturn != nil {
			charge(plan.resources)
		}
	}
	if midturn {
		s.validationReservationsLocked(uuid.UUID{}, func(_, _, _ uuid.UUID, resource workspace.ValidationResources) { charge(resource) })
	}
	return fits
}

func (s *Service) dispatchValidationsLocked() {
	runtime := s.validation
	if runtime == nil || runtime.engine == nil || runtime.stopping || !runtime.reconciled {
		return
	}
	for {
		lanes := int64(0)
		for _, live := range runtime.live {
			if !live.quarantined {
				lanes++
			}
		}
		if lanes >= runtime.capacity.Lanes {
			return
		}
		// Keep the existing oldest-per-workspace round-robin within the high
		// class. Low work is considered only when no high request is queued.
		oldest := map[uuid.UUID]uuid.UUID{}
		for id, plan := range runtime.pending {
			r := s.p.validation.requests[id]
			if plan.midturn != nil || r == nil || r.state != "queued" || runtime.live[id] != nil || !s.validationRoomLocked(false, plan.resources) {
				continue
			}
			workspaceID := plan.request.Subject.WorkspaceID
			previous, ok := oldest[workspaceID]
			if !ok || r.sequence < s.p.validation.requests[previous].sequence {
				oldest[workspaceID] = id
			}
		}
		var workspaces []uuid.UUID
		for id := range oldest {
			workspaces = append(workspaces, id)
		}
		if len(workspaces) != 0 {
			slices.SortFunc(workspaces, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
			selected := workspaces[0]
			for _, id := range workspaces {
				if bytes.Compare(id[:], runtime.lastWorkspace[:]) > 0 {
					selected = id
					break
				}
			}
			id := oldest[selected]
			runtime.lastWorkspace = selected
			ctx, cancel := context.WithCancel(context.Background())
			live := &validationLive{cancel: cancel, done: make(chan struct{})}
			runtime.live[id] = live
			go s.runValidation(ctx, runtime, id, live)
			continue
		}
		if s.validationHighQueuedLocked() || !runtime.midTurnReconciled || runtime.midTurnFailure != nil {
			return
		}
		var selected uuid.UUID
		for id, plan := range runtime.pending {
			run := s.p.midturn[id]
			if plan.midturn == nil || run == nil || run.ending != nil || runtime.live[id] != nil || plan.midturn.ctx.Err() != nil || !s.validationRoomLocked(true, plan.resources) {
				continue
			}
			if selected == (uuid.UUID{}) || run.sequence < s.p.midturn[selected].sequence {
				selected = id
			}
		}
		if selected == (uuid.UUID{}) {
			return
		}
		plan := runtime.pending[selected]
		live := &validationLive{cancel: plan.midturn.cancel, done: plan.midturn.done}
		runtime.live[selected] = live
		go s.runMidTurn(runtime, plan, live)
	}
}

func (s *Service) validationTransitionLocked(ctx context.Context, id uuid.UUID, operation string, arguments any) (ledger.ValidationReceipt, error) {
	command := uuid.NewV7()
	return s.commitValidationLocked(ctx, command, func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error) {
		r := s.p.validation.requests[id]
		if r == nil {
			return ledger.ValidationSubmission{}, validationPins{}, ErrUnavailable
		}
		pins := validationPins{}
		if operation == "end" || operation == "reconcile" {
			pins.unpin = r.pin
			for _, evidence := range r.evidence {
				if s.p.validation.evidence[evidence].FailureGrade != "none" {
					pins.unpin = uuid.UUID{}
				}
			}
		}
		if finish, ok := arguments.(ledger.ValidationFinishArguments); ok && finish.FailurePinID != (uuid.UUID{}) {
			for _, a := range r.attempts {
				if a.queued.AttemptID == finish.AttemptFinished.AttemptID && a.started != nil {
					pins.failure = validationRefs(*a.started, finish.AttemptFinished)
				}
			}
		}
		return ledger.ValidationSubmission{Schema: 10, Actor: "core", Origin: ledger.Origin{AgentID: r.request.Origin.AgentID, SessionID: r.request.Origin.ExecutionSessionID, ContextID: r.request.Origin.ContextID}, Operation: "validation." + operation, ExpectedVersion: r.version, Arguments: arguments}, pins, nil
	})
}

func (s *Service) validationLaunchGuard(ctx context.Context, runtime *validationRuntime, plan validationPlan) error {
	if plan.request.Trigger.Kind == "reproduction" {
		for _, entry := range plan.request.ReproductionPlan {
			if _, err := runtime.workspace.ResolveRetainedValidationSubject(ctx, entry.Subject); err != nil {
				return validationRefuse("unavailable", "subject_unavailable", "arguments.incident_id")
			}
		}
	} else {
		current, err := runtime.workspace.ResolveValidationSubject(ctx, plan.selector)
		if err != nil || current.Descriptor() != plan.request.Subject {
			return validationRefuse("unavailable", "subject_unavailable", "arguments.subject")
		}
	}
	active, err := runtime.workspace.ActivePolicy(ctx, ledger.ActorOwner)
	if err != nil || active.RecordHash != plan.request.ActivationRecordHash {
		return validationRefuse("unavailable", "policy_changed", "validation_policy")
	}
	return nil
}

func (s *Service) runValidation(ctx context.Context, runtime *validationRuntime, id uuid.UUID, live *validationLive) {
	defer func() {
		close(live.done)
		s.signalPromotions()
	}()
	s.mu.Lock()
	plan := runtime.pending[id]
	r := s.p.validation.requests[id]
	if r.state == "queued" {
		if _, err := s.validationTransitionLocked(context.Background(), id, "advance", ledger.ValidationChangeArguments{ValidationID: id, Reason: "started"}); err != nil {
			runtime.failure = errors.Join(runtime.failure, err)
			s.mu.Unlock()
			return
		}
	}
	s.mu.Unlock()
	prior, confidence, required, policyErr := s.validationPolicy(ctx, plan.request.ValidationPolicyHash)
	ending, reason := "finished", "completed"
	for i, q := range plan.attempts {
		if policyErr != nil {
			ending, reason = "unavailable", "policy_unavailable"
			break
		}
		if err := s.validationLaunchGuard(ctx, runtime, plan); err != nil {
			ending, reason = "unavailable", "subject_unavailable"
			break
		}
		s.mu.Lock()
		r = s.p.validation.requests[id]
		ids := submissionIDs{r.request.Origin.AgentID, r.request.Origin.ExecutionSessionID, r.request.Origin.ContextID}
		guardErr := s.validationAuthorizeLocked(ids, r.request.Origin.TurnID)
		stopping := r.state == "stopping" || ctx.Err() != nil
		s.mu.Unlock()
		if stopping {
			ending, reason = "cancelled", "cancelled"
			break
		}
		if guardErr != nil {
			ending, reason = "unavailable", "source_permissions"
			break
		}
		environment := plan.environments[i]
		subject := plan.subject
		if plan.request.Trigger.Kind == "reproduction" {
			subject = plan.subjects[i]
		}
		dependencyRoot := filepath.Join(s.colony, "validation", "dependencies", environment.DependencyManifestSHA256.String()[:16])
		result, runErr := runtime.engine.Run(ctx, validation.Attempt{Queued: q, Subject: subject, Check: plan.checks[i], Environment: environment, DependencyRoot: dependencyRoot}, validation.Notices{Started: func(pid int) {
			if s.deps.validationStarted != nil {
				s.deps.validationStarted(pid, live.cancel)
			}
		}, Prepared: func(ctx context.Context, inputs validation.Inputs) error {
			// Resolve the workspace outside mu; the launch builder below
			// rechecks its frontier and authority after every cold read.
			for _, body := range [][]byte{inputs.MaterializedManifest, inputs.OverlayManifest} {
				if _, _, err := s.store.PublishBody(ctx, bytes.NewReader(body)); err != nil {
					return err
				}
			}
			for range tailAttempts {
				through := s.store.Durable()
				if err := s.validationLaunchGuard(ctx, runtime, plan); err != nil {
					return err
				}
				s.mu.Lock()
				_, err := s.commitValidationLocked(ctx, uuid.NewV7(), func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error) {
					if err := s.validationAuthorizeLocked(ids, plan.request.Origin.TurnID); err != nil {
						return ledger.ValidationSubmission{}, validationPins{}, err
					}
					if s.p.through != through {
						return ledger.ValidationSubmission{}, validationPins{}, &BusyError{Reason: "ledger_tail"}
					}
					r := s.p.validation.requests[id]
					if r.state != "running" || runtime.stopping || ctx.Err() != nil {
						return ledger.ValidationSubmission{}, validationPins{}, context.Canceled
					}
					return ledger.ValidationSubmission{Schema: 10, Actor: "core", Origin: originOf(ids), Operation: "validation.launch", ExpectedVersion: r.version, Arguments: ledger.ValidationLaunchArguments(inputs.Started)}, validationPins{}, nil
				})
				s.mu.Unlock()
				var busy *BusyError
				if !errors.As(err, &busy) || busy.Reason != "ledger_tail" {
					return err
				}
			}
			return &BusyError{Reason: "ledger_tail"}
		}})
		finish := result.Finish()
		if !finish.Started {
			var refusal *ValidationRefusal
			var busy *BusyError
			if errors.As(runErr, &refusal) {
				finish.Reason = refusal.Reason
			}
			if errors.As(runErr, &busy) {
				finish.Reason = busy.Reason
			}
			if errors.Is(runErr, ledger.ErrTooLarge) && finish.Reason != "output_truncated" && finish.Reason != "checks_staging_capacity" {
				finish.Reason = "capacity_exceeded"
			}
		}
		if finish.Outcome == "passed" {
			inputs, ok := result.Inputs()
			if runErr != nil || !ok || !workspace.ValidValidationFinish(plan.request, q, &inputs.Started, finish, &plan.checks[i]) {
				finish.Outcome, finish.Reason = "incomplete", "evidence_unavailable"
			}
		}
		bodyErr := error(nil)
		for _, body := range result.Bodies() {
			if _, _, err := s.store.PublishBody(context.Background(), bytes.NewReader(body)); err != nil {
				bodyErr = err
				break
			}
		}
		if bodyErr != nil {
			s.mu.Lock()
			runtime.failure = errors.Join(runtime.failure, bodyErr)
			s.mu.Unlock()
			return
		} // No record may name an unpublished body; recovery retains the reservation.
		s.mu.Lock()
		r = s.p.validation.requests[id]
		evidence := s.validationEvidenceLocked(r, q, finish, prior, confidence, required)
		if plan.request.Trigger.Kind == "reproduction" {
			s.validationReproductionEvidenceLocked(plan, finish, &evidence)
		}
		arguments := ledger.ValidationFinishArguments{AttemptFinished: finish, Evidence: evidence}
		if evidence.Canonical && finish.Outcome == "failed" {
			arguments.FailurePinID = uuid.NewV7()
		}
		_, err := s.validationTransitionLocked(context.Background(), id, "finish", arguments)
		runtime.failure = errors.Join(runtime.failure, err)
		stopping = s.p.validation.requests[id].state == "stopping"
		s.mu.Unlock()
		if err != nil {
			return
		}
		if err := result.Release(); err != nil {
			s.mu.Lock()
			_, stopErr := s.validationTransitionLocked(context.Background(), id, "cancel", ledger.ValidationChangeArguments{ValidationID: id, Reason: "closure_unconfirmed"})
			runtime.failure = errors.Join(runtime.failure, err, stopErr)
			runtime.recoveryPending++
			runtime.reconciled = false
			s.mu.Unlock()
			return
		}
		if stopping || ctx.Err() != nil {
			ending, reason = "cancelled", "cancelled"
			break
		}
		if runErr != nil || finish.Outcome != "passed" && finish.Outcome != "failed" {
			ending, reason = "unavailable", finish.Reason
			break
		}
	}
	if ending == "finished" {
		if err := s.validationLaunchGuard(context.Background(), runtime, plan); err != nil {
			ending, reason = "unavailable", "subject_unavailable"
		}
	}
	s.mu.Lock()
	r = s.p.validation.requests[id]
	if r.state == "stopping" {
		ending, reason = "cancelled", r.reason
	}
	if r.ending == nil {
		arguments := validationEndingArguments(s.p.validation, r, ending, reason)
		if _, err := s.validationTransitionLocked(context.Background(), id, "end", arguments); err != nil {
			runtime.failure = errors.Join(runtime.failure, err)
			s.mu.Unlock()
			return
		}
	}
	s.mu.Unlock()
	ids := submissionIDs{plan.request.Origin.AgentID, plan.request.Origin.ExecutionSessionID, plan.request.Origin.ContextID}
	var visibilityErr error
	if plan.request.Subject.Kind == "generation" {
		visibilityErr = s.validationRefreshVisibility(context.Background(), ids, id)
	}
	s.mu.Lock()
	runtime.failure = errors.Join(runtime.failure, visibilityErr)
	delete(runtime.pending, id)
	delete(runtime.live, id)
	s.dispatchValidationsLocked()
	s.mu.Unlock()
}

func validationEndingArguments(p validationProjection, r *validationRequestState, outcome, reason string) ledger.ValidationEndArguments {
	ids := slices.Clone(r.evidence)
	if ids == nil {
		ids = []uuid.UUID{}
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	notLaunched := []string{}
	for _, a := range r.attempts {
		if a.started == nil && a.finished == nil {
			checkID := p.definitions[a.queued.DefinitionID].CheckID
			if !slices.Contains(notLaunched, checkID) {
				notLaunched = append(notLaunched, checkID)
			}
		}
	}
	return ledger.ValidationEndArguments{ValidationID: r.request.ValidationID, Outcome: outcome, Reason: reason, EvidenceIDs: ids, NotLaunchedCheckIDs: notLaunched}
}

func (s *Service) cancelValidation(ctx context.Context, ids submissionIDs, command, id uuid.UUID) (session.ValidationView, error) {
	var zero session.ValidationView
	if err := s.enter(ctx); err != nil {
		return zero, err
	}
	defer s.active.Done()
	release, err := s.acquireScope(ctx, keyFor(ids, "context"))
	if err != nil {
		return zero, err
	}
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	var prior bool
	err = s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			return err
		}
		r := s.p.validation.requests[id]
		if r == nil || r.request.Origin.ContextID != ids.context {
			return &ValidationRefusal{Operation: "validation.cancel", Class: "denied", Reason: "source_permissions", Name: "arguments.validation_id"}
		}
		match, err := s.findCommand(ctx, reads, command, 0, s.p.through)
		if err != nil {
			return err
		}
		if match.found {
			if match.validation == nil || match.validation.receipt.Operation != "validation.cancel" || match.validation.receipt.ValidationID != id {
				return ErrCommandMismatch
			}
			prior = true
		}
		return nil
	})
	if err != nil {
		return zero, err
	}
	r := s.p.validation.requests[id]
	if prior || r.ending != nil {
		return s.validationViewLocked(ids, r), nil
	}
	_, err = s.commitValidationLocked(ctx, command, func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error) {
		r := s.p.validation.requests[id]
		return ledger.ValidationSubmission{Schema: 10, Actor: "owner", Origin: originOf(ids), Operation: "validation.cancel", ExpectedVersion: r.version, Arguments: ledger.ValidationChangeArguments{ValidationID: id, Reason: "cancelled"}}, validationPins{}, s.validationAuthorizeLocked(ids, uuid.UUID{})
	})
	if err != nil {
		return zero, err
	}
	if runtime := s.validation; runtime != nil {
		if live := runtime.live[id]; live != nil {
			live.cancel()
		} else {
			_, err = s.validationTransitionLocked(ctx, id, "end", validationEndingArguments(s.p.validation, s.p.validation.requests[id], "cancelled", "cancelled"))
			if err == nil {
				delete(runtime.pending, id)
				s.dispatchValidationsLocked()
			}
		}
	}
	return s.validationViewLocked(ids, s.p.validation.requests[id]), err
}

// StopValidations freezes promotion dispatch, durably stops validations, then
// joins any begun finalizer. It precedes Workspace.Close and is idempotent.
func (s *Service) StopValidations(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	promotions := s.promotion
	if promotions != nil && !promotions.stopping {
		promotions.stopping = true
		close(promotions.stop)
	}
	if promotions != nil && promotions.ready {
		defer func() { <-promotions.done }()
	}
	runtime := s.validation
	if runtime == nil {
		s.mu.Unlock()
		return nil
	}
	runtime.stopping = true
	var waits []<-chan struct{}
	var failures []error
	var midturns []uuid.UUID
	for id, plan := range runtime.pending {
		if plan.midturn != nil && s.p.midturn[id] != nil && s.p.midturn[id].ending == nil {
			plan.midturn.stopOutcome, plan.midturn.stopReason = "interrupted", "checks_interrupted"
			plan.midturn.cancel()
			midturns = append(midturns, id)
		}
	}
	for id, r := range s.p.validation.requests {
		if r.ending != nil {
			if live := runtime.live[id]; live != nil {
				waits = append(waits, live.done)
			}
			continue
		}
		if r.state != "stopping" {
			if _, err := s.validationTransitionLocked(ctx, id, "cancel", ledger.ValidationChangeArguments{ValidationID: id, Reason: "cancelled"}); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if live := runtime.live[id]; live != nil {
			live.cancel()
			waits = append(waits, live.done)
		} else if _, livePlan := runtime.pending[id]; livePlan {
			_, err := s.validationTransitionLocked(ctx, id, "end", validationEndingArguments(s.p.validation, s.p.validation.requests[id], "cancelled", "cancelled"))
			if err != nil {
				failures = append(failures, err)
			} else {
				delete(runtime.pending, id)
			}
		}
	}
	s.mu.Unlock()
	for _, id := range midturns {
		if _, err := s.stopMidTurn(ctx, id, "interrupted", "checks_interrupted"); err != nil {
			failures = append(failures, err)
		}
	}
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			return errors.Join(append(failures, ctx.Err())...)
		}
	}
	s.mu.Lock()
	for _, r := range s.p.validation.requests {
		if r.ending == nil {
			failures = append(failures, &ValidationRefusal{Operation: "validation.stop", Class: "unavailable", Reason: "closure_unconfirmed", Name: "validation"})
			break
		}
	}
	if runtime.failure != nil {
		failures = append(failures, runtime.failure)
	}
	if runtime.midTurnFailure != nil {
		failures = append(failures, runtime.midTurnFailure)
	}
	s.mu.Unlock()
	return errors.Join(failures...)
}

// Called only by the live quantum after finish has returned and released both
// locks. A hook is bookkeeping after the turn; its refusal cannot change it.
func (s *Service) fireValidationHooks(t *loopTurn) {
	s.mu.Lock()
	runtime := s.validation
	enabled := runtime != nil && runtime.engine != nil && runtime.capacity != nil && !runtime.stopping
	s.mu.Unlock()
	if !enabled {
		return
	}
	ctx := context.Background()
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	for _, observation := range t.observations {
		record, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (ledger.Record, error) {
			records, err := s.sourceRecords(ctx, reads, []int64{int64(observation.Sequence)}, s.p.through)
			return records[int64(observation.Sequence)], err
		})
		if err != nil {
			continue
		}
		source, err := ledger.DecodeScratchChanged(record.Payload)
		if err != nil || source.ContextID != ids.context {
			continue
		}
		active, err := runtime.workspace.ActivePolicy(ctx, ledger.ActorOwner)
		if err != nil {
			continue
		}
		var policy ledger.Digest
		for _, workspace := range active.Target.WorkspacePolicies {
			if workspace.WorkspaceID == source.WorkspaceID {
				policy = workspace.CheckPolicyHash
			}
		}
		body, err := s.store.ReadBody(ctx, policy)
		if err != nil {
			continue
		}
		checks, _, err := ledger.LoadWorkspaceChecks(body)
		if err != nil {
			continue
		}
		for _, hook := range checks.Hooks {
			if hook.Event != "observation.committed" {
				continue
			}
			s.mu.Lock()
			seen := s.p.validation.hooks[validationHookKey{hook.HookID, int64(observation.Sequence)}]
			s.mu.Unlock()
			if seen {
				continue
			}
			trigger := ledger.ValidationTrigger{Kind: "hook", SourceSequence: int64(observation.Sequence), SourceRecordHash: validationRecordHash(record), HookID: hook.HookID}
			_, err := s.requestValidation(ctx, ids, uuid.NewV7(), session.ValidationRequest{WorkspaceID: source.WorkspaceID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: observation.ID}}, trigger, t.id)
			if err == nil {
				continue
			}
			reason := "validation_unavailable"
			var refusal *ValidationRefusal
			if errors.As(err, &refusal) {
				reason = refusal.Reason
			}
			release, lockErr := s.acquireScope(ctx, keyFor(ids, "context"))
			if lockErr != nil {
				continue
			}
			s.mu.Lock()
			if !s.p.validation.hooks[validationHookKey{hook.HookID, int64(observation.Sequence)}] {
				_, refusalErr := s.commitValidationLocked(ctx, uuid.NewV7(), func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error) {
					return ledger.ValidationSubmission{Schema: 10, Actor: "core", Origin: originOf(ids), Operation: "validation.refuse", Arguments: ledger.ValidationRefuseArguments{HookID: hook.HookID, WorkspaceID: source.WorkspaceID, SourceSequence: int64(observation.Sequence), SourceRecordHash: trigger.SourceRecordHash, Reason: reason}}, validationPins{}, nil
				})
				runtime.failure = errors.Join(runtime.failure, refusalErr)
			}
			s.mu.Unlock()
			release()
		}
	}
	t.observations = nil
}

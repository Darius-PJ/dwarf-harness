package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func validationRefuse(class, reason, name string) error {
	return &ValidationRefusal{Operation: "validation.request", Class: class, Reason: reason, Name: name}
}
func validationSelector(ids submissionIDs, args session.ValidationRequest) (workspace.ValidationSelector, error) {
	s := args.Subject
	if !validID(args.WorkspaceID) {
		return workspace.ValidationSelector{}, validationRefuse("invalid", "invalid_subject", "arguments.workspace_id")
	}
	valid := false
	switch s.Kind {
	case "canonical":
		valid = s.ObservationID == (uuid.UUID{}) && s.RequestID == (uuid.UUID{}) && s.GenerationID == (uuid.UUID{})
	case "observation":
		valid = validID(s.ObservationID) && s.RequestID == (uuid.UUID{}) && s.GenerationID == (uuid.UUID{})
	case "generation":
		valid = s.ObservationID == (uuid.UUID{}) && validID(s.RequestID) && validID(s.GenerationID)
	}
	if !valid {
		return workspace.ValidationSelector{}, validationRefuse("invalid", "invalid_subject", "arguments.subject")
	}
	return workspace.ValidationSelector{Kind: s.Kind, WorkspaceID: args.WorkspaceID, ContextID: ids.context, ObservationID: s.ObservationID, RequestID: s.RequestID, GenerationID: s.GenerationID}, nil
}

func (s *Service) validationAuthorizeLocked(ids submissionIDs, hookTurn uuid.UUID) error {
	current, err := s.bindingLocked(Binding{ids.agent, ids.context}, false)
	if err != nil || current != ids {
		return validationRefuse("denied", "origin_unavailable", "context_id")
	}
	if hookTurn != (uuid.UUID{}) {
		if err := s.guardEligibility(originOf(ids), eligibilityWork{turn: hookTurn}, s.p.through); err != nil {
			return validationRefuse("denied", "eligibility_held", "hook")
		}
	}
	return nil
}

func (s *Service) validationPriorLocked(ctx context.Context, reads *historyReadSet, ids submissionIDs, command uuid.UUID, args session.ValidationRequest) (*validationRequestState, error) {
	match, err := s.findCommand(ctx, reads, command, 0, s.p.through)
	if err != nil || !match.found {
		return nil, err
	}
	if match.validation == nil || match.validation.receipt.Operation != "validation.request" {
		return nil, ErrCommandMismatch
	}
	r := s.p.validation.requests[match.validation.receipt.ValidationID]
	if r == nil {
		return nil, ErrIntegrity
	}
	if r.request.Origin.AgentID != ids.agent || r.request.Origin.ExecutionSessionID != ids.session || r.request.Origin.ContextID != ids.context {
		return nil, validationRefuse("denied", "origin_unavailable", "context_id")
	}
	subject := r.request.Subject
	if subject.WorkspaceID != args.WorkspaceID || subject.Kind != args.Subject.Kind || subject.RequestID != args.Subject.RequestID || subject.GenerationID != args.Subject.GenerationID {
		return nil, ErrCommandMismatch
	}
	if subject.Kind == "observation" {
		records, err := s.sourceRecords(ctx, reads, []int64{subject.SourceSequence}, s.p.through)
		if err != nil {
			return nil, err
		}
		observation, err := ledger.DecodeScratchChanged(records[subject.SourceSequence].Payload)
		if err != nil || observation.ObservationID != args.Subject.ObservationID {
			return nil, ErrCommandMismatch
		}
	}
	return r, nil
}

func (s *Service) validationPreflight(ctx context.Context, ids submissionIDs, selector workspace.ValidationSelector, trigger ledger.ValidationTrigger, turn uuid.UUID, runtime *validationRuntime) (validationPlan, error) {
	return s.validationPreflightDefinition(ctx, ids, selector, trigger, turn, runtime, nil, nil)
}

func (s *Service) validationPreflightDefinition(ctx context.Context, ids submissionIDs, selector workspace.ValidationSelector, trigger ledger.ValidationTrigger, turn uuid.UUID, runtime *validationRuntime, retained *ledger.ValidationCheckDefined, descriptor *ledger.ValidationSubject) (validationPlan, error) {
	plan := validationPlan{selector: selector}
	var subject workspace.ValidationSubject
	var err error
	if descriptor == nil {
		subject, err = runtime.workspace.ResolveValidationSubject(ctx, selector)
	} else {
		subject, err = runtime.workspace.ResolveRetainedValidationSubject(ctx, *descriptor)
	}
	if err != nil {
		if errors.Is(err, workspace.ErrNotBound) {
			return plan, validationRefuse("denied", "source_permissions", "arguments.subject")
		}
		return plan, validationRefuse("unavailable", "subject_unavailable", "arguments.subject")
	}
	plan, err = s.validationConfiguration(ctx, ids, selector, trigger, turn, runtime, retained, subject)
	if err != nil {
		return plan, err
	}
	auth := plan.request.AuthorizationDocument()
	authBytes, err := auth.Encode()
	if err != nil {
		return plan, err
	}
	plan.request.Authorization = ledger.ValidationAuthorization{Principal: auth.Principal, SourcePermissionsSHA256: ledger.Digest(sha256.Sum256(authBytes))}
	return plan, nil
}

// Load the complete gate without capturing or exporting a subject. Admission
// uses this same loader before reserving capacity and entering workspace.
func (s *Service) validationConfiguration(ctx context.Context, ids submissionIDs, selector workspace.ValidationSelector, trigger ledger.ValidationTrigger, turn uuid.UUID, runtime *validationRuntime, retained *ledger.ValidationCheckDefined, subject workspace.ValidationSubject) (validationPlan, error) {
	plan := validationPlan{selector: selector}
	active, err := runtime.workspace.ActivePolicy(ctx, ledger.ActorOwner)
	if err != nil {
		return plan, validationRefuse("unavailable", "no_active_policy", "workspace_id")
	}
	var policy ledger.WorkspacePolicy
	for _, candidate := range active.Target.WorkspacePolicies {
		if candidate.WorkspaceID == selector.WorkspaceID {
			policy = candidate
		}
	}
	if retained != nil {
		policy = ledger.WorkspacePolicy{WorkspaceID: retained.WorkspaceID, CheckPolicyHash: retained.CheckPolicyHash, EnvironmentPolicyHash: retained.EnvironmentPolicyHash}
	}
	if policy.CheckPolicyHash == (ledger.Digest{}) {
		return plan, validationRefuse("unavailable", "definition_unavailable", "workspace_id")
	}
	read := func(digest ledger.Digest) ([]byte, error) {
		data, err := s.store.ReadBody(ctx, digest)
		if err != nil || ledger.Digest(sha256.Sum256(data)) != digest {
			return nil, ErrUnavailable
		}
		return data, nil
	}
	body, err := read(policy.CheckPolicyHash)
	if err != nil {
		return plan, validationRefuse("unavailable", "definition_unavailable", "workspace_id")
	}
	checks, _, err := ledger.LoadWorkspaceChecks(body)
	if errors.Is(err, ledger.ErrUnsupportedValidation) {
		return plan, validationRefuse("unavailable", "unsupported_adapter", "workspace_id")
	}
	if err != nil || checks.WorkspaceID != selector.WorkspaceID {
		return plan, validationRefuse("unavailable", "definition_unavailable", "workspace_id")
	}
	if retained != nil {
		checks.Required = []string{retained.CheckID}
	}
	if trigger.Kind == "promotion" && len(checks.Required) == 0 {
		return plan, validationRefuse("unavailable", "definition_unavailable", "workspace_id")
	}
	if trigger.Kind == "hook" {
		found := false
		for _, hook := range checks.Hooks {
			if hook.HookID == trigger.HookID && hook.Event == "observation.committed" {
				found = true
			}
		}
		if !found {
			return plan, validationRefuse("denied", "hook_not_authorized", trigger.HookID)
		}
	}
	body, err = read(policy.EnvironmentPolicyHash)
	if err != nil {
		return plan, validationRefuse("unavailable", "environment_unavailable", "workspace_id")
	}
	environments, _, err := ledger.LoadEnvironmentPolicy(body)
	if errors.Is(err, ledger.ErrUnsupportedValidation) {
		return plan, validationRefuse("unavailable", "unsupported_adapter", "workspace_id")
	}
	if err != nil || environments.WorkspaceID != selector.WorkspaceID {
		return plan, validationRefuse("unavailable", "environment_unavailable", "workspace_id")
	}
	if retained == nil {
		if _, _, _, err := s.validationPolicy(ctx, active.Target.ValidationPolicyHash); err != nil {
			return plan, validationRefuse("unavailable", "policy_unavailable", "validation_policy")
		}
	}
	if _, err := read(active.Target.FieldLawSHA256); err != nil {
		return plan, validationRefuse("unavailable", "policy_unavailable", "field_law")
	}
	plan.subject = subject
	plan.request = ledger.ValidationRequested{Backend: ledger.ValidationSandboxBackend, Origin: ledger.ValidationOrigin{AgentID: ids.agent, ExecutionSessionID: ids.session, ContextID: ids.context, TurnID: turn}, Trigger: trigger, Subject: subject.Descriptor(), ActivationRecordHash: active.RecordHash, Epoch: int64(active.Epoch), FieldLawSHA256: active.Target.FieldLawSHA256, ValidationPolicyHash: active.Target.ValidationPolicyHash, CheckPolicyHash: policy.CheckPolicyHash, EnvironmentPolicyHash: policy.EnvironmentPolicyHash}
	plan.resources = runtime.capacity.PerJob
	for _, id := range checks.Required {
		var check ledger.CheckSpec
		for _, candidate := range checks.Checks {
			if candidate.CheckID == id {
				check = candidate
			}
		}
		var environment ledger.EnvironmentSpec
		for _, candidate := range environments.Environments {
			if candidate.EnvironmentID == check.EnvironmentID {
				environment = candidate
			}
		}
		if check.CheckID == "" {
			return plan, validationRefuse("unavailable", "definition_unavailable", id)
		}
		if environment.EnvironmentID == "" || (check.Adapter == "python-unittest") != (environment.Python != nil) {
			return plan, validationRefuse("unavailable", "environment_unavailable", check.EnvironmentID)
		}
		if check.OutputBytes > plan.resources.OutputBytes || check.Processes > plan.resources.Processes || environment.MemoryReservationBytes > plan.resources.MemoryBytes || environment.ValidationCPUUnits() > plan.resources.CPUUnits {
			return plan, validationRefuse("unavailable", "capacity_exceeded", id)
		}
		refs := []ledger.Digest{check.Canary.TemplateSHA256, environment.ToolchainManifestSHA256, environment.DependencyManifestSHA256}
		for _, file := range check.DefiningFiles {
			refs = append(refs, file.SHA256)
		}
		for _, ref := range refs {
			if _, err := read(ref); err != nil {
				return plan, validationRefuse("unavailable", "definition_unavailable", id)
			}
		}
		plan.checks = append(plan.checks, check)
		plan.environments = append(plan.environments, environment)
	}
	program, err := os.Executable()
	if err != nil {
		return plan, validationRefuse("unavailable", "runner_unavailable", "runner")
	}
	file, err := os.Open(program)
	if err != nil {
		return plan, validationRefuse("unavailable", "runner_unavailable", "runner")
	}
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	err = errors.Join(err, file.Close())
	if err != nil {
		return plan, validationRefuse("unavailable", "runner_unavailable", "runner")
	}
	var runner ledger.Digest
	copy(runner[:], hash.Sum(nil))
	for i, check := range plan.checks {
		checkBytes, _ := check.CheckPreimage()
		environmentBytes, _ := plan.environments[i].EnvironmentPreimage()
		inventory, _ := check.InventoryPreimage()
		adapter, err := validation.AdapterDigest(runner, check.Adapter, check.AdapterVersion)
		if err != nil {
			return plan, validationRefuse("unavailable", "unsupported_adapter", check.CheckID)
		}
		plan.attempts = append(plan.attempts, ledger.ValidationAttemptQueued{Ordinal: int64(i + 1), Subject: plan.request.Subject, CheckSHA256: ledger.Digest(sha256.Sum256(checkBytes)), EnvironmentSHA256: ledger.Digest(sha256.Sum256(environmentBytes)), InventorySHA256: ledger.Digest(sha256.Sum256(inventory)), RunnerSHA256: runner, AdapterSHA256: adapter})
		if retained != nil {
			q := plan.attempts[len(plan.attempts)-1]
			if q.CheckSHA256 != retained.CheckSHA256 || q.EnvironmentSHA256 != retained.EnvironmentSHA256 || q.InventorySHA256 != retained.InventorySHA256 {
				return plan, validationRefuse("unavailable", "definition_unavailable", retained.CheckID)
			}
		}
	}
	capacity, _ := json.Marshal(runtime.capacity)
	plan.request.CapacityProfileSHA256 = ledger.Digest(sha256.Sum256(capacity))
	return plan, nil
}

func (s *Service) requestValidation(ctx context.Context, ids submissionIDs, command uuid.UUID, args session.ValidationRequest, trigger ledger.ValidationTrigger, turn uuid.UUID) (session.ValidationView, error) {
	var zero session.ValidationView
	selector, err := validationSelector(ids, args)
	if err != nil {
		return zero, err
	}
	if err := s.enter(ctx); err != nil {
		return zero, err
	}
	defer s.active.Done()
	release, err := s.acquireScope(ctx, keyFor(ids, "context"))
	if err != nil {
		return zero, err
	}
	defer release()
	for range tailAttempts {
		s.mu.Lock()
		var prior *validationRequestState
		err := s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
			if err := s.validationAuthorizeLocked(ids, turn); err != nil {
				return err
			}
			var err error
			prior, err = s.validationPriorLocked(ctx, reads, ids, command, args)
			return err
		})
		if err != nil {
			s.mu.Unlock()
			return zero, err
		}
		if prior != nil {
			view := s.validationViewLocked(ids, prior)
			s.mu.Unlock()
			return view, nil
		}
		runtime := s.validation
		if runtime != nil && runtime.recoveryPending != 0 {
			count := runtime.recoveryPending
			s.mu.Unlock()
			return zero, validationRefuse("unavailable", "process_recovery_pending", fmt.Sprintf("%d run(s); restart Core to retry recovery", count))
		}
		if runtime != nil && runtime.capacity != nil && runtime.engine == nil {
			s.mu.Unlock()
			return zero, validationRefuse("unavailable", "unsupported_platform", "")
		}
		if runtime == nil || runtime.capacity == nil || runtime.stopping || !runtime.reconciled {
			s.mu.Unlock()
			return zero, validationRefuse("unavailable", "validation_disabled", "validation_capacity")
		}
		through := s.p.through
		s.mu.Unlock()
		plan, err := s.validationPreflight(ctx, ids, selector, trigger, turn, runtime)
		if err != nil {
			return zero, err
		}
		// Resolve again outside mu. No lease extends the source's lifetime.
		current, err := runtime.workspace.ResolveValidationSubject(ctx, selector)
		if err != nil || current.Descriptor() != plan.request.Subject {
			return zero, validationRefuse("unavailable", "subject_unavailable", "arguments.subject")
		}
		s.mu.Lock()
		err = s.refreshLocked(ctx, &historyReadSet{}, s.store.Durable())
		if err != nil {
			s.mu.Unlock()
			return zero, err
		}
		if through != s.p.through {
			s.mu.Unlock()
			continue
		}
		if err := s.validationAuthorizeLocked(ids, turn); err != nil {
			s.mu.Unlock()
			return zero, err
		}
		if runtime != s.validation || runtime.stopping {
			s.mu.Unlock()
			return zero, validationRefuse("unavailable", "validation_disabled", "validation_capacity")
		}
		var promotion uuid.UUID
		if trigger.Kind == "promotion" {
			promotion = args.Subject.RequestID
		}
		if err := s.validationCapacityLocked(ids, args.WorkspaceID, plan.resources, promotion); err != nil {
			s.mu.Unlock()
			return zero, err
		}
		plan.request.ValidationID = uuid.NewV7()
		// This reservation precedes definition commits, whose cold metadata
		// preparation may release mu. Only the final queue commit can dispatch it.
		runtime.pending[plan.request.ValidationID] = plan
		for i := range plan.attempts {
			q := &plan.attempts[i]
			check, environment := plan.checks[i], plan.environments[i]
			var definition ledger.ValidationCheckDefined
			for _, d := range s.p.validation.definitions {
				if d.WorkspaceID == args.WorkspaceID && d.CheckSHA256 == q.CheckSHA256 && d.EnvironmentSHA256 == q.EnvironmentSHA256 && d.InventorySHA256 == q.InventorySHA256 && d.CheckPolicyHash == plan.request.CheckPolicyHash && d.EnvironmentPolicyHash == plan.request.EnvironmentPolicyHash {
					definition = d
					break
				}
			}
			if definition.DefinitionID == (uuid.UUID{}) {
				definition = ledger.ValidationCheckDefined{DefinitionID: uuid.NewV7(), WorkspaceID: args.WorkspaceID, CheckID: check.CheckID, CheckSHA256: q.CheckSHA256, CheckPolicyHash: plan.request.CheckPolicyHash, EnvironmentPolicyHash: plan.request.EnvironmentPolicyHash, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, DefiningFiles: slices.Clone(check.DefiningFiles), Lineage: ledger.ValidationLineage{OriginKind: "owner_policy"}, PinID: uuid.NewV7()}
				refs, refsErr := ledger.ValidationBodyRefs(definition, &check, &environment)
				if refsErr != nil {
					err = refsErr
					break
				}
				_, err = s.commitValidationLocked(ctx, uuid.NewV7(), func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error) {
					return ledger.ValidationSubmission{Schema: 10, Actor: "core", Origin: originOf(ids), Operation: "validation.define", ExpectedVersion: 0, Arguments: ledger.ValidationDefineArguments(definition)}, validationPins{definition: refs}, s.validationAuthorizeLocked(ids, turn)
				})
				if err != nil {
					break
				}
			}
			q.ValidationID, q.AttemptID, q.RunID, q.DefinitionID = plan.request.ValidationID, uuid.NewV7(), uuid.NewV7(), definition.DefinitionID
			q.BindingSHA256 = validationBinding(s.store.Colony(), plan.request, *q)
			plan.request.RequiredChecks = append(plan.request.RequiredChecks, ledger.ValidationRequiredCheck{CheckID: check.CheckID, DefinitionID: definition.DefinitionID, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256})
		}
		if err != nil {
			delete(runtime.pending, plan.request.ValidationID)
			s.dispatchValidationsLocked()
			s.mu.Unlock()
			return zero, err
		}
		s.mu.Unlock()
		auth, _ := plan.request.AuthorizationDocument().Encode()
		_, _, err = s.store.PublishBody(ctx, bytes.NewReader(auth))
		through = s.store.Durable()
		if err == nil {
			err = s.validationLaunchGuard(ctx, runtime, plan)
		}
		s.mu.Lock()
		if err == nil {
			actor := "owner"
			if trigger.Kind == "hook" || trigger.Kind == "promotion" {
				actor = "core"
			}
			pin := uuid.NewV7()
			_, err = s.commitValidationLocked(ctx, command, func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error) {
				if err := s.validationAuthorizeLocked(ids, turn); err != nil {
					return ledger.ValidationSubmission{}, validationPins{}, err
				}
				if runtime.stopping {
					return ledger.ValidationSubmission{}, validationPins{}, validationRefuse("unavailable", "validation_disabled", "validation_capacity")
				}
				if s.p.through != through {
					return ledger.ValidationSubmission{}, validationPins{}, &BusyError{Reason: "ledger_tail"}
				}
				return ledger.ValidationSubmission{Schema: 10, Actor: actor, Origin: originOf(ids), Operation: "validation.request", Arguments: ledger.ValidationRequestArguments{Requested: plan.request, Attempts: plan.attempts, PinID: pin}}, validationPins{}, s.validationAuthorizeLocked(ids, turn)
			})
		}
		if err != nil {
			delete(runtime.pending, plan.request.ValidationID)
			s.dispatchValidationsLocked()
			s.mu.Unlock()
			var busy *BusyError
			if errors.As(err, &busy) && busy.Reason == "ledger_tail" {
				continue
			}
			return zero, err
		}
		runtime.pending[plan.request.ValidationID] = plan
		for i, attempt := range plan.attempts {
			runtime.environmentNames[attempt.EnvironmentSHA256] = plan.environments[i].EnvironmentID
		}
		view := s.validationViewLocked(ids, s.p.validation.requests[plan.request.ValidationID])
		s.dispatchValidationsLocked()
		s.mu.Unlock()
		return view, nil
	}
	return zero, validationRefuse("busy", "ledger_tail", "validation.request")
}

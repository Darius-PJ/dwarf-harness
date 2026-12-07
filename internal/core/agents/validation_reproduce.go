package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/law"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func reproductionRefuse(class, reason, name string) error {
	return &ValidationRefusal{Operation: "validation.reproduce", Class: class, Reason: reason, Name: name}
}

func reproductionError(err error) error {
	var refusal *ValidationRefusal
	if errors.As(err, &refusal) {
		return reproductionRefuse(refusal.Class, refusal.Reason, refusal.Name)
	}
	return err
}

func (s *Service) reproductionIncidentLocked(ids submissionIDs, id uuid.UUID) (validationIncident, ledger.ValidationEvidence, error) {
	if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
		return validationIncident{}, ledger.ValidationEvidence{}, reproductionError(err)
	}
	incident := s.p.validation.incidents[id]
	evidence := s.p.validation.evidence[incident.evidence]
	if incident.version == 0 || !validationVisibleTo(ids, s.p.validation.requests[evidence.ValidationID]) {
		return validationIncident{}, ledger.ValidationEvidence{}, reproductionRefuse("denied", "source_permissions", "arguments.incident_id")
	}
	return incident, evidence, nil
}

func (s *Service) reproductionPriorLocked(ctx context.Context, reads *historyReadSet, ids submissionIDs, command uuid.UUID, args session.ValidationReproduce) (*validationRequestState, error) {
	match, err := s.findCommand(ctx, reads, command, 0, s.p.through)
	if err != nil || !match.found {
		return nil, err
	}
	if match.validation == nil || match.validation.receipt.Operation != "validation.reproduce" {
		return nil, ErrCommandMismatch
	}
	r := s.p.validation.requests[match.validation.receipt.ValidationID]
	if r == nil {
		return nil, ErrIntegrity
	}
	if !validationVisibleTo(ids, r) {
		return nil, reproductionRefuse("denied", "source_permissions", "arguments.incident_id")
	}
	entries := 1
	if args.Mode == "adjacent" {
		entries = 2
	}
	if r.request.IncidentID != args.IncidentID || r.request.IncidentVersion != args.ExpectedIncidentVersion || len(r.request.ReproductionPlan) != entries {
		return nil, ErrCommandMismatch
	}
	return r, nil
}

func (s *Service) reproductionTrigger(ctx context.Context, reads *historyReadSet, evidence ledger.ValidationEvidence, through uint64) (ledger.ValidationTrigger, error) {
	key := directoryHistoryKey{ID: evidence.EvidenceID, Selection: directoryReadSelection{Purpose: "validation-reproduction"}}
	value, err := readHistory(ctx, reads, 0, through, key, func(ctx context.Context) (historyCommitValue, error) {
		var records []ledger.Record
		err := s.scan(ctx, 0, through, func(commit ledger.Commit) error {
			for _, record := range commit.Records {
				if record.Type != ledger.TypeValidationEvidence {
					continue
				}
				e, err := ledger.DecodeValidationEvidence(record.Payload)
				if err != nil {
					return err
				}
				if e.EvidenceID == evidence.EvidenceID {
					records = append(records, record)
				}
			}
			return nil
		})
		return encodeHistoryCommit(ledger.Commit{Records: records}), err
	})
	if err != nil {
		return ledger.ValidationTrigger{}, err
	}
	commit, err := decodeHistoryCommit(value)
	if err != nil || len(commit.Records) != 1 || commit.Records[0].Seq > math.MaxInt64 {
		return ledger.ValidationTrigger{}, ErrIntegrity
	}
	record := commit.Records[0]
	return ledger.ValidationTrigger{Kind: "reproduction", SourceSequence: int64(record.Seq), SourceRecordHash: validationRecordHash(record)}, nil
}

func (s *Service) reproductionAdjacent(ctx context.Context, reads *historyReadSet, evidence ledger.ValidationEvidence, through uint64) ([]ledger.ValidationSubject, *ledger.ValidationAdjacent, error) {
	after := evidence.Subject
	records, err := s.sourceRecords(ctx, reads, []int64{after.SourceSequence}, through)
	if err != nil {
		return nil, nil, err
	}
	record := records[after.SourceSequence]
	acceptance, err := ledger.DecodePromotionAccepted(record.Payload)
	if err != nil || record.Type != ledger.TypePromotionAccepted || validationRecordHash(record) != after.SourceRecordHash || acceptance.AcceptedCommit != after.Commit || acceptance.AcceptedTree != after.Tree {
		return nil, nil, reproductionRefuse("unavailable", "acceptance_unavailable", "arguments.incident_id")
	}
	before := after
	before.Commit, before.Tree = acceptance.PredecessorCommit, acceptance.PredecessorTree
	var predecessor ledger.Record
	if acceptance.PredecessorWitnessSeq != 0 {
		records, err := s.sourceRecords(ctx, reads, []int64{acceptance.PredecessorWitnessSeq}, through)
		if err != nil {
			return nil, nil, err
		}
		predecessor = records[acceptance.PredecessorWitnessSeq]
	} else {
		witnesses, err := s.validationWitnesses(ctx, reads, after.WorkspaceID, uuid.UUID{}, through)
		if err != nil {
			return nil, nil, err
		}
		predecessor = witnesses[ledger.TypeWorkspaceRegistered]
	}
	if predecessor.Seq == 0 || predecessor.Seq > math.MaxInt64 {
		return nil, nil, reproductionRefuse("unavailable", "acceptance_unavailable", "arguments.incident_id")
	}
	before.SourceSequence, before.SourceRecordHash = int64(predecessor.Seq), validationRecordHash(predecessor)
	packet := &ledger.ValidationAdjacent{PromotionRequestID: acceptance.RequestID, AcceptanceSequence: after.SourceSequence, AcceptanceHash: after.SourceRecordHash, BeforeCommit: before.Commit, BeforeTree: before.Tree, AfterCommit: after.Commit, AfterTree: after.Tree, BeforeEvidenceIDs: []uuid.UUID{}, AfterEvidenceIDs: []uuid.UUID{}}
	return []ledger.ValidationSubject{before, after}, packet, nil
}

func (s *Service) reproductionCount(ctx context.Context, digest ledger.Digest, cap int64) (int64, error) {
	body, err := s.store.ReadBody(ctx, digest)
	if err != nil || ledger.Digest(sha256.Sum256(body)) != digest {
		return 0, reproductionRefuse("unavailable", "policy_unavailable", "validation_policy")
	}
	policy, err := law.LoadValidationPolicy(body, law.StandardV1())
	if err != nil {
		return 0, reproductionRefuse("unavailable", "policy_unavailable", "validation_policy")
	}
	prior := ledger.ValidationRational{Numerator: policy.FlakeRatePrior.Numerator, Denominator: policy.FlakeRatePrior.Denominator}
	confidence := ledger.ValidationRational{Numerator: policy.FailureRepairConfidence.Numerator, Denominator: policy.FailureRepairConfidence.Denominator}
	n, ok := requiredCount(prior, confidence, min(100000, cap))
	if !ok {
		return 0, reproductionRefuse("refused", "budget_exhausted", "validation_capacity.incident_executions")
	}
	return n, nil
}

func (s *Service) reproductionPlanLocked(plan validationPlan, subjects []workspace.ValidationSubject, definition ledger.ValidationCheckDefined, incident validationIncident, n, cap int64) (validationPlan, error) {
	template := plan.attempts[0]
	check, environment := plan.checks[0], plan.environments[0]
	plan.attempts, plan.checks, plan.environments = nil, nil, nil
	plan.request.ValidationID = uuid.NewV7()
	plan.request.RequiredChecks = []ledger.ValidationRequiredCheck{{CheckID: definition.CheckID, DefinitionID: definition.DefinitionID, CheckSHA256: definition.CheckSHA256, EnvironmentSHA256: definition.EnvironmentSHA256, InventorySHA256: definition.InventorySHA256}}
	var total int64
	for _, subject := range subjects {
		q := template
		q.Subject = subject.Descriptor()
		comparison := validationComparison(plan.request, q)
		var failures int64
		for _, batch := range s.p.validation.requests {
			for _, attempt := range batch.attempts {
				if plan.adjacent != nil && !s.reproductionObservationLocked(plan.request.IncidentID, attempt.queued) {
					continue
				}
				if attempt.finished != nil && attempt.finished.Outcome == "failed" && validationComparison(batch.request, attempt.queued) == comparison {
					failures++
				}
			}
		}
		remaining := n - failures
		if remaining <= 0 {
			return plan, reproductionRefuse("refused", "nothing_to_reproduce", definition.CheckID)
		}
		plan.request.ReproductionPlan = append(plan.request.ReproductionPlan, ledger.ValidationReproductionPlan{Subject: q.Subject, DefinitionID: definition.DefinitionID, Executions: remaining})
		total += remaining
	}
	if incident.charged > cap || total > cap-incident.charged {
		return plan, reproductionRefuse("refused", "budget_exhausted", "validation_capacity.incident_executions")
	}
	for i, entry := range plan.request.ReproductionPlan {
		for range entry.Executions {
			q := template
			q.ValidationID, q.AttemptID, q.RunID = plan.request.ValidationID, uuid.NewV7(), uuid.NewV7()
			q.Subject, q.DefinitionID, q.Ordinal = entry.Subject, definition.DefinitionID, int64(len(plan.attempts)+1)
			q.IncidentID, q.IncidentExecutionIndex = plan.request.IncidentID, incident.charged+q.Ordinal
			q.BindingSHA256 = validationBinding(s.store.Colony(), plan.request, q)
			plan.attempts = append(plan.attempts, q)
			plan.checks = append(plan.checks, check)
			plan.environments = append(plan.environments, environment)
			plan.subjects = append(plan.subjects, subjects[i])
		}
	}
	return plan, nil
}

func (s *Service) reproduceValidation(ctx context.Context, ids submissionIDs, command uuid.UUID, args session.ValidationReproduce) (session.ValidationView, error) {
	var zero session.ValidationView
	if !validID(args.IncidentID) {
		return zero, reproductionRefuse("invalid", "invalid_identity", "arguments.incident_id")
	}
	if args.ExpectedIncidentVersion < 1 || args.ExpectedIncidentVersion == math.MaxInt64 {
		return zero, reproductionRefuse("invalid", "revision_mismatch", "arguments.expected_incident_version")
	}
	if args.Mode != "same_subject" && args.Mode != "adjacent" {
		return zero, reproductionRefuse("invalid", "invalid_subject", "arguments.mode")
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
		var incident validationIncident
		var evidence ledger.ValidationEvidence
		var definition ledger.ValidationCheckDefined
		var trigger ledger.ValidationTrigger
		var descriptors []ledger.ValidationSubject
		var adjacent *ledger.ValidationAdjacent
		err := s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
			var err error
			incident, evidence, err = s.reproductionIncidentLocked(ids, args.IncidentID)
			if err != nil {
				return err
			}
			prior, err = s.reproductionPriorLocked(ctx, reads, ids, command, args)
			if err != nil || prior != nil {
				return err
			}
			if incident.version != args.ExpectedIncidentVersion {
				return errors.Join(reproductionRefuse("refused", "revision_mismatch", "arguments.expected_incident_version"), ErrRevision)
			}
			definition = s.p.validation.definitions[evidence.DefinitionID]
			trigger, err = s.reproductionTrigger(ctx, reads, evidence, s.p.through)
			if err != nil {
				return err
			}
			descriptors, adjacent = []ledger.ValidationSubject{evidence.Subject}, nil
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
		if runtime == nil || runtime.capacity == nil || runtime.stopping {
			s.mu.Unlock()
			return zero, reproductionRefuse("unavailable", "validation_disabled", "validation_capacity")
		}
		if runtime.recoveryPending != 0 || !runtime.reconciled {
			s.mu.Unlock()
			return zero, reproductionRefuse("unavailable", "process_recovery_pending", "validation")
		}
		if runtime.engine == nil {
			s.mu.Unlock()
			return zero, reproductionRefuse("unavailable", "unsupported_platform", "")
		}
		if runtime.capacity.IncidentExecutions == nil {
			s.mu.Unlock()
			return zero, reproductionRefuse("unavailable", "incident_executions_unset", "validation_capacity.incident_executions")
		}
		cap, through := *runtime.capacity.IncidentExecutions, s.p.through
		s.mu.Unlock()
		selector := workspace.ValidationSelector{Kind: "canonical", WorkspaceID: evidence.Subject.WorkspaceID, ContextID: ids.context}
		plan, err := s.validationPreflightDefinition(ctx, ids, selector, trigger, uuid.UUID{}, runtime, &definition, &evidence.Subject)
		if err != nil {
			return zero, reproductionError(err)
		}
		n, err := s.reproductionCount(ctx, plan.request.ValidationPolicyHash, cap)
		if err != nil {
			return zero, err
		}
		if args.Mode == "adjacent" {
			_, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (struct{}, error) {
				var err error
				descriptors, adjacent, err = s.reproductionAdjacent(ctx, reads, evidence, s.p.through)
				return struct{}{}, err
			})
			if err != nil {
				return zero, err
			}
		}
		var subjects []workspace.ValidationSubject
		for _, descriptor := range descriptors {
			subject, err := runtime.workspace.ResolveRetainedValidationSubject(ctx, descriptor)
			if err != nil {
				return zero, reproductionRefuse("unavailable", "subject_unavailable", "arguments.incident_id")
			}
			subjects = append(subjects, subject)
		}
		plan.request.IncidentID, plan.request.IncidentVersion = args.IncidentID, args.ExpectedIncidentVersion
		plan.adjacent = adjacent
		s.mu.Lock()
		err = s.refreshLocked(ctx, &historyReadSet{}, s.store.Durable())
		if err != nil {
			s.mu.Unlock()
			return zero, err
		}
		if s.p.through != through {
			s.mu.Unlock()
			continue
		}
		plan, err = s.reproductionPlanLocked(plan, subjects, definition, incident, n, cap)
		s.mu.Unlock()
		if err != nil {
			return zero, err
		}
		auth, _ := plan.request.AuthorizationDocument().Encode()
		if _, _, err := s.store.PublishBody(ctx, bytes.NewReader(auth)); err != nil {
			return zero, err
		}
		if err := s.validationLaunchGuard(ctx, runtime, plan); err != nil {
			return zero, reproductionError(err)
		}
		s.mu.Lock()
		pin := uuid.NewV7()
		_, err = s.commitValidationLocked(ctx, command, func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error) {
			incident, _, err := s.reproductionIncidentLocked(ids, args.IncidentID)
			if err != nil {
				return ledger.ValidationSubmission{}, validationPins{}, err
			}
			if incident.version != args.ExpectedIncidentVersion {
				return ledger.ValidationSubmission{}, validationPins{}, errors.Join(reproductionRefuse("refused", "revision_mismatch", "arguments.expected_incident_version"), ErrRevision)
			}
			if runtime != s.validation || runtime.stopping || !runtime.reconciled {
				return ledger.ValidationSubmission{}, validationPins{}, reproductionRefuse("unavailable", "validation_disabled", "validation_capacity")
			}
			if incident.charged > cap || int64(len(plan.attempts)) > cap-incident.charged {
				return ledger.ValidationSubmission{}, validationPins{}, reproductionRefuse("refused", "budget_exhausted", "validation_capacity.incident_executions")
			}
			if s.p.through != through {
				return ledger.ValidationSubmission{}, validationPins{}, &BusyError{Reason: "ledger_tail"}
			}
			if err := s.validationCapacityLocked(ids, selector.WorkspaceID, plan.resources); err != nil {
				return ledger.ValidationSubmission{}, validationPins{}, reproductionError(err)
			}
			return ledger.ValidationSubmission{Schema: 10, Actor: "owner", Origin: originOf(ids), Operation: "validation.reproduce", Arguments: ledger.ValidationRequestArguments{Requested: plan.request, Attempts: plan.attempts, PinID: pin}}, validationPins{}, nil
		})
		if err != nil {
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
	return zero, reproductionRefuse("busy", "ledger_tail", "validation.reproduce")
}

func (s *Service) reproductionObservationLocked(incidentID uuid.UUID, q ledger.ValidationAttemptQueued) bool {
	if q.IncidentID == incidentID {
		return true
	}
	incident := s.p.validation.incidents[incidentID]
	evidence := s.p.validation.evidence[incident.evidence]
	return len(evidence.AttemptIDs) != 0 && q.AttemptID == evidence.AttemptIDs[len(evidence.AttemptIDs)-1]
}

func (s *Service) validationReproductionEvidenceLocked(plan validationPlan, finish ledger.ValidationAttemptFinished, evidence *ledger.ValidationEvidence) {
	if plan.adjacent != nil {
		outcomes := map[uuid.UUID]string{}
		for _, batch := range s.p.validation.requests {
			for _, attempt := range batch.attempts {
				if attempt.finished != nil && s.reproductionObservationLocked(plan.request.IncidentID, attempt.queued) && validationComparison(batch.request, attempt.queued) == evidence.ComparisonSHA256 {
					outcomes[attempt.queued.AttemptID] = attempt.finished.Outcome
				}
			}
		}
		// The current finish has not been applied to the projection yet.
		outcomes[finish.AttemptID] = finish.Outcome
		var oldFailed, oldPassed int64
		for _, outcome := range outcomes {
			if outcome == "failed" {
				oldFailed++
			} else if outcome == "passed" {
				oldPassed++
			}
		}
		ids := make([]uuid.UUID, 0, len(outcomes))
		for _, id := range evidence.AttemptIDs {
			if _, ok := outcomes[id]; ok {
				ids = append(ids, id)
			}
		}
		evidence.AttemptIDs, evidence.FailureCount, evidence.PassCount = ids, oldFailed, oldPassed
		evidence.Summary, evidence.FailureGrade, evidence.IncidentID = "inconclusive", "none", uuid.UUID{}
		switch {
		case oldFailed > 0 && oldPassed > 0:
			evidence.Summary = "flaky"
		case oldFailed == int64(len(ids)):
			evidence.Summary = "failed"
		case oldPassed == int64(len(ids)):
			evidence.Summary = "passed"
		}
		if oldFailed > 0 {
			evidence.FailureGrade = "F1"
			if evidence.Summary == "failed" && oldFailed >= evidence.RequiredCount {
				evidence.FailureGrade = "F2"
			}
		}
	}
	if evidence.Canonical && evidence.FailureCount > 0 {
		evidence.IncidentID = plan.request.IncidentID
	}
	if evidence.PassCount+evidence.FailureCount < evidence.RequiredCount && evidence.Summary != "flaky" {
		evidence.Summary = "inconclusive"
	}
	if plan.adjacent == nil {
		return
	}
	packet := *plan.adjacent
	packet.BeforeEvidenceIDs, packet.AfterEvidenceIDs = []uuid.UUID{}, []uuid.UUID{}
	complete := [2]bool{}
	for i, entry := range plan.request.ReproductionPlan {
		var latest *ledger.ValidationEvidence
		comparison := ledger.Digest{}
		for _, attempt := range plan.attempts {
			if attempt.Subject == entry.Subject {
				comparison = validationComparison(plan.request, attempt)
				break
			}
		}
		for _, id := range s.p.validation.requests[plan.request.ValidationID].evidence {
			old := s.p.validation.evidence[id]
			if old.ComparisonSHA256 == comparison {
				copy := old
				latest = &copy
			}
		}
		if evidence.ComparisonSHA256 == comparison {
			latest = evidence
		}
		if latest != nil {
			if i == 0 {
				packet.BeforeEvidenceIDs = append(packet.BeforeEvidenceIDs, latest.EvidenceID)
			} else {
				packet.AfterEvidenceIDs = append(packet.AfterEvidenceIDs, latest.EvidenceID)
			}
			complete[i] = latest.PassCount+latest.FailureCount >= latest.RequiredCount
		}
	}
	packet.Complete = complete[0] && complete[1]
	evidence.Adjacent = &packet
}

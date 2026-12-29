package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math/big"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/law"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// requiredCount preserves the strict inequality and the unreduced input ratios.
// Call it outside mu. A false result means no admissible count within limit.
func requiredCount(prior, confidence ledger.ValidationRational, limit int64) (int64, bool) {
	if limit < 1 {
		return 0, false
	}
	below := func(n int64) bool {
		exponent := big.NewInt(n)
		left := new(big.Int).Exp(new(big.Int).SetUint64(prior.Numerator), exponent, nil)
		left.Mul(left, new(big.Int).SetUint64(confidence.Denominator))
		right := new(big.Int).Exp(new(big.Int).SetUint64(prior.Denominator), exponent, nil)
		right.Mul(right, new(big.Int).SetUint64(confidence.Denominator-confidence.Numerator))
		return left.Cmp(right) < 0
	}
	if !below(limit) {
		return 0, false
	}
	low, high := int64(1), limit
	for low < high {
		mid := low + (high-low)/2
		if below(mid) {
			high = mid
		} else {
			low = mid + 1
		}
	}
	return low, true
}

func (s *Service) validationPolicy(ctx context.Context, digest ledger.Digest) (ledger.ValidationRational, ledger.ValidationRational, int64, error) {
	body, err := s.store.ReadBody(ctx, digest)
	if err != nil || ledger.Digest(sha256.Sum256(body)) != digest {
		return ledger.ValidationRational{}, ledger.ValidationRational{}, 0, ErrUnavailable
	}
	p, err := law.LoadValidationPolicy(body, law.StandardV1())
	if err != nil {
		return ledger.ValidationRational{}, ledger.ValidationRational{}, 0, err
	}
	prior := ledger.ValidationRational{Numerator: p.FlakeRatePrior.Numerator, Denominator: p.FlakeRatePrior.Denominator}
	confidence := ledger.ValidationRational{Numerator: p.FailureRepairConfidence.Numerator, Denominator: p.FailureRepairConfidence.Denominator}
	count, ok := requiredCount(prior, confidence, 100000)
	if !ok {
		return prior, confidence, 0, ErrUnavailable
	}
	return prior, confidence, count, ctx.Err()
}

func (s *Service) validationEvidenceLocked(r *validationRequestState, q ledger.ValidationAttemptQueued, finish ledger.ValidationAttemptFinished, prior, confidence ledger.ValidationRational, required int64) ledger.ValidationEvidence {
	e := ledger.ValidationEvidence{EvidenceID: uuid.NewV7(), ValidationID: q.ValidationID, Subject: q.Subject, DefinitionID: q.DefinitionID, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, ComparisonSHA256: validationComparison(r.request, q), BindingSHA256: q.BindingSHA256, AttemptIDs: []uuid.UUID{}, Summary: "inconclusive", Canonical: q.Subject.Kind == "canonical", FailureGrade: "none", RequiredCount: required, Prior: prior, Confidence: confidence}
	type observed struct {
		sequence uint64
		ordinal  int64
		id       uuid.UUID
		outcome  string
	}
	var observations []observed
	for _, batch := range s.p.validation.requests {
		for _, a := range batch.attempts {
			if a.finished == nil || validationComparison(batch.request, a.queued) != e.ComparisonSHA256 {
				continue
			}
			observations = append(observations, observed{batch.sequence, a.queued.Ordinal, a.queued.AttemptID, a.finished.Outcome})
		}
	}
	slices.SortFunc(observations, func(a, b observed) int {
		if a.sequence < b.sequence || a.sequence == b.sequence && a.ordinal < b.ordinal {
			return -1
		}
		if a.sequence == b.sequence && a.ordinal == b.ordinal {
			return 0
		}
		return 1
	})
	observations = append(observations, observed{r.sequence, q.Ordinal, q.AttemptID, finish.Outcome})
	for _, a := range observations {
		e.AttemptIDs = append(e.AttemptIDs, a.id)
		if a.outcome == "passed" {
			e.PassCount++
		}
		if a.outcome == "failed" {
			e.FailureCount++
		}
	}
	switch {
	case e.PassCount > 0 && e.FailureCount > 0:
		e.Summary = "flaky"
	case e.PassCount == int64(len(e.AttemptIDs)):
		e.Summary = "passed"
	case e.FailureCount == int64(len(e.AttemptIDs)):
		e.Summary = "failed"
	}
	if e.Canonical && e.FailureCount > 0 {
		for _, old := range s.p.validation.evidence {
			if old.ComparisonSHA256 == e.ComparisonSHA256 && old.IncidentID != (uuid.UUID{}) {
				e.IncidentID = old.IncidentID
				break
			}
		}
		if e.IncidentID == (uuid.UUID{}) {
			e.IncidentID = uuid.NewV7()
		}
		e.FailureGrade = "F1"
		if e.Summary == "failed" && e.FailureCount >= e.RequiredCount {
			e.FailureGrade = "F2"
		}
	}
	return e
}

// All status, event and artifact projections use this same disclosure rule.
func validationVisibleTo(ids submissionIDs, r *validationRequestState) bool {
	return r != nil && r.visibility == "released" && r.request.Origin.AgentID == ids.agent && r.request.Origin.ExecutionSessionID == ids.session && r.request.Origin.ContextID == ids.context
}

func (s *Service) validationArtifactAuthority(ctx context.Context, reads *historyReadSet, origin ledger.Origin, artifact ledger.ArtifactRef, through uint64) error {
	if len(s.p.validation.requests) == 0 {
		return nil
	}
	source, found, err := s.sourceRecord(ctx, reads, artifact.SourceSequence, through)
	if err != nil {
		return err
	}
	if !found || !validID(source.OperationID) {
		return nil
	}
	match, err := s.findCommand(ctx, reads, source.OperationID, 0, through)
	if err != nil {
		return err
	}
	if match.validation == nil || match.validation.receipt.ValidationID == (uuid.UUID{}) {
		return nil
	}
	ids := submissionIDs{origin.AgentID, origin.SessionID, origin.ContextID}
	if !validationVisibleTo(ids, s.p.validation.requests[match.validation.receipt.ValidationID]) {
		return ErrDenied
	}
	return s.validationAuthorizeLocked(ids, uuid.UUID{})
}

func (s *Service) validationViewLocked(ids submissionIDs, r *validationRequestState) session.ValidationView {
	view := session.ValidationView{ValidationID: r.request.ValidationID, State: r.state, Visibility: "sealed"}
	if r.visibility == "audit_only_obsolete" {
		view.Visibility = "obsolete"
		return view
	}
	if !validationVisibleTo(ids, r) {
		return view
	}
	view.Visibility, view.Reason, view.Gate = "released", r.reason, "pending"
	for _, id := range r.evidence {
		evidence := s.p.validation.evidence[id]
		if evidence.Canonical && (evidence.FailureGrade == "F1" || evidence.FailureGrade == "F2") {
			incident := s.p.validation.incidents[evidence.IncidentID]
			view.Incident = &session.ValidationIncidentView{IncidentID: evidence.IncidentID, Version: incident.version, FailureGrade: evidence.FailureGrade}
		}
	}
	if r.state == "stopping" && r.reason == "closure_unconfirmed" {
		view.State, view.Gate = "recovery_pending", "unavailable"
	}
	allPassed, failed, unavailable := true, false, false
	for _, a := range r.attempts {
		check := session.ValidationCheckView{CheckID: s.p.validation.definitions[a.queued.DefinitionID].CheckID, Outcome: "not_launched"}
		if live := s.validation; live != nil {
			check.EnvironmentID = live.environmentNames[a.queued.EnvironmentSHA256]
		}
		if a.finished != nil {
			check.Outcome, check.Reason = a.finished.Outcome, a.finished.Reason
			check.Execution = (*session.CheckExecution)(inspection.CheckExecution(a.finished, a.finishSequence, false))
			for _, node := range a.finished.RequiredResults {
				if node.Outcome != "passed" {
					if len(check.Nodes) < 8 {
						check.Nodes = append(check.Nodes, node)
					} else {
						check.MoreNodes++
					}
				}
			}
		} else if a.started != nil {
			check.Outcome = "running"
		}
		allPassed = allPassed && check.Outcome == "passed"
		failed = failed || check.Outcome == "failed"
		unavailable = unavailable || check.Outcome != "passed" && check.Outcome != "failed"
		view.Checks = append(view.Checks, check)
	}
	if r.ending != nil {
		view.NotLaunched = slices.Clone(r.ending.NotLaunchedCheckIDs)
		switch {
		case r.ending.Outcome != "finished":
			view.Gate = "unavailable"
		case failed:
			view.Gate = "failed"
		case allPassed:
			view.Gate = "passed"
		case unavailable:
			view.Gate = "unavailable"
		}
	}
	return view
}

func (s *Service) validationStatus(ctx context.Context, ids submissionIDs, id uuid.UUID) (session.ValidationView, error) {
	if !validID(id) {
		return session.ValidationView{}, &ValidationRefusal{Operation: "validation.status", Class: "invalid", Reason: "invalid_identity", Name: "arguments.validation_id"}
	}
	if err := s.validationRefreshVisibility(ctx, ids, id); err != nil {
		return session.ValidationView{}, err
	}
	return queryHistory(ctx, s, &ids, func(*historyReadSet) (session.ValidationView, error) {
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			return session.ValidationView{}, err
		}
		r := s.p.validation.requests[id]
		if r == nil {
			return session.ValidationView{}, &ValidationRefusal{Operation: "validation.status", Class: "unavailable", Reason: "validation_not_found", Name: "arguments.validation_id"}
		}
		if r.request.Subject.Kind != "generation" && r.request.Origin.ContextID != ids.context {
			return session.ValidationView{}, &ValidationRefusal{Operation: "validation.status", Class: "denied", Reason: "source_permissions", Name: "arguments.validation_id"}
		}
		return s.validationViewLocked(ids, r), nil
	})
}

func (s *Service) validationSessionEvents(ids submissionIDs, record ledger.Record) ([]session.Event, error) {
	e := session.Event{Sequence: record.Seq, Type: record.Type, AgentID: record.AgentID, ExecutionSessionID: record.ExecutionSessionID, ContextID: record.ContextID, OperationID: record.OperationID}
	switch record.Type {
	case ledger.TypeValidationRequestEnded:
		p, err := ledger.DecodeValidationRequestEnded(record.Payload)
		if err != nil {
			return nil, err
		}
		if err := s.validationRefreshVisibility(context.Background(), ids, p.ValidationID); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if r := s.p.validation.requests[p.ValidationID]; r != nil {
			e.Data = s.validationViewLocked(ids, r)
		}
		s.mu.Unlock()
		if e.Data != nil {
			return []session.Event{e}, nil
		}
	case ledger.TypeValidationHookRefused:
		p, err := ledger.DecodeValidationHookRefused(record.Payload)
		if err != nil {
			return nil, err
		}
		if record.ContextID == ids.context {
			e.Data = session.ValidationHookRefusal{HookID: p.HookID, Reason: p.Reason}
			return []session.Event{e}, nil
		}
	}
	return nil, nil
}

// A read may publish a visibility decision, never an execution. The entire
// current-subject check is outside mu and is guarded by the accepted frontier.
func (s *Service) validationRefreshVisibility(ctx context.Context, ids submissionIDs, id uuid.UUID) error {
	for range tailAttempts {
		var request ledger.ValidationRequested
		var through uint64
		var runtime *validationRuntime
		var acceptance ledger.Record
		_, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (struct{}, error) {
			request = ledger.ValidationRequested{}
			if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
				return struct{}{}, err
			}
			r := s.p.validation.requests[id]
			if r == nil || r.request.Subject.Kind != "generation" || r.visibility != "sealed" || r.request.Origin.ContextID != ids.context || s.validation == nil {
				return struct{}{}, nil
			}
			request, through, runtime = r.request, s.p.through, s.validation
			witnesses, err := s.validationWitnesses(ctx, reads, request.Subject.WorkspaceID, uuid.UUID{}, through)
			acceptance = witnesses[ledger.TypePromotionAccepted]
			return struct{}{}, err
		})
		if err != nil || request.ValidationID == (uuid.UUID{}) {
			return err
		}
		subject := request.Subject
		selector := workspace.ValidationSelector{Kind: "generation", WorkspaceID: subject.WorkspaceID, ContextID: ids.context, RequestID: subject.RequestID, GenerationID: subject.GenerationID}
		current, sourceErr := runtime.workspace.ResolveValidationSubject(ctx, selector)
		if sourceErr != nil && !errors.Is(sourceErr, workspace.ErrRevision) {
			return &ValidationRefusal{Operation: "validation.status", Class: "unavailable", Reason: "subject_unavailable", Name: "arguments.subject"}
		}
		state := "sealed"
		var sequence int64
		var hash ledger.Digest
		if sourceErr != nil || current.Descriptor() != subject {
			state = "audit_only_obsolete"
		} else if acceptance.Seq != 0 {
			accepted, decodeErr := ledger.DecodePromotionAccepted(acceptance.Payload)
			if decodeErr != nil {
				return decodeErr
			}
			if accepted.AcceptedCommit == subject.PredecessorCommit && accepted.AcceptedTree == subject.PredecessorTree && (subject.PredecessorRequestID == (uuid.UUID{}) || accepted.RequestID == subject.PredecessorRequestID && accepted.GenerationID == subject.PredecessorGenerationID) {
				state, sequence, hash = "released", int64(acceptance.Seq), validationRecordHash(acceptance)
			}
		} else if subject.PredecessorRequestID == (uuid.UUID{}) && subject.PredecessorWitnessSeq == 0 {
			state = "released"
		}
		s.mu.Lock()
		err = s.refreshLocked(ctx, &historyReadSet{}, s.store.Durable())
		if err != nil {
			s.mu.Unlock()
			return err
		}
		if through != s.p.through {
			s.mu.Unlock()
			continue
		}
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			s.mu.Unlock()
			return err
		}
		r := s.p.validation.requests[id]
		if r.visibility == "audit_only_obsolete" || r.visibility == state {
			s.mu.Unlock()
			return nil
		}
		attempts := make([]uuid.UUID, 0, len(r.attempts))
		for _, attempt := range r.attempts {
			attempts = append(attempts, attempt.queued.AttemptID)
		}
		slices.SortFunc(attempts, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		_, err = s.validationTransitionLocked(ctx, id, "visibility", ledger.ValidationVisibilityArguments{ValidationID: id, AttemptIDs: attempts, State: state, AuthorizationSHA256: request.Authorization.SourcePermissionsSHA256, PredecessorAcceptanceSequence: sequence, PredecessorAcceptanceHash: hash})
		s.mu.Unlock()
		return err
	}
	return &BusyError{Reason: "ledger_tail"}
}

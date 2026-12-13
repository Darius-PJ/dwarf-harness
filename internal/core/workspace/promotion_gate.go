package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// promotionProof is one bounded read, never a service projection. Its records
// belong only to the requested validation and stop at that run's first ending.
type promotionProof struct {
	request  ledger.ValidationRequested
	attempts []promotionAttempt
	evidence map[uuid.UUID]ledger.ValidationEvidence
	ending   ledger.ValidationRequestEnded
	witness  ledger.PromotionValidationWitness
	invalid  bool
}

type promotionAttempt struct {
	queued   ledger.ValidationAttemptQueued
	started  *ledger.ValidationAttemptStarted
	finished *ledger.ValidationAttemptFinished
}

func (s *Service) readPromotionProof(ctx context.Context, validationID uuid.UUID, requestedSequence, through uint64) (promotionProof, error) {
	proof := promotionProof{evidence: make(map[uuid.UUID]ledger.ValidationEvidence)}
	after := uint64(0)
	inconsistent := func(sequence uint64, detail string) error {
		return &InconsistentError{Seq: sequence, Detail: detail}
	}
	if requestedSequence != 0 {
		if requestedSequence < 2 {
			return proof, inconsistent(requestedSequence, "promotion validation request cursor")
		}
		after = requestedSequence - 2
	}
	if through <= after {
		return proof, inconsistent(requestedSequence, "promotion validation request beyond durable tail")
	}
	consume := ledger.Consumption{
		ledger.TypeValidationRequested: {1}, ledger.TypeValidationAttemptQueued: {1},
		ledger.TypeValidationAttemptStarted: {1}, ledger.TypeValidationAttemptFinished: {1},
		ledger.TypeValidationEvidence: {1}, ledger.TypeValidationRequestEnded: {1},
	}
	reader, err := ledger.OpenReader(s.store.LogDir(), ledger.ReadOptions{Colony: s.store.Colony(), After: after, Through: s.store.Durable(), Consume: consume})
	if err != nil {
		return proof, err
	}
	defer reader.Close()
	indices := make(map[uuid.UUID]int)
	first := true
	last := after
	for {
		if err := ctx.Err(); err != nil {
			return proof, err
		}
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			if last < through {
				return proof, inconsistent(through, "promotion validation proof ends before its witness")
			}
			return proof, reader.Close()
		}
		if err != nil {
			if errors.Is(err, ledger.ErrCursor) {
				err = inconsistent(requestedSequence, "promotion validation request is not at its group boundary")
			}
			return proof, err
		}
		if first && requestedSequence != 0 {
			matched := false
			for _, record := range commit.Records {
				if record.Seq == requestedSequence && record.Type == ledger.TypeValidationRequested {
					p, err := ledger.DecodeValidationRequested(record.Payload)
					matched = err == nil && p.ValidationID == validationID
				}
			}
			if commit.First != requestedSequence-1 || !matched {
				return proof, inconsistent(requestedSequence, "promotion validation request locator differs")
			}
		}
		first, last = false, commit.Last
		for _, record := range commit.Records {
			if record.Seq > through || requestedSequence != 0 && record.Seq < requestedSequence {
				continue
			}
			var identity struct {
				ValidationID uuid.UUID `json:"validation_id"`
			}
			if err := json.Unmarshal(record.Payload, &identity); err != nil {
				return proof, err
			}
			if identity.ValidationID != validationID {
				continue
			}
			switch record.Type {
			case ledger.TypeValidationRequested:
				if proof.request.ValidationID != (uuid.UUID{}) || requestedSequence != 0 && record.Seq != requestedSequence {
					proof.invalid = true
				}
				proof.request, err = ledger.DecodeValidationRequested(record.Payload)
			case ledger.TypeValidationAttemptQueued:
				var p ledger.ValidationAttemptQueued
				p, err = ledger.DecodeValidationAttemptQueued(record.Payload)
				if _, exists := indices[p.AttemptID]; exists || proof.request.ValidationID == (uuid.UUID{}) {
					proof.invalid = true
				}
				indices[p.AttemptID] = len(proof.attempts)
				proof.attempts = append(proof.attempts, promotionAttempt{queued: p})
			case ledger.TypeValidationAttemptStarted:
				var p ledger.ValidationAttemptStarted
				p, err = ledger.DecodeValidationAttemptStarted(record.Payload)
				index, exists := indices[p.AttemptID]
				if !exists || proof.attempts[index].started != nil || proof.attempts[index].finished != nil || proof.attempts[index].queued.RunID != p.RunID {
					proof.invalid = true
				} else {
					proof.attempts[index].started = &p
				}
			case ledger.TypeValidationAttemptFinished:
				var p ledger.ValidationAttemptFinished
				p, err = ledger.DecodeValidationAttemptFinished(record.Payload)
				index, exists := indices[p.AttemptID]
				if !exists || proof.attempts[index].finished != nil || proof.attempts[index].queued.RunID != p.RunID {
					proof.invalid = true
				} else {
					proof.attempts[index].finished = &p
				}
			case ledger.TypeValidationEvidence:
				var p ledger.ValidationEvidence
				p, err = ledger.DecodeValidationEvidence(record.Payload)
				if _, exists := proof.evidence[p.EvidenceID]; exists {
					proof.invalid = true
				}
				proof.evidence[p.EvidenceID] = p
			case ledger.TypeValidationRequestEnded:
				proof.ending, err = ledger.DecodeValidationRequestEnded(record.Payload)
				if err == nil {
					proof.witness = ledger.PromotionValidationWitness{ValidationID: validationID, EndedSequence: int64(record.Seq)}
					proof.witness.EndedHash, err = ledger.ParseDigest(record.Hash)
				}
				if err != nil {
					return proof, err
				}
				return proof, reader.Close()
			}
			if err != nil {
				return proof, err
			}
		}
		if commit.Last >= through {
			return proof, reader.Close()
		}
	}
}

// promotionChecks reads the active ordered definitions, hashing each adapter's
// own frozen preimage (including python-unittest), never a Go-only projection.
func (s *Service) promotionChecks(ctx context.Context, active ActivePolicy, workspaceID uuid.UUID) ([]ledger.ValidationRequiredCheck, ledger.Digest, error) {
	var hash ledger.Digest
	for _, policy := range active.Target.WorkspacePolicies {
		if policy.WorkspaceID == workspaceID {
			hash = policy.CheckPolicyHash
		}
	}
	body, err := s.store.ReadBody(ctx, hash)
	if err != nil {
		return nil, hash, err
	}
	checks, digest, err := ledger.LoadWorkspaceChecks(body)
	if err != nil || digest != hash || checks.WorkspaceID != workspaceID {
		return nil, hash, ErrInvalid
	}
	var required []ledger.ValidationRequiredCheck
	for _, id := range checks.Required {
		for _, check := range checks.Checks {
			if check.CheckID == id {
				preimage, err := check.CheckPreimage()
				if err != nil {
					return nil, hash, err
				}
				required = append(required, ledger.ValidationRequiredCheck{CheckID: id, CheckSHA256: ledger.Digest(sha256.Sum256(preimage))})
			}
		}
	}
	if len(required) == 0 || len(required) != len(checks.Required) {
		return nil, hash, ErrInvalid
	}
	return required, hash, nil
}

// verdict applies the same bound proof at completion and recovery. Recovery
// supplies nil required: the intent already committed the active-policy check.
func (p promotionProof) verdict(colony uuid.UUID, r requestState, subject ledger.ValidationSubject, required []ledger.ValidationRequiredCheck, policyHash ledger.Digest) (outcome, reason string) {
	unavailable := func(reason string) (string, string) { return ledger.FailedValidationUnavailable, reason }
	request := p.request
	if p.invalid || request.ValidationID == (uuid.UUID{}) || request.Trigger.Kind != "promotion" || request.Trigger.SourceSequence != int64(r.sequence) || request.Trigger.SourceRecordHash != subject.SourceRecordHash || request.Origin.ContextID != r.admission.ContextID || request.Subject != subject || request.IncidentID != (uuid.UUID{}) || request.IncidentVersion != 0 || len(request.ReproductionPlan) != 0 {
		return unavailable("evidence_unavailable")
	}
	if required != nil {
		if request.CheckPolicyHash != policyHash || len(request.RequiredChecks) != len(required) {
			return unavailable("evidence_unavailable")
		}
		for i, check := range required {
			if request.RequiredChecks[i].CheckID != check.CheckID || request.RequiredChecks[i].CheckSHA256 != check.CheckSHA256 {
				return unavailable("evidence_unavailable")
			}
		}
	}
	if p.ending.Outcome != "finished" {
		return unavailable(promotionReason(p.ending.Outcome))
	}
	if len(p.attempts) != len(request.RequiredChecks) || len(p.ending.EvidenceIDs) != len(p.attempts) || len(p.ending.NotLaunchedCheckIDs) != 0 {
		return unavailable("evidence_unavailable")
	}
	failed, nonpassing := false, false
	attemptReason := ""
	for i, attempt := range p.attempts {
		q, check := attempt.queued, request.RequiredChecks[i]
		if q.Ordinal != int64(i+1) || q.Subject != subject || q.DefinitionID != check.DefinitionID || q.CheckSHA256 != check.CheckSHA256 || q.EnvironmentSHA256 != check.EnvironmentSHA256 || q.InventorySHA256 != check.InventorySHA256 || q.IncidentID != (uuid.UUID{}) || q.IncidentExecutionIndex != 0 {
			return unavailable("evidence_unavailable")
		}
		binding := ledger.ValidationBinding{Schema: 1, ColonyID: colony, Origin: request.Origin, Trigger: request.Trigger, Subject: q.Subject, ActivationRecordHash: request.ActivationRecordHash, Epoch: request.Epoch, FieldLawSHA256: request.FieldLawSHA256, ValidationPolicyHash: request.ValidationPolicyHash, CheckPolicyHash: request.CheckPolicyHash, EnvironmentPolicyHash: request.EnvironmentPolicyHash, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256}
		preimage, err := binding.Encode()
		if err != nil || q.BindingSHA256 != ledger.Digest(sha256.Sum256(preimage)) {
			return unavailable("evidence_unavailable")
		}
		e, exists := p.evidence[p.ending.EvidenceIDs[i]]
		if !exists || e.ValidationID != request.ValidationID || e.Subject != subject || e.BindingSHA256 != q.BindingSHA256 || e.DefinitionID != q.DefinitionID || e.CheckSHA256 != q.CheckSHA256 || e.EnvironmentSHA256 != q.EnvironmentSHA256 || !slices.Contains(e.AttemptIDs, q.AttemptID) {
			return unavailable("evidence_unavailable")
		}
		if e.Summary == "flaky" || e.Summary == "inconclusive" {
			nonpassing = true
		}
		if attempt.finished == nil {
			return unavailable("evidence_unavailable")
		}
		finish := attempt.finished
		attemptFailed := finish.Outcome == "failed" && e.Summary == "failed"
		failed = failed || attemptFailed
		if finish.Outcome != "passed" && finish.Outcome != "failed" && attemptReason == "" {
			attemptReason = promotionReason(finish.Reason)
		}
		if finish.Outcome == "passed" {
			if attempt.started == nil || finish.Canary.CanarySHA256 != attempt.started.CanarySHA256 || finish.Canary.NonceSHA256 != attempt.started.NonceSHA256 {
				return unavailable("evidence_unavailable")
			}
			if e.Summary != "passed" || e.PassCount <= 0 || e.FailureCount != 0 {
				nonpassing = true
			}
		} else if !attemptFailed {
			nonpassing = true
		}
	}
	if nonpassing {
		if attemptReason != "" {
			return unavailable(attemptReason)
		}
		return unavailable("validation_nonpassing")
	}
	if failed {
		return ledger.FailedValidationFailed, "required_check_failed"
	}
	return "", ""
}

// The caller holds both the workspace train and Service.mu from the activation
// guard through this read, the verdict and the final intent append.
func (s *Service) promotionGateLocked(ctx context.Context, w workspaceState, r requestState, completion promotionCompletion, activation ledger.Digest) (*ledger.PromotionValidationWitness, map[string]retainedRef, bool, error) {
	if activation == (ledger.Digest{}) {
		return nil, nil, false, &UnavailableError{Reason: "no_active_policy"}
	}
	through := s.store.Durable()
	proof, readErr := s.readPromotionProof(ctx, completion.validationID, completion.requestedSequence, through)
	var inconsistent *InconsistentError
	if errors.As(readErr, &inconsistent) {
		s.poisoned = true
		return nil, nil, false, fmt.Errorf("%w: %w", ErrPoisoned, readErr)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if readErr == nil && proof.request.ValidationID != (uuid.UUID{}) {
		if proof.request.ActivationRecordHash != activation {
			return nil, nil, false, &UnavailableError{Reason: "requirements_changed"}
		}
		if proof.ending.ValidationID == (uuid.UUID{}) {
			return nil, nil, false, &UnavailableError{Reason: "validation_pending"}
		}
	}
	outcome, reason := ledger.FailedValidationUnavailable, "evidence_unavailable"
	if readErr == nil {
		subject, err := generationDescriptor(w, r)
		if err == nil {
			subject, err = s.validationSourceRecords(ctx, subject, r.sequence, r.generation.GenerationID, through)
		}
		if err == nil {
			required, hash, err := s.promotionChecks(ctx, s.activePolicy, w.ID)
			if err == nil {
				outcome, reason = proof.verdict(s.store.Colony(), r, subject, required, hash)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if outcome == "" {
		return &proof.witness, nil, false, nil
	}
	failure := ledger.PromotionFailed{RequestID: r.admission.RequestID, Outcome: outcome, GenerationID: r.generation.GenerationID, Reason: reason, ValidationID: completion.validationID}
	drafts, ended, err := s.failureDrafts(r, failure, ledger.ActorCore, r.admission.ContextID)
	var released map[string]retainedRef
	if err == nil {
		released, err = s.finishFinalizationLocked(ctx, w.ID, drafts, ended)
	}
	return nil, released, true, err
}

// Recovery uses the committed activation and ending hashes, not policy bodies,
// current settings or a remembered completion verdict.
func (s *Service) recoverPromotionProof(ctx context.Context, w workspaceState, r requestState, intent ledger.FinalizationIntended) error {
	unavailable := &UnavailableError{Reason: "proof_unavailable"}
	witness := intent.ValidationWitness
	if witness == nil || witness.EndedSequence <= 0 || uint64(witness.EndedSequence) > s.store.Durable() {
		return unavailable
	}
	through := uint64(witness.EndedSequence)
	proof, err := s.readPromotionProof(ctx, witness.ValidationID, 0, through)
	var inconsistent *InconsistentError
	if errors.As(err, &inconsistent) {
		s.mu.Lock()
		s.poisoned = true
		s.mu.Unlock()
		return fmt.Errorf("%w: %w", ErrPoisoned, err)
	}
	if err != nil || proof.witness != *witness || proof.request.ActivationRecordHash != intent.ActivationRecordHash {
		return unavailable
	}
	subject, err := generationDescriptor(w, r)
	if err == nil {
		subject, err = s.validationSourceRecords(ctx, subject, r.sequence, r.generation.GenerationID, through)
	}
	if err != nil {
		return unavailable
	}
	if outcome, _ := proof.verdict(s.store.Colony(), r, subject, nil, ledger.Digest{}); outcome != "" {
		return unavailable
	}
	return nil
}

func promotionReason(reason string) string {
	if reason == "cancelled" {
		return "validation_cancelled"
	}
	if len(reason) == 0 || len(reason) > 64 || reason[0] < 'a' || reason[0] > 'z' {
		return "validation_nonpassing"
	}
	for _, c := range []byte(reason) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return "validation_nonpassing"
		}
	}
	return reason
}

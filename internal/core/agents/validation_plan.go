package agents

import (
	"context"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// Retain only the selected witnesses, not a second copy of ledger history.
// Cold scans use the existing prepare/resolve/revalidate history protocol.
func (s *Service) validationWitnesses(ctx context.Context, reads *historyReadSet, workspace, turn uuid.UUID, through uint64) (map[string]ledger.Record, error) {
	key := directoryHistoryKey{ID: workspace, Selection: directoryReadSelection{Purpose: "validation-witnesses", PendingID: turn}}
	value, err := readHistory(ctx, reads, 0, through, key, func(ctx context.Context) (historyCommitValue, error) {
		selected := map[string]ledger.Record{}
		requests := map[uuid.UUID]bool{}
		err := s.scan(ctx, 0, through, func(c ledger.Commit) error {
			for _, record := range c.Records {
				switch record.Type {
				case ledger.TypePolicyActivated:
					selected[record.Type] = record
				case ledger.TypeWorkspaceRegistered:
					p, err := ledger.DecodeWorkspaceRegistered(record.Payload)
					if err != nil {
						return err
					}
					if p.WorkspaceID == workspace {
						selected[record.Type] = record
					}
				case ledger.TypeCaptureInputsPinned:
					p, err := ledger.DecodeCaptureInputsPinned(record.Payload)
					if err != nil {
						return err
					}
					if p.WorkspaceID == workspace {
						selected[record.Type] = record
					}
				case ledger.TypePromotionAdmitted:
					p, err := ledger.DecodePromotionAdmitted(record.Payload)
					if err != nil {
						return err
					}
					if p.WorkspaceID == workspace {
						requests[p.RequestID] = true
					}
				case ledger.TypePromotionAccepted:
					p, err := ledger.DecodePromotionAccepted(record.Payload)
					if err != nil {
						return err
					}
					if requests[p.RequestID] {
						selected[record.Type] = record
					}
				case ledger.TypeRuntimeTurnBound, ledger.TypeRuntimeTurnResult, ledger.TypeRuntimeContinuationChanged:
					if turn != (uuid.UUID{}) && record.TurnID == turn {
						selected[record.Type] = record
					}
				}
			}
			return nil
		})
		var records []ledger.Record
		for _, record := range selected {
			records = append(records, record)
		}
		return encodeHistoryCommit(ledger.Commit{Records: records}), err
	})
	if err != nil {
		return nil, err
	}
	c, err := decodeHistoryCommit(value)
	if err != nil {
		return nil, err
	}
	out := map[string]ledger.Record{}
	for _, record := range c.Records {
		out[record.Type] = record
	}
	return out, nil
}

func validationRecordHash(record ledger.Record) ledger.Digest {
	digest, _ := ledger.ParseDigest(record.Hash)
	return digest
}

func (s *Service) validationRequestSources(ctx context.Context, reads *historyReadSet, r ledger.ValidationRequested, first uint64) error {
	witnesses, err := s.validationWitnesses(ctx, reads, r.Subject.WorkspaceID, r.Origin.TurnID, first-1)
	if err != nil {
		return err
	}
	bad := func() error { return inconsistent(first, "validation request sources") }
	activation := witnesses[ledger.TypePolicyActivated]
	active, err := ledger.DecodePolicyActivated(activation.Payload)
	if err != nil || validationRecordHash(activation) != r.ActivationRecordHash || active.Epoch != r.Epoch || active.FieldLawSHA256 != r.FieldLawSHA256 || active.ValidationPolicyHash != r.ValidationPolicyHash {
		return bad()
	}
	policyFound := false
	for _, p := range active.WorkspacePolicies {
		if p.WorkspaceID == r.Subject.WorkspaceID && p.CheckPolicyHash == r.CheckPolicyHash && p.EnvironmentPolicyHash == r.EnvironmentPolicyHash {
			policyFound = true
		}
	}
	if r.Trigger.Kind == "reproduction" {
		incident := s.p.validation.incidents[r.IncidentID]
		evidence := s.p.validation.evidence[incident.evidence]
		definition := s.p.validation.definitions[evidence.DefinitionID]
		if incident.version == 0 || len(r.RequiredChecks) != 1 || r.RequiredChecks[0].DefinitionID != definition.DefinitionID ||
			r.CheckPolicyHash != definition.CheckPolicyHash || r.EnvironmentPolicyHash != definition.EnvironmentPolicyHash {
			return bad()
		}
	} else if !policyFound {
		return bad()
	}
	if r.Trigger.Kind == "promotion" {
		if r.Subject.Kind != "generation" || r.Trigger.SourceSequence != r.Subject.SourceSequence || r.Trigger.SourceRecordHash != r.Subject.SourceRecordHash {
			return bad()
		}
	}
	if r.Trigger.Kind == "hook" {
		bound, ended := witnesses[ledger.TypeRuntimeTurnBound], witnesses[ledger.TypeRuntimeTurnResult]
		if bound.Seq == 0 || bound.Seq >= uint64(r.Trigger.SourceSequence) || ended.Seq <= uint64(r.Trigger.SourceSequence) || ended.Seq >= first {
			return bad()
		}
		for _, record := range []ledger.Record{bound, ended} {
			if record.AgentID != r.Origin.AgentID || record.ExecutionSessionID != r.Origin.ExecutionSessionID || record.ContextID != r.Origin.ContextID {
				return bad()
			}
		}
		if owner := witnesses[ledger.TypeRuntimeContinuationChanged]; owner.Seq != 0 {
			c, err := ledger.DecodeRuntimeContinuationChanged(owner.Payload)
			if err != nil || c.State != "terminal" || owner.Seq >= first {
				return bad()
			}
		}
	}
	if r.Trigger.Kind == "reproduction" {
		records, err := s.sourceRecords(ctx, reads, []int64{r.Trigger.SourceSequence}, first-1)
		if err != nil {
			return err
		}
		record := records[r.Trigger.SourceSequence]
		e, err := ledger.DecodeValidationEvidence(record.Payload)
		if err != nil || record.Type != ledger.TypeValidationEvidence || validationRecordHash(record) != r.Trigger.SourceRecordHash || e.IncidentID != r.IncidentID || !e.Canonical || e.FailureGrade == "none" {
			return bad()
		}
	}
	return s.validationSubjectSource(ctx, reads, r.Subject, r.Origin, first)
}

func (s *Service) validationSubjectSource(ctx context.Context, reads *historyReadSet, subject ledger.ValidationSubject, origin ledger.ValidationOrigin, first uint64) error {
	sequences := []int64{subject.SourceSequence}
	if subject.Kind == "generation" {
		sequences = append(sequences, subject.GenerationSequence)
	}
	records, err := s.sourceRecords(ctx, reads, sequences, first-1)
	if err != nil {
		return err
	}
	source := records[subject.SourceSequence]
	bad := func() error { return inconsistent(first, "validation subject source") }
	if validationRecordHash(source) != subject.SourceRecordHash {
		return bad()
	}
	switch subject.Kind {
	case "observation":
		p, err := ledger.DecodeScratchChanged(source.Payload)
		if err != nil || source.Type != ledger.TypeScratchChanged || p.WorkspaceID != subject.WorkspaceID || p.ContextID != origin.ContextID || p.ScratchCommit != subject.Commit || p.ScratchTree != subject.Tree || p.ManifestSHA256 != subject.SourceManifestSHA256 || p.InputsRevision != subject.CaptureInputsRevision || p.CaptureInputsSHA256 != subject.CaptureInputsSHA256 {
			return bad()
		}
	case "generation":
		p, err := ledger.DecodePromotionAdmitted(source.Payload)
		if err != nil || source.Type != ledger.TypePromotionAdmitted || p.WorkspaceID != subject.WorkspaceID || p.ContextID != origin.ContextID || p.RequestID != subject.RequestID || p.CaptureID != subject.CaptureID || p.SealedTree != subject.SubmissionTree || p.DeltaBaseTree != subject.SubmissionBase || p.ManifestSHA256 != subject.SourceManifestSHA256 {
			return bad()
		}
		genRecord := records[subject.GenerationSequence]
		gen, err := ledger.DecodeGenerationDerived(genRecord.Payload)
		if err != nil || genRecord.Type != ledger.TypeGenerationDerived || validationRecordHash(genRecord) != subject.GenerationHash || gen.Outcome != "clean" || gen.RequestID != subject.RequestID || gen.GenerationID != subject.GenerationID || gen.DerivedCommit != subject.Commit || gen.DerivedTree != subject.Tree || gen.InputsRevision != subject.CaptureInputsRevision || gen.PredecessorCommit != subject.PredecessorCommit || gen.PredecessorTree != subject.PredecessorTree || gen.PredecessorRequestID != subject.PredecessorRequestID || gen.PredecessorGenerationID != subject.PredecessorGenerationID || gen.PredecessorWitnessSeq != subject.PredecessorWitnessSeq || gen.IntegrationRules != subject.IntegrationRules {
			return bad()
		}
	case "canonical":
		if source.Type == ledger.TypePromotionAccepted {
			p, err := ledger.DecodePromotionAccepted(source.Payload)
			if err != nil || p.AcceptedCommit != subject.Commit || p.AcceptedTree != subject.Tree {
				return bad()
			}
		} else if source.Type == ledger.TypeWorkspaceRegistered {
			p, err := ledger.DecodeWorkspaceRegistered(source.Payload)
			if err != nil || p.WorkspaceID != subject.WorkspaceID || p.ObjectFormat != subject.ObjectFormat {
				return bad()
			}
		} else {
			return bad()
		}
	default:
		return bad()
	}
	return nil
}

func (s *Service) validationHookSource(ctx context.Context, reads *historyReadSet, h ledger.ValidationHookRefused, origin ledger.Origin, first uint64) error {
	records, err := s.sourceRecords(ctx, reads, []int64{h.SourceSequence}, first-1)
	if err != nil {
		return err
	}
	source := records[h.SourceSequence]
	p, err := ledger.DecodeScratchChanged(source.Payload)
	if err != nil || source.Type != ledger.TypeScratchChanged || p.WorkspaceID != h.WorkspaceID || p.ContextID != origin.ContextID || validationRecordHash(source) != h.SourceRecordHash {
		return inconsistent(first, "validation hook source")
	}
	return nil
}
func (s *Service) validationAcceptanceSource(ctx context.Context, reads *historyReadSet, sequence int64, hash ledger.Digest, subject ledger.ValidationSubject, first uint64) error {
	if sequence == 0 {
		return nil
	} // Frozen released payloads permit an absent pair.
	records, err := s.sourceRecords(ctx, reads, []int64{sequence}, first-1)
	if err != nil {
		return err
	}
	record := records[sequence]
	if record.Type != ledger.TypePromotionAccepted || validationRecordHash(record) != hash {
		return inconsistent(first, "validation acceptance witness")
	}
	accepted, err := ledger.DecodePromotionAccepted(record.Payload)
	if err != nil || accepted.AcceptedCommit != subject.PredecessorCommit || accepted.AcceptedTree != subject.PredecessorTree || subject.PredecessorRequestID != (uuid.UUID{}) && (accepted.RequestID != subject.PredecessorRequestID || accepted.GenerationID != subject.PredecessorGenerationID) {
		return inconsistent(first, "validation exact predecessor witness")
	}
	witnesses, err := s.validationWitnesses(ctx, reads, subject.WorkspaceID, uuid.UUID{}, first-1)
	if err != nil {
		return err
	}
	if witnesses[ledger.TypePromotionAccepted].Seq != record.Seq {
		return inconsistent(first, "validation accepted workspace prefix")
	}
	return nil
}
func (s *Service) validationAdjacentSource(ctx context.Context, reads *historyReadSet, evidence ledger.ValidationEvidence, first uint64) error {
	a := evidence.Adjacent
	records, err := s.sourceRecords(ctx, reads, []int64{a.AcceptanceSequence}, first-1)
	if err != nil {
		return err
	}
	record := records[a.AcceptanceSequence]
	p, err := ledger.DecodePromotionAccepted(record.Payload)
	if err != nil || record.Type != ledger.TypePromotionAccepted || validationRecordHash(record) != a.AcceptanceHash || p.RequestID != a.PromotionRequestID || p.PredecessorCommit != a.BeforeCommit || p.PredecessorTree != a.BeforeTree || p.AcceptedCommit != a.AfterCommit || p.AcceptedTree != a.AfterTree {
		return inconsistent(first, "validation adjacent witness")
	}
	for _, id := range append(append([]uuid.UUID{}, a.BeforeEvidenceIDs...), a.AfterEvidenceIDs...) {
		if id != evidence.EvidenceID {
			if _, ok := s.p.validation.evidence[id]; !ok {
				return inconsistent(first, "validation adjacent evidence")
			}
		}
	}
	return nil
}

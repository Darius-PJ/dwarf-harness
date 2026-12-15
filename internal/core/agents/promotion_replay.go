package agents

import (
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type promotionGroup struct {
	first   uint64
	command ledger.Command
	receipt ledger.PromotionReceipt
}

func decodePromotionFamily(d []ledger.Draft, first uint64) (*promotionGroup, error) {
	found := false
	for _, draft := range d {
		found = found || draft.Type == ledger.TypePromotionReceipt
	}
	if !found {
		return nil, nil
	}
	bad := func() (*promotionGroup, error) { return nil, inconsistent(first, "promotion admission group") }
	if len(d) != 4 || d[0].Type != ledger.TypeCommand || d[1].Type != ledger.TypePromotionAdmitted || d[2].Type != ledger.TypeBodyPin || d[3].Type != ledger.TypePromotionReceipt {
		return bad()
	}
	command, err := ledger.DecodeCommand(d[0].Payload)
	if err != nil {
		return bad()
	}
	receipt, err := ledger.DecodePromotionReceipt(d[3].Payload)
	if err != nil || receipt.CommandID != command.CommandID || receipt.SubmissionSHA256 != command.SubmissionSHA256 || receipt.EffectSequence != int64(first+1) {
		return bad()
	}
	sub := receipt.Submission
	admitted, err := ledger.DecodePromotionAdmitted(d[1].Payload)
	if err != nil || admitted.RequestID != command.CommandID || admitted.ContextID != sub.Origin.ContextID || admitted.WorkspaceID != sub.Arguments.WorkspaceID || admitted.ParentRequestID != sub.Arguments.Head || admitted.RestartFrom != sub.Arguments.RestartFrom {
		return bad()
	}
	pin, err := ledger.DecodeBodyPin(d[2].Payload)
	if err != nil || pin.PinID != admitted.PinID || !slices.Equal(d[1].BodyRefs, []ledger.Digest{admitted.ManifestSHA256}) || !slices.Equal(d[1].BodyRefs, d[2].BodyRefs) {
		return bad()
	}
	for _, i := range []int{0, 3} {
		r := d[i]
		if r.TypeVersion != 1 || r.Actor != ledger.ActorOwner || r.AgentID != sub.Origin.AgentID || r.ExecutionSessionID != sub.Origin.SessionID || r.ContextID != sub.Origin.ContextID || r.OperationID != command.CommandID || r.TurnID != (uuid.UUID{}) || len(r.BodyRefs) != 0 || r.MeasurementPath != "" {
			return bad()
		}
	}
	return &promotionGroup{first: first, command: command, receipt: receipt}, nil
}

// Workspace owns the F2 reducer. This projection retains only the committed
// identities needed by command history, capacity, coordination and disclosure.
type promotionRequestState struct {
	admission       ledger.PromotionAdmitted
	sequence        uint64
	hash            ledger.Digest
	origin          ledger.Origin
	receipt         *ledger.PromotionReceipt
	receiptSequence uint64
	generation      ledger.GenerationDerived
	validationID    uuid.UUID
	intent          bool
	state, reason   string
	failedRequestID uuid.UUID
	endedSequence   uint64
	endedHash       ledger.Digest
}

func (s *Service) stagePromotions(c ledger.Commit, group *promotionGroup) (map[uuid.UUID]promotionRequestState, error) {
	next := map[uuid.UUID]promotionRequestState{}
	get := func(id uuid.UUID) promotionRequestState {
		if value, ok := next[id]; ok {
			return value
		}
		return s.p.promotions[id]
	}
	for _, record := range c.Records {
		switch record.Type {
		case ledger.TypePromotionAdmitted:
			p, err := ledger.DecodePromotionAdmitted(record.Payload)
			if err != nil {
				return nil, err
			}
			next[p.RequestID] = promotionRequestState{admission: p, sequence: record.Seq, hash: validationRecordHash(record), origin: ledger.Origin{AgentID: record.AgentID, SessionID: record.ExecutionSessionID, ContextID: p.ContextID}, state: "pending"}
		case ledger.TypePromotionReceipt:
			if group == nil {
				return nil, inconsistent(record.Seq, "promotion receipt without group")
			}
			p := get(group.receipt.RequestID)
			p.receipt, p.receiptSequence, p.origin = &group.receipt, record.Seq, group.receipt.Submission.Origin
			next[group.receipt.RequestID] = p
		case ledger.TypeGenerationDerived:
			g, err := ledger.DecodeGenerationDerived(record.Payload)
			if err != nil {
				return nil, err
			}
			p := get(g.RequestID)
			p.generation, p.validationID = g, uuid.UUID{}
			next[g.RequestID] = p
		case ledger.TypeValidationRequested:
			r, err := ledger.DecodeValidationRequested(record.Payload)
			if err != nil {
				return nil, err
			}
			if r.Trigger.Kind == "promotion" {
				p := get(r.Subject.RequestID)
				if p.generation.GenerationID == r.Subject.GenerationID {
					p.validationID = r.ValidationID
					next[r.Subject.RequestID] = p
				}
			}
		case ledger.TypeFinalizationIntended:
			i, err := ledger.DecodeFinalizationIntended(record.Payload)
			if err != nil {
				return nil, err
			}
			p := get(i.RequestID)
			p.intent, p.state = true, "finalizing"
			next[i.RequestID] = p
		case ledger.TypePromotionAccepted:
			a, err := ledger.DecodePromotionAccepted(record.Payload)
			if err != nil {
				return nil, err
			}
			p := get(a.RequestID)
			p.state, p.endedSequence, p.endedHash, p.intent = "accepted", record.Seq, validationRecordHash(record), false
			next[a.RequestID] = p
		case ledger.TypePromotionNoChange:
			a, err := ledger.DecodePromotionNoChange(record.Payload)
			if err != nil {
				return nil, err
			}
			p := get(a.RequestID)
			p.state, p.endedSequence, p.endedHash = "no_change", record.Seq, validationRecordHash(record)
			next[a.RequestID] = p
		case ledger.TypePromotionFailed:
			f, err := ledger.DecodePromotionFailed(record.Payload)
			if err != nil {
				return nil, err
			}
			p := get(f.RequestID)
			p.state, p.reason, p.failedRequestID, p.endedSequence, p.endedHash, p.intent = f.Outcome, f.Reason, f.FailedRequestID, record.Seq, validationRecordHash(record), false
			switch f.Outcome {
			case "validation_failed", "validation_unavailable":
				p.state = "rejected"
			case "conflict", "dependency_failed", "cancelled", "interrupted":
			default:
				p.state = "unknown_failure"
			}
			next[f.RequestID] = p
		}
	}
	return next, nil
}

func (s *Service) wakePromotionEndingsLocked(installed map[uuid.UUID]promotionRequestState) {
	for _, request := range installed {
		if request.endedSequence != 0 {
			s.dispatchValidationsLocked()
			return
		}
	}
}

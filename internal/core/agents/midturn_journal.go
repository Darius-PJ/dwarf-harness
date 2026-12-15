package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func midTurnDrafts(command uuid.UUID, sub ledger.MidTurnSubmission, first uint64, extra []ledger.Digest) ([]ledger.Draft, error) {
	raw, err := sub.Encode()
	if err != nil || !validID(command) {
		return nil, ErrInvalid
	}
	var effect validationPayload
	var typ string
	var run, pin uuid.UUID
	switch a := sub.Arguments.(type) {
	case ledger.MidTurnRunArguments:
		effect, typ, run, pin = ledger.ValidationMidTurnRequested(a), ledger.TypeValidationMidTurnRequested, a.RunID, a.PinID
	case ledger.MidTurnCaptureArguments:
		effect, typ, run, pin = ledger.ValidationMidTurnCaptured(a), ledger.TypeValidationMidTurnCaptured, a.RunID, a.PinID
	case ledger.MidTurnStartArguments:
		effect, typ, run = ledger.ValidationMidTurnCheckStarted(a), ledger.TypeValidationMidTurnCheckStarted, a.RunID
	case ledger.MidTurnFinishArguments:
		effect, typ, run, pin = ledger.ValidationMidTurnCheckFinished(a), ledger.TypeValidationMidTurnCheckFinished, a.RunID, a.PinID
	case ledger.MidTurnEndArguments:
		effect, typ, run = ledger.ValidationMidTurnEnded{RunID: a.RunID, ExpectedVersion: sub.ExpectedVersion, Outcome: a.Outcome, Reason: a.Reason, CapturedSequence: a.CapturedSequence, FinishedSequences: a.FinishedSequences, NotRunCheckIDs: a.NotRunCheckIDs, ResourceState: a.ResourceState, ChargedMS: a.ChargedMS, ElapsedNS: a.ElapsedNS}, ledger.TypeValidationMidTurnEnded, a.RunID
	default:
		return nil, ErrInvalid
	}
	refs, err := ledger.MidTurnBodyRefs(effect)
	if err != nil {
		return nil, err
	}
	refs = append(refs, extra...)
	slices.SortFunc(refs, func(a, b ledger.Digest) int { return slices.Compare(a[:], b[:]) })
	refs = slices.Compact(refs)
	if (pin != (uuid.UUID{})) != (len(refs) != 0) {
		return nil, ErrInvalid
	}
	digest := ledger.Digest(sha256.Sum256(raw))
	var drafts []ledger.Draft
	add := func(typ string, payload validationPayload, refs []ledger.Digest) error {
		raw, err := payload.Encode()
		if err != nil {
			return err
		}
		drafts = append(drafts, ledger.Draft{Type: typ, TypeVersion: 1, Actor: ledger.ActorCore, AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID, ContextID: sub.Origin.ContextID, TurnID: sub.TurnID, OperationID: command, Payload: raw, BodyRefs: refs})
		return nil
	}
	if err := add(ledger.TypeCommand, ledger.Command{CommandID: command, SubmissionSHA256: digest}, nil); err != nil {
		return nil, err
	}
	if err := add(typ, effect, refs); err != nil {
		return nil, err
	}
	if pin != (uuid.UUID{}) {
		if err := add(ledger.TypeBodyPin, ledger.BodyPin{PinID: pin}, refs); err != nil {
			return nil, err
		}
	}
	err = add(ledger.TypeValidationMidTurnReceipt, ledger.ValidationMidTurnReceipt{CommandID: command, SubmissionSHA256: digest, Submission: sub, RunID: run, EffectSequence: int64(first + 1), Outcome: "recorded"}, nil)
	return drafts, err
}

// The caller holds the origin's scope gate and mu. A cold preflight read may
// release mu; its builder therefore derives every expectation again. Submit's
// acknowledgement and installation stay locked together.
func (s *Service) commitMidTurnLocked(ctx context.Context, command uuid.UUID, build func(*historyReadSet) (ledger.MidTurnSubmission, []ledger.Digest, error)) (ledger.ValidationMidTurnReceipt, error) {
	for range tailAttempts {
		reads := &historyReadSet{}
		var drafts []ledger.Draft
		var prior *midTurnGroup
		err := s.prepareHistoryLocked(ctx, reads, nil, true, func(reads *historyReadSet) error {
			drafts, prior = nil, nil
			sub, refs, err := build(reads)
			if err != nil {
				return err
			}
			raw, err := sub.Encode()
			if err != nil {
				return err
			}
			match, err := s.findCommand(ctx, reads, command, 0, s.p.through)
			if err != nil {
				return err
			}
			if match.found {
				if match.midturn == nil || match.command.SubmissionSHA256 != ledger.Digest(sha256.Sum256(raw)) {
					return ErrCommandMismatch
				}
				prior = match.midturn
				return nil
			}
			drafts, err = midTurnDrafts(command, sub, s.p.through+1, refs)
			if err != nil {
				return err
			}
			if s.deps.beforeSubmit != nil {
				drafts = s.deps.beforeSubmit(drafts)
			}
			g, err := decodeMidTurnFamily(drafts, s.p.through+1)
			if err != nil {
				return err
			}
			if g == nil || g.command.CommandID != command || g.command.SubmissionSHA256 != ledger.Digest(sha256.Sum256(raw)) {
				return ErrInconsistent
			}
			_, err = s.planMidTurn(ctx, reads, g)
			return err
		})
		if err != nil {
			return ledger.ValidationMidTurnReceipt{}, err
		}
		if prior != nil {
			return prior.receipt, nil
		}
		through := s.p.through
		ack, err := s.store.SubmitAt(ctx, through, drafts[0], drafts[1:])
		if errors.Is(err, ledgerstore.ErrTailMoved) {
			continue
		}
		if err != nil {
			if errors.Is(err, appender.ErrUncertain) || errors.Is(err, appender.ErrPoisoned) {
				s.poisoned = true
			}
			if errors.Is(err, ledgerstore.ErrCommandMismatch) {
				err = ErrCommandMismatch
			}
			return ledger.ValidationMidTurnReceipt{}, err
		}
		commit, checkpoint, err := s.readCommittedRange(context.Background(), ack.First, ack.Last, s.history.checkpoint(through))
		if err != nil {
			s.poisoned = true
			return ledger.ValidationMidTurnReceipt{}, err
		}
		reads.rounds = max(reads.rounds, 2)
		match, install, err := s.stageCommitLocked(context.Background(), reads, commit, nil)
		if err != nil || match.midturn == nil {
			s.poisoned = true
			if err == nil {
				err = ErrInconsistent
			}
			return ledger.ValidationMidTurnReceipt{}, err
		}
		install()
		s.history.putCheckpoint(commit.Last, checkpoint)
		return match.midturn.receipt, nil
	}
	return ledger.ValidationMidTurnReceipt{}, &BusyError{Reason: "ledger_tail"}
}

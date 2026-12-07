package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

type validationPayload interface {
	Encode() (json.RawMessage, error)
}
type validationPins struct {
	definition, failure []ledger.Digest
	unpin               uuid.UUID
}

// validationDrafts is shared by production and group validation. Replay derives
// retention from earlier records; it never consults today's settings or bodies.
func validationDrafts(command uuid.UUID, sub ledger.ValidationSubmission, first uint64, pins validationPins) ([]ledger.Draft, error) {
	raw, err := sub.Encode()
	if err != nil || !validID(command) {
		return nil, ErrInvalid
	}
	digest := ledger.Digest(sha256.Sum256(raw))
	var drafts []ledger.Draft
	add := func(typ string, actor ledger.Actor, payload validationPayload, refs []ledger.Digest) {
		if err != nil {
			return
		}
		var data json.RawMessage
		data, err = payload.Encode()
		if err != nil {
			return
		}
		drafts = append(drafts, ledger.Draft{Type: typ, TypeVersion: 1, Actor: actor, AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID, ContextID: sub.Origin.ContextID, OperationID: command, Payload: data, BodyRefs: refs})
	}
	effect := func(typ string, payload validationPayload) {
		var refs []ledger.Digest
		refs, err = ledger.ValidationBodyRefs(payload, nil, nil)
		add(typ, ledger.ActorCore, payload, refs)
	}
	pin := func(id uuid.UUID, refs []ledger.Digest) {
		add(ledger.TypeBodyPin, ledger.ActorCore, ledger.BodyPin{PinID: id}, refs)
	}
	actor := ledger.Actor(sub.Actor)
	add(ledger.TypeCommand, actor, ledger.Command{CommandID: command, SubmissionSHA256: digest}, nil)
	receipt := ledger.ValidationReceipt{CommandID: command, SubmissionSHA256: digest, Submission: sub, Operation: sub.Operation, Version: sub.ExpectedVersion, EffectSequence: int64(first + 1)}
	ended := func(id uuid.UUID, a ledger.ValidationReconcileEnded) {
		effect(ledger.TypeValidationRequestEnded, ledger.ValidationRequestEnded{ValidationID: id, ExpectedVersion: receipt.Version, Outcome: a.Outcome, Reason: a.Reason, EvidenceIDs: a.EvidenceIDs, NotLaunchedCheckIDs: a.NotLaunchedCheckIDs})
		receipt.Version++
		if pins.unpin != (uuid.UUID{}) {
			add(ledger.TypeBodyUnpin, ledger.ActorCore, ledger.BodyUnpin{PinID: pins.unpin}, nil)
		}
	}
	switch a := sub.Arguments.(type) {
	case ledger.ValidationDefineArguments:
		receipt.DefinitionID = a.DefinitionID
		add(ledger.TypeValidationCheckDefined, ledger.ActorCore, ledger.ValidationCheckDefined(a), pins.definition)
		pin(a.PinID, pins.definition)
	case ledger.ValidationRequestArguments:
		receipt.ValidationID, receipt.Version = a.Requested.ValidationID, 1
		effect(ledger.TypeValidationRequested, a.Requested)
		for _, q := range a.Attempts {
			effect(ledger.TypeValidationAttemptQueued, q)
		}
		pin(a.PinID, []ledger.Digest{a.Requested.Authorization.SourcePermissionsSHA256})
	case ledger.ValidationLaunchArguments:
		receipt.ValidationID = a.ValidationID
		effect(ledger.TypeValidationAttemptStarted, ledger.ValidationAttemptStarted(a))
	case ledger.ValidationFinishArguments:
		receipt.ValidationID = a.AttemptFinished.ValidationID
		effect(ledger.TypeValidationAttemptFinished, a.AttemptFinished)
		effect(ledger.TypeValidationEvidence, a.Evidence)
		if a.FailurePinID != (uuid.UUID{}) {
			pin(a.FailurePinID, pins.failure)
		}
	case ledger.ValidationChangeArguments:
		receipt.ValidationID = a.ValidationID
		state := "running"
		if sub.Operation == "validation.cancel" {
			state = "stopping"
		}
		effect(ledger.TypeValidationRequestChanged, ledger.ValidationRequestChanged{ValidationID: a.ValidationID, ExpectedVersion: sub.ExpectedVersion, State: state, Reason: a.Reason, ClosedAttempts: []ledger.ValidationClosedAttempt{}})
		receipt.Version++
	case ledger.ValidationEndArguments:
		receipt.ValidationID = a.ValidationID
		ended(a.ValidationID, ledger.ValidationReconcileEnded{Outcome: a.Outcome, Reason: a.Reason, EvidenceIDs: a.EvidenceIDs, NotLaunchedCheckIDs: a.NotLaunchedCheckIDs})
	case ledger.ValidationVisibilityArguments:
		receipt.ValidationID = a.ValidationID
		effect(ledger.TypeValidationVisibilityChanged, ledger.ValidationVisibilityChanged{ValidationID: a.ValidationID, AttemptIDs: a.AttemptIDs, ExpectedVersion: sub.ExpectedVersion, State: a.State, AuthorizationSHA256: a.AuthorizationSHA256, PredecessorAcceptanceSequence: a.PredecessorAcceptanceSequence, PredecessorAcceptanceHash: a.PredecessorAcceptanceHash})
		receipt.Version++
	case ledger.ValidationReconcileArguments:
		receipt.ValidationID = a.ValidationID
		if a.AttemptFinished != nil {
			effect(ledger.TypeValidationAttemptFinished, *a.AttemptFinished)
		}
		if a.Changed != nil {
			effect(ledger.TypeValidationRequestChanged, ledger.ValidationRequestChanged{ValidationID: a.ValidationID, ExpectedVersion: receipt.Version, State: "stopping", Reason: a.Changed.Reason, ClosedAttempts: a.Changed.ClosedAttempts})
			receipt.Version++
		}
		if a.Ended != nil {
			ended(a.ValidationID, *a.Ended)
		}
	case ledger.ValidationRefuseArguments:
		effect(ledger.TypeValidationHookRefused, ledger.ValidationHookRefused(a))
	default:
		return nil, ErrInvalid
	}
	add(ledger.TypeValidationReceipt, actor, receipt, nil)
	return drafts, err
}

// Caller holds mu; owner commands also hold their context's scope gate.
// Builders revalidate after cold reads. Only prepareHistoryLocked may release
// mu; durable acknowledgement and installation deliberately stay locked.
func (s *Service) commitValidationLocked(ctx context.Context, command uuid.UUID, build func(*historyReadSet) (ledger.ValidationSubmission, validationPins, error)) (ledger.ValidationReceipt, error) {
	for range tailAttempts {
		reads := &historyReadSet{}
		var drafts []ledger.Draft
		var prior *validationGroup
		err := s.prepareHistoryLocked(ctx, reads, nil, true, func(reads *historyReadSet) error {
			drafts, prior = nil, nil
			sub, pins, err := build(reads)
			if err != nil {
				return err
			}
			raw, err := sub.Encode()
			if err != nil {
				return err
			}
			if err := s.guardLauncherMatch(ctx, reads, commandMatch{command: ledger.Command{CommandID: command}}, s.p.through); err != nil {
				return err
			}
			match, err := s.findCommand(ctx, reads, command, 0, s.p.through)
			if err != nil {
				return err
			}
			if match.found {
				if match.validation == nil || match.command.SubmissionSHA256 != ledger.Digest(sha256.Sum256(raw)) {
					return ErrCommandMismatch
				}
				prior = match.validation
				return nil
			}
			drafts, err = validationDrafts(command, sub, s.p.through+1, pins)
			if err != nil {
				return err
			}
			if s.deps.beforeSubmit != nil {
				drafts = s.deps.beforeSubmit(drafts)
			}
			g, err := decodeValidationFamily(drafts, s.p.through+1)
			if err != nil {
				return err
			}
			if g == nil || g.command.CommandID != command || g.command.SubmissionSHA256 != ledger.Digest(sha256.Sum256(raw)) {
				return ErrInconsistent
			}
			_, err = s.planValidation(ctx, reads, g)
			return err
		})
		if err != nil {
			return ledger.ValidationReceipt{}, err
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
			return ledger.ValidationReceipt{}, err
		}
		commit, checkpoint, err := s.readCommittedRange(context.Background(), ack.First, ack.Last, s.history.checkpoint(through))
		if err != nil {
			s.poisoned = true
			return ledger.ValidationReceipt{}, err
		}
		reads.rounds = max(reads.rounds, 2)
		match, install, err := s.stageCommitLocked(context.Background(), reads, commit, nil)
		if err != nil || match.validation == nil {
			s.poisoned = true
			if err == nil {
				err = ErrInconsistent
			}
			return ledger.ValidationReceipt{}, err
		}
		install()
		s.history.putCheckpoint(commit.Last, checkpoint)
		return match.validation.receipt, nil
	}
	return ledger.ValidationReceipt{}, &BusyError{Reason: "ledger_tail"}
}

package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func launcherDrafts(id uuid.UUID, b ledger.LauncherCommandBound, first uint64) ([]ledger.Draft, error) {
	sub := launcherSubmission(b)
	raw, err := sub.Encode()
	if err != nil {
		return nil, ErrInvalid
	}
	digest := ledger.Digest(sha256.Sum256(raw))
	payloads := []paidEncoding{ledger.Command{CommandID: id, SubmissionSHA256: digest}, b, ledger.LauncherCommandReceipt{CommandID: id, SubmissionSHA256: digest, Submission: sub, Outcome: "recorded", EffectSequence: int64(first + 1)}}
	types := []string{ledger.TypeCommand, ledger.TypeLauncherCommandBound, ledger.TypeLauncherCommandReceipt}
	drafts := make([]ledger.Draft, 3)
	for i, payload := range payloads {
		raw, err := payload.Encode()
		if err != nil {
			return nil, err
		}
		drafts[i] = ledger.Draft{Type: types[i], TypeVersion: 1, Actor: ledger.ActorOwner, AgentID: b.Origin.AgentID, ExecutionSessionID: b.Origin.SessionID, ContextID: b.Origin.ContextID, OperationID: id, Payload: raw}
	}
	return drafts, nil
}

func (s *Service) bindLauncher(ctx context.Context, principal ledger.LauncherPrincipal, request ledger.LauncherMeaning, requireIdle bool) (*launcherGroup, LauncherResult, error) {
	ids := submissionIDs{request.Origin.AgentID, request.Origin.SessionID, request.Origin.ContextID}
	reads := &historyReadSet{}
	command, admission := uuid.NewV7(), uuid.NewV7()
	s.mu.Lock()
	defer s.mu.Unlock()
	for attempt := 1; ; attempt++ {
		var prior *launcherGroup
		var result LauncherResult
		var drafts []ledger.Draft
		err := s.prepareHistoryLocked(ctx, reads, &ids, true, func(reads *historyReadSet) error {
			prior, result, drafts = nil, LauncherResult{}, nil
			if !s.p.registeredOrigin(request.Origin) {
				return ErrNotBound
			}
			var err error
			prior, err = s.launcherBinding(ctx, reads, request.CommandID, s.p.through)
			if err != nil {
				return err
			}
			meaning := request
			if prior != nil {
				b := prior.bound
				if request.TaskBinding == nil {
					meaning.TaskBinding = b.TaskBinding
				}
				digest, err := meaning.Digest()
				if err != nil || b.RequestID != request.CommandID || b.Origin != request.Origin || !b.Principal.SameIdentity(principal) || b.RequestSHA256 != digest {
					return ErrCommandMismatch
				}
				result, err = s.launcherResult(ctx, reads, prior)
				if err != nil {
					return err
				}
				if result.State != "bound" {
					if meaning.Operation == "message.send" && result.Outcome == "applied" {
						target := ledger.Resource{Kind: "context", Binding: ledger.Binding(bindingOf(meaning.Origin)), Scope: "context", Slots: []string{}}
						_, err = s.loopGrantLocked(ctx, reads, meaning.Origin, "turn.inspect", []ledger.Resource{target}, 0)
					}
					return err
				}
				_, err = s.preflightLauncher(ctx, reads, meaning, requireIdle)
				return err
			}
			if request.Operation == "message.send" && meaning.TaskBinding == nil && s.loop != nil {
				meaning.TaskBinding = s.loop.settings[bindingOf(request.Origin)].TaskBinding
			}
			declared, err := s.preflightLauncher(ctx, reads, meaning, requireIdle)
			if err != nil {
				return err
			}
			b := ledger.LauncherCommandBound{RequestID: request.CommandID, Principal: principal, Origin: request.Origin, Operation: request.Operation, TaskBinding: meaning.TaskBinding, Target: request.Expected}
			b.RequestSHA256, err = meaning.Digest()
			if err != nil {
				return ErrInvalid
			}
			switch a := request.Arguments.(type) {
			case ledger.LauncherMessageSend:
				b.TurnID, b.NativeAdmissionID = a.TurnID, admission
				if declared != (uuid.UUID{}) {
					b.NativeAdmissionID = declared
				}
			case ledger.LauncherTurnCancel:
				b.TurnID = a.TurnID
			}
			drafts, err = launcherDrafts(command, b, s.p.through+1)
			if err != nil {
				return err
			}
			g, err := decodeLauncherFamily(drafts, s.p.through+1)
			if err != nil {
				return err
			}
			return s.planLauncher(ctx, reads, g, s.p.through)
		})
		if err != nil || prior != nil {
			return prior, result, err
		}
		committed, err := s.store.SubmitAt(ctx, s.p.through, drafts[0], drafts[1:])
		if errors.Is(err, ledgerstore.ErrTailMoved) {
			if attempt == tailAttempts {
				return nil, result, &BusyError{Reason: "ledger_tail"}
			}
			continue
		}
		if err != nil {
			if errors.Is(err, appender.ErrUncertain) || errors.Is(err, appender.ErrPoisoned) {
				s.poisoned = true
			}
			if errors.Is(err, ledgerstore.ErrCommandMismatch) {
				err = ErrCommandMismatch
			}
			return nil, result, err
		}
		if err := s.acknowledgeLocked(max(s.p.through, committed.Last)); err != nil {
			s.poisoned = true
			return nil, result, err
		}
		m, err := s.findCommand(context.Background(), nil, command, committed.First-1, committed.Last)
		if err != nil {
			return nil, result, err
		}
		if m.launcher == nil {
			s.poisoned = true
			return nil, result, ErrIntegrity
		}
		result, err = s.launcherResult(context.Background(), nil, m.launcher)
		return m.launcher, result, err
	}
}

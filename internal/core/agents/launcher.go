package agents

import (
	"context"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// SubmitLauncher is a trusted host entrance. The principal must come from the
// authenticated native peer; the task binding is resolved from Core settings.
// Only an explicit retry may dispatch a bound, authoritatively unadmitted call.
func (s *Service) SubmitLauncher(ctx context.Context, principal ledger.LauncherPrincipal, request ledger.LauncherMeaning) (LauncherResult, error) {
	return s.submitLauncher(ctx, principal, request, false)
}

// SubmitLanding submits a promotion only while its context is idle. This
// transient precondition is not part of either durable command identity.
func (s *Service) SubmitLanding(ctx context.Context, principal ledger.LauncherPrincipal, request ledger.LauncherMeaning) (LauncherResult, error) {
	if request.Operation != "promotion.request" {
		return LauncherResult{}, ErrInvalid
	}
	return s.submitLauncher(ctx, principal, request, true)
}

func (s *Service) submitLauncher(ctx context.Context, principal ledger.LauncherPrincipal, request ledger.LauncherMeaning, requireIdle bool) (LauncherResult, error) {
	if !principal.SameIdentity(principal) {
		return LauncherResult{}, ErrInvalid
	}
	if _, err := request.Encode(); err != nil {
		return LauncherResult{}, ErrInvalid
	}
	if a, ok := request.Arguments.(ledger.LauncherMessageSend); ok && (len(a.Text) > maxObjectBytes || len(a.Artifacts) > s.limits.MaxSelectedObjects) {
		return LauncherResult{}, ErrTooLarge
	}
	if err := s.enter(ctx); err != nil {
		return LauncherResult{}, err
	}
	defer s.active.Done()
	if a, ok := request.Arguments.(ledger.LauncherMessageSend); ok {
		s.mu.Lock()
		r := s.loop
		s.mu.Unlock()
		if r != nil {
			defer r.ownerMessage(request.Origin.AgentID)()
			if err := r.answerTask(ctx, request.Origin, request.CommandID, session.MessageSend{TurnID: a.TurnID, Text: a.Text, Artifacts: a.Artifacts}, &session.ExpectedEntity{Kind: request.Expected.Kind, ID: request.Expected.ID, Revision: request.Expected.Revision}, &request); err != nil {
				return LauncherResult{}, err
			}
		}
	}
	g, result, err := s.bindLauncher(ctx, principal, request, requireIdle)
	if err != nil || result.State != "bound" {
		return result, err
	}
	command := session.Command{Schema: 1, CommandID: request.CommandID, ContextID: request.Origin.ContextID, Operation: request.Operation, Expected: &session.ExpectedEntity{Kind: request.Expected.Kind, ID: request.Expected.ID, Revision: request.Expected.Revision}}
	switch a := request.Arguments.(type) {
	case ledger.LauncherMessageSend:
		command.Arguments = session.MessageSend{TurnID: a.TurnID, Text: a.Text, Artifacts: a.Artifacts}
	case ledger.LauncherTurnCancel:
		command.Arguments = session.TurnCancel{TurnID: a.TurnID}
	case ledger.LauncherPromotionRequest:
		command.Arguments = session.PromotionRequest{WorkspaceID: a.WorkspaceID, Head: a.Head, RestartFrom: a.RestartFrom, RequireIdle: requireIdle}
	}
	view, err := s.OpenSession(ctx, bindingOf(request.Origin))
	if err != nil {
		return result, err
	}
	defer view.Close()
	_, nativeErr := view.Do(ctx, command)
	ids := submissionIDs{request.Origin.AgentID, request.Origin.SessionID, request.Origin.ContextID}
	observed, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (LauncherResult, error) { return s.launcherResult(ctx, reads, g) })
	if err != nil {
		return result, err
	}
	if observed.State == "resolved" {
		return observed, nil
	}
	return observed, nativeErr
}

func (s *Service) preflightLauncher(ctx context.Context, reads *historyReadSet, request ledger.LauncherMeaning, requireIdle bool) (uuid.UUID, error) {
	origin := request.Origin
	if request.Operation != "turn.cancel" {
		if requireIdle {
			if err := s.landingActivityLocked(origin).refusal(); err != nil {
				return uuid.UUID{}, err
			}
		}
		if err := s.checkLauncherContext(origin, request.Expected); err != nil {
			return uuid.UUID{}, err
		}
	}
	if s.loop == nil || s.loopClosing {
		return uuid.UUID{}, ErrUnavailable
	}
	setting, ok := s.loop.settings[bindingOf(origin)]
	if !ok {
		return uuid.UUID{}, ErrUnavailable
	}
	switch a := request.Arguments.(type) {
	case ledger.LauncherMessageSend:
		if !sameScopedValue(request.TaskBinding, setting.TaskBinding) {
			return uuid.UUID{}, ErrCommandMismatch
		}
		target := ledger.Resource{Kind: "context", Binding: ledger.Binding(bindingOf(origin)), Scope: "context", Slots: []string{}}
		if _, err := s.loopGrantLocked(ctx, reads, origin, "turn.start", []ledger.Resource{target}, 0); err != nil {
			return uuid.UUID{}, err
		}
		first, err := s.classifyFirstAction(origin, request.CommandID, session.MessageSend{TurnID: a.TurnID, Text: a.Text, Artifacts: a.Artifacts}, request.TaskBinding)
		if err != nil {
			var held *EligibilityHeldError
			if errors.As(err, &held) {
				view, filterErr := s.filterEligibility(ctx, reads, origin, eligibilityView(s.p.agents[origin.AgentID].eligibility, s.p.through))
				if filterErr != nil {
					return uuid.UUID{}, filterErr
				}
				return uuid.UUID{}, &EligibilityHeldError{AgentID: origin.AgentID, EligibilityView: view}
			}
			return uuid.UUID{}, err
		}
		if first != nil {
			return first.FirstAction.PermittedTurn.AdmissionCommandID, nil
		}
	case ledger.LauncherTurnCancel:
		owner, err := s.loadContinuation(ctx, reads, a.TurnID, s.p.through)
		if err != nil {
			return uuid.UUID{}, err
		}
		if owner.Snapshot.Version == 0 {
			return uuid.UUID{}, ErrUnavailable
		}
		if owner.Origin != origin {
			return uuid.UUID{}, ErrDenied
		}
		work, found, err := s.loadWork(ctx, reads, a.TurnID, s.p.through)
		if err != nil {
			return uuid.UUID{}, err
		}
		if !found || work.origin != origin {
			return uuid.UUID{}, ErrIntegrity
		}
		if !work.ended && owner.Snapshot.Version != request.Expected.Revision {
			return uuid.UUID{}, &RevisionError{Expected: uint64(request.Expected.Revision), Current: uint64(owner.Snapshot.Version)}
		}
	}
	return uuid.UUID{}, nil
}

package agents

import (
	"context"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type landingActivity struct {
	working, running bool
}

// Read both facts from the accepted projection under Service.mu. A completed
// turn instead invalidates the request's expected context revision.
func (s *Service) landingActivityLocked(origin ledger.Origin) landingActivity {
	var a landingActivity
	for _, work := range s.p.work {
		if work.admission.Kind == "turn" && !work.released && work.origin.ContextID == origin.ContextID {
			a.working = true
			break
		}
	}
	for _, turn := range s.p.loopTurns {
		if turn.origin == origin {
			a.working = true
			break
		}
	}
	for _, owner := range s.p.owners {
		if owner.Origin == origin {
			a.working = true
			break
		}
	}
	for _, p := range s.p.promotions {
		if p.receipt != nil && p.origin == origin && p.endedSequence == 0 {
			a.running = true
			break
		}
	}
	return a
}

func (a landingActivity) refusal() error {
	if a.working {
		return promotionRefuse("busy", "land_turn_active")
	}
	if a.running {
		return promotionRefuse("busy", "land_active")
	}
	return nil
}

func (s *Service) preparePromotion(ctx context.Context, ids submissionIDs, attempt *session.PromotionAttempt) (session.PromotionPrepareResult, error) {
	var zero session.PromotionPrepareResult
	ws, err := queryHistory(ctx, s, &ids, func(*historyReadSet) (*workspace.Service, error) {
		if s.loop == nil || s.loop.workspace == nil {
			return nil, ErrUnavailable
		}
		return s.loop.workspace, s.validationAuthorizeLocked(ids, uuid.UUID{})
	})
	if err != nil {
		return zero, err
	}
	// Never wait for the context gate or hold Service.mu across the workspace
	// read. The returned predecessor is a proposal, rechecked at admission.
	target, err := ws.LandingTarget(ids.context)
	if err != nil {
		return zero, err
	}
	return queryHistory(ctx, s, &ids, func(*historyReadSet) (session.PromotionPrepareResult, error) {
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			return zero, err
		}
		origin := originOf(ids)
		activity := s.landingActivityLocked(origin)
		out := session.PromotionPrepareResult{
			ContextRevision: int64(s.p.scopes[keyFor(ids, "context")].revision),
			Working:         activity.working,
			LandingRunning:  activity.running,
		}
		switch target.ScratchCount {
		case 0:
			out.ScratchState = "none"
		case 1:
			out.ScratchState = "one"
			out.Target = &session.PromotionTarget{WorkspaceID: target.WorkspaceID, Head: target.Head, RestartFrom: target.RestartFrom}
		default:
			out.ScratchState = "several"
		}
		if attempt != nil {
			// Only the host can rule out a worker still approaching admission.
			out.AttemptState = "deciding"
			if p := s.p.promotions[attempt.RequestID]; p.receipt != nil {
				if p.origin != origin {
					return zero, ErrDenied
				}
				out.AttemptState = "admitted"
			}
		}
		return out, nil
	})
}

package agents

import (
	"bytes"
	"context"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// LauncherResult reports immutable binding and native witnesses, not an IPC ACK.
// The host may report in_progress while it owns the request's live call.
type LauncherResult struct {
	RequestID                       uuid.UUID
	BindingSequence                 uint64
	State, Outcome                  string
	ReceiptSequence, EffectSequence uint64
	TurnID                          uuid.UUID
}

type LauncherSession struct {
	Origin   ledger.Origin
	Title    string
	Revision uint64
}
type LauncherSessions struct {
	Rows    []LauncherSession
	Through uint64
}

// LauncherSessions returns only enabled owner views at one accepted head.
func (s *Service) LauncherSessions(ctx context.Context) (LauncherSessions, error) {
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (LauncherSessions, error) {
		page := LauncherSessions{Rows: []LauncherSession{}, Through: s.p.through}
		if s.loop == nil || s.loopClosing {
			return page, ErrUnavailable
		}
		for binding, setting := range s.loop.settings {
			ids, err := s.bindingLocked(binding, false)
			if err != nil {
				return page, err
			}
			origin := originOf(ids)
			page.Rows = append(page.Rows, LauncherSession{origin, setting.DisplayTitle, s.p.scopes[keyFor(ids, "context")].revision})
		}
		slices.SortFunc(page.Rows, func(a, b LauncherSession) int {
			if n := bytes.Compare(a.Origin.AgentID[:], b.Origin.AgentID[:]); n != 0 {
				return n
			}
			return bytes.Compare(a.Origin.ContextID[:], b.Origin.ContextID[:])
		})
		return page, nil
	})
}

// LauncherRequestStatus never dispatches work or infers absence from a RAM claim.
func (s *Service) LauncherRequestStatus(ctx context.Context, principal ledger.LauncherPrincipal, origin ledger.Origin, requestID uuid.UUID) (LauncherResult, error) {
	if !principal.SameIdentity(principal) || !validID(requestID) {
		return LauncherResult{}, ErrInvalid
	}
	ids := submissionIDs{origin.AgentID, origin.SessionID, origin.ContextID}
	return queryHistory(ctx, s, &ids, func(reads *historyReadSet) (LauncherResult, error) {
		if !s.p.registeredOrigin(origin) {
			return LauncherResult{}, ErrNotBound
		}
		g, err := s.launcherBinding(ctx, reads, requestID, s.p.through)
		if err != nil {
			return LauncherResult{}, err
		}
		if g == nil {
			return LauncherResult{}, ErrUnavailable
		}
		if g.bound.RequestID != requestID || g.bound.Origin != origin || !g.bound.Principal.SameIdentity(principal) {
			return LauncherResult{}, ErrCommandMismatch
		}
		return s.launcherResult(ctx, reads, g)
	})
}

func (s *Service) launcherResult(ctx context.Context, reads *historyReadSet, g *launcherGroup) (LauncherResult, error) {
	b := g.bound
	result := LauncherResult{RequestID: b.RequestID, BindingSequence: g.first + 1, State: "bound", TurnID: b.TurnID}
	m, err := s.findCommand(ctx, reads, b.RequestID, 0, s.p.through)
	if err != nil {
		return result, err
	}
	if m.found {
		if err := s.guardLauncherMatch(ctx, reads, m, s.p.through); err != nil {
			return result, err
		}
		switch {
		case m.loop != nil && b.Operation == "message.send":
			result.State, result.Outcome = "resolved", "applied"
			result.ReceiptSequence, result.EffectSequence = m.loop.first+2, uint64(m.loop.receipt.EffectSequence)
		case m.promotion != nil && b.Operation == "promotion.request":
			result.State, result.Outcome = "resolved", "accepted"
			result.ReceiptSequence, result.EffectSequence = m.promotion.first+3, uint64(m.promotion.receipt.EffectSequence)
		case m.continuation != nil && b.Operation == "turn.cancel":
			result.State, result.Outcome = "resolved", "accepted"
			r := m.continuation.result()
			result.ReceiptSequence, result.EffectSequence = r.Sequence, r.EffectSequence
		default:
			return result, ErrCommandMismatch
		}
		return result, nil
	}
	if b.Operation == "promotion.request" {
		return result, nil
	}
	work, found, err := s.loadWork(ctx, reads, b.TurnID, s.p.through)
	if err != nil {
		return result, err
	}
	if b.Operation == "turn.cancel" {
		if found && work.origin != b.Origin {
			return result, ErrDenied
		}
		if found && work.ended {
			result.State, result.Outcome = "resolved", "too_late"
		}
		return result, nil
	}
	admitted, err := s.findCommand(ctx, reads, b.NativeAdmissionID, 0, s.p.through)
	if err != nil {
		return result, err
	}
	if !admitted.found {
		return result, nil
	}
	if admitted.scoped == nil || admitted.scoped.admission == nil || admitted.scoped.admission.WorkID != b.TurnID || admitted.scoped.receipt.Submission.Origin != b.Origin || !found || work.origin != b.Origin {
		return result, ErrIntegrity
	}
	result.State = "admitted_unbound"
	result.ReceiptSequence = admitted.scoped.first + uint64(admitted.scoped.receiptIndex)
	result.EffectSequence = admitted.scoped.first + uint64(admitted.scoped.effectIndex)
	if work.ended {
		result.State, result.Outcome = "resolved", "interrupted"
	}
	return result, nil
}

package agents

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Snapshot captures the enabled head at H, reads the latest endings through H,
// then rechecks current binding and inspection authority without advancing H.
func (v *loopSession) Snapshot(ctx context.Context) (session.Snapshot, error) {
	if err := v.usable(); err != nil {
		return session.Snapshot{}, err
	}
	s := v.service
	if err := s.enter(ctx); err != nil {
		return session.Snapshot{}, err
	}
	defer s.active.Done()
	ids := v.ids
	reads := &historyReadSet{}
	var snapshot session.Snapshot
	var inspect map[uuid.UUID]bool
	s.mu.Lock()
	err := s.prepareHistoryLocked(ctx, reads, &ids, true, func(reads *historyReadSet) error {
		snapshot = session.Snapshot{ThroughSequence: s.p.through, Contexts: []session.SnapshotContext{}}
		inspect = make(map[uuid.UUID]bool)
		current, err := s.bindingLocked(Binding{ids.agent, ids.context}, false)
		if err != nil || current != ids {
			return ErrNotBound
		}
		for binding, setting := range s.loop.settings {
			if binding.AgentID != ids.agent {
				continue
			}
			contextIDs, err := s.bindingLocked(binding, false)
			if err != nil {
				return err
			}
			if contextIDs.session != ids.session {
				continue
			}
			view, err := v.contextStatusLocked(ctx, reads, contextIDs)
			if err == nil {
				// An empty context still needs current authority for LastTurn.
				target := ledger.Resource{Kind: "context", Binding: ledger.Binding(binding), Scope: "context", Slots: []string{}}
				_, err = s.loopGrantLocked(ctx, reads, originOf(contextIDs), "turn.inspect", []ledger.Resource{target}, 0)
			}
			if errors.Is(err, ErrDenied) {
				view.Turns = []session.TurnView{}
				if view.Eligibility == nil {
					eligibility, err := s.filterEligibility(ctx, reads, originOf(contextIDs), eligibilityView(s.p.agents[ids.agent].eligibility, s.p.through))
					if err != nil {
						return err
					}
					view.Eligibility = &eligibility
				}
			} else if err != nil {
				return err
			} else {
				inspect[binding.ContextID] = true
				view.Turns = slices.DeleteFunc(view.Turns, func(turn session.TurnView) bool { return turn.Result != nil })
			}
			slices.SortFunc(view.Turns, func(a, b session.TurnView) int {
				if n := cmp.Compare(a.BoundSequence, b.BoundSequence); n != 0 {
					return n
				}
				return bytes.Compare(a.TurnID[:], b.TurnID[:])
			})
			row := session.SnapshotContext{AgentID: ids.agent, ExecutionSessionID: ids.session, ContextID: binding.ContextID, Title: setting.DisplayTitle, View: view, Validations: []session.ValidationView{}}
			if err := s.validationAuthorizeLocked(contextIDs, uuid.UUID{}); err != nil {
				return err
			}
			var requests []*validationRequestState
			var latest *validationRequestState
			for _, request := range s.p.validation.requests {
				origin := request.request.Origin
				if origin.AgentID != ids.agent || origin.ExecutionSessionID != ids.session || origin.ContextID != binding.ContextID {
					continue
				}
				if request.ending == nil {
					requests = append(requests, request)
				} else if latest == nil || request.sequence > latest.sequence {
					latest = request
				}
			}
			if latest != nil {
				requests = append(requests, latest)
			}
			slices.SortFunc(requests, func(a, b *validationRequestState) int { return cmp.Compare(a.sequence, b.sequence) })
			for _, request := range requests {
				row.Validations = append(row.Validations, s.validationViewLocked(contextIDs, request))
			}
			snapshot.Contexts = append(snapshot.Contexts, row)
		}
		slices.SortFunc(snapshot.Contexts, func(a, b session.SnapshotContext) int { return bytes.Compare(a.ContextID[:], b.ContextID[:]) })
		return nil
	})
	s.mu.Unlock()
	if err != nil {
		return session.Snapshot{}, err
	}

	rows := make(map[uuid.UUID]int, len(snapshot.Contexts))
	for i, row := range snapshot.Contexts {
		if inspect[row.ContextID] {
			rows[row.ContextID] = i
		}
	}
	_, err = s.readRange(ctx, 0, snapshot.ThroughSequence, s.history.checkpoint(0), func(commit ledger.Commit) error {
		for _, record := range commit.Records {
			if record.Type != ledger.TypeRuntimeTurnResult || record.AgentID != ids.agent || record.ExecutionSessionID != ids.session {
				continue
			}
			i, found := rows[record.ContextID]
			if !found {
				continue
			}
			result, err := ledger.DecodeRuntimeTurnResult(record.Payload)
			if err != nil {
				return err
			}
			row := &snapshot.Contexts[i]
			row.LastTurn = &session.SnapshotTurn{Sequence: record.Seq, TurnID: record.TurnID, Result: result}
			// A committed result can precede the owner's terminal transition.
			row.View.Turns = slices.DeleteFunc(row.View.Turns, func(turn session.TurnView) bool { return turn.TurnID == record.TurnID })
		}
		return nil
	})
	if err != nil {
		return session.Snapshot{}, err
	}

	var filtered []session.SnapshotContext
	s.mu.Lock()
	err = s.prepareHistoryLocked(ctx, reads, &ids, true, func(reads *historyReadSet) error {
		filtered = make([]session.SnapshotContext, 0, len(snapshot.Contexts))
		current, err := s.bindingLocked(Binding{ids.agent, ids.context}, false)
		if err != nil || current != ids {
			return ErrNotBound
		}
		for _, row := range snapshot.Contexts {
			binding := Binding{row.AgentID, row.ContextID}
			if _, enabled := s.loop.settings[binding]; !enabled {
				continue
			}
			contextIDs, err := s.bindingLocked(binding, false)
			if err != nil || contextIDs.session != ids.session {
				continue
			}
			target := ledger.Resource{Kind: "context", Binding: ledger.Binding(binding), Scope: "context", Slots: []string{}}
			if _, err := s.loopGrantLocked(ctx, reads, originOf(contextIDs), "turn.inspect", []ledger.Resource{target}, 0); errors.Is(err, ErrDenied) {
				row.View.Turns = []session.TurnView{}
				row.LastTurn = nil
			} else if err != nil {
				return err
			}
			filtered = append(filtered, row)
		}
		return nil
	})
	s.mu.Unlock()
	if err != nil {
		return session.Snapshot{}, err
	}
	snapshot.Contexts = filtered
	return snapshot, nil
}

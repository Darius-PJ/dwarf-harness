package agents

import (
	"context"
	"errors"
	"maps"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type promotionAdmission struct {
	origin      ledger.Origin
	workspaceID uuid.UUID
}

type promotionStep struct {
	running, again bool
	requestID      uuid.UUID
	phase, reason  string
}

// Fields other than the immutable channels are protected by Service.mu.
// The workspace notifier only sends to wake, never acquiring that mutex.
type promotionRuntime struct {
	wake            chan struct{}
	stop, done      chan struct{}
	ready, stopping bool
	admissions      map[uuid.UUID]promotionAdmission
	workspaces      map[uuid.UUID]*promotionStep
	recovery        map[uuid.UUID]string
	workers         sync.WaitGroup
}

func newPromotionRuntime() *promotionRuntime {
	return &promotionRuntime{wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), admissions: map[uuid.UUID]promotionAdmission{}, workspaces: map[uuid.UUID]*promotionStep{}, recovery: map[uuid.UUID]string{}}
}

func (s *Service) signalPromotions() {
	if s == nil || s.promotion == nil {
		return
	}
	select {
	case s.promotion.wake <- struct{}{}:
	default:
	}
}

// StartPromotions opens dispatch after the validation and workspace recovery
// passes. Quarantined validation roots fence admission without failing startup;
// pending causes keep their workspace closed for this incarnation. This entrance
// performs no recovery.
func (s *Service) StartPromotions(ctx context.Context, pending map[uuid.UUID]string) error {
	if err := s.enter(ctx); err != nil {
		return err
	}
	defer s.active.Done()
	s.mu.Lock()
	defer s.mu.Unlock()
	runtime := s.validation
	if runtime == nil || runtime.stopping || s.promotion.ready || s.promotion.stopping {
		return ErrInvalid
	}
	if !runtime.reconciled && runtime.recoveryPending == 0 {
		return ErrInvalid
	}
	if err := s.refreshLocked(ctx, &historyReadSet{}, s.store.Durable()); err != nil {
		return err
	}
	s.promotion.recovery = maps.Clone(pending)
	s.promotion.ready = true
	go s.runPromotions()
	s.signalPromotions()
	return nil
}

func (s *Service) runPromotions() {
	r := s.promotion
	defer close(r.done)
	for {
		select {
		case <-r.stop:
			r.workers.Wait()
			return
		case <-r.wake:
			s.mu.Lock()
			if r.stopping {
				s.mu.Unlock()
				continue
			}
			if err := s.refreshLocked(context.Background(), &historyReadSet{}, s.store.Durable()); err != nil {
				for _, step := range r.workspaces {
					step.phase, step.reason = "recovery_pending", "evidence_unavailable"
				}
				s.mu.Unlock()
				continue
			}
			for _, request := range s.p.promotions {
				if request.receipt != nil && request.endedSequence == 0 {
					id := request.admission.WorkspaceID
					if r.workspaces[id] == nil {
						r.workspaces[id] = &promotionStep{}
					}
				}
			}
			for id, step := range r.workspaces {
				if r.recovery[id] != "" {
					continue
				}
				if step.running {
					step.again = true
					continue
				}
				step.running = true
				r.workers.Add(1)
				go s.runPromotionStep(id, step)
			}
			s.mu.Unlock()
		}
	}
}

func (s *Service) runPromotionStep(workspaceID uuid.UUID, step *promotionStep) {
	defer s.promotion.workers.Done()
	for {
		progress, requestID, phase, reason := s.promotionStep(workspaceID)
		s.mu.Lock()
		changed := step.requestID != requestID || step.phase != phase || step.reason != reason
		step.requestID, step.phase, step.reason = requestID, phase, reason
		if changed && s.loop != nil {
			s.loop.mu.Lock()
			s.loop.changedLocked()
			s.loop.mu.Unlock()
		}
		again := (progress || step.again) && !s.promotion.stopping
		step.again = false
		if !again {
			step.running = false
		}
		s.mu.Unlock()
		if !again {
			return
		}
	}
}

func (s *Service) promotionStep(workspaceID uuid.UUID) (bool, uuid.UUID, string, string) {
	ctx := context.Background()
	var leader promotionRequestState
	var linked *validationRequestState
	var runtime *validationRuntime
	waiting, stranded := false, false
	_, err := queryHistory(ctx, s, nil, func(*historyReadSet) (struct{}, error) {
		if s.promotion.stopping {
			return struct{}{}, ErrClosed
		}
		runtime = s.validation
		for _, request := range s.p.promotions {
			if request.receipt != nil && request.endedSequence == 0 && request.admission.WorkspaceID == workspaceID && (leader.sequence == 0 || request.sequence < leader.sequence) {
				leader = request
			}
		}
		for id, run := range s.p.validation.requests {
			if run.request.Trigger.Kind != "promotion" || run.request.Subject.WorkspaceID != workspaceID {
				continue
			}
			live := runtime.live[id]
			if run.ending != nil && live == nil {
				continue
			}
			waiting = true
			if live == nil {
				_, queued := runtime.pending[id]
				stranded = stranded || !queued
			} else {
				select {
				case <-live.done:
					stranded = true
				default:
				}
			}
		}
		if run := s.p.validation.requests[leader.validationID]; run != nil {
			linked = run.clone()
		}
		return struct{}{}, nil
	})
	id := leader.admission.RequestID
	if err != nil || id == (uuid.UUID{}) {
		return false, id, "", ""
	}
	if waiting {
		if stranded {
			return false, id, "recovery_pending", "closure_unconfirmed"
		}
		return false, id, "validating", ""
	}
	if leader.generation.GenerationID == (uuid.UUID{}) {
		prepared, err := runtime.workspace.PreparePromotion(ctx, workspaceID)
		if err != nil {
			return false, id, "preparing", promotionReason(err)
		}
		return prepared.State.RequestID != (uuid.UUID{}), id, "preparing", ""
	}
	if leader.generation.DerivedTree == leader.generation.PredecessorTree {
		ids := submissionIDs{leader.origin.AgentID, leader.origin.SessionID, leader.origin.ContextID}
		if reason := s.ValidationStartupReason(); reason != "" {
			return false, id, "ready", reason
		}
		_, err := s.validationConfiguration(ctx, ids, workspace.ValidationSelector{WorkspaceID: workspaceID}, ledger.ValidationTrigger{Kind: "promotion"}, uuid.UUID{}, runtime, nil, workspace.ValidationSubject{})
		if err != nil {
			return false, id, "ready", promotionReason(err)
		}
		state, err := runtime.workspace.CompletePromotion(ctx, id, leader.generation.GenerationID, uuid.UUID{}, 0)
		return promotionCompletion(id, state, err)
	}
	if linked == nil {
		ids := submissionIDs{leader.origin.AgentID, leader.origin.SessionID, leader.origin.ContextID}
		_, err := s.requestValidation(ctx, ids, uuid.NewV7(), session.ValidationRequest{WorkspaceID: workspaceID, Subject: session.ValidationSubject{Kind: "generation", RequestID: id, GenerationID: leader.generation.GenerationID}}, ledger.ValidationTrigger{Kind: "promotion", SourceSequence: int64(leader.sequence), SourceRecordHash: leader.hash}, uuid.UUID{})
		if err != nil {
			return false, id, "ready", promotionReason(err)
		}
		return true, id, "validating", ""
	}
	if linked.ending == nil {
		return false, id, "validating", ""
	}
	passing := linked.ending.Outcome == "finished" && len(linked.ending.NotLaunchedCheckIDs) == 0
	for _, attempt := range linked.attempts {
		passing = passing && attempt.finished != nil && attempt.finished.Outcome == "passed"
	}
	if !passing && linked.visibility == "sealed" {
		ids := submissionIDs{leader.origin.AgentID, leader.origin.SessionID, leader.origin.ContextID}
		// An unavailable origin cannot retain the train indefinitely. One
		// disclosure attempt precedes completion, regardless of its result.
		_ = s.validationRefreshVisibility(ctx, ids, linked.request.ValidationID)
	}
	state, err := runtime.workspace.CompletePromotion(ctx, id, leader.generation.GenerationID, linked.request.ValidationID, linked.sequence)
	return promotionCompletion(id, state, err)
}

func promotionCompletion(id uuid.UUID, state workspace.RequestState, err error) (bool, uuid.UUID, string, string) {
	if err == nil {
		return state.State != workspace.RequestPending && state.State != workspace.RequestFinalizing, id, "terminal", state.Reason
	}
	reason := promotionReason(err)
	phase := "ready"
	if reason == "requirements_changed" {
		phase = "requirements_refresh_required"
	} else if reason == "finalization_pending" || reason == "proof_unavailable" || reason == "writer_unfenced" {
		phase = "recovery_pending"
	}
	return false, id, phase, reason
}

func promotionReason(err error) string {
	var validation *ValidationRefusal
	var unavailable *workspace.UnavailableError
	var busy *workspace.BusyError
	var refusal *workspace.RefusalError
	var admissionBusy *BusyError
	switch {
	case errors.As(err, &validation):
		return validation.Reason
	case errors.As(err, &unavailable):
		return unavailable.Reason
	case errors.As(err, &busy):
		return busy.Reason
	case errors.As(err, &refusal):
		return refusal.Reason
	case errors.As(err, &admissionBusy):
		return admissionBusy.Reason
	default:
		return "integration_unavailable"
	}
}

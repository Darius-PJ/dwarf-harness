package agents

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func promotionRefuse(class, reason string) error {
	return &ValidationRefusal{Operation: "promotion.request", Class: class, Reason: reason}
}

// Public admission errors retain tokens, not capture paths or Git diagnostics.
func promotionAdmissionError(err error) error {
	if err == nil {
		return nil
	}
	var validation *ValidationRefusal
	var unavailable *workspace.UnavailableError
	var busy *workspace.BusyError
	var refusal *workspace.RefusalError
	var head *workspace.HeadError
	switch {
	case errors.As(err, &validation):
		return promotionRefuse(validation.Class, validation.Reason)
	case errors.As(err, &unavailable):
		return promotionRefuse("unavailable", unavailable.Reason)
	case errors.As(err, &busy):
		return promotionRefuse("busy", busy.Reason)
	case errors.As(err, &refusal):
		return promotionRefuse("invalid", refusal.Reason)
	case errors.As(err, &head):
		return &workspace.HeadError{Head: head.Head, RestartRequired: head.RestartRequired}
	case errors.Is(err, ErrCommandMismatch), errors.Is(err, workspace.ErrRequestMismatch):
		return ErrCommandMismatch
	case errors.Is(err, ErrRevision):
		return ErrRevision
	case errors.Is(err, ErrDenied), errors.Is(err, workspace.ErrNotBound):
		return ErrDenied
	case errors.Is(err, ErrNotBound):
		return ErrNotBound
	case errors.Is(err, ErrInvalid), errors.Is(err, workspace.ErrInvalid):
		return ErrInvalid
	default:
		return promotionRefuse("unavailable", "integration_unavailable")
	}
}

func (s *Service) promotionReadyLocked(workspaceID uuid.UUID) error {
	r := s.validation
	if r == nil || r.capacity == nil || r.stopping || s.promotion.stopping {
		return promotionRefuse("unavailable", "validation_disabled")
	}
	if r.recoveryPending != 0 {
		return promotionRefuse("unavailable", "process_recovery_pending")
	}
	if r.engine == nil {
		return promotionRefuse("unavailable", "unsupported_platform")
	}
	if !r.reconciled || !s.promotion.ready {
		return promotionRefuse("unavailable", "promotion_recovery_pending")
	}
	if reason := s.promotion.recovery[workspaceID]; reason != "" {
		return promotionRefuse("unavailable", reason)
	}
	return nil
}

func (s *Service) requestPromotion(ctx context.Context, ids submissionIDs, command session.Command, args session.PromotionRequest) (session.PromotionResult, error) {
	var zero session.PromotionResult
	sub := ledger.PromotionSubmission{Schema: ledger.PromotionSubmissionSchema, Actor: "owner", Origin: originOf(ids), Operation: "promotion.request", Arguments: ledger.LauncherPromotionRequest{WorkspaceID: args.WorkspaceID, Head: args.Head, RestartFrom: args.RestartFrom}}
	if command.Expected != nil {
		expected := ledger.LauncherTarget(*command.Expected)
		sub.Expected = &expected
	}
	raw, err := sub.Encode()
	if err != nil {
		return zero, ErrInvalid
	}
	if err := s.enter(ctx); err != nil {
		return zero, err
	}
	defer s.active.Done()
	release, err := s.acquireScope(ctx, keyFor(ids, "context"))
	if err != nil {
		return zero, err
	}
	defer release()
	s.mu.Lock()
	var prior *promotionGroup
	err = s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			return err
		}
		match, err := s.findCommand(ctx, reads, command.CommandID, 0, s.p.through)
		if err != nil || !match.found {
			return err
		}
		if match.promotion == nil {
			return ErrCommandMismatch
		}
		old, err := match.promotion.receipt.Submission.Encode()
		if err != nil || !bytes.Equal(old, raw) {
			return ErrCommandMismatch
		}
		prior = match.promotion
		return nil
	})
	runtime := s.validation
	if err == nil && prior == nil {
		err = s.promotionReadyLocked(args.WorkspaceID)
	}
	s.mu.Unlock()
	if err != nil {
		return zero, promotionAdmissionError(err)
	}
	if prior != nil {
		return s.promotionResult(ctx, ids, command.CommandID, "admitted")
	}
	_, err = s.validationConfiguration(ctx, ids, workspace.ValidationSelector{WorkspaceID: args.WorkspaceID}, ledger.ValidationTrigger{Kind: "promotion"}, uuid.UUID{}, runtime, nil, workspace.ValidationSubject{})
	if err != nil {
		return zero, promotionRefuse("unavailable", promotionReason(err))
	}
	s.mu.Lock()
	err = s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(*historyReadSet) error {
		if err := s.promotionReadyLocked(args.WorkspaceID); err != nil {
			return err
		}
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			return err
		}
		if _, found := s.promotion.admissions[command.CommandID]; found {
			return promotionRefuse("busy", "request_in_flight")
		}
		return s.validationCapacityLocked(ids, args.WorkspaceID, runtime.capacity.PerJob)
	})
	if err == nil {
		s.promotion.admissions[command.CommandID] = promotionAdmission{origin: sub.Origin, workspaceID: args.WorkspaceID}
	}
	s.mu.Unlock()
	if err != nil {
		return zero, promotionAdmissionError(err)
	}
	authorization := &workspace.PromotionAuthorization{Submission: sub, Preflight: func(ctx context.Context) (uint64, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		err := s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
			if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
				return err
			}
			if err := s.promotionReadyLocked(args.WorkspaceID); err != nil {
				return err
			}
			match, err := s.findCommand(ctx, reads, command.CommandID, 0, s.p.through)
			if err != nil {
				return err
			}
			if match.found {
				return ErrCommandMismatch
			}
			group := &promotionGroup{receipt: ledger.PromotionReceipt{Submission: sub}}
			if err := s.guardLauncherMatch(ctx, reads, commandMatch{command: ledger.Command{CommandID: command.CommandID}, promotion: group}, s.p.through); err != nil {
				return err
			}
			if args.RequireIdle {
				if err := s.landingActivityLocked(sub.Origin).refusal(); err != nil {
					return err
				}
			}
			if sub.Expected != nil {
				return s.checkLauncherContext(sub.Origin, *sub.Expected)
			}
			return nil
		})
		return s.p.through, err
	}}
	_, err = runtime.workspace.RequestPromotion(ctx, workspace.Request{RequestID: command.CommandID, Actor: ledger.ActorOwner, ContextID: ids.context, WorkspaceID: args.WorkspaceID, Head: args.Head, RestartFrom: args.RestartFrom, Native: authorization})
	s.mu.Lock()
	if err != nil && !errors.Is(err, appender.ErrUncertain) && !errors.Is(err, appender.ErrPoisoned) {
		delete(s.promotion.admissions, command.CommandID)
		s.dispatchValidationsLocked()
	}
	s.mu.Unlock()
	if err != nil {
		var head *workspace.HeadError
		if args.RequireIdle && (errors.As(err, &head) || errors.Is(err, workspace.ErrNoScratch) || errors.Is(err, workspace.ErrMergeBackPending)) {
			return zero, promotionRefuse("invalid", "land_changed")
		}
		return zero, promotionAdmissionError(err)
	}
	result, err := s.promotionResult(ctx, ids, command.CommandID, "admitted")
	s.signalPromotions()
	return result, err
}

func (s *Service) promotionResult(ctx context.Context, ids submissionIDs, id uuid.UUID, outcome string) (session.PromotionResult, error) {
	views, err := s.promotionStatus(ctx, ids, id)
	if err != nil {
		return session.PromotionResult{}, err
	}
	return queryHistory(ctx, s, &ids, func(*historyReadSet) (session.PromotionResult, error) {
		p := s.p.promotions[id]
		return session.PromotionResult{RequestID: id, Outcome: outcome, ReceiptSequence: p.receiptSequence, EffectSequence: p.sequence, View: views[0]}, nil
	})
}

func (s *Service) promotionStatus(ctx context.Context, ids submissionIDs, id uuid.UUID) ([]session.PromotionView, error) {
	var ws *workspace.Service
	requests, err := queryHistory(ctx, s, &ids, func(*historyReadSet) ([]uuid.UUID, error) {
		if s.loop == nil {
			return nil, ErrUnavailable
		}
		ws = s.loop.workspace
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			return nil, err
		}
		if id != (uuid.UUID{}) {
			p := s.p.promotions[id]
			if p.receipt == nil || p.origin != originOf(ids) {
				return nil, ErrDenied
			}
			return []uuid.UUID{id}, nil
		}
		var out []uuid.UUID
		var latest promotionRequestState
		for requestID, p := range s.p.promotions {
			if p.receipt == nil || p.origin != originOf(ids) {
				continue
			}
			if p.endedSequence == 0 {
				out = append(out, requestID)
			} else if p.endedSequence > latest.endedSequence {
				latest = p
			}
		}
		if latest.endedSequence != 0 {
			out = append(out, latest.admission.RequestID)
		}
		slices.SortFunc(out, func(a, b uuid.UUID) int {
			if s.p.promotions[a].sequence < s.p.promotions[b].sequence {
				return -1
			}
			return 1
		})
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	// Record-only workspace snapshots may wait behind finalization; no agents
	// lock spans that wait. Reauthorize after it before constructing the view.
	snapshots := make(map[uuid.UUID]workspace.PromotionSnapshot, len(requests))
	for _, requestID := range requests {
		snapshot, err := ws.PromotionState(requestID)
		if err != nil {
			return nil, err
		}
		snapshots[requestID] = snapshot
	}
	return queryHistory(ctx, s, &ids, func(*historyReadSet) ([]session.PromotionView, error) {
		if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
			return nil, err
		}
		out := make([]session.PromotionView, 0, len(requests))
		for _, requestID := range requests {
			p, snapshot := s.p.promotions[requestID], snapshots[requestID]
			view := session.PromotionView{RequestID: requestID, State: p.state, Phase: "captured", Visibility: "sealed", ThroughSequence: s.p.through}
			switch {
			case p.endedSequence != 0:
				view.Phase = "terminal"
			case snapshot.RecoveryPending:
				view.Phase = "recovery_pending"
			case p.intent || snapshot.IntentPending:
				view.Phase = "finalizing"
			case p.validationID != (uuid.UUID{}):
				view.Phase = "validating"
			case snapshot.GenerationID != (uuid.UUID{}):
				view.Phase = "ready"
			}
			if step := s.promotion.workspaces[p.admission.WorkspaceID]; step != nil && step.requestID == requestID && p.endedSequence == 0 && !p.intent && step.phase != "" {
				view.Phase, view.Reason = step.phase, step.reason
			}
			if reason := s.promotion.recovery[p.admission.WorkspaceID]; reason != "" && p.endedSequence == 0 {
				view.Phase, view.Reason = "recovery_pending", reason
			}
			run := s.p.validation.requests[p.validationID]
			if run == nil {
				view.WorkspaceID, view.FailedRequestID = p.admission.WorkspaceID, p.failedRequestID
				if p.reason != "" {
					view.Reason = p.reason
				}
			} else {
				view.CheckStopping = run.ending == nil && p.endedSequence != 0
				if run.visibility == "audit_only_obsolete" {
					view.Visibility = "obsolete"
				}
				if validationVisibleTo(ids, run) {
					view.Visibility, view.WorkspaceID, view.ValidationID, view.FailedRequestID = "released", p.admission.WorkspaceID, p.validationID, p.failedRequestID
					view.Checks = s.validationViewLocked(ids, run).Checks
					if p.reason != "" {
						view.Reason = p.reason
					}
				} else {
					view.Reason = ""
				}
			}
			out = append(out, view)
		}
		return out, nil
	})
}

func (s *Service) cancelPromotion(ctx context.Context, ids submissionIDs, id uuid.UUID) (session.PromotionResult, error) {
	var zero session.PromotionResult
	if err := s.enter(ctx); err != nil {
		return zero, err
	}
	defer s.active.Done()
	release, err := s.acquireScope(ctx, keyFor(ids, "context"))
	if err != nil {
		return zero, err
	}
	defer release()
	_, err = s.promotionStatus(ctx, ids, id)
	if err != nil {
		return zero, err
	}
	result, err := s.loop.workspace.CancelPromotion(ctx, workspace.Cancellation{RequestID: id, Actor: ledger.ActorOwner, ContextID: ids.context})
	if err != nil {
		return zero, err
	}
	if result.Outcome == "cancelled" {
		s.mu.Lock()
		err = s.refreshLocked(ctx, &historyReadSet{}, s.store.Durable())
		if err == nil {
			p := s.p.promotions[id]
			if r := s.p.validation.requests[p.validationID]; r != nil && r.ending == nil {
				if r.state != "stopping" {
					_, err = s.validationTransitionLocked(ctx, p.validationID, "cancel", ledger.ValidationChangeArguments{ValidationID: p.validationID, Reason: "promotion_cancelled"})
				}
				if err == nil && s.validation == nil {
					err = promotionRefuse("unavailable", "promotion_recovery_pending")
				}
				if err == nil {
					if live := s.validation.live[p.validationID]; live != nil {
						live.cancel()
					} else {
						_, err = s.validationTransitionLocked(ctx, p.validationID, "end", validationEndingArguments(s.p.validation, s.p.validation.requests[p.validationID], "cancelled", "promotion_cancelled"))
						if err == nil {
							delete(s.validation.pending, p.validationID)
						}
					}
				}
			}
		}
		s.mu.Unlock()
		s.signalPromotions()
	}
	if err != nil {
		return zero, err
	}
	return s.promotionResult(ctx, ids, id, result.Outcome)
}

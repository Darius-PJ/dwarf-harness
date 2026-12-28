package agents

import (
	"context"
	"errors"
	"math/big"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func (a *Agent) AdmitPaid(ctx context.Context, request PaidAdmission) (PaidReceipt, *BoundCall, error) {
	if a == nil || a.service == nil {
		return PaidReceipt{}, nil, ErrNotBound
	}
	s := a.service
	if err := s.enter(ctx); err != nil {
		return PaidReceipt{}, nil, err
	}
	defer s.active.Done()
	if !validID(request.CommandID) || request.Prepared == nil || request.Prepared.service != s || request.Prepared.state == nil {
		return PaidReceipt{}, nil, ErrInvalid
	}
	p := request.Prepared.state
	s.mu.Lock()
	if !paidAdmissionMatches(p, a.ids, request) || p.search != nil && p.search.command != request.CommandID {
		s.mu.Unlock()
		return PaidReceipt{}, nil, ErrDenied
	}
	sub := ledger.PaidSubmission{Schema: 4, Actor: "agent", Origin: p.origin, Operation: "paid.admit", GrantID: request.GrantID, Arguments: paidAdmitArguments(p.admission)}
	digest, err := paidDigest(sub)
	s.mu.Unlock()
	if err != nil {
		return PaidReceipt{}, nil, err
	}
	reads := &historyReadSet{}
	authority := func(reads *historyReadSet) error {
		if p.closed && !p.consumed {
			return ErrClosed
		}
		if !s.p.registeredOrigin(originOf(a.ids)) {
			return ErrDenied
		}
		_, err := s.livePaidAuthority(ctx, reads, p)
		return err
	}
	match, err := s.lookupPaid(ctx, reads, &a.ids, request.CommandID, authority)
	if err == nil && match.found {
		r, e := s.matchPaid(match, sub, digest)
		var bound *BoundCall
		if e == nil {
			bound = &BoundCall{service: s, admission: *match.paid.reserved}
			if !p.consumed {
				s.releasePaidPreparation(p)
			}
		}
		s.mu.Unlock()
		return r, bound, e
	}
	if err == nil && p.consumed {
		err = ErrNoEffect
	}
	if err == nil && p.inUse {
		err = &BusyError{Reason: "paid_preparing"}
	}
	var admission ledger.RuntimePaidReserved
	if err == nil {
		err = s.prepareHistoryLocked(ctx, reads, &a.ids, true, func(reads *historyReadSet) error {
			if err := authority(reads); err != nil {
				return err
			}
			var err error
			match, err = s.findCommand(ctx, reads, request.CommandID, 0, s.p.through)
			if err != nil || match.found {
				return err
			}
			if p.inUse {
				return &BusyError{Reason: "paid_preparing"}
			}
			candidate := *p
			err = s.admissionGuardsLocked(ctx, reads, &candidate)
			admission = candidate.admission
			return err
		})
	}
	if err == nil && match.found {
		r, e := s.matchPaid(match, sub, digest)
		var bound *BoundCall
		if e == nil {
			bound = &BoundCall{service: s, admission: *match.paid.reserved}
			if !p.consumed {
				s.releasePaidPreparation(p)
			}
		}
		s.mu.Unlock()
		return r, bound, e
	}
	if err != nil {
		s.serviceMoneyRefusalLocked(ctx, err, p.origin, request.ParentTurnID, p.admission, request.CommandID, sub)
		s.mu.Unlock()
		return PaidReceipt{}, nil, err
	}
	p.admission = admission
	p.inUse = true
	body := p.body
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		p.inUse = false
		if p.closeRequested {
			s.releasePaidPreparation(p)
		}
		s.mu.Unlock()
	}()

	// Publish immutable input bytes outside mu. A refusal can leave an
	// unreferenced content-addressed object, never a ledger hold or receipt.
	release, err := s.acquireScope(ctx, keyFor(a.ids, "context"))
	if err != nil {
		return PaidReceipt{}, nil, err
	}
	defer release()
	scope, err := s.scopePath(a.ids, "context")
	if err == nil && s.deps.beforePublish != nil {
		err = s.deps.beforePublish(bindingOf(p.origin), "paid_input")
	}
	if err == nil {
		var hash ledger.Digest
		hash, err = scope.publishObject(body)
		if err == nil && hash != p.admission.InputObject.SHA256 {
			err = ErrIntegrity
		}
	}
	if err == nil && s.deps.afterPublish != nil {
		s.deps.afterPublish(bindingOf(p.origin), "paid_input")
	}
	if err != nil {
		return PaidReceipt{}, nil, err
	}

	match, err = s.lookupPaid(ctx, reads, &a.ids, request.CommandID, authority)
	defer s.mu.Unlock()
	// The admission carries its clock sample, which another writer's later
	// commit time would raise the review floor above. A refusal at a moved tail
	// re-enters at the refresh and samples again; nothing was written.
	for attempt := 1; ; attempt++ {
		if attempt > 1 {
			match, err = s.relookupPaidLocked(ctx, reads, &a.ids, request.CommandID, authority)
		}
		if err == nil && match.found {
			r, e := s.matchPaid(match, sub, digest)
			if e != nil {
				return PaidReceipt{}, nil, e
			}
			if !p.consumed {
				s.releasePaidPreparation(p)
			}
			return r, &BoundCall{service: s, admission: *match.paid.reserved}, nil
		}
		var drafts []ledger.Draft
		var group *paidGroup
		if err == nil {
			err = s.prepareHistoryLocked(ctx, reads, &a.ids, true, func(reads *historyReadSet) error {
				drafts, group = nil, nil
				if err := authority(reads); err != nil {
					return err
				}
				var err error
				match, err = s.findCommand(ctx, reads, request.CommandID, 0, s.p.through)
				if err != nil || match.found {
					return err
				}
				if p.closeRequested {
					return ErrClosed
				}
				candidate := *p
				if err := s.admissionGuardsLocked(ctx, reads, &candidate); err != nil {
					return err
				}
				admission = candidate.admission
				drafts, err = paidDrafts(request.CommandID, sub, admission, ledger.TypeRuntimePaidReserved, "reserved", 1, request.AttemptID, request.ParentTurnID, nil)
				if err == nil {
					drafts, group, err = s.preflightPaidLocked(ctx, reads, drafts)
				}
				return err
			})
		}
		if err == nil && match.found {
			r, e := s.matchPaid(match, sub, digest)
			if e != nil {
				return PaidReceipt{}, nil, e
			}
			if !p.consumed {
				s.releasePaidPreparation(p)
			}
			return r, &BoundCall{service: s, admission: *match.paid.reserved}, nil
		}
		var receipt PaidReceipt
		if err == nil {
			p.admission = admission
			receipt, err = s.submitPaidGroupLocked(ctx, drafts, group, true)
		}
		if errors.Is(err, ledgerstore.ErrTailMoved) {
			if attempt == tailAttempts {
				return PaidReceipt{}, nil, &BusyError{Reason: "ledger_tail"}
			}
			continue
		}
		if err != nil {
			s.serviceMoneyRefusalLocked(ctx, err, p.origin, request.ParentTurnID, p.admission, request.CommandID, sub)
			return PaidReceipt{}, nil, err
		}
		s.completePaidAdmissionLocked(p, request.AttemptID)
		s.serviceAdmissionClearLocked(ctx, p.origin, p.admission, receipt.EffectSequence)
		return receipt, &BoundCall{service: s, admission: p.admission}, nil
	}
}

func (s *Service) completePaidAdmissionLocked(p *preparedPaid, attempt uuid.UUID) {
	p.consumed = true
	delete(s.paid.prepared, p)
	s.paid.calls[attempt] = p
}

func (s *Service) admissionGuardsLocked(ctx context.Context, reads *historyReadSet, p *preparedPaid) error {
	if p.closed {
		return ErrClosed
	}
	if p.consumed {
		return ErrNoEffect
	}
	if _, err := s.livePaidAuthority(ctx, reads, p); err != nil {
		return err
	}
	sample, err := s.samplePaidLocked()
	if err != nil {
		return err
	}
	profile := providerProfile(s.p.paidRoutes[p.admission.RouteID].Profile)
	if err = profile.Current(sample); err != nil {
		return err
	}
	if err = s.paidDestination(profile); err != nil {
		return err
	}
	if run := s.p.taskLists[p.origin.AgentID]; run.turns[p.admission.ParentTurnID] && run.remaining().Cmp(big.NewInt(p.admission.Quote.MaximumMicros)) < 0 {
		return &TaskListRefusal{Code: "limit_used", Reason: "money_limit"}
	}
	if len(p.admission.Scopes) > s.paid.limits.MaxPaidScopes {
		return ErrTooLarge
	}
	unresolved := 0
	for _, a := range s.p.paidAttempts {
		if a.held {
			unresolved++
		}
	}
	if unresolved >= s.paid.limits.MaxUnresolvedPaid {
		return &BusyError{Reason: "paid_unresolved"}
	}
	if err = s.p.book.checkPreparation(p.reservation.scopes, p.reservation.budget, false); err != nil {
		return err
	}
	p.admission.AuthorityVersion = s.p.authority
	p.admission.AdmissionUTCNS = sample
	p.admission.AdmissionPeriod = paidPeriod(s.p.book.paidPeriodKind, sample)
	_, _, err = s.paidCurrent(ctx, reads, p.authorityAttempt(), sample, s.p.through, p.admission.Quote.MaximumMicros)
	return err
}

package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
)

// DispatchPaid grants a send only to this invocation's freshly committed intent.
// Receipt lookup, recovery and BoundCall never reconstruct that permission.
func (s *Service) DispatchPaid(ctx context.Context, request PaidDispatch) (PaidDispatchOutcome, error) {
	return s.dispatchPaid(ctx, request, nil, false)
}

// DispatchPaidStreaming shares the one-shot dispatch and settlement path. The
// observer runs inside the pinned credential borrow, after literal protection.
// Only this entrance, the bound turn loop's, also persists the provider's
// replay object at capture; DispatchPaid's observations stay unchanged.
func (s *Service) DispatchPaidStreaming(ctx context.Context, request PaidDispatch, observe TextObserver) (PaidDispatchOutcome, error) {
	return s.dispatchPaid(ctx, request, observe, true)
}

func (s *Service) dispatchPaid(ctx context.Context, request PaidDispatch, observe TextObserver, retainReplay bool) (PaidDispatchOutcome, error) {
	var out PaidDispatchOutcome
	if s == nil {
		return out, ErrNotBound
	}
	if !validID(request.CommandID) || !validID(request.AttemptID) || request.ExpectedVersion <= 0 {
		return out, ErrInvalid
	}
	if err := s.enter(ctx); err != nil {
		return out, err
	}
	defer s.active.Done()
	var a paidAttempt
	reads := &historyReadSet{}
	authority := func(reads *historyReadSet) error {
		var found bool
		var err error
		a, found, err = s.loadPaid(ctx, reads, request.AttemptID, s.p.through, ledger.Digest{})
		if err != nil {
			return err
		}
		if !found {
			return ErrDenied
		}
		_, _, err = s.paidAuthority(ctx, reads, a, s.p.through)
		return err
	}
	match, err := s.lookupPaid(ctx, reads, nil, request.CommandID, authority)
	sub := ledger.PaidSubmission{Schema: 4, Actor: "core", Origin: a.origin, Operation: "paid.dispatch", GrantID: a.admission.GrantID, Arguments: ledger.PaidAttemptArguments{AttemptID: request.AttemptID, ExpectedVersion: request.ExpectedVersion}}
	if err == nil && match.found {
		digest, e := paidDigest(sub)
		if e == nil {
			out.IntentReceipt, e = s.matchPaid(match, sub, digest)
		}
		if e == nil && a.result != nil {
			view, viewErr := s.paidView(a)
			out.Result, e = &view, viewErr
		}
		s.mu.Unlock()
		return out, e
	}
	var p *preparedPaid
	if err == nil {
		ids := submissionIDs{a.origin.AgentID, a.origin.SessionID, a.origin.ContextID}
		err = s.prepareHistoryLocked(ctx, reads, &ids, true, func(reads *historyReadSet) error {
			if err := authority(reads); err != nil {
				return err
			}
			var err error
			match, err = s.findCommand(ctx, reads, request.CommandID, 0, s.p.through)
			if err != nil || match.found {
				return err
			}
			if a.intent != nil || a.ended {
				return ErrPaidSent
			}
			if a.version != request.ExpectedVersion {
				return ErrRevision
			}
			if s.paid == nil {
				return ErrUnavailable
			}
			reserved, ownsToken := 0, false
			if s.loop != nil {
				reserved = len(s.loop.paidTokens)
				_, ownsToken = s.loop.paidTokens[request.AttemptID]
			}
			p = s.paid.calls[request.AttemptID]
			if p == nil || p.closed || a.sequence <= s.openedThrough {
				return ErrUnavailable
			}
			if p.inUse || !ownsToken && len(s.paid.exchanges)+reserved >= s.paid.limits.MaxActivePaid {
				return &BusyError{Reason: "paid_active"}
			}
			_, err = s.dispatchGuardsLocked(ctx, reads, a, p)
			return err
		})
	}
	if err == nil && match.found {
		digest, e := paidDigest(sub)
		if e == nil {
			out.IntentReceipt, e = s.matchPaid(match, sub, digest)
		}
		if e == nil && a.result != nil {
			view, viewErr := s.paidView(a)
			out.Result, e = &view, viewErr
		}
		s.mu.Unlock()
		return out, e
	}
	if err != nil {
		s.serviceMoneyRefusalLocked(ctx, err, a.origin, a.admission.ParentTurnID, a.admission, request.CommandID, sub)
		s.mu.Unlock()
		return out, err
	}
	secret := s.paid.secrets[a.admission.Request.Credential.Version]
	if secret == nil {
		s.mu.Unlock()
		return out, ErrUnavailable
	}
	// S1 bounds the entity at 16 MiB and output at 8 MiB. Reserve the entity,
	// retained usage snapshots/output and bounded JSON encoding copies before
	// intent; this is physical occupancy, never a second monetary hold.
	buffer := budgetPreparation{hold: [4]int64{0, 0, 96 << 20, 0}}
	if err := s.p.book.reservePreparation(a.origin, p.reservation.scopes, buffer); err != nil {
		s.mu.Unlock()
		return out, err
	}
	exchangeCtx, cancel := context.WithTimeout(ctx, s.paid.limits.DispatchTimeout)
	if s.loop != nil {
		delete(s.loop.paidTokens, request.AttemptID)
	}
	s.paid.exchanges[request.AttemptID] = cancel
	p.inUse = true
	s.mu.Unlock()
	sent := false
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.paid.exchanges, request.AttemptID)
		s.p.book.releasePreparation(a.origin, p.reservation.scopes, buffer)
		s.loop.notify()
		p.inUse = false
		if sent || p.closeRequested {
			s.releasePaidPreparation(p)
		}
		s.mu.Unlock()
	}()
	if err := s.resumePaidClaim(ctx, a); err != nil {
		return out, err
	}

	// Borrow before the final transition. Revocation removes authorization under
	// mu, then releases the secret outside it, avoiding a lock-order inversion.
	err = secret.WithBytes(func(key []byte) error {
		gate := pinnedTextGate{value: key, observe: observe, services: s}
		if s.serviceEcho(p.body) {
			return ErrInvalid
		}
		defer gate.close()
		var present func(string) error
		if observe != nil {
			present = gate.text
		}
		s.mu.Lock()
		// The intent carries its clock sample, which another writer's later
		// commit time would raise the review floor above. A refusal at a moved
		// tail re-plans from the refresh with a fresh sample, inside this
		// borrow and exchange; nothing was written and nothing was sent.
		var current paidAttempt
		var e error
		for attempt := 1; ; attempt++ {
			var drafts []ledger.Draft
			var group *paidGroup
			ids := submissionIDs{a.origin.AgentID, a.origin.SessionID, a.origin.ContextID}
			e = s.prepareHistoryLocked(exchangeCtx, reads, &ids, true, func(reads *historyReadSet) error {
				drafts, group = nil, nil
				if s.paid == nil {
					return ErrUnavailable
				}
				var found bool
				var err error
				current, found, err = s.loadPaid(exchangeCtx, reads, request.AttemptID, s.p.through, ledger.Digest{})
				if err != nil {
					return err
				}
				if !found || current.version != request.ExpectedVersion {
					return ErrRevision
				}
				sample, err := s.dispatchGuardsLocked(exchangeCtx, reads, current, p)
				if err != nil {
					return err
				}
				if paidContainsSecret(p.body, key) {
					return ErrInvalid
				}
				effect := ledger.RuntimePaidDispatchIntent{AttemptID: request.AttemptID, ExpectedVersion: current.version, Version: current.version + 1, AuthorityVersion: s.p.authority, RequestSHA256: current.admission.Quote.RequestSHA256, QuoteSHA256: current.admission.Quote.QuoteSHA256, Credential: current.admission.Request.Credential, ObservedUTCNS: sample}
				drafts, err = paidDrafts(request.CommandID, sub, effect, ledger.TypeRuntimePaidDispatchIntent, "sent", effect.Version, request.AttemptID, current.admission.ParentTurnID, nil)
				if err == nil {
					drafts, group, err = s.preflightPaidLocked(exchangeCtx, reads, drafts)
				}
				return err
			})
			before := s.p.through
			if e == nil {
				out.IntentReceipt, e = s.submitPaidGroupLocked(exchangeCtx, drafts, group, true)
			}
			if e == nil {
				sent = out.IntentReceipt.EffectSequence > before
			}
			if !errors.Is(e, ledgerstore.ErrTailMoved) {
				break
			}
			if attempt == tailAttempts {
				e = &BusyError{Reason: "ledger_tail"}
				break
			}
		}
		if e != nil {
			s.serviceMoneyRefusalLocked(exchangeCtx, e, a.origin, a.admission.ParentTurnID, a.admission, request.CommandID, sub)
		}
		s.mu.Unlock()
		if e != nil || !sent {
			return e
		}

		// Neither the request nor response.Request crosses this boundary. Errors
		// are classified without formatting them (URL errors can carry headers).
		response, networkErr := s.paid.transport.Do(exchangeCtx, p.envelope, key)
		var evidence providers.ResponseEvidence
		if response != nil {
			switch current.profile.Provider {
			case "anthropic":
				evidence, e = providers.ReadAnthropicResponseStreaming(response, providerProfile(current.profile), p.compiled, present)
			case "openai":
				evidence, e = providers.ReadOpenAIResponseStreaming(response, providerProfile(current.profile), p.compiled, present)
			default:
				e = providers.ErrUnsupported
			}
			_ = response.Body.Close()
			var network net.Error
			if e != nil && (errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) || errors.As(e, &network)) {
				evidence.ErrorClass = providers.ClassifyTransportError(e)
			}
		}
		if networkErr != nil {
			evidence.ErrorClass = providers.ClassifyTransportError(networkErr)
		}
		if !evidence.Stream.Complete && exchangeCtx.Err() != nil {
			evidence.ErrorClass = providers.ClassifyTransportError(exchangeCtx.Err())
		}
		if evidence.Stream.Complete && !evidence.Stream.ContentError && e == nil {
			if gate.finish() != nil {
				evidence.Stream.ContentError = true
			}
		}
		if gate.failed {
			evidence.Stream.ContentError = true
			evidence.Stream.Blocks = nil
			evidence.Stream.Replay = nil
			evidence.ErrorClass = "protocol_error"
			evidence.ErrorBody = []byte(`{"error":{"type":"capture_refused","message":"Provider detail unavailable at the capture boundary."}}`)
		}
		if !retainReplay {
			evidence.Stream.Replay = nil
		}
		// The service provenance token is decided once, from dispatch facts:
		// capture refusal, then transport failure with a live exchange, then a
		// reader failure after the exchange ended, then a response that was read.
		provenance := ""
		var network net.Error
		switch {
		case gate.failed:
		case networkErr != nil || e != nil && errors.As(e, &network):
			if exchangeCtx.Err() == nil {
				provenance = "transport"
			}
		case e != nil && exchangeCtx.Err() != nil:
		case response != nil:
			provenance = "provider_response"
		}
		out.ObservedPaidCall, e = s.publishDispatchObservation(context.Background(), current, evidence, key, provenance)
		return e
	})
	return out, err
}

func (s *Service) dispatchGuardsLocked(ctx context.Context, reads *historyReadSet, a paidAttempt, p *preparedPaid) (int64, error) {
	if a.intent != nil || a.ended || a.version != 1 {
		return 0, ErrPaidSent
	}
	if p.closed || p.closeRequested || !p.consumed || !sameScopedValue(p.admission, a.admission) {
		return 0, ErrInvalid
	}
	if _, err := s.livePaidAuthority(ctx, reads, p); err != nil {
		return 0, err
	}
	if err := s.p.book.checkPreparation(p.reservation.scopes, p.reservation.budget, false); err != nil {
		return 0, err
	}
	profile := providerProfile(a.profile)
	if err := s.paidDestination(profile); err != nil {
		return 0, err
	}
	if err := checkPaidQuote(a.admission, a.profile); err != nil {
		return 0, err
	}
	body := p.envelope.Body()
	if !bytes.Equal(body, p.body) || !sameScopedValue(p.envelope.Descriptor(), paidDescriptor(a.admission.Request)) || ledger.Digest(sha256.Sum256(body)) != a.admission.InputObject.SHA256 || int64(len(body)) != a.admission.InputObject.Bytes || ledger.Digest(providers.RequestSHA256(p.envelope.Descriptor(), body)) != a.admission.Quote.RequestSHA256 || ledger.Digest(p.envelope.SHA256()) != a.admission.Quote.RequestSHA256 {
		return 0, ErrIntegrity
	}
	sample, err := s.samplePaidLocked()
	if err == nil {
		err = profile.Current(sample)
	}
	if err == nil {
		// The existing hold is counted once; extra is deliberately zero.
		_, _, err = s.paidCurrent(ctx, reads, a, sample, s.p.through, 0)
	}
	return sample, err
}

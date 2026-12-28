package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/online"
)

// Only inert text, structured content and an explicit omission marker cross
// the protocol boundary. Resource links are not requests to the host.
func sanitizeOnline(result online.Result) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(result.Response, &fields) != nil {
		return nil, ErrInvalid
	}
	if result.ResponseKind == "rpc_error" {
		return json.Marshal(map[string]json.RawMessage{"code": fields["code"], "message": fields["message"]})
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(fields["content"], &blocks) != nil {
		return nil, ErrInvalid
	}
	type item struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	}
	content := make([]item, 0, len(blocks))
	for _, b := range blocks {
		var kind, text string
		if json.Unmarshal(b["type"], &kind) != nil {
			return nil, ErrInvalid
		}
		if kind == "text" {
			if json.Unmarshal(b["text"], &text) != nil {
				return nil, ErrInvalid
			}
			content = append(content, item{kind, text})
		} else {
			content = append(content, item{Type: "non_text_omitted"})
		}
	}
	return json.Marshal(struct {
		Content     []item          `json:"content"`
		Structured  json.RawMessage `json:"structuredContent,omitempty"`
		RemoteError bool            `json:"isError"`
	}{content, fields["structuredContent"], result.RemoteError})
}
func (s *Service) onlineAnswer(session onlineSession, result online.Result) (ledger.OnlineEndArguments, json.RawMessage) {
	end := ledger.OnlineEndArguments{Outcome: result.Outcome, Cause: result.Cause}
	if result.Outcome != "returned" {
		return end, nil
	}
	end.Outcome, end.Cause = "unknown", "response_lost"
	if session.Reflected(result.Response) || s.onlineReflected(result.Response) {
		end.Cause = "service_credential_reflected"
		return end, nil
	}
	raw, err := sanitizeOnline(result)
	if err != nil {
		return end, nil
	}
	if session.Reflected(raw) || s.onlineReflected(raw) {
		end.Cause = "service_credential_reflected"
		return end, nil
	}
	ref, err := s.publishOnline(raw)
	if err != nil {
		return end, nil
	}
	return ledger.OnlineEndArguments{Outcome: "returned", ResponseObject: &ref, ResponseKind: result.ResponseKind, RemoteError: result.RemoteError}, raw
}
func onlineRefusal(err error) *modelToolCorrection {
	var cause OnlineFailure
	if errors.As(err, &cause) {
		return &modelToolCorrection{Code: "unavailable", OnlineCause: string(cause)}
	}
	if errors.Is(err, ErrDenied) || errors.Is(err, ErrContinuationStale) || errors.Is(err, context.Canceled) {
		return &modelToolCorrection{Code: "denied"}
	}
	return &modelToolCorrection{Code: "unavailable"}
}
func (r *loopRuntime) runOnline(t *loopTurn, inv *loopInvocation) (any, uint64, *modelToolCorrection, error) {
	s, v := r.service, inv.online
	c := v.connection
	a := &v.request
	a.StartedSequence, a.RequestSHA256 = int64(inv.started.first+1), inv.started.start.RequestSHA256
	value, err := s.onlineSlot(c, false)
	if err != nil {
		return nil, 0, onlineRefusal(err), ErrUnavailable
	}
	defer s.releaseOnline(c.ServiceID, true)
	if err = s.onlineBoundary(t.ctx, t, inv, nil); err != nil {
		return nil, 0, onlineRefusal(err), ErrDenied
	}
	existing, err := s.lookupOnline(context.Background(), inv.started.start)
	if err != nil || existing != nil {
		return nil, 0, nil, ErrRecoveryPending
	}
	args := []byte(v.args.Arguments)
	if s.onlineReflected(args) {
		return nil, 0, onlineRefusal(OnlineFailure("service_credential_reflected")), ErrUnavailable
	}
	a.ArgumentsSHA256 = sha256.Sum256(args)
	var done *onlineGroup
	var answer json.RawMessage
	err = value.WithBytes(func(b []byte) error {
		var denied error
		check := func(permit *bool) bool {
			if denied == nil {
				denied = s.onlineBoundary(t.ctx, t, inv, permit)
			}
			return denied == nil
		}
		session, descriptors, cause := s.listOnline(t.ctx, c, b, func() bool { return check(nil) })
		if cause != "" {
			if denied != nil {
				return denied
			}
			return OnlineFailure(cause)
		}
		defer session.Close()
		ref, err := s.observeOnline(c, session, descriptors)
		if err != nil {
			return err
		}
		if ref != c.Catalogue {
			change := ledger.OnlineCatalogueArguments{ServiceID: c.ServiceID, ExpectedVersion: c.Version, Version: c.Version + 1, Source: "observe", Catalogue: ref}
			_, _, err = s.commitOnline(context.Background(), uuid.NewV7(), ledger.OnlineSubmission{Schema: 19, Actor: "core", Operation: "online.catalogue", Arguments: change})
			if err != nil {
				return err
			}
			a.ServiceVersion = change.Version
		}
		if !check(nil) {
			return denied
		}
		sub := ledger.OnlineSubmission{Schema: 19, Actor: "agent", Origin: t.origin, TurnID: t.id, Operation: "online.call", Arguments: *a}
		req, prior, err := s.commitOnline(t.ctx, inv.effectID, sub)
		if err != nil {
			s.mu.Lock()
			blocked := s.poisoned
			s.mu.Unlock()
			if blocked {
				return ErrRecoveryPending
			}
			return err
		}
		if prior {
			return ErrRecoveryPending
		}
		// The stack of the successful original submitter is the only holder.
		// No lookup, replay or result retry can recreate this capability.
		v.requestSequence = req.sequence
		permit := true
		start := time.Now()
		result := session.Call(a.Action, args, func() bool { return check(&permit) })
		if result.Outcome == "not_sent" && !permit {
			result = online.Result{Outcome: "unknown", Cause: "response_lost"}
		}
		if result.Outcome == "not_sent" && (result.Cause == "" || denied != nil) {
			result.Cause = "right_taken"
			if t.ctx.Err() != nil || errors.Is(denied, ErrContinuationStale) {
				result.Cause = "cancelled"
			} else if errors.Is(denied, OnlineFailure("service_disconnected")) {
				result.Cause = "service_disconnected"
			}
		}
		end, raw := s.onlineAnswer(session, result)
		answer = raw
		end.ElapsedMS = time.Since(start).Milliseconds()
		done, err = s.finishOnline(req, end)
		return err
	})
	if errors.Is(err, ErrRecoveryPending) {
		return nil, 0, nil, ErrRecoveryPending
	}
	if err != nil {
		return nil, 0, onlineRefusal(err), ErrUnavailable
	}
	end := done.end()
	if end.Outcome == "unknown" {
		return nil, done.sequence, &modelToolCorrection{Code: "unknown_effect"}, errLoopUnknownEffect
	}
	data := onlineData{Trust: "untrusted_service", ServiceID: c.ServiceID, Action: a.Action, Kind: a.Kind, Revision: a.Revision, DescriptorSHA256: a.DescriptorSHA256, Outcome: end.Outcome, Data: answer}
	if end.Outcome == "not_sent" || end.RemoteError {
		return data, done.sequence, &modelToolCorrection{Code: "unavailable"}, ErrUnavailable
	}
	return data, done.sequence, nil, nil
}
func (s *Service) lookupOnline(ctx context.Context, start *ledger.RuntimeToolStarted) (*onlineGroup, error) {
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (*onlineGroup, error) {
		m, err := s.findCommand(ctx, reads, start.EffectCommandID, 0, s.p.through)
		if err != nil || !m.found {
			return nil, err
		}
		if m.online == nil || m.online.typ != ledger.TypeRuntimeOnlineActionRequested || m.online.sub.Arguments.(ledger.OnlineCallArguments).ToolID != start.ToolID {
			return nil, ErrIntegrity
		}
		g, err := s.onlineEnd(ctx, reads, m.online.sequence, s.p.through)
		if err == nil && g == nil {
			err = ErrRecoveryPending
		}
		return g, err
	})
}

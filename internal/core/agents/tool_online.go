package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func onlineCall(op string) bool { return op == "service.read" || op == "service.change" }

type onlineArgs struct {
	Schema           int           `json:"schema"`
	ServiceID        uuid.UUID     `json:"service_id"`
	Action           string        `json:"action"`
	Kind             string        `json:"kind"`
	Revision         int64         `json:"revision"`
	DigestText       string        `json:"descriptor_sha256"`
	DescriptorSHA256 ledger.Digest `json:"-"`
	Target           string        `json:"target"`
	Arguments        string        `json:"arguments_json"`
	After            string        `json:"after"`
	cursor           uuid.UUID
	position         int
}

func normalizeOnline(raw []byte, call bool) (onlineArgs, *modelToolCorrection) {
	var a onlineArgs
	if decodeLoopJSON(raw, &a) != nil {
		return a, modelCorrection("", "service arguments", true)
	}
	for _, r := range a.Action {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-') {
			return a, modelCorrection("action", "exact action name", true)
		}
	}
	if !call {
		if a.After != "" {
			grant, n, ok := strings.Cut(a.After, ":")
			id, err := uuid.Parse(grant)
			i, e := strconv.Atoi(n)
			if !ok || err != nil || !validID(id) || id.String() != grant || e != nil || i < 1 || i > 512 || strconv.Itoa(i) != n {
				return a, modelCorrection("after", "cursor from service_actions_v1", true)
			}
			a.cursor, a.position = id, i
		}
		return a, nil
	}
	if strings.ContainsFunc(a.Target, unicode.IsControl) || strings.TrimSpace(a.Target) == "" {
		return a, modelCorrection("target", "1 to 256 bytes of text without controls", true)
	}
	a.DescriptorSHA256, _ = ledger.ParseDigest(a.DigestText)
	if a.DescriptorSHA256 == (ledger.Digest{}) {
		return a, modelCorrection("descriptor_sha256", "exact descriptor digest", true)
	}
	input := []byte(a.Arguments)
	var compact bytes.Buffer
	if _, ok := parseModelArguments(input, 16<<10); !ok || paidContainsSecret(input, []byte{0}) || json.Compact(&compact, input) != nil {
		return a, modelCorrection("arguments_json", "one UTF-8 JSON object up to 16 KiB without duplicate keys or NUL; depth at most 32", true)
	}
	a.Arguments = compact.String()
	return a, nil
}

type onlineInvocation struct {
	args            onlineArgs
	connection      onlineConnection
	request         ledger.OnlineCallArguments
	requestSequence uint64
	rows            []onlineRow
	more            bool
}
type onlineRow struct {
	Action           string          `json:"action"`
	Kind             string          `json:"kind"`
	Revision         int64           `json:"revision"`
	DescriptorSHA256 ledger.Digest   `json:"descriptor_sha256"`
	Descriptor       json.RawMessage `json:"descriptor"`
	position         int
}
type onlineData struct {
	Trust            string        `json:"trust"`
	ServiceID        uuid.UUID     `json:"service_id"`
	Action           string        `json:"action,omitempty"`
	Kind             string        `json:"kind,omitempty"`
	Revision         int64         `json:"revision,omitempty"`
	DescriptorSHA256 ledger.Digest `json:"descriptor_sha256,omitzero"`
	Outcome          string        `json:"outcome,omitempty"`
	Retry            bool          `json:"retry"`
	Truncated        bool          `json:"truncated"`
	NextAfter        string        `json:"next_after,omitempty"`
	Data             any           `json:"data"`
}

func (s *Service) onlineInspectGrant(ctx context.Context, reads *historyReadSet, origin ledger.Origin, id uuid.UUID, through uint64) (ledger.ToolRightsService, string, error) {
	chain, err := s.currentChain(ctx, reads, origin, id, through)
	if err != nil {
		return ledger.ToolRightsService{}, "", err
	}
	if chain[0].region.Kind == "service" {
		for _, kind := range []string{"read", "change"} {
			if chainHolds(chain, "service."+kind) {
				return chain[0].region.Service, kind, s.checkBoundTask(ctx, reads, origin, through)
			}
		}
	}
	return ledger.ToolRightsService{}, "", ErrDenied
}
func (s *Service) selectOnline(t *loopTurn, inv *loopInvocation) error {
	call := onlineCall(inv.normalized.Operation)
	args, correction := normalizeOnline(inv.normalized.Arguments, call)
	if correction != nil {
		return ErrInvalid
	}
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	selected, err := queryHistory(t.ctx, s, &ids, func(reads *historyReadSet) (*onlineInvocation, error) {
		var out *onlineInvocation
		for _, id := range s.ownGrantIDs(t.origin) {
			if bytes.Compare(id[:], args.cursor[:]) < 0 {
				continue
			}
			sel, kind, err := s.onlineInspectGrant(t.ctx, reads, t.origin, id, s.p.through)
			if errors.Is(err, ErrDenied) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if args.ServiceID != (uuid.UUID{}) && args.ServiceID != sel.ServiceID || call && kind != args.Kind {
				continue
			}
			c := s.p.online.services[sel.ServiceID]
			for i, pin := range s.p.online.selection(sel).Actions {
				if id == args.cursor && i < args.position || args.Action != "" && args.Action != pin.Action || s.p.online.status(pin) != "current" {
					continue
				}
				if call && (args.DescriptorSHA256 != pin.DescriptorSHA256 || args.Revision != pin.Revision) {
					continue
				}
				if out == nil {
					req := ledger.OnlineCallArguments{ServiceID: c.ServiceID, ServiceVersion: c.Version, BindingID: c.BindingID, Action: pin.Action, Kind: kind, Revision: pin.Revision, CatalogueSHA256: sel.CatalogueSHA256, DescriptorSHA256: pin.DescriptorSHA256, GrantID: id, ToolID: inv.id, Target: args.Target}
					out = &onlineInvocation{args: args, connection: c, request: req}
					if call {
						return out, nil
					}
				}
				if out.request.GrantID != id || len(out.rows) == 20 {
					out.more = true
					return out, nil
				}
				entry, _ := onlineEntry(c.entries, pin.Action)
				out.rows = append(out.rows, onlineRow{pin.Action, kind, pin.Revision, pin.DescriptorSHA256, entry.Descriptor, i + 1})
			}
		}
		if out == nil {
			return nil, ErrDenied
		}
		return out, nil
	})
	if err == nil {
		inv.online, inv.grant = selected, selected.request.GrantID
	}
	return err
}
func (s *Service) onlineBoundary(ctx context.Context, t *loopTurn, inv *loopInvocation, permit *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	a := inv.online.request
	err := s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		if _, err := s.continuationCallback(ctx, reads, inv.token); err != nil {
			return err
		}
		if onlineCall(inv.normalized.Operation) {
			b := s.online.bindings[a.ServiceID]
			if b.id != a.BindingID || b.credential == nil {
				return ErrDenied
			}
			return s.onlineAuthority(ctx, reads, t.origin, t.id, inv.effectID, a, s.p.through)
		}
		if err := s.guardedContinuation(ctx, reads, t.origin, t.id, "tool", inv.id, uuid.UUID{}, s.p.through); err != nil {
			return err
		}
		if err := s.guardEligibility(t.origin, eligibilityWork{turn: t.id}, s.p.through); err != nil {
			return err
		}
		if _, err := s.p.online.connection(a.ServiceID, a.ServiceVersion); err != nil {
			return err
		}
		_, _, err := s.onlineInspectGrant(ctx, reads, t.origin, inv.grant, s.p.through)
		return err
	})
	// Never consume a permit inside the rerunnable history planner.
	if err == nil && permit != nil {
		req := s.p.online.pending[inv.online.requestSequence]
		if !*permit || ctx.Err() != nil || s.poisoned || s.closed || req == nil || req.command.CommandID != inv.effectID {
			return ErrDenied
		}
		*permit = false
	}
	return err
}
func (r *loopRuntime) inspectOnline(t *loopTurn, inv *loopInvocation) (any, error) {
	if err := r.service.onlineBoundary(t.ctx, t, inv, nil); err != nil {
		return nil, ErrDenied
	}
	v := inv.online
	for n := len(v.rows); n > 0; n-- {
		page := onlineData{Trust: "untrusted_service", ServiceID: v.connection.ServiceID, Data: struct {
			Name    string      `json:"name"`
			Actions []onlineRow `json:"actions"`
		}{v.connection.Name, v.rows[:n]}}
		if v.more || n < len(v.rows) {
			page.NextAfter = inv.grant.String() + ":" + strconv.Itoa(v.rows[n-1].position)
		}
		raw := modelJSON(loopToolEnvelope{Schema: 1, ToolID: inv.id, Status: "ok", Data: page})
		if int64(len(raw)) <= t.policy.MaxResultBytes {
			if r.service.onlineReflected(raw) {
				return nil, ErrUnavailable
			}
			return page, nil
		}
	}
	return nil, ErrTooLarge
}

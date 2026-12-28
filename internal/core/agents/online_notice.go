package agents

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func (s *Service) onlineNotice(ctx context.Context, origin ledger.Origin, start ledger.RuntimeToolStarted, result ledger.RuntimeToolResult, through uint64) (session.OnlineNotice, error) {
	n := session.OnlineNotice{ToolID: start.ToolID, Kind: strings.TrimPrefix(start.Operation, "service."), Outcome: "not_sent"}
	if result.EffectReceiptSequence == 0 {
		// Only an authorized start can reach this path. Missing private material
		// never implies a send: absence of a request was checked during replay.
		raw, err := s.readLoopObject(ctx, origin, start.RequestObject)
		var input modelToolInvocation
		if err == nil && decodeLoopJSON(raw, &input) == nil {
			if a, correction := normalizeOnline(input.Arguments, true); correction == nil {
				n.ServiceID, n.Action, n.Revision, n.DescriptorSHA256, n.Target = a.ServiceID, a.Action, a.Revision, a.DescriptorSHA256, a.Target
			}
		}
		raw, err = s.readLoopObject(ctx, origin, result.ResultObject)
		var refusal loopToolEnvelope
		if err == nil && json.Unmarshal(raw, &refusal) == nil && refusal.Error != nil {
			n.Cause = refusal.Error.OnlineCause
		}
		if n.Cause == "" && result.Outcome == "denied" {
			n.Cause = "right_taken"
		}
	} else {
		m, err := s.findCommand(ctx, nil, start.EffectCommandID, 0, through)
		if err != nil {
			return n, err
		}
		if m.online == nil || m.online.typ != ledger.TypeRuntimeOnlineActionRequested {
			return n, ErrIntegrity
		}
		g, err := s.onlineEnd(ctx, nil, m.online.sequence, through)
		if err != nil {
			return n, err
		}
		if g == nil || int64(g.sequence) != result.EffectReceiptSequence {
			return n, ErrIntegrity
		}
		a, end := m.online.sub.Arguments.(ledger.OnlineCallArguments), g.end()
		n.ServiceID, n.BindingID, n.Action, n.Revision, n.DescriptorSHA256, n.Target = a.ServiceID, a.BindingID, a.Action, a.Revision, a.DescriptorSHA256, a.Target
		n.RequestSequence, n.EndSequence = m.online.sequence, g.sequence
		n.ArgumentsSHA256 = a.ArgumentsSHA256
		n.Outcome, n.Cause, n.RemoteError = end.Outcome, end.Cause, end.RemoteError
		n.Withheld = end.Outcome == "returned" && result.Outcome == "denied"
	}
	s.mu.Lock()
	n.Name = s.p.online.services[n.ServiceID].Name
	s.mu.Unlock()
	if s.onlineReflected(modelJSON(n)) {
		n.Name, n.Action, n.Target, n.Cause = "", "", "", "service_credential_reflected"
	}
	return n, nil
}

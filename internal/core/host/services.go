package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func serviceCause(err error) (string, error) {
	var cause agents.OnlineFailure
	if errors.As(err, &cause) {
		return string(cause), nil
	}
	if errors.Is(err, agents.ErrNotBound) {
		return "agent_unknown", nil
	}
	if errors.Is(err, agents.ErrInvalid) {
		return "invalid_argument", nil
	}
	return "", err
}

func connectedServices(ctx context.Context, s *agents.Service) ([]launcher.ServiceConnection, error) {
	all, err := s.ListOnline(ctx)
	rows := []launcher.ServiceConnection{}
	for _, row := range all {
		if row.Connected {
			rows = append(rows, launcher.ServiceConnection{ServiceID: row.ServiceID, Name: row.Name, Disabled: row.DisabledCause})
		}
	}
	return rows, err
}

func (c *connection) listServices(q launcher.ServicesList) (launcher.ServicesListResult, error) {
	s := c.host.composition.Service
	var out launcher.ServicesListResult
	if q.Attempt != nil {
		// Sample before the verified lookup: absence isn't final while the
		// original connection can still have an outstanding submission.
		deciding := c.host.welcomed(q.Attempt.ConnectionID)
		receipt, err := s.OnlineCommand(c.ctx, q.Attempt.CommandID, q.ServiceID)
		if err != nil {
			return out, err
		}
		switch {
		case receipt.Sequence != 0:
			out.AttemptState = "applied"
		case deciding:
			out.AttemptState = "deciding"
		default:
			out.AttemptState = "not_applied"
		}
	}
	rows, err := connectedServices(c.ctx, s)
	out.Rows = rows
	return out, err
}

func (c *connection) changeServices(cmd uuid.UUID, q launcher.ServicesChange) (launcher.ServicesChangeResult, error) {
	s, ctx := c.host.composition.Service, context.Background()
	var out launcher.ServicesChangeResult
	var receipt agents.OnlineReceipt
	var err error
	switch q.Action {
	case "connect":
		receipt, err = s.ConnectOnline(ctx, cmd, q.ServiceID, q.Name, q.Endpoint, q.CredentialTarget)
	case "disconnect":
		receipt, err = s.DisconnectOnline(ctx, cmd, q.ServiceID)
	case "look":
		var look agents.OnlineLook
		look, err = s.LookOnline(ctx, cmd, q.ServiceID, q.Tool)
		receipt = look.OnlineReceipt
		if err == nil {
			out.Catalogue = launcher.Digest(look.Catalogue.SHA256.String())
			for _, e := range look.Entries {
				// Case-sensitive like the grant selector. A hint is only a label.
				var fields, annotations map[string]json.RawMessage
				_ = json.Unmarshal(e.Descriptor, &fields)
				_ = json.Unmarshal(fields["annotations"], &annotations)
				out.Entries = append(out.Entries, launcher.ServiceAction{Name: e.Name, Revision: e.Revision, DescriptorSHA256: launcher.Digest(e.DescriptorSHA256.String()), ReadOnlyHint: string(annotations["readOnlyHint"]) == "true"})
				if q.Tool != "" {
					out.Descriptor = string(e.Descriptor)
				}
			}
		}
	}
	out.Sequence = receipt.Sequence
	out.Cause, err = serviceCause(err)
	return out, err
}

func wirePin(pin agents.OnlineActionPin) launcher.ServiceAction {
	return launcher.ServiceAction{Name: pin.Action, Revision: pin.Revision, DescriptorSHA256: launcher.Digest(pin.DescriptorSHA256.String()), ReadOnlyHint: pin.ReadOnlyHint}
}

func wireSelection(v agents.OnlineSelection, statuses []string) *launcher.ToolsService {
	if v.Selector.ServiceID == (uuid.UUID{}) {
		return nil
	}
	out := &launcher.ToolsService{Name: v.Name, ServiceID: v.Selector.ServiceID, Action: v.Selector.Action}
	if v.Selector.CatalogueSHA256 != (ledger.Digest{}) {
		out.Catalogue = launcher.Digest(v.Selector.CatalogueSHA256.String())
	}
	for i, pin := range v.Actions {
		a := wirePin(pin)
		if statuses != nil {
			a.Status = statuses[i]
		}
		out.Actions = append(out.Actions, a)
	}
	return out
}

func (c *connection) previewTools(q launcher.ToolsPreview) (launcher.ToolsPreviewResult, error) {
	p, err := c.host.composition.Service.PreviewOnline(c.ctx, q.Agent, q.Right, q.Name, q.Action)
	if err != nil {
		cause, err := serviceCause(err)
		return launcher.ToolsPreviewResult{Cause: cause}, err
	}
	s := wireSelection(p.OnlineSelection, nil)
	s.AgentID = p.AgentID
	return launcher.ToolsPreviewResult{Give: &launcher.ToolsChange{Agent: p.Agent, Action: "give", Right: p.Right, Service: s}}, nil
}

func (c *connection) serviceSelector(change *agents.ToolRightsChange, q *launcher.ToolsService) error {
	if change.Action == "take" {
		// A reused name denotes its current connection. Never broaden a
		// take to another identity, including ambiguous old connections.
		rows, err := c.host.composition.Service.ListOnline(c.ctx)
		if err != nil {
			return err
		}
		var id uuid.UUID
		matches := 0
		for _, row := range rows {
			if strings.EqualFold(row.Name, q.Name) {
				id = row.ServiceID
				matches++
				if row.Connected {
					matches = 1
					break
				}
			}
		}
		if matches != 1 {
			return agents.OnlineFailure("service_unknown")
		}
		change.Service = ledger.ToolRightsService{ServiceID: id, Action: q.Action}
		return nil
	}
	catalogue, err := ledger.ParseDigest(string(q.Catalogue))
	if err != nil {
		return agents.ErrInvalid
	}
	change.Service = ledger.ToolRightsService{ServiceID: q.ServiceID, Action: q.Action, CatalogueSHA256: catalogue}
	p := &agents.OnlinePreview{Agent: change.Agent, AgentID: q.AgentID, Right: change.Right}
	p.Name, p.Selector = q.Name, change.Service
	for _, pin := range q.Actions {
		digest, err := ledger.ParseDigest(string(pin.DescriptorSHA256))
		if err != nil {
			return agents.ErrInvalid
		}
		p.Actions = append(p.Actions, agents.OnlineActionPin{ServiceID: q.ServiceID, Action: pin.Name, DescriptorSHA256: digest, Revision: pin.Revision, ReadOnlyHint: pin.ReadOnlyHint})
	}
	change.ConfirmedService = p
	return nil
}

func wireOnlineNotice(v session.OnlineNotice) launcher.OnlineNotice {
	n := launcher.OnlineNotice{ToolID: v.ToolID, ServiceID: v.ServiceID, BindingID: v.BindingID, Name: v.Name, Action: v.Action, Kind: v.Kind, Revision: v.Revision,
		DescriptorSHA256: launcher.Digest(v.DescriptorSHA256.String()), Target: v.Target, RequestSequence: v.RequestSequence, EndSequence: v.EndSequence,
		Outcome: v.Outcome, Cause: v.Cause, RemoteError: v.RemoteError, Withheld: v.Withheld}
	if v.RequestSequence != 0 {
		n.ArgumentsSHA256 = launcher.Digest(v.ArgumentsSHA256.String())
	}
	return n
}

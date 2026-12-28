package agents

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// OnlineActionPin contains no descriptor text. ReadOnlyHint is the service's
// assertion, never a substitute for the kind explicitly given by the owner.
type OnlineActionPin struct {
	ServiceID        uuid.UUID
	Action           string
	Revision         int64
	DescriptorSHA256 ledger.Digest
	ReadOnlyHint     bool
}
type OnlineSelection struct {
	Name     string
	Selector ledger.ToolRightsService
	Actions  []OnlineActionPin
}
type OnlinePreview struct {
	AgentID      uuid.UUID
	Agent, Right string
	OnlineSelection
}

func onlinePin(id uuid.UUID, e ledger.OnlineCatalogueEntry) OnlineActionPin {
	var fields, annotations map[string]json.RawMessage
	// Unmarshal into maps: case-insensitive struct matching would widen a bulk give.
	_ = json.Unmarshal(e.Descriptor, &fields)
	_ = json.Unmarshal(fields["annotations"], &annotations)
	return OnlineActionPin{id, e.Name, e.Revision, e.DescriptorSHA256, string(annotations["readOnlyHint"]) == "true"}
}
func (p *onlineProjection) selection(sel ledger.ToolRightsService) OnlineSelection {
	out := OnlineSelection{Name: p.services[sel.ServiceID].Name, Selector: sel}
	for _, pin := range p.pins[sel.CatalogueSHA256] {
		if pin.ServiceID == sel.ServiceID && (sel.Action == pin.Action || sel.Action == "*" && pin.ReadOnlyHint) {
			out.Actions = append(out.Actions, pin)
		}
	}
	return out
}
func (p *onlineProjection) matchesTake(sel, take ledger.ToolRightsService) bool {
	if take.ServiceID != sel.ServiceID {
		return false
	}
	if take.Action == "" {
		return true
	}
	return slices.ContainsFunc(p.selection(sel).Actions, func(pin OnlineActionPin) bool { return pin.Action == take.Action })
}
func (p *onlineProjection) status(pin OnlineActionPin) string {
	c := p.services[pin.ServiceID]
	if !c.connected {
		return "disconnected"
	}
	e, ok := onlineEntry(c.entries, pin.Action)
	if !ok || e.Revision != pin.Revision || e.DescriptorSHA256 != pin.DescriptorSHA256 {
		return "stale"
	}
	return "current"
}
func (p *onlineProjection) current(sel ledger.ToolRightsService) []OnlineActionPin {
	return slices.DeleteFunc(p.selection(sel).Actions, func(pin OnlineActionPin) bool { return p.status(pin) != "current" })
}

// PreviewOnline is local. The caller returns the entire displayed preview on
// confirmation; a moved catalogue cannot silently select different entries.
func (s *Service) PreviewOnline(ctx context.Context, agent, right, name, action string) (OnlinePreview, error) {
	return queryHistory(ctx, s, nil, func(*historyReadSet) (OnlinePreview, error) {
		origin, ok := s.p.toolAgent(agent)
		if !ok {
			return OnlinePreview{}, ErrNotBound
		}
		if right != "service_read" && right != "service_change" || action == "*" || right == "service_change" && action == "" {
			return OnlinePreview{}, ErrInvalid
		}
		if action == "" {
			action = "*"
		}
		for _, c := range s.p.online.services {
			if !c.connected || !strings.EqualFold(name, c.Name) {
				continue
			}
			sel := ledger.ToolRightsService{ServiceID: c.ServiceID, CatalogueSHA256: c.Catalogue.SHA256, Action: action}
			selection := s.p.online.selection(sel)
			if len(selection.Actions) == 0 {
				if action == "*" {
					return OnlinePreview{}, OnlineFailure("service_no_read_actions")
				}
				return OnlinePreview{}, OnlineFailure("service_action_missing")
			}
			return OnlinePreview{origin.AgentID, s.p.agents[origin.AgentID].directory, right, selection}, nil
		}
		return OnlinePreview{}, OnlineFailure("service_unknown")
	})
}
func (s *Service) confirmOnline(sub ledger.ToolRightsSubmission, confirmed *OnlinePreview, result *ToolRightsResult) error {
	c, ok := s.p.online.services[sub.Service.ServiceID]
	if !ok {
		return OnlineFailure("service_unknown")
	}
	result.Service = OnlineSelection{Name: c.Name, Selector: sub.Service}
	if sub.Action != "give" {
		return nil
	}
	if !c.connected {
		return OnlineFailure("service_disconnected")
	}
	if c.Catalogue.SHA256 != sub.Service.CatalogueSHA256 {
		return OnlineFailure("service_catalogue_changed")
	}
	result.Service = s.p.online.selection(sub.Service)
	if confirmed == nil || confirmed.AgentID != sub.AgentID || confirmed.Right != sub.Right || confirmed.Selector != sub.Service || confirmed.Name != c.Name || confirmed.Agent != result.AgentName || !slices.Equal(confirmed.Actions, result.Service.Actions) || len(confirmed.Actions) == 0 {
		result.Outcome = ToolsConfirmationRequired
	}
	return nil
}
func (s *Service) onlineRightsResult(result *ToolRightsResult, g *toolRightsGroup) {
	p := &s.p.online
	sel := g.receipt.Submission.Service
	result.ColonyUpgraded = g.first == p.firstGive
	result.Service = p.selection(sel)
	if g.take != nil {
		p.reportTaken(result, g.take.Grants)
	}
}

// Bound only the report, never the committed masks. Grant order and each
// catalogue's order are stable. Reserve space for the requested action first,
// even when a later grant contributes another revision of it.
func (p *onlineProjection) reportTaken(result *ToolRightsResult, masks []ledger.ToolRightsMask) {
	const limit = 512
	type version struct {
		name     string
		revision int64
	}
	seen := make(map[version]bool)
	action := result.Service.Selector.Action
	for _, mask := range masks {
		for _, pin := range p.selection(p.grants[mask.GrantID]).Actions {
			v := version{pin.Action, pin.Revision}
			if seen[v] {
				continue
			}
			seen[v] = true
			list := &result.Service.Actions
			if action != "" && pin.Action != action {
				list = &result.Collateral
			}
			if len(*list) < limit {
				*list = append(*list, pin)
			}
		}
	}
	n := len(result.Service.Actions)
	result.Collateral = result.Collateral[:min(len(result.Collateral), limit-n)]
	result.MoreServiceActions = len(seen) - n - len(result.Collateral)
}
func (s *Service) onlineGrant(ctx context.Context, reads *historyReadSet, origin ledger.Origin, id uuid.UUID, kind string, through uint64) (ledger.ToolRightsService, error) {
	chain, err := s.currentChain(ctx, reads, origin, id, through)
	if err != nil {
		return ledger.ToolRightsService{}, err
	}
	if chain[0].region.Kind != "service" || !chainHolds(chain, "service."+kind) {
		return ledger.ToolRightsService{}, ErrDenied
	}
	return chain[0].region.Service, s.checkBoundTask(ctx, reads, origin, through)
}
func (s *Service) onlineAuthority(ctx context.Context, reads *historyReadSet, origin ledger.Origin, turn, command uuid.UUID, a ledger.OnlineCallArguments, through uint64) error {
	if s.p.owners[turn].Snapshot.Version == 0 {
		return ErrContinuationStale
	}
	if err := s.guardedContinuation(ctx, reads, origin, turn, "tool", a.ToolID, command, through); err != nil {
		return err
	}
	if err := s.guardPromisedCommand(ctx, reads, origin, command, through); err != nil {
		return err
	}
	if err := s.guardEligibility(origin, eligibilityWork{turn: turn}, through); err != nil {
		return err
	}
	sel, err := s.onlineGrant(ctx, reads, origin, a.GrantID, a.Kind, through)
	if err != nil {
		return err
	}
	if sel.ServiceID != a.ServiceID || sel.CatalogueSHA256 != a.CatalogueSHA256 {
		return ErrDenied
	}
	c, err := s.p.online.connection(a.ServiceID, a.ServiceVersion)
	if err != nil {
		return err
	}
	if c.BindingID != a.BindingID {
		return ErrDenied
	}
	for _, pin := range s.p.online.selection(sel).Actions {
		if pin.Action == a.Action && pin.Revision == a.Revision && pin.DescriptorSHA256 == a.DescriptorSHA256 {
			if _, ok := onlineEntry(c.entries, a.Action); !ok {
				return OnlineFailure("service_action_missing")
			}
			if s.p.online.status(pin) != "current" {
				return OnlineFailure("service_action_changed")
			}
			return nil
		}
	}
	return ErrDenied
}

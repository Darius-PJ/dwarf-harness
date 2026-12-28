package agents

import (
	"context"
	"errors"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

// Loop settings are immutable after enablement. Disabled contexts still
// count toward coverage but have no display title in this host.
func (s *Service) toolTitle(b Binding) string {
	if s.loop == nil || s.loopClosing {
		return ""
	}
	return s.loop.settings[b].DisplayTitle
}

func (s *Service) toolCoverage(agent uuid.UUID, selected map[uuid.UUID]bool) ToolRightsCoverage {
	var coverage ToolRightsCoverage
	for id, owner := range s.p.contexts {
		if owner != agent || selected != nil && !selected[id] {
			continue
		}
		if title := s.toolTitle(Binding{agent, id}); title != "" {
			coverage.Contexts = append(coverage.Contexts, ToolRightsContext{ContextID: id, Title: title})
		} else {
			coverage.MoreContexts++
		}
	}
	slices.SortFunc(coverage.Contexts, func(a, b ToolRightsContext) int { return slices.Compare(a.ContextID[:], b.ContextID[:]) })
	return coverage
}

func (s *Service) changeCoverage(g *toolRightsGroup) ToolRightsCoverage {
	var selected map[uuid.UUID]bool
	if g.take != nil {
		selected = make(map[uuid.UUID]bool)
		for _, mask := range g.take.Grants {
			grant := s.p.grants[mask.GrantID]
			if grant.agentGrant != nil {
				selected = nil
				break
			}
			selected[grant.grantee().ContextID] = true
		}
	}
	return s.toolCoverage(g.origin.AgentID, selected)
}

func (s *Service) toolRightsResult(result *ToolRightsResult, g *toolRightsGroup) {
	result.Receipt, result.Sequence = g.receipt, g.first+2
	result.ColonyUpgraded = g.first == s.p.firstColonyUpgrade
	if g.receipt.Submission.Service.ServiceID != (uuid.UUID{}) {
		s.onlineRightsResult(result, g)
	}
	if g.receipt.Submission.Right == "commands" {
		result.ColonyUpgraded = g.first == s.p.firstCommandUpgrade
	}
	if g.receipt.Submission.Right == "search" {
		result.ColonyUpgraded = g.first == s.p.firstSearchUpgrade
		if g.issue != nil && result.Replayed {
			p := s.p.paidRoutes[g.issue.Region.RouteID].Profile
			result.Provider, result.Model = p.Provider, p.ModelID
			if searchProfile(p) {
				result.HoldMicros, result.FeeMicros, _ = searchPrice(p)
			}
		}
	}
	if g.receipt.Submission.Right == "web" || g.receipt.Submission.Right == "search" && g.issue != nil {
		if g.receipt.Submission.Right == "web" {
			result.ColonyUpgraded = g.first == s.p.firstWebUpgrade
		}
		if !result.Replayed {
			for _, grant := range s.p.grants {
				p := grant.agentGrant
				if p == nil || p.Grantee.AgentID != g.origin.AgentID || grant.revoked || !grant.rules().holds("web.read") {
					continue
				}
				switch p.Region.Access {
				case "site":
					result.SitesLeft++
				case "all_public":
					result.AllPublicHeld = true
				}
			}
		}
	}
	if folder := g.receipt.Submission.Folder; folder.FolderID != (uuid.UUID{}) {
		result.ColonyUpgraded = g.first == s.p.firstFolderUpgrade
		result.Folder = folder
		if result.FolderName == "" {
			result.FolderName = s.p.folderLabels(g.origin.AgentID)[folder.FolderID]
			if result.FolderName == "" {
				result.FolderName = folderBase(folder.Path)
			}
		}
	}
	result.Outcome = ToolsGiven
	if g.take != nil {
		result.Outcome = ToolsTaken
	}
}

type toolCheck struct {
	origin    ledger.Origin
	workspace uuid.UUID
}

// Find the actual checks a read take could stop. After acknowledgement the
// same decision runs again, allowing an independent checks grant to win.
func (s *Service) checksBeforeTake(ctx context.Context, reads *historyReadSet, g *toolRightsGroup) ([]toolCheck, error) {
	var checks []toolCheck
	seen := map[toolCheck]bool{}
	for _, mask := range g.take.Grants {
		grant := s.p.grants[mask.GrantID]
		if grant.agentGrant != nil || !slices.Contains(mask.Operations, "file.read") {
			continue
		}
		origin := g.origin
		origin.ContextID = grant.grantee().ContextID
		for _, r := range grant.definition.Resources {
			check := toolCheck{origin, r.WorkspaceID}
			if seen[check] || r.PathPrefix != "" || r.Binding != ledger.Binding(bindingOf(origin)) {
				continue
			}
			_, err := s.authorize(ctx, reads, origin, mask.GrantID, "checks.run", []ledger.Resource{r}, nil, 0, s.p.through)
			if errors.Is(err, ErrDenied) {
				continue
			}
			if err != nil {
				return nil, err
			}
			seen[check] = true
			checks = append(checks, check)
		}
	}
	return checks, nil
}

// ListToolRights joins the optional command witness and the whole page at
// one accepted prefix. The host supplies project labels and connection state.
func (s *Service) ListToolRights(ctx context.Context, request ToolRightsList) (ToolRightsPage, error) {
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (ToolRightsPage, error) {
		if request.Limit <= 0 || request.AfterAgentID != (uuid.UUID{}) && !validID(request.AfterAgentID) || request.Attempt != (uuid.UUID{}) && !validID(request.Attempt) {
			return ToolRightsPage{}, ErrInvalid
		}
		if request.ThroughSequence != nil && *request.ThroughSequence != s.p.through {
			return ToolRightsPage{}, &RevisionError{Expected: *request.ThroughSequence, Current: s.p.through}
		}
		page := ToolRightsPage{ThroughSequence: s.p.through}
		if request.Attempt != (uuid.UUID{}) {
			match, err := s.findCommand(ctx, reads, request.Attempt, 0, s.p.through)
			if err != nil {
				return ToolRightsPage{}, err
			}
			page.Applied = match.rights != nil
		}
		var subject uuid.UUID
		if request.Agent != "" {
			origin, found := s.p.toolAgent(request.Agent)
			if !found {
				page.AgentUnknown = true
				return page, nil
			}
			subject = origin.AgentID
		}
		var ids []uuid.UUID
		for id := range s.p.agents {
			if (subject == (uuid.UUID{}) || id == subject) && slices.Compare(id[:], request.AfterAgentID[:]) > 0 {
				ids = append(ids, id)
			}
		}
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		if len(ids) > request.Limit {
			ids = ids[:request.Limit]
			page.NextAgentID = ids[len(ids)-1]
		}
		for _, id := range ids {
			agent, err := s.toolRightsAgent(ctx, reads, id)
			if err != nil {
				return ToolRightsPage{}, err
			}
			page.Agents = append(page.Agents, agent)
		}
		return page, nil
	})
}

func (s *Service) toolRightsAgent(ctx context.Context, reads *historyReadSet, id uuid.UUID) (ToolRightsAgent, error) {
	agent := s.p.agents[id]
	origin := ledger.Origin{AgentID: id, SessionID: agent.session, ContextID: agent.general}
	view := ToolRightsAgent{AgentID: id, AgentName: agent.directory, ToolRightsCoverage: s.toolCoverage(id, nil)}
	labels := s.p.folderLabels(id)
	var grants []uuid.UUID
	for grantID, grant := range s.p.grants {
		if grant.grantee().AgentID == id {
			grants = append(grants, grantID)
		}
	}
	slices.SortFunc(grants, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	for _, grantID := range grants {
		grant := s.p.grants[grantID]
		chain, err := s.toolRightsChain(ctx, reads, origin, grant, s.p.through)
		if errors.Is(err, ErrDenied) {
			continue
		}
		if err != nil {
			return ToolRightsAgent{}, err
		}
		leaf := chain[0]
		other := heldBundle(chain, leaf.operations)
		for _, right := range []string{"read", "change", "checks", "tasks", "finish", "folder_read", "folder_change", "web", "search", "commands", "service_read", "service_change"} {
			kind, bundle, _ := ledger.ToolRightsBundle(right)
			if grant.agentGrant != nil && leaf.region.Kind != kind {
				continue
			}
			ops := heldBundle(chain, bundle)
			if len(ops) == 0 {
				continue
			}
			other = slices.DeleteFunc(other, func(op string) bool { return slices.Contains(ops, op) })
			row := ToolRightRow{GrantID: grantID, Right: right, Operations: ops}
			if grant.agentGrant != nil {
				row.AgentWide, row.WorkspaceID = true, leaf.region.WorkspaceID
				if leaf.region.Access == "site" {
					row.Site = webread.SiteText(leaf.region.Origin)
				}
				row.AllPublic = leaf.region.Access == "all_public"
				if leaf.region.Kind == "search" {
					p := s.p.paidRoutes[leaf.region.RouteID].Profile
					row.Provider, row.Model = p.Provider, p.ModelID
				}
				if kind == "service" {
					row.Service = s.p.online.selection(leaf.region.Service)
					for _, pin := range row.Service.Actions {
						row.ServiceStatus = append(row.ServiceStatus, s.p.online.status(pin))
					}
				}
				row.Folder = leaf.region.Folder
				row.FolderName = labels[row.Folder.FolderID]
				view.Rights = append(view.Rights, row)
				continue
			}
			row.ContextID, row.Derived = leaf.grantee.ContextID, right == "checks"
			if title := s.toolTitle(leaf.grantee); title != "" {
				row.Contexts = []ToolRightsContext{{ContextID: leaf.grantee.ContextID, Title: title}}
			} else {
				row.MoreContexts = 1
			}
			for _, r := range leaf.resources {
				if row.Derived && r.PathPrefix != "" {
					continue
				}
				row.WorkspaceID, row.PathPrefix, row.TaskID, row.TargetContextID = r.WorkspaceID, r.PathPrefix, r.TaskID, r.Binding.ContextID
				view.Rights = append(view.Rights, row)
			}
		}
		view.OtherOperations = append(view.OtherOperations, other...)
	}
	slices.Sort(view.OtherOperations)
	view.OtherOperations = slices.Compact(view.OtherOperations)
	return view, nil
}

func (s *Service) GrantStatus(ctx context.Context, request GrantLookup) (GrantView, error) {
	return s.grantStatus(ctx, nil, request)
}
func (a *Agent) GrantStatus(ctx context.Context, request GrantLookup) (GrantView, error) {
	if a == nil || a.service == nil {
		return GrantView{}, ErrNotBound
	}
	return a.service.grantStatus(ctx, &a.ids, request)
}
func (s *Service) grantStatus(ctx context.Context, bound *submissionIDs, request GrantLookup) (GrantView, error) {
	return queryHistory(ctx, s, bound, func(reads *historyReadSet) (GrantView, error) {
		if !validID(request.GrantID) {
			return GrantView{}, ErrInvalid
		}
		grant, found, err := s.loadGrant(ctx, reads, request.GrantID, s.p.through)
		if err != nil {
			return GrantView{}, err
		}
		if bound != nil && (!found || !grant.heldBy(bindingOf(originOf(*bound)))) {
			return GrantView{}, ErrDenied
		}
		if !found {
			return GrantView{}, ErrUnavailable
		}
		return s.grantView(ctx, reads, grant)
	})
}

func (s *Service) grantLocalCurrent(ctx context.Context, reads *historyReadSet, grant grantState) (bool, string, error) {
	if grant.revoked {
		return false, "revoked", nil
	}
	if grant.agentGrant != nil {
		return true, "", nil
	}
	if grant.definition.Lifetime != "until_revoked" {
		return false, "lifetime_not_current", nil
	}
	if binding := grant.definition.TaskBinding; binding != nil {
		task, found, err := s.loadTask(ctx, reads, binding.TaskID, s.p.through)
		if err != nil {
			return false, "", err
		}
		if !found || task.record.Assignment == nil || task.record.Assignment.AssignmentID != binding.AssignmentID || task.record.Assignment.Generation != binding.Generation {
			return false, "generation_not_current", nil
		}
	}
	return true, "", nil
}

func (s *Service) grantView(ctx context.Context, reads *historyReadSet, grant grantState) (GrantView, error) {
	encoded, err := grant.historyValue()
	if err != nil {
		return GrantView{}, err
	}
	copy, err := encoded.grant()
	if err != nil {
		return GrantView{}, err
	}
	view := GrantView{Grant: copy.definition, AgentGrant: copy.agentGrant, TakenOperations: slices.Clone(grant.taken), IssuerActor: grant.issuer, Issuer: grant.origin, Revoked: grant.revoked, ThroughSequence: s.p.through}
	chain := []grantState{grant}
	seen := map[uuid.UUID]bool{grant.id(): true}
	for id := grant.definition.ParentGrantID; id != (uuid.UUID{}); {
		if seen[id] {
			return GrantView{}, ErrInvalid
		}
		seen[id] = true
		parent, found, err := s.loadGrant(ctx, reads, id, s.p.through)
		if err != nil {
			return GrantView{}, err
		}
		if !found {
			return GrantView{}, ErrUnavailable
		}
		chain = append(chain, parent)
		id = parent.definition.ParentGrantID
	}
	view.Ancestors = make([]GrantAncestor, len(chain)-1)
	current := true
	effective := chain[len(chain)-1].limits()
	for i := len(chain) - 1; i >= 0; i-- {
		local, reason, err := s.grantLocalCurrent(ctx, reads, chain[i])
		if err != nil {
			return GrantView{}, err
		}
		current = current && local
		limit := chain[i].limits()
		effective = ledger.Capacity{TurnSlots: min(effective.TurnSlots, limit.TurnSlots), LocalSlots: min(effective.LocalSlots, limit.LocalSlots), BufferBytes: min(effective.BufferBytes, limit.BufferBytes), LocalUnits: min(effective.LocalUnits, limit.LocalUnits), MaxOperationBytes: min(effective.MaxOperationBytes, limit.MaxOperationBytes)}
		if i == 0 {
			view.Current, view.EffectiveLimits = current, effective
			if !local {
				view.Reason = reason
			} else if !current {
				view.Reason = "ancestor_not_current"
			}
		} else {
			view.Ancestors[i-1] = GrantAncestor{GrantID: chain[i].definition.GrantID, Current: current, EffectiveLimits: effective}
		}
	}
	return view, nil
}

func (s *Service) CapacityStatus(ctx context.Context, request CapacityLookup) (CapacityView, error) {
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (CapacityView, error) {
		scope := request.Scope
		switch scope.Kind {
		case "colony":
			if scope.ID != (uuid.UUID{}) {
				return CapacityView{}, ErrInvalid
			}
		case "agent":
			if _, found := s.p.agents[scope.ID]; !found {
				return CapacityView{}, ErrUnavailable
			}
		case "context":
			if _, found := s.p.contexts[scope.ID]; !found {
				return CapacityView{}, ErrUnavailable
			}
		case "grant":
			if _, found, err := s.loadGrant(ctx, reads, scope.ID, s.p.through); err != nil {
				return CapacityView{}, err
			} else if !found {
				return CapacityView{}, ErrUnavailable
			}
		default:
			return CapacityView{}, ErrInvalid
		}
		account, found := s.p.book.accounts[scope]
		if !found {
			var err error
			account, err = s.budgetHistory(ctx, reads, scope, nil)
			if err != nil {
				return CapacityView{}, err
			}
		}
		held, used, available, err := capacityExposures(account, s.p.book.preparing[scope], !account.configured && scope.Kind == "context")
		if err != nil {
			return CapacityView{}, err
		}
		view := CapacityView{Scope: scope, Version: account.version, Configured: account.configured, Limits: account.limits, Held: held, Used: used, Band: "busy", ThroughSequence: s.p.through}
		if account.configured {
			view.Available = &available
		}
		if available.TurnSlots > 0 || available.LocalSlots > 0 && available.LocalUnits > 0 {
			view.Band = "admitted"
		}
		return view, nil
	})
}

func (a *Agent) CapacityStatus(ctx context.Context, request GrantLookup) (CapacityView, error) {
	if a == nil || a.service == nil {
		return CapacityView{}, ErrNotBound
	}
	s := a.service
	return queryHistory(ctx, s, &a.ids, func(reads *historyReadSet) (CapacityView, error) {
		if !validID(request.GrantID) {
			return CapacityView{}, ErrInvalid
		}
		grant, found, err := s.loadGrant(ctx, reads, request.GrantID, s.p.through)
		if err != nil {
			return CapacityView{}, err
		}
		origin := originOf(a.ids)
		if !found || !grant.heldBy(bindingOf(origin)) {
			return CapacityView{}, ErrDenied
		}
		scope := ledger.ScopeKey{Kind: "grant", ID: request.GrantID}
		account, err := s.budgetHistory(ctx, reads, scope, &origin)
		if err != nil {
			return CapacityView{}, err
		}
		held, used, _, err := capacityExposures(account, s.p.book.originPreparing[origin][scope], false)
		if err != nil {
			return CapacityView{}, err
		}
		view := CapacityView{Scope: scope, Version: account.version, Configured: account.configured, Limits: grant.limits(), Held: held, Used: used, Band: "denied", ThroughSequence: s.p.through}
		chain, err := s.currentChain(ctx, reads, origin, request.GrantID, s.p.through)
		if errors.Is(err, ErrDenied) {
			return view, nil
		}
		if err != nil {
			return CapacityView{}, err
		}
		view.Band, err = s.capacityBand(origin, chain)
		return view, err
	})
}

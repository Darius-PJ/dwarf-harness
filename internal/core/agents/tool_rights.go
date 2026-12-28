package agents

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

type toolRightsGroup struct {
	first   uint64
	origin  ledger.Origin
	command ledger.Command
	issue   *ledger.RuntimeGrantIssuedV2
	take    *ledger.RuntimeGrantRevokedV2
	receipt ledger.RuntimeToolRightsReceipt
}

func isToolRightsDraft(d ledger.Draft) bool {
	return d.Type == ledger.TypeRuntimeToolRightsReceipt || d.TypeVersion != 1 && (d.Type == ledger.TypeRuntimeGrantIssued || d.Type == ledger.TypeRuntimeGrantRevoked)
}

func decodeToolRightsFamily(d []ledger.Draft, first uint64) (*toolRightsGroup, error) {
	if !slices.ContainsFunc(d, isToolRightsDraft) {
		return nil, nil
	}
	bad := func(reason string) (*toolRightsGroup, error) { return nil, inconsistent(first, reason) }
	if len(d) != 3 || d[0].Type != ledger.TypeCommand || d[0].TypeVersion != 1 || d[1].TypeVersion != 2 || d[2].Type != ledger.TypeRuntimeToolRightsReceipt || d[2].TypeVersion != 1 {
		return bad("tool rights group shape")
	}
	command, err := ledger.DecodeCommand(d[0].Payload)
	if err != nil {
		return bad("tool rights command")
	}
	origin := ledger.Origin{AgentID: d[0].AgentID, SessionID: d[0].ExecutionSessionID, ContextID: d[0].ContextID}
	for _, r := range d {
		if r.Actor != ledger.ActorOwner || r.OperationID != command.CommandID || r.AgentID != origin.AgentID || r.ExecutionSessionID != origin.SessionID || r.ContextID != origin.ContextID || r.TurnID != (uuid.UUID{}) || r.MeasurementPath != "" || len(r.BodyRefs) != 0 {
			return bad("tool rights envelope")
		}
	}
	// A newer region may also extend the submission. The effect decides
	// first, even if this build cannot parse that receipt.
	g := &toolRightsGroup{first: first, origin: origin, command: command}
	switch d[1].Type {
	case ledger.TypeRuntimeGrantIssued:
		g.issue = new(ledger.RuntimeGrantIssuedV2)
		*g.issue, err = ledger.DecodeRuntimeGrantIssuedV2(d[1].Payload)
	case ledger.TypeRuntimeGrantRevoked:
		g.take = new(ledger.RuntimeGrantRevokedV2)
		*g.take, err = ledger.DecodeRuntimeGrantRevokedV2(d[1].Payload)
	default:
		return bad("tool rights effect type")
	}
	if errors.Is(err, ledger.ErrUnsupportedToolRights) {
		return nil, &UnsupportedToolRightsError{Sequence: first + 1}
	}
	if err != nil {
		return bad("tool rights effect")
	}
	receipt, err := ledger.DecodeRuntimeToolRightsReceipt(d[2].Payload)
	if errors.Is(err, ledger.ErrUnsupportedToolRights) {
		return nil, &UnsupportedToolRightsError{Sequence: first + 2}
	}
	if err != nil || receipt.CommandID != command.CommandID || receipt.SubmissionSHA256 != command.SubmissionSHA256 || receipt.Submission.AgentID != origin.AgentID {
		return bad("tool rights receipt binding")
	}
	g.receipt = receipt
	sub := receipt.Submission
	if sub.Right == "command_network" {
		return nil, &UnsupportedToolRightsError{Sequence: first + 1}
	}
	if p := g.issue; p != nil {
		kind, operations, _ := ledger.ToolRightsBundle(sub.Right)
		if sub.Action != "give" || p.AuthorityVersion != receipt.AuthorityVersion || p.Grantee.AgentID != sub.AgentID || p.Region != toolRegion(kind, sub) || !slices.Equal(p.Operations, operations) {
			return bad("tool rights give")
		}
	} else if sub.Action != "take" || g.take.AuthorityVersion != receipt.AuthorityVersion || g.take.AgentID != sub.AgentID {
		return bad("tool rights take")
	}
	return g, nil
}

// Replay checks each named removal against the same pre-change chain. Only
// the producer enumerates all grants; completeness is not a replay rule.
func (s *Service) planToolRights(ctx context.Context, reads *historyReadSet, g *toolRightsGroup) ([]grantState, error) {
	sub := g.receipt.Submission
	through := g.first - 1
	if !s.p.registeredOrigin(g.origin) || s.p.agents[sub.AgentID].general != g.origin.ContextID || s.p.authority == math.MaxInt64 || g.receipt.AuthorityVersion != s.p.authority+1 {
		return nil, ErrInvalid
	}
	if turn, err := s.promisedContinuation(ctx, reads, g.command.CommandID, through); err != nil {
		return nil, err
	} else if turn != (uuid.UUID{}) {
		return nil, ErrCommandMismatch
	}
	if g.issue != nil && sub.WorkspaceID != (uuid.UUID{}) {
		registered, err := s.registeredResource(ctx, reads, toolWorkspace(g.origin, sub.WorkspaceID), through)
		if err != nil {
			return nil, err
		}
		if !registered {
			return nil, ErrUnavailable
		}
	}
	if g.issue != nil {
		if g.issue.Region.Kind == "service" {
			if _, err := s.p.online.connection(sub.Service.ServiceID, 0); err != nil || len(s.p.online.selection(sub.Service).Actions) == 0 {
				return nil, ErrInvalid
			}
		}
		if known, ok := s.p.folders[sub.Folder.FolderID]; ok && known != sub.Folder {
			return nil, ErrInvalid
		}
		if _, found, err := s.loadGrant(ctx, reads, g.issue.GrantID, through); err != nil {
			return nil, err
		} else if found {
			return nil, ErrInvalid
		}
		return []grantState{{agentGrant: g.issue, issuer: "owner", origin: g.origin, sequence: g.first + 1}}, nil
	}
	_, operations, _ := ledger.ToolRightsBundle(sub.Right)
	next := make([]grantState, 0, len(g.take.Grants))
	for _, mask := range g.take.Grants {
		grant, found, err := s.loadGrant(ctx, reads, mask.GrantID, through)
		if err != nil {
			return nil, err
		}
		if !found || grant.revoked || grant.grantee().AgentID != sub.AgentID || !stringSubset(operations, mask.Operations) {
			return nil, ErrInvalid
		}
		chain, err := s.toolRightsChain(ctx, reads, g.origin, grant, through)
		if err != nil {
			return nil, err
		}
		if sub.Service.ServiceID != (uuid.UUID{}) && !s.p.online.matchesTake(chain[0].region.Service, sub.Service) {
			return nil, ErrInvalid
		}
		for _, op := range mask.Operations {
			if !chainHolds(chain, op) {
				return nil, ErrInvalid
			}
		}
		next = append(next, grant.take(mask.Operations))
	}
	return next, nil
}

// Both native families fence older readers. Remember the first group, not
// just a flag: a duplicate command still reports its own original effect.
func (p *projection) noteColonyUpgrade(first uint64) {
	if p.firstColonyUpgrade == 0 {
		p.firstColonyUpgrade = first
	}
}

func (p *projection) installToolRights(g *toolRightsGroup, next []grantState) {
	p.noteColonyUpgrade(g.first)
	p.authority = g.receipt.AuthorityVersion
	if g.issue != nil {
		if g.issue.Region.Kind == "service" {
			if p.online.firstGive == 0 {
				p.online.firstGive = g.first
			}
			p.online.grants[g.issue.GrantID] = g.issue.Region.Service
		}
		if g.issue.Region.Kind == "command" && p.firstCommandUpgrade == 0 {
			p.firstCommandUpgrade = g.first
		}
		if g.issue.Region.Kind == "search" && p.firstSearchUpgrade == 0 {
			p.firstSearchUpgrade = g.first
		}
		if g.issue.Region.Kind == "web" && p.firstWebUpgrade == 0 {
			p.firstWebUpgrade = g.first
		}
		if folder := g.issue.Region.Folder; folder.FolderID != (uuid.UUID{}) {
			p.folders[folder.FolderID] = folder
			if p.firstFolderUpgrade == 0 {
				p.firstFolderUpgrade = g.first
			}
		}
		id := g.issue.GrantID
		p.book.accounts[ledger.ScopeKey{Kind: "grant", ID: id}] = budgetAccount{version: 1, configured: true, limits: next[0].limits()}
		// Widen before publishHistory advances coverage; never repair an
		// incomplete maximum with a suffix.
		if m := &p.identities; m.valid(p.through) {
			widenIdentity(&m.grant, id)
			m.checksum = m.sum()
		}
	}
	for _, grant := range next {
		p.grants[grant.id()] = grant
	}
	p.pruneScoped()
}

func toolWorkspace(origin ledger.Origin, workspace uuid.UUID) ledger.Resource {
	return ledger.Resource{Kind: "workspace", WorkspaceID: workspace, Binding: ledger.Binding(bindingOf(origin))}
}

func (p *projection) toolAgent(name string) (ledger.Origin, bool) {
	for id, agent := range p.agents {
		if strings.EqualFold(agent.directory, name) {
			return ledger.Origin{AgentID: id, SessionID: agent.session, ContextID: agent.general}, true
		}
	}
	return ledger.Origin{}, false
}

func (s *Service) toolRightsChain(ctx context.Context, reads *historyReadSet, origin ledger.Origin, grant grantState, through uint64) ([]grantRules, error) {
	if grant.agentGrant == nil {
		origin.ContextID = grant.grantee().ContextID
	}
	return s.currentChain(ctx, reads, origin, grant.id(), through)
}

// A mask has no region selector. Even a prefix in a second workspace
// prevents removing this grant's operations from just the requested one.
func toolProjectScope(rule grantRules, sub ledger.ToolRightsSubmission) (matches, spans bool) {
	if sub.WorkspaceID == (uuid.UUID{}) {
		return true, false
	}
	for _, resource := range rule.resources {
		if resource.WorkspaceID != sub.WorkspaceID {
			spans = true
		} else if sub.Right != "checks" || resource.PathPrefix == "" {
			matches = true
		}
	}
	return matches, spans
}

func heldBundle(chain []grantRules, bundle []string) []string {
	var held []string
	for _, operation := range bundle {
		if chainHolds(chain, operation) {
			held = append(held, operation)
		}
	}
	return held
}

func toolRegion(kind string, sub ledger.ToolRightsSubmission) ledger.ToolRightsRegion {
	return ledger.ToolRightsRegion{Kind: kind, WorkspaceID: sub.WorkspaceID, ToolRightsWeb: sub.Web, ToolRightsSearch: sub.Search, Folder: sub.Folder, Service: sub.Service}
}

// toolRightsEffect selects the complete mask before building a single
// commit. Refusals and already-satisfied requests never claim a command ID.
func (s *Service) toolRightsEffect(ctx context.Context, reads *historyReadSet, origin ledger.Origin, sub ledger.ToolRightsSubmission, grantID uuid.UUID) (paidEncoding, ToolRightsOutcome, error) {
	kind, bundle, _ := ledger.ToolRightsBundle(sub.Right)
	region := toolRegion(kind, sub)
	var masks []ledger.ToolRightsMask
	for id, grant := range s.p.grants {
		if grant.grantee().AgentID != sub.AgentID || grant.revoked {
			continue
		}
		if (sub.Action == "give" || sub.Web.Access != "") && (grant.agentGrant == nil || grant.agentGrant.Region != region) {
			continue
		}
		chain, err := s.toolRightsChain(ctx, reads, origin, grant, s.p.through)
		if errors.Is(err, ErrDenied) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		operations := heldBundle(chain, bundle)
		if sub.Action == "give" {
			if len(operations) == len(bundle) {
				return nil, ToolsAlreadyHeld, nil
			}
			continue
		}
		// A replacement can have the very same path but a different ID.
		// Mask every such grant, not just the selector's identity.
		if sub.Folder.Path != "" && !strings.EqualFold(chain[0].region.Folder.Path, sub.Folder.Path) {
			continue
		}
		if kind == "service" && !s.p.online.matchesTake(chain[0].region.Service, sub.Service) {
			continue
		}
		matches, spans := toolProjectScope(chain[0], sub)
		if !matches || len(operations) == 0 {
			continue
		}
		if spans {
			return nil, ToolsGrantSpansProjects, nil
		}
		masks = append(masks, ledger.ToolRightsMask{GrantID: id, Operations: operations})
	}
	version := s.p.authority
	if version == math.MaxInt64 {
		return nil, "", ErrTooLarge
	}
	if sub.Action == "give" {
		if len(s.p.grants) >= s.limits.MaxLiveGrants || len(bundle) > s.limits.MaxGrantOperations {
			return nil, ToolsGrantLimit, nil
		}
		return ledger.RuntimeGrantIssuedV2{GrantID: grantID, ExpectedAuthorityVersion: version, AuthorityVersion: version + 1, Grantee: ledger.ToolRightsGrantee{Scope: "agent", AgentID: sub.AgentID}, Operations: bundle, Region: region}, ToolsGiven, nil
	}
	if len(masks) == 0 {
		return nil, ToolsNotHeld, nil
	}
	slices.SortFunc(masks, func(a, b ledger.ToolRightsMask) int { return slices.Compare(a.GrantID[:], b.GrantID[:]) })
	return ledger.RuntimeGrantRevokedV2{ExpectedAuthorityVersion: version, AuthorityVersion: version + 1, AgentID: sub.AgentID, Grants: masks}, ToolsTaken, nil
}

func toolRightsDrafts(origin ledger.Origin, command ledger.Command, sub ledger.ToolRightsSubmission, effect paidEncoding, version int64) ([]ledger.Draft, error) {
	typ := ledger.TypeRuntimeGrantIssued
	if sub.Action == "take" {
		typ = ledger.TypeRuntimeGrantRevoked
	}
	receipt := ledger.RuntimeToolRightsReceipt{CommandID: command.CommandID, SubmissionSHA256: command.SubmissionSHA256, Submission: sub, Outcome: "applied", AuthorityVersion: version}
	types := []string{ledger.TypeCommand, typ, ledger.TypeRuntimeToolRightsReceipt}
	drafts := make([]ledger.Draft, 3)
	for i, payload := range []paidEncoding{command, effect, receipt} {
		raw, err := payload.Encode()
		if err != nil {
			if i == 1 && sub.Action == "take" {
				if data, e := json.Marshal(effect); e == nil && len(data) > ledger.MaxScopedPayloadBytes {
					return nil, ErrTooLarge
				}
			}
			return nil, err
		}
		drafts[i] = ledger.Draft{Type: types[i], TypeVersion: 1, Actor: ledger.ActorOwner, OperationID: command.CommandID, AgentID: origin.AgentID, ExecutionSessionID: origin.SessionID, ContextID: origin.ContextID, Payload: raw}
	}
	drafts[1].TypeVersion = 2
	return drafts, nil
}

// ChangeToolRights is an owner entrance, deliberately outside all agent and
// context gates. The prefix, command lookup and complete mask are replanned
// together after an unlocked history read or a moved ledger tail.
func (s *Service) ChangeToolRights(ctx context.Context, request ToolRightsChange) (ToolRightsResult, error) {
	if s == nil {
		return ToolRightsResult{}, ErrNotBound
	}
	if !validID(request.CommandID) || request.Agent == "" || request.Right == "command_network" {
		return ToolRightsResult{}, ErrInvalid
	}
	if err := s.enter(ctx); err != nil {
		return ToolRightsResult{}, err
	}
	defer s.active.Done()
	reads := &historyReadSet{}
	grantID := uuid.NewV7()
	var inspected *folderInspection
	s.mu.Lock()
	defer s.mu.Unlock()
	for attempt := 1; ; {
		var inspect bool
		var drafts []ledger.Draft
		var result ToolRightsResult
		var group *toolRightsGroup
		var checks []toolCheck
		err := s.prepareHistoryLocked(ctx, reads, nil, true, func(reads *historyReadSet) error {
			drafts, group, checks, inspect = nil, nil, nil, false
			result = ToolRightsResult{Right: request.Right, WorkspaceID: request.WorkspaceID}
			match, err := s.findCommand(ctx, reads, request.CommandID, 0, s.p.through)
			if err != nil {
				return err
			}
			origin, known := s.p.toolAgent(request.Agent)
			if !known {
				if match.found {
					return ErrCommandMismatch
				}
				result.Outcome = ToolsAgentUnknown
				return nil
			}
			result.AgentID, result.AgentName = origin.AgentID, s.p.agents[origin.AgentID].directory
			sub := ledger.ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: origin.AgentID, Action: request.Action, Right: request.Right, WorkspaceID: request.WorkspaceID, Service: request.Service}
			if request.ConfirmedService != nil && (sub.Action != "give" || sub.Right != "service_read" && sub.Right != "service_change") {
				return ErrInvalid
			}
			if err := selectWeb(request, &sub, &result); err != nil || result.Outcome != "" {
				if match.found {
					return ErrCommandMismatch
				}
				return err
			}
			if request.Search != nil && (sub.Right != "search" || sub.Action != "give") ||
				sub.Right == "search" && (request.FolderPath != "" || request.WorkspaceID != (uuid.UUID{})) {
				return ErrInvalid
			}
			if match.found {
				if sub.Right == "search" && match.rights != nil {
					sub.Search = match.rights.receipt.Submission.Search
					if request.Search != nil && request.Search.Model != "" && request.Search.Model != s.p.paidRoutes[sub.Search.RouteID].Profile.ModelID {
						return ErrCommandMismatch
					}
				}
				if match.rights == nil || !sameToolRequest(match.rights.receipt.Submission, sub, request.FolderPath) {
					return ErrCommandMismatch
				}
				result.Replayed = true
				s.toolRightsResult(&result, match.rights)
				return nil
			}
			if sub.Action == "give" && sub.Web.Access == "all_public" && !request.AllWebsitesConfirmed {
				result.Outcome = ToolsConfirmationRequired
				return nil
			}
			kind, _, _ := ledger.ToolRightsBundle(sub.Right)
			if kind == "service" {
				if err := s.confirmOnline(sub, request.ConfirmedService, &result); err != nil || result.Outcome != "" {
					return err
				}
			}
			if kind == "folder" {
				if sub.WorkspaceID != (uuid.UUID{}) || sub.Action != "give" && sub.Action != "take" {
					return ErrInvalid
				}
				if sub.Action == "give" && inspected == nil {
					inspect = true
					return nil
				}
				if err := s.selectFolder(ctx, reads, origin, &sub, request.FolderPath, inspected, &result); err != nil || result.Outcome != "" {
					return err
				}
			} else if request.FolderPath != "" {
				return ErrInvalid
			}
			if sub.Right == "search" && sub.Action == "give" {
				if err := s.selectSearch(request.Search, &sub, &result); err != nil || result.Outcome != "" {
					return err
				}
			}
			digest, err := sub.Digest()
			if err != nil {
				return ErrInvalid
			}
			command := ledger.Command{CommandID: request.CommandID, SubmissionSHA256: digest}
			if sub.WorkspaceID != (uuid.UUID{}) {
				ok, err := s.registeredResource(ctx, reads, toolWorkspace(origin, sub.WorkspaceID), s.p.through)
				if err != nil {
					return err
				}
				if !ok {
					result.Outcome = ToolsProjectUnknown
					return nil
				}
			}
			effect, outcome, err := s.toolRightsEffect(ctx, reads, origin, sub, grantID)
			if err != nil || effect == nil {
				result.Outcome = outcome
				return err
			}
			drafts, err = toolRightsDrafts(origin, command, sub, effect, s.p.authority+1)
			if errors.Is(err, ErrTooLarge) {
				result.Outcome = ToolsTooManyGrants
				return nil
			}
			if err != nil {
				return err
			}
			if s.deps.beforeSubmit != nil {
				drafts = s.deps.beforeSubmit(drafts)
			}
			group, err = decodeToolRightsFamily(drafts, s.p.through+1)
			if err != nil {
				return err
			}
			if group == nil || group.command != command || group.receipt.Submission != sub || group.take != nil && !sameScopedValue(group.take, effect) || group.issue != nil && group.issue.GrantID != grantID {
				return ErrInvalid
			}
			if err := s.guardLauncherMatch(ctx, reads, commandMatch{command: command, rights: group}, s.p.through); err != nil {
				return err
			}
			if err := s.loopEffectAvailable(ctx, reads, request.CommandID, s.p.through); err != nil {
				return err
			}
			if _, err := s.planToolRights(ctx, reads, group); err != nil {
				return err
			}
			result.ToolRightsCoverage = s.changeCoverage(group)
			if group.take != nil && sub.Right == "read" {
				checks, err = s.checksBeforeTake(ctx, reads, group)
			}
			return err
		})
		if err != nil {
			return ToolRightsResult{}, err
		}
		if inspect {
			// Resolve once, after the lost-reply lookup. Re-enter the whole
			// decision at the current prefix, including command and ID checks.
			s.mu.Unlock()
			inspected = s.inspectFolder(request.FolderPath)
			s.mu.Lock()
			continue
		}
		if drafts == nil {
			return result, nil
		}
		ack, err := s.store.SubmitAt(ctx, s.p.through, drafts[0], drafts[1:])
		if errors.Is(err, ledgerstore.ErrTailMoved) {
			if attempt == tailAttempts {
				return ToolRightsResult{}, &BusyError{Reason: "ledger_tail"}
			}
			attempt++
			continue
		}
		if err != nil {
			if errors.Is(err, appender.ErrUncertain) || errors.Is(err, appender.ErrPoisoned) {
				s.poisoned = true
			}
			if errors.Is(err, ledgerstore.ErrCommandMismatch) {
				err = ErrCommandMismatch
			}
			return ToolRightsResult{}, err
		}
		if s.deps.afterScopedSubmit != nil {
			s.deps.afterScopedSubmit()
		}
		if err := s.acknowledgeLocked(max(s.p.through, ack.Last)); err != nil {
			return ToolRightsResult{}, err
		}
		match, err := s.findCommand(context.Background(), nil, request.CommandID, ack.First-1, ack.Last)
		if err != nil {
			return ToolRightsResult{}, err
		}
		if match.rights == nil || match.command != group.command {
			s.poisoned = true
			return ToolRightsResult{}, ErrIntegrity
		}
		s.toolRightsResult(&result, match.rights)
		if group.take != nil {
			result.CommandStopped = s.stopUnauthorizedCommandLocked(group.origin.AgentID)
		}
		for _, check := range checks {
			allowed, err := s.anyPermission(context.Background(), nil, check.origin, "checks.run", toolWorkspace(check.origin, check.workspace), s.p.through)
			if err != nil {
				return ToolRightsResult{}, err
			}
			if !allowed {
				result.ChecksStopped = append(result.ChecksStopped, ToolChecksStopped{WorkspaceID: check.workspace, ContextID: check.origin.ContextID, Title: s.toolTitle(bindingOf(check.origin))})
			}
		}
		return result, nil
	}
}

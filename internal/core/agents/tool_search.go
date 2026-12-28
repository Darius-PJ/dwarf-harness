package agents

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

func searchProfile(p ledger.Profile) bool { return p.UsageSchema == providers.OpenAISearchSchema }

// Price the fixed request shape even when there are no websites to search.
// The compiler and the installed tariff, not the display, determine the fee.
func searchPrice(profile ledger.Profile) (hold, fee int64, err error) {
	p := providerProfile(profile)
	var inputs []string
	for _, rate := range p.Tariff.Rates {
		if strings.HasPrefix(rate.Class, "input.") {
			inputs = append(inputs, rate.Class)
		}
	}
	cs, hold, err := providers.BoundHistorical(p, 1024, inputs)
	if err != nil || len(cs) != 3 {
		return 0, 0, ErrUnavailable
	}
	fee, err = providers.Maximum(cs[2:])
	return hold, fee, err
}

func (s *Service) selectSearch(selector *ToolSearchSelector, sub *ledger.ToolRightsSubmission, result *ToolRightsResult) error {
	var routes []ledger.RuntimePaidRouteConfigured
	var models []string
	for _, route := range s.p.paidRoutes {
		if !searchProfile(route.Profile) {
			continue
		}
		models = append(models, route.Profile.ModelID)
		if selector == nil || selector.Model == "" || selector.Model == route.Profile.ModelID {
			routes = append(routes, route)
		}
	}
	if len(models) == 0 {
		result.Outcome = ToolsSearchRouteMissing
		return nil
	}
	// A disabled route may be the only match. Never break an account tie
	// by iteration order, route ID, or the clock at the time of the give.
	prefer := func(matches func(ledger.RuntimePaidRouteConfigured) bool) {
		if len(routes) > 1 && slices.ContainsFunc(routes, matches) {
			routes = slices.DeleteFunc(routes, func(r ledger.RuntimePaidRouteConfigured) bool { return !matches(r) })
		}
	}
	prefer(func(r ledger.RuntimePaidRouteConfigured) bool { return r.Enabled })
	if s.loop != nil {
		prefer(func(r ledger.RuntimePaidRouteConfigured) bool {
			for b, setting := range s.loop.settings {
				if b.AgentID == sub.AgentID && setting.CredentialScopeID == r.CredentialScopeID {
					return true
				}
			}
			return false
		})
	}
	if len(routes) != 1 {
		slices.Sort(models)
		result.Candidates, result.Outcome = slices.Compact(models), ToolsSearchRouteChoice
		return nil
	}
	route := routes[0]
	for _, grant := range s.p.grants {
		r := grant.rules()
		if r.grantee.AgentID == sub.AgentID && r.region.Kind == "search" && !r.revoked && r.holds("web.search") && r.region.RouteID != route.RouteID {
			p := s.p.paidRoutes[r.region.RouteID].Profile
			result.Provider, result.Model, result.Outcome = p.Provider, p.ModelID, ToolsSearchRouteHeld
			return nil
		}
	}
	sub.Search.RouteID = route.RouteID
	result.Provider, result.Model = route.Profile.Provider, route.Profile.ModelID
	var err error
	result.HoldMicros, result.FeeMicros, err = searchPrice(route.Profile)
	return err
}

func (s *Service) searchGrant(ctx context.Context, reads *historyReadSet, origin ledger.Origin, route uuid.UUID, through uint64) (grantRules, error) {
	for _, id := range s.ownGrantIDs(origin) {
		g := s.p.grants[id].agentGrant
		if g == nil || g.Region.Kind != "search" || route != (uuid.UUID{}) && route != g.Region.RouteID {
			continue
		}
		chain, err := s.currentChain(ctx, reads, origin, id, through)
		if errors.Is(err, ErrDenied) {
			continue
		}
		if err != nil {
			return grantRules{}, err
		}
		if chainHolds(chain, "web.search") {
			return chain[0], s.checkBoundTask(ctx, reads, origin, through)
		}
	}
	return grantRules{}, ErrDenied
}

// Prepare, admission, intent and replay share the same grant-to-route join.
// A search grant authorizes the tool, never a model call or a spend scope.
func (s *Service) paidGrantChain(ctx context.Context, reads *historyReadSet, a paidAttempt, through uint64) ([]grantRules, error) {
	p := a.admission
	modelRoute := p.RouteID
	if searchProfile(s.p.paidRoutes[p.RouteID].Profile) {
		command := a.receipt.CommandID
		// guardPromisedCommand permits ownerless earlier-family histories.
		// A search is newer than the owner: it always needs a sourced tool.
		owner, err := s.loadContinuation(ctx, reads, p.ParentTurnID, through)
		if err != nil {
			return nil, err
		}
		var start ledger.RuntimeToolStarted
		for _, pending := range owner.Snapshot.Pending {
			if pending.Kind != "tool" || pending.CommandID != command {
				continue
			}
			tool, ok := s.p.loopTools[pending.ID]
			if !ok || tool.origin != a.origin || int64(tool.sequence) != pending.SourceSequence {
				return nil, ErrDenied
			}
			start = tool.start
			break
		}
		if start.Operation != "web.search" || start.EffectCommandID != command || start.ParentTurnID != p.ParentTurnID {
			return nil, ErrDenied
		}
		if err := s.guardPromisedCommand(ctx, reads, a.origin, command, through); err != nil {
			return nil, err
		}
		source, found, err := s.loadPaid(ctx, reads, start.AttemptID, through, ledger.Digest{})
		if err != nil {
			return nil, err
		}
		if !found || source.origin != a.origin || source.admission.ParentTurnID != p.ParentTurnID || source.admission.GrantID != p.GrantID || searchProfile(source.profile) {
			return nil, ErrDenied
		}
		if _, err := s.searchGrant(ctx, reads, a.origin, p.RouteID, through); err != nil {
			return nil, err
		}
		modelRoute = source.admission.RouteID
	}
	return s.authorize(ctx, reads, a.origin, p.GrantID, "model.call", []ledger.Resource{{Kind: "external", ResourceKey: "paid-route/" + modelRoute.String()}}, nil, 0, through)
}

type searchRequest struct {
	command, grant, route uuid.UUID
	query                 string
	domains               []string    // nil only for all public websites
	sites                 []uuid.UUID // grants that supplied the filter; never sent
	skipped               int
}

func (s *Service) searchSites(ctx context.Context, reads *historyReadSet, origin ledger.Origin) (searchRequest, error) {
	selection := searchRequest{domains: []string{}}
	for _, id := range s.ownGrantIDs(origin) {
		g := s.p.grants[id].agentGrant
		if g == nil || g.Region.Kind != "web" {
			continue
		}
		err := s.authorizeWeb(ctx, reads, origin, id, nil, s.p.through)
		if errors.Is(err, ErrDenied) {
			continue
		}
		if err != nil {
			return searchRequest{}, err
		}
		if g.Region.Access == "all_public" {
			return searchRequest{sites: []uuid.UUID{id}}, nil
		}
		host := g.Region.Origin.Host
		if host == "localhost" || net.ParseIP(host) != nil {
			selection.skipped++
			continue
		}
		selection.sites = append(selection.sites, id)
		selection.domains = append(selection.domains, host)
	}
	slices.Sort(selection.domains)
	selection.domains = slices.Compact(selection.domains)
	return selection, nil
}

func (s *Service) checkSearchRights(ctx context.Context, reads *historyReadSet, origin ledger.Origin, req *searchRequest) error {
	grant, err := s.searchGrant(ctx, reads, origin, req.route, s.p.through)
	if err != nil {
		return err
	}
	if grant.id != req.grant {
		return ErrDenied
	}
	for _, id := range req.sites {
		if err := s.authorizeWeb(ctx, reads, origin, id, nil, s.p.through); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) checkSearchRequest(ctx context.Context, reads *historyReadSet, origin ledger.Origin, req *searchRequest) error {
	if err := s.checkSearchRights(ctx, reads, origin, req); err != nil {
		return err
	}
	now, err := s.searchSites(ctx, reads, origin)
	if err != nil {
		return err
	}
	if (now.domains == nil) != (req.domains == nil) || !slices.Equal(now.domains, req.domains) {
		return ErrDenied
	}
	return nil
}

type loopWebSearch struct {
	request           searchRequest
	input             AnthropicInput
	dispatch, observe uuid.UUID
	observed          *ObservedPaidCall
	refusal           *modelToolCorrection
	hold              int64
}

func (s *Service) selectSearchGrant(t *loopTurn, inv *loopInvocation) error {
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	g, err := queryHistory(t.ctx, s, &ids, func(reads *historyReadSet) (grantRules, error) {
		return s.searchGrant(t.ctx, reads, t.origin, uuid.UUID{}, s.p.through)
	})
	inv.grant = g.id
	return err
}

func searchFailure(code, cause string) *modelToolCorrection {
	return &modelToolCorrection{Code: code, Web: &webFailure{Cause: cause}}
}

func (s *Service) planSearch(t *loopTurn, inv *loopInvocation) (*loopWebSearch, error) {
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	call, err := queryHistory(t.ctx, s, &ids, func(reads *historyReadSet) (*loopWebSearch, error) {
		grant, err := s.searchGrant(t.ctx, reads, t.origin, uuid.UUID{}, s.p.through)
		if err != nil {
			return nil, err
		}
		if grant.id != inv.grant {
			return nil, ErrDenied
		}
		req, err := s.searchSites(t.ctx, reads, t.origin)
		if err != nil {
			return nil, err
		}
		req.query, req.command, req.grant, req.route = inv.normalized.searchQuery, inv.effectID, grant.id, grant.region.RouteID
		call := &loopWebSearch{request: req}
		if req.domains != nil && len(req.domains) == 0 {
			call.refusal = searchFailure("denied", "search_no_sites")
			return call, nil
		}
		if len(req.domains) > 100 {
			call.refusal = searchFailure("denied", "search_site_limit")
			return call, nil
		}
		route := s.p.paidRoutes[req.route]
		cred := s.loopCredential(LoopContextSettings{CredentialScopeID: route.CredentialScopeID}, route)
		digest, _ := route.Profile.SHA256()
		if !route.Enabled || !searchProfile(route.Profile) || cred == (uuid.UUID{}) || s.p.retiredProfiles[digest] {
			return nil, ErrUnavailable
		}
		source, found, err := s.loadPaid(t.ctx, reads, inv.attempt, s.p.through, ledger.Digest{})
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, ErrIntegrity
		}
		call.input = AnthropicInput{AttemptID: inv.workID, GrantID: source.admission.GrantID, ParentTurnID: t.id, TaskBinding: t.settings.TaskBinding, RouteID: req.route, ExpectedRouteVersion: route.Version, CredentialVersion: cred}
		call.hold, _, err = searchPrice(route.Profile)
		return call, err
	})
	if err == nil {
		call.dispatch, call.observe = uuid.NewV7(), uuid.NewV7()
	}
	return call, err
}

func searchRefusal(err error, hold int64) *modelToolCorrection {
	var busy *BusyError
	var spend *RefusalCause
	var limit *TaskListRefusal
	var code string
	switch {
	case errors.As(err, &busy):
		if busy.Reason != "budget_exposure" && busy.Reason != "paid_violation" {
			return &modelToolCorrection{Code: "busy"}
		}
		code = busy.Reason
	case errors.As(err, &spend) && (spend.Code == "spend_ceiling_missing" || spend.Code == "spend_disabled"):
		code = spend.Code
	case errors.As(err, &limit) && limit.Code == "limit_used":
		code = limit.Code
	case errors.Is(err, ErrDenied), errors.Is(err, ErrNotBound):
		return &modelToolCorrection{Code: "denied"}
	case errors.Is(err, ErrTooLarge):
		return &modelToolCorrection{Code: "too_large"}
	case errors.Is(err, context.Canceled), errors.Is(err, ErrContinuationStale), errors.Is(err, context.DeadlineExceeded):
		return &modelToolCorrection{Code: "unavailable"}
	default:
		return searchFailure("unavailable", "search_route_unavailable")
	}
	return &modelToolCorrection{Code: "denied", Web: &webFailure{Cause: "search_money", Refusal: code, NeededMicros: &hold}}
}

// The first ending, unlike the latest paid state, is immutable across a late
// observation, correction or overrun acknowledgement.
type searchEffect struct {
	attempt paidAttempt
	kind    string
	receipt uint64
}

func (s *Service) searchEffect(ctx context.Context, reads *historyReadSet, tool loopToolState, g *paidGroup, through uint64) (searchEffect, error) {
	if g == nil || g.reserved == nil || originOf(g.ids) != tool.origin || g.turn != tool.start.ParentTurnID || g.command.CommandID != tool.start.EffectCommandID {
		return searchEffect{}, ErrInvalid
	}
	id := g.reserved.AttemptID
	a, found, err := s.loadPaid(ctx, reads, id, through, ledger.Digest{})
	if err != nil {
		return searchEffect{}, err
	}
	if !found || !searchProfile(a.profile) || a.sequence != g.first+1 {
		return searchEffect{}, ErrInvalid
	}
	if !a.ended {
		return searchEffect{attempt: a}, nil
	}
	end, err := foldDirectory(ctx, s, reads, directoryKey{kind: directoryPaid, id: id}, g.first+2, through, directoryReadSelection{Purpose: "search_ending"}, func(end *searchEffect, c ledger.Commit) error {
		if end.receipt != 0 {
			return nil
		}
		for _, record := range c.Records {
			if record.Type != ledger.TypeRuntimePaidResult {
				continue
			}
			result, err := ledger.DecodeRuntimePaidResult(record.Payload)
			if err != nil {
				return err
			}
			if result.AttemptID == id {
				end.kind, end.receipt = result.Kind, c.Last
				break
			}
		}
		return nil
	})
	if err == nil && end.receipt == 0 {
		return searchEffect{}, ErrIntegrity
	}
	end.attempt = a
	return end, err
}

func (s *Service) lookupSearch(t *loopTurn, inv *loopInvocation) (searchEffect, error) {
	ctx := context.Background()
	start := *inv.started.start
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (searchEffect, error) {
		m, err := s.findCommand(ctx, reads, start.EffectCommandID, 0, s.p.through)
		if err != nil || !m.found {
			return searchEffect{}, err
		}
		return s.searchEffect(ctx, reads, loopToolState{origin: t.origin, start: start}, m.paid, s.p.through)
	})
}

// This is also the stop path. It has no access to a dispatch primitive. A
// temporarily busy ending keeps the same observation and command for re-entry.
func (s *Service) endSearch(t *loopTurn, inv *loopInvocation) (searchEffect, error) {
	effect, err := s.lookupSearch(t, inv)
	a := effect.attempt
	if err != nil || a.version == 0 || a.ended {
		return effect, err
	}
	if inv.search == nil {
		inv.search = &loopWebSearch{observe: uuid.NewV7()}
	}
	call := inv.search
	if a.intent != nil && call.observed != nil {
		_, err = s.RecordPaidObservation(context.Background(), PaidObservation{CommandID: call.observe, AttemptID: a.admission.AttemptID, ExpectedVersion: a.version, Observed: call.observed})
	} else {
		_, err = s.ReconcilePaid(context.Background(), PaidReconciliation{CommandID: call.observe, AttemptID: a.admission.AttemptID, ExpectedVersion: a.version})
	}
	if err != nil {
		return searchEffect{}, err
	}
	effect, err = s.lookupSearch(t, inv)
	if err == nil && effect.receipt == 0 {
		return searchEffect{}, ErrIntegrity
	}
	return effect, err
}

func (r *loopRuntime) runSearch(t *loopTurn, inv *loopInvocation) (any, uint64, *modelToolCorrection, error) {
	s := r.service
	prior, err := s.lookupSearch(t, inv)
	if err != nil {
		return nil, 0, nil, recoveryPending(err)
	}
	if prior.attempt.version == 0 {
		call, err := s.planSearch(t, inv)
		if err != nil {
			return nil, 0, searchRefusal(err, 0), ErrUnavailable
		}
		if call.refusal != nil {
			return nil, 0, call.refusal, ErrDenied
		}
		inv.search = call
		prepared, err := s.preparePaid(t.ctx, bindingOf(t.origin), call.input, "openai", &call.request)
		if err != nil {
			if errors.Is(err, session.ErrEligibilityHeld) {
				return nil, 0, nil, err
			}
			return nil, 0, searchRefusal(err, call.hold), ErrUnavailable
		}
		defer prepared.Close()
		agent := &Agent{service: s, ids: submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}}
		_, _, err = agent.AdmitPaid(t.ctx, PaidAdmission{CommandID: inv.effectID, AttemptID: inv.workID, GrantID: call.input.GrantID, ParentTurnID: t.id, TaskBinding: call.input.TaskBinding, Prepared: prepared})
		if err != nil {
			if errors.Is(err, session.ErrEligibilityHeld) {
				return nil, 0, nil, err
			}
			call.refusal = searchRefusal(err, call.hold)
		} else {
			out, err := s.DispatchPaid(t.ctx, PaidDispatch{CommandID: call.dispatch, AttemptID: inv.workID, ExpectedVersion: 1})
			call.observed = out.ObservedPaidCall
			if out.IntentReceipt.CommandID != (uuid.UUID{}) {
				r.mu.Lock()
				t.modelCalls++
				inv.searchCounted = true
				r.mu.Unlock()
			} else if err != nil {
				call.refusal = searchRefusal(err, call.hold)
			}
		}
	}
	end, err := s.endSearch(t, inv)
	if err != nil {
		return nil, 0, nil, recoveryPending(err)
	}
	call := inv.search
	switch end.kind {
	case "unknown":
		c := searchFailure("unknown_effect", "search_unresolved")
		c.Web.NeededMicros = &end.attempt.admission.Quote.MaximumMicros
		return nil, end.receipt, c, errLoopUnknownEffect
	case "usage":
		if call == nil || call.observed == nil || call.observed.search == nil {
			return nil, end.receipt, searchFailure("unavailable", "search_answer_invalid"), ErrUnavailable
		}
		data, err := s.searchResult(t, inv, end.attempt.profile, call.observed.search)
		call.observed = nil
		return data, end.receipt, nil, err
	default:
		if call != nil && call.refusal != nil {
			return nil, end.receipt, call.refusal, ErrUnavailable
		}
		return nil, end.receipt, nil, ErrUnavailable
	}
}

func searchEcho(answer *providers.SearchAnswer, key []byte) bool {
	if answer == nil || len(key) == 0 {
		return false
	}
	for _, row := range answer.Rows {
		// Canonicalization and stripping controls can join bytes that
		// were not adjacent in the provider's original strings.
		address, _ := webread.Parse(row.URL)
		for _, value := range []string{row.URL, row.Title, row.Summary, address.Full(), searchText(row.Title, true), searchText(row.Summary, false)} {
			if bytes.Contains([]byte(value), key) {
				return true
			}
		}
	}
	return false
}

type searchRow struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

type searchData struct {
	Trust       string      `json:"trust"`
	Scope       string      `json:"scope"`
	SummariesBy string      `json:"summaries_by"`
	Searched    int         `json:"searched_sites"`
	Skipped     int         `json:"skipped_sites"`
	Withheld    int         `json:"withheld_results"`
	Sites       []string    `json:"withheld_sites,omitempty"`
	Truncated   bool        `json:"truncated"`
	Results     []searchRow `json:"results"`
}

func searchText(text string, title bool) string {
	text, _ = webread.Text("text/plain", []byte(text), nil)
	limit := 512
	if title {
		limit = 256
		text = strings.Join(strings.Fields(text), " ")
	}
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func (s *Service) searchResult(t *loopTurn, inv *loopInvocation, p ledger.Profile, answer *providers.SearchAnswer) (searchData, error) {
	req := &inv.search.request
	data := searchData{Trust: "untrusted_web", Scope: "listed", SummariesBy: p.Provider + " / " + p.ModelID, Searched: len(req.domains), Skipped: req.skipped, Withheld: answer.Dropped, Results: []searchRow{}}
	if req.domains == nil {
		data.Scope = "all_public"
	}
	sources := make(map[string]bool)
	for _, url := range answer.Sources {
		if a, ok := webread.Parse(url); ok {
			sources[a.Full()] = true
		}
	}
	for _, row := range answer.Rows {
		a, ok := webread.Parse(row.URL)
		url, site := a.Full(), a.Site()
		if !ok || len(url) > 2048 || !sources[url] {
			data.Withheld++
			continue
		}
		delete(sources, url)
		// A local read grant doesn't make this computer searchable.
		// Only the all-public search can return a public address literal.
		if req.domains != nil && net.ParseIP(site.Host) != nil || webread.Local(site) {
			data.Withheld++
			continue
		}
		if _, err := s.webGrant(t.ctx, t.origin, site); err != nil {
			if !errors.Is(err, ErrDenied) && !errors.Is(err, errWebUnlisted) {
				return searchData{}, err
			}
			data.Withheld++
			origin := webread.SiteText(site)
			if len(data.Sites) < 3 && !slices.Contains(data.Sites, origin) && slices.ContainsFunc(req.domains, func(host string) bool { return site.Host == host || strings.HasSuffix(site.Host, "."+host) }) {
				data.Sites = append(data.Sites, origin)
			}
			continue
		}
		inv.webSites = append(inv.webSites, site)
		data.Results = append(data.Results, searchRow{url, searchText(row.Title, true), searchText(row.Summary, false)})
	}
	for int64(len(modelJSON(loopToolEnvelope{Schema: 1, ToolID: inv.id, Status: "ok", Data: data}))) > t.policy.MaxResultBytes {
		if len(data.Results) <= 1 {
			return searchData{}, ErrTooLarge
		}
		data.Results = data.Results[:len(data.Results)-1]
		data.Truncated = true
	}
	return data, nil
}

func (s *Service) searchDisclosure(ctx context.Context, t *loopTurn, inv *loopInvocation) error {
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	var checks []webSiteCheck
	for _, site := range inv.webSites {
		if webread.Local(site) {
			return ErrDenied
		}
		checks = append(checks, webSiteCheck{origin: site})
	}
	_, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (struct{}, error) {
		if inv.search == nil {
			return struct{}{}, ErrDenied
		}
		if err := s.checkSearchRights(ctx, reads, t.origin, &inv.search.request); err != nil {
			return struct{}{}, err
		}
		for _, site := range checks {
			if _, err := s.webGrantLocked(ctx, reads, t.origin, site); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	return err
}

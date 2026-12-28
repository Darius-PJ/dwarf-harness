package agents

import (
	"bytes"
	"context"
	"math/big"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type paidCredentialScope struct {
	version  int64
	provider string
}
type paidAttempt struct {
	admission                         ledger.RuntimePaidReserved
	profile                           ledger.Profile
	origin                            ledger.Origin
	version                           int64
	sequence, resultSequence          uint64
	intent                            *ledger.RuntimePaidDispatchIntent
	result                            *ledger.RuntimePaidResult
	held, ended, fenced, acknowledged bool
	cost                              int64
	state                             string
	receipt                           ledger.RuntimePaidReceipt
	receiptSequence                   uint64
	evidence                          map[ledger.Digest]uint64
}
type paidPlan struct {
	route                 *ledger.RuntimePaidRouteConfigured
	credential            *ledger.RuntimeCredentialChanged
	spend                 *ledger.RuntimeSpendConfigured
	attempt               *paidAttempt
	prior                 paidAttempt
	listSettled, listHeld *big.Int
	paid                  map[ledger.PaidScope]paidAccount
	local                 map[ledger.ScopeKey]budgetAccount
	grants                []grantState
	tasks                 []scopedTaskState
	observed              int64
	period                string
	retired               ledger.Digest
}

func (p *projection) installPaid(plan paidPlan) {
	if v := plan.route; v != nil {
		p.paidRoutes[v.RouteID] = *v
		digest, _ := v.Profile.SHA256()
		tariff, _ := v.Profile.TariffSHA256()
		p.paidCapabilities[v.Profile.CapabilityVersion] = digest
		p.paidTariffs[v.Profile.TariffVersion] = tariff
	}
	if v := plan.credential; v != nil {
		p.paidCredentialScopes[v.ScopeID] = paidCredentialScope{v.Version, v.Provider}
		if v.Action == "bind" {
			p.paidCredentials[v.CredentialVersion] = *v
			if bytes.Compare(v.CredentialVersion[:], p.maxCredentialVersion[:]) > 0 {
				p.maxCredentialVersion = v.CredentialVersion
			}
		} else {
			delete(p.paidCredentials, v.CredentialVersion)
		}
		if v.RevokePreviousVersion != (uuid.UUID{}) {
			delete(p.paidCredentials, v.RevokePreviousVersion)
		}
	}
	if v := plan.spend; v != nil && v.Scope.Kind == "colony" && p.book.paidPeriodKind == "" {
		p.book.paidPeriodKind = v.Terms.PeriodKind
	}
	for scope, account := range plan.paid {
		p.book.paid[scope] = account
	}
	p.book.install(plan.local)
	for _, grant := range plan.grants {
		p.grants[grant.id()] = grant
	}
	for _, task := range plan.tasks {
		p.tasks[task.record.TaskID] = task
	}
	if plan.observed > 0 {
		p.reviewFloor = max(p.reviewFloor, plan.observed)
		p.book.paidObserved = max(p.book.paidObserved, plan.observed)
	}
	if p.book.paidObserved > 0 {
		p.book.paidPeriod = paidPeriod(p.book.paidPeriodKind, p.book.paidObserved)
	}
	if plan.retired != (ledger.Digest{}) {
		p.retiredProfiles[plan.retired] = true
	}
	if v := plan.attempt; v != nil {
		id := v.admission.AttemptID
		p.paidAttempts[id] = *v
		if bytes.Compare(id[:], p.maxAttempt[:]) > 0 {
			p.maxAttempt = id
		}
		parent := v.admission.ParentTurnID
		if plan.listSettled != nil {
			run := p.taskLists[v.origin.AgentID]
			run.settled, run.held = plan.listSettled, plan.listHeld
			p.taskLists[v.origin.AgentID] = run
		}
		if v.intent != nil && plan.prior.intent == nil {
			if turn, ok := p.loopTurns[parent]; ok && turn.origin == v.origin && p.dispatchedInputs[v.origin].turn != parent {
				p.dispatchedInputs[v.origin] = loopDispatchedInput{turn: parent, input: turn.bound.InputObject, sequence: v.receiptSequence - 1}
			}
		}
		if plan.prior.version == 0 {
			p.paidChildren[parent]++
		}
		if !plan.prior.ended && v.ended {
			p.paidChildren[parent]--
		}
		if p.paidChildren[parent] == 0 {
			delete(p.paidChildren, parent)
		}
	}
	p.prunePaid()
	p.pruneScoped()
}

// Unresolved holds and fences never evict. Settled results are merely a bounded
// hot set; their absence is never proof that an identity is new.
func (p *projection) prunePaid() {
	hot := []uuid.UUID{}
	for id, a := range p.paidAttempts {
		if !a.held && !a.fenced {
			hot = append(hot, id)
		}
	}
	slices.SortFunc(hot, func(a, b uuid.UUID) int {
		x, y := p.paidAttempts[a].receiptSequence, p.paidAttempts[b].receiptSequence
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return bytes.Compare(a[:], b[:])
	})
	if len(hot) > p.paidHotLimit {
		for _, id := range hot[:len(hot)-p.paidHotLimit] {
			delete(p.paidAttempts, id)
		}
	}
	for scope, a := range p.book.paid {
		if a.version == 0 && paidInteger(a.held).Sign() == 0 && a.fences == 0 {
			delete(p.book.paid, scope)
		}
	}
}

func (s *Service) credentialVersionExists(ctx context.Context, reads *historyReadSet, id uuid.UUID, through uint64) (bool, error) {
	if bytes.Compare(id[:], s.p.maxCredentialVersion[:]) > 0 {
		return false, nil
	}
	return readHistory(ctx, reads, 0, through, credentialHistoryKey{id}, func(ctx context.Context) (bool, error) {
		found := false
		err := s.scan(ctx, 0, through, func(c ledger.Commit) error {
			for _, r := range c.Records {
				if r.Type != ledger.TypeRuntimeCredentialChanged {
					continue
				}
				v, err := ledger.DecodeRuntimeCredentialChanged(r.Payload)
				if err != nil {
					return err
				}
				found = found || v.Action == "bind" && v.CredentialVersion == id
			}
			return nil
		})
		return found, err
	})
}

// loadPaid folds one attempt's ordered occurrences and its exact admission
// route version. Missing directory metadata retains the original history scan;
// neither path reads objects or re-authorizes an accepted fact.
func (s *Service) loadPaid(ctx context.Context, reads *historyReadSet, id uuid.UUID, through uint64, evidence ledger.Digest) (paidAttempt, bool, error) {
	if bytes.Compare(id[:], s.p.maxAttempt[:]) > 0 {
		return paidAttempt{}, false, nil
	}
	if a, ok := s.p.paidAttempts[id]; ok {
		if evidence != (ledger.Digest{}) && a.evidence[evidence] != 0 {
			return a, true, ErrNoEffect
		}
		return a, true, nil
	}
	var a paidAttempt
	routes := map[uuid.UUID]ledger.RuntimePaidRouteConfigured{}
	visit := func(c ledger.Commit) error {
		_, _, _, g, _, _, _, _, err := decodeFamily(draftsOf(c), c.First)
		if err != nil || g == nil {
			return err
		}
		if g.route != nil {
			routes[g.route.RouteID] = *g.route
		}
		if v := g.reserved; v != nil && v.AttemptID == id {
			route, found := routes[v.RouteID]
			digest, digestErr := route.Profile.SHA256()
			if !found || route.Version != v.RouteVersion || digestErr != nil || digest != v.ProfileSHA256 {
				return ErrIntegrity
			}
			a = paidAttempt{admission: *v, profile: route.Profile, origin: originOf(g.ids), version: 1, sequence: c.First + 1, held: true, state: "reserved"}
		}
		if a.version == 0 || g.receipt.AttemptID != id {
			return nil
		}
		if g.intent != nil {
			a.intent, a.version, a.state = g.intent, g.intent.Version, "sent"
		}
		if g.result != nil {
			a, err = paidResultState(a, *g.result, c.First+1, g.receipt.Outcome)
			if err != nil {
				return err
			}
		}
		if g.acknowledgement != nil {
			a.version, a.fenced, a.acknowledged = g.acknowledgement.Version, false, true
		}
		a.receipt, a.receiptSequence = g.receipt, c.Last
		return nil
	}
	var err error
	rows, hit, err := s.history.occurrences(directoryKey{kind: directoryPaid, id: id}, 0, through)
	if err != nil {
		return a, false, err
	}
	if hit && len(rows) != 0 {
		admission := rows[0]
		routeRows, routeHit, routeErr := s.history.occurrences(directoryKey{kind: directoryRoute, id: admission.link, version: int64(admission.linkSequence)}, 0, admission.first-1)
		if routeErr != nil {
			return a, false, routeErr
		}
		if !routeHit || len(routeRows) != 1 {
			hit = false
		} else {
			var c ledger.Commit
			c, err = s.directoryCommit(ctx, reads, routeRows[0], through)
			if err == nil {
				err = visit(c)
			}
			for _, row := range rows {
				if err != nil {
					break
				}
				c, err = s.directoryCommit(ctx, reads, row, through)
				if err == nil {
					err = visit(c)
				}
			}
		}
	}
	if !hit {
		var value historyPaidValue
		value, err = readHistory(ctx, reads, 0, through, paidHistoryKey{id}, func(ctx context.Context) (historyPaidValue, error) {
			if err := s.scan(ctx, 0, through, visit); err != nil {
				return historyPaidValue{}, err
			}
			return encodeHistoryPaid(a)
		})
		if err == nil {
			a, err = decodeHistoryPaid(value)
		}
	}
	if err == nil && evidence != (ledger.Digest{}) && a.evidence[evidence] != 0 {
		err = ErrNoEffect
	}
	return a, a.version != 0, err
}

// visitPaidHistory is the single historical money reducer. The caller selects
// admissions only; later results always apply to those original attempts.
func visitPaidHistory(c ledger.Commit, attempts map[uuid.UUID]paidAttempt, routes map[uuid.UUID]ledger.Profile, selectAdmission func(ledger.RuntimePaidReserved, ledger.Origin) (bool, error)) error {
	_, _, _, g, _, _, _, _, err := decodeFamily(draftsOf(c), c.First)
	if err != nil || g == nil {
		return err
	}
	if g.route != nil {
		routes[g.route.RouteID] = g.route.Profile
	}
	if v := g.reserved; v != nil {
		selected, err := selectAdmission(*v, originOf(g.ids))
		if err != nil {
			return err
		}
		if selected {
			attempts[v.AttemptID] = paidAttempt{admission: *v, profile: routes[v.RouteID], origin: originOf(g.ids), version: 1, held: true, state: "reserved"}
		}
	}
	a, found := attempts[g.receipt.AttemptID]
	if !found {
		return nil
	}
	if g.intent != nil {
		a.intent, a.version = g.intent, g.intent.Version
	}
	if g.result != nil {
		a, err = paidResultState(a, *g.result, c.First+1, g.receipt.Outcome)
		if err != nil {
			return err
		}
	}
	if g.acknowledgement != nil {
		a.version, a.fenced, a.acknowledged = g.acknowledgement.Version, false, true
	}
	attempts[g.receipt.AttemptID] = a
	return nil
}

// Historical period queries and first enrollment rebuild one selected scope in
// one cold pass. This operation-local map is never installed as a history index.
func (s *Service) paidHistoryTotal(ctx context.Context, reads *historyReadSet, scope ledger.PaidScope, period string, origin *ledger.Origin, through uint64) (*big.Int, *big.Int, bool, error) {
	type totalValue struct {
		Settled, Held *big.Int
		Found         bool
	}
	// Copy an optional origin so the resolver never borrows a caller's pointer.
	selection := paidTotalHistoryKey{Scope: scope, Period: period, Filtered: origin != nil}
	if origin != nil {
		selection.Origin = *origin
	}
	value, err := readHistory(ctx, reads, 0, through, selection, func(ctx context.Context) (totalValue, error) {
		attempts := map[uuid.UUID]paidAttempt{}
		routes := map[uuid.UUID]ledger.Profile{}
		err := s.scan(ctx, 0, through, func(c ledger.Commit) error {
			return visitPaidHistory(c, attempts, routes, func(v ledger.RuntimePaidReserved, origin ledger.Origin) (bool, error) {
				return slices.Contains(v.Scopes, scope) && (!selection.Filtered || selection.Origin == origin), nil
			})
		})
		settled, held := new(big.Int), new(big.Int)
		for _, a := range attempts {
			if a.admission.AdmissionPeriod == period {
				settled.Add(settled, big.NewInt(a.cost))
			}
			if a.held {
				held.Add(held, big.NewInt(a.admission.Quote.MaximumMicros))
			}
		}
		return totalValue{settled, held, len(attempts) != 0}, err
	})
	return value.Settled, value.Held, value.Found, err
}

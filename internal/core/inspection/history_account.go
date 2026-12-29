package inspection

import (
	"fmt"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type route struct {
	version int64
	digest  ledger.Digest
	class   string
}

type payment struct {
	row              launcher.TimelineRow
	pending          bool // reservation selected and provisionally counted
	counted          int64
	version, maximum int64
	search           uuid.UUID
}

// A reservation is not a charge. Only open holds need to survive the next
// commit; corrections describe their replacement, not another debit.
func (q *Query) moneyRow(record ledger.Record, r *launcher.TimelineRow) (bool, error) {
	s := q.recent
	switch record.Type {
	case ledger.TypeRuntimePaidRouteConfigured:
		p, err := ledger.DecodeRuntimePaidRouteConfigured(record.Payload)
		if err != nil {
			return false, err
		}
		if old, ok := s.routes[p.RouteID]; ok && old.version != p.ExpectedVersion {
			return false, fail("inspection_inconsistent")
		}
		digest, err := p.Profile.SHA256()
		if err != nil {
			return false, err
		}
		v := route{version: p.Version, digest: digest}
		if s.owner != nil {
			v.class = "model"
			if s.owner.TimelineSearch(p.Profile) {
				v.class = "search"
			}
		}
		s.routes[p.RouteID] = v
		r.Purpose = v.class
	case ledger.TypeRuntimePaidReserved:
		p, err := ledger.DecodeRuntimePaidReserved(record.Payload)
		if err != nil {
			return false, err
		}
		if err := inherit(r, launcher.TimelineRow{TurnID: p.ParentTurnID}); err != nil {
			return false, err
		}
		if s.paid[p.AttemptID] != nil {
			return false, fail("inspection_inconsistent")
		}
		if route, ok := s.routes[p.RouteID]; ok {
			if route.version != p.RouteVersion || route.digest != p.ProfileSHA256 {
				return false, fail("inspection_inconsistent")
			}
			r.Purpose = route.class
		} else {
			r.Join = "route"
		}
		r.AttemptID, r.Status = p.AttemptID, "reserved"
		a := &payment{row: *r, version: p.Version, maximum: p.Quote.MaximumMicros}
		if call := s.byEffect(record.OperationID); call != nil {
			if call.Start.Operation != "web.search" || !call.sameOrigin(*r) || r.Purpose == "model" {
				return false, fail("inspection_inconsistent")
			}
			a.search = call.Start.ToolID
		}
		s.paid[p.AttemptID] = a
		r.Facts = &launcher.TimelineFacts{Money: &launcher.TimelineMoney{Micros: fmt.Sprint(a.maximum)}}
	case ledger.TypeRuntimePaidDispatchIntent:
		p, err := ledger.DecodeRuntimePaidDispatchIntent(record.Payload)
		if err != nil {
			return false, err
		}
		r.AttemptID, r.Status = p.AttemptID, "intent"
		a := s.paid[p.AttemptID]
		if a == nil {
			r.Join = "reservation"
			return false, nil
		}
		if a.version != p.ExpectedVersion || inherit(r, a.row) != nil {
			return false, fail("inspection_inconsistent")
		}
		a.version = p.Version
		return true, nil
	case ledger.TypeRuntimePaidResult:
		p, err := ledger.DecodeRuntimePaidResult(record.Payload)
		if err != nil {
			return false, err
		}
		r.AttemptID, r.Status, r.Reason = p.AttemptID, p.Kind, p.ErrorClass
		money := &launcher.TimelineMoney{BoundViolation: p.BoundViolation}
		r.Facts = &launcher.TimelineFacts{Money: money}
		if p.CostMicros != nil {
			money.Micros = fmt.Sprint(*p.CostMicros)
		}
		if p.Kind == "correction" {
			if p.PreviousResultSequence >= r.Sequence {
				return false, fail("inspection_inconsistent")
			}
			r.SourceSequence = p.PreviousResultSequence
			return false, nil
		}
		a := s.paid[p.AttemptID]
		if a == nil {
			r.Join = "reservation"
			return false, nil
		}
		if a.version != p.ExpectedVersion || inherit(r, a.row) != nil {
			return false, fail("inspection_inconsistent")
		}
		r.SourceSequence = a.row.Sequence
		if p.Kind == "unknown" || p.Kind == "released_unsent" {
			money.Micros = fmt.Sprint(a.maximum)
		}
		if call := s.calls[a.search]; call != nil && call.receipt == 0 {
			rec := q.commit.Records[len(q.commit.Records)-1]
			if rec.Type != ledger.TypeRuntimePaidReceipt || rec.Seq != record.Seq+1 || rec.OperationID != record.OperationID {
				return false, fail("inspection_inconsistent")
			}
			receipt, err := ledger.DecodeRuntimePaidReceipt(rec.Payload)
			if err != nil || receipt.AttemptID != p.AttemptID || receipt.Version != p.Version || receipt.CommandID != rec.OperationID {
				return false, fail("inspection_inconsistent")
			}
			call.receipt, call.SearchOutcome, call.SearchMaximum = int64(rec.Seq), p.Kind, a.maximum
		}
		if p.Kind == "unknown" {
			// The result now reports the hold. Keep its financial join for
			// later resolution, but don't display the reservation as well.
			a.pending = false
			a.version = p.Version
		} else {
			delete(s.paid, p.AttemptID)
		}
	}
	return false, nil
}

type serviceCause struct {
	key     ledger.Digest
	version int64
	spec    ledger.ServiceCauseSpec
}

func serviceFacts(r *launcher.TimelineRow, cause ledger.ServiceCauseSpec) {
	if r.Kind == ledger.TypeRuntimeServiceObserved {
		// Evidence about a cause is not itself a change in that cause.
		r.Facts = &launcher.TimelineFacts{Service: &launcher.TimelineService{Provider: cause.Provider, Cause: cause.Code}}
		return
	}
	r.Reason = cause.Code
	if cause.Provider != "" {
		r.Facts = &launcher.TimelineFacts{Service: &launcher.TimelineService{Provider: cause.Provider}}
	}
}

func (q *Query) serviceRow(record ledger.Record, r *launcher.TimelineRow) (bool, error) {
	s := q.recent
	var cause uuid.UUID
	switch record.Type {
	case ledger.TypeRuntimeServiceObserved:
		p, err := ledger.DecodeRuntimeServiceObserved(record.Payload)
		if err != nil {
			return false, err
		}
		origin := launcher.TimelineRow{AgentID: p.AgentID, TurnID: p.Source.TurnID}
		if o := p.Source.Origin; o != nil {
			origin.SessionID, origin.ContextID = o.SessionID, o.ContextID
		}
		if err := inherit(r, origin); err != nil {
			return false, err
		}
		r.Status, r.Reason = p.Source.Kind, p.Source.Reason
		// Match the cause reader's source, not the observation writer.
		r.ObservationID, r.AttemptID, r.OperationID = p.ObservationID, p.Source.AttemptID, p.Source.CommandID
		if p.Cause != nil {
			serviceFacts(r, *p.Cause)
			return false, nil
		}
		if p.CauseID == (uuid.UUID{}) {
			return p.CompletionPermitsObject != nil, nil
		}
		cause = p.CauseID
	case ledger.TypeRuntimeServiceCauseChanged:
		p, err := ledger.DecodeRuntimeServiceCauseChanged(record.Payload)
		if err != nil {
			return false, err
		}
		prior := s.causes[p.CauseID]
		if prior.version != p.ExpectedVersion || prior.version != 0 && prior.key != p.CauseKey {
			return false, fail("inspection_inconsistent")
		}
		s.causes[p.CauseID] = serviceCause{p.CauseKey, p.Version, p.Cause}
		r.Status, cause = p.Condition, p.CauseID
	case ledger.TypeRuntimeServiceAgentChanged:
		p, err := ledger.DecodeRuntimeServiceAgentChanged(record.Payload)
		if err != nil {
			return false, err
		}
		if err := inherit(r, launcher.TimelineRow{AgentID: p.AgentID}); err != nil {
			return false, err
		}
		member := [2]uuid.UUID{p.AgentID, p.CauseID}
		if s.members[member] != p.ExpectedVersion {
			return false, fail("inspection_inconsistent")
		}
		s.members[member] = p.Version
		r.Status, cause = p.Phase, p.CauseID
	case ledger.TypeRuntimeServiceOutageNotice:
		p, err := ledger.DecodeRuntimeServiceOutageNotice(record.Payload)
		if err != nil {
			return false, err
		}
		if p.MemberSourceSequence < int64(q.commit.First) || p.MemberSourceSequence >= r.Sequence {
			return false, fail("inspection_inconsistent")
		}
		member := q.commit.Records[p.MemberSourceSequence-int64(q.commit.First)]
		m, err := ledger.DecodeRuntimeServiceAgentChanged(member.Payload)
		if err != nil || member.Type != ledger.TypeRuntimeServiceAgentChanged || p.CauseID != m.CauseID || p.OutageID != m.OutageID ||
			p.Edge == "began" && m.Phase != "lost" || p.Edge == "ended" && m.Phase != "restored" {
			return false, fail("inspection_inconsistent")
		}
		if err := inherit(r, launcher.TimelineRow{AgentID: m.AgentID}); err != nil {
			return false, err
		}
		r.Status, r.SourceSequence, cause = p.Edge, p.MemberSourceSequence, p.CauseID
	}
	if v, ok := s.causes[cause]; ok {
		serviceFacts(r, v.spec)
	} else {
		r.Join = "service_cause"
	}
	return false, nil
}

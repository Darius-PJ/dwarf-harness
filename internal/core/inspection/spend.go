package inspection

import (
	"context"
	"encoding/json"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

const MaxSpendAttempts = 8192

type SpendSelection struct {
	AgentID     uuid.UUID
	From, Until *int64
}

// SpendFold owns all financial interpretation. Inspection supplies verified
// commits and provenance from its one contextOrigins table, never money rules.
type SpendFold interface {
	Visit(ledger.Commit, uuid.UUID) error
	Rows() []SpendRow
}
type SpendRow struct {
	Purpose                    string
	Kind, Provider, Day, State string
	AgentID, AttemptID         uuid.UUID
	AdmissionUTCNS             int64
	SettledMicros, HeldMicros  string
	Attempts                   int64
}
type spendState struct {
	fold     SpendFold
	rows     []SpendRow
	finished bool
}

func NewSpend(store Store, selection launcher.InspectSpend, diagnostic bool, fold SpendFold) (*Query, error) {
	if fold == nil {
		return nil, fail("inspection_not_ready")
	}
	consume := ledger.Consumption{}
	for _, typ := range []string{ledger.TypeCommand, ledger.TypeRuntimeContextCreated, ledger.TypeRuntimePaidRouteConfigured, ledger.TypeRuntimeCredentialChanged, ledger.TypeRuntimeSpendConfigured, ledger.TypeRuntimePaidReserved, ledger.TypeRuntimePaidDispatchIntent, ledger.TypeRuntimePaidResult, ledger.TypeRuntimePaidOverrunAcknowledged, ledger.TypeRuntimePaidReceipt} {
		consume[typ] = []int{1}
	}
	q, err := newQuery(store, launcher.InspectTimeline{AgentID: selection.AgentID, From: selection.From, Until: selection.Until}, diagnostic, nil, consume)
	if err != nil {
		return nil, err
	}
	q.spend = &spendState{fold: fold}
	return q, nil
}

func (q *Query) spendPage(ctx context.Context, page launcher.InspectionPage) (launcher.InspectionPage, error) {
	s := q.spend
	page.Kind = "spend"
	commits, decoded := 0, 0
	for !s.finished {
		if err := ctx.Err(); err != nil {
			return page, err
		}
		if q.reader.Cursor() == q.through {
			// No final total escapes before the entire selected history and close pass.
			if err := q.reader.Close(); err != nil {
				return page, err
			}
			s.rows, s.finished = s.fold.Rows(), true
			s.fold = nil
			break
		}
		if commits >= q.limits.commits || decoded >= q.limits.bytes {
			page.ScanPending = true
			return page, nil
		}
		c, err := q.reader.Next()
		if err != nil {
			return page, err
		}
		commits++
		var agent uuid.UUID
		for _, r := range c.Records {
			decoded += len(r.JSON)
			if err := q.state.origins.observe(r); err != nil {
				return page, err
			}
			if r.Type == ledger.TypeRuntimePaidReserved {
				row := launcher.TimelineRow{AgentID: r.AgentID, ContextID: r.ContextID}
				if err := q.state.origins.attribute(&row); err != nil {
					return page, err
				}
				agent = row.AgentID
			}
		}
		if len(q.state.origins) > q.limits.joins {
			return page, fail("inspection_range_too_large")
		}
		if len(c.Records) != 0 && c.Records[len(c.Records)-1].Type == ledger.TypeRuntimePaidReceipt {
			if err := s.fold.Visit(c, agent); err != nil {
				return page, err
			}
		}
	}
	size := 512
	for len(s.rows) > 0 && len(page.Rows) < q.limits.rows {
		r := s.rows[0]
		row := launcher.TimelineRow{Kind: "spend", AgentID: r.AgentID, AttemptID: r.AttemptID, Status: r.State, Spend: &launcher.InspectionSpend{
			Kind: r.Kind, Provider: r.Provider, Purpose: r.Purpose, Day: r.Day, AdmissionUTCNS: r.AdmissionUTCNS,
			SettledMicros: r.SettledMicros, HeldMicros: r.HeldMicros, Attempts: r.Attempts,
		}}
		raw, err := json.Marshal(row)
		if err != nil || len(raw)+512 > launcher.MaxInspectionBytes {
			return page, fail("inspection_row_too_large")
		}
		if size+len(raw)+1 > launcher.MaxInspectionBytes {
			break
		}
		size += len(raw) + 1
		page.Rows = append(page.Rows, row)
		s.rows = s.rows[1:]
	}
	if len(s.rows) == 0 {
		if err := q.close(); err != nil {
			return page, err
		}
		page.Next = false
	}
	return page, nil
}

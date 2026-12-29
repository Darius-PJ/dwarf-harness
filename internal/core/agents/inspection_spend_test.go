package agents

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
)

// The expected amounts are the saved chapters' independently enumerated final
// attempts, not another execution of the budget reducer.
func TestInspectionSpendSavedMoney(t *testing.T) {
	t.Parallel()
	f, _ := scopedGoldenFixture(t, "14", -1)
	var err error
	f.service, _, err = Open(context.Background(), f.store, f.root, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	before, baseline := f.store.Durable(), f.service.p
	// The reservation is outside this one-commit historical selection. Its
	// unresolved ending still has the full hold, not a zero charge.
	start := int64(1792972749000000000)
	end := start + 1
	recent, err := inspection.NewTimeline(f.store, launcher.InspectTimeline{View: "plain", From: &start, Until: &end}, false, f.service.InspectionVeto)
	if err != nil {
		t.Fatal(err)
	}
	defer recent.Close()
	page, err := recent.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var recorded bool
	for _, r := range page.Rows {
		if r.Kind == ledger.TypeRuntimePaidResult {
			recorded = r.AttemptID == paidGoldenID(0x14501) && r.Status == "unknown" && r.Reason == "tariff_ambiguous" && r.Facts != nil && r.Facts.Money != nil && r.Facts.Money.Micros == "230512"
		}
	}
	if !recorded || page.Next {
		t.Fatalf("unknown ending was lost or mispriced: %+v", page)
	}
	q, err := inspection.NewSpend(f.store, launcher.InspectSpend{}, false, f.service.NewInspectionSpend(inspection.SpendSelection{}))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	groups := map[string]string{}
	holds := map[uuid.UUID]string{}
	var total *launcher.InspectionSpend
	for {
		page, err := q.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Rows {
			value := row.Spend
			if value == nil {
				t.Fatalf("missing spend row: %+v", row)
			}
			switch value.Kind {
			case "group":
				groups[value.Provider+"/"+value.Day] = value.SettledMicros
			case "hold":
				holds[row.AttemptID] = value.HeldMicros
			case "total":
				total = value
			}
		}
		if !page.Next {
			break
		}
	}
	expected := map[string]string{"anthropic/2026-10-24": "21", "anthropic/2026-10-25": "125", "openai/2026-10-25": "55739"}
	if !reflect.DeepEqual(groups, expected) || !reflect.DeepEqual(holds, map[uuid.UUID]string{paidGoldenID(0x14501): "230512"}) || total == nil || total.SettledMicros != "55885" || total.HeldMicros != "230512" {
		t.Fatalf("groups=%v holds=%v total=%+v", groups, holds, total)
	}
	// A5: same agent and admission period, including its complete unresolved hold.
	agent := paidGoldenID(1)
	for id := range f.service.p.agents {
		agent = id
		break
	}
	from, _ := time.Parse("2006-01-02", "2026-10-25")
	until := from.AddDate(0, 0, 1)
	lo, hi := from.UnixNano(), until.UnixNano()
	selected := inspection.SpendSelection{AgentID: agent, From: &lo, Until: &hi}
	fold := f.service.NewInspectionSpend(selected)
	q2, err := inspection.NewSpend(f.store, launcher.InspectSpend{AgentID: agent, From: &lo, Until: &hi}, false, fold)
	if err != nil {
		t.Fatal(err)
	}
	defer q2.Close()
	var sum *launcher.InspectionSpend
	for {
		page, err := q2.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Rows {
			if r.Spend.Kind == "total" {
				sum = r.Spend
			}
		}
		if !page.Next {
			break
		}
	}
	budget, err := f.service.PaidBudgetStatus(context.Background(), PaidBudgetLookup{Scope: ledger.PaidScope{Kind: "agent", ID: agent}, Period: "2026-10-25"})
	if err != nil || sum == nil || sum.SettledMicros != budget.SettledMicros || sum.HeldMicros != budget.HeldMicros {
		t.Fatalf("sum=%+v budget=%+v err=%v", sum, budget, err)
	}
	if f.store.Durable() != before || !sameProjectionState(baseline, f.service.p) {
		t.Fatal("inspection changed colony state")
	}

	// A new admission clears the condition, not the earlier observation.
	paid := newPaidFixture(t)
	now := paid.service.p.reviewFloor + int64(time.Hour)
	refusal := serviceMoneyRefusal(t, paid, now)
	serviceRecord(t, paid.service, refusal)
	serviceRecord(t, paid.service, serviceAdmissionClear(t, paid, refusal.CauseID, now+1))
	history, err := inspection.NewTimeline(paid.store, launcher.InspectTimeline{View: "plain", AgentID: paid.origin.AgentID}, false,
		func(inspection.ContentClass, []byte) inspection.VetoResult { return inspection.Clean })
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	var observed []string
	for {
		page, err := history.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Rows {
			if r.Kind != ledger.TypeRuntimeServiceObserved {
				continue
			}
			if r.Status == "demand_withdrawn" {
				if r.SessionID != (uuid.UUID{}) || r.ContextID != (uuid.UUID{}) || r.TurnID != (uuid.UUID{}) {
					t.Fatalf("invented withdrawal origin: %+v", r)
				}
			} else if r.SessionID != paid.origin.SessionID || r.ContextID != paid.origin.ContextID || r.TurnID != paid.turn {
				t.Fatalf("lost observation origin: %+v", r)
			}
			if r.Facts == nil || r.Facts.Service == nil || r.Facts.Service.Cause != "owner_money_exhausted" {
				t.Fatalf("lost underlying cause: %+v", r)
			}
			observed = append(observed, r.Status+":"+r.Reason)
		}
		if !page.Next {
			break
		}
	}
	if !slices.Equal(observed, []string{"demand_withdrawn:budget_available", "cause_clear:budget_available", "money_refusal:money_exhausted"}) {
		t.Fatalf("money observations: %v", observed)
	}
}

func TestInspectionSpendCorrectionFailureAndConservativeHold(t *testing.T) {
	t.Parallel()
	_, commits := scopedGoldenCommits(t, "13")
	cut := slices.IndexFunc(commits, func(c ledger.Commit) bool { return c.First == 91 })
	if cut < 0 {
		t.Fatal("saved correction moved")
	}
	for _, broken := range []bool{false, true} {
		f, _ := scopedGoldenFixture(t, "13", cut)
		// Keep the saved prefix through 90, then only the changed correction
		// 91-93. Later saved commands assume the original settlement and cannot
		// form a valid history after this deliberately unsupported outcome.
		drafts := draftsOf(commits[cut])
		if broken {
			result := scopedDecode(t, ledger.DecodeRuntimePaidResult, drafts[1].Payload)
			result.PreviousResultSequence--
			drafts[1].Payload = paidEncode(t, result)
		} else {
			receipt := scopedDecode(t, ledger.DecodeRuntimePaidReceipt, drafts[2].Payload)
			receipt.Outcome = "future_outcome"
			drafts[2].Payload = paidEncode(t, receipt)
		}
		if _, err := f.store.Submit(context.Background(), drafts[0], drafts[1:]); err != nil {
			t.Fatal(err)
		}
		from, _ := time.Parse("2006-01-02", "2026-10-24")
		lo, hi := from.UnixNano(), from.AddDate(0, 0, 1).UnixNano()
		agent := commits[cut].Records[1].AgentID
		fold := (&Service{}).NewInspectionSpend(inspection.SpendSelection{AgentID: agent, From: &lo, Until: &hi})
		q, err := inspection.NewSpend(f.store, launcher.InspectSpend{AgentID: agent, From: &lo, Until: &hi}, false, fold)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		var total *launcher.InspectionSpend
		for {
			page, err := q.Next(context.Background())
			if broken {
				if err == nil && page.ScanPending {
					continue
				}
				var failure *inspection.Failure
				if !errors.As(err, &failure) || failure.Code != "inspection_inconsistent" || len(page.Rows) != 0 {
					t.Fatalf("broken correction produced a partial sum: %+v %v", page, err)
				}
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range page.Rows {
				if row.AttemptID == paidGoldenID(0x501) {
					found = true
					if row.Spend.Kind != "unresolved" || row.Spend.SettledMicros != "20" || row.Spend.HeldMicros != "0" || row.Status != "unknown" {
						t.Fatalf("unsupported correction differs from Core: %+v", row)
					}
				}
				if row.Spend.Kind == "total" {
					total = row.Spend
				}
			}
			if !page.Next {
				break
			}
		}
		if err := q.Close(); err != nil {
			t.Fatal(err)
		}
		if broken {
			continue
		}
		if !found {
			t.Fatal("unsupported correction hid unresolved state")
		}
		f.service, _, err = Open(context.Background(), f.store, f.root, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		budget, err := f.service.PaidBudgetStatus(context.Background(), PaidBudgetLookup{Scope: ledger.PaidScope{Kind: "agent", ID: agent}, Period: "2026-10-24"})
		if err != nil || total == nil || total.SettledMicros != budget.SettledMicros || total.HeldMicros != budget.HeldMicros {
			t.Fatalf("unsupported correction sum=%+v budget=%+v err=%v", total, budget, err)
		}
	}
}

func TestInspectionSpendBeyondInt64(t *testing.T) {
	t.Parallel()
	_, commits := scopedGoldenFixture(t, "13", -1)
	fold := (&Service{}).NewInspectionSpend(inspection.SpendSelection{})
	var admission ledger.RuntimePaidReserved
	var origin ledger.Origin
	for _, c := range commits {
		if len(c.Records) != 3 || c.Records[2].Type != ledger.TypeRuntimePaidReceipt {
			continue
		}
		r := c.Records[1]
		if r.Type == ledger.TypeRuntimePaidReserved {
			admission = scopedDecode(t, ledger.DecodeRuntimePaidReserved, r.Payload)
			origin = ledger.Origin{AgentID: r.AgentID, SessionID: r.ExecutionSessionID, ContextID: r.ContextID}
			break
		}
		if err := fold.Visit(c, r.AgentID); err != nil {
			t.Fatal(err)
		}
	}
	fixture := &paidFixture{origin: origin, next: 0xff000}
	admission.Quote.MaximumMicros = math.MaxInt64
	for range 2 {
		admission.AttemptID = fixture.id()
		drafts := fixture.drafts(t, admission)
		c := ledger.Commit{First: 1, Last: 3}
		for i, d := range drafts {
			c.Records = append(c.Records, ledger.Record{Draft: d, Seq: uint64(i + 1)})
		}
		if err := fold.Visit(c, origin.AgentID); err != nil {
			t.Fatal(err)
		}
	}
	rows := fold.Rows()
	last := rows[len(rows)-1]
	if last.SettledMicros != "0" || last.HeldMicros != "18446744073709551614" || last.Attempts != 2 {
		t.Fatalf("overflow or scope duplication: %+v", last)
	}
}

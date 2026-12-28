package inspection

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func causeRows(t *testing.T, store Store, selection launcher.InspectCause, owner Owner) []launcher.TimelineRow {
	t.Helper()
	q, err := NewCause(store, selection, false, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var rows []launcher.TimelineRow
	for {
		p, err := q.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, p.Rows...)
		if !p.Next {
			return rows
		}
	}
}
func TestCauseHistoricalEvidence(t *testing.T) {
	t.Parallel()
	records := chapterRecords(t, savedChapter(t, "f4/152", 378))
	turn := uuid.MustParse("019a1300-0000-7000-8000-000000000421")
	changed := false
	for i := range records {
		if records[i].TurnID != turn {
			continue
		}
		switch records[i].Type {
		case ledger.TypeRuntimeContinuationChanged:
			p, err := ledger.DecodeRuntimeContinuationChanged(records[i].Payload)
			if err != nil {
				t.Fatal(err)
			}
			if changed || p.Version < 2 || p.State == "terminal" {
				continue
			}
			p.State, p.ResumeState, p.WaitReason = "waiting_resource", "model_pending", "budget_exposure"
			records[i].Payload, err = p.Encode()
			if err != nil {
				t.Fatal(err)
			}
			changed = true
		case ledger.TypeRuntimeTurnResult:
			p, err := ledger.DecodeRuntimeTurnResult(records[i].Payload)
			if err != nil {
				t.Fatal(err)
			}
			p.Reason = "checks_recording_failed"
			records[i].Payload, err = p.Encode()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if !changed {
		t.Fatal("fixture has no continuation boundary")
	}
	rows := causeRows(t, causeChapter(t, records), launcher.InspectCause{Kind: "turn", ID: turn}, nil)
	budget, recorded := false, false
	for _, row := range rows {
		if row.AgentID != testID("0000000000a1") || row.ContextID != testID("0000000000d2") {
			t.Fatalf("cause lost canonical context link: %+v", row)
		}
		if row.Cause.Code == "budget_exposure" {
			budget = true
			if row.Cause.Evidence != "not_recorded" || row.Cause.ScopeKind != "" || row.Cause.ScopeID != (uuid.UUID{}) {
				t.Fatalf("invented historical scope: %+v", row)
			}
		}
		if row.Cause.Code == "checks_recording_failed" {
			if row.Cause.Evidence != "recorded" {
				t.Fatalf("live duplicate overrode record: %+v", row)
			}
			recorded = true
		}
		if row.Cause.Code == "spend_disabled" {
			t.Fatal("unrelated live turn blamed")
		}
	}
	if !budget || !recorded {
		t.Fatalf("missing required evidence rows: %+v", rows)
	}
}
func causeChapter(t *testing.T, records []ledger.Record) savedStore {
	t.Helper()
	drafts := make([]ledger.Draft, len(records))
	for i, r := range records {
		drafts[i] = r.Draft
	}
	colony, dir := uuid.NewV7(), t.TempDir()
	raw, chain, err := ledger.EncodeCommit(ledger.Genesis(), ledger.CommitHeader{ColonyID: colony, CommitID: uuid.NewV7(), EventTimeNS: 1}, drafts)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, ledger.SegmentName(1)), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return savedStore{colony, dir, chain.Seq}
}

func TestCauseNormalAndRefusedEndings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, outcome, reason, resources, want string }{
		{"natural_completion", "finished", "completed", "released", "cause_not_recorded"},
		{"task_boundary", "finished", "completed", "released", "cause_not_recorded"},
		{"recorded_time_bound", "unavailable", "checks_time_bound", "released", "checks_time_bound"},
		{"recorded_quarantine", "unavailable", "checks_time_bound", "quarantined", "checks_native_quarantined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			records := chapterRecords(t, savedChapter(t, "f4/152", 378))
			turn := uuid.MustParse("019a1520-0000-7000-8000-00000000c001")
			// This chapter's second turn is cancelled. Form the natural-ending
			// variant using its bound object and the chapter's passed check.
			passed, err := ledger.DecodeValidationMidTurnCheckFinished(records[149].Payload)
			if err != nil {
				t.Fatal(err)
			}
			bound, err := ledger.DecodeRuntimeTurnBound(records[310].Payload)
			if err != nil {
				t.Fatal(err)
			}
			for i := range records {
				r := &records[i]
				if r.TurnID != turn {
					continue
				}
				switch r.Type {
				case ledger.TypeRuntimeContinuationChanged:
					p, e := ledger.DecodeRuntimeContinuationChanged(r.Payload)
					if e != nil {
						t.Fatal(e)
					}
					if tc.name == "task_boundary" {
						if p.StopReason != "" {
							p.StopReason, p.CancelCommandID = "task_boundary", uuid.UUID{}
						}
						r.Payload, err = p.Encode()
						break
					}
					p.StopReason, p.CancelCommandID = "", uuid.UUID{}
					if p.State == "stopping" {
						p.State = "finishing"
					}
					if p.ExpectedState == "stopping" {
						p.ExpectedState = "finishing"
					}
					if p.State == "finishing" || p.State == "reconciling" || p.State == "terminal" {
						p.FinalMessageObject = &bound.RenderObject
					}
					r.Payload, err = p.Encode()
				case ledger.TypeRuntimeToolResult:
					p, e := ledger.DecodeRuntimeToolResult(r.Payload)
					if e != nil {
						t.Fatal(e)
					}
					p.Outcome = "ok"
					r.Payload, err = p.Encode()
				case ledger.TypeValidationMidTurnCheckFinished:
					old, e := ledger.DecodeValidationMidTurnCheckFinished(r.Payload)
					if e != nil {
						t.Fatal(e)
					}
					p := passed
					p.RunID, p.Ordinal, p.CheckID = old.RunID, old.Ordinal, old.CheckID
					attempt := *passed.Attempt
					attempt.ValidationID, attempt.AttemptID, attempt.RunID = old.Attempt.ValidationID, old.Attempt.AttemptID, old.Attempt.RunID
					p.Attempt = &attempt
					r.Payload, err = p.Encode()
					r.BodyRefs = records[149].BodyRefs
				case ledger.TypeValidationMidTurnEnded:
					p, e := ledger.DecodeValidationMidTurnEnded(r.Payload)
					if e != nil {
						t.Fatal(e)
					}
					p.Outcome, p.Reason, p.ResourceState = tc.outcome, tc.reason, tc.resources
					r.Payload, err = p.Encode()
				case ledger.TypeRuntimeTurnResult:
					p, e := ledger.DecodeRuntimeTurnResult(r.Payload)
					if e != nil {
						t.Fatal(e)
					}
					p.Outcome, p.Reason, p.FinalMessageObject = "finished", "natural_stop", &bound.RenderObject
					if tc.name == "task_boundary" {
						p.Outcome, p.Reason, p.FinalMessageObject = "yielded", "task_boundary", nil
					}
					r.Payload, err = p.Encode()
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			rows := causeRows(t, causeChapter(t, records), launcher.InspectCause{Kind: "turn", ID: turn}, nil)
			if len(rows) != 1 || rows[0].Cause == nil || rows[0].Cause.Code != tc.want {
				t.Fatalf("ending acquired a false or substituted cause: %+v", rows)
			}
			if tc.want == "cause_not_recorded" && rows[0].Cause.Evidence != "not_recorded" {
				t.Fatalf("normal ending claimed refusal evidence: %+v", rows)
			}
		})
	}
}

func TestCauseMissingHistoricalDetails(t *testing.T) {
	t.Parallel()
	rows := causeRows(t, savedChapter(t, "f4/152", 378), launcher.InspectCause{Kind: "command", ID: uuid.NewV7()}, nil)
	if len(rows) != 1 || rows[0].Cause.Evidence != "not_recorded" || rows[0].Cause.Code != "cause_not_recorded" {
		t.Fatalf("absence fabricated a cause: %+v", rows)
	}
}

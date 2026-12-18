package host

import (
	"context"
	"math"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
)

// Only the connection's inspection lock accesses this cursor. The evaluator
// still owns catch-up, readiness, ordering and same-head continuation checks.
type taskInspection struct {
	id, agent          uuid.UUID
	owner              inspection.Owner
	cursor             *inspection.TaskCursor
	diagnostic, closed bool
}

func (q *taskInspection) ID() uuid.UUID { return q.id }
func (q *taskInspection) Close() error  { q.closed = true; q.cursor = nil; return nil }
func (q *taskInspection) Next(ctx context.Context) (launcher.InspectionPage, error) {
	if q.closed {
		return launcher.InspectionPage{}, &inspection.Failure{Code: "inspection_cursor_lost"}
	}
	facts, err := q.owner.InspectionTasks(ctx, q.agent, q.cursor)
	if err != nil {
		_ = q.Close()
		return launcher.InspectionPage{}, err
	}
	if facts.Through > math.MaxInt64 {
		_ = q.Close()
		return launcher.InspectionPage{}, &inspection.Failure{Code: "inspection_range_too_large"}
	}
	mode := "ordinary"
	if q.diagnostic {
		mode = "diagnostic"
	}
	page := launcher.InspectionPage{QueryID: q.id, ThroughSequence: int64(facts.Through), Mode: mode, Kind: "tasks", Rows: []launcher.TimelineRow{}, Next: facts.Next != nil, TaskCounts: &launcher.InspectionTaskCounts{WaitingReady: facts.WaitingReady, WaitingBlocked: facts.WaitingBlocked, Active: facts.Active}}
	for _, f := range facts.Rows {
		page.Rows = append(page.Rows, launcher.TimelineRow{Kind: "task", Sequence: int64(f.Sequence), AgentID: f.AgentID, ContextID: f.ContextID, Status: f.State, Reason: f.Reason, Task: &launcher.InspectionTask{TaskID: f.TaskID, Version: f.Version, AssignmentID: f.AssignmentID, Generation: f.Generation, Readiness: f.Readiness}})
	}
	q.cursor = facts.Next
	if !page.Next {
		_ = q.Close()
	}
	return page, nil
}

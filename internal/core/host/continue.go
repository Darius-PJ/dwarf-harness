package host

import (
	"context"
	"errors"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
)

func (c *connection) dispatchTaskList(r launcher.Request) {
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		h := c.host
		h.mu.Lock()
		if h.status.State != "ready" {
			h.mu.Unlock()
			c.respond(r, launcher.NotReady, nil)
			return
		}
		h.submissions.Add(1)
		h.mu.Unlock()
		defer h.submissions.Done()

		out, err := c.taskList(r)
		var refused *agents.TaskListRefusal
		if errors.As(err, &refused) {
			out = launcher.TaskListResult{Outcome: refused.Code, Reason: refused.Reason, TaskContextID: refused.TaskContextID, RelatedContextID: refused.RelatedContextID, RemainingMicros: refused.RemainingMicros, AllowanceMicros: refused.AllowanceMicros}
			if refused.TaskBinding != nil {
				out.TaskID = refused.TaskBinding.TaskID
			}
			for _, need := range refused.Missing {
				out.Missing = append(out.Missing, launcher.TaskListNeed{ContextID: need.ContextID, TaskID: need.TaskID, Cause: need.Cause})
			}
		} else if err != nil {
			c.respondError(r, refusalCode(err), nil, err)
			return
		}
		c.respond(r, launcher.OK, out)
	}()
}

func (c *connection) taskList(r launcher.Request) (launcher.TaskListResult, error) {
	s := c.host.composition.Service
	var change ledger.RuntimeTaskListChanged
	var out launcher.TaskListResult
	switch a := r.Arguments.(type) {
	case launcher.TaskListSet:
		// The native receipt owns this command, even if the window disconnects.
		result, err := s.SetTaskList(context.Background(), agents.TaskListRequest{
			CommandID: r.CommandID, AgentID: a.AgentID, Action: a.Action, NoticeShown: a.NoticeShown,
			Limits: ledger.TaskListOnArguments{MaxTurns: a.MaxTurns, DurationNS: a.DurationNS, AllowanceMicros: a.AllowanceMicros},
		})
		if err != nil {
			if a.Action != "stop" || !result.TurnRunning || result.Change.State != "stopped" {
				return out, err
			}
			// Stop succeeded; cancellation is a separate native decision.
			out.CancelFailed = true
		}
		change, out.Outcome = result.Change, "applied"
		out.EffectSequence, out.Duplicate = result.Receipt.EffectSequence, result.Duplicate
		out.ColonyUpgraded, out.HoldCleared = result.ColonyUpgraded, result.HoldCleared
		out.TurnRunning, out.RemainingMicros = result.TurnRunning, result.RemainingMicros
		out.RecoveryNeeded = result.RecoveryNeeded
	case launcher.TaskListStatus:
		view, err := s.TaskListStatus(c.ctx, a.AgentID)
		if err != nil {
			return out, err
		}
		change, out.Outcome, out.ThroughSeq = view.Change, "status", int64(view.ThroughSequence)
		out.Armed, out.Holding, out.TurnRunning = view.Armed, view.Holding, view.TurnRunning
		out.RecoveryNeeded = view.RecoveryNeeded
		out.TaskContextID, out.RelatedContextID = view.TaskContextID, view.RelatedContextID
		out.CurrentTaskID, out.CurrentContextID = view.CurrentTaskID, view.CurrentContextID
		if view.TurnRunning && (change.Action == "off" || change.Action == "stop") {
			// These records don't name the turn that is still finishing.
			change.TurnID = view.LastTurn.TurnID
			out.TaskID, out.TaskContextID = view.CurrentTaskID, view.CurrentContextID
		}
		out.SettledMicros, out.HeldMicros, out.RemainingMicros = view.SettledMicros, view.HeldMicros, view.RemainingMicros
		out.Unfinished = view.Unfinished
		for _, task := range view.Tasks {
			out.Tasks = append(out.Tasks, launcher.TaskListRow(task))
		}
	default:
		return out, agents.ErrInvalid
	}
	out.RunID, out.State, out.Reason, out.Cause = change.RunID, change.State, change.Reason, change.Cause
	out.TurnID, out.TurnsStarted = change.TurnID, change.TurnsStarted
	if change.TaskBinding != nil {
		out.TaskID = change.TaskBinding.TaskID
	}
	out.MaxTurns, out.DeadlineUTCNS, out.AllowanceMicros = change.Limits.MaxTurns, change.Limits.DeadlineUTCNS, change.Limits.AllowanceMicros
	return out, nil
}

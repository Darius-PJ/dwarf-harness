package agents

import (
	"context"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func decodeTaskListFamily(d []ledger.Draft, first uint64) (*taskListGroup, error) {
	found := false
	for _, r := range d {
		if r.Type == ledger.TypeRuntimeTaskListChanged || r.Type == ledger.TypeRuntimeCommandReceipt && r.TypeVersion == 2 {
			found = true
			break
		}
	}
	if !found {
		return nil, nil
	}
	bad := func(reason string) (*taskListGroup, error) { return nil, inconsistent(first, reason) }
	if len(d) != 3 || d[0].Type != ledger.TypeCommand || d[0].TypeVersion != 1 || d[1].Type != ledger.TypeRuntimeTaskListChanged || d[1].TypeVersion != 1 || d[2].Type != ledger.TypeRuntimeCommandReceipt || d[2].TypeVersion != 2 {
		return bad("task list group boundaries")
	}
	command, err := ledger.DecodeCommand(d[0].Payload)
	if err != nil {
		return bad("task list command")
	}
	receipt, err := ledger.DecodeRuntimeCommandReceiptV2(d[2].Payload)
	if err != nil || receipt.CommandID != command.CommandID || receipt.SubmissionSHA256 != command.SubmissionSHA256 || receipt.EffectSequence != int64(first)+1 {
		return bad("task list receipt binding")
	}
	sub := receipt.Submission
	change, err := ledger.DecodeRuntimeTaskListChanged(d[1].Payload)
	if err != nil || change.RunID != sub.RunID || change.ExpectedVersion != sub.ExpectedVersion {
		return bad("task list change binding")
	}
	for i, r := range d {
		actor := ledger.Actor(sub.Actor)
		if i == 1 {
			actor = ledger.ActorCore
		}
		if r.Actor != actor || r.AgentID != sub.Origin.AgentID || r.ExecutionSessionID != sub.Origin.SessionID || r.ContextID != sub.Origin.ContextID || r.OperationID != command.CommandID || r.TurnID != (uuid.UUID{}) || r.MeasurementPath != "" || len(r.BodyRefs) != 0 {
			return bad("task list envelope")
		}
	}
	return &taskListGroup{first, command, change, receipt}, nil
}

func (s *Service) planTaskList(ctx context.Context, reads *historyReadSet, g *taskListGroup) (taskListState, error) {
	bad := func(reason string) (taskListState, error) { return taskListState{}, inconsistent(g.first, reason) }
	sub, c := g.receipt.Submission, g.change
	agent, ok := s.p.agents[sub.Origin.AgentID]
	if !ok || agent.session != sub.Origin.SessionID || agent.general != sub.Origin.ContextID {
		return bad("task list General context")
	}
	next := s.p.taskLists[sub.Origin.AgentID]
	old := next.snapshot
	if c.ExpectedVersion != old.Version {
		return bad("task list version")
	}
	if sub.Operation != "task_list.on" {
		if old.Version == 0 || c.RunID != old.RunID || c.Limits != old.Limits {
			return bad("task list run or limits")
		}
		if sub.Operation != "task_list.resume" && old.State == "stopped" {
			return bad("task list not on")
		}
	}
	count, state := old.TurnsStarted, "on"
	var details ledger.TaskListEndArguments
	switch a := sub.Arguments.(type) {
	case ledger.TaskListOnArguments:
		if c.RunID == old.RunID || c.Limits.MaxTurns != a.MaxTurns || c.Limits.AllowanceMicros != a.AllowanceMicros {
			return bad("task list on")
		}
		count = 0
		next.turns = make(map[uuid.UUID]bool)
		next.settled, next.held = nil, nil
		next.lastTurn = ledger.TaskListTurnArguments{}
	case ledger.TaskListEmptyArguments:
		switch sub.Operation {
		case "task_list.off":
			state, details.Reason = "stopped", "owner_off"
		case "task_list.stop":
			state, details.Reason = "stopped", "owner_stop"
		}
	case ledger.TaskListTurnArguments:
		if count >= c.Limits.MaxTurns || next.turns[a.TurnID] {
			return bad("task list turn limit or repeated turn")
		}
		_, found, err := s.loadWork(ctx, reads, a.TurnID, g.first-1)
		if err != nil {
			return taskListState{}, err
		}
		if found {
			return bad("task list turn already admitted")
		}
		count++
		details.TurnID, details.TaskBinding = a.TurnID, &a.TaskBinding
		next.lastTurn = a
	case ledger.TaskListEndArguments:
		state, details = "stopped", a
	}
	if c.TurnsStarted != count || c.Cause != details.Cause || c.TurnID != details.TurnID || c.RelatedTaskID != details.RelatedTaskID || !sameScopedValue(c.TaskBinding, details.TaskBinding) {
		return bad("task list effect")
	}
	// Open tokens may describe a later writer's vocabulary. Keep the snapshot
	// but never make this list available again by replaying a known token.
	switch c.Action {
	case "on", "resume", "off", "stop", "turn", "end":
		if sub.Operation != "task_list."+c.Action {
			return bad("task list action")
		}
	default:
		next.unsupported = true
	}
	if c.State != "on" && c.State != "stopped" {
		next.unsupported = true
	} else if c.State != state {
		return bad("task list state")
	}
	if !taskListKnownReason(c.Reason) || !taskListKnownReason(details.Reason) {
		next.unsupported = true
	} else if c.Reason != details.Reason {
		return bad("task list reason")
	}
	next.snapshot = c
	return next, nil
}

func (p *projection) installTaskList(g *taskListGroup, next taskListState) {
	p.noteColonyUpgrade(g.first)
	// Planning can be retried. Mutate shared membership only on installation.
	if a, ok := g.receipt.Submission.Arguments.(ledger.TaskListTurnArguments); ok {
		next.turns[a.TurnID] = true
	}
	p.taskLists[g.receipt.Submission.Origin.AgentID] = next
}

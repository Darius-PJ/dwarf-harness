package terminal

import (
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestContinueStopIsNotFailure(t *testing.T) {
	t.Parallel()
	r, out, scout, _ := plainWindow()
	binding := ledger.TaskBinding{TaskID: uuid.NewV7(), AssignmentID: uuid.NewV7(), Generation: 1}
	r.turns[scout.turn].liveDone = true
	r.event(plainEvent(scout, ledger.RuntimeTurnResult{TurnID: scout.turn, Outcome: "yielded", Reason: "task_boundary"}))
	r.event(session.Event{Type: "continue.changed", AgentID: scout.agent, ContextID: uuid.NewV7(), Data: session.TaskListChange{
		Change: ledger.RuntimeTaskListChanged{RunID: uuid.NewV7(), Action: "end", State: "stopped", TurnID: scout.turn, TaskBinding: &binding, Reason: "answer_needed"}, TaskContextID: scout.context,
	}})
	r.event(session.Event{Type: "continue.changed", AgentID: scout.agent, ContextID: uuid.NewV7(), Data: session.TaskListChange{
		Change: ledger.RuntimeTaskListChanged{RunID: uuid.NewV7(), Action: "end", State: "stopped", TaskBinding: &binding, Reason: "prerequisite_missing", Cause: "right_task_complete"}, TaskContextID: scout.context,
	}})
	r.event(session.Event{Type: "task.completed", AgentID: scout.agent, ContextID: scout.context, Data: binding})
	got := out.String()
	for _, want := range []string{"Turn ended at the task boundary", "There is no final answer.", "Continuing for Scout paused: Work needs an answer from you", "/context Scout/Work", "/continue resume Scout", "/tools give Scout finish", "Scout marked Work done. That is the agent's word, not a check result or a landing."} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(strings.ToLower(got), "failed") || strings.Contains(got, scout.turn.String()) || strings.Contains(got, binding.TaskID.String()) {
		t.Fatalf("reported a failure or exposed IDs: %s", got)
	}
}

package terminal

import (
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestContinueStopIsNotFailure(t *testing.T) {
	t.Parallel()
	r, out, scout, _ := plainWindow()
	binding := ledger.TaskBinding{TaskID: uuid.NewV7(), AssignmentID: uuid.NewV7(), Generation: 1}
	old := scout
	old.turn = uuid.NewV7()
	r.historical(old, &session.SnapshotTurn{Result: ledger.RuntimeTurnResult{TurnID: old.turn, Outcome: "yielded", Reason: "task_boundary"}}, true)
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
	if strings.Count(got, "Turn ended at the task boundary") != 1 || strings.Contains(strings.ToLower(got), "failed") || strings.Contains(got, scout.turn.String()) || strings.Contains(got, binding.TaskID.String()) {
		t.Fatalf("repeated an old ending, reported a failure or exposed IDs: %s", got)
	}
	out.Reset()
	stop := job{ids: r.selected, command: session.Command{Operation: "task_list.set", Arguments: launcher.TaskListSet{AgentID: scout.agent, Action: "stop"}}}
	r.listResult(stop, session.CommandResult{Data: launcher.TaskListResult{Outcome: "applied", TurnRunning: true, RecoveryNeeded: true}}, nil)
	if got := out.String(); !strings.Contains(got, "recovery") || !strings.Contains(got, "Restart the host") || strings.Contains(got, "being cancelled") {
		t.Fatal("claimed to cancel work that can only be recovered", got)
	}
	r.listResult(stop, session.CommandResult{}, &launcherclient.Refusal{Code: launcher.Busy})
	if got := out.String(); !strings.Contains(got, "busy") || !strings.Contains(got, "Nothing changed") || strings.Contains(got, "not known") {
		t.Fatal("treated the host's definite refusal as a lost stop", got)
	}
	r.listResult(stop, session.CommandResult{}, &launcherclient.Refusal{Code: launcher.Unavailable})
	if !strings.Contains(out.String(), "/continue status Scout") {
		t.Fatal("did not tell the owner to check the uncertain result", out)
	}
	t.Log(out.String())
	out.Reset()
	var missing []launcher.TaskListNeed
	for _, title := range []string{"Work", "Long", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine"} {
		id := uuid.NewV7()
		r.titles[id] = title
		for _, cause := range []string{"right_task_start", "right_task_submit", "right_task_complete", "right_description_read", "right_turn_start"} {
			missing = append(missing, launcher.TaskListNeed{ContextID: id, Cause: cause})
		}
	}
	r.listNeeds(message{ids: lineIDs{agent: scout.agent}}, scout.agent, missing, false)
	got = out.String()
	t.Log(got)
	if strings.Count(got, "/tools give Scout tasks") != 1 || strings.Count(got, "/tools give Scout finish") != 1 || strings.Contains(got, "description") || !strings.Contains(got, "Scout/Eight and 1 more: the right to start a turn") || strings.Contains(got, "Scout/Nine") {
		t.Fatal("missing rights should name each remedy once and bound the list of contexts", got)
	}
	out.Reset()
	r.listNeeds(message{}, scout.agent, []launcher.TaskListNeed{{ContextID: scout.context, Cause: "right_description_read"}}, true)
	if got := out.String(); !strings.Contains(got, "Scout/Work") || !strings.Contains(got, "description") || strings.Contains(got, "/tools give Scout tasks") {
		t.Fatal("hid missing description access when start and submit were already held", got)
	}
}

func TestContinueKeepsOneMessage(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"finish", "stop", "resume", "off", "off before binding"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			r, out, scout, _ := plainWindow()
			r.connection.ctx = t.Context()
			t.Cleanup(func() { t.Log(out.String()) })
			a := r.agents[scout.agent]
			// The host refuses even the second attempt. It must not cause
			// the same message to be kept and sent a third time.
			peer := inspectionPeer(t, func(req launcher.Request) any {
				switch req.Operation {
				case "context.status":
					return launcher.ContextView{ContextID: scout.context, Revision: 2, ThroughSeq: 4, Turns: []launcher.TurnView{}}
				case "message.send":
					if req.Arguments.(launcher.MessageSend).Text != "my answer" {
						t.Error("the second line displaced the kept message")
					}
					return launcher.Response{Code: launcher.Busy, Refusal: &launcher.RefusalDetail{Class: "busy", Reason: "continuing_turn_active"}}
				default:
					t.Error("unexpected request", req.Operation)
					return nil
				}
			})
			a.Session = peer.Open([]launcher.SessionRow{{AgentID: scout.agent, SessionID: a.SessionID, ContextID: scout.context}})
			send := func() {
				t.Helper()
				if len(r.pending) != 1 || r.pending[0].command.Operation != "message.send" {
					t.Fatal("expected exactly one message to send", out)
				}
				j := r.pending[0]
				r.pending = r.pending[1:]
				answer, err := a.Session.Do(t.Context(), j.command)
				r.inflight++
				r.result(j, answer, err)
			}
			r.line("my answer")
			send()
			if len(r.pending) != 1 || r.pending[0].command.Operation != "task_list.status" || !strings.Contains(out.String(), "goes next") {
				t.Fatal("busy message was not kept for the active turn", out)
			}
			status := r.pending[0]
			r.pending = r.pending[1:]
			r.inflight++
			r.result(status, session.CommandResult{Data: launcher.TaskListResult{Outcome: "status", TurnRunning: true, TurnID: scout.turn}}, nil)
			r.line("second message")
			if len(r.pending) != 0 || !strings.Contains(out.String(), "not sent or kept") {
				t.Fatal("sent before the turn ended or kept two messages", out)
			}
			switch action {
			case "stop", "resume":
				r.line("/continue " + action + " Scout")
			case "off", "off before binding":
				if action == "off before binding" {
					delete(r.turns, scout.turn)
				}
				r.event(session.Event{AgentID: scout.agent, Data: session.TaskListChange{Change: ledger.RuntimeTaskListChanged{Action: "off"}}})
			}
			if action != "off before binding" {
				r.turns[scout.turn].liveDone = true
				r.event(plainEvent(scout, ledger.RuntimeTurnResult{TurnID: scout.turn, Outcome: "yielded", Reason: "task_boundary"}))
			}
			if action == "finish" || action == "off" {
				send()
				if len(r.pending) != 0 || !strings.Contains(out.String(), "refused again") {
					t.Fatal("kept message was retried after a second refusal", out)
				}
				return
			}
			if !strings.Contains(out.String(), "dropped your kept message") {
				t.Fatal("did not tell the owner the message was dropped", out)
			}
			for _, j := range r.pending {
				if j.command.Operation == "message.send" {
					t.Fatal("tried to send a dropped message", out)
				}
			}
		})
	}
}

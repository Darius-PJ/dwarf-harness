package terminal

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// TaskListOwner is available only on the authenticated colony connection.
type TaskListOwner interface {
	SetTaskList(context.Context, uuid.UUID, launcher.TaskListSet) (launcher.TaskListResult, error)
	TaskListStatus(context.Context, uuid.UUID) (launcher.TaskListResult, error)
}

const listUsage = "Nothing was sent. Use /continue on <Agent> <turns> <time> $<money>, for example /continue on Scout 8 30m $2.50: a whole number of turns, a time in s, m or h, and a dollar amount; all three are required. Or /continue off, stop or resume <Agent>, or /continue status."

func parseList(fields []string) (launcher.TaskListSet, string, bool) {
	var q launcher.TaskListSet
	if len(fields) == 0 {
		return q, "", true
	}
	switch fields[0] {
	case "status":
		return q, "", len(fields) <= 2
	case "off", "stop", "resume":
		q.Action = fields[0]
		return q, "", len(fields) == 2
	case "on":
		q.Action = "on"
	default:
		return q, "", false
	}
	if len(fields) != 5 {
		return q, "", false
	}
	var duration string
	for _, word := range fields[2:] {
		digits, dst, scale := word, &q.MaxTurns, int64(1)
		if dollars, ok := strings.CutPrefix(word, "$"); ok {
			whole, fraction, dot := strings.Cut(dollars, ".")
			if whole == "" || dot && fraction == "" || len(fraction) > 6 {
				return q, "", false
			}
			digits, dst = whole+fraction+strings.Repeat("0", 6-len(fraction)), &q.AllowanceMicros
		} else if unit := word[len(word)-1]; unit == 's' || unit == 'm' || unit == 'h' {
			unitNS := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour}
			duration, digits, dst, scale = word, word[:len(word)-1], &q.DurationNS, int64(unitNS[unit])
		}
		n, err := strconv.ParseUint(digits, 10, 63)
		if err != nil || n == 0 || *dst != 0 || int64(n) > math.MaxInt64/scale {
			return q, "", false
		}
		*dst = int64(n) * scale
	}
	return q, duration, q.DurationNS <= math.MaxInt64-time.Now().UnixNano()
}

func listStatusJob(agent uuid.UUID, passive bool) job {
	return job{ids: lineIDs{agent: agent}, passive: passive, command: session.Command{Operation: "task_list.status", Arguments: launcher.TaskListStatus{AgentID: agent}}}
}

func (r *runner) listLine(fields []string) {
	q, duration, ok := parseList(fields)
	if !ok {
		r.window(listUsage)
		return
	}
	q.AgentID = r.selected.agent
	if len(fields) > 1 {
		ids, found := r.selection("/continue", r.resolveAgent(fields[1]))
		if !found {
			return
		}
		q.AgentID = ids.agent
	}
	if q.AgentID == (uuid.UUID{}) {
		r.window("Choose an agent with /context first. Nothing was sent.")
		return
	}
	if q.Action == "" {
		r.pending = append(r.pending, listStatusJob(q.AgentID, false))
		return
	}
	changing := func(j job) bool { return j.command.Operation == "task_list.set" }
	if r.running != nil && changing(*r.running) || slices.ContainsFunc(r.pending, changing) {
		r.window("This window is already changing a task list. Wait for the reply; nothing new was sent.")
		return
	}
	if q.Action == "stop" || q.Action == "resume" {
		r.dropKept(q.AgentID)
	}
	r.pending = append(r.pending, job{ids: lineIDs{agent: q.AgentID}, listDuration: duration, command: session.Command{Operation: "task_list.set", CommandID: uuid.NewV7(), Arguments: q}})
}

func (j job) taskList() bool {
	switch j.command.Arguments.(type) {
	case launcher.TaskListSet, launcher.TaskListStatus:
		return true
	}
	return false
}

func (j job) runList(ctx context.Context) (any, error) {
	owner := j.connection.TaskLists
	if owner == nil {
		return nil, ErrConfig
	}
	if q, ok := j.command.Arguments.(launcher.TaskListSet); ok {
		return owner.SetTaskList(ctx, j.command.CommandID, q)
	}
	return owner.TaskListStatus(ctx, j.ids.agent)
}

func (r *runner) lostList(j job) {
	r.report(j.metadata(session.CommandResult{}), "That command's outcome is not known; it was not sent again. Use /continue status "+r.agentName(j.ids.agent)+".")
}

func (r *runner) listSelector(ids lineIDs) string {
	return r.agentName(ids.agent) + "/" + r.title(ids)
}

func (r *runner) listResult(j job, result session.CommandResult, err error) {
	m := j.metadata(result)
	q, change := j.command.Arguments.(launcher.TaskListSet)
	agent := j.ids.agent
	a := r.agentName(agent)
	v, _ := result.Data.(launcher.TaskListResult)
	if j.kept != nil {
		r.keptStatus(j.kept, v, err)
		return
	}
	if j.passive {
		if err == nil && v.State == "on" && !v.Armed {
			if v.RecoveryNeeded {
				r.report(m, a+"'s last list turn needs recovery. Restart the host, then /continue resume "+a+".")
			} else {
				r.report(m, "Continuing for "+a+" is paused because the host stopped. No interrupted turn runs again by itself. /continue resume "+a+" goes on with what was left.")
			}
		}
		return
	}
	if err != nil {
		if errors.Is(err, ErrConfig) {
			r.report(m, "This command isn't available here; nothing was sent. Open a new terminal window.")
			return
		}
		code := launcher.Code(r.code(err))
		var refusal interface {
			OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string)
		}
		if errors.As(err, &refusal) {
			code, _, _ = refusal.OwnerRefusal()
		}
		advice := r.advice(&m, string(code))
		switch code {
		case launcher.InvalidBinding:
			advice = "The host doesn't know that agent. Use /reconnect to refresh the names."
		case launcher.InvalidCommand:
			advice = "The host doesn't support this /continue command. Use matching versions of dwarf-harness."
		case launcher.Busy, launcher.NotReady, launcher.Unauthorized, launcher.Incompatible, launcher.WrongColony, launcher.CommandMismatch, launcher.TooLarge, launcher.Closed:
			// Definite refusals; the ordinary host advice applies.
		default:
			// In particular, unavailable can mean an uncertain ledger write.
			if change {
				r.lostList(j)
				return
			}
		}
		if change {
			advice += " Nothing changed."
		}
		r.report(m, advice)
		return
	}
	if v.Outcome == "applied" && q.Action == "off" {
		r.offKept(agent)
	}
	if v.Outcome == "upgrade_notice_required" && q.Action == "on" && !q.NoticeShown {
		r.report(m, "This change upgrades the colony: older versions of dwarf-harness will no longer open it, but nothing in the colony is lost.")
		if r.written == nil {
			q.NoticeShown = true
			j.command.Arguments = q
			r.pending = slices.Insert(r.pending, 0, j)
		}
		return
	}
	if v.TurnID != (uuid.UUID{}) {
		turn := turnMessage(lineIDs{agent: agent, context: v.TaskContextID, turn: v.TurnID})
		m.ids, m.subject = turn.ids, turn.subject
	}
	m.record = uint64(max(v.ThroughSeq, v.EffectSequence))
	m.id("run", v.RunID)
	m.id("task", v.TaskID)
	if r.cfg.Format == Log {
		action := q.Action
		if !change {
			action = "status"
		}
		r.logList(m, action, v)
		return
	}
	switch v.Outcome {
	case "status":
		r.listStatus(m, agent, v)
	case "applied":
		deadline := time.Unix(0, v.DeadlineUTCNS)
		switch q.Action {
		case "on":
			r.report(m, fmt.Sprintf("Continuing is on for %s: at most %s, no new turn after %s (%s), at most %s for its list turns. Existing rights and spending ceilings still apply. /continue off %s lets the current turn finish and starts no other; /continue stop %s stops now.", a, quantity(v.MaxTurns, "turn", "turns"), deadline.Format("15:04"), j.listDuration, listAllowance(v), a, a))
		case "resume":
			if v.HoldCleared {
				r.report(m, "The message hold for "+a+" is cleared. Its list can go on without your message.")
				return
			}
			r.report(m, fmt.Sprintf("Continuing is on again for %s with what was left: %s, %s, %s. No interrupted turn is run again by itself.", a, quantity(v.MaxTurns-v.TurnsStarted, "turn", "turns"), listTime(v), listLeft(v.RemainingMicros)))
		case "off":
			text := "Continuing is off for " + a + "."
			if v.RecoveryNeeded {
				text += " Its last turn needs recovery. Restart the host."
			} else if v.TurnRunning {
				text += " Its current turn will finish; no other will start."
			}
			r.report(m, text)
		case "stop":
			text := "Continuing stopped for " + a + "."
			if v.RecoveryNeeded {
				r.report(m, text+" Its last turn needs recovery. Restart the host; there is no live turn to cancel.")
				return
			}
			if v.CancelFailed {
				r.report(m, text+" The cancellation of its current turn is uncertain.")
				r.lostList(j)
				r.report(m, "If the turn is still running, use /cancel in its context.")
				return
			}
			if v.TurnRunning {
				text += " Its current turn is being cancelled. Work already sent may still finish; money reserved for it stays reserved until its outcome is known."
			}
			r.report(m, text)
		}
	case "already_on":
		r.report(m, "Continuing is already on for "+a+"; nothing changed.")
	case "turn_unended":
		r.report(m, a+"'s last list turn has not ended yet; nothing changed. Wait for it to end. If it needs recovery, restart the host, then /continue resume "+a+".")
	case "no_run":
		r.report(m, a+" has no continuing run; nothing changed.")
	case "invalid_limits":
		r.report(m, "The limits were refused. Nothing changed for "+a+".")
	case "unsupported":
		r.report(m, "This version cannot read the continuing state for "+a+". Nothing changed. Open the colony with a matching version of dwarf-harness.")
	case "prerequisite_missing":
		r.listNeeds(m, agent, v.Missing, q.Action == "resume")
	default:
		_, reason, next := r.listReason(agent, v)
		switch q.Action {
		case "resume":
			r.report(m, "Continuing for "+a+" cannot resume: "+reason+". "+next)
		case "on":
			text := "Nothing started for " + a + ": " + reason + "."
			if v.Reason == "prerequisite_missing" || v.Reason == "start_refused" {
				text += " " + next
			}
			r.report(m, text)
		default:
			r.report(m, "Nothing changed for "+a+": "+reason+". "+next)
		}
	}
}

func listAllowance(v launcher.TaskListResult) string {
	return money(strconv.FormatInt(v.AllowanceMicros, 10))
}

func listLeft(amount string) string {
	if strings.HasPrefix(amount, "-") {
		return "$0.00"
	}
	return money(amount)
}

func listTime(v launcher.TaskListResult) string {
	return durationText(max(0, time.Until(time.Unix(0, v.DeadlineUTCNS))))
}

func (r *runner) listStatus(m message, agent uuid.UUID, v launcher.TaskListResult) {
	a, current := r.agentName(agent), "none"
	if v.CurrentContextID != (uuid.UUID{}) {
		current = r.title(lineIDs{agent: agent, context: v.CurrentContextID})
	}
	var state string
	switch {
	case v.RecoveryNeeded:
		state = "stopped: its last turn needs recovery. Restart the host, then /continue resume " + a + " if you want it to go on"
	case v.State == "on" && !v.Armed:
		state = "paused: the host stopped or a turn was interrupted"
	case v.State == "on" && v.Holding:
		state = "on, waiting for your message"
	case v.State == "on" && v.TurnRunning:
		state = "on, working on " + current
	case v.State == "on" && current != "none":
		state = "on, waiting for " + a + "/" + current + " to be free"
	case v.State == "on":
		state = "on"
	case v.Reason == "owner_off" && v.TurnRunning:
		state = "off after its current turn"
	case v.Reason == "owner_stop" && v.TurnRunning:
		state = "stopping"
	case v.Reason == "owner_off" || v.Reason == "owner_stop":
		state = "off"
	default:
		word, reason, next := r.listReason(agent, v)
		state = word + ": " + reason + ". " + strings.TrimSuffix(next, ".")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: continuing is %s.\nCurrent task: %s. Turns: %d of %d. Time left: %s.\nMoney for list turns: %s spent, %s reserved, %s left of %s. /spend shows everything.", a, state, current, v.TurnsStarted, v.MaxTurns, listTime(v), money(v.SettledMicros), money(v.HeldMicros), listLeft(v.RemainingMicros), listAllowance(v))
	if over, ok := strings.CutPrefix(v.RemainingMicros, "-"); ok {
		fmt.Fprintf(&b, " Over the limit by %s.", money(over))
	}
	fmt.Fprintf(&b, "\nTasks not finished: %d", v.Unfinished)
	for i, task := range v.Tasks {
		text := strings.ReplaceAll(task.State, "_", " ")
		if task.WaitReason != "" {
			text = "waiting for " + strings.ReplaceAll(task.WaitReason, "_", " ")
		}
		fmt.Fprintf(&b, "\n %d. %s - %s", i+1, r.title(lineIDs{agent: agent, context: task.ContextID}), escape(text))
	}
	if more := v.Unfinished - len(v.Tasks); more > 0 {
		fmt.Fprintf(&b, "\nand %d more; /tasks lists them.", more)
	}
	r.report(m, b.String())
}

func yieldText(reason string) string {
	switch reason {
	case "task_boundary":
		return "Turn ended at the task boundary; no further model call was needed. There is no final answer."
	case "money_limit":
		return "Turn ended: the next model call's full maximum would not fit the continuing money limit. Nothing was sent."
	default:
		return "Turn ended without a final answer."
	}
}

func listItem(cause string) string {
	switch cause {
	case "settings_missing":
		return "settings for this task context"
	case "route_unavailable", "route_missing", "route_revision":
		return "an available model route"
	case "credential_missing":
		return "a credential for its model route"
	case "spend_ceiling_missing":
		return "a spending ceiling"
	case "spend_disabled":
		return "spending enabled"
	case "right_turn_start":
		return "the right to start a turn"
	case "right_model_call":
		return "the right to call the model"
	case "right_task_start", "right_task_submit":
		return "the right to start and submit its tasks"
	case "right_task_complete":
		return "the right to mark its submitted tasks done"
	case "right_description_read":
		return "the right to read the task description"
	case "eligibility_held":
		return "permission to work"
	default:
		return ""
	}
}

func listGive(a, cause string) string {
	switch cause {
	case "right_task_start", "right_task_submit":
		return "/tools give " + a + " tasks"
	case "right_task_complete":
		return "/tools give " + a + " finish"
	}
	return ""
}

func (r *runner) listNeeds(m message, agent uuid.UUID, rows []launcher.TaskListNeed, resume bool) {
	a := r.agentName(agent)
	header := "Nothing started for " + a + "; it needs:"
	if resume {
		header = "Continuing for " + a + " cannot resume; it needs:"
	}
	lines := []string{header}
	type group struct {
		seen  map[uuid.UUID]bool
		names []string
	}
	var tasks, finish bool
	var items []string
	groups := make(map[string]*group)
	for _, need := range rows {
		switch need.Cause {
		case "right_task_start", "right_task_submit":
			tasks = true
			continue
		case "right_task_complete":
			finish = true
			continue
		}
		item := listItem(need.Cause)
		g := groups[item]
		if g == nil {
			g = &group{seen: make(map[uuid.UUID]bool)}
			groups[item] = g
			items = append(items, item)
		}
		if !g.seen[need.ContextID] && len(g.names) < 8 {
			g.names = append(g.names, r.listSelector(lineIDs{agent: agent, context: need.ContextID}))
		}
		g.seen[need.ContextID] = true
	}
	if tasks {
		lines = append(lines, listItem("right_task_start")+": "+listGive(a, "right_task_start"))
	}
	if finish {
		lines = append(lines, listItem("right_task_complete")+": "+listGive(a, "right_task_complete"))
	}
	for _, item := range items {
		// A grant of tasks covers the description as well as start and submit.
		if tasks && item == listItem("right_description_read") {
			continue
		}
		g := groups[item]
		where := strings.Join(g.names, ", ")
		if more := len(g.seen) - len(g.names); more > 0 {
			where += fmt.Sprintf(" and %d more", more)
		}
		text := item + ". Give or repair it with the setup commands while the host is stopped."
		if item == "" {
			text = fmt.Sprintf("a cause this window can't name. See /cause @%d.", r.messages.count+1)
		}
		lines = append(lines, where+": "+text)
	}
	r.report(m, strings.Join(lines, "\n"))
	r.report(m, "Nothing was given.")
}

func (r *runner) listReason(agent uuid.UUID, v launcher.TaskListResult) (word, reason, next string) {
	a := r.agentName(agent)
	t := "its task"
	if v.TaskContextID != (uuid.UUID{}) {
		t = r.title(lineIDs{agent: agent, context: v.TaskContextID})
	}
	dependency := ""
	if v.Reason == "dependency_unlanded" || v.Reason == "dependency_stale" {
		dependency = r.listSelector(lineIDs{agent: r.owners[v.RelatedContextID], context: v.RelatedContextID})
	}
	return listReasonText(v, a, t, dependency, r.messages.count+1)
}

func listReasonText(v launcher.TaskListResult, a, t, dependency string, n uint64) (word, reason, next string) {
	c := a + "/" + t
	resume := "/continue resume " + a
	word = "stopped"
	switch v.Reason {
	case "list_done":
		reason, next = "all its assigned tasks are done", "Nothing was landed by this; use /land for each context you want on main."
	case "no_ready_task":
		reason, next = "none of its tasks is ready", "/tasks shows what each waits for; "+resume+" when one is ready."
	case "answer_needed", "decision_needed":
		word, reason = "paused", t+" needs an answer from you"
		if v.Reason == "decision_needed" {
			reason = t + " is on hold for your decision"
		}
		next = "Send it in " + c + " (/context " + c + ", then your message), then " + resume + "."
	case "review_needed":
		word, reason, next = "paused", t+" has a review open", "When the review is finished, "+resume+"."
	case "task_failed", "task_cancelled", "assignment_changed":
		reason = t + map[string]string{"task_failed": " failed", "task_cancelled": " was cancelled", "assignment_changed": " is no longer assigned to " + a + " here"}[v.Reason]
		next = resume + " goes on with the next task."
	case "turn_failed":
		reason, next = "its turn on "+t+" failed", fmt.Sprintf("See /cause @%d. If the turn hasn't ended, restart the host for recovery. Then %s.", n, resume)
	case "turn_cancelled":
		word, reason, next = "paused", "you cancelled its turn on "+t, resume+" when it should go on."
	case "no_progress":
		reason, next = "two turns on "+t+" ended without a changed file, a changed handoff or a submission", "Look at "+c+", then "+resume+" to try again."
	case "turn_limit", "time_limit", "money_limit":
		next = "Start a new run with /continue on and all three limits."
		switch v.Reason {
		case "turn_limit":
			reason = "its turn limit is used up"
		case "time_limit":
			reason = "its time limit has passed"
		case "money_limit":
			reason = "the next model call's full maximum would not fit its money limit"
			if v.RemainingMicros != "" {
				reason += " (" + listLeft(v.RemainingMicros) + " left of " + listAllowance(v) + ")"
			}
			next += " Money already reserved stays reserved until its outcome is known."
		}
	case "prerequisite_missing", "start_refused":
		word = "paused"
		item := listItem(v.Cause)
		if item == "" {
			reason = t + " could not start: a cause this window can't name"
			next = fmt.Sprintf("See /cause @%d.", n)
		} else if v.Reason == "start_refused" {
			reason, next = t+"'s turn was refused before it started ("+item+")", "Repair it, then "+resume+"."
		} else {
			reason = t + " needs " + item
			next = "Give or repair it with the setup commands while the host is stopped, then " + resume + ". Nothing was given."
			if command := listGive(a, v.Cause); command != "" {
				next = "Use " + command + ", then " + resume + ". Nothing was given."
			}
		}
	case "dependency_unlanded", "dependency_stale":
		word = "paused"
		if v.Reason == "dependency_unlanded" {
			reason, next = t+" depends on "+dependency+", whose change is not on main yet", "/land "+dependency+", wait for its result, then "+resume+"."
		} else {
			reason, next = t+"'s working copy is older than "+dependency+"'s landed change and was not replaced", "Assign "+t+" to a fresh work context, then "+resume+"."
		}
	default:
		reason, next = "this build cannot read the continuing state", "Open the colony with a matching version of dwarf-harness."
	}
	return word, reason, next
}

func (r *runner) logList(m message, action string, v launcher.TaskListResult) {
	r.logMessage(m, m.ids, "continue", fmt.Sprintf("run=%s agent=%s task=%s turn=%s action=%s outcome=%s state=%s reason=%s cause=%s turns=%d max_turns=%d deadline_utc_ns=%d allowance_micros=%d settled_micros=%s held_micros=%s remaining_micros=%s armed=%t holding=%t turn_running=%t cancel_failed=%t recovery_needed=%t", v.RunID, m.ids.agent, v.TaskID, v.TurnID, action, v.Outcome, v.State, v.Reason, v.Cause, v.TurnsStarted, v.MaxTurns, v.DeadlineUTCNS, v.AllowanceMicros, v.SettledMicros, v.HeldMicros, v.RemainingMicros, v.Armed, v.Holding, v.TurnRunning, v.CancelFailed, v.RecoveryNeeded))
	for _, row := range v.Missing {
		r.logMessage(m, m.ids, "continue", fmt.Sprintf("task=%s context=%s cause=%s", row.TaskID, row.ContextID, row.Cause))
	}
	for _, row := range v.Tasks {
		r.logMessage(m, m.ids, "continue", fmt.Sprintf("task=%s context=%s state=%s wait=%s", row.TaskID, row.ContextID, row.State, row.WaitReason))
	}
}

func (r *runner) listEvent(m message, notice session.TaskListChange) {
	change, agent := notice.Change, m.ids.agent
	switch change.Action {
	case "stop", "resume":
		r.dropKept(agent)
	case "off":
		r.offKept(agent)
	case "end":
		delete(r.listStarts, agent)
		if k := r.kept[agent]; k != nil && !k.sending {
			// A broken turn can stop the list without a native ending.
			if change.Reason == "turn_failed" {
				r.dropKept(agent)
			} else {
				r.sendKept(k)
			}
		}
	}
	if change.Action == "turn" && r.cfg.Format == Plain {
		// Allocation can be refused before a turn is bound. Announce only a
		// real start, when the corresponding turn.started arrives.
		if r.listStarts == nil {
			r.listStarts = make(map[uuid.UUID]ledger.RuntimeTaskListChanged)
		}
		r.listStarts[agent] = change
	}
	if change.Action != "end" && r.cfg.Format == Plain {
		return
	}
	v := launcher.TaskListResult{RunID: change.RunID, TurnID: change.TurnID, State: change.State, Reason: change.Reason, Cause: change.Cause, TurnsStarted: change.TurnsStarted, MaxTurns: change.Limits.MaxTurns, DeadlineUTCNS: change.Limits.DeadlineUTCNS, AllowanceMicros: change.Limits.AllowanceMicros, RemainingMicros: notice.RemainingMicros, TaskContextID: notice.TaskContextID, RelatedContextID: notice.RelatedContextID}
	if change.TaskBinding != nil {
		v.TaskID = change.TaskBinding.TaskID
	}
	if change.TurnID != (uuid.UUID{}) {
		turn := turnMessage(lineIDs{agent: agent, context: notice.TaskContextID, turn: change.TurnID})
		m.ids, m.subject = turn.ids, turn.subject
	}
	m.id("run", change.RunID)
	m.id("task", v.TaskID)
	if r.cfg.Format == Log {
		r.logList(m, change.Action, v)
		return
	}
	word, reason, next := r.listReason(agent, v)
	r.report(m, "Continuing for "+r.agentName(agent)+" "+word+": "+reason+". "+next)
}

// A definite busy refusal has no binding. The window keeps one message, not
// a command to replay. A single status read closes the race where the ending
// reaches this window before the busy reply, or a different turn ends first.
type keptMessage struct {
	ids     lineIDs
	input   session.MessageSend
	wait    uuid.UUID
	ended   map[uuid.UUID]bool
	sending bool
}

func (r *runner) secondMessage(ids lineIDs) {
	r.report(message{ids: ids}, "This window is already keeping one message for "+r.agentName(ids.agent)+". The second message was not sent or kept.")
}

func (r *runner) dropKept(agent uuid.UUID) {
	if k := r.kept[agent]; k != nil {
		delete(r.kept, agent)
		text := "This window dropped your kept message for " + r.listSelector(k.ids) + ". It was not sent."
		if r.disconnected {
			text += " After /reconnect, if continuing is still on, the list waits for your message or /continue resume " + r.agentName(agent) + "."
		}
		r.report(message{ids: k.ids}, text)
	}
}

// Off prevents another list step. Only a bound turn can still deliver
// the ending this window is waiting for.
func (r *runner) offKept(agent uuid.UUID) {
	if k := r.kept[agent]; k != nil && !k.sending {
		if t := r.turns[k.wait]; t == nil || t.bound == 0 {
			r.dropKept(agent)
		}
	}
}

func (r *runner) keepMessage(j job, err error) bool {
	var refusal interface {
		OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string)
	}
	if !errors.As(err, &refusal) {
		return false
	}
	code, detail, _ := refusal.OwnerRefusal()
	if code != launcher.Busy || detail.Reason != "continuing_turn_active" {
		return false
	}
	agent := j.ids.agent
	a := r.agentName(agent)
	if j.kept != nil {
		r.report(message{ids: j.ids}, "Your kept message was refused again and was not sent. Send it when the turn ends, or /continue resume "+a+" to go on without it.")
		return true
	}
	if r.kept == nil {
		r.kept = make(map[uuid.UUID]*keptMessage)
	}
	k := &keptMessage{ids: j.ids, input: j.command.Arguments.(session.MessageSend), ended: make(map[uuid.UUID]bool)}
	r.kept[agent] = k
	if r.exit || slices.ContainsFunc(r.pending, func(p job) bool {
		q, ok := p.command.Arguments.(launcher.TaskListSet)
		return ok && q.AgentID == agent && (q.Action == "stop" || q.Action == "resume")
	}) {
		r.dropKept(agent)
		return true
	}
	r.report(j.metadata(session.CommandResult{}), a+" is in the middle of a turn. Your message for "+r.listSelector(j.ids)+" goes next, before any other list turn; this window sends it when the turn ends. /continue stop "+a+" stops the turn now.")
	r.pending = slices.DeleteFunc(r.pending, func(p job) bool {
		if p.command.Operation != "message.send" || p.ids.agent != agent {
			return false
		}
		r.secondMessage(p.ids)
		return true
	})
	check := listStatusJob(agent, true)
	check.kept = k
	r.pending = slices.Insert(r.pending, 0, check)
	return true
}

func (r *runner) keptStatus(k *keptMessage, v launcher.TaskListResult, err error) {
	if r.kept[k.ids.agent] != k || k.sending {
		return
	}
	if err != nil || v.Outcome != "status" || v.Reason == "owner_stop" || v.RecoveryNeeded || v.Reason == "turn_failed" && v.TurnRunning {
		r.dropKept(k.ids.agent)
		return
	}
	k.wait = v.TurnID
	if k.ended[k.wait] {
		r.sendKept(k)
	} else if v.Reason == "owner_off" {
		r.offKept(k.ids.agent)
	} else if !v.TurnRunning {
		r.sendKept(k)
	}
}

func (r *runner) sendKept(k *keptMessage) {
	if r.exit {
		r.dropKept(k.ids.agent)
		return
	}
	ids, input := k.ids, k.input
	ids.turn = uuid.NewV7()
	input.TurnID = ids.turn
	delete(r.kept, ids.agent)
	j := r.prepare(ids, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: ids.context, Operation: "message.send", Arguments: input})
	r.kept[ids.agent] = k
	if j == nil {
		r.dropKept(ids.agent)
		return
	}
	j.kept, k.sending = k, true
	r.pending = slices.Insert(r.pending[:len(r.pending)-1], 0, *j)
}

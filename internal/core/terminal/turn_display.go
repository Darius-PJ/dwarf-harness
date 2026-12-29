package terminal

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Separate metric coverage from the bytes actually displayed. Neither a
// snapshot nor a reconnect can reconstruct elapsed time or missed charges.
type turnDisplay struct {
	displayed           []byte
	speech              uint64
	result              ledger.RuntimeTurnResult
	ending              uint64
	start               time.Time
	seen                time.Duration
	incomplete          bool
	attempts            map[uuid.UUID]int64
	settled, micros     int64
	uncertain, omitCost bool
	holdShown           bool
	checkResults        map[uuid.UUID]bool // by run
	checksReported      map[uuid.UUID]bool // by tool
	tools               map[uuid.UUID]displayTool
	command             uint64 // requested, without a recorded finish
	commandProject      bool
}

type displayTool struct {
	start   ledger.RuntimeToolStarted
	webSite string
}

func (d *turnDisplay) resume() {
	if d.start.IsZero() {
		d.start = time.Now()
	}
}

func (d *turnDisplay) pause() {
	if !d.start.IsZero() {
		d.seen += time.Since(d.start)
		d.start = time.Time{}
	}
}

func (r *runner) gap(agent uuid.UUID) {
	for _, t := range r.turns {
		if t.ids.agent != agent || t.ended {
			continue
		}
		t.display.incomplete = true
		t.display.pause()
		r.flushTools(t)
	}
}

func (r *runner) finishTurn(t *turnState, v ledger.RuntimeTurnResult, sequence uint64) {
	if r.cfg.Format == Plain && !t.ended {
		t.display.pause()
		t.display.result = v
		t.display.ending = sequence
		r.flushTools(t)
	}
	t.ended, t.outcome = true, v.Outcome
	r.settle(t)
}

// Record only the consumed prefix. The raw suffix includes CRLF and excludes
// both markers and line breaks introduced by the terminal.
func (r *runner) speak(t *turnState, finish bool) {
	rest := r.markedLines(t.ids, "says", t.live, finish)
	n := len(t.live) - len(rest)
	if n == 0 {
		return
	}
	d := &t.display
	const maxDisplayed = 8 << 20
	chunk := t.live[:n]
	if len(chunk) >= maxDisplayed {
		d.displayed = append(d.displayed[:0], chunk[len(chunk)-maxDisplayed:]...)
	} else {
		if drop := len(d.displayed) + len(chunk) - maxDisplayed; drop > 0 {
			d.displayed = d.displayed[drop:]
		}
		d.displayed = append(d.displayed, chunk...)
	}
	t.live = rest
	if len(rest) == 0 {
		t.live = nil
	}
	r.rememberSpeech(t)
}

func (r *runner) logSpeech(t *turnState, text []byte) {
	r.logLine(t.ids, "live (provisional):", string(text))
	r.rememberSpeech(t)
}

func (r *runner) rememberSpeech(t *turnState) {
	d := &t.display
	if _, ok := r.messages.lookup(d.speech); !ok {
		m := turnMessage(t.ids)
		m.record = t.bound
		d.speech = r.remember(m)
	} else {
		r.messages.last = d.speech
	}
}

func (r *runner) finalRead(t *turnState, text string, err error) {
	m := turnMessage(t.ids)
	m.record = t.display.ending
	if err != nil {
		r.report(m, fmt.Sprintf("The recorded answer couldn't be read; live text isn't confirmed as its answer. Try /final @%d.", r.messages.count+1))
	} else {
		r.recordedAnswer(m, text, true, t.display.displayed)
	}
	r.ending(t)
}

func (r *runner) recordedAnswer(m message, text string, automatic bool, displayed []byte) {
	if text == "" {
		body := "The recorded answer is empty."
		if len(displayed) != 0 {
			body += " The text above came from earlier steps."
		}
		if !automatic {
			body = fmt.Sprintf("Turn @%d: %s", r.messages.first(m.subject), body)
		}
		r.report(m, body)
		return
	}
	if automatic && bytes.HasSuffix(displayed, []byte(text)) {
		return
	}
	header := "the live text was incomplete or different; the recorded answer is:"
	if !automatic {
		header = fmt.Sprintf("Recorded answer for turn @%d:", r.messages.first(m.subject))
	}
	r.writeService(r.label(m.ids) + ": " + header + "\n")
	r.markedLines(m.ids, "says", []byte(text), true)
	r.remember(m)
}

// Accept decimal strings because a colony-wide sum can exceed int64.
func money(micros string) string {
	total, ok := new(big.Int).SetString(micros, 10)
	if !ok || total.Sign() < 0 {
		return "an unknown amount"
	}
	var dollars, fraction big.Int
	dollars.QuoRem(total, big.NewInt(1_000_000), &fraction)
	digits := fmt.Sprintf("%06d", &fraction)
	return "$" + dollars.String() + "." + digits[:2] + strings.TrimRight(digits[2:], "0")
}

func durationText(d time.Duration) string {
	s := int64(d / time.Second)
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh %dm", s/3600, s/60%60)
	case s >= 60:
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	case s == 0 && d > 0:
		return "<1s"
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func (d *turnDisplay) metrics(calls int64) (string, bool) {
	elapsed := durationText(d.seen)
	if d.incomplete {
		elapsed = "time incomplete, " + elapsed + " seen here"
		if d.seen == 0 {
			elapsed = "time unknown"
		}
	}
	complete := !d.incomplete && !d.uncertain && !d.omitCost && d.settled == calls
	cost := "cost unknown"
	if complete || !d.omitCost && d.settled > 0 {
		cost = money(strconv.FormatInt(d.micros, 10))
		if !complete {
			cost = "cost incomplete, " + cost + " seen here"
		}
	}
	return elapsed + ", " + quantity(calls, "model call", "model calls") + ", " + cost, complete
}

func (r *runner) paid(m message, v ledger.RuntimePaidResult) {
	m.subject = launcher.InspectCause{Kind: "paid", ID: v.AttemptID}
	m.id("paid", v.AttemptID)
	m.sequence("paid_version", uint64(v.Version))
	if t := r.turns[m.ids.turn]; t != nil && t.ids == m.ids {
		d := &t.display
		if d.attempts == nil {
			d.attempts = make(map[uuid.UUID]int64)
		}
		if version, ok := d.attempts[v.AttemptID]; ok {
			if version == v.Version {
				return
			}
			// A different version supersedes the evidence seen here. Never
			// present the old charge plus a second charge or a correction.
			d.omitCost = true
		}
		d.attempts[v.AttemptID] = v.Version
		switch v.Kind {
		case "released_unsent":
		case "usage", "no_charge":
			if v.CostMicros == nil || *v.CostMicros < 0 || *v.CostMicros > math.MaxInt64-d.micros {
				d.omitCost = true
			} else {
				d.settled++
				d.micros += *v.CostMicros
			}
		case "correction":
			d.omitCost = true
		default:
			d.uncertain = true
			d.holdShown = true
		}
		if v.BoundViolation {
			d.uncertain = true
		}
	}
	switch v.Kind {
	case "usage", "no_charge", "released_unsent":
	case "correction":
		r.report(m, "Call costs changed; this turn's cost is incomplete here. See /spend.")
	default:
		r.report(m, unknownPayment("a model call", "its money"))
	}
	if v.BoundViolation {
		r.report(m, overrunText("A model call", "is"))
	}
}

func unknownPayment(call, amount string) string {
	return call + "'s outcome is unknown, so " + amount + " stays reserved. See /spend."
}

func overrunText(call, when string) string {
	return call + " exceeded its money limit; more paid work " + when + " blocked. Check /spend before changing the block."
}

func reasonText(reason string, n uint64) (string, string) {
	switch reason {
	case "authority_lost":
		return "permission, route or credential is no longer available", "Review the grants, model route and credential before new work."
	case "integrity":
		return "private history couldn't be verified", "Stop new work and run the doctor command with the host stopped."
	case "content_invalid":
		return "content was withheld by the guard", "Remove sensitive or invalid content at its source."
	case "unresolved_result":
		return "a call's result is unknown", "Check /timeline and any service involved before asking again. Check /spend for any money still reserved."
	case "provider_error":
		return "the model provider gave no usable result", "Check the provider's service status before sending that work again."
	case "request_too_large":
		return "the model request exceeded its limit", "Send a smaller request."
	case "cancelled":
		return "stopped by you", "Start new work only if still wanted."
	case "shutdown":
		return "stopped by the host", "Start new work only if still wanted."
	case "loop_limit", "deadline", "live_limit":
		return "a work limit stopped the turn", "Review the turn limits before new work."
	default:
		return "the stop reason can't be read by this build", fmt.Sprintf("Check /cause @%d before new work.", n)
	}
}

const (
	turnStarted  = "started"
	turnFinished = "finished"
)

func (r *runner) ending(t *turnState) {
	d := &t.display
	m := turnMessage(t.ids)
	m.record = d.ending
	for id := range d.attempts {
		m.id("paid", id)
	}
	m.sequence("bound", uint64(d.result.BoundSequence))
	m.sequence("ending", uint64(d.result.EndingSequence))
	metrics, complete := d.metrics(d.result.ModelCalls)
	clause := "no recorded answer"
	if len(d.displayed) != 0 {
		clause = "the live text isn't a recorded answer"
	}
	r.report(m, endingText(d.result.Outcome, d.result.Reason, clause, metrics, complete, d.holdShown, r.messages.count+1))
	d.displayed = nil
}

func endingText(outcome, reason, clause, metrics string, complete, holdShown bool, n uint64) string {
	switch outcome {
	case "yielded":
		return yieldText(reason)
	case "finished":
		prefix := turnFinished + "; "
		if complete {
			prefix = turnFinished + " in "
		}
		return prefix + metrics
	case "cancelled":
		return "cancelled; " + clause + " (" + metrics + "). Start new work only if still wanted."
	case "interrupted":
		return "cut off; can't resume; " + clause + " (" + metrics + "). Send that work again if still wanted."
	default:
		why, next := reasonText(reason, n)
		text := "FAILED: " + why + "; " + clause + " (" + metrics + ")."
		if reason != "unresolved_result" || !holdShown {
			text += "\n" + next
		}
		return text
	}
}

func (r *runner) historical(ids lineIDs, last *session.SnapshotTurn, opening bool) {
	if r.finalPrinted[ids.turn] {
		return
	}
	if r.finalPrinted == nil {
		r.finalPrinted = make(map[uuid.UUID]bool)
	}
	r.finalPrinted[ids.turn] = true
	m := turnMessage(ids)
	m.record = last.Sequence
	m.sequence("ending", uint64(last.Result.EndingSequence))
	when := ""
	if opening {
		when = " before this window opened"
	}
	switch last.Result.Outcome {
	case "yielded":
		if !opening {
			r.report(m, yieldText(last.Result.Reason))
		}
	case "finished":
		for _, ack := range r.messages.accepted {
			if ack.ids == ids {
				r.report(m, fmt.Sprintf("Your turn finished while updates were missing. Read the answer with /final @%d.", r.messages.count+1))
				break
			}
		}
	case "cancelled":
		r.report(m, "The last turn here was cancelled"+when+". It has no recorded answer.")
	case "interrupted":
		r.report(m, "The last turn here was cut off and can't resume. It has no recorded answer. Send that work again if still wanted.")
	default:
		reason, next := reasonText(last.Result.Reason, r.messages.count+1)
		if a := r.agents[ids.agent]; a != nil && last.Result.Reason == "unresolved_result" {
			for _, c := range a.Contexts {
				if c.ContextID == ids.context && c.UnknownHolds > 0 {
					next = ""
					break
				}
			}
		}
		r.report(m, strings.TrimSpace("The last turn here FAILED"+when+": "+reason+". It has no recorded answer. "+next))
	}
}

type turnRead uint8

const (
	turnOpening turnRead = iota
	turnUpdate
	turnRequested
	turnFinal
)

func (r *runner) plainTurn(ids lineIDs, v session.TurnView, source turnRead) {
	requested := source == turnRequested || source == turnFinal
	m := turnMessage(ids)
	m.record, m.turnRevision = v.BoundSequence, v.OwnerVersion
	m.id("operation_id", v.OperationID)
	if v.Result != nil {
		m.record = uint64(v.Result.EndingSequence)
	}
	n := r.messages.first(m.subject)
	prefix := ""
	if requested {
		prefix = fmt.Sprintf("Turn @%d ", n)
	}
	if v.Result != nil {
		if !requested {
			return
		}
		switch v.Result.Outcome {
		case "yielded":
			r.report(m, yieldText(v.Result.Reason))
		case "finished":
			r.report(m, prefix+fmt.Sprintf("finished. See /final @%d.", n))
		case "cancelled":
			r.report(m, prefix+"was cancelled. It has no recorded answer. Start new work only if still wanted.")
		case "interrupted":
			r.report(m, prefix+"was cut off. It can't resume and has no recorded answer. Send that work again if still wanted.")
		default:
			reason, next := reasonText(v.Result.Reason, r.messages.count+1)
			r.report(m, prefix+"FAILED: "+reason+". It has no recorded answer. "+next)
		}
		return
	}
	if source == turnFinal && v.State != "recovery_pending" {
		r.report(m, prefix+"has no recorded answer yet.")
		return
	}
	var state string
	switch v.State {
	case "admitted", "ready":
		state = "waiting to run"
	case "model_running":
		state = "waiting for the model"
	case "tool_running":
		state = "running a tool"
	case "waiting_resource":
		state = "waiting for a resource"
	case "eligibility_held":
		state = "held from continuing; review its work permissions"
	case "stopping":
		state = "stopping; not ended yet"
	case "finishing":
		state = "saving its ending; not ended yet"
	case "recovery_pending":
		state = "cut off; can't resume and recovery isn't finished." + r.onlineRecovery(ids) + " Restart the host to finish recovery before new work."
	default:
		r.report(m, fmt.Sprintf("%swork state unknown in this build. See /cause @%d.", prefix, r.messages.count+1))
		return
	}
	if source == turnOpening && r.turns[ids.turn] == nil && (v.State == "admitted" || v.State == "ready" || v.State == "model_running" || v.State == "tool_running") {
		state = "running since before this window opened"
	}
	if requested {
		prefix += "is "
		state += " (" + quantity(v.ModelCalls, "model call", "model calls") + " so far, cost incomplete)"
	}
	r.report(m, prefix+state)
}

func toolWords(operation string, target *ledger.Resource) (past, action string) {
	path := "a file (name unavailable)"
	if target != nil && target.PathPrefix != "" {
		path = quoteValue(target.PathPrefix)
	}
	switch operation {
	case "service.read", "service.change":
		return "called a service", "call a service"
	case "service.inspect":
		return "inspected service actions", "inspect service actions"
	case "web.read":
		return "read a web page", "read a web page"
	case "web.search":
		return "searched the web", "search the web"
	case "file.read":
		return "read " + path, "read " + path
	case "file.search":
		if target != nil && target.PathPrefix == "" {
			path = "the workspace root"
		}
		return "searched files under " + path, "search files under " + path
	case "file.write":
		return "wrote " + path, "write " + path
	case "file.edit":
		return "edited " + path, "edit " + path
	case "checks.run":
		return "checks finished", "run checks"
	case "context.inspect", "turn.inspect", "task.inspect":
		kind, _, _ := strings.Cut(operation, ".")
		return "read the " + kind + " status", "read the " + kind + " status"
	case "task.create":
		return "created a task", "create a task"
	case "task.claim":
		return "claimed a task", "claim a task"
	case "task.assign":
		return "assigned a task", "assign a task"
	case "task.reassign":
		return "reassigned a task", "reassign a task"
	case "task.start":
		return "started task work", "update the task"
	case "task.wait":
		return "paused task work", "update the task"
	case "task.resume":
		return "resumed task work", "update the task"
	case "task.submit":
		return "submitted task work", "update the task"
	case "task.cancel":
		return "cancelled task work", "update the task"
	case "task.complete":
		return "completed task work", "update the task"
	case "task.fail":
		return "marked task work failed", "update the task"
	case "task.list":
		return "read the task list", "read the task list"
	case "private.read":
		return "read private memory or handoff", "read private memory or handoff"
	case "private.write":
		return "updated private memory or handoff", "update private memory or handoff"
	case "artifact.read":
		return "read an artifact", "read the artifact"
	case "tools.discover":
		return "read the available tools", "read the available tools"
	default:
		return "", ""
	}
}

func toolMessage(m message, start ledger.RuntimeToolStarted, id uuid.UUID) message {
	m.subject = launcher.InspectCause{Kind: "tool", ID: id}
	m.id("tool", id)
	m.id("paid", start.AttemptID)
	m.id("command", start.EffectCommandID)
	m.id("grant_id", start.GrantID)
	if target := start.Target; target != nil {
		m.id("workspace_id", target.WorkspaceID)
		m.id("task", target.TaskID)
		m.id("target_agent_id", target.Binding.AgentID)
		m.id("target_context_id", target.Binding.ContextID)
	}
	return m
}

func (r *runner) flushTools(t *turnState) {
	for id, tool := range t.display.tools {
		start := tool.start
		if onlineAction(start.Operation) {
			r.report(toolMessage(message{ids: t.ids}, start, id), "The service action has no confirmed result in this window. It may have happened. Check /timeline and the service before asking for another action.")
			delete(t.display.tools, id)
			continue
		}
		r.report(toolMessage(message{ids: t.ids}, start, id), unknownToolText(start.Operation, start.Target, r.messages.count+1))
		delete(t.display.tools, id)
	}
}

func unknownToolText(operation string, target *ledger.Resource, n uint64) string {
	_, action := toolWords(operation, target)
	if action == "" {
		action = "use a tool"
	}
	return fmt.Sprintf("Started to %s; the result is unknown. Check /cause @%d before sending that work again.", action, n)
}

func (r *runner) finishTool(ids lineIDs, id uuid.UUID) displayTool {
	if t := r.turns[ids.turn]; t != nil && t.ids == ids {
		tool := t.display.tools[id]
		delete(t.display.tools, id)
		return tool
	}
	return displayTool{}
}

func (r *runner) commandEvent(m message, v session.CommandNotice) {
	m = toolMessage(m, r.finishTool(m.ids, v.ToolID).start, v.ToolID)
	m.sequence("command", v.Sequence)
	if t := r.turns[m.ids.turn]; t != nil && t.ids == m.ids {
		if r.cfg.Format == Plain {
			r.speak(t, true)
		}
		t.display.command = 0
		if v.Outcome == "" {
			t.display.command, t.display.commandProject = v.Sequence, v.Project
		}
	}
	if v.Reason == "host_lost" {
		for _, report := range r.connection.CommandRecovery {
			if report.Sequence == v.Sequence {
				return
			}
		}
	}
	notice := launcher.CommandNotice(v)
	row := launcher.TimelineRow{Kind: "cause", Sequence: int64(m.record), AgentID: m.ids.agent,
		ContextID: m.ids.context, TurnID: m.ids.turn, ToolID: v.ToolID, Command: &notice}
	r.showCommand(m, row)
}

func (r *runner) showCommand(m message, row launcher.TimelineRow) {
	v := *row.Command
	problem := v.Outcome == "not_started" || v.Reason != "" || v.Withheld || v.ReturnStopped || v.NotReturned != 0 || v.Unknown != 0 ||
		v.Cleanup == "pending" || v.ExitCode != nil && *v.ExitCode != 0
	if problem {
		r.lastRefusal = &row
	}
	if r.cfg.Format == Log {
		kind := "command.started"
		if v.Outcome != "" {
			kind = "command.finished"
		}
		r.logMessage(m, m.ids, "event", kind+" "+escape(toolsLogList(v))+" "+commandSentence(v, false, Log))
		return
	}
	r.report(m, commandSentence(v, false, Plain))
}

func commandSentence(v launcher.CommandNotice, historical bool, format Format) string {
	agent, where, cmd := escape(v.Agent), escape(v.Workspace), escape(v.Command)
	if where == "" && !historical {
		where = "(name unavailable)"
	}
	if cmd == "" {
		cmd = "(command text unavailable)"
	}
	hint := ""
	if v.Project {
		if where == "" {
			where = "the working copy"
		} else {
			where = "the working copy of " + where
		}
	} else if v.HasResults {
		hint = fmt.Sprintf(" Type /changes @%d to see which.", v.Sequence)
		if format == Log {
			hint = " /changes " + agent + " lists them."
		}
	}
	if where != "" {
		where = " in " + where
	}
	label := fmt.Sprintf("Command @%d", v.Sequence)
	seconds := strconv.FormatFloat(float64(v.LimitMS)/1000, 'f', -1, 64)
	const missingFiles = " The file results are unavailable; check what changed before trying again."
	var text string
	switch {
	case v.Reason == "host_lost":
		recovery := session.CommandRecovery{Sequence: v.Sequence, Agent: v.Agent, Directory: v.Directory,
			Closure: v.Closure, Cleanup: v.Cleanup, Interrupted: true, Project: v.Project, Applied: v.Applied, Unknown: v.Unknown}
		if !historical {
			return commandRecoveryText(recovery, true, format)
		}
		missing := ""
		if !v.HasResults {
			missing = missingFiles
		}
		text = recoveredCommand(recovery, true, format, "", missing)
	case v.Closure == "unconfirmed" || v.Reason == "command_unconfirmed":
		if historical {
			text = fmt.Sprintf("It wasn't confirmed that every process of command @%d ended. Its working copy was kept. Each start checks again.", v.Sequence)
		} else {
			text = fmt.Sprintf("It is unknown whether every process of command @%d ended. No files were returned; its working copy is kept at %s. Restart dwarf-harness; each start checks again.", v.Sequence, folderQuote(v.Directory))
		}
	case v.Outcome == "" && historical:
		text = fmt.Sprintf("%s was requested%s, without network: %s (limit %s s).", label, where, cmd, seconds)
	case v.Outcome == "":
		text = fmt.Sprintf("%s started%s, without network: %s (limit %s s).", label, where, cmd, seconds)
	case v.Outcome == "not_started":
		folder := "the colony's folder"
		if !historical {
			folder += " " + folderQuote(v.Directory)
		}
		text = commandRefusalText(agent, v.Reason, folder)
		if historical && v.Sequence != 0 {
			text = label + ": " + text
		}
	case v.Outcome == "stopped":
		reason := "the sandbox failed"
		switch v.Reason {
		case "cancelled":
			reason = "the turn was cancelled"
		case "timeout":
			reason = "it ran longer than " + seconds + " s"
		case "cpu_limit":
			reason = "it used more than 120 s of processor time"
		case "output_limit":
			reason = "it printed more than 1 MiB"
		case "right_taken":
			reason = "a right it needs was taken away"
		case "shutdown":
			reason = "dwarf-harness is shutting down"
		}
		text = label + " was stopped: " + reason + ". Every process ended; no files were returned."
	case v.Outcome == "exited" && v.ExitCode != nil:
		text = fmt.Sprintf("%s ended with exit code %d", label, *v.ExitCode)
		if format == Log || v.Project {
			text = fmt.Sprintf("%s exited %d", label, *v.ExitCode)
		}
		switch {
		case v.Reason == "command_return_bound":
			text += ". It changed more than 512 files or 16 MiB, or left more than 8,192 files, so none were returned."
		case v.Reason == "command_collect_failed":
			text += ", but its files couldn't be read back in time or completely, so none were returned."
		case historical && !v.HasResults:
			text += "."
			if v.Closure == "closed" {
				text += " Every process ended."
			}
			if v.NotReturned != 0 {
				text += " Not returned: " + quantity(int64(v.NotReturned), "file", "files") + "."
			}
			text += missingFiles
		case v.Applied == 0 && v.NotReturned == 0 && v.Unknown == 0 && !v.ReturnStopped:
			text += ". No files changed."
		default:
			if v.ReturnStopped {
				text += fmt.Sprintf(", but its files stopped coming back: %d changed", v.Applied)
			} else if format == Log || v.Project {
				text += ". " + quantity(int64(v.Applied), "file", "files") + " changed" + where
			} else if v.Applied == 1 {
				text += ". It changed one file" + where
			} else {
				text += fmt.Sprintf(". It changed %d files%s", v.Applied, where)
			}
			if v.NotReturned != 0 {
				text += fmt.Sprintf(", %d not returned", v.NotReturned)
			}
			if v.Unknown != 0 {
				text += fmt.Sprintf(", %d unknown", v.Unknown)
			}
			text += "." + hint
		}
	default:
		text = label + " has no confirmed result."
	}
	if v.Withheld && (historical || v.Outcome == "exited") {
		text += " The result was withheld from " + agent + " because its rights or the turn changed meanwhile. What was already done stays done."
	}
	if v.Reason == "host_lost" {
		return text // Recovery already reported its own cleanup decision.
	}
	if historical && v.Cleanup == "pending" {
		text += "\n" + label + " ended, but its working copy couldn't be removed then. Each start checks again."
	} else if v.Cleanup == "pending" {
		text += "\n" + label + " ended, but its working copy at " + folderQuote(v.Directory) + " couldn't be removed yet. The next start tries again."
	}
	return text
}

const searchBusy = "couldn't search the web: something else was using it. Nothing was sent."

func searchText(agent string, v launcher.WebSearched) string {
	text := agent + " searched the web: "
	if v.Results == 0 {
		text += "the search returned no results."
	} else if v.Results == 1 {
		text += "1 result."
	} else {
		text += fmt.Sprintf("%d results.", v.Results)
	}
	if v.Withheld == 1 {
		text += " 1 more was withheld."
	} else if v.Withheld > 1 {
		text += fmt.Sprintf(" %d more were withheld.", v.Withheld)
	}
	if len(v.WithheldSites) > 0 {
		text += " Sites not on " + agent + "'s list: " + escape(strings.Join(v.WithheldSites, ", "))
		text += ". To include a site: /tools give " + agent + " web SITE"
	}
	return text
}

func (r *runner) webEvent(m message, v session.WebNotice) {
	m = toolMessage(m, r.finishTool(m.ids, v.ToolID).start, v.ToolID)
	notice := launcher.WebNotice{ToolID: v.ToolID, Outcome: v.Outcome, Cause: launcher.WebCause(v.Cause)}
	r.lastRefusal = &launcher.TimelineRow{
		Kind: "cause", Sequence: int64(m.record), AgentID: m.ids.agent, ContextID: m.ids.context,
		TurnID: m.ids.turn, ToolID: v.ToolID, Web: &notice,
		Cause: &launcher.InspectionCause{Class: "refused", Code: v.Cause.Code, Evidence: "recorded"},
	}
	if r.cfg.Format == Log {
		r.logMessage(m, m.ids, "event", "web.refused "+toolsLogList(v))
		return
	}
	text := webText(r.agentName(m.ids.agent), notice.Cause)
	r.report(m, fmt.Sprintf("%s\nSee /cause @%d.", text, r.messages.count+1))
}

func (r *runner) folderEvent(m message, v session.FolderNotice) {
	start := r.finishTool(m.ids, v.ToolID).start
	m = toolMessage(m, start, v.ToolID)
	m.id("folder_id", v.FolderID)
	m.sequence("change", v.Change)
	if r.cfg.Format == Log {
		r.logMessage(m, m.ids, "event", "folder.finished "+toolsLogList(v))
		return
	}
	// A reconnect can catch up across a host restart. This window has
	// already shown the decision (including copy state) at opening.
	for _, report := range r.connection.FolderRecovery {
		if v.Change == uint64(report.Change) {
			return
		}
	}
	notice := launcher.FolderNotice{
		ToolID: v.ToolID, Operation: v.Operation, Outcome: v.Outcome, FolderID: v.FolderID,
		Folder: v.Folder, FolderPath: v.FolderPath, Path: v.Path, NewPath: v.NewPath,
		Cause: v.Cause, Change: int64(v.Change), Native: v.Native, Created: v.Created,
	}
	text := folderText(r.agentName(m.ids.agent), notice, false)
	if v.Outcome != "ok" {
		text += fmt.Sprintf(" See /cause @%d.", r.messages.count+1)
	}
	r.report(m, text)
}

// Use the recorded effect, not just the later disclosure decision. A
// historical result doesn't say whether an earlier copy is still kept.
func folderText(agent string, v launcher.FolderNotice, historical bool) string {
	file := folderQuote(v.Path) + " in " + escape(v.Folder)
	if v.Native == "unknown" || v.Cause == "recovered" {
		return folderRecoveryText(session.FolderRecovery{
			Agent: agent, Folder: v.Folder, Path: v.Path, NewPath: v.NewPath, Change: uint64(v.Change),
			Created: v.Created, Deleted: v.Operation == "folder.delete", Outcome: v.Native,
		})
	}
	if v.Native == "applied" && v.Outcome != "ok" {
		if v.Outcome == "denied" {
			text := fmt.Sprintf("%s changed %s (change @%d), but the result was withheld from %s because its rights or the turn changed meanwhile. The change stays", agent, file, v.Change, agent)
			if historical && !v.Created && v.NewPath == "" {
				return text + "." + checkEarlierCopy
			}
			return text + fmt.Sprintf("; /restore @%d undoes it.", v.Change)
		}
		return fmt.Sprintf("%s changed %s, then its turn stopped. The change stays. See change @%d in /changes.", agent, file, v.Change)
	}
	if v.Outcome != "ok" || v.Native == "not_applied" {
		return folderFailure(agent, v)
	}
	return folderAction(v, historical)
}

const checkEarlierCopy = " See /changes for whether the earlier content is still kept."

func folderAction(v launcher.FolderNotice, historical bool) string {
	path, folder := folderQuote(v.Path), escape(v.Folder)
	file := path + " in " + folder
	switch v.Operation {
	case "folder.read":
		return "read " + file
	case "folder.search":
		if v.Path == "" {
			return "searched files in " + folder
		}
		return "searched files under " + file
	case "folder.rename":
		return fmt.Sprintf("renamed %s to %s in %s (change @%d)", path, folderQuote(v.NewPath), folder, v.Change)
	case "folder.delete":
		if historical {
			return fmt.Sprintf("deleted %s from %s (change @%d).", path, folder, v.Change) + checkEarlierCopy
		}
		return fmt.Sprintf("deleted %s from %s (change @%d; /restore @%d puts it back)", path, folder, v.Change, v.Change)
	default:
		if v.Created {
			return fmt.Sprintf("created %s (change @%d)", file, v.Change)
		}
		action := "rewrote"
		if v.Operation == "folder.edit" {
			action = "edited"
		}
		if historical {
			return fmt.Sprintf("%s %s (change @%d).", action, file, v.Change) + checkEarlierCopy
		}
		return fmt.Sprintf("%s %s (change @%d; /restore @%d puts the earlier content back)", action, file, v.Change, v.Change)
	}
}

func folderFailure(who string, v launcher.FolderNotice) string {
	folder := escape(v.Folder)
	file := folderQuote(v.Path) + " in " + folder
	switch v.Cause {
	case "folder_missing":
		text := who + " couldn't use " + folder + ": the folder isn't where it was when given. It was moved, renamed or replaced, or its drive is absent. Put it back"
		if v.FolderPath == "" {
			return text + "; or see /tools " + who + " for the recorded path, take the right away and give the folder again where it is now."
		}
		right := "change"
		if v.Operation == "folder.read" || v.Operation == "folder.search" {
			right = "read"
		}
		return text + "; or /tools take " + who + " " + right + " folder " + folderQuote(v.FolderPath) + " and give the folder again where it is now."
	case "folder_file_absent":
		return "There is no file " + file + "."
	case "folder_path_refused":
		return who + " asked for " + file + ", which isn't an ordinary file inside the folder: a link, a junction, a file with a second name elsewhere, Git data, or a name Windows reserves. Nothing was read or changed."
	case "folder_not_local":
		return file + ` is stored online only, and dwarf-harness doesn't download files. In File Explorer choose "Always keep on this device" for it, then let ` + who + " try again."
	case "folder_not_text":
		return file + " isn't text this tool handles. It must be UTF-8 text (a file saved as UTF-16 by an older Windows program isn't) and within the size limit: 1 MiB to change, less to read. Save it as UTF-8, or split it."
	case "folder_file_special":
		return who + " didn't change " + file + ": it is read-only, hidden, a system file or encrypted, or carries extra data or permissions of its own that a rewrite would lose. Change it yourself, or remove that property."
	case "folder_in_use":
		return who + " couldn't use " + file + ": another program has it open, or Windows refused access (permissions, or controlled folder access). Close the program or allow access, then let " + who + " try again."
	case "folder_conflict":
		return who + " didn't change " + file + ": the file isn't what " + who + " last read, the new name is taken, or the text to replace wasn't there exactly once. Nothing was overwritten; " + who + " has to read it again."
	case "folder_failed":
		return who + "'s change to " + file + " failed and nothing was changed: the disk didn't accept the write, or the colony couldn't keep a copy. Check free space and the drive."
	case "authority_lost":
		return who + "'s change to " + file + " was stopped before it went in, because the right was taken away or the turn ended. Nothing was changed."
	}
	if v.Outcome == "denied" {
		return "A tool call was refused before it ran: the agent asked for a tool it can't use, named something its rights don't cover, or the right or the turn changed meanwhile. Nothing was done. /tools " + who + " shows its rights."
	}
	if v.Outcome == "invalid_argument" {
		return who + "'s request for " + file + " wasn't valid. Nothing was done."
	}
	if v.Outcome == "too_large" {
		return who + "'s result for " + file + " was too large. Ask for a narrower search."
	}
	if v.Operation == "folder.read" || v.Operation == "folder.search" {
		return who + "'s read of " + file + " was cut off before it finished and won't be restarted."
	}
	return who + " couldn't finish the change to " + file + ". Check the file and /changes."
}

func (r *runner) toolResult(m message, v ledger.RuntimeToolResult) {
	tool := r.finishTool(m.ids, v.ToolID)
	start := tool.start
	if t := r.turns[m.ids.turn]; t != nil && t.ids == m.ids && t.display.checksReported[v.ToolID] {
		delete(t.display.checksReported, v.ToolID)
		return
	}
	m = toolMessage(m, start, v.ToolID)
	m.sequence("started", uint64(v.StartedSequence))
	m.sequence("receipt", uint64(v.EffectReceiptSequence))
	text := r.toolResultText(&m, start.Operation, v.Outcome, start.Target, tool.webSite, r.names[m.ids.agent], v.EffectReceiptSequence != 0, r.messages.count+1)
	r.report(m, text)
}

func (r *runner) toolResultText(m *message, operation, outcome string, target *ledger.Resource, site, name string, receipt bool, n uint64) string {
	past, action := toolWords(operation, target)
	if action == "" {
		var text string
		switch operation {
		case "unrecognized":
			command := "/tools"
			if name != "" {
				command += " " + escape(name)
			}
			text = "A tool call was refused before it ran: the agent asked for a tool that doesn't exist, doesn't hold the right for it, or named something its rights don't cover. Nothing was done. " + command + " shows its rights."
		case "invalid_argument":
			text = "A tool call wasn't valid, so nothing was done; the agent was told what to correct."
		default:
			text = "A tool returned a result without its operation details; its effect is unknown."
			if outcome == "denied" || outcome == "invalid_argument" {
				text = "A tool was refused; its operation details are missing."
			}
		}
		return fmt.Sprintf("%s See /cause @%d.", text, n)
	}
	if outcome == "ok" {
		if operation == "web.read" && site != "" {
			past = "read a page of " + escape(site)
		}
		return past
	}
	text := "couldn't " + action
	if outcome == "denied" && receipt {
		return fmt.Sprintf("%s: it was refused after it started. It may already have run; anything it changed stays changed. See /cause @%d.", text, n)
	}
	if operation == "checks.run" {
		text = "checks didn't finish"
	}
	switch outcome {
	case "denied":
		text += ": not permitted; nothing was done."
	case "invalid_argument":
		text += ": the agent's request wasn't valid; nothing was done."
	case "busy":
		if operation == "web.search" {
			text = searchBusy
		} else {
			text += ": something else was using it."
		}
	case "conflict":
		text += ": it conflicted with the current state."
	case "too_large":
		text += ": it was over a size limit."
	case "unavailable":
		text += ": it wasn't available."
	case "unknown_effect":
		text += fmt.Sprintf("; whether it took effect is unknown. Check /cause @%d before sending that work again.", n)
	default:
		if _, ok := hostCauses[outcome]; ok {
			text += ": " + r.advice(m, outcome)
		} else {
			text += fmt.Sprintf(". See /cause @%d.", n)
		}
	}
	return text
}

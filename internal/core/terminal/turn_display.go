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
	tools               map[uuid.UUID]ledger.RuntimeToolStarted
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
		r.report(m, "a model call's outcome is unknown, so its money stays reserved. See /spend.")
	}
	if v.BoundViolation {
		r.report(m, "A model call exceeded its money limit; more paid work is blocked. Check /spend before changing the block.")
	}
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
		return "a model call's result is unknown", "Check /spend for any money still reserved."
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
	switch d.result.Outcome {
	case "yielded":
		r.report(m, yieldText(d.result.Reason))
	case "finished":
		prefix := "finished; "
		if complete {
			prefix = "finished in "
		}
		r.report(m, prefix+metrics)
	case "cancelled":
		r.report(m, "cancelled; "+clause+" ("+metrics+"). Start new work only if still wanted.")
	case "interrupted":
		r.report(m, "cut off; can't resume; "+clause+" ("+metrics+"). Send that work again if still wanted.")
	default:
		reason, next := reasonText(d.result.Reason, r.messages.count+1)
		text := "FAILED: " + reason + "; " + clause + " (" + metrics + ")."
		if d.result.Reason != "unresolved_result" || !d.holdShown {
			text += "\n" + next
		}
		r.report(m, text)
	}
	d.displayed = nil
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
		r.report(m, yieldText(last.Result.Reason))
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
		state = "cut off; can't resume and recovery isn't finished. Restart the host to finish recovery before new work."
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

func toolWords(v ledger.RuntimeToolStarted) (past, action string) {
	path := "a file (name unavailable)"
	if v.Target != nil && v.Target.PathPrefix != "" {
		path = quoteValue(v.Target.PathPrefix)
	}
	switch v.Operation {
	case "file.read":
		return "read " + path, "read " + path
	case "file.search":
		if v.Target != nil && v.Target.PathPrefix == "" {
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
		kind, _, _ := strings.Cut(v.Operation, ".")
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
	for id, start := range t.display.tools {
		_, action := toolWords(start)
		if action == "" {
			action = "use a tool"
		}
		r.report(toolMessage(message{ids: t.ids}, start, id), fmt.Sprintf("Started to %s; the result is unknown. Check /cause @%d before sending that work again.", action, r.messages.count+1))
		delete(t.display.tools, id)
	}
}

func (r *runner) toolResult(m message, v ledger.RuntimeToolResult) {
	var start ledger.RuntimeToolStarted
	if t := r.turns[m.ids.turn]; t != nil && t.ids == m.ids {
		start = t.display.tools[v.ToolID]
		delete(t.display.tools, v.ToolID)
		if t.display.checksReported[v.ToolID] {
			delete(t.display.checksReported, v.ToolID)
			return
		}
	}
	m = toolMessage(m, start, v.ToolID)
	m.sequence("started", uint64(v.StartedSequence))
	m.sequence("receipt", uint64(v.EffectReceiptSequence))
	past, action := toolWords(start)
	n := r.messages.count + 1
	if action == "" {
		var text string
		switch start.Operation {
		case "unrecognized":
			command := "/tools"
			if name := r.names[m.ids.agent]; name != "" {
				command += " " + escape(name)
			}
			text = "A tool call was refused before it ran: the agent asked for a tool that doesn't exist, doesn't hold the right for it, or named something its rights don't cover. Nothing was done. " + command + " shows its rights."
		case "invalid_argument":
			text = "A tool call wasn't valid, so nothing was done; the agent was told what to correct."
		default:
			text = "A tool returned a result without its operation details; its effect is unknown."
			if v.Outcome == "denied" || v.Outcome == "invalid_argument" {
				text = "A tool was refused; its operation details are missing."
			}
		}
		r.report(m, fmt.Sprintf("%s See /cause @%d.", text, n))
		return
	}
	if v.Outcome == "ok" {
		r.report(m, past)
		return
	}
	text := "couldn't " + action
	if v.Outcome == "denied" && v.EffectReceiptSequence != 0 {
		r.report(m, fmt.Sprintf("%s: it was refused after it started, because the agent's rights, the turn or the working copy changed meanwhile. It may already have run; anything it changed stays changed. See /cause @%d.", text, n))
		return
	}
	if start.Operation == "checks.run" {
		text = "checks didn't finish"
	}
	switch v.Outcome {
	case "denied":
		text += ": not permitted; nothing was done."
	case "invalid_argument":
		text += ": the agent's request wasn't valid; nothing was done."
	case "busy":
		text += ": something else was using it."
	case "conflict":
		text += ": it conflicted with the current state."
	case "too_large":
		text += ": it was over a size limit."
	case "unavailable":
		text += ": it wasn't available."
	case "unknown_effect":
		text += fmt.Sprintf("; whether it took effect is unknown. Check /cause @%d before sending that work again.", n)
	default:
		if _, ok := hostCauses[v.Outcome]; ok {
			text += ": " + r.advice(&m, v.Outcome)
		} else {
			text += fmt.Sprintf(". See /cause @%d.", n)
		}
	}
	r.report(m, text)
}

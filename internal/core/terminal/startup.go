package terminal

import (
	"fmt"
	"io"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func hostState(state string) string {
	switch state {
	case "booting":
		return "Starting the host."
	case "recovering":
		return "Recovering the colony; interrupted work won't restart."
	case "ready":
		return "Host ready."
	case "quiescing":
		return "Stopping the host; waiting for work and child processes to stop."
	case "stopped":
		return "Host stopped."
	default:
		return "This build can't read the host's state. Use matching builds before new work."
	}
}

// HostStateObserver reports lifecycle changes to a start or shutdown command.
func HostStateObserver(w io.Writer, format Format) func(launcher.HostStatusResult) {
	var revision int64
	var code launcher.Code
	return func(status launcher.HostStatusResult) {
		if status.LifecycleRevision > revision || status.Code != "" && status.Code != code {
			if format == Log {
				fmt.Fprintf(w, "[terminal] host %s %s\n", status.HostID, status.State)
			} else {
				fmt.Fprintln(w, "DwarfHarness:", hostState(status.State))
			}
			revision, code = status.LifecycleRevision, status.Code
		}
	}
}

// HostProblem gives a next step that works even when no prompt survives.
func HostProblem(code string) string {
	switch code {
	case "host_connection_lost", "closed", "disconnected", "outcome_unknown":
		return "The connection ended. The host's state is unknown. Use --attach with the same --colony-dir to check it."
	case "stale_revision", "command_mismatch":
		return "The host refused the command because its state or the request changed. Use --attach to check the host before trying again."
	case "previous_host_unclean":
		return "The last host didn't shut down cleanly. Work that was running then was cut off and won't restart. Open a window and check /spend for any money still reserved."
	case "host_timeout":
		return "The host didn't answer in time. Use --attach with the same --colony-dir to check it before trying again."
	case "stale_page":
		return "The list changed while it was being read. Use --attach with the same --colony-dir to get a fresh list."
	case "unauthorized", "incompatible", "wrong_colony", "busy", "protocol_error", "no_host",
		"non_host_holder", "host_stopping", "closure_unconfirmed", "not_ready",
		"unavailable", "no_startup_result", "endpoint_failed", "discovery_failed",
		"spawn_failed", "private_integrity", "process_unconfirmed", "service_recovery_pending":
		return plainCause(code, "", 0, false)
	default:
		return "This build can't explain the host's refusal. Check the colony directory and use matching builds before trying again."
	}
}

// WriteConnectionFailure reports a failed start, attach or shutdown outside Run.
func WriteConnectionFailure(w io.Writer, format Format, code string) error {
	if format == Log {
		return WriteHostCause(w, code)
	}
	_, err := fmt.Fprintln(w, "DwarfHarness:", HostProblem(code))
	return err
}

func (r *runner) opening(oldHost uuid.UUID) {
	var out strings.Builder
	if oldHost != (uuid.UUID{}) {
		out.WriteString("DwarfHarness: Reconnected; queued commands weren't resent.\n")
	} else {
		out.WriteString("DwarfHarness: Connected.\n")
	}
	var refs []lineIDs
	var example string
	for _, a := range r.connection.Agents {
		var titles []string
		separator := ", "
		for _, c := range a.Contexts {
			ids := lineIDs{agent: a.AgentID, context: c.ContextID}
			titles = append(titles, r.title(ids))
			if strings.Contains(c.Title, ",") {
				separator = "\n    "
			}
			if choice := r.choice(ids); choice == "" {
				refs = append(refs, ids)
			} else if example == "" && ids != r.selected {
				example = choice
			}
		}
		fmt.Fprintf(&out, "  %s: %s\n", r.agentName(a.AgentID), strings.Join(titles, separator))
	}
	switch {
	case len(r.connection.Agents) == 0:
		out.WriteString("  No context is enabled. Type /help.\n")
	case r.selected.context != (uuid.UUID{}):
		fmt.Fprintf(&out, "  You're talking to %s. Type a message, or /help.\n", r.label(r.selected))
	}
	if example != "" {
		fmt.Fprintf(&out, "  To switch: /context %s\n", example)
	}
	r.writeService(out.String())
	m := message{ids: r.selected, record: uint64(r.connection.ThroughSeq)}
	m.id("old_host_id", oldHost)
	r.remember(m)
	r.choices(refs)
	status := r.connection.HostStatus
	if status == nil || status.Startup == nil {
		r.window("The host's start-up report couldn't be read, so problems found at start-up are unknown. Type /reconnect.")
	} else {
		startupFindings(*status.Startup, &r.messages, r.report)
	}
	r.listFindings()
}

func quantity(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// WriteStartupReport shows a plain --host --no-terminal report. There is no
// session list here, only the counts recorded when this host started.
func WriteStartupReport(w io.Writer, summary *launcher.StartupSummary) {
	if summary == nil {
		fmt.Fprintln(w, "DwarfHarness: The host's start-up report couldn't be read, so problems found at start-up are unknown. Use --attach to check again.")
		return
	}
	startupFindings(*summary, nil, func(_ message, text string) {
		fmt.Fprintln(w, "DwarfHarness:", text)
	})
}

// Only an open window has message references and a prompt for inspection.
func startupFindings(summary launcher.StartupSummary, refs *messageBook, report func(message, string)) {
	window := func(text string) { report(message{}, text) }
	for _, code := range summary.Conditions {
		if refs == nil {
			window(HostProblem(code))
		} else {
			window(plainCause(code, "", 0, false))
		}
	}
	if n := summary.PendingPaid; refs == nil && n != 0 {
		window(quantity(n, "model-call reservation needs", "model-call reservations need") + " recovery; the amount still reserved isn't known here. Open a window and read /spend.")
	}
	if n := summary.UnresumableTurns; n != 0 {
		action := "Check /timeline"
		if refs == nil {
			action = "Open a window and check /timeline"
		}
		window(quantity(n, "turn was", "turns were") + " cut off and can't resume. " + action + " before sending that work again.")
	}
	if n := summary.IntegrityIssues; n != 0 {
		window(quantity(n, "problem was", "problems were") + " found in the colony's records when this host started. Stop new work and run the doctor command with the host stopped.")
	}
	for _, c := range summary.Credentials {
		if c.OtherVersions == 0 {
			continue
		}
		m := message{}
		m.id("credential_scope_id", c.ScopeID)
		m.id("credential_version", c.Version)
		name := "A model provider credential"
		if c.Provider == "anthropic" || c.Provider == "openai" {
			name = "An " + providerName(c.Provider) + " credential"
		}
		action := "Open a window to identify the credential before stopping the host."
		if refs != nil {
			action = fmt.Sprintf("See /details @%d for the credential IDs.", refs.count+1)
		}
		report(m, name+" has "+quantity(c.OtherVersions, "other active version", "other active versions")+" besides the one this host uses. "+action+" With the host stopped, use the credential revoke setup command to revoke any version you don't need.")
	}
	// Startup rows have no authorized origin. Group them by problem, never
	// borrowing a context or revealing a private recovery directory.
	groups := make(map[string][]uuid.UUID)
	var more int64
	if v := summary.Validation; v != nil {
		if v.Disabled != "" {
			window(plainCause(v.Disabled, "", 0, false))
		}
		for _, request := range v.Requests {
			state := "interrupted"
			if request.State == "recovery_pending" {
				state = request.State
			}
			groups[state] = append(groups[state], request.ValidationID)
		}
		more += v.More
	}
	if v := summary.MidTurn; v != nil {
		if v.Disabled != "" && (summary.Validation == nil || summary.Validation.Disabled == "") {
			window(plainCause(v.Disabled, "", 0, false))
		}
		for _, run := range v.Runs {
			switch run.State {
			case "interrupted", "recovery_pending", "quarantined", "cleanup_pending":
				groups[run.State] = append(groups[run.State], run.RunID)
			default:
				m := message{}
				m.id("validation", run.RunID)
				report(m, "A check run's recovery state is unknown. Restart the host before new work.")
			}
		}
		more += v.More
	}
	for _, state := range []string{"interrupted", "recovery_pending", "quarantined", "cleanup_pending"} {
		n := int64(len(groups[state]))
		if n == 0 {
			continue
		}
		m := message{}
		for _, id := range groups[state] {
			m.id("validation", id)
		}
		var text string
		switch state {
		case "interrupted":
			text = quantity(n,
				"check run was interrupted when the last host stopped. It didn't pass; run it again if still wanted.",
				"check runs were interrupted when the last host stopped. They didn't pass; run them again if still wanted.")
		case "recovery_pending":
			text = quantity(n,
				"check run still needs recovery: its process isn't confirmed stopped.",
				"check runs still need recovery: their processes aren't confirmed stopped.") + " Restart the host to try again; restarting Windows stops any such process."
		case "quarantined":
			text = quantity(n,
				"old check folder was set aside (quarantined) when this host started, because its process wasn't confirmed stopped. It won't be reused. Delete it only when no check process can be running, for example after restarting Windows.",
				"old check folders were set aside (quarantined) when this host started, because their processes weren't confirmed stopped. They won't be reused. Delete them only when no check process can be running, for example after restarting Windows.")
		case "cleanup_pending":
			text = quantity(n,
				"old check folder couldn't be cleaned up; its process is stopped.",
				"old check folders couldn't be cleaned up; their processes are stopped.") + " Restart the host to try again."
		}
		if state == "quarantined" || state == "cleanup_pending" {
			if refs == nil {
				text += " Open a window."
			}
			if n == 1 {
				text += folderAdvice
			} else {
				text += " /diagnostic on, then /storage shows where they are."
			}
		}
		report(m, text)
	}
	if more != 0 {
		action := "See /storage."
		if refs == nil {
			action = "Open a window and read /storage."
		}
		window(quantity(more, "more check run had problems at start-up and isn't", "more check runs had problems at start-up and aren't") + " counted above. " + action)
	}
}

func (r *runner) listFindings() {
	head := uint64(r.connection.ThroughSeq)
	for _, a := range r.connection.Agents {
		for _, c := range a.Contexts {
			m := message{ids: lineIDs{agent: a.AgentID, context: c.ContextID}, record: head}
			if n := c.QuarantinedChecks; n != 0 {
				if n == 1 {
					r.report(m, "1 check from this context may still be running after it should have stopped; its process and folder are kept. Stop work here and restart the host to recover it.")
				} else {
					r.report(m, fmt.Sprintf("%d checks from this context may still be running after they should have stopped; their processes and folders are kept. Stop work here and restart the host to recover them.", n))
				}
			}
			if n := c.UnknownHolds; n != 0 {
				r.report(m, money(c.UnknownHeldMicros)+" is still reserved for "+quantity(n, "model call whose outcome is unknown. It stays reserved until the call is settled.", "model calls whose outcome is unknown. It stays reserved until they are settled.")+" See /spend.")
			}
		}
	}
	h := r.connection.Health
	m := message{record: head}
	if n := h.UnlistedQuarantinedChecks; n != 0 {
		r.report(m, quantity(n,
			"check from a context this window doesn't list may still be running after it should have stopped. Restart the host to recover it.",
			"checks from contexts this window doesn't list may still be running after they should have stopped. Restart the host to recover them."))
	}
	if n := h.CheckRecoveryPending; n != 0 {
		r.report(m, quantity(n, "check folder is", "check folders are")+" waiting for recovery, so new landings are refused. Restart the host to try recovery again.")
	}
	switch h.ChecksFault {
	case "":
	case "checks_recording_failed":
		r.report(m, r.advice(&m, h.ChecksFault))
	default:
		r.report(m, "A host error left the state of the checks unknown; their processes may still be running. Don't start new checks; fix the storage problem and restart the host.")
	}
	if n := h.UnlistedUnknownHolds; n != 0 {
		r.report(m, money(h.UnlistedUnknownHeldMicros)+" is still reserved for "+quantity(n, "model call", "model calls")+" from contexts this window doesn't list. See /spend.")
	}
}

// ScopeBinding is one credential binding performed at startup: the version
// this launch bound and the scope's other active versions, which the owner
// may name as revoke_previous_version next time.
type ScopeBinding struct {
	ScopeID  uuid.UUID
	Provider string
	Version  uuid.UUID
	Others   []uuid.UUID
}

// WriteStartup reports each enabled context and each startup binding. It
// prints identities, versions and limits only: never a credential source kind,
// source locator or anything read from a source.
func WriteStartup(w io.Writer, s Settings, bound []ScopeBinding) error {
	var out strings.Builder
	for _, b := range bound {
		others := "none"
		if len(b.Others) != 0 {
			ids := make([]string, len(b.Others))
			for i, id := range b.Others {
				ids[i] = id.String()
			}
			others = strings.Join(ids, " ")
		}
		out.WriteString(render("[terminal]", "credential", fmt.Sprintf("scope %s provider %s bound version %s; other active versions: %s", b.ScopeID, b.Provider, b.Version, others)))
	}
	for _, c := range s.Contexts {
		task := "none"
		if c.TaskBinding != nil {
			task = c.TaskBinding.TaskID.String()
		}
		p := c.Policy
		out.WriteString(render(lineIDs{agent: c.AgentID, context: c.ContextID}.label(), "enabled", fmt.Sprintf("%q route %s version %d scope %s max_output_tokens %d task %s model_calls %d tool_calls %d timeout_ms %d live_bytes %d", c.DisplayTitle, c.RouteID, c.ExpectedRouteVersion, c.CredentialScopeID, c.MaxOutputTokens, task, p.MaxModelCalls, p.MaxToolCalls, p.TimeoutMS, p.MaxLiveBytes)))
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// WriteServiceStatus renders a trusted, passive snapshot before the interactive
// terminal exists. A nil snapshot reports unavailable recovery, never health.
// condition is a host-selected class, not an error's diagnostic text.
func WriteServiceStatus(w io.Writer, snapshot *session.ServiceSnapshot, condition string) error {
	var out strings.Builder
	if snapshot == nil {
		out.WriteString(render("[terminal]", "service-status", "recovery unavailable"))
	} else {
		out.WriteString(render("[terminal]", "service-status", fmt.Sprintf("through=%d source_through=%d", snapshot.ThroughSequence, snapshot.SourceThrough)))
		out.WriteString(renderServiceRecovery(snapshot.Recovery))
		for _, agent := range snapshot.Agents {
			out.WriteString(renderServiceView(agent))
		}
		out.WriteString(renderServiceOutages(snapshot.Outages, snapshot.ThroughSequence))
	}
	if condition != "" {
		out.WriteString(render("[terminal]", "service-condition", condition))
	}
	_, err := io.WriteString(w, out.String())
	return err
}

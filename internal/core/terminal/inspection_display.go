package terminal

import (
	"fmt"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// Recovery also records "unreachable" for a call in flight at host loss.
const recordedUnreachable = "No answer was recorded: the provider couldn't be reached, or the host stopped before the answer came. The message wasn't resent. Check the connection before sending it again."

func (r *runner) inspectionAdvice(code string, n uint64, m message) string {
	switch code {
	case "diagnostic_required":
		return "This export wasn't allowed diagnostic detail. Enable diagnostic mode and request diagnostic export; ordinary export stays redacted."
	case "export_selection_too_large":
		return "The export needs too many supporting records. Narrow its selection."
	case "export_agent_origins_too_large":
		return "This agent has worked in too many contexts for this export. Select one turn, task or landing; a shorter time range won't help."
	case "export_join_limit":
		return "This export has too many linked records. Keep the history and report the limit; shortening the time range won't remove earlier links."
	case "export_record_too_large":
		return "One export record exceeds the line limit. Keep it and choose a smaller supported record."
	case "export_body_selector_unavailable":
		return "That output file isn't in this export. Choose events, stdout or stderr from its timeline."
	case "export_body_selector_ambiguous":
		return "That output file matches several references. Choose another file; none was guessed."
	case "export_destination_unavailable":
		return "This connection can't identify managed storage. Reattach through the executable before exporting outside the colony."
	case "export_inside_colony":
		return "The destination is managed colony storage. Choose an existing private directory outside it."
	case "export_exists":
		return "The file already exists and wasn't changed. Choose a new file; export won't overwrite."
	case "export_incomplete":
		return "The export didn't finish as a verified file. Keep or remove the partial file, then retry to a new destination."
	case "export_io_failed":
		return "Writing or closing the export failed. Check access and free space, then use a new file; a footer alone doesn't prove the file was closed safely."
	case "spend_range_too_large":
		return "Too many model calls for this read. Choose a shorter range of start dates."
	case "task_facts_stale":
		if m.ids.agent != (uuid.UUID{}) {
			return fmt.Sprintf(`Tasks changed during this read. Start /tasks {"agent_id":"%s"} again.`, m.ids.agent)
		}
		return "Tasks changed during this read. Select the same agent and start /tasks again."
	case "inspection_output_no_default":
		return "No output selector has been shown here. Use /timeline to find one; no output was guessed."
	case "inspection_cause_no_default":
		return "No refusal has been shown here. Use /timeline to find a turn, tool, call, landing or command."
	case "inspection_output_unsupported":
		return "That source or file isn't supported output. Choose diagnostic, events, stdout or stderr from the timeline."
	case "inspection_command_output_not_kept":
		return "No output was kept for that command. If it's still running, try again after it ends."
	case "inspection_output_not_recorded":
		return "That ending or file isn't in this history. Choose an output selector shown by its timeline."
	case "not_recorded":
		return "No output body exists in this history. Choose another file; the body can't be reconstructed."
	case "artifact_unavailable":
		return "This output body was deliberately removed. Use a saved export or another file; this isn't corruption."
	case "artifact_missing":
		return "The output body is missing. Restore history and body backups, not an agent's working directory."
	case "artifact_corrupt":
		return "The output body failed verification. Restore history and body backups, not an agent's working directory."
	case "sealed", "withheld_local_content":
		text := "Output isn't shown in ordinary mode."
		if code == "sealed" {
			text = "This result is sealed. Diagnostic mode allows a guarded read here; it doesn't release the seal."
		}
		if m.canReadOutput() {
			return text + " To read what can be shown: " + r.outputCommand(n) + "."
		}
		return text + " See /help inspect."
	case "cause_not_recorded":
		return "No cause detail is available here. Use saved records; today's grants and budgets can't explain the past."
	case "cause_detail_not_recorded_or_unavailable":
		return "Only the broad outcome is available. Use saved records rather than guessing its cause from today's state."
	case "checks_refused_before_admission":
		return "Checks were refused before they started. Review the refusal, check names and read permissions."
	case "inspection_connection_lost":
		return "The connection ended. Type /reconnect, then start a new query; diagnostic mode resets."
	case "inspection_busy":
		return "The host is busy with another read. Try again after it finishes."
	case "inspection_not_ready":
		return "Inspection isn't ready. Check host startup before another query."
	case "inspection_stopping":
		return "The host is closing inspection. Wait for shutdown, then start or attach to a ready host."
	case "inspection_no_query":
		return "No query is unfinished here. Start /timeline before asking for more rows."
	case "inspection_cursor_lost":
		return "This query belongs to another connection or was discarded. Start a new query."
	case "inspection_invalid_selection":
		return "The arguments or range aren't valid; no selection was guessed. See /help inspect."
	case "inspection_read_failed":
		return "Verified history couldn't be read or closed; this isn't the end of history. Repair storage access before another query."
	case "inspection_unsupported_version":
		return "This build can't read a required record version. Restart with a supporting build."
	case "inspection_unsupported_host":
		return "This host doesn't provide inspection. Restart with a supporting matching build."
	case "inspection_inconsistent":
		return "History identities contradict one another. Keep the history and check integrity before new work."
	case "inspection_range_too_large":
		return "This read has too many linked records. Keep the history and use a build with enough inspection capacity."
	case "inspection_row_too_large":
		return "One row exceeds the reply limit. Keep that record and choose a smaller source range."
	case "record_unavailable":
		return "A history link is missing. Check the history and restore missing records from your backup."
	case "credential_guard_unavailable":
		return "The host can't check this detail for credentials. Rebind the needed credential in a host with the inspection guard before reading it."
	case "content_withheld":
		return "The credential guard withheld this detail. Remove sensitive content at its source; don't bypass the guard."
	case "unsupported_body":
		text := "This output can't be safely decoded; a raw view isn't available. Another output file may still be readable."
		if m.canReadOutput() && (m.output.Artifact == "events" || m.output.Artifact == "diagnostic") {
			return text + " Try " + r.outputFileCommand(n, "stderr") + "."
		}
		return text
	}
	return "This build can't explain the result. Keep the history and check /help inspect."
}

func (r *runner) queryLine(m message, kind, text string) {
	if r.cfg.Format == Log {
		r.logMessage(m, lineIDs{}, kind, text)
		return
	}
	r.reply(m, kind, text)
}

func (r *runner) finishOutput() {
	if len(r.outputLine) != 0 {
		r.markedLines(r.outputOrigin, "output", r.outputLine, true)
		r.outputLine = nil
	}
}

func rowMessage(row launcher.TimelineRow, origin message) message {
	m := message{ids: lineIDs{agent: row.AgentID, context: row.ContextID, turn: row.TurnID}, session: row.SessionID, record: uint64(row.Sequence), validation: row.ValidationID}
	m.id("command", row.OperationID)
	m.id("tool", row.ToolID)
	if row.Folder != nil {
		m.id("folder_id", row.Folder.FolderID)
		m.sequence("change", uint64(row.Folder.Change))
	}
	landing := row.RequestID != (uuid.UUID{}) && row.Kind != ledger.TypeLauncherCommandBound && row.Kind != ledger.TypePolicyActivationRequested && row.Kind != ledger.TypePolicyActivationHoldChanged && row.Kind != ledger.TypePolicyActivationEnded
	if landing {
		m.id("landing", row.RequestID)
	} else {
		m.id("request", row.RequestID)
	}
	m.id("workspace_id", row.WorkspaceID)
	m.id("generation_id", row.GenerationID)
	m.id("observation_id", row.ObservationID)
	if row.Task != nil {
		m.id("task", row.Task.TaskID)
		m.id("assignment_id", row.Task.AssignmentID)
	}
	paid := row.AttemptID != (uuid.UUID{}) && row.ValidationID == (uuid.UUID{})
	if paid {
		m.id("paid", row.AttemptID)
	} else {
		m.id("attempt", row.AttemptID)
	}
	switch {
	case row.Cause != nil && origin.subject.ID != (uuid.UUID{}):
		m.subject = origin.subject
	case row.ToolID != (uuid.UUID{}):
		m.subject = launcher.InspectCause{Kind: "tool", ID: row.ToolID}
	case landing:
		m.subject = launcher.InspectCause{Kind: "landing", ID: row.RequestID}
	case paid:
		m.subject = launcher.InspectCause{Kind: "paid", ID: row.AttemptID}
	case row.OperationID != (uuid.UUID{}):
		m.subject = launcher.InspectCause{Kind: "command", ID: row.OperationID}
	case row.TurnID != (uuid.UUID{}) && row.ValidationID == (uuid.UUID{}):
		m.subject = turnMessage(m.ids).subject
	}
	if row.Execution != nil {
		if row.Execution.DiagnosticSequence > 0 {
			m.output = launcher.InspectOutput{Sequence: row.Execution.DiagnosticSequence, Artifact: "diagnostic"}
		}
	} else if o := row.Output; o != nil && outputArtifact(o.Artifact) {
		m.output = launcher.InspectOutput{Sequence: o.SourceSequence, Artifact: o.Artifact}
	} else if (row.Cause != nil || row.Kind == ledger.TypeValidationAttemptFinished || row.Kind == ledger.TypeValidationMidTurnCheckFinished) && row.AttemptID != (uuid.UUID{}) && row.ValidationID != (uuid.UUID{}) {
		m.output = launcher.InspectOutput{Sequence: row.Sequence, Artifact: "diagnostic"}
	}
	return m
}

func (r *runner) checkCauseAdvice(code string, n uint64, m message) string {
	output := m.canReadOutput()
	if advice := r.checkAdvice(code, n, output); advice != "" {
		return advice
	}
	text := "The check didn't pass."
	if code == "required_failed" {
		text = "A required test failed."
	}
	if output {
		return text + " For output: " + r.outputCommand(n) + "."
	}
	return text + fmt.Sprintf(" See /timeline @%d.", n)
}

func (r *runner) inspectionRow(row launcher.TimelineRow, page launcher.InspectionPage, origin message) {
	m := rowMessage(row, origin)
	m.id("query_id", page.QueryID)
	m.sequence("as_of", uint64(page.ThroughSequence))
	if row.Output != nil && m.output.Sequence != 0 {
		if r.lastOutput == nil || r.lastOutput.output.Sequence != m.output.Sequence || r.lastOutput.output.Artifact != "diagnostic" {
			copy := m
			r.lastOutput = &copy
		}
	}
	if row.Online != nil {
		r.showOnline(m, *row.Online, row.Kind == "output", row.Text)
		return
	}
	if r.cfg.Format == Plain && row.Withheld == "" && row.Visibility != "sealed" {
		var fact string
		switch row.Kind {
		case ledger.TypeRuntimeOnlineServiceChanged:
			fact = "Recorded an online service connection or catalogue change."
		case ledger.TypeRuntimeOnlineActionRequested:
			fact = "Recorded a service request. This does not prove it was sent."
		case ledger.TypeRuntimeOnlineActionEnded:
			fact = "Recorded a service ending. The tool result gives the outcome."
		case ledger.TypeRuntimeToolStarted, ledger.TypeRuntimeToolResult:
			if onlineAction(row.Operation) || row.Operation == "service.inspect" {
				fact = fmt.Sprintf("Service tool %s: %s. See /cause @%d.", row.Operation, row.Status, r.messages.count+1)
			}
		}
		if fact != "" {
			r.report(m, fact)
			return
		}
	}
	if row.Command != nil {
		m.sequence("command", row.Command.Sequence)
		r.showCommand(m, row)
		return
	}
	var text string
	if row.Output != nil && row.Output.Artifact == "command" && row.Withheld == "" {
		text = fmt.Sprintf("Untrusted command output (command @%d):", row.Sequence)
		if r.cfg.Format == Log {
			r.logMessage(m, m.ids, "output", text+"\n"+row.Text)
			return
		}
	}
	if row.Web != nil || row.Cause != nil && row.Cause.Class != "search" {
		copy := row
		r.lastRefusal = &copy
	}
	if r.cfg.Format == Log {
		r.writeService(renderTimelineRow(row))
		r.remember(m)
		return
	}
	if row.Web != nil {
		r.report(m, webText(r.agentName(row.AgentID), row.Web.Cause))
		return
	}
	if row.Searched != nil {
		r.report(m, searchText(r.agentName(row.AgentID), *row.Searched))
		return
	}
	if row.Operation == "web.search" && row.Status == "busy" && row.Visibility != "sealed" && row.Withheld == "" {
		r.report(m, searchBusy)
		return
	}
	if row.Folder != nil {
		r.report(m, folderText(r.agentName(row.AgentID), *row.Folder, true))
		return
	}
	n := r.messages.count + 1
	if c := row.Cause; c != nil {
		if row.Visibility == "sealed" {
			r.report(m, r.inspectionAdvice("sealed", n, m))
			return
		}
		if row.Execution != nil {
			check := historyCheck(row)
			text = "Check " + quoteValue(check.CheckID) + " " + checkEnd(check) + ".\n" + checkLocation(check)
			if check.Reason == "environment_unavailable" {
				text += "\nCheck that the Go or Python installation and downloaded packages still match the project's settings. Also check that the files fit the space allowed for one check."
			} else if advice := r.resultAdvice(check, n); advice != "" {
				text += "\n" + advice
			}
			r.report(m, text)
			return
		}
		code := c.Code
		if code == "checks_native_quarantined" && c.LiveInHost {
			code = "checks_native_quarantined_live"
		}
		if row.ValidationID == (uuid.UUID{}) && row.Purpose != "landing" && row.Purpose != "mid_turn" && !strings.HasPrefix(code, "checks_") {
			text = "cause " + escape(causeFields(row)) + "; "
		}
		// Landing and mid-turn endings can carry the same validation ID.
		check := row.ValidationID != (uuid.UUID{}) && c.Evidence != "live" && (row.Purpose == "validation" || row.Purpose == "")
		if row.Withheld != "" {
			text += r.inspectionAdvice(row.Withheld, n, m)
		} else if code == "unreachable" && c.Evidence == "recorded" {
			text += recordedUnreachable
		} else if _, known := inspectionCauses[code]; known {
			text += r.inspectionAdvice(code, n, m)
		} else if check {
			text += r.checkCauseAdvice(code, n, m)
		} else if _, known := PromotionCauseFor(code); known {
			text += r.landingAdvice(code, n, m)
		} else {
			text += r.advice(&m, code)
		}
	} else {
		body := row.Text
		row.Text = ""
		if text == "" {
			text = escape(strings.TrimSpace(timelineFields(row, Plain, func(code string) string { return r.inspectionAdvice(code, n, m) })))
		}
		if row.Storage != nil && row.Withheld != "" {
			text += "; " + r.inspectionAdvice(row.Withheld, n, m)
		}
		if m.ids != r.outputOrigin {
			r.finishOutput()
		}
		if body != "" || len(r.outputLine) != 0 {
			r.writeService(r.label(m.ids) + ": " + text + "\n")
			r.outputOrigin = m.ids
			r.outputLine = r.markedLines(m.ids, "output", append(r.outputLine, body...), !page.Next)
			r.remember(m)
			return
		}
	}
	r.report(m, text)
}

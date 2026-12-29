package terminal

import (
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func unknownHistory(m message) string {
	return fmt.Sprintf("This build can't summarize this event. Use /details @%d for its identifiers or /timeline details @%d for %s.", m.number, m.number, historyScope(m.ids.agent))
}

// A missing explanation is not a successful outcome. Keep the independent
// safety facts even if the notice was vetoed or its source wasn't available.
func (r *runner) incompleteHistory(row launcher.TimelineRow, m message, why string) string {
	var text string
	switch {
	case row.Kind == ledger.TypePromotionFailed:
		text = "NOT LANDED."
	case row.Kind == ledger.TypeValidationHookRefused:
		text = hookRefusalText("")
	case row.Kind == ledger.TypeRuntimeFolderChangeIntended, row.Kind == ledger.TypeRuntimeFolderChangeResult:
		text = historyFolder(row, m)
	case row.Kind == ledger.TypeRuntimePaidReserved:
		text = "Money was reserved for a paid call. This isn't a charge. See /spend."
	case row.Kind == ledger.TypeRuntimePaidResult && row.Status == "unknown":
		text = unknownPayment("A paid call", "its money")
	case row.Status == "unknown" || row.Status == "unknown_effect":
		text = "The result is unknown. Check what happened before asking again."
		if onlineAction(row.Operation) || row.Kind == ledger.TypeRuntimeOnlineActionEnded {
			text = "The service action's outcome is unknown. It may have happened. Nothing will repeat it. Check the service before asking for another action."
		}
	case row.Status == "denied", row.Status == "refused", row.Status == "rejected", row.Status == "invalid_argument",
		strings.HasSuffix(row.Status, "_refusal"), strings.HasSuffix(row.Status, "_denied"), strings.HasSuffix(row.Status, "_refused"),
		row.Status == "failed" && strings.HasSuffix(row.Kind, "_receipt"):
		text = "The request was refused."
		if row.Kind == ledger.TypeRuntimeToolResult {
			text = "A tool call was refused."
		}
	case row.Status == "interrupted":
		text = "The work was cut off."
	case row.Status == "cancelled":
		text = "The work was cancelled."
	case row.Status == "failed":
		text = "The work failed."
	case row.Status == "held" || row.Status == "ordinary_work_ineligible" || row.Status == "first_action_required":
		text = eligibilityText(row.Status)
	case row.Status == "not_started":
		text = "The command didn't start."
	case row.Status == "not_sent":
		text = "The request wasn't sent."
	case row.Status == "not_applied":
		text = "The change wasn't applied."
	}
	if row.Visibility == "sealed" {
		why = r.withheldChecks(row, m, 1)
	} else if row.Withheld == "withheld_local_content" {
		if o := row.Output; o != nil && outputArtifact(o.Artifact) {
			why = "Check output is withheld here. To read what can be shown: " + r.outputFileCommand(m.number, o.Artifact) + "."
		} else {
			why = "Local paths are withheld."
		}
	}
	if row.Join != "" {
		why += " " + r.timelineFailure("record_unavailable")
	}
	return strings.TrimSpace(text + " " + why)
}

func (r *runner) withheldChecks(row launcher.TimelineRow, m message, count int) string {
	text := "Check details are withheld"
	if count > 1 {
		text += fmt.Sprintf(" (%d records)", count)
	}
	text += "."
	if m.canReadOutput() {
		text += " To read what can be shown: " + r.outputCommand(m.number) + "."
	}
	if row.Withheld != "withheld_local_content" {
		text += " " + r.timelineFailure(row.Withheld)
	}
	return text
}

func legacyRightText(row launcher.TimelineRow, count int) string {
	subject := "A right was"
	if count > 1 {
		subject = fmt.Sprintf("%d rights were", count)
	}
	var name string
	if row.Purpose == "grantee" && row.Facts != nil && row.Facts.Identity != nil && row.Facts.Identity.AgentName != "" {
		agent, label := historyLabels(row)
		name = agent
		if row.Facts.Identity.ContextTitle != "" {
			name = label
		}
	}
	if row.Status == "issued" {
		if name == "" {
			return subject + " given."
		}
		return subject + " given to " + name + "."
	}
	if name == "" {
		return subject + " taken away."
	}
	return subject + " taken from " + name + "."
}

func (r *runner) entryText(rows []launcher.TimelineRow, m message, agent string, page []launcher.TimelineRow) string {
	main := rows[len(rows)-1]
	switch main.Kind {
	case ledger.TypePromotionFailed, ledger.TypePromotionAccepted, ledger.TypeValidationAttemptFinished, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationEvidence:
		return r.checkEntry(rows, m, agent)
	case ledger.TypeRuntimeToolResult:
		if main.Withheld == "" && main.Join == "" {
			if text := resultUpdate(main, page, agent, m.number); text != "" {
				return text
			}
		}
	}
	var parts []string
	for _, row := range slices.Backward(rows) {
		text := r.historyText(row, m, agent)
		if main.Kind != ledger.TypeValidationVisibilityChanged || !slices.Contains(parts, text) {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// When the end is in sight, report only what the agent learned. Never
// omit an unknown-outcome warning on the other side of a page boundary.
func resultUpdate(row launcher.TimelineRow, page []launcher.TimelineRow, agent string, n uint64) string {
	if row.ToolID == (uuid.UUID{}) {
		return ""
	}
	subject := agent + " "
	if _, label := historyLabels(row); label != "DwarfHarness" {
		subject, agent = "", "the agent"
	}
	for _, end := range page {
		if end.ToolID != row.ToolID || end.Withheld != "" || end.Join != "" || end.Sequence >= row.Sequence {
			continue
		}
		switch end.Kind {
		case ledger.TypeRuntimeOnlineActionEnded:
			v := row.Online
			if v == nil || end.Online == nil || v.EndSequence != uint64(end.Sequence) {
				continue
			}
			switch v.Outcome {
			case "unknown":
				return subject + "was told that the outcome is unknown."
			case "not_sent":
				return subject + "was told the action wasn't sent."
			case "returned":
				name := escape(v.Name)
				if name == "" {
					name = "The service"
				}
				text := fmt.Sprintf("%s's answer is stored: /output @%d.", name, n)
				if v.RemoteError {
					text += " The service reported an error."
				}
				if v.Withheld {
					text += " The answer was withheld from " + agent + "."
				}
				return text
			}
		case ledger.TypeRuntimeFolderChangeResult:
			v := row.Folder
			if v == nil || end.Folder == nil || v.Change != end.SourceSequence {
				continue
			}
			switch {
			case v.Outcome == "denied":
				if v.Native == "applied" {
					return "The result was withheld from " + agent + ". The change stays."
				}
				return "The tool call was refused."
			case v.Native == "unknown":
				return subject + "was told that the outcome is unknown."
			case v.Native == "not_applied":
				return subject + "was told the change wasn't applied."
			case v.Outcome != "ok":
				return "The turn stopped. The change stays."
			default:
				return subject + "was told the change went in."
			}
		case ledger.TypeRuntimeCommandEnded:
			v := row.Command
			if v == nil || end.Command == nil || v.Sequence != end.Command.Sequence {
				continue
			}
			var update string
			if v.Withheld {
				update = "The command result was withheld from " + agent + ". Any changes stay."
			}
			if v.NotReturned > end.Command.NotReturned {
				update = strings.TrimSpace(update + " " + quantity(int64(v.NotReturned), "file wasn't returned.", "files weren't returned."))
			}
			switch {
			case update != "":
				return update
			case v.Unknown > 0 || v.Closure == "unconfirmed":
				return subject + "was told that the outcome is unknown."
			case v.Outcome == "not_started":
				return subject + "was told the command didn't start."
			case v.Outcome == "stopped":
				return subject + "was told the command stopped."
			case v.Outcome == "exited" && v.ExitCode != nil:
				return fmt.Sprintf("%sreceived the result of command @%d (exit %d).", subject, v.Sequence, *v.ExitCode)
			}
		}
	}
	return ""
}

func (r *runner) historyText(row launcher.TimelineRow, m message, agent string) string {
	var f launcher.TimelineFacts
	if row.Facts != nil {
		f = *row.Facts
	}
	n := m.number
	switch {
	case row.Withheld != "":
		return r.incompleteHistory(row, m, r.timelineFailure(row.Withheld))
	case f.Notice == "withheld":
		return r.incompleteHistory(row, m, "The details of this event were withheld.")
	case f.Money != nil:
		text := historyPayment(row, m, *f.Money)
		if row.Join != "" {
			text += " " + r.timelineFailure("record_unavailable")
		}
		return text
	case row.Command != nil:
		// The command ending can survive the loss of its request or results.
		return r.historicalNotice(row, m, agent)
	case row.Join != "" || row.Status == "record_unavailable" || f.Notice == "unavailable":
		return r.incompleteHistory(row, m, "The details of this event are unavailable.")
	case row.Kind == ledger.TypeRuntimeToolResult && row.Status == "denied" && row.Operation == "unrecognized" && row.Web == nil:
		return r.toolResultText(&m, row.Operation, row.Status, nil, "", "", false, n)
	case f.Notice == "unsupported":
		return r.incompleteHistory(row, m, unknownHistory(m))
	case f.Notice == "refused":
		if row.Kind == ledger.TypeRuntimeEligibilityChanged {
			return "Your first action was refused. Other work is on hold."
		}
		return "The request was refused."
	case f.Notice == "answer":
		text := "An answer was recorded."
		if m.subject.Kind == "turn" && r.agents[m.ids.agent] != nil && r.owners[m.ids.context] == m.ids.agent {
			text += fmt.Sprintf(" See /final @%d.", n)
		}
		return text
	case f.Notice == "unknown_effect":
		if onlineAction(row.Operation) {
			return "The service action's outcome is unknown. It may have happened. Nothing will repeat it. Check the service before asking for another action."
		}
		return unknownToolText(row.Operation, nil, n)
	case f.Notice == "not_run":
		return checkResultText(checkLabel(row.CheckName), "not_launched")
	case f.Checks != nil && row.TestName == "":
		c := f.Checks
		kind := "checks.ended"
		if row.Kind == ledger.TypeValidationMidTurnCheckFinished {
			kind = "checks.check_finished"
		} else if row.Kind == ledger.TypeRuntimeToolResult {
			kind = "checks.refused"
		}
		v := session.ChecksNotice{ToolID: c.ToolID, Cause: session.ChecksCause(c.Cause), Outcome: c.Outcome, ResourceState: c.ResourceState, Execution: (*session.CheckExecution)(row.Execution)}
		return r.checkText(&m, kind, checkLabel(row.CheckName), v, false, n)
	case row.Online != nil || row.Web != nil || row.Searched != nil || row.Folder != nil:
		return r.historicalNotice(row, m, agent)
	}

	switch row.Kind {
	case ledger.TypeLauncherCommandBound:
		switch row.Operation {
		case "message.send":
			return "You wrote a message."
		case "turn.cancel":
			return "You asked to stop this turn."
		case "promotion.request":
			return "You asked to land this change."
		}
	case ledger.TypeRuntimeTurnBound:
		return turnStarted
	case ledger.TypeRuntimeTurnResult:
		var calls string
		if f.ModelCalls != nil {
			calls = quantity(*f.ModelCalls, "model call", "model calls")
		}
		if row.Status == "finished" {
			text := turnFinished
			if calls != "" {
				text += ", " + calls
			}
			return text + ". Costs: /spend."
		}
		text := endingText(row.Status, row.Reason, "no recorded answer", calls, false, false, n)
		if row.Status == "yielded" && calls != "" {
			text += " " + calls + "."
		}
		if row.Reason != "unresolved_result" {
			text += " Costs: /spend."
		}
		return text
	case ledger.TypeRuntimeWorkEnded:
		switch row.Status {
		case "interrupted":
			return "The work was cut off. Check what changed before asking again."
		case "cancelled":
			return "The work was cancelled."
		case "failed":
			return "The work failed."
		case "unknown":
			return "The outcome of this work is unknown. Check what changed before asking again."
		}
	case ledger.TypeRuntimeContinuationChanged:
		switch row.Status {
		case "waiting_resource", "held":
			return fmt.Sprintf("This turn was put on hold. See /cause @%d before starting new work.", n)
		case "stopping":
			reason, next := reasonText(row.Reason, n)
			return "Stopping this turn: " + reason + ". " + next
		case "terminal":
			if row.Reason == "task_boundary" || row.Reason == "money_limit" {
				return yieldText(row.Reason)
			}
			reason, next := reasonText(row.Reason, n)
			return "Turn stopped: " + reason + ". " + next
		}
	case ledger.TypeRuntimeToolResult:
		var target *ledger.Resource
		var site string
		var receipt bool
		if t := f.Tool; t != nil {
			if t.Scope != "" || row.Operation == "file.search" {
				target = &ledger.Resource{PathPrefix: t.Scope}
			}
			site, receipt = t.Site, t.Receipt
		}
		if row.Status == "ok" && (onlineAction(row.Operation) || row.Operation == "command.run" || strings.HasPrefix(row.Operation, "folder.") || row.Operation == "web.read" && site == "" || row.Operation == "web.search") {
			return "Tool details are unavailable."
		}
		name := ""
		if f.Identity != nil {
			name = f.Identity.AgentName
		}
		return r.toolResultText(&m, row.Operation, row.Status, target, site, name, receipt, n)
	case ledger.TypeRuntimeFolderChangeIntended, ledger.TypeRuntimeFolderChangeResult:
		return historyFolder(row, m)
	case ledger.TypeRuntimeOnlineActionRequested:
		return "A service action was requested. This doesn't mean it was sent."
	case ledger.TypeRuntimeOnlineServiceChanged:
		return "An online service connection or its list of actions changed."
	case ledger.TypeRuntimeServiceObserved, ledger.TypeRuntimeServiceCauseChanged, ledger.TypeRuntimeServiceAgentChanged, ledger.TypeRuntimeServiceOutageNotice:
		return historyService(row, m, f.Service)
	case ledger.TypeRuntimePaidRouteConfigured:
		switch row.Purpose {
		case "model":
			return "The model settings were changed."
		case "search":
			return "Search settings were changed."
		default:
			return "The settings for paid calls were changed."
		}
	case ledger.TypeRuntimeCredentialChanged:
		switch row.Status {
		case "bind":
			return "A key was linked for paid calls."
		case "revoke":
			return "A key was removed from use for paid calls."
		default:
			return "The key used for paid calls was changed."
		}
	case ledger.TypeRuntimeSpendConfigured:
		return "A spending limit was changed. See /spend."
	case ledger.TypeRuntimePaidOverrunAcknowledged:
		return "You acknowledged that a paid call went outside its agreed limits. See /spend."
	case ledger.TypeRuntimeReviewRequested:
		return "A review was requested."
	case ledger.TypeRuntimeReviewResult:
		switch row.Status {
		case "approve":
			return "The reviewer approved the work."
		case "reject":
			return "The reviewer rejected the work."
		case "fail":
			return "The reviewer marked the task as failed."
		default:
			return "A review result was recorded."
		}
	case ledger.TypeRuntimePaidReceipt:
		if row.Status == "unknown" {
			return unknownPayment("A paid call", "its money")
		}
	case ledger.TypeRuntimeGrantIssued, ledger.TypeRuntimeGrantRevoked:
		if f.Right != nil {
			return historyRight(*f.Right)
		}
	case ledger.TypeRuntimeEligibilityChanged:
		return eligibilityText(row.Status)
	case ledger.TypeRuntimeTaskChanged:
		if past, _ := toolWords("task."+row.Operation, nil); past != "" {
			return past
		}
	case ledger.TypeRuntimeTaskListChanged:
		return historyTaskList(row, m, agent)
	case ledger.TypeWorkspaceRegistered:
		return "A project was registered. This doesn't give anyone access."
	case ledger.TypeScratchClosed:
		return "The working copy was closed."
	case ledger.TypeScratchChanged:
		return quantity(row.ChangedCount, "file", "files") + " changed in the working copy."
	case ledger.TypeScratchMergeBack:
		switch row.Status {
		case ledger.MergeBackMerged:
			return "Changes were merged into the working copy, not landed on main."
		case ledger.MergeBackFastForward:
			return "The working copy was updated. This didn't land the change on main."
		case ledger.MergeBackWriteFailed:
			return "The merge couldn't be written to the working copy. Check the files before trying again."
		case ledger.MergeBackConflict:
			return "Changes conflicted with the working copy and couldn't be merged."
		case ledger.MergeBackPrepared:
			return "Changes were prepared for merging into the working copy."
		}
	case ledger.TypePromotionAdmitted:
		return "The change was submitted for landing. It hadn't landed yet."
	case ledger.TypeGenerationDerived:
		if row.Status == ledger.GenerationConflict {
			return "A conflict was found while preparing the change for landing."
		}
	case ledger.TypeFinalizationIntended:
		return r.landingText(m, session.PromotionView{State: "finalizing"}, n, true)
	case ledger.TypePromotionFailed, ledger.TypePromotionAccepted, ledger.TypePromotionNoChange:
		state := row.Status
		if row.Kind == ledger.TypePromotionFailed {
			switch state {
			case ledger.FailedValidationFailed, ledger.FailedValidationUnavailable:
				state = "rejected"
			case ledger.FailedConflict, ledger.FailedCancelled, ledger.FailedInterrupted, ledger.FailedDependencyFailed:
			default:
				state = "unknown_failure"
			}
		}
		text := r.landingText(m, session.PromotionView{State: state, Reason: row.Reason, Visibility: "released"}, n, true)
		if m.failedRequest != (uuid.UUID{}) {
			text += "\nFor the earlier landing's check output: " + r.outputCommand(n) + "."
		}
		return text
	case ledger.TypeValidationRequestEnded, ledger.TypeValidationMidTurnEnded, ledger.TypeValidationRequestChanged:
		if text := validationStateText(row.Status); text != "" {
			return text
		}
	case ledger.TypeValidationHookRefused:
		return hookRefusalText("")
	case ledger.TypeValidationVisibilityChanged:
		switch row.Visibility {
		case "released":
			return "Check details were released. That alone doesn't land a change."
		case "sealed":
			return "Check details were withheld."
		case "audit_only_obsolete":
			return "These checks no longer count for landing. Their details were kept for audit only."
		}
	case ledger.TypePolicyActivationRequested:
		return "A policy change was requested."
	case ledger.TypePolicyActivated:
		return "A policy change took effect."
	case ledger.TypePolicyActivationHoldChanged:
		switch row.Status {
		case ledger.HoldNone:
			return "The hold on the policy change was released."
		case ledger.HoldClockUntrusted:
			return "The policy change was put on hold because the clock couldn't be trusted."
		case ledger.HoldDue:
			return "The policy change was put on hold until its scheduled time."
		}
	case ledger.TypePolicyActivationEnded:
		switch row.Status {
		case ledger.ActivationCancelled:
			return "The policy change was cancelled."
		case ledger.ActivationReplaced:
			return "The request to change the policy was replaced."
		}
	}
	return r.incompleteHistory(row, m, unknownHistory(m))
}

func (r *runner) historicalNotice(row launcher.TimelineRow, m message, agent string) string {
	switch {
	case row.Command != nil:
		c := row.Command
		text := commandSentence(*c, true, Plain)
		if row.Join != "" {
			if c.Command == "" {
				text += " The command text is unavailable."
			} else if c.HasResults || c.Outcome != "exited" {
				text += " The full result is unavailable."
			}
			switch row.Join {
			case "content_withheld", "credential_guard_unavailable":
				text += " " + r.timelineFailure(row.Join)
			case "unsupported":
				text += " This build can't read all the command details."
			}
		}
		return text
	case row.Online != nil:
		return onlineText(m, *row.Online, m.number, false, "")
	case row.Web != nil:
		return webText(agent, row.Web.Cause)
	case row.Searched != nil:
		return historyAction(row, agent, searchText(agent, *row.Searched))
	case row.Kind == ledger.TypeRuntimeFolderChangeIntended:
		return historyAction(row, agent, fmt.Sprintf("%s asked to %s (change @%d). This doesn't confirm a change.", agent, folderRequest(*row.Folder), row.Sequence))
	case row.Folder.Native != "":
		return historyAction(row, agent, historicalChange(agent, *row.Folder))
	default:
		return folderText(agent, *row.Folder, true)
	}
}

// Only remove a subject supplied by the formatter itself, never a name
// inside quoted content, a follow-up command or a fallback attribution.
func historyAction(row launcher.TimelineRow, agent, text string) string {
	if _, label := historyLabels(row); label != "DwarfHarness" {
		return strings.TrimPrefix(text, agent+" ")
	}
	return text
}

func historyPayment(row launcher.TimelineRow, m message, v launcher.TimelineMoney) string {
	call := "A paid call"
	switch row.Purpose {
	case "model":
		call = "A model call"
	case "search":
		call = "A web search"
	}
	amount := money(v.Micros)
	var text string
	switch row.Status {
	case "reserved":
		text = call + " reserved " + amount + ". This isn't a charge. See /spend."
	case "usage":
		text = call + " cost " + amount + "."
	case "no_charge":
		text = call + " wasn't charged."
	case "released_unsent":
		text = call + " wasn't sent. Its reservation of " + amount + " was released."
	case "unknown":
		text = unknownPayment(call, amount)
	case "correction":
		text = call + "'s cost was corrected to " + amount + ". This replaces the earlier amount; it isn't another charge. See /spend."
	default:
		return unknownHistory(m)
	}
	if row.Reason != "" && row.Reason != "none" {
		switch row.Reason {
		case "denied", "refused", "invalid_request":
			text += fmt.Sprintf("\nThe provider refused the call. See /cause @%d.", m.number)
		case "exhausted":
			text += "\n" + plainCause("quota_exhausted", "/outages", m.number, false)
		case "unreachable":
			text += "\n" + recordedUnreachable
		case "credential_denied", "scoped_denied", "quota_exhausted", "rate_limited", "overloaded", "owner_money_exhausted":
			text += "\n" + plainCause(row.Reason, "/outages", m.number, false)
		default:
			text += fmt.Sprintf("\nThe call reported an error. See /cause @%d.", m.number)
		}
	}
	if v.BoundViolation {
		text += "\n" + overrunText(call, "was")
	}
	return text
}

func historyService(row launcher.TimelineRow, m message, v *launcher.TimelineService) string {
	provider, cause := "", row.Reason
	if v != nil {
		provider = v.Provider
		if v.Cause != "" {
			cause = v.Cause
		}
	}
	explanation := serviceCauseText(cause, provider, "/outages", m.number)
	if cause == "unreachable" {
		explanation = recordedUnreachable
	}
	if row.Kind == ledger.TypeRuntimeServiceObserved {
		// Evidence for a problem or for clearing it isn't an outage edge.
		switch row.Status {
		case "money_refusal":
			return "The request was refused because your budget was used up. Check /spend."
		case "paid_call":
			return "There was a problem with a paid call. " + explanation
		case "integrity_refusal", "process_refusal":
			return "The request was refused. " + explanation
		case "cause_clear", "demand_withdrawn":
			text := "The service problem was cleared."
			if row.Status == "demand_withdrawn" {
				text = "The pending request for service was withdrawn."
			}
			switch row.Reason {
			case "budget_available":
				text += " Your budget was available again."
			case "integrity_verified":
				text += " The private history check passed."
			case "process_closed":
				text += " The process was confirmed to have ended."
			}
			return text
		default:
			return unknownHistory(m)
		}
	}
	phase := row.Status
	switch phase {
	case "pending", "ended":
	case "began":
		phase = "start"
	case "lost":
		phase = "join"
	case "restored":
		return "Service was restored for this agent. Work wasn't resent. Check /outages before sending it again."
	case "cleared":
		return "The service problem was cleared. See /outages for affected agents."
	case "withdrawn":
		return "The pending service notice was withdrawn."
	case "active":
		return "A service problem was recorded: " + explanation
	default:
		return unknownHistory(m)
	}
	return serviceProblemText(cause, explanation, phase, "/outages")
}

func historyRight(v launcher.TimelineRight) string {
	right := toolRegion(v.Right, v.Label)
	switch v.Right {
	case "folder_read", "folder_change":
		if v.Label == "" {
			right = strings.TrimPrefix(v.Right, "folder_") + " in a folder (name unavailable)"
		} else {
			right = folderRight(v.Right, v.Label)
		}
	case "service_read", "service_change":
		right = serviceKind(v.Right) + " access to a service"
		if v.Label != "" {
			right = serviceKind(v.Right) + " access to " + escape(v.Label)
		}
		if v.Method != "" && v.Method != "*" {
			right += " for untrusted action " + serviceQuote(v.Method, 128)
		}
	case "web":
		if v.Site != "" {
			right = "web " + escape(v.Site)
		}
	}
	return rightChangeText(v.Action, right) + "."
}

func historyTaskList(row launcher.TimelineRow, m message, agent string) string {
	switch row.Operation {
	case "on":
		return "Work through the task list was switched on."
	case "turn":
		return "A turn was assigned to the task list."
	case "off":
		return "Work through the task list was switched off."
	case "resume":
		return "Work through the task list resumed."
	case "stop":
		return "Work through the task list was stopped."
	case "end":
		if item := listItem(row.Reason); item != "" {
			return "Task work paused. The next turn needed " + item + ". Check /tasks."
		}
		if row.Reason == "denied" || row.Reason == "start_refused" {
			return "The next task couldn't start. Check /tasks and /tools."
		}
		// The current task titles and resume instructions belong to live
		// status, not to this earlier decision.
		word, reason, _ := listReasonText(launcher.TaskListResult{Reason: row.Reason}, agent, "its task", "another task", m.number)
		return "Continuing for " + agent + " " + word + ": " + reason + ". Check /tasks."
	}
	return unknownHistory(m)
}

func historyFolder(row launcher.TimelineRow, m message) string {
	what := "A folder change"
	if m.restore != 0 {
		what = fmt.Sprintf("Change @%d", m.restore)
		if row.Operation == "folder.restore" {
			what = fmt.Sprintf("Your restore (change @%d)", m.restore)
		} else if row.Operation == "folder.command_change" {
			what = fmt.Sprintf("The command's change @%d", m.restore)
		}
	}
	if row.Kind == ledger.TypeRuntimeFolderChangeIntended {
		return what + " was requested. This doesn't confirm a change."
	}
	if row.Reason == "recovered" {
		return recoveredChange(what, row.Status, false)
	}
	switch row.Status {
	case "applied":
		return what + " was applied. See /changes."
	case "not_applied":
		return what + " wasn't applied."
	default:
		return what + " has an unknown result. Check the files and /changes before trying again."
	}
}

// A recovery says what the host found then, not what is on disk now.
func recoveredChange(what, outcome string, created bool) string {
	cutoff := what + " was cut off when the host stopped. "
	switch outcome {
	case "applied":
		return cutoff + "At recovery the host confirmed the change had been applied."
	case "not_applied":
		if created {
			return cutoff + "At recovery the name was free; the file hadn't been created."
		}
		return cutoff + "At recovery the host confirmed the change hadn't been applied."
	default:
		return cutoff + "The result was still unknown at recovery. Check the files and /changes before trying again."
	}
}

func historicalChange(agent string, v launcher.FolderNotice) string {
	if v.Native == "applied" && v.Cause != "recovered" {
		text := agent + " " + folderAction(v, true)
		if !strings.HasSuffix(text, ".") {
			text += "."
		}
		switch v.Outcome {
		case "", "ok":
		case "denied":
			text += " The result was withheld from " + agent + ". The change stays."
		default:
			text += " The turn stopped. The change stays."
		}
		return text
	}
	what := fmt.Sprintf("%s's request to %s (change @%d)", agent, folderRequest(v), v.Change)
	text := what + " wasn't applied."
	if v.Cause == "recovered" {
		text = recoveredChange(what, v.Native, v.Created)
	} else if v.Native == "unknown" {
		// A concurrent edit during normal execution can also leave the
		// result unknown. The status alone doesn't prove a host stop.
		text = what + " has an unknown result. Check the files and /changes before trying again."
	}
	if v.Outcome == "denied" {
		text += " The tool call was refused."
	}
	return text
}

func folderRequest(v launcher.FolderNotice) string {
	action := "rewrite"
	switch v.Operation {
	case "folder.rename":
		action = "rename"
	case "folder.delete":
		action = "delete"
	case "folder.edit":
		action = "edit"
	case "folder.write":
		if v.Created {
			action = "create"
		}
	}
	what := action + " " + folderQuote(v.Path)
	if v.NewPath != "" {
		what += " to " + folderQuote(v.NewPath)
	}
	return what + " in " + escape(v.Folder)
}

func checkLabel(name string) string {
	if prefix, check, ok := strings.Cut(name, ":"); ok {
		if _, valid := parseID(prefix); valid {
			return check
		}
	}
	return name
}

func (r *runner) checkEntry(rows []launcher.TimelineRow, m message, agent string) string {
	main := rows[len(rows)-1]
	landing := main.Kind == ledger.TypePromotionFailed || main.Kind == ledger.TypePromotionAccepted
	rejected := landing && main.Subrow == 0 && (main.Status == ledger.FailedValidationFailed || main.Status == ledger.FailedValidationUnavailable) &&
		main.Withheld == "" && main.Join == "" && len(rows) > 1
	var checks []session.ValidationCheckView
	var headline string
	// Summarize only with the finish on this page. A split entry may
	// contain just some tests, with no evidence about the check itself.
	results := make(map[uuid.UUID]string)
	for _, row := range slices.Backward(rows) {
		if row.Withheld != "" || row.Join != "" {
			continue
		}
		if row.Execution != nil || row.Status == "not_launched" {
			checks = append(checks, historyCheck(row))
		}
		if row.Execution != nil {
			results[row.AttemptID] = ""
		} else if row.TestName != "" {
			if status, seen := results[row.AttemptID]; seen && (status == "" || status == "missing") {
				results[row.AttemptID] = row.Status
			}
		}
	}
	var failed, lines, advice, artifacts []string
	failedCheck := main.Facts != nil && main.Facts.Checks != nil && checksCauseCode(session.ChecksCause(main.Facts.Checks.Cause)) == "checks_failed"
	for _, row := range slices.Backward(rows) {
		name := checkLabel(row.CheckName)
		switch {
		case row.Withheld == "withheld_local_content" && row.Output != nil && outputArtifact(row.Output.Artifact):
			if !slices.Contains(artifacts, row.Output.Artifact) {
				artifacts = append(artifacts, row.Output.Artifact)
			}
		case row.Withheld != "" || row.Join != "" || row.Facts != nil && row.Facts.Notice != "":
			lines = append(lines, r.historyText(row, m, agent))
		case landing && row.Subrow == 0:
			if !rejected {
				headline = r.historyText(row, m, agent)
			}
		case row.Status == "not_launched":
			lines = append(lines, checkResultText(name, row.Status))
		case row.Kind == ledger.TypePromotionAccepted && row.Execution == nil:
			lines = append(lines, r.historyText(row, m, agent))
		case row.TestName != "" && results[row.AttemptID] == "missing":
			continue // summarized by the finish
		case row.TestName != "":
			test := quoteValue(row.TestName)
			check := " (check " + quoteValue(name) + ")"
			if rejected && row.Status == "failed" {
				failed = append(failed, test+check)
				continue
			}
			outcome := checkOutcome(row.Status)
			if row.Status == "unfinished" {
				outcome = "was unfinished"
			}
			lines = append(lines, "Test "+test+" "+outcome+check+".")
		case row.Execution != nil:
			c := historyCheck(row)
			if results[row.AttemptID] == "missing" && row.Execution.Sandbox != "not_run" {
				lines = append(lines, checkResultText(name, "missing"))
			} else if row.Facts != nil && row.Facts.Checks != nil {
				lines = append(lines, r.historyText(row, m, agent))
			} else if !landing || main.Subrow != 0 {
				lines = append(lines, "Check "+quoteValue(name)+" "+checkEnd(c)+".")
			} else if len(checks) > 1 && row.Status != "passed" && row.Execution.Sandbox != "not_run" && !slices.ContainsFunc(rows, func(part launcher.TimelineRow) bool {
				return part.AttemptID == row.AttemptID && part.TestName != "" && part.Status == "failed"
			}) {
				lines = append(lines, "Check "+quoteValue(name)+" "+checkEnd(c)+".")
			}
			continue
		case row.Facts != nil && row.Facts.Checks != nil:
			lines = append(lines, r.historyText(row, m, agent))
		case rejected && row.Status == "failed" && slices.ContainsFunc(rows, func(part launcher.TimelineRow) bool {
			return part.AttemptID == row.AttemptID && part.TestName != "" && part.Status == "failed"
		}):
			// This check is named by the headline.
		case name == "":
			lines = append(lines, "A check "+checkOutcome(row.Status)+".")
		default:
			lines = append(lines, checkResultText(name, row.Status))
		}
		if len(checks) == 0 && (!landing || rejected || row.Subrow > 0) && row.Withheld == "" && row.Join == "" && row.TestName == "" && row.Output == nil {
			if text := r.checkAdvice(row.Reason, m.number, false); text != "" && !slices.Contains(advice, text) {
				advice = append(advice, text)
			}
		}
	}
	if len(checks) != 0 {
		advice = r.landingRepairs(checks, m.number, m.subject)
	}
	if rejected {
		headline = rejectionHeadline(failed, checks)
		if len(advice) == 0 {
			advice = append(advice, "Fix the change before asking to land it again.")
		}
	}
	if headline != "" {
		if !rejected {
			headline += checkLocations(checks, false)
		}
		lines = append([]string{headline}, lines...)
	} else if len(checks) != 0 && len(lines) != 0 {
		lines[0] += checkLocations(checks, false)
	}
	if failedCheck && len(advice) == 0 {
		advice = append(advice, "Fix the change or environment.")
	}
	if len(checks) != 0 && len(advice) != 0 {
		// Result-specific advice already selects the diagnostic stream
		// or explains its absence. Never suggest a second, guessed source.
		if len(artifacts) != 0 {
			lines = append(lines, "Check output is withheld here ("+strings.Join(artifacts, ", ")+").")
		}
	} else if len(artifacts) != 0 {
		command := r.outputCommand(m.number)
		if m.output.Sequence > 0 && !slices.Contains(artifacts, "diagnostic") {
			command = r.outputFileCommand(m.number, artifacts[0])
		}
		lines = append(lines, "Check output is withheld here ("+strings.Join(artifacts, ", ")+"). To read what can be shown: "+command+".")
	} else if m.output.Sequence > 0 && main.Status != "passed" && main.Visibility != "sealed" && len(checks) == 0 {
		lines = append(lines, "For output: "+r.outputCommand(m.number)+".")
	}
	return strings.Join(append(lines, advice...), "\n")
}

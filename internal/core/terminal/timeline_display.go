package terminal

import (
	"fmt"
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
	case row.Kind == ledger.TypeRuntimePaidReserved:
		text = "Money was reserved for a paid call. This isn't a charge. See /spend."
	case row.Kind == ledger.TypeRuntimePaidResult && row.Status == "unknown":
		text = unknownPayment("A paid call", "its money")
	case row.Status == "unknown" || row.Status == "unknown_effect":
		text = "The result is unknown. Check what happened before asking again."
		if onlineAction(row.Operation) || row.Kind == ledger.TypeRuntimeOnlineActionEnded {
			text = "The service action's outcome is unknown. It may have happened. Nothing will repeat it. Check the service before asking for another action."
		}
	case row.Status == "denied", row.Status == "refused", row.Status == "rejected", row.Status == "invalid_argument":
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
		why = "Check details are withheld."
		if m.canReadOutput() {
			why += " To read what can be shown: " + r.outputCommand(m.number) + "."
		}
		if row.Withheld != "withheld_local_content" {
			why += " " + r.timelineFailure(row.Withheld)
		}
	} else if row.Withheld == "withheld_local_content" {
		if o := row.Output; o != nil && outputArtifact(o.Artifact) {
			return "Check output is withheld here. To read what can be shown: " + r.outputFileCommand(m.number, o.Artifact) + "."
		}
		return "Local paths are withheld."
	}
	if row.Join != "" {
		why += " " + r.timelineFailure("record_unavailable")
	}
	return strings.TrimSpace(text + " " + why)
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
		v := session.ChecksNotice{ToolID: c.ToolID, Cause: session.ChecksCause(c.Cause), Outcome: c.Outcome, ResourceState: c.ResourceState}
		return r.checkText(&m, kind, checkLabel(row.CheckName), v, false, n)
	case row.Online != nil || row.Web != nil || row.Searched != nil || row.Folder != nil:
		return r.historicalNotice(row, m, agent)
	}

	switch row.Kind {
	case ledger.TypeLauncherCommandBound:
		switch row.Operation {
		case "message.send":
			return "Your request to send a message was recorded."
		case "turn.cancel":
			return "Your request to cancel the turn was recorded."
		case "promotion.request":
			return "Your request to land the change was recorded."
		}
	case ledger.TypeRuntimeTurnBound:
		return turnStarted
	case ledger.TypeRuntimeTurnResult:
		calls := "model call count unknown"
		if f.ModelCalls != nil {
			calls = quantity(*f.ModelCalls, "model call", "model calls")
		}
		metrics := "time unknown, " + calls + ", cost unknown"
		text := endingText(row.Status, row.Reason, "no recorded answer", metrics, false, false, n)
		if row.Status == "yielded" {
			text += " " + metrics
		}
		return text + "\nSee /spend for costs."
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
		case "reconciling":
			return "The host began checking what happened to work already started."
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
	case ledger.TypeRuntimeCommandReturning:
		return fmt.Sprintf("Command @%d began returning files. This doesn't confirm that any changed.", row.SourceSequence)
	case ledger.TypeRuntimeFolderChangeIntended, ledger.TypeRuntimeFolderChangeResult:
		return historyFolder(row, m)
	case ledger.TypeRuntimeOnlineActionRequested:
		return "A service action was requested. This doesn't mean it was sent."
	case ledger.TypeRuntimeOnlineServiceChanged:
		return "An online service connection or its list of actions changed."
	case ledger.TypeRuntimeServiceObserved, ledger.TypeRuntimeServiceCauseChanged, ledger.TypeRuntimeServiceAgentChanged, ledger.TypeRuntimeServiceOutageNotice:
		return historyService(row, m, f.Service)
	case ledger.TypeRuntimePaidReceipt:
		if row.Status == "unknown" {
			return unknownPayment("A paid call", "its money")
		}
	case ledger.TypeRuntimeGrantIssued, ledger.TypeRuntimeGrantRevoked:
		if f.Right != nil {
			return historyRight(*f.Right)
		}
		if row.Status == "issued" {
			return "A right was given. Who received it and what it covered aren't shown."
		}
		if row.Status == "revoked" {
			return "A right was taken away. Who held it and what it covered aren't shown."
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
	case ledger.TypeScratchChanged:
		return quantity(row.ChangedCount, "file", "files") + " changed in the working copy."
	case ledger.TypeScratchMergeBack:
		switch row.Status {
		case ledger.MergeBackMerged:
			return "Changes were merged into the working copy, not landed on main."
		case ledger.MergeBackConflict:
			return "Changes conflicted with the working copy and couldn't be merged."
		case ledger.MergeBackPrepared:
			return "Changes were prepared for merging into the working copy."
		}
	case ledger.TypePromotionAdmitted:
		return "The change was submitted for landing. It hadn't landed yet."
	case ledger.TypeFinalizationIntended:
		return r.landingText(m, session.PromotionView{State: "finalizing"}, n)
	case ledger.TypePromotionFailed, ledger.TypePromotionAccepted, ledger.TypePromotionNoChange:
		if row.Kind == ledger.TypePromotionFailed && row.Subrow > 0 {
			return r.historyCheck(row, m)
		}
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
		text := r.landingText(m, session.PromotionView{State: state, Reason: row.Reason, Visibility: "released"}, n)
		if m.failedRequest != (uuid.UUID{}) {
			text += "\nFor the earlier landing's check output: " + r.outputCommand(n) + "."
		}
		return text
	case ledger.TypeValidationAttemptFinished, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationEvidence:
		return r.historyCheck(row, m)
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
		}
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
		if row.Status == ledger.ActivationCancelled {
			return "The policy change was cancelled."
		}
	}
	return r.incompleteHistory(row, m, unknownHistory(m))
}

func (r *runner) historicalNotice(row launcher.TimelineRow, m message, agent string) string {
	switch {
	case row.Command != nil:
		c := row.Command
		text := commandSentence(*c, true)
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
		return searchText(agent, *row.Searched)
	default:
		return folderText(agent, *row.Folder, true)
	}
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
		text = call + " reserved " + amount + ". This isn't a charge."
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
		case "credential_denied", "scoped_denied", "quota_exhausted", "rate_limited", "overloaded", "unreachable", "owner_money_exhausted":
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
	if row.Kind == ledger.TypeRuntimeServiceObserved {
		// Evidence for a problem or for clearing it isn't an outage edge.
		switch row.Status {
		case "money_refusal":
			return "The request was refused because your budget was used up. Check /spend."
		case "paid_call":
			return "There was a problem with a paid call. " + serviceCauseText(cause, provider, "/outages", m.number)
		case "integrity_refusal", "process_refusal":
			return "The request was refused. " + serviceCauseText(cause, provider, "/outages", m.number)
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
		return serviceProblemText(row.Reason, provider, phase, "/outages", m.number)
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
		return "A service problem was recorded: " + serviceCauseText(row.Reason, provider, "/outages", m.number)
	default:
		return unknownHistory(m)
	}
	return serviceProblemText(row.Reason, provider, phase, "/outages", m.number)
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
	what := fmt.Sprintf("Change @%d", m.restore)
	if row.Operation == "folder.restore" {
		what = fmt.Sprintf("Your restore (change @%d)", m.restore)
	} else if row.Operation == "folder.command_change" {
		what = fmt.Sprintf("The command's change @%d", m.restore)
	}
	if row.Kind == ledger.TypeRuntimeFolderChangeIntended {
		return what + " was requested. This doesn't confirm a change."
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

func checkLabel(name string) string {
	if prefix, check, ok := strings.Cut(name, ":"); ok {
		if _, valid := parseID(prefix); valid {
			return check
		}
	}
	return name
}

func (r *runner) historyCheck(row launcher.TimelineRow, m message) string {
	name := checkLabel(row.CheckName)
	text := checkResultText(name, row.Status)
	if name == "" {
		text = "A check " + checkOutcome(row.Status) + "."
	}
	if row.TestName != "" {
		text = "Test " + quoteValue(row.TestName) + " didn't pass (check " + quoteValue(name) + ")."
	}
	if advice := r.checkAdvice(row.Reason, m.number, false); advice != "" {
		text += " " + advice
	}
	if m.output.Sequence > 0 && row.Status != "passed" {
		text += " For output: " + r.outputCommand(m.number) + "."
	}
	return text
}

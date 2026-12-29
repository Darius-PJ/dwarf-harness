package terminal

import (
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

const (
	timelineSyntax      = "Use /timeline [details] [@N or a selection in JSON]. Type /help for dates and examples. Nothing was sent."
	timelineExpired     = "That message is no longer available in this window. Run /timeline again to get a new number."
	timelineUnsupported = "This host can't show this timeline view. Update the host and terminal together."
)

func (r *runner) timelineFailure(code string) string {
	switch code {
	case "inspection_invalid_selection":
		return timelineSyntax
	case "inspection_cursor_lost", "inspection_no_query":
		return "This history view is no longer available. Run /timeline again with the same selection."
	case "inspection_range_too_large":
		return "This history needs more linked records than this build can check. No complete page was returned. Use a build that supports a larger history."
	case "inspection_unsupported_host":
		return timelineUnsupported
	case "credential_guard_unavailable":
		return "The credential check is unavailable. The contents were withheld. Restore the host's credential check before asking again."
	default:
		return r.inspectionAdvice(code, 0, message{})
	}
}

func historyScope(agent uuid.UUID) string {
	if agent == (uuid.UUID{}) {
		return "the whole colony's history"
	}
	return "this agent's history"
}

func historyLabels(row launcher.TimelineRow) (agent, label string) {
	var id launcher.TimelineIdentity
	if row.Facts != nil && row.Facts.Identity != nil {
		id = *row.Facts.Identity
	}
	agent = escape(id.AgentName)
	if agent == "" && row.Command != nil {
		agent = escape(row.Command.Agent)
	}
	if agent == "" {
		agent = "Agent name unavailable"
	}
	if row.AgentID == (uuid.UUID{}) && row.ContextID == (uuid.UUID{}) {
		return agent, "DwarfHarness"
	}
	title := "all contexts"
	if row.ContextID != (uuid.UUID{}) {
		title = escape(id.ContextTitle)
		if title == "" {
			title = "context title unavailable"
		} else if id.Ordinal > 0 {
			title += fmt.Sprintf(" (%d)", id.Ordinal)
		}
	}
	return agent, agent + ", " + title
}

// Only events occupy the report book. In particular /details on must not
// append technical fields to a scan notice, a plain row or the footer.
func (r *runner) timelineLine(text string) {
	r.writeService("DwarfHarness: " + text + "\n")
}

func (r *runner) timelinePage(p launcher.InspectionPage) {
	if p.ScanPending {
		r.timelineLine("Still checking the recorded history. Type /more to continue.")
		return
	}
	for _, row := range p.Rows {
		m := r.messages.record(timelineMessage(row, p))
		if m.output.Sequence > 0 && (r.lastOutput == nil || r.lastOutput.output.Sequence != m.output.Sequence || r.lastOutput.output.Artifact != "diagnostic") {
			r.lastOutput = &m
		}
		if row.Web != nil {
			r.lastRefusal = &row
		}
		stamp := "time unavailable"
		if row.EventTimeNS != 0 {
			stamp = time.Unix(0, row.EventTimeNS).UTC().Format("2006-01-02 15:04:05Z")
		}
		agent, label := historyLabels(row)
		var text string
		if p.View == "details" {
			label = "DwarfHarness"
			text = r.technicalTimeline(row, m)
		} else {
			text = r.historyText(row, m, agent)
			if row.Purpose == "mid_turn" {
				text = "During the turn: " + text
			} else if row.Kind == ledger.TypeRuntimeToolResult && (row.Command != nil && row.Command.Sequence != 0 || row.Online != nil && row.Online.EndSequence != 0) {
				// This is the tool's account of the action, not a second run.
				text = "Tool report: " + text
			}
		}
		prefix := fmt.Sprintf("%s @%d %s: ", stamp, m.number, label)
		r.writeService(prefix + strings.ReplaceAll(text, "\n", "\n"+prefix+"  ") + "\n")
	}
	if len(p.Rows) == 0 && !p.Next {
		r.timelineLine("No events to show for this selection.")
	}
	if p.View == "plain" {
		r.timelineLine(quantity(int64(p.Counted), "bookkeeping row", "bookkeeping rows") + " not shown. To see them, use /timeline details with the same agent and dates.")
	} else {
		r.timelineLine(fmt.Sprintf("[timeline] query_id=%s as_of=%d mode=%s", p.QueryID, p.ThroughSequence, p.Mode))
	}
	if p.Next {
		r.timelineLine("Older events: /more.")
	} else {
		r.timelineLine("Beginning of this selection.")
	}
}

func (r *runner) technicalTimeline(row launcher.TimelineRow, m message) string {
	fields := timelineFields(row, Plain, func(code string) string { return r.inspectionAdvice(code, m.number, m) })
	text := escape(strings.TrimSuffix(fields, "\n")) + fmt.Sprintf(" event_time_ns=%d", row.EventTimeNS)
	if row.SessionID != (uuid.UUID{}) {
		text += " session=" + row.SessionID.String()
	}
	if row.OperationID != (uuid.UUID{}) {
		text += " operation_id=" + row.OperationID.String()
	}
	if row.Command != nil || row.Online != nil || row.Web != nil || row.Searched != nil || row.Folder != nil {
		// The technical view has no historical display names. A name from
		// today's catalogue isn't evidence of who held it then.
		text += "\n" + r.historicalNotice(row, m, "The agent")
	}
	return text
}

func timelineMessage(row launcher.TimelineRow, p launcher.InspectionPage) message {
	m := rowMessage(row, message{})
	m.timeline = p.View
	m.id("query_id", p.QueryID)
	m.sequence("as_of", uint64(p.ThroughSequence))
	m.extra += fmt.Sprintf(" subrow=%d", row.Subrow)
	m.sequence("source", uint64(row.SourceSequence))
	m.id("work", row.WorkID)
	m.id("scratch", row.ScratchID)
	m.id("merge_back", row.MergeBackID)
	m.id("author_context", row.AuthorContextID)
	if row.Facts != nil {
		m.failedRequest = row.Facts.FailedRequestID
	}
	// A turn can contain many tools, and a tool can incur a paid attempt.
	// The event itself, not whichever ID happens to be present first, wins.
	switch row.Kind {
	case ledger.TypeRuntimePaidReserved, ledger.TypeRuntimePaidDispatchIntent, ledger.TypeRuntimePaidResult, ledger.TypeRuntimePaidReceipt:
		if row.AttemptID != (uuid.UUID{}) {
			m.subject = launcher.InspectCause{Kind: "paid", ID: row.AttemptID}
		}
	case ledger.TypeRuntimeTurnBound, ledger.TypeRuntimeTurnResult, ledger.TypeRuntimeContinuationChanged:
		if row.ToolID == (uuid.UUID{}) {
			m.subject = turnMessage(m.ids).subject
		}
	case ledger.TypePromotionFailed:
		if row.RequestID != (uuid.UUID{}) {
			m.subject = launcher.InspectCause{Kind: "landing", ID: row.RequestID}
		}
		if row.Subrow > 0 && row.AttemptID != (uuid.UUID{}) && row.Output == nil {
			m.output = launcher.InspectOutput{Sequence: row.SourceSequence, Artifact: "diagnostic"}
		}
	case ledger.TypeRuntimeFolderChangeIntended:
		m.restore = uint64(row.Sequence)
	case ledger.TypeRuntimeFolderChangeResult:
		m.restore = uint64(row.SourceSequence)
	case ledger.TypeRuntimeCommandRequested:
		m.output = launcher.InspectOutput{Sequence: row.Sequence, Artifact: "command"}
	case ledger.TypeRuntimeCommandReturning, ledger.TypeRuntimeCommandEnded:
		m.output = launcher.InspectOutput{Sequence: row.SourceSequence, Artifact: "command"}
		if row.Kind == ledger.TypeRuntimeCommandReturning {
			m.restore = uint64(row.SourceSequence)
		}
	case ledger.TypeRuntimeOnlineActionRequested, ledger.TypeRuntimeOnlineActionEnded:
		m.output.Artifact = "service" // not the tool's result
	case ledger.TypeRuntimeToolResult:
		if onlineAction(row.Operation) {
			m.output.Artifact = "service"
			if row.Online != nil && row.Online.Outcome == "returned" {
				m.output.Sequence = row.Sequence
			}
		} else if row.Operation == "command.run" {
			m.output.Artifact = "command"
		}
	}
	if c := row.Command; c != nil {
		m.output = launcher.InspectOutput{Sequence: int64(c.Sequence), Artifact: "command"}
		m.restore = c.Sequence
		m.sequence("command", c.Sequence)
	}
	if row.Folder != nil && row.Folder.Native == "applied" {
		m.restore = uint64(row.Folder.Change)
	}
	if row.Withheld != "" || row.Join != "" && row.Command == nil {
		m.restore = 0
	}
	if row.Online != nil {
		m.onlineIDs(*row.Online)
	}
	if o := row.Output; o != nil && !outputArtifact(o.Artifact) {
		m.extra += fmt.Sprintf(" output_sequence=%d artifact=%s", o.SourceSequence, o.Artifact)
	}
	return m
}

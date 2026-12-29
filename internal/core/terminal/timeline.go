package terminal

import (
	"fmt"
	"slices"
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
		return "The agent", "DwarfHarness"
	}
	title := "all contexts"
	if row.ContextID != (uuid.UUID{}) {
		title = escape(id.ContextTitle)
		if title == "" {
			return agent, "DwarfHarness"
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
	now := time.Now()
	var zones []string
	for remaining := p.Rows; len(remaining) > 0; {
		// Newest first on the wire, so the main sentence comes last. Do
		// not hold parts across /more: a split entry gets a fresh number.
		end := 1
		for p.View == "plain" && end < len(remaining) && remaining[end].Sequence == remaining[0].Sequence {
			end++
		}
		rows := remaining[:end]
		remaining = remaining[end:]
		row := rows[end-1]
		run := 1
		if p.View == "plain" {
			if coveredOnPage(row, p.Rows) {
				// A work ending can also report an unknown tool effect.
				// Only the ending itself is repeated by the turn result.
				if end == 1 {
					continue
				}
				rows = rows[:end-1]
				row = rows[len(rows)-1]
			} else if end == 1 && (sealedCheck(row) || legacyRight(row)) {
				for len(remaining) > 0 && sameReport(row, remaining[0]) {
					next := remaining[0]
					if sealedCheck(row) {
						// Prefer the newest direct check selector, then a
						// landing lookup, then the newest record itself.
						chosen, candidate := timelineMessage(row, p), timelineMessage(next, p)
						if chosen.output.Sequence == 0 && (candidate.output.Sequence != 0 || !chosen.canReadOutput() && candidate.canReadOutput()) {
							row = next
						}
					}
					remaining = remaining[1:]
					run++
				}
				rows = []launcher.TimelineRow{row}
			}
		}
		m := r.messages.record(entryMessage(rows, p))
		if m.output.Sequence > 0 && (r.lastOutput == nil || r.lastOutput.output.Sequence != m.output.Sequence || r.lastOutput.output.Artifact != "diagnostic") {
			r.lastOutput = &m
		}
		if row.Web != nil {
			r.lastRefusal = &row
		}
		var stamp string
		if row.EventTimeNS != 0 {
			when := time.Unix(0, row.EventTimeNS).Local()
			layout := "Jan 2 15:04:05 "
			if when.Year() != now.Year() {
				layout = "Jan 2 2006 15:04:05 "
			}
			stamp = when.Format(layout)
			if zone := when.Format("MST"); !slices.Contains(zones, zone) {
				zones = append(zones, zone)
			}
		}
		agent, label := historyLabels(row)
		var text string
		switch {
		case p.View == "details":
			label = "DwarfHarness"
			text = r.technicalTimeline(row, m)
		case legacyRight(row):
			text = legacyRightText(row, run)
			label = "DwarfHarness"
		case run > 1:
			text = r.withheldChecks(row, m, run)
		default:
			text = r.entryText(rows, m, agent, p.Rows)
		}
		prefix := fmt.Sprintf("%s@%d %s: ", stamp, m.number, label)
		r.writeService(prefix + strings.ReplaceAll(text, "\n", "\n  ") + "\n")
	}
	if len(p.Rows) == 0 && !p.Next {
		r.timelineLine("No events to show for this selection.")
	}
	if len(zones) != 0 {
		r.timelineLine("Times are local (" + escape(strings.Join(zones, ", ")) + ").")
	}
	if p.View == "plain" && p.Counted > 0 {
		r.timelineLine(quantity(p.Counted, "routine record is hidden. /timeline details shows it.", "routine records are hidden. /timeline details shows them."))
	} else if p.View == "details" {
		r.timelineLine(fmt.Sprintf("[timeline] query_id=%s as_of=%d mode=%s", p.QueryID, p.ThroughSequence, p.Mode))
	}
	if p.Next {
		r.timelineLine("Older events: /more.")
	} else {
		r.timelineLine("Beginning of this selection.")
	}
}

func plainSource(row launcher.TimelineRow) bool {
	return row.Join == "" && row.Withheld == "" && row.Visibility != "sealed" && (row.Facts == nil || row.Facts.Notice == "")
}

// Match only facts that the stronger entry actually reports on this
// page. A time boundary, /more or withheld evidence can split any pair.
func coveredOnPage(row launcher.TimelineRow, page []launcher.TimelineRow) bool {
	if !plainSource(row) {
		return false
	}
	switch row.Kind {
	case ledger.TypeRuntimeFolderChangeIntended:
		return row.Status == "requested" && slices.ContainsFunc(page, func(end launcher.TimelineRow) bool {
			return end.Kind == ledger.TypeRuntimeFolderChangeResult && end.SourceSequence == row.Sequence &&
				end.ToolID == row.ToolID && end.Operation == row.Operation && end.Status == "applied" &&
				end.Reason == "" && plainSource(end) && (row.Folder == nil || end.Folder != nil)
		})
	case ledger.TypeRuntimePaidReceipt:
		return row.Status == "unknown" && row.AttemptID != (uuid.UUID{}) && slices.ContainsFunc(page, func(result launcher.TimelineRow) bool {
			// Late evidence can give one attempt a second unknown result.
			return result.Kind == ledger.TypeRuntimePaidResult && result.AttemptID == row.AttemptID && result.Status == "unknown" &&
				result.OperationID == row.OperationID && result.Sequence == row.Sequence-1 &&
				plainSource(result) && result.Facts != nil && result.Facts.Money != nil && result.Facts.Money.Micros != ""
		})
	case ledger.TypeRuntimeWorkEnded:
		if row.Operation != "turn.start" || row.WorkID != row.TurnID || row.Status == "unknown" {
			return false
		}
	case ledger.TypeRuntimeContinuationChanged:
		if row.Status != "terminal" {
			return false
		}
	default:
		return false
	}
	return row.TurnID != (uuid.UUID{}) && slices.ContainsFunc(page, func(result launcher.TimelineRow) bool {
		return result.Kind == ledger.TypeRuntimeTurnResult && result.TurnID == row.TurnID && result.Subrow == 0 && plainSource(result) &&
			result.Facts != nil && result.Facts.ModelCalls != nil && (row.Kind == ledger.TypeRuntimeContinuationChanged || row.Status == result.Status)
	})
}

func sealedCheck(row launcher.TimelineRow) bool {
	return row.Visibility == "sealed" && row.Status == "sealed" && row.Join == "" && row.Withheld != "" &&
		row.Kind != ledger.TypePromotionFailed && row.Kind != ledger.TypeValidationHookRefused
}

func legacyRight(row launcher.TimelineRow) bool {
	return plainSource(row) && (row.Facts == nil || row.Facts.Right == nil) &&
		(row.Kind == ledger.TypeRuntimeGrantIssued && row.Status == "issued" || row.Kind == ledger.TypeRuntimeGrantRevoked && row.Status == "revoked")
}

func sameReport(first, next launcher.TimelineRow) bool {
	_, label := historyLabels(first)
	_, other := historyLabels(next)
	if label != other {
		return false
	}
	if sealedCheck(first) {
		return sealedCheck(next) && first.Withheld == next.Withheld
	}
	return legacyRight(next) && first.Kind == next.Kind && first.Purpose == next.Purpose &&
		first.AgentID == next.AgentID && first.ContextID == next.ContextID
}

func (r *runner) technicalTimeline(row launcher.TimelineRow, m message) string {
	fields := timelineFields(row, Plain, func(code string) string { return r.inspectionAdvice(code, m.number, m) })
	text := escape(strings.TrimSuffix(fields, "\n")) + fmt.Sprintf(" event_time_ns=%d", row.EventTimeNS)
	if row.Execution != nil {
		if next := r.resultAdvice(historyCheck(row), m.number); next != "" {
			text += "\n" + next
		}
	}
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

// Keep the record's own subject. A single copied check points straight to
// its finish; more than one must go through the landing's choice list.
func entryMessage(rows []launcher.TimelineRow, p launcher.InspectionPage) message {
	main := rows[len(rows)-1]
	m := timelineMessage(main, p)
	if len(rows) == 1 {
		return m
	}
	var source int64
	var several bool
	for i, row := range slices.Backward(rows) {
		if i < len(rows)-1 {
			m.extra += fmt.Sprintf(" subrow=%d", row.Subrow)
			if row.SourceSequence != main.SourceSequence {
				m.sequence("source", uint64(row.SourceSequence))
			}
			if row.TurnID != main.TurnID {
				m.id("turn", row.TurnID)
			}
			if row.ToolID != main.ToolID {
				m.id("tool", row.ToolID)
			}
			if row.AttemptID != main.AttemptID {
				m.id("attempt", row.AttemptID)
			}
		}
		if row.Kind == ledger.TypePromotionFailed && row.AttemptID != (uuid.UUID{}) && row.SourceSequence > 0 && row.Status != "passed" &&
			(row.Execution == nil || row.Execution.DiagnosticSequence > 0) {
			if source != 0 && source != row.SourceSequence {
				several = true
			}
			source = row.SourceSequence
		}
	}
	if several {
		m.output = launcher.InspectOutput{}
	} else if source != 0 && m.failedRequest == (uuid.UUID{}) {
		m.output = launcher.InspectOutput{Sequence: source, Artifact: "diagnostic"}
	}
	return m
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
	case ledger.TypeValidationAttemptFinished, ledger.TypeValidationMidTurnCheckFinished:
		// Only a sealed finish lacks the public attempt ID by design.
		// Keep explicit streams and don't invent an interrupted attempt.
		if row.Visibility == "sealed" && m.output.Artifact == "" {
			m.output = launcher.InspectOutput{Sequence: row.Sequence, Artifact: "diagnostic"}
		}
	case ledger.TypePromotionFailed:
		if row.RequestID != (uuid.UUID{}) {
			m.subject = launcher.InspectCause{Kind: "landing", ID: row.RequestID}
		}
		if row.Subrow > 0 && row.AttemptID != (uuid.UUID{}) && row.Output == nil && row.Execution == nil {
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

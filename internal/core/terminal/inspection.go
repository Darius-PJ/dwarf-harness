package terminal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

// Inspector exists only on an authenticated owner connection, never a Session.
type Inspector interface {
	Timeline(context.Context, launcher.InspectTimeline, func()) (launcher.InspectionPage, error)
	Output(context.Context, launcher.InspectOutput, func()) (launcher.InspectionPage, error)
	Cause(context.Context, launcher.InspectCause, func()) (launcher.InspectionPage, error)
	Spend(context.Context, launcher.InspectSpend, func()) (launcher.InspectionPage, error)
	Tasks(context.Context, launcher.InspectTasks, func()) (launcher.InspectionPage, error)
	Storage(context.Context, func()) (launcher.InspectionPage, error)
	Export(context.Context, launcher.InspectExport, func()) (launcher.InspectionPage, error)
	InspectionNext(context.Context, uuid.UUID, func()) (launcher.InspectionPage, error)
	InspectionClose(context.Context, uuid.UUID) error
	Diagnostic(context.Context, *bool) (launcher.DiagnosticStatus, error)
}

type inspectionCommand struct {
	commandSequence  int64
	referenceProblem string // captured before the durable command lookup
	origin           message
	localCauses      uint64
	kind             string
	selection        launcher.InspectTimeline
	output           launcher.InspectOutput
	cause            launcher.InspectCause
	enabled          *bool
	export           launcher.InspectExport
	destination      string
}
type inspectionFailure string

func (e inspectionFailure) Error() string           { return string(e) }
func (e inspectionFailure) InspectionCause() string { return string(e) }

func parseTimeline(raw string, selected uuid.UUID) (launcher.InspectTimeline, error) {
	selection := launcher.InspectTimeline{AgentID: selected}
	if strings.TrimSpace(raw) == "" {
		return selection, nil
	}
	n, err := parseStrict([]byte(raw))
	r := reader{kind: ErrCommand}
	if err != nil || !r.object(n, "", nil, []string{"agent_id", "from", "until"}) {
		return selection, inspectionFailure("inspection_invalid_selection")
	}
	if id := n.members["agent_id"]; id != nil {
		if id.kind != 's' {
			return selection, inspectionFailure("inspection_invalid_selection")
		}
		if id.text == "all" {
			selection.AgentID = uuid.UUID{}
		} else {
			var ok bool
			selection.AgentID, ok = parseID(id.text)
			if !ok {
				return selection, inspectionFailure("inspection_invalid_selection")
			}
		}
	}
	for key, target := range map[string]**int64{"from": &selection.From, "until": &selection.Until} {
		if value := n.members[key]; value != nil {
			if value.kind != 's' {
				return selection, inspectionFailure("inspection_invalid_selection")
			}
			layout := time.RFC3339Nano
			if len(value.text) == len("2006-01-02") {
				layout = "2006-01-02"
			}
			t, err := time.Parse(layout, value.text)
			if err != nil {
				return selection, inspectionFailure("inspection_invalid_selection")
			}
			ns := t.UnixNano()
			if !time.Unix(0, ns).Equal(t) {
				return selection, inspectionFailure("inspection_invalid_selection")
			}
			*target = &ns
		}
	}
	if selection.From != nil && selection.Until != nil && *selection.From >= *selection.Until {
		return selection, inspectionFailure("inspection_invalid_selection")
	}
	return selection, nil
}

func parseOutput(raw string) (launcher.InspectOutput, error) {
	var selection launcher.InspectOutput
	n, err := parseStrict([]byte(raw))
	r := reader{kind: ErrCommand}
	if err != nil || !r.object(n, "", []string{"sequence", "artifact"}, []string{"offset"}) {
		return selection, inspectionFailure("inspection_invalid_selection")
	}
	selection.Sequence = r.integer(n.members["sequence"], "sequence", 1, 1<<63-1)
	selection.Artifact = r.choice(n.members["artifact"], "artifact", "diagnostic", "events", "stderr", "stdout")
	if n.members["offset"] != nil {
		selection.Offset = r.integer(n.members["offset"], "offset", 0, 1<<63-1)
	}
	if r.err != nil {
		return selection, inspectionFailure("inspection_invalid_selection")
	}
	return selection, nil
}

func parseCause(raw string) (launcher.InspectCause, error) {
	var selection launcher.InspectCause
	n, err := parseStrict([]byte(raw))
	r := reader{kind: ErrCommand}
	if err != nil || !r.object(n, "", nil, []string{"turn", "tool", "paid", "landing", "command"}) || len(n.members) != 1 {
		return selection, inspectionFailure("inspection_invalid_selection")
	}
	for kind, value := range n.members {
		selection.Kind = kind
		selection.ID = r.id(value, kind)
	}
	if r.err != nil {
		return selection, inspectionFailure("inspection_invalid_selection")
	}
	return selection, nil
}

// RefusalCauseFor keeps a reason-specific action where one exists, otherwise
// retaining the launcher's code-level advice rather than generic unavailable.
func RefusalCauseFor(code, reason string) HostCause {
	if cause, ok := PromotionCauseFor(reason); ok {
		return cause
	}
	if cause, ok := inspectionCauses[reason]; ok {
		return cause
	}
	if cause, ok := hostCauses[reason]; ok {
		return cause
	}
	if code == "unauthorized" {
		code = "request_unauthorized"
	}
	return HostCauseFor(code)
}

func renderInspectionCause(row launcher.TimelineRow, fallback string) string {
	c := row.Cause
	code := c.Code
	if code == "checks_native_quarantined" && c.LiveInHost {
		code = "checks_native_quarantined_live"
	}
	fixed := RefusalCauseFor(fallback, code)
	return render("", "cause", causeFields(row)+"; "+fixed.Cause+"; next: "+fixed.Next)
}

func causeFields(row launcher.TimelineRow) string {
	c := row.Cause
	text := fmt.Sprintf("class=%s code=%s evidence=%s", c.Class, c.Code, c.Evidence)
	if row.Sequence > 0 {
		text += fmt.Sprintf(" sequence=%d", row.Sequence)
	}
	if c.ScopeKind != "" {
		text += " scope_kind=" + c.ScopeKind
	}
	for _, part := range []struct {
		key string
		id  uuid.UUID
	}{{"scope_id", c.ScopeID}, {"route", c.RouteID}, {"credential_scope", c.CredentialScopeID}, {"run", row.ValidationID}, {"turn", row.TurnID}, {"tool", row.ToolID}} {
		if part.id != (uuid.UUID{}) {
			text += " " + part.key + "=" + part.id.String()
		}
	}
	if c.Operation != "" {
		text += " operation=" + c.Operation
	}
	if row.Reason != "" && row.Reason != c.Code {
		text += " recorded_reason=" + row.Reason
	}
	if c.Evidence == "not_recorded" {
		text += "; recorded cause detail is unavailable; current state is not historical evidence"
	}
	return text
}

func (r *runner) inspectionLine(name, rest string) {
	view := ""
	if name == "/timeline" {
		fields := strings.Fields(rest)
		if r.cfg.Format == Plain {
			view = "plain"
			if len(fields) > 0 && fields[0] == "details" {
				view = "details"
				rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "details"))
				fields = fields[1:]
			}
		}
		if len(fields) == 1 && strings.HasPrefix(fields[0], "@") && !strings.Contains(fields[0], "/") {
			r.timelineReference(fields[0], view)
			return
		}
	}
	if r.connection.Inspector == nil {
		if view != "" {
			r.timelineLine(timelineUnsupported)
			return
		}
		r.cause(lineIDs{}, "inspection_unsupported_host", "")
		return
	}
	command := &inspectionCommand{kind: name, localCauses: r.localCauses}
	switch name {
	case "/export":
		selection, destination, err := parseExport(rest)
		if err != nil {
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
		command.export, command.destination = selection, destination
	case "/timeline":
		selection, err := parseTimeline(rest, r.selected.agent)
		if err != nil {
			if view != "" {
				r.timelineLine(timelineSyntax)
			} else {
				r.cause(lineIDs{}, "inspection_invalid_selection", "")
			}
			return
		}
		selection.View = view
		command.selection = selection
	case "/spend":
		selection, err := parseTimeline(rest, uuid.UUID{})
		if err != nil {
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
		command.selection = selection
	case "/tasks":
		selection, err := parseTimeline(rest, r.selected.agent)
		if err != nil || selection.AgentID == (uuid.UUID{}) || selection.From != nil || selection.Until != nil {
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
		command.selection = selection
	case "/storage":
		if strings.TrimSpace(rest) != "" {
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
	case "/output":
		if strings.TrimSpace(rest) == "" {
			if r.lastOutput == nil {
				r.cause(lineIDs{}, "inspection_output_no_default", "")
				return
			}
			command.origin = *r.lastOutput
			command.output = command.origin.output
		} else {
			selection, err := parseOutput(rest)
			if err != nil {
				r.cause(lineIDs{}, "inspection_invalid_selection", "")
				return
			}
			command.output = selection
		}
	case "/cause":
		if strings.TrimSpace(rest) == "" {
			if r.lastRefusal == nil {
				r.cause(lineIDs{}, "inspection_cause_no_default", "")
				return
			}
			// A local replay stays synchronous. Mark it at input so it
			// replaces an unfinished landing lookup even if still queued.
			r.localCauses++
			r.inspectionRow(*r.lastRefusal, launcher.InspectionPage{}, message{})
			return
		}
		selection, err := parseCause(rest)
		if err != nil {
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
		command.cause = selection
	case "/more":
		if strings.TrimSpace(rest) != "" {
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
	case "/diagnostic":
		switch strings.TrimSpace(rest) {
		case "on":
			value := true
			command.enabled = &value
		case "off":
			value := false
			command.enabled = &value
		case "", "status":
		default:
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
	}
	switch name {
	case "/timeline", "/tasks", "/spend":
		command.origin.ids.agent = command.selection.AgentID
	case "/cause":
		command.origin.subject = command.cause
		command.origin.id(command.cause.Kind, command.cause.ID)
	case "/output":
		command.origin.output = command.output
	case "/export":
		selector := command.export.Selector
		command.origin.ids.agent = selector.AgentID
		command.origin.id(selector.Kind, selector.ID)
	}
	// Log keeps today's [terminal] label if the connection is lost first.
	queued := job{inspection: command}
	if r.cfg.Format == Plain {
		queued.ids = command.origin.ids
	}
	r.pending = append(r.pending, queued)
}

// The serial command worker owns inspectionQuery, including resets on a new
// connection. It never borrows the event pump's cursor or reads Session.Since.
func (r *runner) inspect(j *job) (inspectionReply, error) {
	q := j.inspection
	if r.inspectionConnection != j.connection {
		r.inspectionQuery = inspectionCursor{}
		r.inspectionConnection = j.connection
		r.inspectionDiagnostic = false
	}
	cursor := r.inspectionQuery
	if cursor.lookup != nil && (q.kind != "/more" || q.localCauses != cursor.lookup.localCauses) {
		cursor = inspectionCursor{}
	}
	r.inspectionQuery = inspectionCursor{}
	reply := inspectionReply{origin: q.origin, view: q.selection.View}
	if q.kind == "/more" {
		reply.origin, reply.view = cursor.origin, cursor.view
	}
	inspector, ctx := j.connection.Inspector, j.connection.ctx
	if inspector == nil {
		return reply, inspectionFailure("inspection_unsupported_host")
	}
	progress := func() {
		m := reply.origin
		if q.kind == "/more" {
			m.id("query_id", cursor.id)
		}
		r.post(j.connection, func() {
			if reply.view != "" {
				r.timelineLine("Reading verified history; no work is starting.")
			} else if r.cfg.Format == Plain {
				r.report(m, "Reading verified history; no work is starting.")
			} else {
				r.queryLine(m, "inspection", "scanning verified history")
			}
		})
	}
	var page launcher.InspectionPage
	var err error
	switch q.kind {
	case "/export":
		reply.data, err = r.exportFile(ctx, inspector, q, progress)
		return reply, err
	case "/timeline":
		page, err = inspector.Timeline(ctx, q.selection, progress)
	case "/output":
		if q.commandSequence != 0 {
			reply.origin = message{}
			page, err = inspector.Output(ctx, launcher.InspectOutput{Sequence: q.commandSequence, Artifact: "command"}, progress)
			var cause interface{ InspectionCause() string }
			if !errors.As(err, &cause) || cause.InspectionCause() != "inspection_output_unsupported" {
				break
			}
			if q.referenceProblem != "" {
				reply.data = q.referenceProblem
				return reply, nil
			}
			if !q.origin.canReadOutput() {
				break
			}
			reply.origin = q.origin
		}
		if q.output.Sequence != 0 {
			page, err = inspector.Output(ctx, q.output, progress)
		} else {
			cause := q.origin.subject
			if q.origin.failedRequest != (uuid.UUID{}) {
				cause.ID = q.origin.failedRequest
			}
			cursor.lookup = &landingLookup{request: cause.ID, artifact: q.output.Artifact, localCauses: q.localCauses}
			page, err = inspector.Cause(ctx, cause, progress)
		}
	case "/cause":
		page, err = inspector.Cause(ctx, q.cause, progress)
	case "/spend":
		page, err = inspector.Spend(ctx, launcher.InspectSpend{AgentID: q.selection.AgentID, From: q.selection.From, Until: q.selection.Until}, progress)
	case "/tasks":
		page, err = inspector.Tasks(ctx, launcher.InspectTasks{AgentID: q.selection.AgentID}, progress)
	case "/storage":
		page, err = inspector.Storage(ctx, progress)
	case "/more":
		if cursor.id == (uuid.UUID{}) {
			return reply, inspectionFailure("inspection_no_query")
		}
		page, err = inspector.InspectionNext(ctx, cursor.id, progress)
	case "/diagnostic":
		status, err := inspector.Diagnostic(ctx, q.enabled)
		if q.enabled == nil || err != nil || status.Enabled == r.inspectionDiagnostic {
			r.inspectionQuery = cursor
		} else {
			r.inspectionQuery.view = cursor.view // /more can explain the lost view
		}
		if err == nil {
			r.inspectionDiagnostic = status.Enabled
		}
		reply.data = status
		reply.keepLine = r.inspectionQuery.id != (uuid.UUID{})
		return reply, err
	}
	if err != nil {
		return reply, err
	}
	if reply.view != "" && (page.View != reply.view || page.Kind != "timeline") {
		return reply, inspectionFailure("inspection_unsupported_host")
	}
	if lookup := cursor.lookup; lookup != nil {
		lookup.collect(page, reply.origin)
		switch {
		case page.Next:
			reply.data = lookupPending{page.QueryID, page.ThroughSequence}
		case len(lookup.choices) == 1 && lookup.withheld == "":
			choice := lookup.choices[0]
			reply.origin = choice.message(reply.origin)
			reply.cache = true
			page, err = inspector.Output(ctx, reply.origin.output, progress)
			if err != nil {
				return reply, err
			}
			cursor.lookup = nil
		default:
			reply.data = *lookup
		}
	}
	if page.Next {
		r.inspectionQuery = inspectionCursor{id: page.QueryID, origin: reply.origin, lookup: cursor.lookup, view: reply.view}
	}
	if reply.data == nil {
		reply.data = page
	}
	reply.keepLine = q.kind == "/more"
	return reply, nil
}

func (r *runner) inspectionResult(reply inspectionReply, err error) {
	m := reply.origin
	if !reply.keepLine {
		r.finishOutput()
	}
	if reply.cache && m.timeline == "" {
		if _, ok := r.messages.lookup(m.number); ok {
			slot := &r.messages.recent[m.number%uint64(len(r.messages.recent))]
			slot.output.Sequence = m.output.Sequence
		}
	}
	if err != nil {
		code := "inspection_read_failed"
		var cause interface{ InspectionCause() string }
		if errors.As(err, &cause) && inspectionCauses[cause.InspectionCause()].Next != "" {
			code = cause.InspectionCause()
		}
		if reply.view != "" {
			r.timelineLine(r.timelineFailure(code))
			return
		}
		if m.output.Artifact == "service" && code == "inspection_output_not_recorded" {
			r.servicesNotice(m, "cause="+code, "There is no stored service answer to show.")
			return
		}
		if r.cfg.Format == Plain {
			r.lastRefusal = &launcher.TimelineRow{Kind: "cause", AgentID: m.ids.agent, ContextID: m.ids.context, TurnID: m.ids.turn, Cause: &launcher.InspectionCause{Class: "refused", Code: code, Evidence: "live"}}
			r.report(m, r.inspectionAdvice(code, r.messages.count+1, m))
		} else {
			r.cause(lineIDs{}, code, "")
		}
		if code == "export_body_selector_ambiguous" {
			var refused interface {
				OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string)
			}
			if errors.As(err, &refused) {
				_, detail, _ := refused.OwnerRefusal()
				var sequence int64
				var artifact string
				n, scanErr := fmt.Sscanf(detail.Name, "source_sequence=%d artifact=%s", &sequence, &artifact)
				if scanErr == nil && n == 2 && sequence > 0 && (artifact == "events" || artifact == "stdout" || artifact == "stderr") && detail.Name == fmt.Sprintf("source_sequence=%d artifact=%s", sequence, artifact) {
					r.queryLine(m, "export selector", detail.Name)
				}
			}
		}
		return
	}
	switch p := reply.data.(type) {
	case string:
		r.window(p)
	case lookupPending:
		m.id("query_id", p.id)
		m.sequence("as_of", uint64(p.through))
		r.report(m, "Still reading history for this landing's checks. Type /more to continue.")
	case landingLookup:
		r.outputChoices(m, p)
	case exportResult:
		if r.cfg.Format == Plain {
			r.report(m, "Export complete; its footer was verified and the file synced and closed.")
		} else {
			r.say(lineIDs{}, "export", "complete; footer verified; file synced and closed")
		}
	case launcher.DiagnosticStatus:
		r.diagnosticOn = p.Enabled
		if r.cfg.Format == Plain {
			if p.Enabled {
				r.window("Diagnostic mode is on for this connection; guarded local detail may be shown.")
			} else {
				r.window("Diagnostic mode is off for this connection.")
			}
			return
		}
		mode := "off"
		if p.Enabled {
			mode = "on"
		}
		r.say(lineIDs{}, "diagnostic", mode+"; private to this connection")
	case launcher.InspectionPage:
		if p.View != "" && r.cfg.Format == Plain {
			r.timelinePage(p)
			return
		}
		for _, row := range p.Rows {
			r.inspectionRow(row, p, m)
		}
		m.id("query_id", p.QueryID)
		m.sequence("as_of", uint64(p.ThroughSequence))
		state := "end"
		if p.ScanPending {
			state = "scan_pending; next: /more"
		} else if p.Next {
			state = "more_rows; next: /more"
		}
		kind := p.Kind
		if kind == "" {
			kind = "timeline"
			if r.cfg.Format == Plain && len(p.Rows) > 0 && (p.Rows[0].Kind == "output" || p.Rows[0].Kind == "cause") {
				kind = p.Rows[0].Kind
			}
		}
		if counts := p.TaskCounts; counts != nil {
			r.queryLine(m, "tasks", fmt.Sprintf("waiting_ready=%d waiting_blocked=%d active=%d", counts.WaitingReady, counts.WaitingBlocked, counts.Active))
		}
		coordinate := fmt.Sprintf("as_of=%d", p.ThroughSequence)
		if p.ObservedUTCNS > 0 {
			coordinate += fmt.Sprintf(" live_observed_utc_ns=%d", p.ObservedUTCNS)
		}
		r.queryLine(m, kind, fmt.Sprintf("%s mode=%s %s", coordinate, p.Mode, state))
	}
}

func renderTimelineRow(row launcher.TimelineRow) string {
	line := timelineFields(row, Log, func(code string) string { return HostCauseFor(code).Next })
	if row.Folder != nil {
		line = strings.TrimSuffix(line, "\n") + " folder.finished " + toolsLogList(row.Folder) + "\n"
	}
	if row.Web != nil {
		line = strings.TrimSuffix(line, "\n") + " web.refused " + toolsLogList(row.Web) + "\n"
	}
	if row.Searched != nil {
		line = strings.TrimSuffix(line, "\n") + " web.searched " + toolsLogList(row.Searched) + "\n"
	}
	return line
}

func timelineFields(row launcher.TimelineRow, format Format, advice func(string) string) string {
	if p := row.Storage; p != nil {
		text := fmt.Sprintf("item=%d category=%s state=%s logical_bytes=%s complete=%t match=%s native_state=%s profile_state=%s", p.Item, p.Category, p.State, p.LogicalBytes, p.Complete, p.Match, p.NativeState, p.ProfileState)
		if !p.Complete {
			text += " bytes_are_lower_bound"
		}
		if row.ValidationID != (uuid.UUID{}) {
			text += " run=" + row.ValidationID.String()
		}
		if p.RecordedState != "" {
			text += " recorded_state=" + p.RecordedState
		}
		if p.Path != "" {
			text += " path=" + strconv.Quote(p.Path)
		}
		if p.FallbackCause != "" {
			text += fmt.Sprintf(" cold_fallback=%s host_local_count=%d", p.FallbackCause, p.FallbackCount)
		}
		if row.Withheld != "" {
			text += " " + row.Withheld
		}
		switch p.Advice {
		case "seed_delete_safe":
			if format == Plain {
				text += "; you can safely delete a seed folder; the next check rebuilds it if needed; inspection never deletes"
			} else {
				text += "; deleting a seed folder is always safe; next check rebuilds it if needed; owner deletes, inspection never does"
			}
		case "converter_stop_host":
			if format == Plain {
				text += "; stop the host before you remove it; inspection never deletes"
			} else {
				text += "; stop the host before owner removal; inspection never deletes"
			}
		case "retain_run":
			text += "; retained resources: do not delete while the host owns them; use documented cleanup"
		}
		return render("", "storage", text)
	}
	if p := row.Spend; p != nil {
		text := fmt.Sprintf("kind=%s currency=USD settled_micros=%s held_micros=%s attempts=%d", p.Kind, p.SettledMicros, p.HeldMicros, p.Attempts)
		if p.Kind != "total" {
			provider := p.Provider
			if p.Purpose == "search" {
				provider += " (search)"
			}
			text += fmt.Sprintf(" agent=%s provider=%s admission_day=%s", row.AgentID, provider, p.Day)
		}
		if p.Kind == "hold" || p.Kind == "unresolved" {
			text += fmt.Sprintf(" attempt=%s state=%s admission_utc_ns=%d", row.AttemptID, row.Status, p.AdmissionUTCNS)
		}
		if p.Kind == "total" && p.Attempts == 0 {
			text += " empty"
		}
		return render("", "spend", text)
	}
	if p := row.Task; p != nil {
		return render("", "tasks", fmt.Sprintf("task=%s version=%d state=%s readiness=%s reason=%s assignment=%s generation=%d agent=%s context=%s sequence=%d", p.TaskID, p.Version, row.Status, p.Readiness, row.Reason, p.AssignmentID, p.Generation, row.AgentID, row.ContextID, row.Sequence))
	}
	if row.Cause != nil {
		if row.Searched != nil || row.Web != nil && strings.HasPrefix(row.Web.Cause.Code, "search_") ||
			row.Operation == "web.search" && row.Cause.Code == "busy" {
			return render("", "cause", causeFields(row))
		}
		if row.Execution != nil {
			return render("", "cause", causeFields(row)+"; "+checkLocation(historyCheck(row)))
		}
		return renderInspectionCause(row, "unavailable")
	}
	id := func(value uuid.UUID) string {
		if value == (uuid.UUID{}) {
			return "none"
		}
		return value.String()
	}
	text := fmt.Sprintf("[timeline] sequence=%d subrow=%d agent=%s context=%s turn=%s kind=%s", row.Sequence, row.Subrow, id(row.AgentID), id(row.ContextID), id(row.TurnID), row.Kind)
	for _, pair := range []struct{ name, value string }{{"status", row.Status}, {"reason", row.Reason}, {"operation", row.Operation}, {"purpose", row.Purpose}, {"visibility", row.Visibility}, {"join", row.Join}, {"slot", row.Slot}} {
		if pair.value != "" {
			text += " " + pair.name + "=" + pair.value
		}
	}
	for _, pair := range []struct {
		name  string
		value uuid.UUID
	}{{"request", row.RequestID}, {"validation", row.ValidationID}, {"generation", row.GenerationID}, {"attempt", row.AttemptID}, {"tool", row.ToolID}, {"workspace", row.WorkspaceID}, {"work", row.WorkID}, {"scratch", row.ScratchID}, {"observation", row.ObservationID}, {"merge_back", row.MergeBackID}, {"author_context", row.AuthorContextID}} {
		if pair.value != (uuid.UUID{}) {
			text += " " + pair.name + "=" + pair.value.String()
		}
	}
	if row.SourceSequence != 0 {
		text += fmt.Sprintf(" source_sequence=%d", row.SourceSequence)
	}
	if row.Revision != 0 {
		text += fmt.Sprintf(" revision=%d", row.Revision)
	}
	if row.SHA256 != "" {
		text += " sha256=" + string(row.SHA256)
	}
	if row.CheckName != "" {
		text += fmt.Sprintf(" check=%q", row.CheckName)
	}
	if row.Execution != nil {
		text += "; " + checkLocation(historyCheck(row))
	}
	if row.TestName != "" {
		text += fmt.Sprintf(" test=%q", row.TestName)
	}
	if row.ChangedCount != 0 {
		text += fmt.Sprintf(" changed_count=%d", row.ChangedCount)
	}
	if row.ChangedPath != "" {
		text += fmt.Sprintf(" changed_path=%q", row.ChangedPath)
	}
	if row.WorkspacePath != "" {
		text += fmt.Sprintf(" workspace_path=%q", row.WorkspacePath)
	}
	if output := row.Output; output != nil {
		text += fmt.Sprintf(" output_sequence=%d artifact=%s bytes=%d availability=%s", output.SourceSequence, output.Artifact, output.Bytes, output.Availability)
		if output.SHA256 != "" {
			text += " sha256=" + string(output.SHA256)
		}
	}
	if row.Status == "record_unavailable" {
		text += "; next: " + advice("record_unavailable")
	}
	if row.Withheld != "" {
		text += " " + row.Withheld + "; next: " + advice(row.Withheld)
	}
	if row.TailBytes > 0 {
		text += fmt.Sprintf(" cut_tail_bytes=%d", row.TailBytes)
	}
	if row.Text != "" {
		text += "\n" + render("", "output", row.Text)
	}
	return text + "\n"
}

func (r *runner) inspectHelp() {
	help := r.window
	output := "/output uses the latest selector this view printed"
	if r.cfg.Format == Plain {
		output = "Bare /output uses the latest output selector from an inspection row"
		r.window("Bare /cause repeats the last refusal or cause shown here. For a check or landing, use /output @N diagnostic.")
		help(`/timeline [details] [@N|JSON] | /more | /diagnostic on|off|status`)
		help(`Newest events first, with local times and names as recorded. Use details for technical rows, including bookkeeping, not to turn on diagnostics. /details on doesn't change a timeline.`)
		help(`/timeline uses the agent selected when you type it, or the whole colony if none. @N selects a message's agent or, if unbound, the whole colony. For example: /timeline details @3`)
		help(`/timeline {"agent_id":"all","from":"2026-01-01","until":"2026-02-01"} includes owner events. Any field can be omitted. Use an agent UUID instead of all for one agent. Dates start at midnight UTC; from is included, until isn't.`)
		help(`For a local time, include the UTC offset for that date, for example /timeline {"from":"2026-12-28T15:00:00-05:00"}.`)
		help(`Each page can scan the entire history as of the first read, even with filters. Long histories can take time. Use /more to continue checking or get older events.`)
		help(`Use the first @N on a row with /details @N or /cause @N. /final @N reads a recorded answer for an available turn. Your old message text isn't shown again.`)
		help(`/output @N follows a timeline command or stored service answer. Otherwise a command with that number takes priority over a check or landing. For checks use /diagnostic on, then /output @N diagnostic (or events, stdout or stderr).`)
		help(`/restore takes the change or command number from /changes, not a message number. If they conflict, use /changes in a fresh window.`)
		r.window("For a landing, /output @N diagnostic looks up failed checks. Type /more if the search isn't finished. Another inspection command replaces the search.")
	} else {
		help = func(text string) { r.say(lineIDs{}, "inspection", text) }
		help(`/timeline [{"agent_id":"UUID|all","from":"TIME","until":"TIME"}] | /more | /diagnostic on|off|status`)
		help("bare /timeline selects the current agent, or all agents when none is selected; agent_id=all also includes owner-level records; dates are UTC YYYY-MM-DD or RFC3339 with an offset; range is [from,until), order is ledger sequence")
	}
	help("pages are fixed-height, at most 32 rows and 128 KiB; scans continue automatically up to 256 times, then /more continues; reads change no colony state")
	if r.cfg.Format == Log {
		help("/output @N shows command @N's untrusted output first, otherwise this window's check or landing. Add diagnostic, events, stdout or stderr to select the window reference only.")
	}
	help("ordinary pages withhold local paths and check output text; /diagnostic on is connection-local and resets on reconnect; a mode change discards the query")
	help(output + `; /output {"sequence":N,"artifact":"diagnostic|events|stderr|stdout","offset":N}; /more reads the next 16 KiB page`)
	help(`/export {"selector":{"kind":"agent","agent_id":"UUID","from":"TIME","until":"TIME"},"out":"NEW_FILE"}; or selector {"kind":"turn|task|landing","id":"UUID"}; optional bodies [{"source_sequence":N,"artifact":"events|stdout|stderr"}]`)
	help("export is ordinary regardless of view mode; diagnostic export needs diagnostic:true and /diagnostic on; private context objects are metadata only; direct supports and complete commit companions retain provenance")
	help("ordinary export gives every coarse sealed record only its coarse row, with no descriptors and no payload-derived support; diagnostic export is an explicit owner audit; the credential veto applies to exported row payloads and chosen bodies")
	help("export pulls bounded chunks to a new file outside colony storage; never overwrite, rename or delete; footer required; disconnect or failure leaves an incomplete file; success requires prefix Sync, footer validation, final Sync and Close")
	help("choose a private output directory; Windows privacy depends on its inherited ACLs; resident-credential veto cannot recognize revoked/released or never-held secrets")
	cause := `/cause {"turn|tool|paid|landing|command":"UUID"} reads a cause with recorded, live or not_recorded evidence`
	if r.cfg.Format == Log {
		cause = "/cause repeats the last refusal this view printed; " + cause
	}
	help(cause)
	help(`/spend [{"agent_id":"UUID|all","from":"TIME","until":"TIME"}] defaults to every agent and the whole history; USD microdollars group by origin agent, sealed provider, purpose and UTC admission day; later results through the fixed height update that admission bucket; holds are listed apart`)
	help("spend follows Core exactly: unresolved held attempts keep their full maximum; an unsupported correction preserves established cost and the existing hold state; unknown attempts are shown even without a hold; at most 8192 selected attempts, otherwise shorten the range; totals appear only after the scan finishes")
	help(`/tasks [{"agent_id":"UUID"}] uses the selected agent and the unchanged owner evaluator; /more stays at the same head; task_facts_stale means run /tasks again; /service and /outages keep their meanings`)
	help("/storage is a live read-only inventory: depth 12, 4096 entries, no links followed, no live run opened; incomplete bytes are a lower bound; paths require diagnostic mode; fallback counts are host-local, not durable")
	help("deleting a seed folder is always safe, including current seeds; the next check rebuilds it if needed; stop the host before removing converters; the owner deletes, inspection never does; unknown retained identities are not walked")
	help("new inspection queries replace the previous query; diagnostic detail is guarded once per source/page against resident credentials, including decoded JSON keys and values; this is a veto, not a general scrubber; restored hosts need credential re-binding; binary or undecodable bodies are withheld")
	help("the credential guard can check only secrets resident in the host, not revoked/released versions or secrets it never held; unrestricted same-user code can attach as owner")
}

var inspectionCauses = map[string]HostCause{
	"diagnostic_required":                      {"this export has no diagnostic authority", "turn /diagnostic on in this view and explicitly request diagnostic export"},
	"export_selection_too_large":               {"the export's direct support set is full", "narrow the export selection"},
	"export_agent_origins_too_large":           {"the agent export's context-origin/join table is full", "select by one turn, task or landing ID instead; a shorter time range cannot shrink the context table"},
	"export_join_limit":                        {"the source history exceeds the concurrent-join bound", "preserve the source and report this bounded-history refusal; a shorter time range does not remove earlier open joins"},
	"export_record_too_large":                  {"a projected record exceeds the export line bound", "preserve the source and choose a smaller supported record"},
	"export_body_selector_unavailable":         {"a chosen source/artifact is not in this selection", "choose an events, stdout or stderr selector printed by /timeline"},
	"export_body_selector_ambiguous":           {"a source/artifact selector names more than one reference", "choose another unambiguous recorded artifact"},
	"export_destination_unavailable":           {"the view cannot establish the colony storage boundary", "reattach using the terminal executable and retry with an external destination"},
	"export_inside_colony":                     {"the destination is inside managed colony storage", "choose an existing private directory outside the colony"},
	"export_exists":                            {"the destination already exists and was not changed", "choose a new destination; export never overwrites"},
	"export_incomplete":                        {"the export stopped without a verified complete file", "preserve the partial file or remove it yourself, then retry to a new destination"},
	"export_io_failed":                         {"writing, syncing or closing the export failed", "check the destination's access and space, then retry to a new file; any existing footer is not a durability acknowledgement"},
	"spend_range_too_large":                    {"the selected admissions exceed the bounded spend table", "shorten the /spend admission range"},
	"task_facts_stale":                         {"the task head changed during enumeration", "run /tasks again"},
	"inspection_output_no_default":             {"this view has not printed an output selector", "run /timeline and choose an offered output selector"},
	"inspection_cause_no_default":              {"this view has not printed a refusal", "supply a turn, tool, paid, landing or command ID"},
	"inspection_output_unsupported":            {"that source or artifact is not supported output", "select an offered diagnostic, events, stdout or stderr artifact"},
	"inspection_output_not_recorded":           {"that finish or artifact is not recorded in this snapshot", "use a selector offered by /timeline"},
	"inspection_command_output_not_kept":       {"no output was kept for that command", "if still running, try again after it ends"},
	"not_recorded":                             {"no body reference was recorded", "use another recorded artifact"},
	"artifact_unavailable":                     {"this diagnostic body was deliberately collected", "consult a retained export or another artifact; this is not corruption"},
	"artifact_missing":                         {"the referenced diagnostic body is missing", "restore the colony's ledger/body backup; do not repair an agent working directory"},
	"artifact_corrupt":                         {"the referenced diagnostic body failed verification", "restore the colony's ledger/body backup; do not repair an agent working directory"},
	"sealed":                                   {"the attempt is export-sealed", "use diagnostic mode only for an explicit owner-local audit; it does not release the seal"},
	"cause_not_recorded":                       {"no cause detail is available in this snapshot or host", "use retained evidence; today's grants and budgets do not establish historical causes"},
	"cause_detail_not_recorded_or_unavailable": {"only the coarse recorded outcome is available", "consult retained evidence; do not infer the cause from current state"},
	"checks_refused_before_admission":          {"the check request was refused before admission; no runner started", "review the reported refusal category, check selection and read authority"},
	"inspection_connection_lost":               {"the owner connection ended", "reattach and start a new query; diagnostic mode resets"},
	"inspection_busy":                          {"the owner read entrance is busy", "retry after the current request finishes"},
	"inspection_not_ready":                     {"the host has not published a usable inspection store", "wait for ready or read the startup line"},
	"inspection_stopping":                      {"the host is closing its inspection store", "wait for shutdown, then start or attach to a ready host"},
	"inspection_no_query":                      {"this connection has no unfinished inspection", "start /timeline before /more"},
	"inspection_cursor_lost":                   {"this query does not belong to this connection or was discarded", "start /timeline again"},
	"inspection_invalid_selection":             {"the inspection arguments or range are invalid", "use /help inspect for the accepted forms"},
	"inspection_read_failed":                   {"the verified source read or close failed; this is not the end of history", "inspect host storage and repair access before starting /timeline again"},
	"inspection_unsupported_version":           {"this build cannot decode a consumed record version", "restart the host with a build supporting that record version"},
	"inspection_unsupported_host":              {"this host has no owner inspection entrance", "restart the host with this build"},
	"inspection_inconsistent":                  {"the recorded identities or joins contradict one another", "preserve the ledger and inspect its integrity before new work"},
	"inspection_range_too_large":               {"the bounded inspection join table is full", "preserve the ledger and use a build with adequate bounded inspection capacity"},
	"inspection_row_too_large":                 {"one projected row exceeds the reply bound", "select a smaller source range and preserve the oversized record for investigation"},
	"record_unavailable":                       {"a required recorded join is absent", "inspect the named join and restore missing history from an owner-held backup"},
	"withheld_local_content":                   {"ordinary inspection withholds local detail", "use /diagnostic on for guarded local detail and retained output text"},
	"credential_guard_unavailable":             {"the host cannot establish the credential veto for this detail", "start a host with the inspection credential guard and its credential source"},
	"content_withheld":                         {"the credential veto withheld this detail", "remove sensitive content at its source; do not bypass the guard"},
	"unsupported_body":                         {"the source representation cannot be safely decoded", "inspect the source producer; no raw fallback is available"},
}

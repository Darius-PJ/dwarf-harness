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
	kind        string
	selection   launcher.InspectTimeline
	output      launcher.InspectOutput
	cause       launcher.InspectCause
	enabled     *bool
	export      launcher.InspectExport
	destination string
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
	return render("", "cause", text+"; "+fixed.Cause+"; next: "+fixed.Next)
}

func (r *runner) inspectionLine(name, rest string) {
	if r.connection.Inspector == nil {
		r.cause(lineIDs{}, "inspection_unsupported_host", "")
		return
	}
	command := &inspectionCommand{kind: name}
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
			r.cause(lineIDs{}, "inspection_invalid_selection", "")
			return
		}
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
			command.output = *r.lastOutput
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
			r.writeService(renderTimelineRow(*r.lastRefusal))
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
	r.pending = append(r.pending, job{inspection: command})
}

// The serial command worker owns inspectionQuery, including resets on a new
// connection. It never borrows the event pump's cursor or reads Session.Since.
func (r *runner) inspect(j *job) (any, error) {
	if r.inspectionConnection != j.connection {
		r.inspectionQuery = uuid.UUID{}
		r.inspectionConnection = j.connection
		r.inspectionDiagnostic = false
	}
	progress := func() { r.post(j.connection, func() { r.say(lineIDs{}, "inspection", "scanning verified history") }) }
	inspector, ctx := j.connection.Inspector, j.connection.ctx
	if inspector == nil {
		return nil, inspectionFailure("inspection_unsupported_host")
	}
	var page launcher.InspectionPage
	var err error
	switch j.inspection.kind {
	case "/export":
		r.inspectionQuery = uuid.UUID{}
		return r.exportFile(ctx, inspector, j.inspection, progress)
	case "/timeline":
		r.inspectionQuery = uuid.UUID{}
		page, err = inspector.Timeline(ctx, j.inspection.selection, progress)
	case "/output":
		r.inspectionQuery = uuid.UUID{}
		page, err = inspector.Output(ctx, j.inspection.output, progress)
	case "/cause":
		r.inspectionQuery = uuid.UUID{}
		page, err = inspector.Cause(ctx, j.inspection.cause, progress)
	case "/spend":
		r.inspectionQuery = uuid.UUID{}
		page, err = inspector.Spend(ctx, launcher.InspectSpend(j.inspection.selection), progress)
	case "/tasks":
		r.inspectionQuery = uuid.UUID{}
		page, err = inspector.Tasks(ctx, launcher.InspectTasks{AgentID: j.inspection.selection.AgentID}, progress)
	case "/storage":
		r.inspectionQuery = uuid.UUID{}
		page, err = inspector.Storage(ctx, progress)
	case "/more":
		if r.inspectionQuery == (uuid.UUID{}) {
			return nil, inspectionFailure("inspection_no_query")
		}
		page, err = inspector.InspectionNext(ctx, r.inspectionQuery, progress)
	case "/diagnostic":
		status, err := inspector.Diagnostic(ctx, j.inspection.enabled)
		if j.inspection.enabled != nil && err == nil && status.Enabled != r.inspectionDiagnostic {
			r.inspectionQuery = uuid.UUID{}
		}
		if err == nil {
			r.inspectionDiagnostic = status.Enabled
		}
		return status, err
	}
	if err != nil {
		r.inspectionQuery = uuid.UUID{}
		return nil, err
	}
	if page.Next {
		r.inspectionQuery = page.QueryID
	} else {
		r.inspectionQuery = uuid.UUID{}
	}
	return page, nil
}

func (r *runner) inspectionResult(data any, err error) {
	if err != nil {
		code := "inspection_read_failed"
		var cause interface{ InspectionCause() string }
		if errors.As(err, &cause) && inspectionCauses[cause.InspectionCause()].Next != "" {
			code = cause.InspectionCause()
		}
		r.cause(lineIDs{}, code, "")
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
					r.say(lineIDs{}, "export selector", detail.Name)
				}
			}
		}
		return
	}
	switch p := data.(type) {
	case exportResult:
		r.say(lineIDs{}, "export", "complete; footer verified; file synced and closed")
	case launcher.DiagnosticStatus:
		mode := "off"
		if p.Enabled {
			mode = "on"
		}
		r.say(lineIDs{}, "diagnostic", mode+"; private to this connection")
	case launcher.InspectionPage:
		for _, row := range p.Rows {
			r.writeService(renderTimelineRow(row))
			if row.Output != nil {
				ref := row.Output
				if ref.Artifact == "diagnostic" || ref.Artifact == "events" || ref.Artifact == "stdout" || ref.Artifact == "stderr" {
					if r.lastOutput == nil || r.lastOutput.Sequence != ref.SourceSequence || r.lastOutput.Artifact != "diagnostic" {
						r.lastOutput = &launcher.InspectOutput{Sequence: ref.SourceSequence, Artifact: ref.Artifact}
					}
				}
			}
			if row.Cause != nil {
				copy := row
				r.lastRefusal = &copy
			}
		}
		state := "end"
		if p.ScanPending {
			state = "scan_pending; next: /more"
		} else if p.Next {
			state = "more_rows; next: /more"
		}
		kind := p.Kind
		if kind == "" {
			kind = "timeline"
		}
		if counts := p.TaskCounts; counts != nil {
			r.say(lineIDs{}, "tasks", fmt.Sprintf("waiting_ready=%d waiting_blocked=%d active=%d", counts.WaitingReady, counts.WaitingBlocked, counts.Active))
		}
		coordinate := fmt.Sprintf("as_of=%d", p.ThroughSequence)
		if p.ObservedUTCNS > 0 {
			coordinate += fmt.Sprintf(" live_observed_utc_ns=%d", p.ObservedUTCNS)
		}
		r.say(lineIDs{}, kind, fmt.Sprintf("%s mode=%s %s", coordinate, p.Mode, state))
	}
}

func renderTimelineRow(row launcher.TimelineRow) string {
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
			text += "; deleting a seed folder is always safe; next check rebuilds it if needed; owner deletes, inspection never does"
		case "converter_stop_host":
			text += "; stop the host before owner removal; inspection never deletes"
		case "retain_run":
			text += "; retained resources: do not delete while the host owns them; use documented cleanup"
		}
		return render("", "storage", text)
	}
	if p := row.Spend; p != nil {
		text := fmt.Sprintf("kind=%s currency=USD settled_micros=%s held_micros=%s attempts=%d", p.Kind, p.SettledMicros, p.HeldMicros, p.Attempts)
		if p.Kind != "total" {
			text += fmt.Sprintf(" agent=%s provider=%s admission_day=%s", row.AgentID, p.Provider, p.Day)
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
		text += "; next: " + HostCauseFor("record_unavailable").Next
	}
	if row.Withheld != "" {
		cause := HostCauseFor(row.Withheld)
		text += " " + row.Withheld + "; next: " + cause.Next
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
	r.say(lineIDs{}, "inspection", `/timeline [{"agent_id":"UUID|all","from":"TIME","until":"TIME"}] | /more | /diagnostic on|off|status`)
	r.say(lineIDs{}, "inspection", "bare /timeline selects the current agent, or all agents when none is selected; agent_id=all also includes owner-level records; dates are UTC YYYY-MM-DD or RFC3339 with an offset; range is [from,until), order is ledger sequence")
	r.say(lineIDs{}, "inspection", "pages are fixed-height, at most 32 rows and 128 KiB; scans continue automatically up to 256 times, then /more continues; reads change no colony state")
	r.say(lineIDs{}, "inspection", "ordinary pages withhold local paths and all output text; /diagnostic on is connection-local and resets on reconnect; a mode change discards the query")
	r.say(lineIDs{}, "inspection", `/output uses the latest selector this view printed; /output {"sequence":N,"artifact":"diagnostic|events|stderr|stdout","offset":N}; /more reads the next 16 KiB page`)
	r.say(lineIDs{}, "inspection", `/export {"selector":{"kind":"agent","agent_id":"UUID","from":"TIME","until":"TIME"},"out":"NEW_FILE"}; or selector {"kind":"turn|task|landing","id":"UUID"}; optional bodies [{"source_sequence":N,"artifact":"events|stdout|stderr"}]`)
	r.say(lineIDs{}, "inspection", "export is ordinary regardless of view mode; diagnostic export needs diagnostic:true and /diagnostic on; private context objects are metadata only; direct supports and complete commit companions retain provenance")
	r.say(lineIDs{}, "inspection", "ordinary export gives every coarse sealed record only its coarse row, with no descriptors and no payload-derived support; diagnostic export is an explicit owner audit; the credential veto applies to exported row payloads and chosen bodies")
	r.say(lineIDs{}, "inspection", "export pulls bounded chunks to a new file outside colony storage; never overwrite, rename or delete; footer required; disconnect or failure leaves an incomplete file; success requires prefix Sync, footer validation, final Sync and Close")
	r.say(lineIDs{}, "inspection", "choose a private output directory; Windows privacy depends on its inherited ACLs; resident-credential veto cannot recognize revoked/released or never-held secrets")
	r.say(lineIDs{}, "inspection", `/cause repeats the last refusal this view printed; /cause {"turn|tool|paid|landing|command":"UUID"} reads a cause with recorded, live or not_recorded evidence`)
	r.say(lineIDs{}, "inspection", `/spend [{"agent_id":"UUID|all","from":"TIME","until":"TIME"}] defaults to every agent and the whole history; USD microdollars group by origin agent, sealed provider and UTC admission day; later results through the fixed height update that admission bucket; holds are listed apart`)
	r.say(lineIDs{}, "inspection", "spend follows Core exactly: unresolved held attempts keep their full maximum; an unsupported correction preserves established cost and the existing hold state; unknown attempts are shown even without a hold; at most 8192 selected attempts, otherwise shorten the range; totals appear only after the scan finishes")
	r.say(lineIDs{}, "inspection", `/tasks [{"agent_id":"UUID"}] uses the selected agent and the unchanged owner evaluator; /more stays at the same head; task_facts_stale means run /tasks again; /service and /outages keep their meanings`)
	r.say(lineIDs{}, "inspection", "/storage is a live read-only inventory: depth 12, 4096 entries, no links followed, no live run opened; incomplete bytes are a lower bound; paths require diagnostic mode; fallback counts are host-local, not durable")
	r.say(lineIDs{}, "inspection", "deleting a seed folder is always safe, including current seeds; the next check rebuilds it if needed; stop the host before removing converters; the owner deletes, inspection never does; unknown retained identities are not walked")
	r.say(lineIDs{}, "inspection", "new inspection queries replace the previous query; diagnostic detail is guarded once per source/page against resident credentials, including decoded JSON keys and values; this is a veto, not a general scrubber; restored hosts need credential re-binding; binary or undecodable bodies are withheld")
	r.say(lineIDs{}, "inspection", "the credential guard can check only secrets resident in the host, not revoked/released versions or secrets it never held; unrestricted same-user code can attach as owner")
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

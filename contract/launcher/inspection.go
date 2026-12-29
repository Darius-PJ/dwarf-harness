package launcher

import (
	"encoding/json"
	"slices"
	"strings"
	"uuid"
)

const (
	MaxInspectionRows  = 32
	MaxInspectionBytes = 128 << 10
)

// InspectTimeline selects source events in [From, Until).
// Nil bounds mean the whole history. Attribution comes from records, not a view.
type InspectTimeline struct {
	AgentID uuid.UUID `json:"agent_id,omitzero"`
	From    *int64    `json:"from,omitempty"`
	Until   *int64    `json:"until,omitempty"`
	View    string    `json:"view,omitempty"`
}

// InspectSpend filters admissions, not the times of their later settlements.
type InspectSpend struct {
	AgentID uuid.UUID `json:"agent_id,omitzero"`
	From    *int64    `json:"from,omitempty"`
	Until   *int64    `json:"until,omitempty"`
}
type InspectTasks struct {
	AgentID uuid.UUID `json:"agent_id"`
}
type InspectStorage struct{}

// InspectExport carries no destination: the authenticated view owns the file.
type InspectExport struct {
	Selector   ExportSelector       `json:"selector"`
	Bodies     []ExportBodySelector `json:"bodies,omitempty"`
	Diagnostic bool                 `json:"diagnostic"`
}
type ExportSelector struct {
	Kind    string    `json:"kind"`
	AgentID uuid.UUID `json:"agent_id,omitzero"`
	From    *int64    `json:"from,omitempty"`
	Until   *int64    `json:"until,omitempty"`
	ID      uuid.UUID `json:"id,omitzero"`
}
type ExportBodySelector struct {
	SourceSequence int64  `json:"source_sequence"`
	Artifact       string `json:"artifact"`
}
type InspectionExport struct {
	Ordinal int64  `json:"ordinal"`
	Data    []byte `json:"data"`
	Last    bool   `json:"last"`
}

type InspectionStorage struct {
	Item          int64  `json:"item"`
	Category      string `json:"category"`
	State         string `json:"state"`
	LogicalBytes  string `json:"logical_bytes"`
	Complete      bool   `json:"complete"`
	Match         string `json:"match"`
	Path          string `json:"path,omitempty"`
	Advice        string `json:"advice,omitempty"`
	NativeState   string `json:"native_state"`
	ProfileState  string `json:"profile_state"`
	RecordedState string `json:"recorded_state,omitempty"`
	FallbackCause string `json:"fallback_cause,omitempty"`
	FallbackCount int64  `json:"fallback_count,omitempty"`
}

type InspectionTask struct {
	TaskID       uuid.UUID `json:"task_id"`
	Version      int64     `json:"version"`
	AssignmentID uuid.UUID `json:"assignment_id"`
	Generation   int64     `json:"generation"`
	Readiness    string    `json:"readiness"`
}
type InspectionTaskCounts struct {
	WaitingReady   int `json:"waiting_ready"`
	WaitingBlocked int `json:"waiting_blocked"`
	Active         int `json:"active"`
}

type InspectionSpend struct {
	Purpose        string `json:"purpose,omitempty"`
	Kind           string `json:"kind"`
	Provider       string `json:"provider,omitempty"`
	Day            string `json:"day,omitempty"`
	AdmissionUTCNS int64  `json:"admission_utc_ns,omitempty"`
	SettledMicros  string `json:"settled_micros"`
	HeldMicros     string `json:"held_micros"`
	Attempts       int64  `json:"attempts"`
}

type InspectOutput struct {
	Sequence int64  `json:"sequence"`
	Artifact string `json:"artifact"`
	Offset   int64  `json:"offset,omitempty"`
}

type InspectCause struct {
	Kind string    `json:"kind"`
	ID   uuid.UUID `json:"id"`
}

type InspectionCause struct {
	Class             string    `json:"class"`
	Code              string    `json:"code"`
	Evidence          string    `json:"evidence"`
	ScopeKind         string    `json:"scope_kind,omitempty"`
	ScopeID           uuid.UUID `json:"scope_id,omitzero"`
	RouteID           uuid.UUID `json:"route_id,omitzero"`
	CredentialScopeID uuid.UUID `json:"credential_scope_id,omitzero"`
	Operation         string    `json:"operation,omitempty"`
	LiveInHost        bool      `json:"live_in_host,omitempty"`
}

type InspectQuery struct {
	QueryID uuid.UUID `json:"query_id"`
}

// An absent Enabled asks for status; it never changes the connection's mode.
type InspectDiagnostic struct {
	Enabled *bool `json:"enabled,omitempty"`
}
type DiagnosticStatus struct {
	Enabled bool `json:"enabled"`
}

type InspectionPage struct {
	QueryID         uuid.UUID             `json:"query_id"`
	ThroughSequence int64                 `json:"through_sequence"`
	Mode            string                `json:"mode"`
	Rows            []TimelineRow         `json:"rows"`
	Next            bool                  `json:"next"`
	ScanPending     bool                  `json:"scan_pending"`
	Kind            string                `json:"kind,omitempty"`
	View            string                `json:"view,omitempty"`
	Counted         int64                 `json:"counted,omitempty"`
	TaskCounts      *InspectionTaskCounts `json:"task_counts,omitempty"`
	ObservedUTCNS   int64                 `json:"observed_utc_ns,omitempty"`
	Export          *InspectionExport     `json:"export,omitempty"`
}

// TimelineRow is an allow-listed projection, never a ledger payload. Detail
// subrows retain Sequence and advance Subrow; no list grows with the history.
type TimelineRow struct {
	Sequence        int64              `json:"sequence"`
	Subrow          int64              `json:"subrow"`
	EventTimeNS     int64              `json:"event_time_ns"`
	Kind            string             `json:"kind"`
	AgentID         uuid.UUID          `json:"agent_id,omitzero"`
	SessionID       uuid.UUID          `json:"session_id,omitzero"`
	ContextID       uuid.UUID          `json:"context_id,omitzero"`
	TurnID          uuid.UUID          `json:"turn_id,omitzero"`
	OperationID     uuid.UUID          `json:"operation_id,omitzero"`
	Operation       string             `json:"operation,omitempty"`
	WorkID          uuid.UUID          `json:"work_id,omitzero"`
	ScratchID       uuid.UUID          `json:"scratch_id,omitzero"`
	ObservationID   uuid.UUID          `json:"observation_id,omitzero"`
	MergeBackID     uuid.UUID          `json:"merge_back_id,omitzero"`
	AuthorContextID uuid.UUID          `json:"author_context_id,omitzero"`
	Slot            string             `json:"slot,omitempty"`
	Revision        int64              `json:"revision,omitempty"`
	SHA256          Digest             `json:"sha256,omitempty"`
	WorkspaceID     uuid.UUID          `json:"workspace_id,omitzero"`
	RequestID       uuid.UUID          `json:"request_id,omitzero"`
	ValidationID    uuid.UUID          `json:"validation_id,omitzero"`
	GenerationID    uuid.UUID          `json:"generation_id,omitzero"`
	AttemptID       uuid.UUID          `json:"attempt_id,omitzero"`
	SourceSequence  int64              `json:"source_sequence,omitempty"`
	ToolID          uuid.UUID          `json:"tool_id,omitzero"`
	Status          string             `json:"status,omitempty"`
	Reason          string             `json:"reason,omitempty"`
	Purpose         string             `json:"purpose,omitempty"`
	Visibility      string             `json:"visibility,omitempty"`
	Join            string             `json:"join,omitempty"`
	CheckName       string             `json:"check_name,omitempty"`
	Execution       *CheckExecution    `json:"execution,omitempty"`
	TestName        string             `json:"test_name,omitempty"`
	ChangedCount    int64              `json:"changed_count,omitempty"`
	ChangedPath     string             `json:"changed_path,omitempty"`
	WorkspacePath   string             `json:"workspace_path,omitempty"`
	Withheld        string             `json:"withheld,omitempty"`
	Output          *InspectionOutput  `json:"output,omitempty"`
	Text            string             `json:"text,omitempty"`
	TailBytes       int64              `json:"tail_bytes,omitempty"`
	Cause           *InspectionCause   `json:"cause,omitempty"`
	Folder          *FolderNotice      `json:"folder,omitempty"`
	Web             *WebNotice         `json:"web,omitempty"`
	Searched        *WebSearched       `json:"searched,omitempty"`
	Command         *CommandNotice     `json:"command,omitempty"`
	Online          *OnlineNotice      `json:"online,omitempty"`
	Spend           *InspectionSpend   `json:"spend,omitempty"`
	Task            *InspectionTask    `json:"task,omitempty"`
	Storage         *InspectionStorage `json:"storage,omitempty"`
	Facts           *TimelineFacts     `json:"facts,omitempty"`
}

// Timeline availability describes a recorded reference, not an unverified
// filesystem claim. Output reads verify the body and report a distinct state.
type InspectionOutput struct {
	SourceSequence int64  `json:"source_sequence"`
	Artifact       string `json:"artifact"`
	Bytes          int64  `json:"bytes"`
	SHA256         Digest `json:"sha256,omitempty"`
	Availability   string `json:"availability"`
}

func validateInspection(value any) error {
	switch p := value.(type) {
	case InspectExport:
		seen := make(map[ExportBodySelector]bool)
		for _, body := range p.Bodies {
			if body.SourceSequence < 1 || !slices.Contains([]string{"events", "stderr", "stdout"}, body.Artifact) || seen[body] {
				return ErrProtocol
			}
			seen[body] = true
		}
	case ExportSelector:
		switch p.Kind {
		case "agent":
			if p.AgentID == (uuid.UUID{}) || p.ID != (uuid.UUID{}) || p.From != nil && p.Until != nil && *p.From >= *p.Until {
				return ErrProtocol
			}
		case "turn", "task", "landing":
			if p.ID == (uuid.UUID{}) || p.AgentID != (uuid.UUID{}) || p.From != nil || p.Until != nil {
				return ErrProtocol
			}
		default:
			return ErrProtocol
		}
	case InspectionExport:
		if p.Ordinal < 0 || len(p.Data) == 0 || len(p.Data) > 32<<10 {
			return ErrProtocol
		}
	case InspectTimeline:
		if !slices.Contains([]string{"", "plain", "details"}, p.View) || p.From != nil && p.Until != nil && *p.From >= *p.Until {
			return ErrProtocol
		}
	case InspectSpend:
		if p.From != nil && p.Until != nil && *p.From >= *p.Until {
			return ErrProtocol
		}
	case InspectTasks:
		if p.AgentID == (uuid.UUID{}) {
			return ErrProtocol
		}
	case InspectionTask:
		if p.TaskID == (uuid.UUID{}) || p.AssignmentID == (uuid.UUID{}) || p.Version < 1 || p.Generation < 1 || !slices.Contains([]string{"ready", "ready_queued", "waiting_blocked", "active"}, p.Readiness) {
			return ErrProtocol
		}
	case InspectionTaskCounts:
		if p.WaitingReady < 0 || p.WaitingBlocked < 0 || p.Active < 0 {
			return ErrProtocol
		}
	case InspectionSpend:
		if !slices.Contains([]string{"group", "hold", "unresolved", "total"}, p.Kind) || p.Attempts < 0 || p.AdmissionUTCNS < 0 ||
			p.Purpose != "" && (p.Purpose != "search" || p.Kind == "total" || p.Provider != "openai") {
			return ErrProtocol
		}
		for _, amount := range []string{p.SettledMicros, p.HeldMicros} {
			if amount == "" || len(amount) > 32 {
				return ErrProtocol
			}
			for _, c := range amount {
				if c < '0' || c > '9' {
					return ErrProtocol
				}
			}
		}
	case InspectionStorage:
		if p.Item < 1 || !slices.Contains([]string{"seed_root", "runs_root", "seed", "converter", "run", "profile"}, p.Category) || !slices.Contains([]string{"available", "missing", "unknown", "live", "truncated"}, p.State) || !slices.Contains([]string{"current", "not_current", "unknown", "not_applicable"}, p.Match) || !slices.Contains([]string{"closed", "unconfirmed", "unknown", "not_applicable"}, p.NativeState) || !slices.Contains([]string{"present", "not_created", "unknown", "not_applicable"}, p.ProfileState) || !slices.Contains([]string{"", "seed_delete_safe", "converter_stop_host", "retain_run"}, p.Advice) || !slices.Contains([]string{"", "seed_copy_failed", "seed_invalid", "seed_unavailable"}, p.FallbackCause) || p.FallbackCount < 0 || len(p.Path) > 32768 {
			return ErrProtocol
		}
		if p.RecordedState != "" && !refusalToken(p.RecordedState) {
			return ErrProtocol
		}
		if p.LogicalBytes == "" || len(p.LogicalBytes) > 32 {
			return ErrProtocol
		}
		for _, c := range p.LogicalBytes {
			if c < '0' || c > '9' {
				return ErrProtocol
			}
		}
	case InspectOutput:
		if p.Sequence <= 0 || p.Offset < 0 || (p.Artifact == "command" || p.Artifact == "service") && p.Offset != 0 ||
			!slices.Contains([]string{"diagnostic", "events", "stderr", "stdout", "argument", "result", "final", "command", "service"}, p.Artifact) {
			return ErrProtocol
		}
	case InspectCause:
		if p.ID == (uuid.UUID{}) || !slices.Contains([]string{"turn", "tool", "paid", "landing", "command"}, p.Kind) {
			return ErrProtocol
		}
	case InspectionCause:
		if !refusalToken(p.Class) || !refusalToken(p.Code) || !slices.Contains([]string{"recorded", "live", "not_recorded"}, p.Evidence) || p.ScopeKind != "" && !refusalToken(p.ScopeKind) || len(p.Operation) > 128 {
			return ErrProtocol
		}
	case InspectionPage:
		if p.View != "" && (p.Kind != "timeline" || p.View != "plain" && p.View != "details" || p.TaskCounts != nil || p.ObservedUTCNS != 0) ||
			p.Counted < 0 || p.Counted != 0 && (p.View != "plain" || p.ScanPending) {
			return ErrProtocol
		}
		if p.ObservedUTCNS < 0 || !slices.Contains([]string{"", "timeline", "output", "cause", "spend", "tasks", "storage", "export"}, p.Kind) {
			return ErrProtocol
		}
		if p.QueryID == (uuid.UUID{}) || p.ThroughSequence < 0 || !slices.Contains([]string{"ordinary", "diagnostic"}, p.Mode) || p.Rows == nil || len(p.Rows) > MaxInspectionRows || p.ScanPending && (!p.Next || len(p.Rows) != 0) {
			return ErrProtocol
		}
		if p.Export != nil && (p.Kind != "export" || len(p.Rows) != 0 || p.ScanPending || p.Export.Last == p.Next) || p.Kind == "export" && !p.ScanPending && p.Export == nil {
			return ErrProtocol
		}
		for _, row := range p.Rows {
			if p.View != "plain" && row.Facts != nil || p.View != "" && !validRecentRow(row, p.View) {
				return ErrProtocol
			}
			ownerOutput := row.Output != nil && (row.Output.Artifact == "command" || row.Output.Artifact == "service")
			if ownerOutput && (p.Kind != "output" || row.Kind != "output" || row.Output.SourceSequence != row.Sequence ||
				row.Output.Artifact == "service" && row.Text != "" && (row.Online == nil || row.Online.Outcome != "returned") ||
				row.Text != "" && (row.Output.Availability != "available" || row.Visibility == "sealed" || row.Withheld != "")) {
				return ErrProtocol
			}
			if row.Sequence > p.ThroughSequence || p.Mode == "ordinary" && (row.ChangedPath != "" || row.WorkspacePath != "" || row.Text != "" && !ownerOutput || row.Storage != nil && row.Storage.Path != "") {
				return ErrProtocol
			}
		}
		raw, err := json.Marshal(p)
		if err != nil || len(raw) > MaxInspectionBytes {
			return ErrTooLarge
		}
	case TimelineRow:
		if p.Execution != nil && (p.Visibility == "sealed" || p.Withheld != "" || p.Join != "" || p.Execution.DiagnosticSequence > p.Sequence) {
			return ErrProtocol
		}
		if p.Online != nil && (p.Online.ToolID != p.ToolID || p.Operation != "service."+p.Online.Kind ||
			p.Command != nil || p.Web != nil || p.Searched != nil || p.Folder != nil || p.Withheld != "" || p.Visibility == "sealed") {
			return ErrProtocol
		}
		if p.Web != nil && (strings.HasPrefix(p.Web.Cause.Code, "search_") != (p.Operation == "web.search") ||
			p.Operation == "web.search" && p.Status != p.Web.Outcome) {
			return ErrProtocol
		}
		if p.Folder != nil && (p.Folder.ToolID != p.ToolID || p.Folder.FolderPath != "") ||
			p.Web != nil && (p.Web.ToolID != p.ToolID || p.Folder != nil || p.Withheld != "" || p.Visibility == "sealed") ||
			p.Searched != nil && (p.Searched.ToolID != p.ToolID || p.Operation != "web.search" || p.Status != "ok" ||
				p.Folder != nil || p.Web != nil || p.Command != nil || p.Withheld != "" || p.Visibility == "sealed") ||
			p.Command != nil && (p.Command.ToolID != p.ToolID || p.Folder != nil || p.Web != nil || p.Withheld != "" || p.Visibility == "sealed") {
			return ErrProtocol
		}
		if (p.Kind == "spend") != (p.Spend != nil) || (p.Kind == "task") != (p.Task != nil) || (p.Kind == "storage") != (p.Storage != nil) {
			return ErrProtocol
		}
		if p.Sequence < 0 || p.Sequence == 0 && p.Kind != "cause" && p.Kind != "spend" && p.Kind != "storage" || p.Subrow < 0 || p.ChangedCount < 0 || p.SourceSequence < 0 || p.Revision < 0 || p.Kind == "" || len(p.Text) > 16<<10 || p.TailBytes < 0 {
			return ErrProtocol
		}
		if p.Reason != "" && !refusalToken(p.Reason) && !((p.Task != nil || p.Kind == "runtime.task_list_changed" || p.Kind == "runtime.task_changed") && slices.Contains([]string{"task.start_denied", "turn.start_denied"}, p.Reason)) {
			return ErrProtocol
		}
		for _, token := range []string{p.Status, p.Purpose, p.Visibility, p.Join, p.Withheld} {
			if token != "" && !refusalToken(token) {
				return ErrProtocol
			}
		}
	case InspectionOutput:
		if p.SourceSequence <= 0 || p.Bytes < 0 || !slices.Contains([]string{"diagnostic", "events", "stderr", "stdout", "argument", "result", "final", "command", "service"}, p.Artifact) || !slices.Contains([]string{"recorded", "not_recorded", "sealed", "available", "artifact_missing", "artifact_corrupt", "artifact_unavailable", "content_withheld", "credential_guard_unavailable", "unsupported_body", "withheld_local_content"}, p.Availability) {
			return ErrProtocol
		}
	}
	return nil
}

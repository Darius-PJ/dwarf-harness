package launcher

import (
	"encoding/json"
	"slices"
	"uuid"
)

const (
	MaxInspectionRows  = 32
	MaxInspectionBytes = 128 << 10
)

// InspectTimeline selects source events, in ledger order, in [From, Until).
// Nil bounds mean the whole history. Attribution comes from records, not a view.
type InspectTimeline struct {
	AgentID uuid.UUID `json:"agent_id,omitzero"`
	From    *int64    `json:"from,omitempty"`
	Until   *int64    `json:"until,omitempty"`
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
	QueryID         uuid.UUID     `json:"query_id"`
	ThroughSequence int64         `json:"through_sequence"`
	Mode            string        `json:"mode"`
	Rows            []TimelineRow `json:"rows"`
	Next            bool          `json:"next"`
	ScanPending     bool          `json:"scan_pending"`
}

// TimelineRow is an allow-listed projection, never a ledger payload. Detail
// subrows retain Sequence and advance Subrow; no list grows with the history.
type TimelineRow struct {
	Sequence        int64             `json:"sequence"`
	Subrow          int64             `json:"subrow"`
	EventTimeNS     int64             `json:"event_time_ns"`
	Kind            string            `json:"kind"`
	AgentID         uuid.UUID         `json:"agent_id,omitzero"`
	SessionID       uuid.UUID         `json:"session_id,omitzero"`
	ContextID       uuid.UUID         `json:"context_id,omitzero"`
	TurnID          uuid.UUID         `json:"turn_id,omitzero"`
	OperationID     uuid.UUID         `json:"operation_id,omitzero"`
	Operation       string            `json:"operation,omitempty"`
	WorkID          uuid.UUID         `json:"work_id,omitzero"`
	ScratchID       uuid.UUID         `json:"scratch_id,omitzero"`
	ObservationID   uuid.UUID         `json:"observation_id,omitzero"`
	MergeBackID     uuid.UUID         `json:"merge_back_id,omitzero"`
	AuthorContextID uuid.UUID         `json:"author_context_id,omitzero"`
	Slot            string            `json:"slot,omitempty"`
	Revision        int64             `json:"revision,omitempty"`
	SHA256          Digest            `json:"sha256,omitempty"`
	WorkspaceID     uuid.UUID         `json:"workspace_id,omitzero"`
	RequestID       uuid.UUID         `json:"request_id,omitzero"`
	ValidationID    uuid.UUID         `json:"validation_id,omitzero"`
	GenerationID    uuid.UUID         `json:"generation_id,omitzero"`
	AttemptID       uuid.UUID         `json:"attempt_id,omitzero"`
	SourceSequence  int64             `json:"source_sequence,omitempty"`
	ToolID          uuid.UUID         `json:"tool_id,omitzero"`
	Status          string            `json:"status,omitempty"`
	Reason          string            `json:"reason,omitempty"`
	Purpose         string            `json:"purpose,omitempty"`
	Visibility      string            `json:"visibility,omitempty"`
	Join            string            `json:"join,omitempty"`
	CheckName       string            `json:"check_name,omitempty"`
	TestName        string            `json:"test_name,omitempty"`
	ChangedCount    int64             `json:"changed_count,omitempty"`
	ChangedPath     string            `json:"changed_path,omitempty"`
	WorkspacePath   string            `json:"workspace_path,omitempty"`
	Withheld        string            `json:"withheld,omitempty"`
	Output          *InspectionOutput `json:"output,omitempty"`
}

// Availability describes recorded references, not an unverified filesystem
// claim. S1 never opens a body or a context object to draw a timeline row.
type InspectionOutput struct {
	SourceSequence int64  `json:"source_sequence"`
	Artifact       string `json:"artifact"`
	Bytes          int64  `json:"bytes"`
	SHA256         Digest `json:"sha256,omitempty"`
	Availability   string `json:"availability"`
}

func validateInspection(value any) error {
	switch p := value.(type) {
	case InspectionPage:
		if p.QueryID == (uuid.UUID{}) || p.ThroughSequence < 0 || !slices.Contains([]string{"ordinary", "diagnostic"}, p.Mode) || p.Rows == nil || len(p.Rows) > MaxInspectionRows || p.ScanPending && (!p.Next || len(p.Rows) != 0) {
			return ErrProtocol
		}
		for _, row := range p.Rows {
			if row.Sequence > p.ThroughSequence || p.Mode == "ordinary" && (row.ChangedPath != "" || row.WorkspacePath != "") {
				return ErrProtocol
			}
		}
		raw, err := json.Marshal(p)
		if err != nil || len(raw) > MaxInspectionBytes {
			return ErrTooLarge
		}
	case TimelineRow:
		if p.Sequence <= 0 || p.Subrow < 0 || p.ChangedCount < 0 || p.SourceSequence < 0 || p.Revision < 0 || p.Kind == "" {
			return ErrProtocol
		}
		for _, token := range []string{p.Status, p.Reason, p.Purpose, p.Visibility, p.Join, p.Withheld} {
			if token != "" && !refusalToken(token) {
				return ErrProtocol
			}
		}
	case InspectionOutput:
		if p.SourceSequence <= 0 || p.Bytes < 0 || !slices.Contains([]string{"events", "stderr", "stdout", "argument", "result", "final"}, p.Artifact) || !slices.Contains([]string{"recorded", "not_recorded", "sealed"}, p.Availability) {
			return ErrProtocol
		}
	}
	return nil
}

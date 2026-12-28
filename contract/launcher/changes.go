package launcher

import "uuid"

// A selector is owner input. Only Core can supply the recorded identity.
type FolderSelector struct {
	Path string `json:"path"`
}

type ToolsFolder struct {
	FolderID uuid.UUID `json:"folder_id"`
	Name     string    `json:"name"`
	Platform string    `json:"platform"`
	Path     string    `json:"path"`
	Volume   string    `json:"volume"`
	File     string    `json:"file"`
}

type FolderChanges struct {
	CommandSequence int64         `json:"command_sequence,omitempty"`
	Agent           string        `json:"agent,omitempty"`
	BeforeSequence  int64         `json:"before_sequence,omitempty"`
	ThroughSeq      *int64        `json:"through_seq,omitempty"`
	Limit           int           `json:"limit,omitempty"`
	Attempt         *ToolsAttempt `json:"attempt,omitempty"`
}

type FolderChange struct {
	Applied        int       `json:"applied,omitempty"`
	NotReturned    int       `json:"not_returned,omitempty"`
	Unknown        int       `json:"unknown,omitempty"`
	Sequence       int64     `json:"sequence"`
	RestoreOf      int64     `json:"restore_of,omitempty"`
	Agent          string    `json:"agent"`
	Folder         string    `json:"folder"`
	FolderPath     string    `json:"folder_path"`
	FolderID       uuid.UUID `json:"folder_id"`
	Operation      string    `json:"operation"`
	Path           string    `json:"path"`
	NewPath        string    `json:"new_path,omitempty"`
	Created        bool      `json:"created,omitempty"`
	Deleted        bool      `json:"deleted,omitempty"`
	Outcome        string    `json:"outcome"`
	Reason         string    `json:"reason,omitempty"`
	EarlierContent bool      `json:"earlier_content,omitempty"`
	Kept           bool      `json:"kept,omitempty"`
}

type FolderChangesResult struct {
	Rows            []FolderChange `json:"rows"`
	ThroughSeq      int64          `json:"through_seq"`
	NextBefore      int64          `json:"next_before,omitempty"`
	KeptBytes       int64          `json:"kept_bytes"`
	LimitBytes      int64          `json:"limit_bytes"`
	AgentUnknown    bool           `json:"agent_unknown,omitempty"`
	CommandUnknown  bool           `json:"command_unknown,omitempty"`
	AttemptOutcome  string         `json:"attempt_outcome,omitempty"`
	AttemptSequence int64          `json:"attempt_sequence,omitempty"`
}

type FolderRestore struct {
	IntentSequence int64 `json:"intent_sequence"`
}

type FolderRestoreResult struct {
	Original         *FolderChange `json:"original,omitempty"`
	Sequence         int64         `json:"sequence,omitempty"`
	Outcome          string        `json:"outcome"`
	Reason           string        `json:"reason,omitempty"`
	Replayed         bool          `json:"replayed,omitempty"`
	FoldersMayRemain bool          `json:"folders_may_remain,omitempty"`
	Restored         int           `json:"restored,omitempty"`
	Unchanged        int           `json:"unchanged,omitempty"`
	NotRestored      int           `json:"not_restored,omitempty"`
}

type FolderForget struct{}

type FolderForgetResult struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

type FolderNotice struct {
	ToolID     uuid.UUID `json:"tool_id"`
	Operation  string    `json:"operation"`
	Outcome    string    `json:"outcome"`
	FolderID   uuid.UUID `json:"folder_id"`
	Folder     string    `json:"folder"`
	FolderPath string    `json:"folder_path,omitempty"`
	Path       string    `json:"path"`
	NewPath    string    `json:"new_path,omitempty"`
	Cause      string    `json:"cause,omitempty"`
	Change     int64     `json:"change,omitempty"`
	Native     string    `json:"native,omitempty"`
	Created    bool      `json:"created,omitempty"`
}

type FolderRecovery struct {
	Agent          string `json:"agent"`
	Folder         string `json:"folder"`
	Path           string `json:"path"`
	NewPath        string `json:"new_path,omitempty"`
	Change         int64  `json:"change"`
	RestoreOf      int64  `json:"restore_of,omitempty"`
	Outcome        string `json:"outcome"`
	Reason         string `json:"reason,omitempty"`
	Created        bool   `json:"created,omitempty"`
	Deleted        bool   `json:"deleted,omitempty"`
	EarlierContent bool   `json:"earlier_content,omitempty"`
	Kept           bool   `json:"kept,omitempty"`
}

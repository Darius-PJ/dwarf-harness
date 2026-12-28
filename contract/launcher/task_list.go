package launcher

import "uuid"

type TaskListSet struct {
	AgentID         uuid.UUID `json:"agent_id"`
	Action          string    `json:"action"`
	MaxTurns        int64     `json:"max_turns,omitempty"`
	DurationNS      int64     `json:"duration_ns,omitempty"`
	AllowanceMicros int64     `json:"allowance_micros,omitempty"`
	NoticeShown     bool      `json:"notice_shown,omitempty"`
}

type TaskListStatus struct {
	AgentID uuid.UUID `json:"agent_id"`
}

type TaskListNeed struct {
	TaskID    uuid.UUID `json:"task_id"`
	ContextID uuid.UUID `json:"context_id"`
	Cause     string    `json:"cause"`
}

type TaskListRow struct {
	TaskID     uuid.UUID `json:"task_id"`
	ContextID  uuid.UUID `json:"context_id"`
	State      string    `json:"state"`
	WaitReason string    `json:"wait_reason,omitempty"`
}

// Computed balances are decimal integers; charges and reservations may
// together exceed an int64. The fixed allowance is a positive int64.
type TaskListResult struct {
	Outcome          string         `json:"outcome"`
	RunID            uuid.UUID      `json:"run_id,omitzero"`
	State            string         `json:"state,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	Cause            string         `json:"cause,omitempty"`
	TurnID           uuid.UUID      `json:"turn_id,omitzero"`
	TaskID           uuid.UUID      `json:"task_id,omitzero"`
	TaskContextID    uuid.UUID      `json:"task_context_id,omitzero"`
	RelatedContextID uuid.UUID      `json:"related_context_id,omitzero"`
	MaxTurns         int64          `json:"max_turns,omitempty"`
	TurnsStarted     int64          `json:"turns_started,omitempty"`
	DeadlineUTCNS    int64          `json:"deadline_utc_ns,omitempty"`
	AllowanceMicros  int64          `json:"allowance_micros,omitempty"`
	RemainingMicros  string         `json:"remaining_micros,omitempty"`
	TurnRunning      bool           `json:"turn_running,omitempty"`
	RecoveryNeeded   bool           `json:"recovery_needed,omitempty"`
	Missing          []TaskListNeed `json:"missing,omitempty"`
	EffectSequence   int64          `json:"effect_sequence,omitempty"`
	Duplicate        bool           `json:"duplicate,omitempty"`
	HoldCleared      bool           `json:"hold_cleared,omitempty"`
	ColonyUpgraded   bool           `json:"colony_upgraded,omitempty"`
	CancelFailed     bool           `json:"cancel_failed,omitempty"`
	ThroughSeq       int64          `json:"through_seq,omitempty"`
	Armed            bool           `json:"armed,omitempty"`
	Holding          bool           `json:"holding,omitempty"`
	CurrentTaskID    uuid.UUID      `json:"current_task_id,omitzero"`
	CurrentContextID uuid.UUID      `json:"current_context_id,omitzero"`
	SettledMicros    string         `json:"settled_micros,omitempty"`
	HeldMicros       string         `json:"held_micros,omitempty"`
	Unfinished       int            `json:"unfinished,omitempty"`
	Tasks            []TaskListRow  `json:"tasks,omitempty"`
}

type TaskListNotice struct {
	Change           RecordPayload `json:"change"`
	TaskContextID    uuid.UUID     `json:"task_context_id,omitzero"`
	RelatedContextID uuid.UUID     `json:"related_context_id,omitzero"`
	RemainingMicros  string        `json:"remaining_micros,omitempty"`
}

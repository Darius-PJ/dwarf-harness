package agents

import (
	"math/big"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type taskListGroup struct {
	first   uint64
	command ledger.Command
	change  ledger.RuntimeTaskListChanged
	receipt ledger.RuntimeCommandReceiptV2
}

// Replay keeps only the current run's turn membership. A stopped run may
// resume, so only a new on discards it. No durable state arms a worker.
type taskListState struct {
	snapshot      ledger.RuntimeTaskListChanged
	lastTurn      ledger.TaskListTurnArguments
	turns         map[uuid.UUID]bool
	settled, held *big.Int
	unsupported   bool
}

func (run taskListState) remaining() *big.Int {
	left := big.NewInt(run.snapshot.Limits.AllowanceMicros)
	left.Sub(left, paidInteger(run.settled))
	return left.Sub(left, paidInteger(run.held))
}

// TaskListRequest is a trusted colony-owner command. Only on takes limits.
type TaskListRequest struct {
	CommandID, AgentID uuid.UUID
	Action             string
	Limits             ledger.TaskListOnArguments
	NoticeShown        bool
}

type TaskListResult struct {
	Receipt                             ledger.RuntimeCommandReceiptV2
	Change                              ledger.RuntimeTaskListChanged
	Duplicate, HoldCleared, TurnRunning bool
	ColonyUpgraded, RecoveryNeeded      bool
	RemainingMicros                     string
}

// TaskListView separates the last durable change from permission to run in
// this host. Money is exact decimal micros, including any overrun.
type TaskListView struct {
	AgentID                                     uuid.UUID
	Change                                      ledger.RuntimeTaskListChanged
	LastTurn                                    ledger.TaskListTurnArguments
	Armed, Holding, TurnRunning, RecoveryNeeded bool
	SettledMicros, HeldMicros, RemainingMicros  string
	ThroughSequence                             uint64
	TaskContextID, RelatedContextID             uuid.UUID
	CurrentTaskID, CurrentContextID             uuid.UUID
	Tasks                                       []TaskListRow
	Unfinished                                  int
}

type TaskListRow struct {
	TaskID, ContextID uuid.UUID
	State, WaitReason string
}

type TaskListNeed struct {
	ContextID, TaskID uuid.UUID
	Cause             string
}

type TaskListRefusal struct {
	Code, Reason                    string
	TaskBinding                     *ledger.TaskBinding
	RelatedTaskID                   uuid.UUID
	TaskContextID, RelatedContextID uuid.UUID
	RemainingMicros                 string
	AllowanceMicros                 int64
	Missing                         []TaskListNeed
}

func (e *TaskListRefusal) Error() string {
	return "agents: task list " + e.Code
}

func (e *TaskListRefusal) Unwrap() error {
	if e.Code == "invalid_limits" {
		return ErrInvalid
	}
	return ErrUnavailable
}

func taskListKnownReason(reason string) bool {
	switch reason {
	case "", "owner_off", "owner_stop", "list_done", "no_ready_task", "answer_needed", "decision_needed", "review_needed",
		"task_failed", "task_cancelled", "assignment_changed", "turn_failed", "turn_cancelled", "no_progress",
		"turn_limit", "time_limit", "money_limit", "prerequisite_missing", "start_refused", "dependency_unlanded", "dependency_stale":
		return true
	}
	return false
}

package agents

import (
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
	snapshot    ledger.RuntimeTaskListChanged
	lastTurn    ledger.TaskListTurnArguments
	turns       map[uuid.UUID]bool
	unsupported bool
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

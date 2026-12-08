package agents

import (
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// F4-152's read-only projection replays the frozen family (D192).
// It supplies neither a dispatch queue nor a runtime entrance.
type midTurnRun struct {
	origin          ledger.Origin
	turn            uuid.UUID
	request         ledger.ValidationMidTurnRequested
	sequence        uint64
	version         int64
	capture         *ledger.ValidationMidTurnCaptured
	captureSequence int64
	attempts        []midTurnAttempt
	finished        int
	stopped         bool
	ending          *ledger.ValidationMidTurnEnded
	endingReceipt   int64
}

type midTurnAttempt struct {
	start    *ledger.ValidationMidTurnCheckStarted
	finish   *ledger.ValidationMidTurnCheckFinished
	sequence int64
}

func (r *midTurnRun) clone() *midTurnRun {
	next := *r
	next.attempts = slices.Clone(r.attempts)
	return &next
}

type midTurnGroup struct {
	first   uint64
	command ledger.Command
	receipt ledger.ValidationMidTurnReceipt
	effect  any
}

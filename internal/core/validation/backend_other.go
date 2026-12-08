//go:build !windows

package validation

import (
	"context"
	"uuid"
)

func (*Runner) runMidTurn(context.Context, MidTurnAttempt, MidTurnNotices) (Result, error) {
	return Result{}, ErrUnsupported
}

func recoverMidTurn(context.Context, string, uuid.UUID) (MidTurnRecovery, error) {
	return MidTurnRecovery{}, ErrUnsupported
}

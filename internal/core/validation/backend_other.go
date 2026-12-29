//go:build !windows

package validation

import (
	"context"
	"uuid"
)

func (*Runner) executeCheck(context.Context, *checkWork, MidTurnNotices) error {
	return ErrUnsupported
}

func recoverMidTurn(context.Context, string, uuid.UUID) (MidTurnRecovery, error) {
	return MidTurnRecovery{}, ErrUnsupported
}

package terminal

import (
	"fmt"
	"io"
)

// WritePromotionRecovery prints only the recovered request's identity and
// lifecycle tokens. Check details require the original context's Session.
func WritePromotionRecovery(w io.Writer, id, state, reason string) error {
	cause, known := PromotionCauseFor(reason)
	if !known {
		if phase, ok := promotionPhaseCause(state); ok {
			cause = phase
		}
	}
	_, err := fmt.Fprintf(w, "[terminal] promotion recovery: request=%s state=%s reason=%s cause=%s; next: %s\n", id, state, reason, cause.Cause, cause.Next)
	return err
}

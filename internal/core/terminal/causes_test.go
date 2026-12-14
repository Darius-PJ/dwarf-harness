package terminal

import (
	"strings"
	"testing"
)

func TestPromotionCauseRows(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{
		"no_validator", "validation_disabled", "unsupported_platform", "invalid_capacity",
		"queue_full", "pair_limit", "capacity_reserved", "ledger_tail", "no_active_policy",
		"definition_unavailable", "environment_unavailable", "policy_unavailable",
		"required_check_failed", "validation_nonpassing", "evidence_unavailable",
		"validation_cancelled", "requirements_changed", "predecessor_not_current",
		"generation_not_current", "integration_unavailable", "dependency_failed", "interrupted",
		"closure_unconfirmed", "writer_unfenced", "finalization_pending", "proof_unavailable",
		"origin_unavailable", "promotion_recovery_pending", "process_recovery_pending",
		"request_in_flight", "runner_unavailable", "unsupported_adapter", "capacity_exceeded",
		"lock_changed", "build_failed", "input_missing", "source_permissions",
	} {
		cause, ok := PromotionCauseFor(reason)
		if !ok || cause.Cause == "" || cause.Next == "" {
			t.Fatalf("missing cause or owner action for %s", reason)
		}
		if next, ok := ValidationNext(reason); ok && cause.Next != next {
			t.Fatalf("lost the existing validation action for %s", reason)
		}
	}
	for _, phase := range []string{"recovery_pending", "requirements_refresh_required"} {
		cause, ok := promotionPhaseCause(phase)
		if !ok || cause.Next == "" {
			t.Fatalf("missing owner action for phase %s", phase)
		}
	}
}

func TestCatchUpCauses(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"cursor_gap", "snapshot_failed", "recovery_unavailable", "live_reset", "live_stream_lost", "disconnected", "outcome_unknown", "not_sent", "selection_unavailable"} {
		cause := HostCauseFor(code)
		var out strings.Builder
		if err := WriteHostCause(&out, code); err != nil {
			t.Fatal(err)
		}
		if cause == HostCauseFor("unavailable") || cause.Cause == "" || cause.Next == "" || !strings.Contains(out.String(), " "+code+":") {
			t.Fatalf("missing actionable cause for %s", code)
		}
	}
}

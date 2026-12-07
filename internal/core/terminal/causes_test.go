package terminal

import (
	"strings"
	"testing"
)

func TestCatchUpCauses(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"cursor_gap", "snapshot_failed", "recovery_unavailable", "live_reset"} {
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

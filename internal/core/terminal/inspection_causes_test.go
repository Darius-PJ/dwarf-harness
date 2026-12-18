package terminal

import (
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestInspectionChecksAdviceUsesHostLiveness(t *testing.T) {
	t.Parallel()
	live, retained := true, false
	for _, row := range []struct {
		name                string
		flag                *bool
		required, forbidden string
	}{
		{"live", &live, "reservation remains held", "delete the named directory"},
		{"replayed", &retained, "directory is retained", "reservation remains held"},
		{"older_host", nil, "does not establish host liveness", "restart the host for native recovery"},
	} {
		t.Run(row.name, func(t *testing.T) {
			text := renderChecksCause(lineIDs{}, session.ChecksCause{Code: "checks_native_quarantined", RunID: uuid.NewV7(), LiveInHost: row.flag}, "failed", "quarantined")
			if !strings.Contains(text, row.required) || strings.Contains(text, row.forbidden) {
				t.Fatalf("unsafe recovery advice: %s", text)
			}
		})
	}
	interrupted := renderChecksCause(lineIDs{}, session.ChecksCause{Code: "checks_failed", Reason: "interrupted", RunID: uuid.NewV7()}, "failed", "closed")
	refused := renderChecksCause(lineIDs{}, session.ChecksCause{Code: "checks_failed", Reason: "capacity"}, "denied", "")
	if strings.Contains(interrupted, "check did not pass") || !strings.Contains(interrupted, "previous host exit") {
		t.Fatal(interrupted)
	}
	if !strings.Contains(refused, "before admission; no runner started") {
		t.Fatal(refused)
	}
}
func TestInspectionPromotionAuthorityAndStartupAdvice(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"source_permissions", "eligibility_held"} {
		var out strings.Builder
		if err := WritePromotionRecovery(&out, "request", "failed", reason); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if !strings.Contains(text, "session has no authority") || !strings.Contains(text, "inspect its grants") || !strings.Contains(text, "reason="+reason) {
			t.Fatalf("generic promotion advice: %s", text)
		}
	}
}
func TestInspectionOutputEscapesControlsAndSelections(t *testing.T) {
	t.Parallel()
	text := renderTimelineRow(launcher.TimelineRow{Kind: "output", Text: "safe\x1b[31m\x00\u0085end", Output: &launcher.InspectionOutput{SourceSequence: 2, Artifact: "events", Availability: "available"}})
	if strings.ContainsAny(text, "\x1b\x00\u0085") || !strings.Contains(text, "safe") || !strings.Contains(text, "end") {
		t.Fatalf("unescaped output controls: %q", text)
	}
	for _, raw := range []string{`{"sequence":1,"sequence":2,"artifact":"events"}`, `{"sequence":1,"artifact":"argument"}`, `{"sequence":1,"artifact":"stdout","offset":-1}`} {
		if _, err := parseOutput(raw); err == nil {
			t.Fatalf("unsafe selector: %s", raw)
		}
	}
	if _, err := parseCause(`{"turn":"` + uuid.NewV7().String() + `","tool":"` + uuid.NewV7().String() + `"}`); err == nil {
		t.Fatal("ambiguous cause accepted")
	}
}

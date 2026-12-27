package terminal

import (
	"strings"
	"testing"
	"time"
	"uuid"
)

func TestInspectionSelectionAndRefusals(t *testing.T) {
	t.Parallel()
	agent := uuid.NewV7()
	selection, err := parseTimeline(`{"from":"2026-12-01","until":"2026-12-02T01:00:00+01:00"}`, agent)
	if err != nil || selection.AgentID != agent || selection.From == nil || selection.Until == nil || *selection.Until-*selection.From != int64(24*time.Hour) {
		t.Fatalf("selection=%+v error=%v", selection, err)
	}
	for _, raw := range []string{`{"from":"secret/path"}`, `{"from":"2026-12-01","from":"2026-12-02"}`, `{"from":"2026-12-02","until":"2026-12-01"}`, `{"diagnostic":true}`, `{"from":"2026-12-01T00:00:00"}`} {
		_, err := parseTimeline(raw, agent)
		if err == nil || strings.Contains(err.Error(), "secret/path") {
			t.Fatalf("invalid selection: %v", err)
		}
	}
	if _, err := DecodeCommand([]byte(`{"schema":1,"command_id":"` + uuid.NewV7().String() + `","context_id":"` + uuid.NewV7().String() + `","operation":"inspect.diagnostic","arguments":{"enabled":true}}`)); err == nil {
		t.Fatal("/send admitted owner inspection")
	}
}

package terminal

import (
	"errors"
	"strings"
	"testing"
)

func TestValidationCapacityRefusals(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name, path string
		edit       func(map[string]any)
	}{
		{"lane_bound", "validation_capacity.lanes", func(c map[string]any) { c["lanes"] = 5 }},
		{"aggregate_bound", "validation_capacity.per_job.memory_bytes", func(c map[string]any) { c["per_job"].(map[string]any)["memory_bytes"] = 3 }},
		{"closed_members", "validation_capacity", func(c map[string]any) { c["extra"] = refusedMarker }},
	} {
		t.Run(row.name, func(t *testing.T) {
			raw := settingsJSON(t, func(root, _, _, _, _ map[string]any) {
				c := map[string]any{"lanes": 1, "queued_jobs": 2, "jobs_per_pair": 1, "materialized_bytes": 2, "output_bytes": 2, "memory_bytes": 2, "processes": 2, "cpu_units": 2, "per_job": map[string]any{"materialized_bytes": 1, "output_bytes": 1, "memory_bytes": 1, "processes": 1, "cpu_units": 1}}
				row.edit(c)
				root["validation_capacity"] = c
			})
			_, err := DecodeSettings(raw)
			var refusal *RefusalError
			if !errors.As(err, &refusal) || refusal.Path != row.path || refusal.Allowed == "" || strings.Contains(err.Error(), refusedMarker) {
				t.Fatalf("unsafe or imprecise capacity refusal: %v", err)
			}
		})
	}
}

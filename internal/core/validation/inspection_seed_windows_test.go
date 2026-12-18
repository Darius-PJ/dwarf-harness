package validation

import (
	"context"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// ExerciseInspectionSeed is test-only: a regular file at the seed root reaches
// the production cold-fallback branch before any process can be started.
func ExerciseInspectionSeed(t *testing.T, root, run string, spec ledger.EnvironmentSpec) {
	t.Helper()
	result, err := (&Runner{seedRoot: root}).seedGoCache(context.Background(), run, "", 0, Attempt{Environment: spec})
	if err != nil || !result.closed || result.seeded {
		t.Fatalf("invalid seed did not take cold path: %+v %v", result, err)
	}
}

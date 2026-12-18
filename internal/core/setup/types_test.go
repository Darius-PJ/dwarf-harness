package setup

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestWorkspaceInspectionRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err          error
		code, action string
	}{
		{workspace.ErrCanonicalCheckedOut, "workspace_main_checked_out", "working branch"},
		{workspace.ErrNotGitRepository, "workspace_not_git_repository", "Git repository"},
		{workspace.ErrNoCanonical, "workspace_main_missing", "main"},
		{workspace.ErrOtherColony, "workspace_other_colony", "another colony"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			t.Parallel()
			err := classify(fmt.Errorf("private-path-sentinel: %w", tc.err), "workspace.register", Target{Kind: "workspace"})
			var failure *Failure
			if !errors.As(err, &failure) || failure.Code != tc.code || !strings.Contains(failure.FixCommand, tc.action) || strings.Contains(failure.FixCommand, "--colony-dir") || strings.Contains(failure.Error(), "private-path-sentinel") {
				t.Fatalf("wrong actionable refusal: %#v", failure)
			}
		})
	}
}

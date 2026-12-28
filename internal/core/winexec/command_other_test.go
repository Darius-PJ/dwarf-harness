//go:build !windows

package winexec

import (
	"context"
	"errors"
	"os"
	"testing"
	"uuid"
)

func TestCommandRefusedOffWindows(t *testing.T) {
	t.Parallel()
	root, id := t.TempDir(), uuid.NewV7()
	c, err := PrepareCommand(root, id, "cmd")
	if !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if r, err := c.Run(context.Background()); !errors.Is(err, ErrUnsupported) || r.State != NotAdmitted || r.RootPID != 0 {
		t.Fatalf("unexpected admission: %+v, %v", r, err)
	}
	if r, err := RecoverCommand(context.Background(), root, id); !errors.Is(err, ErrUnsupported) || r.ResourcesReusable {
		t.Fatalf("unexpected recovery: %+v, %v", r, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("refusal left storage: %v, %v", entries, err)
	}
}

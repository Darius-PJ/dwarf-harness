//go:build !windows

package durable

import (
	"errors"
	"testing"
)

func TestFolderRefusedOffWindows(t *testing.T) {
	t.Parallel()
	var refusal *FolderError
	_, err := InspectFolder(t.TempDir(), FolderProtection{})
	if !errors.As(err, &refusal) || refusal.Cause != "folder_not_allowed" || !refusal.Unsupported {
		t.Fatalf("give without NTFS: %v", err)
	}
}

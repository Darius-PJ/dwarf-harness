package winexec

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"golang.org/x/sys/windows"
)

func TestInspectRetainedPassive(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, profile := filepath.Join(base, "native"), filepath.Join(base, "profile")
	rootID, runID := uuid.NewV7(), uuid.NewV7()
	dir := filepath.Join(root, "runs", runID.String())
	for _, p := range []string{dir, profile} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := ownerSID()
	if err != nil {
		t.Fatal(err)
	}
	f, info, err := inspectOpen(profile, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	fence := runFence{Format: 1, RootID: rootID.String(), RunID: runID.String(), ProfileName: "dwarf-harness-" + runID.String(), ProfileCreated: true, ProfilePath: profile, ProfileVolume: fmt.Sprintf("%08x", info.VolumeSerialNumber), ProfileFileID: fmt.Sprintf("%08x%08x", info.FileIndexHigh, info.FileIndexLow), State: "unconfirmed"}
	write := func(path string, value any) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	markerPath, fencePath := filepath.Join(root, "executor.json"), filepath.Join(dir, "fence.json")
	marker := write(markerPath, rootMarker{Format: 1, RootID: rootID.String(), Owner: owner})
	saved := write(fencePath, fence)
	// A real writer/delete-capable owner's open handle must remain compatible.
	p, err := windows.UTF16PtrFromString(fencePath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if h != 0 {
			if err := windows.CloseHandle(h); err != nil {
				t.Error(err)
			}
		}
	})
	got, err := InspectRetained(root, rootID, runID)
	if err != nil || got.State != "unconfirmed" || got.ProfileState != "present" || got.ProfilePath != profile {
		t.Fatalf("passive read: %+v %v", got, err)
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	h = 0
	for path, want := range map[string][]byte{markerPath: marker, fencePath: saved} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != string(want) {
			t.Fatalf("inspection modified marker: %v", err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "lock")); !os.IsNotExist(err) {
		t.Fatal("inspection created an executor lock")
	}
	fence.ProfileFileID = "0000000000000000"
	write(fencePath, fence)
	got, err = InspectRetained(root, rootID, runID)
	if err == nil || got.State != "unknown" || got.ProfilePath != "" {
		t.Fatalf("unverified profile became walkable: %+v %v", got, err)
	}
	write(markerPath, rootMarker{Format: 1, RootID: uuid.NewV7().String(), Owner: owner})
	got, err = InspectRetained(root, rootID, runID)
	if err == nil || got.State != "unknown" {
		t.Fatalf("replaced root identity accepted: %+v %v", got, err)
	}
}

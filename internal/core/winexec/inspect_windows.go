package winexec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"uuid"

	"golang.org/x/sys/windows"
)

// Retained is a passive marker observation, never a resource-release proof.
type Retained struct{ State, ProfileState, ProfilePath string }

// inspectOpen opens no recovery lock, changes no ACL, and permits the owner to
// replace or delete the file while inspection has it open.
func inspectOpen(path string, directory bool) (*os.File, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	parent := filepath.Dir(path)
	if directory {
		parent = path
	}
	if err := checkLocalRoot(parent); err != nil {
		return nil, info, err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, info, err
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, info, err
	}
	f := os.NewFile(uintptr(h), path)
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, info, errors.Join(err, f.Close())
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || !directory && info.NumberOfLinks != 1 {
		return nil, info, errors.Join(ErrInvalidRoot, f.Close())
	}
	name := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(h, &name[0], uint32(len(name)), 0)
	if err != nil || n >= uint32(len(name)) {
		return nil, info, errors.Join(ErrInvalidRoot, err, f.Close())
	}
	final := strings.TrimPrefix(windows.UTF16ToString(name[:n]), `\\?\`)
	if !strings.EqualFold(filepath.Clean(final), filepath.Clean(path)) {
		return nil, info, errors.Join(ErrInvalidRoot, f.Close())
	}
	return f, info, nil
}

func inspectMarker(path string) ([]byte, windows.ByHandleFileInformation, error) {
	f, info, err := inspectOpen(path, false)
	if err != nil {
		return nil, info, err
	}
	if info.FileSizeHigh != 0 || info.FileSizeLow > markerLimit {
		return nil, info, errors.Join(ErrQuarantined, f.Close())
	}
	data, err := io.ReadAll(io.LimitReader(f, markerLimit+1))
	err = errors.Join(err, f.Close())
	if err != nil || len(data) > markerLimit {
		return nil, info, errors.Join(ErrQuarantined, err)
	}
	return data, info, nil
}
func sameInspectionFile(a, b windows.ByHandleFileInformation) bool {
	return a.VolumeSerialNumber == b.VolumeSerialNumber && a.FileIndexHigh == b.FileIndexHigh && a.FileIndexLow == b.FileIndexLow && a.LastWriteTime == b.LastWriteTime && a.FileSizeHigh == b.FileSizeHigh && a.FileSizeLow == b.FileSizeLow
}

// InspectRetained verifies the recorded identities without opening an executor,
// recovering a run, deriving/creating an AppContainer, or deleting anything.
func InspectRetained(root string, rootID, runID uuid.UUID) (Retained, error) {
	unknown := Retained{State: "unknown", ProfileState: "unknown"}
	if !canonicalID(rootID.String()) || !canonicalID(runID.String()) {
		return unknown, ErrInvalidRoot
	}
	owner, err := ownerSID()
	if err != nil {
		return unknown, err
	}
	markerPath := filepath.Join(root, "executor.json")
	marker, markerInfo, err := inspectMarker(markerPath)
	if err != nil {
		return unknown, err
	}
	identity, err := decodeRoot(marker, owner)
	if err != nil || identity.RootID != rootID.String() {
		return unknown, ErrInvalidRoot
	}
	path := fencePath(root, runID.String())
	data, fenceInfo, err := inspectMarker(path)
	if err != nil {
		return unknown, err
	}
	fence, err := decodeFence(data, rootID.String(), runID.String())
	if err != nil {
		return unknown, err
	}
	result := Retained{State: fence.State, ProfileState: "not_created"}
	if fence.ProfileCreated {
		f, info, err := inspectOpen(fence.ProfilePath, true)
		if err != nil {
			return unknown, err
		}
		err = f.Close()
		if err != nil || fmt.Sprintf("%08x", info.VolumeSerialNumber) != fence.ProfileVolume || fmt.Sprintf("%08x%08x", info.FileIndexHigh, info.FileIndexLow) != fence.ProfileFileID {
			return unknown, errors.Join(ErrQuarantined, err)
		}
		result.ProfileState, result.ProfilePath = "present", fence.ProfilePath
	}
	// Re-open by name: in-place mutation or atomic replacement is not evidence
	// for the identities just read. Every native handle is closed before return.
	again, info, err := inspectMarker(path)
	if err != nil || !sameInspectionFile(fenceInfo, info) || !bytes.Equal(data, again) {
		return unknown, errors.Join(ErrQuarantined, err)
	}
	again, info, err = inspectMarker(markerPath)
	if err != nil || !sameInspectionFile(markerInfo, info) || !bytes.Equal(marker, again) {
		return unknown, errors.Join(ErrQuarantined, err)
	}
	return result, nil
}

// ReadInspectionDirectory returns at most limit names and closes the fully
// shared directory handle before the caller can descend into any child.
// It signals a complete listing with io.EOF. An exact-limit result remains
// incomplete because the directory may contain more entries.
func ReadInspectionDirectory(path string, limit int) ([]os.DirEntry, error) {
	if limit <= 0 {
		return nil, ErrInvalid
	}
	f, before, err := inspectOpen(path, true)
	if err != nil {
		return nil, err
	}
	entries, err := f.ReadDir(limit)
	if err == nil && len(entries) < limit {
		err = io.EOF
	}
	if closeErr := f.Close(); closeErr != nil {
		return nil, closeErr
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	check, after, e := inspectOpen(path, true)
	if e != nil {
		return nil, e
	}
	closeErr := check.Close()
	// A directory's contents may change without changing its identity. It is a
	// live lower-bound inventory, not a durable snapshot of directory contents.
	if before.VolumeSerialNumber != after.VolumeSerialNumber || before.FileIndexHigh != after.FileIndexHigh || before.FileIndexLow != after.FileIndexLow {
		return nil, errors.Join(ErrInvalidRoot, closeErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return entries, err
}

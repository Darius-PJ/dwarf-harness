//go:build !windows

package winexec

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"uuid"
)

type Retained struct{ State, ProfileState, ProfilePath string }

func InspectRetained(string, uuid.UUID, uuid.UUID) (Retained, error) {
	return Retained{State: "unknown", ProfileState: "unknown"}, ErrUnsupported
}

// ReadInspectionDirectory returns at most limit names and closes the directory
// before the caller can descend. It signals a complete listing with io.EOF;
// an exact-limit result remains incomplete because more entries may exist.
func ReadInspectionDirectory(path string, limit int) ([]os.DirEntry, error) {
	if limit <= 0 || !filepath.IsAbs(path) {
		return nil, ErrInvalid
	}
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil, ErrInvalidRoot
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, errors.Join(ErrInvalidRoot, err, f.Close())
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
	after, e := os.Lstat(path)
	if e != nil || !os.SameFile(before, after) {
		return nil, errors.Join(ErrInvalidRoot, e)
	}
	return entries, err
}

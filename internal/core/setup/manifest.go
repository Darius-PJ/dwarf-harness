package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

// MaxManifestRows bounds owner-supplied manifests independently of record size.
const MaxManifestRows int64 = 250000

type ManifestResult struct {
	Rows   int64         `json:"rows"`
	SHA256 ledger.Digest `json:"sha256"`
	Bytes  int64         `json:"bytes"`
}

// BuildManifest reads regular files only and creates a new output after the
// complete manifest passes the frozen streaming decoder. It opens no colony.
func BuildManifest(ctx context.Context, root, output string) (ManifestResult, error) {
	failure := func(member string, err error) (ManifestResult, error) {
		return ManifestResult{}, &Failure{Code: "check_artifact_invalid", Operation: "checks manifest", Path: member, FixCommand: "checks manifest --root --out", cause: err}
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return failure("root", err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return failure("root", err)
	}
	files := []ledger.ValidationFile{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() || int64(len(files)) == MaxManifestRows {
			return ledger.ErrInvalid
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = file.Close()
			return ledger.ErrInvalid
		}
		h := sha256.New()
		n, err := io.Copy(h, file)
		err = errors.Join(err, file.Close())
		if err != nil || n != info.Size() {
			return ledger.ErrInvalid
		}
		mode := "100644"
		if info.Mode()&0111 != 0 {
			mode = "100755"
		}
		files = append(files, ledger.ValidationFile{Path: filepath.ToSlash(rel), Mode: mode, Bytes: n, SHA256: ledger.Digest(h.Sum(nil))})
		return nil
	})
	if err != nil {
		return failure("root", err)
	}
	slices.SortFunc(files, func(a, b ledger.ValidationFile) int { return strings.Compare(a.Path, b.Path) })
	raw, err := (ledger.FileManifest{Format: ledger.FileManifestFormat, Schema: 1, Files: files}).Encode()
	if err != nil || len(raw) > ledgerstore.MaxBodyBytes {
		return failure("root", err)
	}
	digest, err := ledger.LoadFileManifest(bytes.NewReader(raw), MaxManifestRows, func(ledger.ValidationFile) error { return nil })
	if err != nil {
		return failure("root", err)
	}
	out, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return failure("out", err)
	}
	_, err = out.Write(raw)
	if err == nil {
		err = out.Sync()
	}
	err = errors.Join(err, out.Close())
	if err != nil {
		_ = os.Remove(output)
		return failure("out", err)
	}
	return ManifestResult{Rows: int64(len(files)), SHA256: digest, Bytes: int64(len(raw))}, nil
}

func readCheckFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		_ = f.Close()
		return nil, ledger.ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	err = errors.Join(err, f.Close())
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, ledger.ErrTooLarge
	}
	return raw, nil
}

// Defining-file paths are already checked by F4-17. Refuse links in every
// component, then use Root so a raced replacement cannot escape the root.
func readDefiningFile(root string, row ledger.ValidationFile) ([]byte, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	parts := strings.Split(row.Path, "/")
	for i := range parts {
		info, err := r.Lstat(filepath.FromSlash(strings.Join(parts[:i+1], "/")))
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, ledger.ErrInvalid
		}
		if i == len(parts)-1 && (!info.Mode().IsRegular() || info.Size() != row.Bytes) {
			return nil, ledger.ErrInvalid
		}
	}
	f, err := r.Open(filepath.FromSlash(row.Path))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || row.Bytes > ledgerstore.MaxBodyBytes {
		_ = f.Close()
		return nil, ledger.ErrInvalid
	}
	mode := "100644"
	if info.Mode()&0111 != 0 {
		mode = "100755"
	}
	// Like the runner, Windows has no portable executable-bit observation.
	if os.PathSeparator != '\\' && mode != row.Mode {
		_ = f.Close()
		return nil, ledger.ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, row.Bytes+1))
	err = errors.Join(err, f.Close())
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) != row.Bytes || ledger.Digest(sha256.Sum256(raw)) != row.SHA256 {
		return nil, ledger.ErrInvalid
	}
	return raw, nil
}

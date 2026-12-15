package agents

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// TestMain owns this immutable distribution until every validation has closed.
var validationToolchain struct {
	sync.Once
	root       string
	manifest   []byte
	executable ledger.Digest
	err        error
}

func validationPinnedToolchain(t *testing.T) (string, []byte, ledger.Digest) {
	t.Helper()
	validationToolchain.Do(func() {
		validationToolchain.err = buildValidationToolchain(t)
	})
	if validationToolchain.err != nil {
		t.Fatal(validationToolchain.err)
	}
	return validationToolchain.root, validationToolchain.manifest, validationToolchain.executable
}

func buildValidationToolchain(t *testing.T) error {
	env := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "CGO_ENABLED=0", "GOENV=off", "GOWORK=off", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	cmd := exec.CommandContext(t.Context(), "go", "env", "GOROOT")
	cmd.Env = env
	output, err := cmd.Output()
	if err != nil {
		return err
	}
	source, err := filepath.EvalSymlinks(strings.TrimSpace(string(output)))
	if err != nil {
		return err
	}
	executable := "bin/go"
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	// Resolve the subjects, canary, generated test main and event converter.
	// Their transitive closure supplies os and reflect as well.
	cmd = exec.CommandContext(t.Context(), filepath.Join(source, filepath.FromSlash(executable)), "list", "-deps", "-json", "testing", "testing/internal/testdeps", "cmd/test2json")
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err = cmd.Output()
	if err != nil {
		return fmt.Errorf("test toolchain dependencies: %w: %s", err, stderr.Bytes())
	}
	sources := map[string]bool{}
	sourceDirs := map[string]bool{}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var pkg struct {
			Dir                                            string
			Standard                                       bool
			GoFiles, SFiles, HFiles, SysoFiles, EmbedFiles []string
		}
		if err := decoder.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, pkg.Dir)
		if err != nil || !pkg.Standard || !strings.HasPrefix(filepath.ToSlash(relative), "src/") {
			return fmt.Errorf("non-toolchain test dependency: %q: %v", pkg.Dir, err)
		}
		sourceDirs[filepath.ToSlash(relative)] = true
		for _, names := range [][]string{pkg.GoFiles, pkg.SFiles, pkg.HFiles, pkg.SysoFiles, pkg.EmbedFiles} {
			for _, name := range names {
				sources[filepath.ToSlash(filepath.Join(relative, name))] = true
			}
		}
	}
	parent, err := fixtureSeedRoot()
	if err != nil {
		return err
	}
	v := &validationToolchain
	v.root, err = os.MkdirTemp(parent, "validation-go-")
	if err != nil {
		return err
	}
	files := []ledger.ValidationFile{}
	toolPrefix := "pkg/tool/" + runtime.GOOS + "_" + runtime.GOARCH + "/"
	var fullFiles int
	var fullBytes, reducedBytes int64
	err = filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular toolchain file: %s", path)
		}
		fullFiles++
		fullBytes += info.Size()
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(relative)
		if strings.HasPrefix(name, "lib/") && strings.HasPrefix(info.Name(), "README") {
			return nil
		}
		// Assembly can include headers below imported packages without a Go
		// import edge (notably runtime/cgo even when cgo is disabled).
		header := false
		if strings.HasSuffix(name, ".h") && !strings.Contains(name, "/testdata/") {
			for dir := range sourceDirs {
				if strings.HasPrefix(name, dir+"/") {
					header = true
					break
				}
			}
		}
		if name != executable && name != "VERSION" && name != "go.env" && name != "src/go.mod" && name != "src/go.sum" && name != "src/cmd/go.mod" && name != "src/cmd/vendor/modules.txt" && !strings.HasPrefix(name, toolPrefix) && !strings.HasPrefix(name, "pkg/include/") && !strings.HasPrefix(name, "lib/") && !sources[name] && !header {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		destination := filepath.Join(v.root, relative)
		if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(destination, raw, info.Mode().Perm()); err != nil {
			return err
		}
		mode := "100644"
		if info.Mode().Perm()&0111 != 0 {
			mode = "100755"
		}
		digest := ledger.Digest(sha256.Sum256(raw))
		files = append(files, ledger.ValidationFile{Path: name, Mode: mode, Bytes: int64(len(raw)), SHA256: digest})
		reducedBytes += int64(len(raw))
		if name == executable {
			v.executable = digest
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.SortFunc(files, func(a, b ledger.ValidationFile) int { return strings.Compare(a.Path, b.Path) })
	v.manifest, err = (ledger.FileManifest{Format: ledger.FileManifestFormat, Schema: 1, Files: files}).Encode()
	t.Logf("validation toolchain: full %d files / %d bytes; reduced %d files / %d bytes", fullFiles, fullBytes, len(files), reducedBytes)
	return err
}

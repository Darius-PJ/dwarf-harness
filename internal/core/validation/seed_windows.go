package validation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

const goSeedMaxFiles = 100000
const goSeedOutputBytes = 1 << 20
const goSeedModule = "module dwarf.invalid/seed\n\ngo 1.27.0\n"
const goSeedTest = "package seed\nimport \"testing\"\nfunc TestDwarfSeed(t *testing.T) {}\n"

type goSeedResult struct {
	closed, seeded bool
	build          ledger.ValidationAttemptFinished
}

// Entries are immutable after done closes. A failed builder wakes its waiters
// without making them provision again in the same attempt.
type goSeedEntry struct {
	done  chan struct{}
	files []ledger.ValidationFile
}

var goSeeds = struct {
	sync.Mutex
	entries map[string]*goSeedEntry
	builds  map[string]int
}{entries: map[string]*goSeedEntry{}, builds: map[string]int{}}

// This pull-only table cannot affect seed provisioning. It retains at most 32
// roots, evicting the oldest first, and counts only an actual cold fallback.
var seedFallbacks = struct {
	sync.Mutex
	rows []SeedFallback
}{}

func recordSeedFallback(root, cause string) {
	seedFallbacks.Lock()
	defer seedFallbacks.Unlock()
	for i := range seedFallbacks.rows {
		if seedFallbacks.rows[i].Root == root {
			seedFallbacks.rows[i].Cause = cause
			if seedFallbacks.rows[i].Count < 1<<63-1 {
				seedFallbacks.rows[i].Count++
			}
			return
		}
	}
	row := SeedFallback{Root: root, Cause: cause, Count: 1}
	if len(seedFallbacks.rows) == 32 {
		copy(seedFallbacks.rows, seedFallbacks.rows[1:])
		seedFallbacks.rows[31] = row
		return
	}
	seedFallbacks.rows = append(seedFallbacks.rows, row)
}

// SeedFallbacks returns copies; it never probes or provisions a seed.
func SeedFallbacks() []SeedFallback {
	seedFallbacks.Lock()
	defer seedFallbacks.Unlock()
	return append([]SeedFallback(nil), seedFallbacks.rows...)
}

// StorageKeys uses exactly the provisioning key, not a read-side approximation.
func StorageKeys(spec ledger.EnvironmentSpec) (seed, converter string, err error) {
	if spec.Python != nil {
		return "", "", nil
	}
	key, err := goSeedKey(spec)
	if err != nil {
		return "", "", err
	}
	return "g" + key.String(), "t" + spec.ToolchainManifestSHA256.String(), nil
}

func goSeedArguments(wall int64) ([]string, error) {
	return goArguments(ledger.CheckSpec{
		Package: ".", WallMS: wall,
		Inventory: []ledger.ValidationInventoryNode{{Package: "dwarf.invalid/seed", Name: "TestDwarfSeed"}},
		Canary:    ledger.ValidationCanarySpec{TestName: "TestDwarfSeed"},
	})
}

func goSeedKey(spec ledger.EnvironmentSpec) (ledger.Digest, error) {
	args, err := goSeedArguments(0)
	if err != nil {
		return ledger.Digest{}, err
	}
	for i, arg := range args {
		if strings.HasPrefix(arg, "-timeout=") {
			args[i] = "-timeout="
		}
	}
	type generatedFile struct {
		Path  string `json:"path"`
		Bytes []byte `json:"bytes"`
	}
	preimage, err := json.Marshal(struct {
		ToolchainManifest ledger.Digest      `json:"toolchain_manifest_sha256"`
		ToolchainRoot     string             `json:"toolchain_root"`
		OS                string             `json:"os"`
		Arch              string             `json:"arch"`
		Argv              []string           `json:"argv"`
		Controls          []concreteVariable `json:"controls"`
		Files             []generatedFile    `json:"files"`
	}{spec.ToolchainManifestSHA256, spec.ToolchainRoot, spec.OS, spec.Arch, args, fixedGoControls(), []generatedFile{{"go.mod", []byte(goSeedModule)}, {"seed_test.go", []byte(goSeedTest)}}})
	return sha256.Sum256(preimage), err
}

func invalidGoSeed(err error) bool {
	return errors.Is(err, ledger.ErrInvalid) || errors.Is(err, ledger.ErrTooLarge) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || os.IsNotExist(err)
}

func readGoSeed(root string) ([]ledger.ValidationFile, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, ledger.ErrInvalid
	}
	path, err := regularPath(root, "manifest.json", false)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	files := []ledger.ValidationFile{}
	_, err = ledger.LoadFileManifest(io.LimitReader(file, ledgerstore.MaxBodyBytes+1), goSeedMaxFiles, func(f ledger.ValidationFile) error {
		files = append(files, f)
		return nil
	})
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return nil, err
		}
		return nil, ledger.ErrInvalid
	}
	return files, nil
}

func removeGoSeed(root string, entry *goSeedEntry) {
	goSeeds.Lock()
	defer goSeeds.Unlock()
	if goSeeds.entries[root] == entry {
		delete(goSeeds.entries, root)
		_ = os.RemoveAll(root)
	}
}

func (r *Runner) seedGoCache(ctx context.Context, runRoot, ownerRoot string, grace time.Duration, a Attempt) (goSeedResult, error) {
	key, err := goSeedKey(a.Environment)
	if err != nil {
		return goSeedResult{closed: true}, err
	}
	root := filepath.Join(r.seedRoot, "g"+key.String())
	entry, seed, err := r.goSeed(ctx, root, runRoot, ownerRoot, grace, a)
	if err != nil || !seed.closed || entry == nil {
		return seed, err
	}
	cache := filepath.Join(runRoot, "state", "gocache")
	invalid, err := copyGoSeed(ctx, root, cache, entry.files)
	if err == nil {
		seed.seeded = true
		return seed, nil
	}
	if invalid {
		removeGoSeed(root, entry)
	}
	// A partially copied cache is never passed to a child, even on a host I/O
	// failure. Emptying it must succeed before the ordinary cold path can run.
	if cleanupErr := os.RemoveAll(cache); cleanupErr != nil {
		return seed, errors.Join(err, cleanupErr)
	}
	if cleanupErr := os.Mkdir(cache, 0700); cleanupErr != nil {
		return seed, errors.Join(err, cleanupErr)
	}
	if ctx.Err() == nil {
		recordSeedFallback(root, "seed_copy_failed")
	}
	return seed, ctx.Err()
}

func (r *Runner) goSeed(ctx context.Context, root, runRoot, ownerRoot string, grace time.Duration, a Attempt) (*goSeedEntry, goSeedResult, error) {
	seed := goSeedResult{closed: true}
	if err := ctx.Err(); err != nil {
		return nil, seed, err
	}
	goSeeds.Lock()
	entry, found := goSeeds.entries[root]
	if !found {
		entry = &goSeedEntry{done: make(chan struct{})}
		goSeeds.entries[root] = entry
	}
	goSeeds.Unlock()
	if found {
		select {
		case <-ctx.Done():
			return nil, seed, ctx.Err()
		case <-entry.done:
		}
		if entry.files == nil {
			if ctx.Err() == nil {
				recordSeedFallback(root, "seed_unavailable")
			}
			return nil, seed, ctx.Err()
		}
		return entry, seed, nil
	}
	defer func() {
		goSeeds.Lock()
		if entry.files == nil && goSeeds.entries[root] == entry {
			delete(goSeeds.entries, root)
		}
		close(entry.done)
		goSeeds.Unlock()
	}()
	var files []ledger.ValidationFile
	_, err := os.Lstat(root)
	if os.IsNotExist(err) {
		files, seed, err = r.buildGoSeed(ctx, root, runRoot, ownerRoot, grace, a)
	} else if err == nil {
		files, err = readGoSeed(root)
	}
	if !seed.closed {
		return nil, seed, err
	}
	if err != nil {
		cause := "seed_unavailable"
		if invalidGoSeed(err) {
			cause = "seed_invalid"
			removeGoSeed(root, entry)
		}
		if ctx.Err() == nil {
			recordSeedFallback(root, cause)
		}
		return nil, seed, ctx.Err()
	}
	entry.files = files
	return entry, seed, nil
}

func (r *Runner) buildGoSeed(ctx context.Context, root, runRoot, ownerRoot string, grace time.Duration, a Attempt) (files []ledger.ValidationFile, seed goSeedResult, err error) {
	seed.closed = true
	ctx, cancel := context.WithTimeout(ctx, time.Duration(a.Check.WallMS)*time.Millisecond)
	defer cancel()
	stage, err := os.MkdirTemp(runRoot, "seed-")
	if err != nil {
		return nil, seed, err
	}
	defer func() {
		if seed.closed {
			_ = os.RemoveAll(stage)
		}
	}()
	module := filepath.Join(stage, "module")
	if err := os.Mkdir(module, 0700); err != nil {
		return nil, seed, err
	}
	for name, data := range map[string]string{"go.mod": goSeedModule, "seed_test.go": goSeedTest} {
		if err := os.WriteFile(filepath.Join(module, name), []byte(data), 0600); err != nil {
			return nil, seed, err
		}
	}
	probe := a
	probe.Check.WorkingDirectory = "."
	probe.Environment.LockFiles = []ledger.ValidationFile{{Path: "go.mod", Mode: "100644", Bytes: int64(len(goSeedModule)), SHA256: sha256.Sum256([]byte(goSeedModule))}}
	env, err := r.prepareEnvironment(ctx, stage, module, probe, nil)
	if err != nil {
		return nil, seed, err
	}
	args, err := goSeedArguments(a.Check.WallMS)
	if err != nil {
		return nil, seed, err
	}
	goSeeds.Lock()
	goSeeds.builds[root]++
	goSeeds.Unlock()
	if ownerRoot == "" {
		ownerRoot = filepath.Join(stage, "processes")
	}
	build := hostCommand(ctx, ownerRoot, env.program, args, module, env.values, nil, goSeedOutputBytes, grace, a.Check.Processes)
	seed.closed = build.closed
	if build.pid != 0 {
		seed.build.Started = true
		applyHostFinish(&seed.build, build)
	}
	if !seed.closed || !build.complete || build.err != nil || build.result.ExitCode != 0 || ctx.Err() != nil {
		return nil, seed, errors.Join(build.err, ctx.Err(), ledger.ErrInvalid)
	}
	cache := filepath.Join(stage, "state", "gocache")
	files, err = goCacheManifest(ctx, cache)
	if err != nil {
		return nil, seed, err
	}
	manifest, err := manifestBytes(files)
	if err != nil {
		return nil, seed, err
	}
	publish := filepath.Join(stage, "publish")
	if err := os.Mkdir(publish, 0700); err != nil {
		return nil, seed, err
	}
	if err := os.Rename(cache, filepath.Join(publish, "cache")); err != nil {
		return nil, seed, err
	}
	if err := os.WriteFile(filepath.Join(publish, "manifest.json"), manifest, 0600); err != nil {
		return nil, seed, err
	}
	if err := ctx.Err(); err != nil {
		return nil, seed, err
	}
	if err := os.Rename(publish, root); err != nil {
		if _, statErr := os.Lstat(root); statErr != nil {
			return nil, seed, err
		}
		files, err = readGoSeed(root)
		return files, seed, err
	}
	return files, seed, nil
}

func goCacheManifest(ctx context.Context, root string) ([]ledger.ValidationFile, error) {
	files := []ledger.ValidationFile{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return ledger.ErrInvalid
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() || len(files) >= goSeedMaxFiles {
			return ledger.ErrInvalid
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sum, n, err := fileDigest(ctx, path, 1<<63-1)
		if err != nil {
			return err
		}
		files = append(files, ledger.ValidationFile{Path: filepath.ToSlash(rel), Mode: "100644", Bytes: n, SHA256: sum})
		return nil
	})
	slices.SortFunc(files, func(a, b ledger.ValidationFile) int { return strings.Compare(a.Path, b.Path) })
	return files, err
}

func copyGoSeed(ctx context.Context, root, cache string, files []ledger.ValidationFile) (bool, error) {
	sourceRoot := filepath.Join(root, "cache")
	info, err := os.Lstat(sourceRoot)
	if err != nil {
		return invalidGoSeed(err), err
	}
	if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return true, ledger.ErrInvalid
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		source, err := regularPath(sourceRoot, file.Path, false)
		if err != nil {
			return invalidGoSeed(err), err
		}
		target, err := regularPath(cache, file.Path, true)
		if err != nil {
			return false, err
		}
		if err := copyDependency(ctx, source, target, file); err != nil {
			return invalidGoSeed(err), err
		}
	}
	return false, ctx.Err()
}

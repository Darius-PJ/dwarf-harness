package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

const seedCheck = "package check\nimport \"testing\"\nfunc TestRequired(t *testing.T){}\n"

// This check writes 931 files cold and adds 10-12 files to the seed.
const seededExtraFileLimit = 20

func runSeedAttempt(t *testing.T, f goFixture) Result {
	t.Helper()
	a := f.attempt
	a.Queued.AttemptID, a.Queued.RunID = uuid.NewV7(), uuid.NewV7()
	result, err := f.runner.Run(t.Context(), a, Notices{})
	t.Cleanup(func() {
		if err := result.Release(); err != nil {
			t.Error(err)
		}
	})
	if err != nil || result.Finish().Outcome != "passed" {
		t.Fatalf("seeded check: %v %+v", err, result.Finish())
	}
	return result
}

func cachePaths(t *testing.T, root string) map[string]bool {
	t.Helper()
	paths := map[string]bool{}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		paths[filepath.ToSlash(rel)] = true
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}

func seededCache(t *testing.T, result Result, files []ledger.ValidationFile) int {
	t.Helper()
	paths := cachePaths(t, filepath.Join(result.state.root, "h", "state", "gocache"))
	for _, file := range files {
		if !paths[file.Path] {
			t.Fatalf("seeded cache lost %s", file.Path)
		}
		delete(paths, file.Path)
	}
	t.Logf("seeded cache: %d seed files; %d additional files", len(files), len(paths))
	return len(paths)
}

func seedRows(t *testing.T, root string) []ledger.ValidationFile {
	t.Helper()
	files, err := readGoSeed(root)
	if err != nil {
		t.Fatal(err)
	}
	paths := cachePaths(t, filepath.Join(root, "cache"))
	if len(paths) != len(files) {
		t.Fatalf("seed manifest files=%d cache=%d", len(files), len(paths))
	}
	var total int64
	for _, file := range files {
		if !paths[file.Path] {
			t.Fatalf("seed manifest contains absent %s", file.Path)
		}
		total += file.Bytes
	}
	t.Logf("published seed: %d files; %d bytes", len(files), total)
	return files
}

func seedBuildCount(root string) int {
	goSeeds.Lock()
	defer goSeeds.Unlock()
	return goSeeds.builds[root]
}

func TestMidTurnChecksSeeded(t *testing.T) {
	t.Parallel()
	f := newGoFixture(t, seedCheck, "")
	f.runner.seedRoot = t.TempDir()
	a := captureMidTurnFixture(t, t.Context(), f, seedCheck)
	key, err := goSeedKey(a.Environment)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(f.runner.seedRoot, "g"+key.String())
	prepared := 0
	run := func() Result {
		t.Helper()
		a.AttemptID, a.RunID = uuid.NewV7(), uuid.NewV7()
		result, err := f.runner.RunMidTurn(t.Context(), a, MidTurnNotices{Prepared: func(context.Context, MidTurnInputs) error {
			if prepared == 0 {
				if got := seedBuildCount(root); got != 0 {
					t.Fatalf("seed built before Prepared: %d", got)
				}
				if _, err := os.Lstat(root); !os.IsNotExist(err) {
					t.Fatalf("seed published before Prepared: %v", err)
				}
			}
			prepared++
			return nil
		}})
		t.Cleanup(func() {
			if err := result.Release(); err != nil {
				t.Error(err)
			}
		})
		if err != nil || result.Finish().Outcome != "passed" {
			t.Fatalf("mid-turn seeded check: %v %+v", err, result.Finish())
		}
		return result
	}
	first := run()
	if prepared != 1 || seedBuildCount(root) != 1 {
		t.Fatalf("first attempt: prepared=%d seed builds=%d", prepared, seedBuildCount(root))
	}
	entries, err := os.ReadDir(f.runner.seedRoot)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	wantNames := []string{"g" + key.String(), "t" + a.Environment.ToolchainManifestSHA256.String()}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("published entries: %v; want %v", names, wantNames)
	}
	files := seedRows(t, root)
	second := run()
	got, want := second.Finish(), first.Finish()
	if got.Outcome != want.Outcome || got.Reason != want.Reason || !slices.Equal(got.RequiredResults, want.RequiredResults) {
		t.Fatalf("seed changed mid-turn verdict: %+v versus %+v", got, want)
	}
	paths := cachePaths(t, filepath.Join(second.state.root, "h", "state", "gocache"))
	for _, file := range files {
		if !paths[file.Path] {
			t.Fatalf("mid-turn seeded cache lost %s", file.Path)
		}
		delete(paths, file.Path)
	}
	t.Logf("mid-turn seeded cache: %d seed files; %d additional files; limit=%d", len(files), len(paths), seededExtraFileLimit)
	if len(paths) >= seededExtraFileLimit {
		t.Fatalf("mid-turn seeded cache compiled too much: %d additional files", len(paths))
	}
	if prepared != 2 || seedBuildCount(root) != 1 {
		t.Fatalf("second attempt: prepared=%d seed builds=%d", prepared, seedBuildCount(root))
	}
	firstFacts, _ := first.MidTurn()
	secondFacts, _ := second.MidTurn()
	if !firstFacts.Seeded || !secondFacts.Seeded || !secondFacts.ConverterCacheHit {
		t.Fatalf("seed/converter reuse: first=%+v second=%+v", firstFacts, secondFacts)
	}
	t.Logf("first_seed_step=%s", firstFacts.SeedStep)
	t.Logf("seed_step=%s", secondFacts.SeedStep)
	t.Logf("host_build=%s", secondFacts.HostBuild)
}

func TestGoCacheSeed(t *testing.T) {
	t.Parallel()
	f := newGoFixture(t, seedCheck, "")
	f.runner.seedRoot = t.TempDir()
	key, err := goSeedKey(f.attempt.Environment)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(f.runner.seedRoot, "g"+key.String())
	// A malformed published manifest takes the cold path without provisioning.
	testWrite(t, filepath.Join(root, "manifest.json"), []byte("{}"))
	cold := runSeedAttempt(t, f)
	coldCount := len(cachePaths(t, filepath.Join(cold.state.root, "h", "state", "gocache")))
	if coldCount < 300 {
		t.Fatalf("cold check wrote only %d files", coldCount)
	}
	t.Logf("cold cache: %d files", coldCount)
	first := runSeedAttempt(t, f)
	entries, err := os.ReadDir(f.runner.seedRoot)
	if err != nil || len(entries) != 2 || entries[0].Name() != "g"+key.String() || entries[1].Name() != "t"+f.attempt.Environment.ToolchainManifestSHA256.String() {
		t.Fatalf("published seeds: %v %v", entries, err)
	}
	files := seedRows(t, root)
	second := runSeedAttempt(t, f)
	for _, result := range []Result{first, second} {
		got, want := result.Finish(), cold.Finish()
		if got.Outcome != want.Outcome || got.Reason != want.Reason || !slices.Equal(got.RequiredResults, want.RequiredResults) {
			t.Fatalf("seed changed verdict: %+v versus %+v", got, want)
		}
		additional := seededCache(t, result, files)
		if additional >= seededExtraFileLimit {
			t.Fatalf("seeded cache compiled too much: %d additional files versus %d cold", additional, coldCount)
		}
	}
	if got := seedBuildCount(root); got != 1 {
		t.Fatalf("seed builds=%d", got)
	}
	var damaged ledger.ValidationFile
	for _, file := range files {
		if file.Bytes > 0 && strings.HasSuffix(file.Path, "-d") {
			damaged = file
			break
		}
	}
	path := filepath.Join(root, "cache", filepath.FromSlash(damaged.Path))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	testWrite(t, path, raw)
	after := runSeedAttempt(t, f)
	got, want := after.Finish(), cold.Finish()
	if got.Outcome != want.Outcome || got.Reason != want.Reason || !slices.Equal(got.RequiredResults, want.RequiredResults) {
		t.Fatalf("damaged seed changed verdict: %+v versus %+v", got, want)
	}
	copied, err := os.ReadFile(filepath.Join(after.state.root, "h", "state", "gocache", filepath.FromSlash(damaged.Path)))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if bytes.Equal(copied, raw) {
		t.Fatal("damaged seed bytes reached the private cache")
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("damaged seed was retained: %v", err)
	}
}

func TestGoCacheSeedConcurrent(t *testing.T) {
	t.Parallel()
	first, second := newGoFixture(t, seedCheck, ""), newGoFixture(t, seedCheck, "")
	root := t.TempDir()
	first.runner.seedRoot, second.runner.seedRoot = root, root
	start := make(chan struct{})
	type completed struct {
		result Result
		err    error
	}
	results := make(chan completed, 2)
	for _, fixture := range []goFixture{first, second} {
		go func() {
			<-start
			result, err := fixture.runner.Run(t.Context(), fixture.attempt, Notices{})
			results <- completed{result, err}
		}()
	}
	close(start)
	var attempts []Result
	for range 2 {
		got := <-results
		attempts = append(attempts, got.result)
		t.Cleanup(func() {
			if err := got.result.Release(); err != nil {
				t.Error(err)
			}
		})
		if got.err != nil || got.result.Finish().Outcome != "passed" {
			t.Errorf("concurrent check: %v %+v", got.err, got.result.Finish())
		}
	}
	key, err := goSeedKey(first.attempt.Environment)
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(root, "g"+key.String())
	files := seedRows(t, root)
	// Both private caches must contain the entire seed. Only the attempt
	// provisioning test2json also compiles its -trimpath dependencies.
	extra := []int{seededCache(t, attempts[0], files), seededCache(t, attempts[1], files)}
	if slices.Min(extra) >= seededExtraFileLimit {
		t.Fatalf("neither concurrent check reused the warm cache: %v additional files", extra)
	}
	if got := seedBuildCount(root); got != 1 {
		t.Fatalf("concurrent seed builds=%d", got)
	}
}

func TestGoEnvironmentVerifyOnce(t *testing.T) {
	t.Parallel()
	store, err := ledgerstore.Create(filepath.Join(t.TempDir(), "store"), ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	root, deps := t.TempDir(), t.TempDir()
	executable := filepath.Join(root, "bin", "go.exe")
	installedGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(installedGo)
	if err != nil {
		t.Fatal(err)
	}
	testWrite(t, executable, program)
	testWrite(t, filepath.Join(root, "pin"), []byte("original"))
	testWrite(t, filepath.Join(deps, "input"), []byte("dependency"))
	publish := func(root string, names []string) ledger.Digest {
		var files []ledger.ValidationFile
		for _, name := range names {
			sum, n, err := fileDigest(t.Context(), filepath.Join(root, filepath.FromSlash(name)), 1<<63-1)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, ledger.ValidationFile{Path: name, Mode: "100644", Bytes: n, SHA256: sum})
		}
		raw, err := manifestBytes(files)
		if err != nil {
			t.Fatal(err)
		}
		digest, _, err := store.PublishBody(context.Background(), bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	spec := ledger.EnvironmentSpec{OS: runtime.GOOS, Arch: runtime.GOARCH, ToolchainRoot: root, ExecutablePath: executable, ExecutableSHA256: sha256.Sum256(program), ToolchainVersion: runtime.Version(), ToolchainManifestSHA256: publish(root, []string{"bin/go.exe", "pin"}), DependencyManifestSHA256: publish(deps, []string{"input"})}
	runner := &Runner{store: store, maxFiles: 10}
	for range 2 {
		if _, err := runner.verifyEnvironment(t.Context(), spec, deps); err != nil {
			t.Fatal(err)
		}
	}
	count := func(root string, digest ledger.Digest) int {
		verifiedTrees.Lock()
		defer verifiedTrees.Unlock()
		return verifiedTrees.full[verificationKey{root, digest}]
	}
	if tool, dep := count(root, spec.ToolchainManifestSHA256), count(deps, spec.DependencyManifestSHA256); tool != 1 || dep != 1 {
		t.Fatalf("full verifications: toolchain=%d dependencies=%d", tool, dep)
	}
	pin := filepath.Join(root, "pin")
	info, err := os.Lstat(pin)
	if err != nil {
		t.Fatal(err)
	}
	testWrite(t, pin, []byte("modified"))
	changed := info.ModTime().Add(time.Second)
	if err := os.Chtimes(pin, changed, changed); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.verifyEnvironment(t.Context(), spec, deps); err == nil {
		t.Fatal("rewritten pinned toolchain file accepted")
	}
	if got := count(root, spec.ToolchainManifestSHA256); got != 2 {
		t.Fatalf("changed toolchain full verifications=%d", got)
	}
}

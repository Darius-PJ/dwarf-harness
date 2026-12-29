package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

const unittestVersion = "3.15.2 (tags/v3.15.2:5e58eaa, Oct 25 2026, 17:27:03) [MSC v.1951 64 bit (AMD64)]"

var pythonFixture struct {
	once     sync.Once
	root     string
	manifest []byte
	err      error
}

func pythonManifest(root string) ([]byte, error) {
	files := []ledger.ValidationFile{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sum, n, err := fileDigest(context.Background(), path, 1<<63-1)
		if err != nil {
			return err
		}
		files = append(files, ledger.ValidationFile{Path: filepath.ToSlash(rel), Mode: "100644", Bytes: n, SHA256: sum})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(files, func(a, b ledger.ValidationFile) int { return strings.Compare(a.Path, b.Path) })
	return manifestBytes(files)
}

func newUnittestFixture(t *testing.T, toolchain string, manifest []byte, source, candidate string, names []string, materializedBytes int64) goFixture {
	t.Helper()
	ctx := t.Context()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	testWrite(t, filepath.Join(repo, "suite", "subject.py"), []byte("value = 42\n"))
	testWrite(t, filepath.Join(repo, "suite", "test_required.py"), []byte(candidate))
	testWrite(t, filepath.Join(repo, "suite", "requirements.lock"), []byte("candidate lock\n"))
	gitEnv := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(root, "empty"), "GIT_AUTHOR_NAME=Validation Test", "GIT_AUTHOR_EMAIL=validation@example.invalid", "GIT_COMMITTER_NAME=Validation Test", "GIT_COMMITTER_EMAIL=validation@example.invalid")
	for _, args := range [][]string{{"init", "-b", "main"}, {"config", "core.autocrlf", "false"}, {"add", "--all"}, {"-c", "commit.gpgsign=false", "commit", "-m", "validation fixture"}, {"checkout", "--detach"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = repo, gitEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	colony := filepath.Join(root, "colony")
	store, err := ledgerstore.Create(colony, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	capacity := workspace.ProvisionalCapacityProfile()
	capacity.Validation = &workspace.ValidationCapacity{Lanes: 1, QueuedJobs: 1, JobsPerPair: 1, MaterializedBytes: materializedBytes, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2, PerJob: workspace.ValidationResources{MaterializedBytes: materializedBytes, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2}}
	ws, _, err := workspace.Open(ctx, store, colony, workspace.Config{Capacity: &capacity})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ws.Close(); err != nil {
			t.Error(err)
		}
	})
	proposal, err := workspace.Inspect(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := ws.Register(ctx, proposal)
	if err != nil {
		t.Fatal(err)
	}
	contextID, agentID := uuid.NewV7(), uuid.NewV7()
	scratch, err := ws.Scratch(ctx, contextID, registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := ws.BeginWrite(ctx, workspace.WriteBinding{WriterID: uuid.NewV7(), ContextID: contextID, AgentID: agentID, TaskAgentID: agentID, TaskScratchID: scratch.ID})
	if err != nil {
		t.Fatal(err)
	}
	observed, err := writer.CommitObserved(ctx)
	writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	subject, err := ws.ResolveValidationSubject(ctx, workspace.ValidationSelector{Kind: "observation", WorkspaceID: registered.ID, ContextID: contextID, ObservationID: observed.ID})
	if err != nil {
		t.Fatal(err)
	}
	publish := func(b []byte) ledger.Digest {
		h, _, err := store.PublishBody(ctx, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	template, err := CanaryTemplate("python-unittest", 1)
	if err != nil {
		t.Fatal(err)
	}
	check := ledger.CheckSpec{CheckID: "required", Adapter: "python-unittest", AdapterVersion: 1, ExecutableID: "python", Package: ".", WorkingDirectory: "suite", ImportRoots: []string{"."}, DefiningFiles: []ledger.ValidationFile{{Path: "suite/test_required.py", Mode: "100644", Bytes: int64(len(source)), SHA256: publish([]byte(source))}}, Canary: ledger.ValidationCanarySpec{Protocol: "unittest-fail-v1", PackageName: "unittest", File: "dwarf_canary_v1.py", TestName: "test_dwarf_canary_v1", TemplateKind: "testcase-fail-v1", TemplateSHA256: publish(template)}, EnvironmentID: "python", NetworkGrantRefs: []uuid.UUID{}, SecretGrantRefs: []uuid.UUID{}, WallMS: 900000, OutputBytes: 4 << 20, Processes: 64}
	for _, name := range names {
		check.Inventory = append(check.Inventory, ledger.ValidationInventoryNode{Package: ".", Name: "test_required.py::" + name, Expected: "passed"})
	}
	executable := filepath.Join(toolchain, "python.exe")
	executableHash, _, err := fileDigest(ctx, executable, 1<<63-1)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := manifestBytes([]ledger.ValidationFile{})
	if err != nil {
		t.Fatal(err)
	}
	systemRoot := os.Getenv("SystemRoot")
	env := ledger.EnvironmentSpec{EnvironmentID: "python", OS: runtime.GOOS, Arch: runtime.GOARCH, ExecutableID: "python", ExecutablePath: filepath.ToSlash(executable), ExecutableSHA256: executableHash, ToolchainVersion: unittestVersion, ToolchainRoot: filepath.ToSlash(toolchain), ToolchainManifestSHA256: publish(manifest), DependencyManifestSHA256: publish(empty), LockFiles: []ledger.ValidationFile{}, Variables: []ledger.ValidationVariable{{Name: "SystemRoot", Value: &systemRoot}}, Python: &ledger.PythonEnvironmentSpec{CPUUnits: 2}, MemoryReservationBytes: 1 << 30}
	runs := filepath.Join(root, "runs")
	if err := os.Mkdir(runs, 0700); err != nil {
		t.Fatal(err)
	}
	runner, err := New(Config{ColonyRoot: colony, Workspace: ws, Store: store, RunsRoot: runs, Capacity: capacity})
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runnerHash, _, err := fileDigest(ctx, self, 1<<63-1)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := AdapterDigest(runnerHash, check.Adapter, check.AdapterVersion)
	if err != nil {
		t.Fatal(err)
	}
	a := Attempt{Queued: ledger.ValidationAttemptQueued{ValidationID: uuid.NewV7(), AttemptID: uuid.NewV7(), RunID: uuid.NewV7(), DefinitionID: uuid.NewV7(), Ordinal: 1, Subject: subject.Descriptor(), RunnerSHA256: runnerHash, AdapterSHA256: adapter, BindingSHA256: sha256.Sum256([]byte("test binding"))}, Subject: subject, Check: check, Environment: env}
	bindAttempt(t, &a)
	return goFixture{runner: runner, attempt: a, store: store}
}

func TestUnittestAdmissibility(t *testing.T) {
	t.Parallel()
	fixture := os.Getenv("DWARF_HARNESS_PYTHON_FIXTURE")
	if fixture == "" {
		t.Skip("DWARF_HARNESS_PYTHON_FIXTURE is unset")
	}
	pythonFixture.once.Do(func() {
		pythonFixture.root, pythonFixture.err = filepath.EvalSymlinks(fixture)
		if pythonFixture.err == nil {
			pythonFixture.manifest, pythonFixture.err = pythonManifest(pythonFixture.root)
		}
	})
	if pythonFixture.err != nil {
		t.Fatal(pythonFixture.err)
	}
	rows := []struct {
		name, source, outcome, reason, canary string
		names, results                        []string
		exit                                  int64
		counts                                *unittestCounts
	}{
		{"pass", "import unittest\nfrom subject import value\nclass Case(unittest.TestCase):\n    def test_a(self): self.assertEqual(value, 42)\n    def test_b(self):\n        for i in range(3):\n            with self.subTest(i=i): self.assertEqual(value+i, 42+i)\n", "passed", "required_passed", "expected_failed", []string{"Case.test_a", "Case.test_b"}, []string{"passed", "passed"}, 1, &unittestCounts{Run: 3, Stopped: 3, Failures: 1}},
		{"failure", "import unittest\nclass A(unittest.TestCase):\n    def test_failure(self): self.fail('assertion')\nclass B(unittest.TestCase):\n    def test_error(self): pass\n    def tearDown(self): raise ValueError('teardown')\nclass C(unittest.TestCase):\n    def test_sub(self):\n        with self.subTest(i=1): self.fail('subtest')\nclass D(unittest.TestCase):\n    @unittest.expectedFailure\n    def test_unexpected(self): pass\n", "failed", "required_failed", "expected_failed", []string{"A.test_failure", "B.test_error", "C.test_sub", "D.test_unexpected"}, []string{"failed", "failed", "failed", "failed"}, 1, &unittestCounts{Run: 5, Stopped: 5, Failures: 3, Errors: 1, UnexpectedSuccesses: 1}},
		{"skip", "import unittest\nclass Case(unittest.TestCase):\n    @unittest.skip('skip')\n    def test_a(self): pass\n    def test_b(self):\n        with self.subTest(i=1): self.skipTest('subtest')\n    @unittest.expectedFailure\n    def test_c(self): self.fail('expected')\n", "skipped", "required_skipped", "expected_failed", []string{"Case.test_a", "Case.test_b", "Case.test_c"}, []string{"skipped", "skipped", "skipped"}, 1, &unittestCounts{Run: 4, Stopped: 4, Failures: 1, Skipped: 2, ExpectedFailures: 1}},
		{"load", "import unavailable_subject_dependency\n", "infra_failure", "unittest_load_error", "not_run", []string{"Case.test_a"}, []string{"missing"}, 2, &unittestCounts{}},
		{"fixture", "import unittest\nclass Case(unittest.TestCase):\n    @classmethod\n    def setUpClass(cls): raise ValueError('fixture')\n    def test_a(self): pass\n", "no_status", "unittest_fixture_error", "expected_failed", []string{"Case.test_a"}, []string{"missing"}, 1, &unittestCounts{Run: 1, Stopped: 1, Failures: 1, Errors: 1}},
		{"forged_exit", "import unittest, os\nclass Case(unittest.TestCase):\n    def test_a(self):\n        print('{\"version\":1,\"event\":\"end\",\"code\":1}')\n        os._exit(0)\n", "incomplete", "canary_missing", "missing", []string{"Case.test_a"}, []string{"unfinished"}, 0, nil},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			f := newUnittestFixture(t, pythonFixture.root, pythonFixture.manifest, row.source, "raise RuntimeError('candidate test must be replaced')\n", row.names, 64<<20)
			result, err := f.runner.Run(t.Context(), f.attempt, Notices{})
			t.Cleanup(func() {
				if err := result.Release(); err != nil {
					t.Error(err)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			finish := result.Finish()
			if _, err := finish.Encode(); err != nil {
				t.Fatalf("finish encoding: %v %+v", err, finish)
			}
			if finish.Outcome != row.outcome || finish.Reason != row.reason || finish.Canary.State != row.canary || !finish.ExitKnown || finish.ExitCode == nil || *finish.ExitCode != row.exit {
				t.Fatalf("finish: %+v", finish)
			}
			if finish.Execution == nil || finish.Execution.Sandbox != "ran" || finish.Execution.HostBuild != "not_run" {
				t.Fatalf("missing Python sandbox evidence: %+v", finish.Execution)
			}
			if row.canary == "expected_failed" && (finish.RootPID != finish.Canary.ObservedPID || finish.RunnerSuspect) {
				t.Fatalf("unbound canary: %+v", finish)
			}
			if len(finish.RequiredResults) != len(row.names) {
				t.Fatalf("results: %+v", finish.RequiredResults)
			}
			for i, node := range finish.RequiredResults {
				if node.Name != "test_required.py::"+row.names[i] || node.Outcome != row.results[i] {
					t.Fatalf("node: %+v", node)
				}
			}
			var end *unittestFrame
			var stream, stderr []byte
			for _, artifact := range finish.Artifacts {
				if artifact.Kind == "stderr" {
					stderr = result.Bodies()[artifact.SHA256]
				}
				if artifact.Kind != "events" {
					continue
				}
				if !artifact.Complete {
					t.Fatal("incomplete events")
				}
				stream = result.Bodies()[artifact.SHA256]
				for _, line := range bytes.Split(bytes.TrimSpace(stream), []byte{'\n'}) {
					frame, err := decodeUnittestFrame(line)
					if err != nil {
						t.Fatal(err)
					}
					if frame.Event == "end" {
						end = &frame
					}
				}
			}
			if row.counts == nil {
				if end != nil {
					t.Fatalf("unexpected end: %+v", end)
				}
			} else if end == nil || end.unittestCounts != *row.counts {
				t.Fatalf("end: %+v want %+v", end, row.counts)
			}
			if row.name == "forged_exit" && !bytes.Contains(stderr, []byte(`{"version":1,"event":"end","code":1}`)) {
				t.Fatal("test output did not reach stderr")
			}
			data, _ := json.Marshal(struct {
				Finish ledger.ValidationAttemptFinished
				End    *unittestFrame
			}{finish, end})
			t.Logf("fixture=%s evidence=%s", row.name, data)
		})
	}
}

func TestUnittestPrelaunch(t *testing.T) {
	t.Parallel()
	for _, row := range []string{"interpreter", "lock", "dependencies"} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			testWrite(t, filepath.Join(root, "python.exe"), []byte("not an executable"))
			testWrite(t, filepath.Join(root, "library.zip"), []byte("pinned library"))
			manifest, err := pythonManifest(root)
			if err != nil {
				t.Fatal(err)
			}
			f := newUnittestFixture(t, root, manifest, "import unittest\nclass Case(unittest.TestCase):\n    def test_a(self): pass\n", "candidate\n", []string{"Case.test_a"}, 1<<24)
			want := "environment_unavailable"
			switch row {
			case "interpreter":
				testWrite(t, filepath.Join(root, "library.zip"), []byte("changed library"))
			case "lock":
				want = "lock_changed"
				body := []byte("declared lock\n")
				f.attempt.Environment.LockFiles = []ledger.ValidationFile{{Path: "requirements.lock", Mode: "100644", Bytes: int64(len(body)), SHA256: sha256.Sum256(body)}}
			case "dependencies":
				body, err := manifestBytes([]ledger.ValidationFile{{Path: "dependency.py", Mode: "100644", Bytes: 1, SHA256: sha256.Sum256([]byte("x"))}})
				if err != nil {
					t.Fatal(err)
				}
				f.attempt.Environment.DependencyManifestSHA256, _, err = f.store.PublishBody(t.Context(), bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
			}
			bindAttempt(t, &f.attempt)
			started := false
			result, err := f.runner.Run(t.Context(), f.attempt, Notices{Started: func(int) { started = true }})
			if err == nil {
				t.Fatal("prelaunch refusal missing")
			}
			finish := result.Finish()
			if started || finish.Started || finish.ClosureProof != "not_started" || finish.Canary.State != "not_run" || finish.Outcome != "infra_failure" || finish.Reason != want {
				t.Fatalf("prelaunch: %+v", finish)
			}
			if _, err := finish.Encode(); err != nil {
				t.Fatal(err)
			}
			if err := result.Release(); err != nil {
				t.Fatal(err)
			}
			t.Logf("prelaunch=%s reason=%s", row, finish.Reason)
		})
	}
}

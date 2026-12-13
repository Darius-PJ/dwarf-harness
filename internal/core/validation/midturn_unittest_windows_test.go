package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func captureMidTurnUnittestFixture(t *testing.T, f goFixture) MidTurnAttempt {
	t.Helper()
	ctx := t.Context()
	scratch, err := f.runner.workspace.Scratch(ctx, uuid.NewV7(), f.attempt.Subject.Descriptor().WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	agentID := uuid.NewV7()
	writer, err := f.runner.workspace.BeginWrite(ctx, workspace.WriteBinding{WriterID: uuid.NewV7(), ContextID: scratch.ContextID, AgentID: agentID, TaskAgentID: agentID, TaskScratchID: scratch.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(writer.Close)
	testWrite(t, filepath.Join(scratch.Dir, "suite", "test_required.py"), []byte("raise RuntimeError('scratch test must be replaced')\n"))
	runRoot, err := os.MkdirTemp(f.runner.runsRoot, "m")
	if err != nil {
		t.Fatal(err)
	}
	captured, err := writer.CaptureForValidation(ctx, runRoot, f.runner.limits.MaterializedBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := captured.Release(); err != nil {
			t.Error(err)
		}
	})
	q := f.attempt.Queued
	return MidTurnAttempt{Captured: captured, ValidationID: uuid.NewV7(), AttemptID: uuid.NewV7(), RunID: uuid.NewV7(), Check: f.attempt.Check, Environment: f.attempt.Environment,
		CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256,
		Deadline: time.Now().Add(15 * time.Minute), StopGrace: 30 * time.Second,
		Bind: func(_ context.Context, facts MidTurnBinding) (ledger.Digest, error) {
			b, err := json.Marshal(facts)
			return sha256.Sum256(b), err
		}}
}

func TestMidTurnUnittestContained(t *testing.T) {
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
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(root, "host-sentinel")
	before := []byte("host-only sentinel\n")
	testWrite(t, sentinel, before)
	path, err := json.Marshal(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`import os
import tempfile
import unittest
from subject import value
class Case(unittest.TestCase):
    def test_a(self):
        self.assertEqual(value, 42)
    def test_b(self):
        fd, name = tempfile.mkstemp()
        os.close(fd)
        try:
            with open(name, "w", encoding="utf-8") as target:
                target.write("temp roundtrip")
            with open(name, encoding="utf-8") as target:
                self.assertEqual(target.read(), "temp roundtrip")
        finally:
            os.unlink(name)
        with open("work-roundtrip", "w", encoding="utf-8") as target:
            target.write("work roundtrip")
        with open("work-roundtrip", encoding="utf-8") as target:
            self.assertEqual(target.read(), "work roundtrip")
        with self.assertRaises(PermissionError):
            with open(%s, "rb") as target:
                target.read()
`, path)
	f := newUnittestFixture(t, pythonFixture.root, pythonFixture.manifest, source, "candidate\n", []string{"Case.test_a", "Case.test_b"}, 64<<20)
	a := captureMidTurnUnittestFixture(t, f)
	startedPID := 0
	result, runErr := f.runner.RunMidTurn(t.Context(), a, MidTurnNotices{Started: func(pid int) { startedPID = pid }})
	t.Cleanup(func() {
		if err := result.Release(); err != nil {
			t.Error(err)
		}
	})
	finish := result.Finish()
	if _, err := finish.Encode(); err != nil {
		t.Fatalf("finish encoding: %v; %+v", err, finish)
	}
	facts, ok := result.MidTurn()
	if !ok {
		t.Fatal("missing native evidence")
	}
	t.Logf("setup=%s execution=%s stop=%s staged_files=%d staged_bytes=%d charged_bytes=%d longest_staged_path=%d cwd_length=%d", facts.Setup, facts.Execution, facts.Stop, facts.StagedFiles, facts.StagedBytes, facts.InputBytes, facts.LongestStagedPath, facts.WorkingDirectoryLength)
	if runErr != nil || finish.Outcome != "passed" || finish.Reason != "required_passed" || finish.Canary.State != "expected_failed" || finish.Canary.ObservedPID != finish.RootPID || finish.RootPID != int64(startedPID) || !finish.ExitKnown || finish.ExitCode == nil || *finish.ExitCode != 1 {
		for _, artifact := range finish.Artifacts {
			if artifact.Kind == "events" || artifact.Kind == "stderr" {
				t.Logf("%s: %s", artifact.Kind, result.Bodies()[artifact.SHA256])
			}
		}
		t.Fatalf("contained finish=%+v error=%v", finish, runErr)
	}
	if len(finish.RequiredResults) != len(a.Check.Inventory) {
		t.Fatalf("required results: %+v", finish.RequiredResults)
	}
	for i, node := range finish.RequiredResults {
		if node.Name != a.Check.Inventory[i].Name || node.Outcome != "passed" {
			t.Fatalf("required node: %+v", node)
		}
	}
	var kinds []string
	var manifest []byte
	for _, artifact := range finish.Artifacts {
		kinds = append(kinds, artifact.Kind)
		if !artifact.Complete {
			t.Fatalf("incomplete artifact: %+v", artifact)
		}
		if artifact.Kind == "manifest" {
			manifest = result.Bodies()[artifact.SHA256]
		}
	}
	if !slices.Equal(kinds, []string{"events", "integrity", "manifest", "overlay", "stderr"}) {
		t.Fatalf("artifacts: %v", kinds)
	}
	var interpreterBytes uint64
	_, err = ledger.LoadFileManifest(bytes.NewReader(pythonFixture.manifest), int64(f.runner.maxFiles), func(file ledger.ValidationFile) error { interpreterBytes += uint64(file.Bytes); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if facts.State != "closed" || facts.RunID == (uuid.UUID{}) || !facts.ReceiptComplete || facts.StagedBytes < interpreterBytes {
		t.Fatalf("native facts: %+v", facts)
	}
	after, err := os.ReadFile(sentinel)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("host sentinel changed: %v", err)
	}
	data, err := json.Marshal(struct {
		Finish     ledger.ValidationAttemptFinished
		Facts      MidTurnFacts
		StartedPID int
		Manifest   json.RawMessage
	}{finish, facts, startedPID, manifest})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("contained evidence=%s", data)
}

func TestMidTurnUnittestCapacity(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testWrite(t, filepath.Join(root, "python.exe"), []byte("not an executable"))
	testWrite(t, filepath.Join(root, "library.zip"), bytes.Repeat([]byte{'x'}, 2<<20))
	manifest, err := pythonManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	f := newUnittestFixture(t, root, manifest, "import unittest\nclass Case(unittest.TestCase):\n    def test_a(self): pass\n", "candidate\n", []string{"Case.test_a"}, 1<<20)
	a := captureMidTurnUnittestFixture(t, f)
	prepared, started := 0, 0
	result, runErr := f.runner.RunMidTurn(t.Context(), a, MidTurnNotices{Prepared: func(context.Context, MidTurnInputs) error { prepared++; return nil }, Started: func(int) { started++ }})
	t.Cleanup(func() {
		if err := result.Release(); err != nil {
			t.Error(err)
		}
	})
	finish := result.Finish()
	facts, ok := result.MidTurn()
	if runErr != ErrNativeCapacity || prepared != 0 || started != 0 || finish.Started || finish.Outcome != "infra_failure" || finish.Canary.State != "not_run" || finish.ClosureProof != "not_started" || !ok || facts.State != "not_started" {
		t.Fatalf("capacity finish=%+v native=%+v prepared=%d started=%d error=%v", finish, facts, prepared, started, runErr)
	}
	t.Logf("capacity outcome=%s reason=%s canary=%s closure=%s native_state=%s error=%v prepared=%d started=%d", finish.Outcome, finish.Reason, finish.Canary.State, finish.ClosureProof, facts.State, runErr, prepared, started)
}

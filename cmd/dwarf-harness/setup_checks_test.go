package main

import (
	"bytes"
	"crypto/sha256"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
)

func TestChecksReviewPython(t *testing.T) {
	t.Parallel()
	workspaceID := uuid.NewV7()
	digest := ledger.Digest(sha256.Sum256([]byte("review fixture")))
	checks, err := (ledger.WorkspaceChecks{
		Format: ledger.WorkspaceChecksFormat, Schema: 1, WorkspaceID: workspaceID, Revision: 1,
		Required: []string{"python_tests"}, Hooks: []ledger.ValidationHook{},
		Checks: []ledger.CheckSpec{{
			CheckID: "python_tests", Adapter: "python-unittest", AdapterVersion: 1,
			ExecutableID: "python", EnvironmentID: "python", Package: ".", WorkingDirectory: ".",
			ImportRoots:      []string{"src", "."},
			DefiningFiles:    []ledger.ValidationFile{{Path: "tests/test_subject.py", Mode: "100644", Bytes: 1, SHA256: digest}},
			Inventory:        []ledger.ValidationInventoryNode{{Package: ".", Name: "tests/test_subject.py::SubjectTests.test_value", Expected: "passed"}},
			Canary:           ledger.ValidationCanarySpec{Protocol: "unittest-fail-v1", PackageName: "unittest", File: "dwarf_canary_v1.py", TestName: "test_dwarf_canary_v1", TemplateKind: "testcase-fail-v1", TemplateSHA256: digest},
			NetworkGrantRefs: []uuid.UUID{}, SecretGrantRefs: []uuid.UUID{}, WallMS: 1000, OutputBytes: 4096, Processes: 1,
		}},
	}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	version := "declared interpreter [build text]"
	environment, err := (ledger.EnvironmentPolicy{
		Format: ledger.EnvironmentPolicyFormat, Schema: 2, WorkspaceID: workspaceID, Revision: 1,
		Environments: []ledger.EnvironmentSpec{{
			EnvironmentID: "python", OS: "windows", Arch: "amd64", ExecutableID: "python",
			ExecutablePath: filepath.ToSlash(filepath.Join(root, "python.exe")), ToolchainRoot: filepath.ToSlash(root),
			ExecutableSHA256: digest, ToolchainVersion: version, ToolchainManifestSHA256: digest, DependencyManifestSHA256: digest,
			LockFiles: []ledger.ValidationFile{{Path: "requirements.lock", Mode: "100644", Bytes: 1, SHA256: digest}},
			Variables: []ledger.ValidationVariable{{Name: "SystemRoot", Value: &root}}, Python: &ledger.PythonEnvironmentSpec{CPUUnits: 1}, MemoryReservationBytes: 1024,
		}},
	}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := writeChecksReview(&output, setup.ReviewDocument{Artifacts: []setup.Artifact{{Data: checks}, {Data: environment}}}); err != nil {
		t.Fatal(err)
	}
	got := output.String()
	for _, field := range []string{"adapter=python-unittest/1", "import_roots=[src .]", "toolchain_version=\"" + version + "\"", "lock_files=[requirements.lock]"} {
		if !strings.Contains(got, field) {
			t.Fatalf("review omitted %s: %s", field, got)
		}
	}
}

package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"uuid"
)

func validationPythonFixture() (WorkspaceChecks, EnvironmentPolicy) {
	checks, policy, _ := validationConfigFixture()
	d := Digest(sha256.Sum256([]byte("Python validation fixture")))
	checks.Checks[0].CheckID = "go_unit"
	checks.Required = []string{"go_unit", "pytest_unit"}
	checks.Checks = append(checks.Checks, CheckSpec{
		CheckID: "pytest_unit", Adapter: "pytest-junit", AdapterVersion: 1,
		ExecutableID: "python", Package: "./tests", WorkingDirectory: ".",
		PytestConfig: "pytest.ini", ImportRoots: []string{"src"},
		DefiningFiles: []ValidationFile{
			{Path: "pytest.ini", Mode: "100644", Bytes: 9, SHA256: d},
			{Path: "tests/conftest.py", Mode: "100644", Bytes: 32, SHA256: d},
			{Path: "tests/test_sample.py", Mode: "100644", Bytes: 128, SHA256: d},
		},
		Inventory: []ValidationInventoryNode{
			{Package: "./tests", Name: "tests/test_sample.py::test_add[1-2]", Expected: "passed"},
			{Package: "./tests", Name: "tests/test_sample.py::test_plain", Expected: "passed"},
		},
		Canary: ValidationCanarySpec{
			Protocol: "pytest-fail-v1", PackageName: "pytest", File: "dwarf_canary_v1.py",
			TestName: "test_dwarf_canary_v1", TemplateKind: "pytest-assert-v1", TemplateSHA256: d,
		},
		EnvironmentID: "python", NetworkGrantRefs: []uuid.UUID{}, SecretGrantRefs: []uuid.UUID{},
		WallMS: 1000, OutputBytes: 4096, Processes: 4,
	})
	systemRoot, example := "C:/fixture/Windows", "fixture"
	policy.Schema = 2
	policy.Environments = append(policy.Environments, EnvironmentSpec{
		EnvironmentID: "python", OS: "windows", Arch: "amd64", ExecutableID: "python",
		ExecutablePath: "C:/fixture/python/python.exe", ExecutableSHA256: d,
		ToolchainVersion: "cpython-fixture-version", ToolchainRoot: "C:/fixture/python",
		ToolchainManifestSHA256: d, DependencyManifestSHA256: d,
		LockFiles: []ValidationFile{{Path: "requirements.lock", Mode: "100644", Bytes: 64, SHA256: d}},
		Variables: []ValidationVariable{
			{Name: "EXAMPLE_HOME", RunPath: "home"},
			{Name: "GOOGLE_EXAMPLE", Value: &example},
			{Name: "SystemRoot", Value: &systemRoot},
		},
		Python:                 &PythonEnvironmentSpec{PytestVersion: "pytest-fixture-version", CPUUnits: 2},
		MemoryReservationBytes: 1048576,
	})
	return checks, policy
}

func TestValidationConfigurationF4_18(t *testing.T) {
	t.Parallel()
	root := filepath.Join("testdata", "f4", "18")
	if *update {
		checks, policy := validationPythonFixture()
		for _, fixture := range []struct {
			name   string
			encode func() (json.RawMessage, error)
		}{
			{"workspace-checks.json", checks.Encode},
			{"environment-policy.json", policy.Encode},
			{"preimages/check.json", checks.Checks[1].CheckPreimage},
			{"preimages/environment.json", policy.Environments[1].EnvironmentPreimage},
			{"preimages/inventory.json", checks.Checks[1].InventoryPreimage},
		} {
			data, err := fixture.encode()
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, filepath.FromSlash(fixture.name))
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	data := read("workspace-checks.json")
	checks, digest, err := LoadWorkspaceChecks(data)
	if err != nil {
		t.Fatal(err)
	}
	back, err := checks.Encode()
	if err != nil || !bytes.Equal(back, data) || digest != Digest(sha256.Sum256(data)) {
		t.Fatalf("workspace checks round-trip: %v", err)
	}
	data = read("environment-policy.json")
	policy, digest, err := LoadEnvironmentPolicy(data)
	if err != nil {
		t.Fatal(err)
	}
	back, err = policy.Encode()
	if err != nil || !bytes.Equal(back, data) || digest != Digest(sha256.Sum256(data)) {
		t.Fatalf("environment policy round-trip: %v", err)
	}
	if got := policy.Environments[0].ValidationCPUUnits(); got != 1 {
		t.Fatalf("Go CPU reservation = %d, want 1", got)
	}
	if got := policy.Environments[1].ValidationCPUUnits(); got != 2 {
		t.Fatalf("Python CPU reservation = %d, want 2", got)
	}
	for _, preimage := range []struct {
		name   string
		encode func() (json.RawMessage, error)
	}{
		{"check", checks.Checks[1].CheckPreimage},
		{"environment", policy.Environments[1].EnvironmentPreimage},
		{"inventory", checks.Checks[1].InventoryPreimage},
	} {
		got, err := preimage.encode()
		if err != nil || !bytes.Equal(got, read("preimages/"+preimage.name+".json")) {
			t.Fatalf("%s preimage differs: %v", preimage.name, err)
		}
	}
}

func TestValidationConfigurationF4_18Refusals(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name        string
		environment bool
		change      func(*WorkspaceChecks, *EnvironmentPolicy)
		want        error
	}{
		{"pytest_config_on_go", false, func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[0].PytestConfig = "go.mod" }, ErrInvalid},
		{"python_with_gomaxprocs", true, func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Environments[1].GOMAXPROCS = 1 }, ErrInvalid},
		{"python_in_schema_1", true, func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Schema = 1 }, ErrInvalid},
		{"inventory_without_separator", false, func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].Inventory[0].Name = "tests/test_sample.py" }, ErrInvalid},
		{"inventory_outside_package", false, func(c *WorkspaceChecks, _ *EnvironmentPolicy) {
			c.Checks[1].Inventory[0].Name = "other/test_sample.py::test_add[1-2]"
		}, ErrInvalid},
		{"inventory_parent", false, func(c *WorkspaceChecks, _ *EnvironmentPolicy) {
			c.Checks[1].Inventory[1].Parent = c.Checks[1].Inventory[0].Name
		}, ErrInvalid},
		{"unpinned_pytest_config", false, func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].PytestConfig = "other.ini" }, ErrInvalid},
		{"empty_python_locks", true, func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Environments[1].LockFiles = []ValidationFile{} }, ErrInvalid},
		{"pythonpath_variable", true, func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Environments[1].Variables[1].Name = "PYTHONPATH" }, ErrInvalid},
		{"unknown_adapter", false, func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].Adapter = "future-adapter" }, ErrUnsupportedValidation},
		{"policy_schema_3", true, func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Schema = 3 }, ErrUnsupportedValidation},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			checks, policy := validationPythonFixture()
			row.change(&checks, &policy)
			var input any = checks
			if row.environment {
				input = policy
			}
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			var decodeErr, encodeErr error
			if row.environment {
				_, _, decodeErr = LoadEnvironmentPolicy(data)
				_, encodeErr = policy.Encode()
			} else {
				_, _, decodeErr = LoadWorkspaceChecks(data)
				_, encodeErr = checks.Encode()
			}
			for _, err := range []error{decodeErr, encodeErr} {
				if !errors.Is(err, row.want) || row.want == ErrUnsupportedValidation && errors.Is(err, ErrInvalid) {
					t.Fatalf("decode=%v encode=%v, want %v", decodeErr, encodeErr, row.want)
				}
			}
		})
	}
}

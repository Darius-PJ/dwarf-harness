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
	checks.Required = []string{"go_unit", "unittest_unit"}
	checks.Checks = append(checks.Checks, CheckSpec{
		CheckID: "unittest_unit", Adapter: "python-unittest", AdapterVersion: 1,
		ExecutableID: "python", Package: "./tests", WorkingDirectory: ".",
		ImportRoots: []string{"src", "."},
		DefiningFiles: []ValidationFile{
			{Path: "tests/__init__.py", Mode: "100644", Bytes: 0, SHA256: d},
			{Path: "tests/test_sample.py", Mode: "100644", Bytes: 128, SHA256: d},
		},
		Inventory: []ValidationInventoryNode{
			{Package: "./tests", Name: "tests/test_sample.py::SampleTest.test_add", Expected: "passed"},
			{Package: "./tests", Name: "tests/test_sample.py::SampleTest.test_plain", Expected: "passed"},
		},
		Canary: ValidationCanarySpec{
			Protocol: "unittest-fail-v1", PackageName: "unittest", File: "dwarf_canary_v1.py",
			TestName: "test_dwarf_canary_v1", TemplateKind: "testcase-fail-v1", TemplateSHA256: d,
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
		LockFiles: []ValidationFile{},
		Variables: []ValidationVariable{
			{Name: "EXAMPLE_HOME", RunPath: "home"},
			{Name: "GOOGLE_EXAMPLE", Value: &example},
			{Name: "SystemRoot", Value: &systemRoot},
		},
		Python:                 &PythonEnvironmentSpec{CPUUnits: 2},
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
	for i, wantMethod := range []string{"test_add", "test_plain"} {
		check := checks.Checks[1]
		file, module, class, method, ok := UnittestNode(check.Inventory[i].Name, check.ImportRoots)
		if !ok || file != "tests/test_sample.py" || module != "tests.test_sample" || class != "SampleTest" || method != wantMethod {
			t.Fatalf("node %q split = (%q, %q, %q, %q, %v)", check.Inventory[i].Name, file, module, class, method, ok)
		}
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
		wire        func([]byte) []byte
		want        error
	}{
		{
			name: "import_roots_on_go", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[0].ImportRoots = []string{"."} },
		},
		{
			name: "missing_import_roots", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].ImportRoots = nil },
		},
		{
			name: "case_colliding_import_roots", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].ImportRoots = []string{"src", "Src", "."} },
		},
		{
			name: "pytest_config_member", want: ErrInvalid,
			wire: func(data []byte) []byte {
				return bytes.Replace(data, []byte(`"adapter":"python-unittest"`), []byte(`"pytest_config":"pytest.ini","adapter":"python-unittest"`), 1)
			},
		},
		{
			name: "inventory_without_separator", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].Inventory[0].Name = "tests/test_sample.py" },
		},
		{
			name: "suffix_without_class", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) {
				c.Checks[1].Inventory[0].Name = "tests/test_sample.py::SampleTest"
			},
		},
		{
			name: "inventory_file_unpinned", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) {
				c.Checks[1].DefiningFiles = c.Checks[1].DefiningFiles[:1]
			},
		},
		{
			name: "inventory_without_import_root", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].ImportRoots = []string{"src"} },
		},
		{
			name: "module_path_not_identifier", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) {
				c.Checks[1].DefiningFiles[1].Path = "tests/test-sample.py"
				c.Checks[1].Inventory[0].Name = "tests/test-sample.py::SampleTest.test_add"
				c.Checks[1].Inventory[1].Name = "tests/test-sample.py::SampleTest.test_plain"
			},
		},
		{
			name: "inventory_parent", want: ErrInvalid,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) {
				c.Checks[1].Inventory[1].Parent = c.Checks[1].Inventory[0].Name
			},
		},
		{
			name: "python_with_gomaxprocs", environment: true, want: ErrInvalid,
			change: func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Environments[1].GOMAXPROCS = 1 },
		},
		{
			name: "pytest_version_member", environment: true, want: ErrInvalid,
			wire: func(data []byte) []byte {
				return bytes.Replace(data, []byte(`"python":{`), []byte(`"python":{"pytest_version":"pytest-fixture-version",`), 1)
			},
		},
		{
			name: "python_in_schema_1", environment: true, want: ErrInvalid,
			change: func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Schema = 1 },
		},
		{
			name: "pythonpath_variable", environment: true, want: ErrInvalid,
			change: func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Environments[1].Variables[1].Name = "PYTHONPATH" },
		},
		{
			name: "pytest_adapter", want: ErrUnsupportedValidation,
			change: func(c *WorkspaceChecks, _ *EnvironmentPolicy) { c.Checks[1].Adapter = "pytest-junit" },
		},
		{
			name: "policy_schema_3", environment: true, want: ErrUnsupportedValidation,
			change: func(_ *WorkspaceChecks, p *EnvironmentPolicy) { p.Schema = 3 },
		},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			checks, policy := validationPythonFixture()
			if row.change != nil {
				row.change(&checks, &policy)
			}
			var input any = checks
			if row.environment {
				input = policy
			}
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			if row.wire != nil {
				data = row.wire(data)
			}
			var decodeErr error
			if row.environment {
				_, _, decodeErr = LoadEnvironmentPolicy(data)
			} else {
				_, _, decodeErr = LoadWorkspaceChecks(data)
			}
			if !errors.Is(decodeErr, row.want) || row.want == ErrUnsupportedValidation && errors.Is(decodeErr, ErrInvalid) {
				t.Fatalf("decode=%v, want %v", decodeErr, row.want)
			}
			if row.wire == nil {
				var encodeErr error
				if row.environment {
					_, encodeErr = policy.Encode()
				} else {
					_, encodeErr = checks.Encode()
				}
				if !errors.Is(encodeErr, row.want) || row.want == ErrUnsupportedValidation && errors.Is(encodeErr, ErrInvalid) {
					t.Fatalf("encode=%v, want %v", encodeErr, row.want)
				}
			}
		})
	}
}

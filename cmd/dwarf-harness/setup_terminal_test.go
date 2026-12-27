package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
)

func terminalChecks(t *testing.T, h *setupCLI) {
	t.Helper()
	for _, name := range []string{"GIT_CONFIG_SYSTEM", "GIT_CONFIG_GLOBAL"} {
		t.Setenv(name, os.DevNull)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_COUNT"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(h.root, "repository")
	git := func(args ...string) {
		t.Helper()
		command := exec.Command("git", args...)
		command.Dir = h.root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("Git %v: %s", err, output)
		}
	}
	git("init", "--initial-branch=main", repo)
	git("-C", repo, "config", "core.autocrlf", "false")
	mod := []byte("module example.test/unit\n\ngo 1.27\n")
	setupWrite(t, filepath.Join(repo, "go.mod"), mod)
	git("-C", repo, "add", "go.mod")
	git("-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false", "commit", "-m", "base")
	git("-C", repo, "checkout", "--detach")
	doc := h.apply(t, h.review(t, "workspace register", map[string]any{"repository": repo}))
	var id uuid.UUID
	state, _ := h.snapshot(t)
	for _, receipt := range state.Receipts() {
		if receipt.CommandID == doc.Steps[0].CommandID {
			id = receipt.Target.ID
		}
	}
	root := filepath.Join(h.root, "manifest-root")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	setupWrite(t, filepath.Join(root, "go.mod"), mod)
	manifest := filepath.Join(h.root, "manifest.json")
	if code, output := h.command(t, "checks", "manifest", "--root", root, "--out", manifest, "--json"); code != 0 {
		t.Fatalf("manifest exit=%d %s", code, output)
	}
	manifestRaw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestHash, err := ledger.LoadFileManifest(bytes.NewReader(manifestRaw), setup.MaxManifestRows, func(ledger.ValidationFile) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	template, err := validation.CanaryTemplate("go-test-json", 1)
	if err != nil {
		t.Fatal(err)
	}
	file := ledger.ValidationFile{Path: "go.mod", Mode: "100644", Bytes: int64(len(mod)), SHA256: ledger.Digest(sha256.Sum256(mod))}
	checks := ledger.WorkspaceChecks{Format: ledger.WorkspaceChecksFormat, Schema: 1, WorkspaceID: id, Revision: 1, Required: []string{"unit"}, Checks: []ledger.CheckSpec{{CheckID: "unit", Adapter: "go-test-json", AdapterVersion: 1, ExecutableID: "go", Package: ".", WorkingDirectory: ".", DefiningFiles: []ledger.ValidationFile{file}, Inventory: []ledger.ValidationInventoryNode{{Package: "example.test/unit", Name: "TestUnit", Expected: "passed"}}, Canary: ledger.ValidationCanarySpec{Protocol: "go-fail-v1", PackageName: "unit", File: "dwarf_canary_v1_test.go", TestName: "TestDwarfCanaryV1", TemplateKind: "testing-error-v1", TemplateSHA256: ledger.Digest(sha256.Sum256(template))}, EnvironmentID: "go", NetworkGrantRefs: []uuid.UUID{}, SecretGrantRefs: []uuid.UUID{}, WallMS: 1000, OutputBytes: 4096, Processes: 4}}, Hooks: []ledger.ValidationHook{}}
	variables := []ledger.ValidationVariable{}
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		variables = append(variables, ledger.ValidationVariable{Name: "SystemRoot", Value: &root})
	}
	environments := ledger.EnvironmentPolicy{Format: ledger.EnvironmentPolicyFormat, Schema: 1, WorkspaceID: id, Revision: 1, Environments: []ledger.EnvironmentSpec{{EnvironmentID: "go", OS: runtime.GOOS, Arch: runtime.GOARCH, ExecutableID: "go", ExecutablePath: filepath.ToSlash(filepath.Join(root, "go")), ExecutableSHA256: file.SHA256, ToolchainVersion: runtime.Version(), ToolchainRoot: filepath.ToSlash(root), ToolchainManifestSHA256: manifestHash, DependencyManifestSHA256: manifestHash, LockFiles: []ledger.ValidationFile{file}, Variables: variables, GOMAXPROCS: 1, MemoryReservationBytes: 1 << 20}}}
	checksRaw, err := checks.Encode()
	if err != nil {
		t.Fatal(err)
	}
	environmentRaw, err := environments.Encode()
	if err != nil {
		t.Fatal(err)
	}
	setupWrite(t, filepath.Join(h.root, "checks.json"), checksRaw)
	setupWrite(t, filepath.Join(h.root, "environment.json"), environmentRaw)
	law, err := filepath.Abs("../../contract/law/testdata/law/v1/minimal.json")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := filepath.Abs("../../contract/law/testdata/validation-policy/v1/policy.json")
	if err != nil {
		t.Fatal(err)
	}
	h.apply(t, h.review(t, "checks set", setup.ChecksInput{FieldLawFile: law, ValidationPolicyFile: policy, Workspaces: []setup.ChecksWorkspaceInput{{WorkspaceID: id, ChecksFile: "checks.json", EnvironmentFile: "environment.json", DefiningRoot: repo, ManifestFiles: []string{manifest}}}, Schedule: setup.ChecksSchedule{Mode: "immediate"}}))
}

func terminalAuthority(t *testing.T, h *setupCLI, name, title string, settings ledger.SetupContextArguments) {
	t.Helper()
	selector := name + "/" + title
	limits := ledger.Capacity{TurnSlots: 2, LocalSlots: 2, BufferBytes: 1 << 30, LocalUnits: 1000, MaxOperationBytes: 1 << 20}
	for _, scope := range []map[string]any{{"kind": "colony"}, {"kind": "agent", "id": name}} {
		h.apply(t, h.review(t, "capacity set", map[string]any{"scope": scope, "limits": limits}, "--agent", name))
	}
	paid := []map[string]any{{"kind": "colony"}, {"kind": "agent", "id": name}, {"kind": "credential", "id": settings.CredentialScopeID}}
	for _, operation := range []string{"turn.start", "private.read", "private.write", "model.call"} {
		slots := []string{}
		if operation == "private.read" || operation == "private.write" {
			slots = []string{"continuation", "handoff", "memory", "transcript"}
		}
		resource := map[string]any{"kind": "context", "binding": map[string]any{"agent_id": name, "context_id": title}, "scope": "context", "slots": slots}
		class := "private"
		if operation == "model.call" {
			resource = map[string]any{"kind": "external", "resource_key": "paid-route/" + settings.RouteID.String()}
			class = "external"
		}
		spec := map[string]any{"grantee": selector, "operations": []string{operation}, "resources": []any{resource}, "data_class": class, "recipients": []string{selector}, "limits": limits, "delegation_depth": 0, "lifetime": "until_revoked"}
		doc := h.apply(t, h.review(t, "grant issue", map[string]any{"spec": spec}, "--context", selector))
		if operation == "model.call" {
			paid = append(paid, map[string]any{"kind": "grant", "id": doc.Steps[0].Target.ID})
		}
	}
	resource := map[string]any{"kind": "context", "binding": selector, "scope": "agent", "slots": []string{"instructions", "memory"}}
	h.apply(t, h.review(t, "grant issue", map[string]any{"spec": map[string]any{"grantee": selector, "operations": []string{"private.read"}, "resources": []any{resource}, "data_class": "private", "recipients": []string{selector}, "limits": limits, "delegation_depth": 0, "lifetime": "until_revoked"}}, "--agent", name, "--context", selector))
	if task := settings.TaskBinding; task != nil {
		resource := map[string]any{"kind": "task", "task_id": task.TaskID}
		h.apply(t, h.review(t, "grant issue", map[string]any{"spec": map[string]any{"grantee": selector, "operations": []string{"task.start"}, "resources": []any{resource}, "data_class": "task", "recipients": []string{selector}, "limits": limits, "delegation_depth": 0, "lifetime": "until_revoked", "task_binding": task}}, "--context", selector))
	}
	for _, scope := range paid {
		h.apply(t, h.review(t, "spend set", map[string]any{"scope": scope, "enabled": true, "mode": "finite", "usd": "1.000000", "period_kind": "lifetime"}, "--context", selector))
	}
}

const terminalHostSettings = `{
  "schema": 1,
  "validation_capacity": {
    "lanes": 1, "queued_jobs": 4, "jobs_per_pair": 2,
    "materialized_bytes": 2097152, "output_bytes": 131072,
    "memory_bytes": 536870912, "processes": 4, "cpu_units": 2,
    "per_job": {"materialized_bytes":1048576,"output_bytes":65536,"memory_bytes":268435456,"processes":2,"cpu_units":1},
    "incident_executions": 12,
    "mid_turn_checks": {"max_runs_per_turn": 1, "total_ms": 30000, "stop_grace_ms": 1000}
  }
}
`

func TestSetupTerminalOnly(t *testing.T) {
	h := newSetupCLI(t)
	if code, output := h.command(t, "doctor", "--json"); code != 1 {
		t.Fatalf("empty doctor exit=%d %s", code, output)
	}
	if code, output := h.start(t); code == 0 || !strings.Contains(output, "setup_required") {
		t.Fatalf("empty startup exit=%d %s", code, output)
	}
	stray := filepath.Join(h.root, "stray-origin.json")
	setupWrite(t, stray, []byte(`{"origin":"Scout"}`))
	code, output := h.command(t, "colony", "create", "--input", stray, "--review-out", filepath.Join(h.root, "stray.review.json"), "--json")
	var refusal setup.Failure
	if err := terminal.DecodeObject([]byte(output), setup.MaxReviewBytes, &refusal); err != nil || code != 2 || refusal.Code != "review_invalid" || refusal.Path != "origin" {
		t.Fatalf("stray origin was not refused: %s; %v", output, err)
	}

	hostSettings := []byte(terminalHostSettings)
	settingsPath := filepath.Join(h.root, "host-settings.json")
	setupWrite(t, settingsPath, hostSettings)
	startupInput := map[string]any{"expected_revision": 0, "settings_file": "host-settings.json"}
	startup := h.review(t, "startup set", startupInput)
	stale := h.review(t, "startup set", startupInput)
	initial, _ := h.snapshot(t)
	setupWrite(t, settingsPath, bytes.Replace(hostSettings, []byte(`"lanes": 1`), []byte(`"lanes": 0`), 1))
	invalidInput := filepath.Join(h.root, "invalid-startup.json")
	setupWrite(t, invalidInput, setupJSON(t, startupInput))
	code, output = h.command(t, "startup", "set", "--input", invalidInput, "--review-out", filepath.Join(h.root, "invalid-startup.review.json"), "--json")
	if err := terminal.DecodeObject([]byte(output), setup.MaxReviewBytes, &refusal); err != nil || code != 2 || refusal.Code != "review_invalid" || refusal.Path != "validation_capacity.lanes" {
		t.Fatalf("capacity refusal omitted the member: %s; %v", output, err)
	}
	unchanged, _ := h.snapshot(t)
	if unchanged.ThroughSequence != initial.ThroughSequence {
		t.Fatal("invalid capacity appended a record")
	}
	// Apply the reviewed bytes, not the now-invalid external document.
	h.apply(t, startup)
	applied, _ := h.snapshot(t)
	if applied.StartupRevision != 1 || applied.Startup == nil || applied.Startup.SettingsSHA256 != ledger.Digest(sha256.Sum256(hostSettings)) || applied.Startup.SettingsBytes != int64(len(hostSettings)) {
		t.Fatal("startup did not retain the exact approved document at revision 1")
	}
	h.apply(t, startup)
	staleDoc := setupDocument(t, stale)
	code, output = h.command(t, "startup", "set", "--apply", stale, "--approve", staleDoc.ReviewSHA256.String(), "--json")
	if err := terminal.DecodeObject([]byte(output), setup.MaxReviewBytes, &refusal); err != nil || code == 0 || refusal.Code != "stale_revision" {
		t.Fatalf("stale startup revision was not refused: %s; %v", output, err)
	}
	unchanged, _ = h.snapshot(t)
	if unchanged.ThroughSequence != applied.ThroughSequence {
		t.Fatal("startup retry or stale revision appended a record")
	}
	_, output = h.command(t, "doctor", "--json")
	var report setup.DoctorReport
	if err := terminal.DecodeObject([]byte(output), setup.MaxReviewBytes, &report); err != nil {
		t.Fatal(err)
	}
	foundCapacity := false
	for _, finding := range report.Findings {
		if finding.Code == "validation_capacity_configured" && finding.Revision == 1 && finding.Capacity != nil && finding.Capacity.Validation != nil {
			capacity := finding.Capacity.Validation
			foundCapacity = capacity.Lanes == 1 && capacity.QueuedJobs == 4 && capacity.JobsPerPair == 2 && capacity.MaterializedBytes == 2097152 && capacity.OutputBytes == 131072 && capacity.MemoryBytes == 536870912 && capacity.Processes == 4 && capacity.CPUUnits == 2 && capacity.PerJob.MaterializedBytes == 1048576 && capacity.PerJob.OutputBytes == 65536 && capacity.PerJob.MemoryBytes == 268435456 && capacity.PerJob.Processes == 2 && capacity.PerJob.CPUUnits == 1 && capacity.IncidentExecutions != nil && *capacity.IncidentExecutions == 12
		}
	}
	if !foundCapacity {
		t.Fatalf("doctor omitted the configured startup capacity: %s", output)
	}
	terminalChecks(t, h)
	setupWrite(t, filepath.Join(h.root, "profile.json"), setupProfile(t))
	source := "DWARF_TERMINAL_ONLY_" + strings.ReplaceAll(uuid.NewV7().String(), "-", "_")
	t.Setenv(source, "synthetic-terminal-only-source")
	for _, name := range []string{"Scout", "Builder"} {
		_, general := h.agent(t, name)
		doc := h.apply(t, h.review(t, "context create", map[string]any{"title": "Work", "max_output_tokens": 64}, "--agent", name))
		var work ledger.SetupContextArguments
		if err := terminal.DecodeObject(doc.Steps[1].Arguments, setup.MaxReviewBytes, &work); err != nil {
			t.Fatal(err)
		}
		h.apply(t, h.review(t, "task create", map[string]any{"description_base64": []byte("Synthetic setup task; no execution."), "acceptance_sha256": ledger.Digest(sha256.Sum256([]byte("synthetic acceptance"))), "dependencies": []uuid.UUID{}, "audience": []string{name}}, "--context", name+"/Work"))
		for _, entry := range []struct {
			title    string
			settings ledger.SetupContextArguments
		}{{"General work", general}, {"Work", work}} {
			selector := name + "/" + entry.title
			h.apply(t, h.review(t, "route set", map[string]any{"enabled": true, "profile_file": "profile.json"}, "--context", selector))
			h.apply(t, h.review(t, "credential bind", map[string]any{"provider": "anthropic", "source_kind": "environment", "source_locator": source}, "--context", selector))
			terminalAuthority(t, h, name, entry.title, entry.settings)
		}
	}
	code, output = h.command(t, "doctor", "--json")
	if err := terminal.DecodeObject([]byte(output), setup.MaxReviewBytes, &report); err != nil || code != 1 {
		t.Fatalf("unstarted tasks doctor exit=%d %s; %v", code, output, err)
	}
	waiting, _ := h.snapshot(t)
	unstarted := map[uuid.UUID]int{}
	for _, finding := range report.Findings {
		if finding.Severity != "error" {
			continue
		}
		if finding.Code != "task_not_started" || finding.Member != "task_readiness" || finding.FixCommand != "task start" {
			t.Fatalf("unexpected unstarted-task finding: %+v", finding)
		}
		unstarted[finding.TargetID]++
	}
	for _, c := range waiting.Contexts {
		want := 0
		if c.Settings.TaskBinding != nil {
			want = 1
		}
		if unstarted[c.ContextID] != want {
			t.Fatalf("context %s has %d task-not-started findings, want %d", c.ContextID, unstarted[c.ContextID], want)
		}
		delete(unstarted, c.ContextID)
	}
	if len(unstarted) != 0 {
		t.Fatalf("task findings name unknown contexts: %+v", unstarted)
	}
	for _, name := range []string{"Scout", "Builder"} {
		review := h.review(t, "task start", map[string]any{}, "--context", name+"/Work")
		doc := setupDocument(t, review)
		args := []string{"task", "start", "--apply", review, "--approve", doc.ReviewSHA256.String(), "--json"}
		code, output := h.command(t, args...)
		if code != 0 {
			t.Fatalf("task start exit=%d %s", code, output)
		}
		if name == "Scout" {
			before, _ := h.snapshot(t)
			code, duplicate := h.command(t, args...)
			after, _ := h.snapshot(t)
			if code != 0 || duplicate != output || before.ThroughSequence != after.ThroughSequence {
				t.Fatalf("task-start retry changed the receipt or ledger: exit=%d %s", code, duplicate)
			}
		}
	}
	if code, output := h.command(t, "doctor", "--json"); code != 0 {
		t.Fatalf("complete doctor exit=%d %s", code, output)
	}
	before, snapshot := h.snapshot(t)
	if len(before.Contexts) != 4 || len(snapshot.Routes) != 4 || len(snapshot.Credentials) != 4 {
		t.Fatalf("setup entity counts: contexts=%d routes=%d credentials=%d", len(before.Contexts), len(snapshot.Routes), len(snapshot.Credentials))
	}
	var commands strings.Builder
	for _, c := range before.Contexts {
		fmt.Fprintf(&commands, "/context %s %s\n", c.AgentID, c.ContextID)
	}
	commands.WriteString("/quit\n")
	inputPath := filepath.Join(h.root, "terminal-input")
	setupWrite(t, inputPath, []byte(commands.String()))
	for range 2 {
		input, err := os.Open(inputPath)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		inv, err := chooseRole([]string{"--terminal-format=log", "--colony-dir", h.colony})
		if err != nil {
			t.Fatal(err)
		}
		code := compositionRun(inv, input, &out)
		if err := input.Close(); err != nil {
			t.Fatal(err)
		}
		if code != 0 {
			t.Fatalf("terminal exit=%d %s", code, out.String())
		}
		if strings.Contains(out.String(), "validation_disabled") {
			t.Fatal("managed startup ignored the configured validation capacity")
		}
		for _, c := range before.Contexts {
			found := false
			for _, line := range strings.Split(out.String(), "\n") {
				if strings.Contains(line, "selected") && strings.Contains(line, c.AgentID.String()[28:]) && strings.Contains(line, c.ContextID.String()[28:]) {
					found = true
				}
			}
			if !found {
				t.Fatalf("context not selected: %s %s", c.ContextID, out.String())
			}
		}
		after, _ := h.snapshot(t)
		if !reflect.DeepEqual(before.Contexts, after.Contexts) {
			t.Fatal("restart changed configured identities")
		}
	}
}

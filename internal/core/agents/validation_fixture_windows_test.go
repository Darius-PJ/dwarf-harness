package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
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
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type validationFixture struct {
	*turnFixture
	registered  workspace.Workspace
	capacity    workspace.CapacityProfile
	checks      ledger.WorkspaceChecks
	environment ledger.EnvironmentPolicy
}

func newValidationFixture(t *testing.T, sources []string, hook bool, handler http.HandlerFunc) *validationFixture {
	t.Helper()
	if handler == nil {
		handler = func(w http.ResponseWriter, r *http.Request) {
			t.Error("validation called a provider")
			http.Error(w, "unexpected", 500)
		}
	}
	return validationFixtureForTurn(t, newTurnFixture(t, "anthropic", handler, nil), sources, hook)
}

func validationFixtureForTurn(t *testing.T, turn *turnFixture, sources []string, hook bool) *validationFixture {
	t.Helper()
	if err := turn.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	root := testRoot(t)
	mod := []byte("module example.test/check\n\ngo 1.27.0\n")
	writeTestFile(t, filepath.Join(root, "go.mod"), mod)
	writeTestFile(t, filepath.Join(root, "subject.go"), []byte("package check\n"))
	for _, args := range [][]string{{"init", "-b", "main"}, {"config", "core.autocrlf", "false"}, {"add", "--all"}, {"-c", "user.name=Validation Test", "-c", "user.email=validation@example.invalid", "-c", "commit.gpgsign=false", "commit", "-m", "base"}, {"checkout", "--detach"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture git %v: %v %s", args, err, output)
		}
	}
	capacity := workspace.ProvisionalCapacityProfile()
	capacity.Validation = &workspace.ValidationCapacity{Lanes: 1, QueuedJobs: 1, JobsPerPair: 1, MaterializedBytes: 1 << 24, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2, PerJob: workspace.ValidationResources{MaterializedBytes: 1 << 24, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2}}
	ws, _, err := workspace.Open(t.Context(), turn.store, turn.root, workspace.Config{Capacity: &capacity})
	if err != nil {
		t.Fatal(err)
	}
	turn.workspace = ws
	t.Cleanup(func() { _ = turn.service.Close(); _ = turn.workspace.Close() })
	proposal, err := workspace.Inspect(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := ws.Register(t.Context(), proposal)
	if err != nil {
		t.Fatal(err)
	}
	f := &validationFixture{turnFixture: turn, registered: registered, capacity: capacity}
	publish := func(raw []byte) ledger.Digest {
		t.Helper()
		digest, _, err := f.store.PublishBody(t.Context(), bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	toolchain, manifest, executable := validationPinnedToolchain(t)
	deps, err := (ledger.FileManifest{Format: ledger.FileManifestFormat, Schema: 1, Files: []ledger.ValidationFile{}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	depsHash := publish(deps)
	if err := os.MkdirAll(filepath.Join(f.root, "validation", "dependencies", depsHash.String()[:16]), 0700); err != nil {
		t.Fatal(err)
	}
	systemRoot := os.Getenv("SystemRoot")
	f.environment = ledger.EnvironmentPolicy{Format: ledger.EnvironmentPolicyFormat, Schema: 1, WorkspaceID: registered.ID, Revision: 1, Environments: []ledger.EnvironmentSpec{{EnvironmentID: "go", OS: runtime.GOOS, Arch: runtime.GOARCH, ExecutableID: "go", ExecutablePath: filepath.ToSlash(filepath.Join(toolchain, "bin", "go.exe")), ExecutableSHA256: executable, ToolchainVersion: runtime.Version(), ToolchainRoot: filepath.ToSlash(toolchain), ToolchainManifestSHA256: publish(manifest), DependencyManifestSHA256: depsHash, LockFiles: []ledger.ValidationFile{{Path: "go.mod", Mode: "100644", Bytes: int64(len(mod)), SHA256: ledger.Digest(sha256.Sum256(mod))}}, Variables: []ledger.ValidationVariable{{Name: "SystemRoot", Value: &systemRoot}}, GOMAXPROCS: 2, MemoryReservationBytes: 1 << 30}}}
	f.checks = ledger.WorkspaceChecks{Format: ledger.WorkspaceChecksFormat, Schema: 1, WorkspaceID: registered.ID, Revision: 1, Required: []string{}, Checks: []ledger.CheckSpec{}, Hooks: []ledger.ValidationHook{}}
	if hook {
		f.checks.Hooks = append(f.checks.Hooks, ledger.ValidationHook{HookID: "after_write", Event: "observation.committed"})
	}
	template, err := validation.CanaryTemplate("go-test-json", 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, source := range sources {
		id := []string{"first", "second"}[i]
		raw := []byte(source)
		f.checks.Required = append(f.checks.Required, id)
		f.checks.Checks = append(f.checks.Checks, ledger.CheckSpec{CheckID: id, Adapter: "go-test-json", AdapterVersion: 1, ExecutableID: "go", Package: ".", WorkingDirectory: ".", DefiningFiles: []ledger.ValidationFile{{Path: "required_test.go", Mode: "100644", Bytes: int64(len(raw)), SHA256: publish(raw)}}, Inventory: []ledger.ValidationInventoryNode{{Package: "example.test/check", Name: "TestRequired", Expected: "passed"}}, Canary: ledger.ValidationCanarySpec{Protocol: "go-fail-v1", PackageName: "check", File: "dwarf_canary_v1_test.go", TestName: "TestDwarfCanaryV1", TemplateKind: "testing-error-v1", TemplateSHA256: publish(template)}, EnvironmentID: "go", NetworkGrantRefs: []uuid.UUID{}, SecretGrantRefs: []uuid.UUID{}, WallMS: 900000, OutputBytes: 4 << 20, Processes: 64})
	}
	return f
}

func (f *validationFixture) observe(t *testing.T, origin ledger.Origin) workspace.Observation {
	t.Helper()
	scratch, err := f.workspace.Scratch(t.Context(), origin.ContextID, f.registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := f.workspace.BeginWrite(t.Context(), workspace.WriteBinding{WriterID: uuid.NewV7(), ContextID: origin.ContextID, AgentID: origin.AgentID, TaskAgentID: origin.AgentID, TaskScratchID: scratch.ID})
	if err != nil {
		t.Fatal(err)
	}
	observed, err := writer.CommitObserved(t.Context())
	writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	return observed
}

func (f *validationFixture) attach(t *testing.T, enabled bool) {
	t.Helper()
	capacity := f.capacity
	if !enabled {
		capacity.Validation = nil
	}
	if err := f.service.AttachValidations(t.Context(), ValidationOptions{Workspace: f.workspace, Capacity: &capacity, SeedRoot: validationSeedRoot(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ReconcileValidations(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.enable(t)
}

func validationCommand(contextID uuid.UUID, operation string, arguments any) session.Command {
	return session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: contextID, Operation: operation, Arguments: arguments}
}

func validationWait(t *testing.T, f *validationFixture, id uuid.UUID) session.ValidationView {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	for {
		result, err := f.view.Do(ctx, validationCommand(f.origin.ContextID, "validation.status", session.ValidationStatus{ValidationID: id}))
		if err != nil {
			t.Fatal(err)
		}
		view := result.Data.(session.ValidationView)
		if slices.Contains([]string{"finished", "cancelled", "interrupted", "unavailable"}, view.State) {
			return view
		}
		f.service.mu.Lock()
		live := f.service.validation.live[id]
		ended := f.service.p.validation.requests[id].ending != nil
		f.service.mu.Unlock()
		if live == nil {
			if ended {
				// Completion may have committed after the status read.
				continue
			}
			t.Fatalf("nonterminal request lost its reservation: %+v", view)
		}
		select {
		case <-live.done:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func validationJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f *validationFixture) activate(t *testing.T, policyFiles ...string) {
	t.Helper()
	// Set the active-policy precondition in place of Core's activation switch.
	artifacts := map[ledger.Digest][]byte{}
	add := func(raw []byte) ledger.Digest {
		digest := ledger.Digest(sha256.Sum256(raw))
		artifacts[digest] = raw
		return digest
	}
	checks, err := f.checks.Encode()
	if err != nil {
		t.Fatal(err)
	}
	environments, err := f.environment.Encode()
	if err != nil {
		t.Fatal(err)
	}
	// By default, two observations distinguish F2 from a flaky F1:
	// (1/20)^2 < 1-99/100, whereas one observation is insufficient.
	policyFile := "testdata/validation-policy.json"
	if len(policyFiles) != 0 {
		policyFile = policyFiles[0]
	}
	target := workspace.ActivationTarget{
		FieldLawSHA256:       add(readTestFile(t, "../../../contract/law/testdata/law/v1/minimal.json")),
		ValidationPolicyHash: add(readTestFile(t, policyFile)),
		WorkspacePolicies:    []ledger.WorkspacePolicy{{WorkspaceID: f.registered.ID, CheckPolicyHash: add(checks), EnvironmentPolicyHash: add(environments)}},
	}
	current, activeErr := f.workspace.ActivePolicy(t.Context(), ledger.ActorOwner)
	if activeErr != nil {
		unavailable, ok := activeErr.(*workspace.UnavailableError)
		if !ok || unavailable.Reason != "no_active_policy" {
			t.Fatal(activeErr)
		}
	}
	request := workspace.ActivationRequest{RequestID: uuid.NewV7(), OwnerApprovalID: uuid.NewV7(), Actor: ledger.ActorOwner, Target: target, ExpectedActiveRecordHash: current.RecordHash, Schedule: workspace.ActivationSchedule{Mode: ledger.ScheduleImmediate}, Artifacts: artifacts}
	state, err := f.workspace.RequestActivation(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixNano()
	hold, err := (ledger.PolicyActivationHoldChanged{RequestID: request.RequestID, ActivationRequestRecordHash: state.RequestRecordHash, Hold: ledger.HoldDue, ObservedUTCNS: now}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypePolicyActivationHoldChanged, TypeVersion: 1, Actor: ledger.ActorCore, Payload: hold}}); err != nil {
		t.Fatal(err)
	}
	active, err := (ledger.PolicyActivated{ActivationID: request.RequestID, Epoch: int64(current.Epoch + 1), FieldLawSHA256: target.FieldLawSHA256, ValidationPolicyHash: target.ValidationPolicyHash, WorkspacePolicies: target.WorkspacePolicies, OwnerApprovalID: request.OwnerApprovalID, ActivationRequestRecordHash: state.RequestRecordHash, ExpectedActiveRecordHash: current.RecordHash, NotBeforeUTCNS: state.NotBeforeUTCNS, EffectiveUTCNS: now}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	refs := []ledger.Digest{}
	for digest := range artifacts {
		refs = append(refs, digest)
	}
	slices.SortFunc(refs, func(a, b ledger.Digest) int { return bytes.Compare(a[:], b[:]) })
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypePolicyActivated, TypeVersion: 1, Actor: ledger.ActorCore, BodyRefs: refs, Payload: active}}); err != nil {
		t.Fatal(err)
	}
	f.workspace, _, err = workspace.Open(t.Context(), f.store, f.root, workspace.Config{Capacity: &f.capacity})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.workspace.ActivePolicy(t.Context(), ledger.ActorOwner); err != nil {
		t.Fatal(err)
	}
}

func validationTerminal(t *testing.T, f *validationFixture) *terminalHarness {
	t.Helper()
	h := runTerminal(t, []terminal.Agent{{AgentID: f.origin.AgentID, Session: f.terminalView(t, bindingOf(f.origin)), Contexts: []terminal.Context{{ContextID: f.origin.ContextID, Title: "General work"}}}}, false)
	h.wait(t, 0, "ready")
	return h
}

func validationTerminalID(t *testing.T, line string) uuid.UUID {
	t.Helper()
	for _, field := range strings.Fields(line) {
		if strings.HasPrefix(field, "id=") {
			id, err := uuid.Parse(strings.TrimPrefix(field, "id="))
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
	}
	t.Fatal("validation line lacks its request identity")
	return uuid.UUID{}
}

package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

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
		v := &validationToolchain
		cmd := exec.CommandContext(t.Context(), "go", "env", "GOROOT")
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "CGO_ENABLED=0")
		output, err := cmd.Output()
		if err != nil {
			v.err = err
			return
		}
		v.root, v.err = filepath.EvalSymlinks(strings.TrimSpace(string(output)))
		if v.err != nil {
			return
		}
		files := []ledger.ValidationFile{}
		v.err = filepath.WalkDir(v.root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fs.ErrInvalid
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(v.root, path)
			if err != nil {
				return err
			}
			digest := ledger.Digest(sha256.Sum256(raw))
			files = append(files, ledger.ValidationFile{Path: filepath.ToSlash(relative), Mode: "100644", Bytes: int64(len(raw)), SHA256: digest})
			if filepath.ToSlash(relative) == "bin/go.exe" {
				v.executable = digest
			}
			return nil
		})
		if v.err != nil {
			return
		}
		slices.SortFunc(files, func(a, b ledger.ValidationFile) int { return bytes.Compare([]byte(a.Path), []byte(b.Path)) })
		v.manifest, v.err = (ledger.FileManifest{Format: ledger.FileManifestFormat, Schema: 1, Files: files}).Encode()
	})
	if validationToolchain.err != nil {
		t.Fatal(validationToolchain.err)
	}
	return validationToolchain.root, validationToolchain.manifest, validationToolchain.executable
}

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
	turn := newTurnFixture(t, "anthropic", handler, nil)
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
	for i, source := range sources {
		id := []string{"first", "second"}[i]
		raw := []byte(source)
		f.checks.Required = append(f.checks.Required, id)
		f.checks.Checks = append(f.checks.Checks, ledger.CheckSpec{CheckID: id, Adapter: "go-test-json", AdapterVersion: 1, ExecutableID: "go", Package: ".", WorkingDirectory: ".", DefiningFiles: []ledger.ValidationFile{{Path: "required_test.go", Mode: "100644", Bytes: int64(len(raw)), SHA256: publish(raw)}}, Inventory: []ledger.ValidationInventoryNode{{Package: "example.test/check", Name: "TestRequired", Expected: "passed"}}, Canary: ledger.ValidationCanarySpec{Protocol: "go-fail-v1", PackageName: "check", File: "dwarf_canary_v1_test.go", TestName: "TestDwarfCanaryV1", TemplateKind: "testing-error-v1", TemplateSHA256: publish(validation.CanaryTemplate())}, EnvironmentID: "go", NetworkGrantRefs: []uuid.UUID{}, SecretGrantRefs: []uuid.UUID{}, WallMS: 900000, OutputBytes: 4 << 20, Processes: 64})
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
	if err := f.service.AttachValidations(t.Context(), ValidationOptions{Workspace: f.workspace, Capacity: &capacity}); err != nil {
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
	request := workspace.ActivationRequest{RequestID: uuid.NewV7(), OwnerApprovalID: uuid.NewV7(), Actor: ledger.ActorOwner, Target: target, Schedule: workspace.ActivationSchedule{Mode: ledger.ScheduleImmediate}, Artifacts: artifacts}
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
	active, err := (ledger.PolicyActivated{ActivationID: request.RequestID, Epoch: 1, FieldLawSHA256: target.FieldLawSHA256, ValidationPolicyHash: target.ValidationPolicyHash, WorkspacePolicies: target.WorkspacePolicies, OwnerApprovalID: request.OwnerApprovalID, ActivationRequestRecordHash: state.RequestRecordHash, NotBeforeUTCNS: state.NotBeforeUTCNS, EffectiveUTCNS: now}).Encode()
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

// handAppendedAcceptance writes a hand-appended chain valid under workspace
// replay, not C2's mechanism. Ticket 20 replaces it with a product acceptance.
func (f *validationFixture) handAppendedAcceptance(t *testing.T) ledger.ValidationAdjacent {
	t.Helper()
	scratch, err := f.workspace.Scratch(t.Context(), f.origin.ContextID, f.registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(testRoot(t), "index")
	git := func(input string, args ...string) string {
		t.Helper()
		command := exec.CommandContext(t.Context(), "git", append([]string{"--git-dir", f.registered.CommonDir, "-c", "user.name=Validation Test", "-c", "user.email=validation@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		command.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
		command.Stdin = strings.NewReader(input)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("acceptance plumbing %v: %v %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	beforeCommit := git("", "rev-parse", "refs/heads/main")
	beforeTree := git("", "rev-parse", beforeCommit+"^{tree}")
	git("", "read-tree", beforeTree)
	afterSource := []byte("package check\n// candidate\n")
	blob := git(string(afterSource), "hash-object", "-w", "--stdin")
	git("", "update-index", "--add", "--cacheinfo", "100644,"+blob+",subject.go")
	afterTree := git("", "write-tree")
	afterCommit := git("candidate\n", "commit-tree", afterTree, "-p", beforeCommit)
	manifest, err := (ledger.FileManifest{Format: ledger.FileManifestFormat, Schema: 1, Files: []ledger.ValidationFile{{Path: "subject.go", Mode: "100644", Bytes: int64(len(afterSource)), SHA256: ledger.Digest(sha256.Sum256(afterSource))}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	digest, _, err := f.store.PublishBody(t.Context(), bytes.NewReader(manifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	admitted := ledger.PromotionAdmitted{RequestID: uuid.NewV7(), WorkspaceID: f.registered.ID, ScratchID: scratch.ID, ContextID: scratch.ContextID, LineageID: uuid.NewV7(), Checkpoint: 1, ScratchBase: scratch.BaseCommit, BaselineTree: scratch.AnchorTree, DeltaBaseTree: scratch.AnchorTree, CaptureID: uuid.NewV7(), SealedTree: afterTree, ManifestSHA256: digest, InputsRevision: int64(f.registered.Revision), CaptureInputsSHA256: f.registered.InputsSHA256, PinID: uuid.NewV7()}
	payload, err := admitted.Encode()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := (ledger.BodyPin{PinID: admitted.PinID}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypePromotionAdmitted, TypeVersion: 1, Actor: ledger.ActorAgent, ContextID: scratch.ContextID, BodyRefs: []ledger.Digest{digest}, Payload: payload}, {Type: ledger.TypeBodyPin, TypeVersion: 1, Actor: ledger.ActorAgent, ContextID: scratch.ContextID, BodyRefs: []ledger.Digest{digest}, Payload: pin}}); err != nil {
		t.Fatal(err)
	}
	generation := ledger.GenerationDerived{GenerationID: uuid.NewV7(), RequestID: admitted.RequestID, PredecessorCommit: beforeCommit, PredecessorTree: beforeTree, InputsRevision: int64(f.registered.Revision), IntegrationRules: "integration-rules/1", Outcome: ledger.GenerationClean, DerivedCommit: afterCommit, DerivedTree: afterTree}
	payload, err = generation.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypeGenerationDerived, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: scratch.ContextID, Payload: payload}}); err != nil {
		t.Fatal(err)
	}
	intent := ledger.FinalizationIntended{IntentID: uuid.NewV7(), RequestID: admitted.RequestID, GenerationID: generation.GenerationID, PredecessorCommit: beforeCommit, PredecessorTree: beforeTree, TargetCommit: afterCommit, TargetTree: afterTree, FinalizationRules: "finalization-rules/1"}
	payload, err = intent.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypeFinalizationIntended, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: scratch.ContextID, Payload: payload}}); err != nil {
		t.Fatal(err)
	}
	git("", "update-ref", "refs/heads/main", afterCommit, beforeCommit)
	accepted := ledger.PromotionAccepted{IntentID: intent.IntentID, RequestID: admitted.RequestID, GenerationID: generation.GenerationID, PredecessorCommit: beforeCommit, PredecessorTree: beforeTree, AcceptedCommit: afterCommit, AcceptedTree: afterTree, ChangedPaths: []string{"subject.go"}}
	payload, err = accepted.Encode()
	if err != nil {
		t.Fatal(err)
	}
	unpin, err := (ledger.BodyUnpin{PinID: admitted.PinID}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypePromotionAccepted, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: scratch.ContextID, Payload: payload}, {Type: ledger.TypeBodyUnpin, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: scratch.ContextID, Payload: unpin}}); err != nil {
		t.Fatal(err)
	}
	var record ledger.Record
	if err := f.service.scan(t.Context(), 0, f.store.Durable(), func(commit ledger.Commit) error {
		for _, candidate := range commit.Records {
			if candidate.Type == ledger.TypePromotionAccepted {
				record = candidate
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.workspace, _, err = workspace.Open(t.Context(), f.store, f.root, workspace.Config{Capacity: &f.capacity})
	if err != nil {
		t.Fatal(err)
	}
	subject, err := f.workspace.ResolveValidationSubject(t.Context(), workspace.ValidationSelector{Kind: "canonical", WorkspaceID: f.registered.ID})
	if err != nil {
		t.Fatal(err)
	}
	descriptor := subject.Descriptor()
	if descriptor.Commit != afterCommit || descriptor.Tree != afterTree || descriptor.SourceSequence != int64(record.Seq) || descriptor.SourceRecordHash != validationRecordHash(record) {
		t.Fatalf("hand-appended acceptance is not workspace's canonical witness: %+v", descriptor)
	}
	return ledger.ValidationAdjacent{PromotionRequestID: admitted.RequestID, AcceptanceSequence: int64(record.Seq), AcceptanceHash: validationRecordHash(record), BeforeCommit: beforeCommit, BeforeTree: beforeTree, AfterCommit: afterCommit, AfterTree: afterTree}
}

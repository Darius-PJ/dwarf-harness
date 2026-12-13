package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func checksFiles(t *testing.T, f *setupFixture) (ChecksInput, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "absent"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ATTR_NOSYSTEM", "1")
	repo := filepath.Join(root, "repository")
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	git("init", "--initial-branch=main", repo)
	git("-C", repo, "config", "core.autocrlf", "false")
	write := func(path string, data []byte) string {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mod := []byte("module example.test/unit\n\ngo 1.27\n")
	write(filepath.Join(repo, "go.mod"), mod)
	git("-C", repo, "add", "go.mod")
	git("-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false", "commit", "-m", "base")
	git("-C", repo, "checkout", "--detach")
	id := applyFor(t, f, reviewFor(t, f, "workspace register", WorkspaceInput{Repository: repo}))[0].Target.ID
	manifestRoot := filepath.Join(root, "manifest-root")
	if err := os.Mkdir(manifestRoot, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(manifestRoot, "go.mod"), mod)
	manifestPath := filepath.Join(root, "manifest.json")
	result, err := BuildManifest(context.Background(), manifestRoot, manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var rows []ledger.ValidationFile
	digest, err := ledger.LoadFileManifest(bytes.NewReader(manifestRaw), MaxManifestRows, func(row ledger.ValidationFile) error { rows = append(rows, row); return nil })
	if err != nil || digest != result.SHA256 || int64(len(rows)) != result.Rows {
		t.Fatalf("manifest round trip: %+v %v", result, err)
	}
	template, err := validation.CanaryTemplate("go-test-json", 1)
	if err != nil {
		t.Fatal(err)
	}
	file := ledger.ValidationFile{Path: "go.mod", Mode: "100644", Bytes: int64(len(mod)), SHA256: ledger.Digest(sha256.Sum256(mod))}
	canary := ledger.ValidationCanarySpec{Protocol: "go-fail-v1", PackageName: "unit", File: "dwarf_canary_v1_test.go", TestName: "TestDwarfCanaryV1", TemplateKind: "testing-error-v1", TemplateSHA256: ledger.Digest(sha256.Sum256(template))}
	check := ledger.CheckSpec{CheckID: "unit", Adapter: "go-test-json", AdapterVersion: 1, ExecutableID: "go", Package: ".", WorkingDirectory: ".", DefiningFiles: []ledger.ValidationFile{file}, Inventory: []ledger.ValidationInventoryNode{{Package: "example.test/unit", Name: "TestUnit", Expected: "passed"}}, Canary: canary, EnvironmentID: "go", NetworkGrantRefs: []uuid.UUID{}, SecretGrantRefs: []uuid.UUID{}, WallMS: 1000, OutputBytes: 4096, Processes: 4}
	checks := ledger.WorkspaceChecks{Format: ledger.WorkspaceChecksFormat, Schema: 1, WorkspaceID: id, Revision: 1, Required: []string{"unit"}, Checks: []ledger.CheckSpec{check}, Hooks: []ledger.ValidationHook{}}
	systemRoot := "C:/fixture/Windows"
	env := ledger.EnvironmentPolicy{Format: ledger.EnvironmentPolicyFormat, Schema: 1, WorkspaceID: id, Revision: 1, Environments: []ledger.EnvironmentSpec{{EnvironmentID: "go", OS: "windows", Arch: "amd64", ExecutableID: "go", ExecutablePath: "C:/toolchain/bin/go.exe", ExecutableSHA256: file.SHA256, ToolchainVersion: "go1.27.4", ToolchainRoot: "C:/toolchain", ToolchainManifestSHA256: digest, DependencyManifestSHA256: digest, LockFiles: []ledger.ValidationFile{file}, Variables: []ledger.ValidationVariable{{Name: "SystemRoot", Value: &systemRoot}}, GOMAXPROCS: 1, MemoryReservationBytes: 1048576}}}
	checksRaw, err := checks.Encode()
	if err != nil {
		t.Fatal(err)
	}
	envRaw, err := env.Encode()
	if err != nil {
		t.Fatal(err)
	}
	lawRaw, err := os.ReadFile("../../../contract/law/testdata/law/v1/minimal.json")
	if err != nil {
		t.Fatal(err)
	}
	policyRaw, err := os.ReadFile("../../../contract/law/testdata/validation-policy/v1/policy.json")
	if err != nil {
		t.Fatal(err)
	}
	return ChecksInput{FieldLawFile: write(filepath.Join(root, "law.json"), lawRaw), ValidationPolicyFile: write(filepath.Join(root, "policy.json"), policyRaw), Workspaces: []ChecksWorkspaceInput{{WorkspaceID: id, ChecksFile: write(filepath.Join(root, "checks.json"), checksRaw), EnvironmentFile: write(filepath.Join(root, "environment.json"), envRaw), DefiningRoot: repo, ManifestFiles: []string{manifestPath}}}, Schedule: ChecksSchedule{Mode: "immediate"}}, repo
}

func TestSetupChecks(t *testing.T) {
	// Owns the isolated Git environment.
	ctx := context.Background()
	f := newSetupFixture(t)
	input, repo := checksFiles(t, f)
	doc := reviewFor(t, f, "checks set", input)
	before := f.services.Store.Durable()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Review(ctx, f.services, f.dir, "checks set", inputBytes(t, input))
	requireCode(t, err, "check_artifact_invalid")
	if f.services.Store.Durable() != before {
		t.Fatal("invalid defining bytes published state")
	}
	// Apply uses the exact captured bytes, never the mutable defining tree.
	receipts := applyFor(t, f, doc)
	if got := applyFor(t, f, doc); !reflect.DeepEqual(got, receipts) {
		t.Fatal("checks retry changed receipts")
	}
	for _, artifact := range doc.Artifacts {
		body, err := f.services.Store.ReadBody(ctx, artifact.SHA256)
		if err != nil || ledger.Digest(sha256.Sum256(body)) != artifact.SHA256 {
			t.Fatalf("retained body: %v", err)
		}
	}
	reader, err := ledger.OpenReader(f.services.Store.LogDir(), ledger.ReadOptions{Colony: f.services.Store.Colony(), Through: f.services.Store.Durable(), Consume: setupConsumption})
	if err != nil {
		t.Fatal(err)
	}
	pins := 0
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range commit.Records {
			if record.Type != ledger.TypeBodyPin || record.OperationID != doc.Steps[0].CommandID {
				continue
			}
			pins++
			want := make([]ledger.Digest, 0, len(doc.Artifacts))
			for _, artifact := range doc.Artifacts {
				want = append(want, artifact.SHA256)
			}
			if !reflect.DeepEqual(record.BodyRefs, want) {
				t.Fatal("checks publication did not permanently pin its exact body set")
			}
		}
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if pins != 1 {
		t.Fatalf("checks pins=%d, want 1", pins)
	}
	f.close(t)
	f.open(t)
	active, err := f.services.Workspace.ActivePolicy(ctx, ledger.ActorOwner)
	if err != nil || active.RecordHash == (ledger.Digest{}) || len(active.Target.WorkspacePolicies) != 1 || active.Target.WorkspacePolicies[0].WorkspaceID != input.Workspaces[0].WorkspaceID {
		t.Fatalf("reopened activation: %+v %v", active, err)
	}
	var activation checksActivationArguments
	if err := decode(doc.Steps[1].Arguments, &activation); err != nil {
		t.Fatal(err)
	}
	stale := doc
	stale.Steps = append([]Step(nil), doc.Steps...)
	stale.Steps[0].CommandID, stale.Steps[1].CommandID = uuid.NewV7(), uuid.NewV7()
	stale.Steps[0].ExpectedRevision++
	activation.OwnerApprovalID = uuid.NewV7()
	stale.Steps[1].Arguments = inputBytes(t, activation)
	stale.ReviewSHA256, err = reviewDigest(stale)
	if err != nil {
		t.Fatal(err)
	}
	before = f.services.Store.Durable()
	_, err = Apply(ctx, f.services, f.dir, stale, stale.ReviewSHA256)
	requireCode(t, err, "stale_revision")
	if f.services.Store.Durable() != before {
		t.Fatal("stale activation wrote state")
	}
	holdChecksActivation(t, f, repo, input.Workspaces[0].WorkspaceID, active.RecordHash)
	checkRaw, err := os.ReadFile(input.Workspaces[0].ChecksFile)
	if err != nil {
		t.Fatal(err)
	}
	checks, _, err := ledger.LoadWorkspaceChecks(checkRaw)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := f.services.Store.ReadBody(ctx, checks.Checks[0].DefiningFiles[0].SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), mod, 0600); err != nil {
		t.Fatal(err)
	}
	f.close(t)
	for _, finding := range Doctor(ctx, f.dir, time.Now()).Findings {
		if finding.Code == "activation_active" {
			input.ExpectedActiveHash = finding.RecordSHA256
		}
	}
	f.open(t)
	var pendingID uuid.UUID
	var pendingRevision uint64
	for attempt := range 2 {
		checks.Revision++
		checks.Checks[0].WallMS++
		checkRaw, err = checks.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(input.Workspaces[0].ChecksFile, checkRaw, 0600); err != nil {
			t.Fatal(err)
		}
		if attempt == 1 {
			input.Replace = &ChecksReplacement{RequestID: pendingID, Revision: pendingRevision}
		}
		review := reviewFor(t, f, "checks set", input)
		applyFor(t, f, review)
		pendingID = review.Steps[1].CommandID
		pending, err := f.services.Workspace.ActivationStatus(ctx, ledger.ActorOwner, pendingID)
		if err != nil || pending.State != "pending" {
			t.Fatalf("held activation: %+v %v", pending, err)
		}
		pendingRevision = pending.Revision
		current, err := f.services.Workspace.ActivePolicy(ctx, ledger.ActorOwner)
		if err != nil || current.RecordHash != active.RecordHash {
			t.Fatalf("held activation changed active policy: %+v %v", current, err)
		}
	}
	f.close(t)
	report := Doctor(ctx, f.dir, time.Now())
	found := false
	for _, finding := range report.Findings {
		if finding.Code == "activation_pending" && finding.TargetID == pendingID {
			found = true
		}
	}
	if !found {
		t.Fatalf("doctor omitted held activation: %+v", report)
	}
	f.open(t)
}

func TestSetupChecksPython(t *testing.T) {
	// checksFiles owns process-wide Git environment variables.
	for _, row := range []string{"activate", "environment_pair", "unsupported"} {
		t.Run(row, func(t *testing.T) {
			f := newSetupFixture(t)
			input, repo := checksFiles(t, f)
			w := &input.Workspaces[0]
			checkRaw, err := os.ReadFile(w.ChecksFile)
			if err != nil {
				t.Fatal(err)
			}
			checks, _, err := ledger.LoadWorkspaceChecks(checkRaw)
			if err != nil {
				t.Fatal(err)
			}
			envRaw, err := os.ReadFile(w.EnvironmentFile)
			if err != nil {
				t.Fatal(err)
			}
			envs, _, err := ledger.LoadEnvironmentPolicy(envRaw)
			if err != nil {
				t.Fatal(err)
			}
			source := []byte("import unittest\nclass Case(unittest.TestCase):\n    def test_unit(self): pass\n")
			if err := os.Mkdir(filepath.Join(repo, "suite"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "suite", "test_unit.py"), source, 0600); err != nil {
				t.Fatal(err)
			}
			template, err := validation.CanaryTemplate("python-unittest", 1)
			if err != nil {
				t.Fatal(err)
			}
			c := &checks.Checks[0]
			c.Adapter, c.WorkingDirectory, c.ImportRoots = "python-unittest", "suite", []string{"."}
			c.DefiningFiles = []ledger.ValidationFile{{Path: "suite/test_unit.py", Mode: "100644", Bytes: int64(len(source)), SHA256: sha256.Sum256(source)}}
			c.Inventory = []ledger.ValidationInventoryNode{{Package: ".", Name: "test_unit.py::Case.test_unit", Expected: "passed"}}
			c.Canary = ledger.ValidationCanarySpec{Protocol: "unittest-fail-v1", PackageName: "unittest", File: "dwarf_canary_v1.py", TestName: "test_dwarf_canary_v1", TemplateKind: "testcase-fail-v1", TemplateSHA256: sha256.Sum256(template)}
			empty, err := (ledger.FileManifest{Format: ledger.FileManifestFormat, Schema: 1, Files: []ledger.ValidationFile{}}).Encode()
			if err != nil {
				t.Fatal(err)
			}
			emptyHash := ledger.Digest(sha256.Sum256(empty))
			if row != "environment_pair" {
				e := &envs.Environments[0]
				envs.Schema = 2
				e.GOMAXPROCS, e.Python = 0, &ledger.PythonEnvironmentSpec{CPUUnits: 1}
				e.LockFiles = []ledger.ValidationFile{}
				e.DependencyManifestSHA256 = emptyHash
				e.ToolchainVersion = "declared CPython"
				root := t.TempDir()
				program := []byte("stand-in interpreter")
				if err := os.WriteFile(filepath.Join(root, "python.exe"), program, 0600); err != nil {
					t.Fatal(err)
				}
				manifest := filepath.Join(t.TempDir(), "interpreter.json")
				built, err := BuildManifest(t.Context(), root, manifest)
				if err != nil {
					t.Fatal(err)
				}
				e.ToolchainRoot, e.ExecutablePath = filepath.ToSlash(root), filepath.ToSlash(filepath.Join(root, "python.exe"))
				e.ExecutableSHA256, e.ToolchainManifestSHA256 = sha256.Sum256(program), built.SHA256
				c.ExecutableID, c.EnvironmentID, e.ExecutableID, e.EnvironmentID = "python", "python", "python", "python"
				emptyPath := filepath.Join(t.TempDir(), "empty.json")
				if err := os.WriteFile(emptyPath, empty, 0600); err != nil {
					t.Fatal(err)
				}
				w.ManifestFiles = []string{manifest, emptyPath}
			}
			checkRaw, err = checks.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if row == "unsupported" {
				checkRaw = bytes.Replace(checkRaw, []byte(`"adapter":"python-unittest"`), []byte(`"adapter":"pytest-junit"`), 1)
			}
			envRaw, err = envs.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(w.ChecksFile, checkRaw, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(w.EnvironmentFile, envRaw, 0600); err != nil {
				t.Fatal(err)
			}
			before := f.services.Store.Durable()
			doc, err := Review(t.Context(), f.services, f.dir, "checks set", inputBytes(t, input))
			if row != "activate" {
				want := "check_artifact_invalid"
				if row == "unsupported" {
					want = "check_adapter_unsupported"
				}
				requireCode(t, err, want)
				if f.services.Store.Durable() != before {
					t.Fatal("refused checks published state")
				}
				if row == "environment_pair" {
					var failure *Failure
					if !errors.As(err, &failure) || failure.Path != "checks.environment_id" {
						t.Fatalf("pair refusal: %v", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			applyFor(t, f, doc)
			active, err := f.services.Workspace.ActivePolicy(t.Context(), ledger.ActorOwner)
			if err != nil || len(active.Target.WorkspacePolicies) != 1 || active.Target.WorkspacePolicies[0].CheckPolicyHash != ledger.Digest(sha256.Sum256(checkRaw)) {
				t.Fatalf("activation: %+v %v", active, err)
			}
			for _, artifact := range doc.Artifacts {
				body, err := f.services.Store.ReadBody(t.Context(), artifact.SHA256)
				if err != nil || ledger.Digest(sha256.Sum256(body)) != artifact.SHA256 {
					t.Fatalf("published body: %v", err)
				}
			}
			got, err := f.services.Store.ReadBody(t.Context(), emptyHash)
			if err != nil || !bytes.Equal(got, empty) {
				t.Fatalf("empty dependency manifest: %v", err)
			}
		})
	}
}

func holdChecksActivation(t *testing.T, f *setupFixture, repo string, workspaceID uuid.UUID, active ledger.Digest) {
	t.Helper()
	ctx := context.Background()
	scratch, err := f.services.Workspace.Scratch(ctx, uuid.NewV7(), workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	git := func(input string, args ...string) string {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		command.Stdin = strings.NewReader(input)
		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("Git: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	tree := git("", "mktree")
	commit := git("intended only\\n", "commit-tree", tree, "-p", scratch.BaseCommit)
	f.close(t)
	store, _, err := ledgerstore.Open(f.dir, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	view, err := workspace.InspectState(ctx, store, f.dir)
	if err != nil {
		t.Fatal(err)
	}
	workspaces, err := view.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	var registered workspace.Workspace
	for _, candidate := range workspaces {
		if candidate.ID == workspaceID {
			registered = candidate
		}
	}
	manifest, _, err := store.PublishBody(ctx, strings.NewReader("retained unresolved-finalization fixture manifest"))
	if err != nil {
		t.Fatal(err)
	}
	requestID, generationID, pinID := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	encode := func(value interface {
		Encode() (json.RawMessage, error)
	}) json.RawMessage {
		t.Helper()
		raw, err := value.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	draft := func(kind string, actor ledger.Actor, payload json.RawMessage, refs []ledger.Digest) ledger.Draft {
		return ledger.Draft{Type: kind, TypeVersion: 1, Actor: actor, ContextID: scratch.ContextID, BodyRefs: refs, Payload: payload}
	}
	admitted := ledger.PromotionAdmitted{RequestID: requestID, WorkspaceID: workspaceID, ScratchID: scratch.ID, ContextID: scratch.ContextID, LineageID: uuid.NewV7(), Checkpoint: 1, ScratchBase: scratch.BaseCommit, BaselineTree: scratch.AnchorTree, DeltaBaseTree: scratch.AnchorTree, CaptureID: uuid.NewV7(), SealedTree: tree, ManifestSHA256: manifest, InputsRevision: registered.Revision, CaptureInputsSHA256: registered.InputsSHA256, PinID: pinID, ScratchObservationID: scratch.ObservationID, MergeBackIDs: []uuid.UUID{}}
	refs := []ledger.Digest{manifest}
	if _, err := store.Append(ctx, []ledger.Draft{draft(ledger.TypePromotionAdmitted, ledger.ActorAgent, encode(admitted), refs), draft(ledger.TypeBodyPin, ledger.ActorAgent, encode(ledger.BodyPin{PinID: pinID}), refs)}); err != nil {
		t.Fatal(err)
	}
	derived := ledger.GenerationDerived{GenerationID: generationID, RequestID: requestID, PredecessorCommit: scratch.BaseCommit, PredecessorTree: scratch.AnchorTree, InputsRevision: registered.Revision, IntegrationRules: "integration-rules/1", Outcome: ledger.GenerationClean, DerivedCommit: commit, DerivedTree: tree}
	if _, err := store.Append(ctx, []ledger.Draft{draft(ledger.TypeGenerationDerived, ledger.ActorCore, encode(derived), nil)}); err != nil {
		t.Fatal(err)
	}
	intended := ledger.FinalizationIntended{IntentID: uuid.NewV7(), RequestID: requestID, GenerationID: generationID, PredecessorCommit: scratch.BaseCommit, PredecessorTree: scratch.AnchorTree, TargetCommit: commit, TargetTree: tree, FinalizationRules: "finalization-rules/1", ActivationRecordHash: active}
	if _, err := store.Append(ctx, []ledger.Draft{draft(ledger.TypeFinalizationIntended, ledger.ActorCore, encode(intended), nil)}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	f.open(t)
}

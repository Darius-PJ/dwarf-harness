package agents

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func pythonValidationFixture(t *testing.T) *validationFixture {
	t.Helper()
	f := newValidationFixture(t, []string{validationPassing}, false, nil)
	publish := func(raw []byte) ledger.Digest {
		h, _, err := f.store.PublishBody(t.Context(), bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program := []byte("stand-in interpreter")
	writeTestFile(t, filepath.Join(root, "python.exe"), program)
	manifest, err := (ledger.FileManifest{Format: ledger.FileManifestFormat, Schema: 1, Files: []ledger.ValidationFile{{Path: "python.exe", Mode: "100644", Bytes: int64(len(program)), SHA256: sha256.Sum256(program)}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	e := &f.environment.Environments[0]
	f.environment.Schema = 2
	e.ExecutablePath, e.ToolchainRoot = filepath.ToSlash(filepath.Join(root, "python.exe")), filepath.ToSlash(root)
	e.ExecutableID, e.EnvironmentID, e.ToolchainVersion = "python", "python", "stand-in"
	e.ExecutableSHA256, e.ToolchainManifestSHA256 = sha256.Sum256(program), publish(manifest)
	e.GOMAXPROCS, e.Python = 0, &ledger.PythonEnvironmentSpec{CPUUnits: 2}
	lock := []byte("module example.test/check\n\ngo 1.27.0\n// declared lock\n")
	e.LockFiles = []ledger.ValidationFile{{Path: "go.mod", Mode: "100644", Bytes: int64(len(lock)), SHA256: sha256.Sum256(lock)}}
	c := &f.checks.Checks[0]
	c.Adapter, c.ExecutableID, c.EnvironmentID = "python-unittest", "python", "python"
	c.ImportRoots = []string{"."}
	source := []byte("import unittest\nclass Case(unittest.TestCase):\n    def test_required(self): pass\n")
	c.DefiningFiles = []ledger.ValidationFile{{Path: "required.py", Mode: "100644", Bytes: int64(len(source)), SHA256: publish(source)}}
	c.Inventory = []ledger.ValidationInventoryNode{{Package: ".", Name: "required.py::Case.test_required", Expected: "passed"}}
	template, err := validation.CanaryTemplate(c.Adapter, c.AdapterVersion)
	if err != nil {
		t.Fatal(err)
	}
	c.Canary = ledger.ValidationCanarySpec{Protocol: "unittest-fail-v1", PackageName: "unittest", File: "dwarf_canary_v1.py", TestName: "test_dwarf_canary_v1", TemplateKind: "testcase-fail-v1", TemplateSHA256: publish(template)}
	return f
}

// Like activate, this sets the active-policy precondition through real records.
// Raw checks allow the unknown-pair admission refusal to be reached.
func activatePythonRaw(t *testing.T, f *validationFixture, checks []byte) {
	t.Helper()
	artifacts := map[ledger.Digest][]byte{}
	add := func(raw []byte) ledger.Digest { d := ledger.Digest(sha256.Sum256(raw)); artifacts[d] = raw; return d }
	environments, err := f.environment.Encode()
	if err != nil {
		t.Fatal(err)
	}
	target := workspace.ActivationTarget{FieldLawSHA256: add(readTestFile(t, "../../../contract/law/testdata/law/v1/minimal.json")), ValidationPolicyHash: add(readTestFile(t, "testdata/validation-policy.json")), WorkspacePolicies: []ledger.WorkspacePolicy{{WorkspaceID: f.registered.ID, CheckPolicyHash: add(checks), EnvironmentPolicyHash: add(environments)}}}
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
}

func TestValidationPythonRequest(t *testing.T) {
	t.Parallel()
	for _, row := range []string{"lock", "capacity", "unsupported"} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			f := pythonValidationFixture(t)
			if row == "capacity" {
				f.environment.Environments[0].Python.CPUUnits = f.capacity.Validation.PerJob.CPUUnits + 1
			}
			if row == "unsupported" {
				checks, err := f.checks.Encode()
				if err != nil {
					t.Fatal(err)
				}
				activatePythonRaw(t, f, bytes.Replace(checks, []byte(`"adapter":"python-unittest"`), []byte(`"adapter":"pytest-junit"`), 1))
			} else {
				f.activate(t)
			}
			own := f.observe(t, f.origin)
			f.attach(t, true)
			before := f.store.Durable()
			result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: own.ID}}))
			if row != "lock" {
				want := "capacity_exceeded"
				if row == "unsupported" {
					want = "unsupported_adapter"
				}
				var refusal *ValidationRefusal
				if !errors.As(err, &refusal) || refusal.Class != "unavailable" || refusal.Reason != want || f.store.Durable() != before {
					t.Fatalf("refusal=%v appended=%t", err, f.store.Durable() != before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			view := validationWait(t, f, result.Data.(session.ValidationView).ValidationID)
			if view.State != "unavailable" || len(view.Checks) != 1 || view.Checks[0].Reason != "lock_changed" {
				t.Fatalf("view=%+v", view)
			}
			if serviceCountRecords(t, f.service, ledger.TypeValidationAttemptStarted) != 0 {
				t.Fatal("prelaunch refusal started an attempt")
			}
			f.service.mu.Lock()
			request := f.service.p.validation.requests[view.ValidationID].clone()
			f.service.mu.Unlock()
			if len(request.attempts) != 1 {
				t.Fatalf("attempts=%d", len(request.attempts))
			}
			attempt := request.attempts[0]
			want, err := validation.AdapterDigest(attempt.queued.RunnerSHA256, "python-unittest", 1)
			if err != nil {
				t.Fatal(err)
			}
			if attempt.queued.AdapterSHA256 != want || attempt.finished == nil || attempt.finished.Started || attempt.finished.Reason != "lock_changed" {
				t.Fatalf("attempt=%+v", attempt)
			}
			t.Logf("request=%s reason=%s adapter=%s", view.State, attempt.finished.Reason, want)
		})
	}
}

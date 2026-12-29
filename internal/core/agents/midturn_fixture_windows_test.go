package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

const midTurnHeld = `package check
import("os";"testing";"time")
func TestRequired(t *testing.T) {
 for { if _,err:=os.Stat("release");err==nil { return };time.Sleep(10*time.Millisecond) }
}
`

type midTurnNativeNotice struct {
	run     uuid.UUID
	ordinal int64
	pid     int
}

func midTurnGrant(t *testing.T, f *validationFixture, binding Binding, workspaceID uuid.UUID) uuid.UUID {
	t.Helper()
	if _, err := f.workspace.Scratch(t.Context(), binding.ContextID, workspaceID); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewV7()
	capacity := paidPhysicalCapacity()
	capacity.MaxOperationBytes = 4 << 20
	_, err := f.service.IssueGrant(t.Context(), bindingOf(f.origin), GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(f.service.p.authority), Spec: GrantSpec{GrantID: id, Grantee: binding, Operations: []string{"file.read"}, Resources: []ledger.Resource{{Kind: "workspace", Binding: ledger.Binding(binding), WorkspaceID: workspaceID}}, DataClass: "workspace", Recipients: []Binding{binding}, Limits: capacity, Lifetime: "until_revoked"}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func midTurnEnable(t *testing.T, f *validationFixture, seedRoot string, settings ...LoopContextSettings) {
	t.Helper()
	f.raiseDispatchBound(t, &f.setting)
	for i := range settings {
		settings[i].TimeoutMS = f.setting.TimeoutMS
	}
	if err := f.service.AttachValidations(t.Context(), ValidationOptions{Workspace: f.workspace, Capacity: &f.capacity, SeedRoot: seedRoot}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ReconcileMidTurnChecks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ReconcileValidations(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.enable(t, settings...)
}

func midTurnArguments(workspaceID uuid.UUID, two bool) string {
	if two {
		// Reverse wire order: the producer must still run declaration order.
		return fmt.Sprintf(`{"schema":1,"checks":[%q,%q]}`, workspaceID.String()+":second", workspaceID.String()+":first")
	}
	return fmt.Sprintf(`{"schema":1,"checks":[%q]}`, workspaceID.String()+":first")
}

func midTurnForTurn(t *testing.T, f *validationFixture, turn uuid.UUID) *midTurnRun {
	t.Helper()
	var cursor uint64
	for {
		page, err := f.view.Since(t.Context(), cursor, 128)
		if err != nil {
			t.Fatal(err)
		}
		f.service.mu.Lock()
		var found *midTurnRun
		for _, run := range f.service.p.midturn {
			if run.turn == turn {
				found = run.clone()
				break
			}
		}
		f.service.mu.Unlock()
		if found != nil {
			return found
		}
		f.service.loop.mu.Lock()
		live := f.service.loop.turns[turn]
		f.service.loop.mu.Unlock()
		var done <-chan struct{}
		if live != nil {
			done = live.done
		}
		cursor = page.ThroughSequence
		select {
		case <-page.Wake:
		case <-done:
			t.Fatalf("turn ended before checks admission: %v", live.terminalError)
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
}

func midTurnNative(t *testing.T, notices <-chan midTurnNativeNotice) midTurnNativeNotice {
	t.Helper()
	select {
	case notice := <-notices:
		if notice.pid <= 0 {
			t.Fatal("Started notice lacks a real process")
		}
		return notice
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
		return midTurnNativeNotice{}
	}
}

func midTurnReleaseHeld(t *testing.T, f *validationFixture, notice midTurnNativeNotice) {
	t.Helper()
	f.service.mu.Lock()
	start := *f.service.p.midturn[notice.run].attempts[notice.ordinal-1].start
	root := midTurnRoot(f.service.validation, notice.run)
	f.service.mu.Unlock()
	paths := validation.MidTurnLayout(root, start.ExecutionID, start.NativeRootID)
	entries, err := os.ReadDir(filepath.Join(paths.Native, "runs"))
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatalf("real native working tree missing: %v %v", entries, err)
	}
	writeTestFile(t, filepath.Join(paths.Native, "runs", entries[0].Name(), "work", "s", "release"), []byte("release"))
}

func midTurnCopy(t *testing.T, service *Service, id uuid.UUID) *midTurnRun {
	t.Helper()
	service.mu.Lock()
	defer service.mu.Unlock()
	run := service.p.midturn[id]
	if run == nil {
		t.Fatal("mid-turn run missing")
	}
	return run.clone()
}

func midTurnRetry(t *testing.T, f *validationFixture, run *midTurnRun, arguments string) {
	t.Helper()
	before := f.store.Durable()
	normalized, correction := normalizeModelTool("checks_run_v1", []byte(arguments), ledger.Binding(bindingOf(run.origin)), 64<<10)
	if correction != nil {
		t.Fatal(correction)
	}
	policy, original := midTurnRetryInputs(t, f, run)
	turn := &loopTurn{ctx: context.Background(), id: run.turn, origin: run.origin, policy: policy}
	inv := &loopInvocation{id: run.request.ToolID, effectID: run.request.RunID, normalized: normalized}
	data, receipt, err := f.service.loop.checks(turn, inv)
	if err != nil || receipt != uint64(run.endingReceipt) || !bytes.Equal(modelJSON(data), original) || f.store.Durable() != before || midTurnCopy(t, f.service, run.request.RunID).ending.ChargedMS != run.ending.ChargedMS {
		t.Fatalf("same-ID handler retry changed the run: receipt=%d err=%v", receipt, err)
	}
}

func midTurnRetryInputs(t *testing.T, f *validationFixture, run *midTurnRun) (TurnPolicy, []byte) {
	t.Helper()
	var policy TurnPolicy
	var original []byte
	for cursor := uint64(0); ; {
		page, err := f.view.Since(t.Context(), cursor, 128)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range page.Events {
			if event.TurnID != run.turn {
				continue
			}
			switch value := event.Data.(type) {
			case ledger.RuntimeTurnBound:
				raw, err := f.service.readLoopObject(t.Context(), run.origin, value.PolicyObject)
				if err != nil || decodeLoopJSON(raw, &policy) != nil {
					t.Fatal("cannot read the original pinned turn policy", err)
				}
			case ledger.RuntimeToolResult:
				if value.ToolID != run.request.ToolID {
					continue
				}
				raw, err := f.service.readLoopObject(t.Context(), run.origin, value.ResultObject)
				var stored struct {
					Data json.RawMessage `json:"data"`
				}
				if err != nil || json.Unmarshal(raw, &stored) != nil {
					t.Fatal("cannot read the original stored tool result", err)
				}
				original = stored.Data
			}
		}
		if page.ThroughSequence == cursor {
			break
		}
		cursor = page.ThroughSequence
	}
	if policy.MaxResultBytes == 0 || len(original) == 0 {
		t.Fatal("original turn policy or tool result missing")
	}
	return policy, original
}

func midTurnLogFailure(t *testing.T, f *validationFixture, run *midTurnRun) {
	t.Helper()
	for _, attempt := range run.attempts {
		if attempt.finish == nil || attempt.finish.Attempt == nil {
			continue
		}
		for _, artifact := range attempt.finish.Attempt.Artifacts {
			if artifact.Kind != "stdout" && artifact.Kind != "stderr" {
				continue
			}
			hash := artifact.SHA256.String()
			raw, err := os.ReadFile(filepath.Join(f.root, "bodies", hash[:2], hash))
			t.Logf("%s: %s (%v)", artifact.Kind, raw, err)
		}
	}
}

func midTurnBounds(maxRuns, totalMS int64) *workspace.MidTurnCheckBounds {
	return &workspace.MidTurnCheckBounds{MaxRunsPerTurn: maxRuns, TotalMS: totalMS, StopGraceMS: 5000}
}

// Add a second real repository with one passing check to the active manifest.
// This uses the activation fixture's explicit already-approved activation,
// not a replacement runner or an invented validation result.
func midTurnSecondWorkspace(t *testing.T, f *validationFixture) *validationFixture {
	t.Helper()
	root := filepath.Join(testRoot(t), "second")
	for _, args := range [][]string{{"clone", "--no-hardlinks", "--no-checkout", "--", f.registered.CommonDir, root}, {"-C", root, "config", "core.autocrlf", "false"}, {"-C", root, "checkout", "--detach"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("second repository: %v %s", err, raw)
		}
	}
	proposal, err := workspace.Inspect(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := f.workspace.Register(t.Context(), proposal)
	if err != nil {
		t.Fatal(err)
	}
	second := *f
	second.registered = registered
	second.checks = f.checks
	second.checks.WorkspaceID = registered.ID
	second.checks.Checks = []ledger.CheckSpec{f.checks.Checks[1]}
	second.checks.Checks[0].CheckID = "first"
	second.checks.Required = []string{"first"}
	second.environment = f.environment
	second.environment.WorkspaceID = registered.ID
	active, err := f.workspace.ActivePolicy(t.Context(), ledger.ActorOwner)
	if err != nil {
		t.Fatal(err)
	}
	artifacts := map[ledger.Digest][]byte{}
	add := func(raw []byte) ledger.Digest {
		digest := ledger.Digest(sha256.Sum256(raw))
		artifacts[digest] = raw
		return digest
	}
	checks, err := second.checks.Encode()
	if err != nil {
		t.Fatal(err)
	}
	environment, err := second.environment.Encode()
	if err != nil {
		t.Fatal(err)
	}
	target := active.Target
	target.WorkspacePolicies = append(target.WorkspacePolicies, ledger.WorkspacePolicy{WorkspaceID: registered.ID, CheckPolicyHash: add(checks), EnvironmentPolicyHash: add(environment)})
	slices.SortFunc(target.WorkspacePolicies, func(a, b ledger.WorkspacePolicy) int { return bytes.Compare(a.WorkspaceID[:], b.WorkspaceID[:]) })
	refs := []ledger.Digest{target.FieldLawSHA256, target.ValidationPolicyHash}
	for _, policy := range target.WorkspacePolicies {
		refs = append(refs, policy.CheckPolicyHash, policy.EnvironmentPolicyHash)
	}
	slices.SortFunc(refs, func(a, b ledger.Digest) int { return bytes.Compare(a[:], b[:]) })
	refs = slices.Compact(refs)
	for _, digest := range refs {
		if _, ok := artifacts[digest]; !ok {
			hash := digest.String()
			artifacts[digest] = readTestFile(t, filepath.Join(f.root, "bodies", hash[:2], hash))
		}
	}
	request := workspace.ActivationRequest{RequestID: uuid.NewV7(), OwnerApprovalID: uuid.NewV7(), Actor: ledger.ActorOwner, Target: target, ExpectedActiveRecordHash: active.RecordHash, Schedule: workspace.ActivationSchedule{Mode: ledger.ScheduleImmediate}, Artifacts: artifacts}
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
	activated, err := (ledger.PolicyActivated{ActivationID: request.RequestID, Epoch: int64(active.Epoch + 1), FieldLawSHA256: target.FieldLawSHA256, ValidationPolicyHash: target.ValidationPolicyHash, WorkspacePolicies: target.WorkspacePolicies, OwnerApprovalID: request.OwnerApprovalID, ActivationRequestRecordHash: state.RequestRecordHash, ExpectedActiveRecordHash: active.RecordHash, NotBeforeUTCNS: state.NotBeforeUTCNS, EffectiveUTCNS: now}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypePolicyActivated, TypeVersion: 1, Actor: ledger.ActorCore, BodyRefs: refs, Payload: activated}}); err != nil {
		t.Fatal(err)
	}
	f.workspace, _, err = workspace.Open(t.Context(), f.store, f.root, workspace.Config{Capacity: &f.capacity})
	if err != nil {
		t.Fatal(err)
	}
	return &second
}

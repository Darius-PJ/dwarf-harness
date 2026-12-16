package agents

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestMidTurnChecksAuthority(t *testing.T) {
	t.Parallel()
	t.Run("source_zero_retry", func(t *testing.T) {
		t.Parallel()
		var arguments string
		var posts, launches atomic.Int64
		f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
			model, _ := turnRequest(t, r)
			posts.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, turnAnthropic(model, turnCalls("checks_run_v1", arguments), ""))
		}, nil)
		scratch, _ := f.files(t, "")
		arguments = fmt.Sprintf(`{"schema":1,"checks":[%q]}`, scratch.WorkspaceID.String()+":first")
		type observation struct {
			seedErr, retryErr error
			data              any
			receipt           uint64
			before, after     uint64
			pending           int
		}
		retried := make(chan observation, 1)
		f.service.deps.midTurnStarted = func(uuid.UUID, int64, int) { launches.Add(1) }
		f.service.deps.afterLoopCommit = func(receipt ledger.RuntimeLoopReceipt) {
			if receipt.Submission.Operation != "tool.begin" {
				return
			}
			r := f.service.loop
			r.mu.Lock()
			live := r.turns[receipt.Submission.TurnID]
			inv := live.tools[0]
			// A reconstructed retry need not inherit a runtime owner snapshot.
			turn := &loopTurn{ctx: live.ctx, id: live.id, origin: live.origin, policy: live.policy}
			r.mu.Unlock()
			promise := ledger.ContinuationPending{Kind: "midturn_checks", ID: inv.effectID, CommandID: inv.effectID, ExpectedVersion: 1}
			owner, err := r.recordPending(turn, promise)
			got := observation{seedErr: err, before: f.store.Durable()}
			if err == nil {
				for _, pending := range owner.Snapshot.Pending {
					if pending == promise {
						got.pending++
					}
				}
				// Disabled admission cannot launch. Once promised, its refusal
				// must leave the child unresolved, not become a tool result.
				got.data, got.receipt, got.retryErr = r.checks(turn, &inv)
			}
			got.after = f.store.Durable()
			retried <- got
		}
		f.enable(t)
		_, start := f.send(t)
		var got observation
		select {
		case got = <-retried:
		case <-time.After(time.Minute):
			t.Fatal("source-zero retry did not finish")
		}
		if got.seedErr != nil || got.pending != 1 {
			t.Fatalf("source-zero promise was not committed once: %+v", got)
		}
		busy, ok := got.retryErr.(*BusyError)
		if !ok || busy.Reason != "child_unended" || got.data != nil || got.receipt != 0 {
			t.Fatalf("durable Pending read missed the source-zero promise: %+v", got)
		}
		if got.before != got.after {
			t.Fatalf("durable Pending read missed the source-zero promise, so the retry duplicated it: before=%d after=%d", got.before, got.after)
		}
		cancel := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: f.origin.ContextID, Operation: "turn.cancel", Arguments: session.TurnCancel{TurnID: start.TurnID}}
		if _, err := f.view.Do(t.Context(), cancel); err != nil {
			t.Fatal(err)
		}
		ended, events := f.finished(t, start.TurnID)
		for _, result := range f.toolResults(t, events) {
			if result.Error != nil && result.Error.Code == "checks_disabled" {
				t.Fatal("source-zero retry recorded its admission refusal as a tool result")
			}
		}
		if ended.Outcome != "cancelled" || posts.Load() != 1 || launches.Load() != 0 || serviceCountRecords(t, f.service, ledger.TypeValidationMidTurnRequested) != 0 {
			t.Fatalf("source-zero refusal resumed or launched work: ending=%+v posts=%d launches=%d", ended, posts.Load(), launches.Load())
		}
	})
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprintf("foreign_%t", foreign), func(t *testing.T) {
			t.Parallel()
			var arguments string
			var posts atomic.Int64
			f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
				model, _ := turnRequest(t, r)
				w.Header().Set("Content-Type", "text/event-stream")
				if posts.Add(1) == 1 {
					fmt.Fprint(w, turnAnthropic(model, turnCalls("checks_run_v1", arguments), ""))
				} else {
					fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
				}
			}, nil)
			prefix := "safe"
			if foreign {
				prefix = ""
			}
			scratch, _ := f.files(t, prefix)
			target := scratch.WorkspaceID
			if foreign {
				// A real second workspace is registered, but this context has no
				// grant or scratch binding there.
				if err := f.workspace.Close(); err != nil {
					t.Fatal(err)
				}
				other, registered := privateWorkspace(t, f.serviceFixture)
				f.workspace = other
				target = registered.ID
			}
			arguments = fmt.Sprintf(`{"schema":1,"checks":[%q]}`, target.String()+":first")
			sentinel := filepath.Join(scratch.Dir, "sentinel.txt")
			writeTestFile(t, sentinel, []byte("unchanged private scratch"))
			refs := func() []byte {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), "git", "-C", scratch.Dir, "for-each-ref", "--format=%(refname) %(objectname)")
				raw, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("refs: %v %s", err, raw)
				}
				return raw
			}
			before := refs()
			f.enable(t)
			_, start := f.send(t)
			ended, events := f.finished(t, start.TurnID)
			results := f.toolResults(t, events)
			if ended.Outcome != "finished" || len(results) != 1 || results[0].Status != "error" || results[0].Error == nil || results[0].Error.Code == "checks_read_scope" {
				t.Fatalf("ordinary authority denial missing: ending=%+v results=%+v", ended, results)
			}
			denied := false
			for _, event := range events {
				if begin, ok := event.Data.(ledger.RuntimeToolStarted); ok && begin.Operation == "checks.run" {
					t.Fatal("unauthorized call acquired a recognized checks start")
				}
				if result, ok := event.Data.(ledger.RuntimeToolResult); ok {
					denied = result.Outcome == "denied" && result.EffectReceiptSequence == 0
				}
			}
			if !denied {
				t.Fatal("ordinary denied tool result missing")
			}
			for _, typ := range []string{ledger.TypeValidationMidTurnRequested, ledger.TypeValidationMidTurnCaptured, ledger.TypeValidationMidTurnCheckStarted, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded, ledger.TypeValidationMidTurnReceipt} {
				if serviceCountRecords(t, f.service, typ) != 0 {
					t.Fatalf("unauthorized call wrote F4-152 type %s", typ)
				}
			}
			after, err := f.workspace.Scratch(t.Context(), scratch.ContextID, scratch.WorkspaceID)
			if err != nil || after != scratch || !bytes.Equal(before, refs()) || string(readTestFile(t, sentinel)) != "unchanged private scratch" {
				t.Fatalf("denied call changed scratch or refs: %+v %v", after, err)
			}
			roots, err := filepath.Glob(filepath.Join(f.root, "validation", "runs", "m*"))
			if err != nil || len(roots) != 0 {
				t.Fatalf("denied call made a capture root: %v %v", roots, err)
			}
		})
	}
	t.Run("declared_names_and_closed_arguments", func(t *testing.T) {
		t.Parallel()
		var calls []struct{ ID, Name, Arguments string }
		var posts, launches atomic.Int64
		f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
			model, _ := turnRequest(t, r)
			w.Header().Set("Content-Type", "text/event-stream")
			if posts.Add(1) == 1 {
				fmt.Fprint(w, turnAnthropic(model, calls, ""))
			} else {
				fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
			}
		}, nil)
		scratch, _ := f.files(t, "")
		if err := f.workspace.Close(); err != nil {
			t.Fatal(err)
		}
		other, registered := privateWorkspace(t, f.serviceFixture)
		f.workspace = other
		capacity := midTurnAuthorityPolicy(t, f, scratch.WorkspaceID, registered.ID)
		f.service.deps.midTurnStarted = func(uuid.UUID, int64, int) { launches.Add(1) }
		if err := f.service.AttachValidations(t.Context(), ValidationOptions{Workspace: f.workspace, Capacity: &capacity}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.service.ReconcileMidTurnChecks(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := f.service.ReconcileValidations(t.Context()); err != nil {
			t.Fatal(err)
		}
		own, foreign := scratch.WorkspaceID.String(), registered.ID.String()
		calls = []struct{ ID, Name, Arguments string }{
			{"command", "checks_run_v1", fmt.Sprintf(`{"schema":1,"checks":[%q],"command":"not executable"}`, own+":first")},
			{"env", "checks_run_v1", fmt.Sprintf(`{"schema":1,"checks":[%q],"env":{"EXTRA":"not an environment"}}`, own+":first")},
			{"undeclared", "checks_run_v1", fmt.Sprintf(`{"schema":1,"checks":[%q]}`, own+":absent")},
			{"foreign", "checks_run_v1", fmt.Sprintf(`{"schema":1,"checks":[%q]}`, foreign+":absent")},
			{"empty", "checks_run_v1", fmt.Sprintf(`{"schema":1,"checks":[%q]}`, own+":")},
			{"foreign-empty", "checks_run_v1", fmt.Sprintf(`{"schema":1,"checks":[%q]}`, foreign+":")},
		}
		if runtime.GOOS != "windows" {
			calls = append(calls, struct{ ID, Name, Arguments string }{"unsupported", "checks_run_v1", fmt.Sprintf(`{"schema":1,"checks":[%q]}`, own+":first")})
		}
		sentinel := filepath.Join(scratch.Dir, "sentinel.txt")
		writeTestFile(t, sentinel, []byte("unchanged private scratch"))
		refs := func() []byte {
			t.Helper()
			raw, err := exec.CommandContext(t.Context(), "git", "-C", scratch.Dir, "for-each-ref", "--format=%(refname) %(objectname)").CombinedOutput()
			if err != nil {
				t.Fatalf("refs: %v %s", err, raw)
			}
			return raw
		}
		before := refs()
		f.enable(t)
		_, start := f.send(t)
		ended, events := f.finished(t, start.TurnID)
		results := f.toolResults(t, events)
		if ended.Outcome != "finished" || len(results) != len(calls) || posts.Load() != 2 {
			t.Fatalf("refusal turn: %+v results=%+v calls=%d", ended, results, posts.Load())
		}
		for i, result := range results {
			wantCode, wantAllowed := "invalid_argument", ""
			switch calls[i].ID {
			case "undeclared":
				wantCode, wantAllowed = "checks_undeclared", own+":first\n"+own+":second"
			case "empty":
				wantAllowed = own + ":first\n" + own + ":second"
			case "foreign", "foreign-empty":
				wantCode = "denied"
			case "unsupported":
				wantCode = "unsupported_platform"
			}
			checkNames := calls[i].ID != "command" && calls[i].ID != "env"
			if result.Status != "error" || result.Error == nil || result.Error.Code != wantCode || checkNames && result.Error.Allowed != wantAllowed || strings.Contains(string(modelJSON(result)), "hidden_") {
				t.Errorf("%s correction: %s", calls[i].ID, modelJSON(result))
			}
		}
		for _, event := range events {
			if begin, ok := event.Data.(ledger.RuntimeToolStarted); ok {
				recognized := begin.ProviderCallID == "undeclared" || begin.ProviderCallID == "unsupported"
				if (begin.Operation == "checks.run") != recognized {
					t.Errorf("recognized start for %s: %s", begin.ProviderCallID, begin.Operation)
				}
			}
		}
		for _, typ := range []string{ledger.TypeValidationMidTurnRequested, ledger.TypeValidationMidTurnCaptured, ledger.TypeValidationMidTurnCheckStarted, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded, ledger.TypeValidationMidTurnReceipt} {
			if serviceCountRecords(t, f.service, typ) != 0 {
				t.Errorf("refusal wrote %s", typ)
			}
		}
		after, err := f.workspace.Scratch(t.Context(), scratch.ContextID, scratch.WorkspaceID)
		if err != nil || after != scratch || !bytes.Equal(before, refs()) || string(readTestFile(t, sentinel)) != "unchanged private scratch" {
			t.Errorf("refusal changed scratch or refs: %+v %v", after, err)
		}
		roots, err := filepath.Glob(filepath.Join(f.root, "validation", "runs", "m*"))
		if err != nil || len(roots) != 0 || launches.Load() != 0 {
			t.Fatalf("refusal captured or launched: %v %v %d", roots, err, launches.Load())
		}
	})
}

// These valid, activated declarations never execute: authorized calls stop at
// declaration/platform admission, and every other call fails before that.
func midTurnAuthorityPolicy(t *testing.T, f *turnFixture, own, foreign uuid.UUID) workspace.CapacityProfile {
	t.Helper()
	artifacts := map[ledger.Digest][]byte{}
	add := func(raw []byte) ledger.Digest {
		digest := ledger.Digest(sha256.Sum256(raw))
		artifacts[digest] = raw
		return digest
	}
	target := workspace.ActivationTarget{
		FieldLawSHA256:       add(readTestFile(t, "../../../contract/law/testdata/law/v1/minimal.json")),
		ValidationPolicyHash: add(readTestFile(t, "testdata/validation-policy.json")),
	}
	for _, id := range []uuid.UUID{own, foreign} {
		checks, _, err := ledger.LoadWorkspaceChecks(readTestFile(t, "../../../contract/ledger/testdata/f4/18/workspace-checks.json"))
		if err != nil {
			t.Fatal(err)
		}
		environments, _, err := ledger.LoadEnvironmentPolicy(readTestFile(t, "../../../contract/ledger/testdata/f4/18/environment-policy.json"))
		if err != nil {
			t.Fatal(err)
		}
		checks.WorkspaceID, environments.WorkspaceID = id, id
		checks.Required = []string{"first", "second"}
		checks.Hooks = []ledger.ValidationHook{}
		if id == foreign {
			checks.Required = []string{"hidden_first", "hidden_second"}
		}
		for i := range checks.Checks {
			checks.Checks[i].CheckID = checks.Required[i]
		}
		checkBody, err := checks.Encode()
		if err != nil {
			t.Fatal(err)
		}
		environmentBody, err := environments.Encode()
		if err != nil {
			t.Fatal(err)
		}
		target.WorkspacePolicies = append(target.WorkspacePolicies, ledger.WorkspacePolicy{WorkspaceID: id, CheckPolicyHash: add(checkBody), EnvironmentPolicyHash: add(environmentBody)})
	}
	slices.SortFunc(target.WorkspacePolicies, func(a, b ledger.WorkspacePolicy) int { return bytes.Compare(a.WorkspaceID[:], b.WorkspaceID[:]) })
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
	var refs []ledger.Digest
	for digest := range artifacts {
		refs = append(refs, digest)
	}
	slices.SortFunc(refs, func(a, b ledger.Digest) int { return bytes.Compare(a[:], b[:]) })
	if _, err := f.store.Append(t.Context(), []ledger.Draft{{Type: ledger.TypePolicyActivated, TypeVersion: 1, Actor: ledger.ActorCore, BodyRefs: refs, Payload: active}}); err != nil {
		t.Fatal(err)
	}
	capacity := workspace.ProvisionalCapacityProfile()
	capacity.Validation = &workspace.ValidationCapacity{Lanes: 1, QueuedJobs: 1, JobsPerPair: 1, MaterializedBytes: 1 << 24, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2, PerJob: workspace.ValidationResources{MaterializedBytes: 1 << 24, OutputBytes: 4 << 20, MemoryBytes: 1 << 30, Processes: 64, CPUUnits: 2}, MidTurnChecks: &workspace.MidTurnCheckBounds{MaxRunsPerTurn: 1, TotalMS: 900000, StopGraceMS: 5000}}
	f.workspace, _, err = workspace.Open(t.Context(), f.store, f.root, workspace.Config{Capacity: &capacity})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.service.Close(); _ = f.workspace.Close() })
	return capacity
}

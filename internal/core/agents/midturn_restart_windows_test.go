package agents

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type midTurnCrashSetup struct {
	Toolchain  string
	Manifest   []byte
	Executable ledger.Digest
	SeedRoot   string
}

type midTurnCrashSignal struct {
	Root                                string
	TurnID, PrivateGrant, ObservationID uuid.UUID
	Origin                              ledger.Origin
	Capacity                            workspace.CapacityProfile
	Setting                             LoopContextSettings
	Through                             uint64
	Requested                           ledger.ValidationMidTurnRequested
	Captured                            ledger.ValidationMidTurnCaptured
	Started                             ledger.ValidationMidTurnCheckStarted
}

func TestMidTurnChecksCrashChild(t *testing.T) {
	if os.Getenv("DWARF_MIDTURN_CRASH") != "1" {
		return
	}
	var setup midTurnCrashSetup
	if err := gob.NewDecoder(os.Stdin).Decode(&setup); err != nil {
		t.Fatal(err)
	}
	// Only the parent owns these immutable toolchain bytes and shared caches.
	// The child's ordinary fixture roots remain private to its temporary area.
	validationToolchain.Do(func() {
		validationToolchain.root, validationToolchain.manifest, validationToolchain.executable = setup.Toolchain, setup.Manifest, setup.Executable
	})
	var arguments string
	var posts atomic.Int64
	f := newValidationFixture(t, []string{midTurnHeld}, false, func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		if posts.Add(1) != 1 {
			t.Error("crash child called provider after its held tool")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, turnAnthropic(model, turnCalls("checks_run_v1", arguments), ""))
	})
	f.capacity.Validation.MidTurnChecks = midTurnBounds(8, 1800000)
	f.activate(t)
	observation := f.observe(t, f.origin)
	midTurnGrant(t, f, bindingOf(f.origin), f.registered.ID)
	arguments = midTurnArguments(f.registered.ID, false)
	notices := make(chan midTurnNativeNotice, 1)
	f.service.deps.midTurnStarted = func(run uuid.UUID, ordinal int64, pid int) { notices <- midTurnNativeNotice{run, ordinal, pid} }
	midTurnEnable(t, f, setup.SeedRoot)
	_, turn := f.send(t)
	f.service.loop.mu.Lock()
	live := f.service.loop.turns[turn.TurnID]
	f.service.loop.mu.Unlock()
	if live == nil {
		t.Fatal("crash child ended before the native start")
	}
	var native midTurnNativeNotice
	select {
	case native = <-notices:
	case <-live.done:
		run := midTurnForTurn(t, f, turn.TurnID)
		t.Fatalf("turn ended before native start: %v finish=%+v ending=%+v", live.terminalError, run.attempts[0].finish, run.ending)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	run := midTurnCopy(t, f.service, native.run)
	if native.pid <= 0 || run.capture == nil || run.attempts[0].start == nil || run.attempts[0].finish != nil || native.ordinal != 1 || posts.Load() != 1 {
		t.Fatal("crash child missed its real native-start barrier")
	}
	signal := midTurnCrashSignal{Root: f.root, TurnID: turn.TurnID, PrivateGrant: f.privateGrant, ObservationID: observation.ID, Origin: f.origin, Capacity: f.capacity, Setting: f.setting, Through: f.store.Durable(), Requested: run.request, Captured: *run.capture, Started: *run.attempts[0].start}
	if err := gob.NewEncoder(os.Stdout).Encode(signal); err != nil {
		t.Fatal(err)
	}
	var release [1]byte
	_, _ = os.Stdin.Read(release[:])
	t.Fatal("crash barrier unexpectedly released")
}

// Nesting two test directory names above the three UUIDs can exceed
// the Windows working-directory limit.
func shortMidTurnContainer(t *testing.T) string {
	t.Helper()
	parent, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	container, err := os.MkdirTemp(parent, "m")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(container); err != nil {
			t.Error(err)
		}
	})
	return container
}

func TestMidTurnChecksRestart(t *testing.T) {
	t.Parallel()
	toolchain, manifest, digest := validationPinnedToolchain(t)
	setup := midTurnCrashSetup{Toolchain: toolchain, Manifest: manifest, Executable: digest, SeedRoot: validationSeedRoot(t)}
	container := shortMidTurnContainer(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), executable, "-test.run=^TestMidTurnChecksCrashChild$")
	command.Env = append(os.Environ(), "DWARF_MIDTURN_CRASH=1", "TMP="+container, "TEMP="+container, "TMPDIR="+container)
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr, protocol bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	})
	if err := gob.NewEncoder(input).Encode(setup); err != nil {
		t.Fatal(err)
	}
	var signal midTurnCrashSignal
	if err := gob.NewDecoder(io.TeeReader(output, &protocol)).Decode(&signal); err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		waited = true
		t.Fatalf("crash child: %v stdout=%q stderr=%q", err, protocol.String(), stderr.String())
	}
	relative, err := filepath.Rel(container, signal.Root)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		t.Fatalf("child escaped temporary root: %v", err)
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	err = command.Wait()
	waited = true
	var killed *exec.ExitError
	if !errors.As(err, &killed) {
		t.Fatalf("child was not killed: %v", err)
	}

	store, recovery, err := ledgerstore.Open(signal.Root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if recovery.TruncatedBytes != 0 || store.Durable() != signal.Through {
		t.Fatalf("crash crossed its acknowledged barrier: %+v", recovery)
	}
	service, report, err := OpenPaid(t.Context(), store, signal.Root, DefaultLimits(), PaidOptions{Limits: DefaultPaidLimits()})
	if err != nil {
		t.Fatal(err)
	}
	ws, _, err := workspace.Open(t.Context(), store, signal.Root, workspace.Config{Capacity: &signal.Capacity})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	defer service.Close()
	if store.Durable() != signal.Through {
		t.Fatal("Open executed or reconciled checks")
	}
	if err := service.AttachValidations(t.Context(), ValidationOptions{Workspace: ws, Capacity: &signal.Capacity, SeedRoot: setup.SeedRoot}); err != nil {
		t.Fatal(err)
	}
	root := midTurnRoot(service.validation, signal.Requested.RunID)
	foreign := filepath.Join(root, "v"+signal.Started.ExecutionID.String(), "unrelated")
	if err := os.WriteFile(foreign, []byte("other owner"), 0600); err != nil {
		t.Fatal(err)
	}
	blocked, err := service.ReconcileMidTurnChecks(t.Context())
	if err != nil || len(blocked) != 1 || blocked[0].State != "recovery_pending" || service.validation.midTurnPending == 0 || store.Durable() != signal.Through {
		t.Fatalf("ambiguous capture was retired: %+v err=%v", blocked, err)
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	views, err := service.ReconcileMidTurnChecks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	run := midTurnCopy(t, service, signal.Requested.RunID)
	finish := run.attempts[0].finish
	if run.ending == nil || finish == nil || finish.Outcome != "interrupted" || finish.Reason != "interrupted" || finish.Attempt != nil || run.ending.Outcome != "interrupted" || run.ending.ChargedMS != run.request.BudgetMS || run.ending.ElapsedNS != nil {
		t.Fatalf("restart did not write the ordinary interruption: finish=%+v ending=%+v reports=%+v", finish, run.ending, views)
	}
	if !reflect.DeepEqual(run.request, signal.Requested) || !reflect.DeepEqual(*run.capture, signal.Captured) || !reflect.DeepEqual(*run.attempts[0].start, signal.Started) || finish.RunID != signal.Requested.RunID || finish.Ordinal != signal.Started.Ordinal || finish.CheckID != signal.Started.CheckID || finish.NativeRootID != signal.Started.NativeRootID || finish.NativeRunID != (uuid.UUID{}) {
		t.Fatal("restart changed identities, pins or invented a native execution identity")
	}
	if _, err := os.Lstat(midTurnRoot(service.validation, signal.Requested.RunID)); !errors.Is(err, os.ErrNotExist) || run.ending.ResourceState != "released" {
		t.Fatalf("interrupted check still occupies its slot: %+v %v", run.ending, err)
	}
	for _, view := range views {
		if view.RunID != run.request.RunID || filepath.IsAbs(view.Directory) {
			t.Fatalf("recovery report lost run identity or disclosed an absolute location: %+v", view)
		}
	}
	through := store.Durable()
	if _, err := service.ReconcileMidTurnChecks(t.Context()); err != nil || store.Durable() != through {
		t.Fatalf("second reconcile was not inert: %v", err)
	}
	for _, typ := range []string{ledger.TypeValidationMidTurnRequested, ledger.TypeValidationMidTurnCaptured, ledger.TypeValidationMidTurnCheckStarted, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded, ledger.TypeRuntimePaidDispatchIntent} {
		if n := serviceCountRecords(t, service, typ); n != 1 {
			t.Fatalf("restart reran or omitted %s: %d", typ, n)
		}
	}
	// The same ordering as composition: mid-turn reconciliation before the
	// saved tools and their turns, followed by ordinary validation recovery.
	closed := false
	for _, pending := range report.PendingLoops {
		if pending.ToolID != (uuid.UUID{}) {
			continue
		}
		_, err := service.ReconcileLoop(t.Context(), LoopReconciliation{CommandID: uuid.NewV7(), TurnID: pending.TurnID, ExpectedOwnerVersion: pending.OwnerVersion})
		if err != nil {
			t.Fatal(err)
		}
		if pending.TurnID == signal.TurnID {
			owner, err := service.currentContinuation(t.Context(), signal.Origin, signal.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			closed = owner.Snapshot.State == "terminal" && len(owner.Snapshot.Pending) == 0
		}
	}
	if !closed {
		t.Fatal("native quarantine held the original turn")
	}
	if _, err := service.ReconcileValidations(t.Context()); err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	free := service.validation.reconciled && service.validation.midTurnReconciled && len(service.validation.pending) == 0 && len(service.validation.live) == 0 && service.validation.recoveryPending == 0
	service.mu.Unlock()
	if !free {
		t.Fatal("recovered run retained a queue slot, lane or admission fence")
	}

	// Native turn admission proves that the same context is usable without
	// starting a second provider call in this restart-only row.
	agent := scopedBound(t, service, bindingOf(signal.Origin))
	newTurn := uuid.NewV7()
	if _, err := agent.StartTurn(t.Context(), TurnAdmission{CommandID: uuid.NewV7(), GrantID: signal.PrivateGrant, TurnID: newTurn}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.EndTurn(t.Context(), TurnEnding{CommandID: uuid.NewV7(), TurnID: newTurn, ExpectedVersion: 1, Outcome: "released"}); err != nil {
		t.Fatal(err)
	}
	if err := service.EnableTurnLoop(t.Context(), ws, LoopOptions{Contexts: []LoopContextSettings{signal.Setting}}); err != nil {
		t.Fatal(err)
	}
	view, err := service.OpenSession(t.Context(), bindingOf(signal.Origin))
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	// Cancel through the existing context before the engine's launch commit.
	// The hook holds Service.mu and returns the original drafts unchanged.
	// It prevents an extra real check while still testing owner admission.
	service.mu.Lock()
	service.deps.beforeSubmit = func(drafts []ledger.Draft) []ledger.Draft {
		for _, draft := range drafts {
			if draft.Type == ledger.TypeValidationAttemptStarted {
				start, err := ledger.DecodeValidationAttemptStarted(draft.Payload)
				if err == nil {
					if live := service.validation.live[start.ValidationID]; live != nil {
						live.cancel()
					}
				}
			}
		}
		return drafts
	}
	service.mu.Unlock()
	accepted, err := view.Do(t.Context(), validationCommand(signal.Origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: run.request.WorkspaceID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: signal.ObservationID}}))
	if err != nil {
		t.Fatalf("recovered run blocked owner validation: %v", err)
	}
	highID := accepted.Data.(session.ValidationView).ValidationID
	if _, err := view.Do(t.Context(), validationCommand(signal.Origin.ContextID, "validation.cancel", session.ValidationCancel{ValidationID: highID})); err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	live := service.validation.live[highID]
	service.mu.Unlock()
	if live != nil {
		<-live.done
	}
	service.mu.Lock()
	high := service.p.validation.requests[highID].clone()
	service.mu.Unlock()
	if high.ending == nil {
		t.Fatal("cancelled owner validation did not drain")
	}
	for _, attempt := range high.attempts {
		if attempt.started != nil || attempt.finished != nil && attempt.finished.ProcessRunID != (uuid.UUID{}) {
			t.Fatal("restart row launched an extra owner check")
		}
	}
	if serviceCountRecords(t, service, ledger.TypeValidationMidTurnCheckStarted) != 1 || serviceCountRecords(t, service, ledger.TypeRuntimePaidDispatchIntent) != 1 {
		t.Fatal("restart recovery started another native check or provider call")
	}
	t.Log("real_check_launches=1")
}

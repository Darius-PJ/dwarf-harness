package agents

import (
	"bytes"
	"encoding/gob"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type validationCrashSignal struct {
	Root     string
	ID       uuid.UUID
	Origin   ledger.Origin
	Capacity workspace.CapacityProfile
	Through  uint64
}

func TestValidationCrashChild(t *testing.T) {
	if os.Getenv("DWARF_VALIDATION_CRASH") != "1" {
		return
	}
	f := newValidationFixture(t, []string{validationBlocking}, false, nil)
	f.activate(t)
	own := f.observe(t, f.origin)
	f.attach(t, true)
	result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: own.ID}}))
	if err != nil {
		t.Fatal(err)
	}
	id := result.Data.(session.ValidationView).ValidationID
	validationEntered(t, f, id)
	signal := validationCrashSignal{Root: f.root, ID: id, Origin: f.origin, Capacity: f.capacity, Through: f.store.Durable()}
	if err := gob.NewEncoder(os.Stdout).Encode(signal); err != nil {
		t.Fatal(err)
	}
	var release [1]byte
	_, _ = os.Stdin.Read(release[:])
	t.Fatal("crash barrier unexpectedly released")
}

func TestValidationRestart(t *testing.T) {
	t.Parallel()
	container := testRoot(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), executable, "-test.run=^TestValidationCrashChild$")
	command.Env = append(os.Environ(), "DWARF_VALIDATION_CRASH=1", "TMP="+container, "TEMP="+container, "TMPDIR="+container)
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
	var signal validationCrashSignal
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
	service, _, err := Open(t.Context(), store, signal.Root, DefaultLimits())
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
		t.Fatal("opening Core executed or reconciled a check")
	}
	if err := service.AttachValidations(t.Context(), ValidationOptions{Workspace: ws, Capacity: &signal.Capacity, SeedRoot: validationSeedRoot(t)}); err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	run := service.p.validation.requests[signal.ID].attempts[0].queued.RunID
	service.mu.Unlock()
	root := filepath.Join(signal.Root, "validation", "runs", "v"+run.String())
	// Missing Prepared structure or an unexpected peer of h/n must keep
	// the reservation. Neither is permission to sweep an unrelated root.
	expectHeld := func() {
		t.Helper()
		blocked, err := service.ReconcileValidations(t.Context())
		if err != nil || len(blocked) != 1 || blocked[0].State != "recovery_pending" || service.validation.reconciled || service.validation.recoveryPending == 0 || serviceCountRecords(t, service, ledger.TypeValidationAttemptFinished) != 0 {
			t.Fatalf("ambiguous root was released: %+v %v", blocked, err)
		}
	}
	original := filepath.Join(container, "original")
	if err := os.Rename(root, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	expectHeld()
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, root); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(root, "unrelated")
	if err := os.WriteFile(foreign, []byte("other owner"), 0600); err != nil {
		t.Fatal(err)
	}
	expectHeld()
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(root, "n")
	held := filepath.Join(container, "held")
	if err := os.Rename(native, held); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(native, []byte("not a check slot"), 0600); err != nil {
		t.Fatal(err)
	}
	expectHeld()
	if err := os.Remove(native); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(held, native); err != nil {
		t.Fatal(err)
	}
	views, err := service.ReconcileValidations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].ValidationID != signal.ID || views[0].State != "interrupted" {
		t.Fatalf("restart failed to close original request: %+v", views)
	}
	if serviceCountRecords(t, service, ledger.TypeValidationAttemptStarted) != 1 || serviceCountRecords(t, service, ledger.TypeValidationAttemptFinished) != 1 {
		t.Fatal("restart executed or fabricated another attempt")
	}
	service.mu.Lock()
	request := service.p.validation.requests[signal.ID].clone()
	admissionReady := service.validation.reconciled && service.validation.recoveryPending == 0
	service.mu.Unlock()
	if !admissionReady {
		t.Fatal("proven-closed recovery left admission fenced")
	}
	finish := request.attempts[0].finished
	if finish == nil || finish.Outcome != "incomplete" || finish.Reason != "interrupted" || !finish.TreeClosed || !finish.RootExited || !finish.IOJoined || len(request.evidence) != 0 {
		t.Fatalf("recovery invented a normal result or lacks closure: %+v", finish)
	}
	if finish.Execution == nil || finish.Execution.Sandbox != "unknown" || finish.RootPID != 0 || finish.ExitKnown || finish.ProcessRunID == (uuid.UUID{}) || !closureProof(finish.ClosureProof) {
		t.Fatalf("invalid recovered execution: %+v", finish)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("positively closed recovery retained its materialized run root: %v", err)
	}
	through := store.Durable()
	if again, err := service.ReconcileValidations(t.Context()); err != nil || len(again) != 0 || store.Durable() != through {
		t.Fatalf("repeated reconciliation was not inert: %+v %v", again, err)
	}
}

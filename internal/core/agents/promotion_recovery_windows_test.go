package agents

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type promotionCrashSignal struct {
	Root, CommonDir                               string
	RequestID, ChildID, WorkspaceID, ValidationID uuid.UUID
	Origin                                        ledger.Origin
	Setting                                       LoopContextSettings
	Capacity                                      workspace.CapacityProfile
	Through                                       uint64
	BeforeMain                                    string
}

func promotionCrashChild(t *testing.T, mode string) {
	source := validationBlocking
	if mode == "before_acceptance" {
		source = validationPassing
	}
	f := newPromotionFixture(t, []string{source})
	f.edit(t, f.origin, "subject.go", "package check\n// recovered promotion\n")
	command := validationCommand(f.origin.ContextID, "promotion.request", session.PromotionRequest{WorkspaceID: f.registered.ID})
	signal := promotionCrashSignal{Root: f.root, CommonDir: f.registered.CommonDir, RequestID: command.CommandID, WorkspaceID: f.registered.ID, Origin: f.origin, Setting: f.setting, Capacity: f.capacity, BeforeMain: promotionMainRef(t, f.registered.CommonDir)}
	reached := make(chan struct{})
	barrier := func() {
		signal.Through = f.store.Durable()
		if err := gob.NewEncoder(os.Stdout).Encode(signal); err != nil {
			t.Fatal(err)
		}
		var release [1]byte
		_, _ = os.Stdin.Read(release[:])
		t.Fatal("promotion crash barrier unexpectedly released")
	}
	if mode == "before_acceptance" {
		// Workspace has already update-ref'd, but has not appended acceptance.
		// This is the existing store boundary, not a product crash seam.
		f.ledger.before = func(drafts []ledger.Draft) {
			for _, draft := range drafts {
				if draft.Type == ledger.TypePromotionAccepted {
					close(reached)
					barrier()
				}
			}
		}
	}
	if _, err := f.view.Do(t.Context(), command); err != nil {
		t.Fatal(err)
	}
	if mode != "running" {
		select {
		case <-reached:
		case <-time.After(promotionStateTimeout):
			t.Fatal("promotion pre-acceptance append barrier timed out")
		}
		promotionWaitSignal(t, make(chan struct{}), "parent crash kill", promotionBarrierTimeout)
		return
	}
	f.wait(t, command.CommandID, false)
	signal.ValidationID = promotionValidationID(t, f, command.CommandID)
	validationEntered(t, f.validationFixture, signal.ValidationID)
	f.edit(t, f.origin, "child.go", "package check\n// interrupted suffix\n")
	child := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID, Head: command.CommandID})
	signal.ChildID = child.CommandID
	barrier()
}

func promotionMainRef(t *testing.T, commonDir string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), promotionBarrierTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "git", "--git-dir", commonDir, "rev-parse", "refs/heads/main")
	body, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("promotion main ref: %s: %v", body, err)
	}
	return string(body)
}

func TestPromotionRecovery(t *testing.T) {
	if mode := os.Getenv("DWARF_PROMOTION_CRASH"); mode != "" {
		promotionCrashChild(t, mode)
		return
	}
	t.Parallel()
	for _, mode := range []string{"running", "before_acceptance"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			container := testRoot(t)
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), promotionStateTimeout)
			defer cancel()
			command := exec.CommandContext(ctx, executable, "-test.run=^TestPromotionRecovery$")
			command.Env = append(os.Environ(), "DWARF_PROMOTION_CRASH="+mode, "TMP="+container, "TEMP="+container, "TMPDIR="+container)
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
			var signal promotionCrashSignal
			if err := gob.NewDecoder(io.TeeReader(output, &protocol)).Decode(&signal); err != nil {
				_ = command.Process.Kill()
				_ = command.Wait()
				waited = true
				t.Fatalf("promotion crash child: %v stdout=%q stderr=%q", err, protocol.String(), stderr.String())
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
				t.Fatalf("child did not die at its barrier: %v", err)
			}
			store, recovery, err := ledgerstore.Open(signal.Root, ledger.Defined())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if recovery.TruncatedBytes != 0 || store.Durable() != signal.Through {
				t.Fatalf("crash crossed acknowledged ledger barrier: %+v", recovery)
			}
			service, _, err := OpenPaid(t.Context(), store, signal.Root, DefaultLimits(), PaidOptions{Limits: DefaultPaidLimits()})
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
				t.Fatal("Open launched validation or reconciled promotion")
			}
			started := serviceCountRecords(t, service, ledger.TypeValidationAttemptStarted)
			if err := service.AttachValidations(t.Context(), ValidationOptions{Workspace: ws, Capacity: &signal.Capacity, SeedRoot: validationSeedRoot(t)}); err != nil {
				t.Fatal(err)
			}
			validations, err := service.ReconcileValidations(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			promotions, err := ws.ReconcilePromotions(t.Context(), signal.WorkspaceID)
			if err != nil || promotions.Pending != "" {
				t.Fatalf("promotion reconciliation: %+v %v", promotions, err)
			}
			if err := service.StartPromotions(t.Context(), nil); err != nil {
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
			state, err := ws.PromotionState(signal.RequestID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "running" {
				if len(validations) != 1 || validations[0].ValidationID != signal.ValidationID || validations[0].State != "interrupted" || state.State.State != "interrupted" {
					t.Fatalf("running recovery: validations=%+v promotion=%+v", validations, state)
				}
				child, err := ws.PromotionState(signal.ChildID)
				if err != nil || child.State.State != "dependency_failed" || child.State.FailedRequest != signal.RequestID || child.State.LineageID != state.State.LineageID {
					t.Fatalf("local suffix reopened or lost its failed predecessor: %+v %v", child, err)
				}
				if main := promotionMainRef(t, signal.CommonDir); main != signal.BeforeMain {
					t.Fatalf("interrupted promotion changed main: %s -> %s", signal.BeforeMain, main)
				}
				service.mu.Lock()
				run := service.p.validation.requests[signal.ValidationID].clone()
				service.mu.Unlock()
				finish := run.attempts[0].finished
				if finish == nil || finish.Outcome != "incomplete" || finish.Reason != "interrupted" || !finish.TreeClosed || !finish.RootExited || !finish.IOJoined || len(run.evidence) != 0 {
					t.Fatalf("recovery invented a check result or lacks closure proof: %+v", finish)
				}
			} else {
				if len(validations) != 0 || state.State.State != "accepted" || serviceCountRecords(t, service, ledger.TypePromotionAccepted) != 1 {
					t.Fatalf("intended update did not acquire one acceptance: %+v", state)
				}
				git := exec.CommandContext(t.Context(), "git", "--git-dir", signal.CommonDir, "show", "refs/heads/main:subject.go")
				body, err := git.CombinedOutput()
				if err != nil || string(body) != "package check\n// recovered promotion\n" {
					t.Fatalf("recovered canonical effect: %q %v", body, err)
				}
			}
			t.Logf("real check launches=%d", started)
			through := store.Durable()
			service.mu.Lock()
			receipt, effect := service.p.promotions[signal.RequestID].receiptSequence, service.p.promotions[signal.RequestID].sequence
			service.mu.Unlock()
			retry, err := view.Do(t.Context(), session.Command{Schema: 1, CommandID: signal.RequestID, ContextID: signal.Origin.ContextID, Operation: "promotion.request", Arguments: session.PromotionRequest{WorkspaceID: signal.WorkspaceID}})
			if err != nil || retry.Outcome != "admitted" || retry.ReceiptSequence != receipt || retry.EffectSequence != effect || store.Durable() != through || serviceCountRecords(t, service, ledger.TypeValidationAttemptStarted) != started || serviceCountRecords(t, service, ledger.TypeGenerationDerived) != 1 {
				t.Fatalf("recovery retry captured, launched, or changed its receipt: %+v %v", retry, err)
			}
			if result, ok := retry.Data.(session.PromotionResult); !ok || result.View.State != state.State.State {
				t.Fatalf("recovery retry changed its terminal state: %+v", retry.Data)
			}
		})
	}
}

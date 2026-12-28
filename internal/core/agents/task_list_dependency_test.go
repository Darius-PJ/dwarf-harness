package agents

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestTaskInputDependency(t *testing.T) {
	t.Parallel()
	for _, stale := range []bool{false, true} {
		name := "fresh"
		if stale {
			name = "older_scratch"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var f *listFixture
			var source, target LoopContextSettings
			f = newListFixture(t, func(n int, _ []byte) listCalls {
				if n == 1 {
					return f.action(t, source, "submit")
				}
				return f.action(t, target, "submit")
			}, nil)
			ws := taskFileWorkspace(t, f.turnFixture)
			source = f.task(t, 1, false, true)
			target = f.task(t, 2, false, true, source.TaskBinding.TaskID)
			scratch, err := f.workspace.Scratch(t.Context(), source.Binding.ContextID, ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			commit := func(s workspace.Scratch, text string) {
				t.Helper()
				writer, err := f.workspace.BeginWrite(t.Context(), workspace.WriteBinding{WriterID: uuid.NewV7(), ContextID: s.ContextID, AgentID: f.origin.AgentID, TaskAgentID: f.origin.AgentID, TaskScratchID: s.ID})
				if err != nil {
					t.Fatal(err)
				}
				defer writer.Close()
				writeTestFile(t, filepath.Join(s.Dir, "seed.txt"), []byte(text))
				if _, err = writer.CommitObserved(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			commit(scratch, "not represented on main\n")
			var older workspace.Scratch
			if stale {
				older, err = f.workspace.Scratch(t.Context(), target.Binding.ContextID, ws.ID)
				if err != nil {
					t.Fatal(err)
				}
				commit(older, "keep dependent work\n")
			}
			before, err := f.workspace.ContextScratches(target.Binding.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			f.enable(t, source, target)
			f.set(t, f.on())
			v := f.stopped(t, "dependency_unlanded")
			if v.Change.RelatedTaskID != source.TaskBinding.TaskID || *v.Change.TaskBinding != *target.TaskBinding || f.posts.Load() != 1 {
				t.Fatal("wrong unlanded dependency", v)
			}
			// A real equal-tree landing records representation without launching
			// a project check or replacing the dependent working copy.
			commit(scratch, "canonical first-use sentinel\n")
			origin := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: scratch.ContextID}
			request := workspace.Request{RequestID: uuid.NewV7(), Actor: ledger.ActorOwner, ContextID: scratch.ContextID, WorkspaceID: ws.ID, Native: &workspace.PromotionAuthorization{
				Submission: ledger.PromotionSubmission{Schema: ledger.PromotionSubmissionSchema, Actor: "owner", Operation: "promotion.request", Origin: origin, Arguments: ledger.LauncherPromotionRequest{WorkspaceID: ws.ID}},
				Preflight:  func(ctx context.Context) (uint64, error) { return f.store.Durable(), ctx.Err() },
			}}
			if _, err := f.workspace.RequestPromotion(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			prepared, err := f.workspace.PreparePromotion(t.Context(), ws.ID)
			if err != nil || !prepared.NoChange {
				t.Fatalf("prepare no-change: %+v, %v", prepared, err)
			}
			landed, err := f.workspace.CompletePromotion(t.Context(), request.RequestID, prepared.Generation.GenerationID, uuid.UUID{}, 0)
			if err != nil || landed.State != workspace.RequestNoChange {
				t.Fatalf("no-change landing: %+v, %v", landed, err)
			}
			if f.status(t).Armed || f.posts.Load() != 1 {
				t.Fatal("landing armed a stopped list")
			}
			if !stale {
				f.command(t, "resume")
				if done := f.stopped(t, "list_done"); done.Change.TurnsStarted != 2 || f.posts.Load() != 2 {
					t.Fatal("fresh dependent did not finish", done)
				}
				return
			}
			through := f.store.Durable()
			_, err = f.service.SetTaskList(t.Context(), TaskListRequest{CommandID: uuid.NewV7(), AgentID: f.origin.AgentID, Action: "resume"})
			var refusal *TaskListRefusal
			if !errors.As(err, &refusal) || refusal.Reason != "dependency_stale" || refusal.RelatedTaskID != source.TaskBinding.TaskID || f.store.Durable() != through || f.posts.Load() != 1 {
				t.Fatalf("stale dependent started or wrong cause: %#v, %v", refusal, err)
			}
			after, err := f.workspace.ContextScratches(target.Binding.ContextID)
			if err != nil || !slices.Equal(before, after) || string(readTestFile(t, filepath.Join(older.Dir, "seed.txt"))) != "keep dependent work\n" {
				t.Fatal("older dependent scratch was changed", err)
			}
		})
	}
}

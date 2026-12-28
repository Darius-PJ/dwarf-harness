package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func commandRight(t *testing.T, f *changeFixture, action string, want ToolRightsOutcome) ToolRightsResult {
	t.Helper()
	got, err := f.service.ChangeToolRights(t.Context(), ToolRightsChange{CommandID: uuid.NewV7(), Agent: f.agent, Action: action, Right: "commands"})
	if err != nil || got.Outcome != want {
		t.Fatalf("%s commands: %+v %v", action, got, err)
	}
	return got
}

func folderCommand(id uuid.UUID, text string) folderCall {
	return folderCall{"call_cmd", "command_run_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"","command":%s}`, id, modelJSON(text))}
}

func commandAnswers(t *testing.T, f *turnFixture, events []session.Event) (commandEnvelope, session.CommandNotice) {
	t.Helper()
	var answer commandEnvelope
	var started, finished session.CommandNotice
	for _, e := range events {
		switch e.Type {
		case "tool.output":
			raw, err := f.service.readLoopObject(t.Context(), f.origin, e.Data.(ledger.ObjectRef))
			if err != nil || json.Unmarshal(raw, &answer) != nil {
				t.Fatalf("output: %s %v", raw, err)
			}
			if len(raw) < 2048 {
				t.Logf("tool result: %s", raw)
			}
		case "command.started":
			started = e.Data.(session.CommandNotice)
			t.Logf("%s: %s", e.Type, modelJSON(started))
		case "command.finished":
			finished = e.Data.(session.CommandNotice)
			t.Logf("%s: %s", e.Type, modelJSON(finished))
		}
	}
	if answer.Schema != 1 || started.Sequence != finished.Sequence {
		t.Fatalf("incomplete tool or command: %+v %+v %+v", answer, started, finished)
	}
	return answer, finished
}

func runFolderCommand(t *testing.T, f *changeFixture, call folderCall) (commandEnvelope, session.CommandNotice) {
	t.Helper()
	f.pending.Store([]folderCall{call})
	_, cmd := f.send(t)
	turn, events := f.finished(t, cmd.TurnID)
	if turn.Outcome != "finished" || turn.ToolDispatches != 1 {
		t.Fatalf("command turn: %+v", turn)
	}
	return commandAnswers(t, f.turnFixture, events)
}

func TestMidTurnCommandRunsAndReturns(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		return
	}
	var launches atomic.Int32
	f := newChangeFixture(t, func(deps *serviceDeps) {
		deps.runCommand = func(ctx context.Context, c winexec.Command) (winexec.Receipt, error) {
			launches.Add(1)
			return c.Run(ctx)
		}
	})
	f.right(t, "give", "folder_read", ToolsGiven)
	file := func(p string) string { return filepath.Join(f.path, p) }
	writeTestFile(t, file("empty.txt"), nil)
	writeTestFile(t, file("edit.txt"), []byte("old"))
	call := folderCommand(f.id, `echo from-copy&&echo edited>edit.txt&&echo fresh>created.txt&&move /Y empty.txt ..\home\removed.txt`)
	denied, _ := runFolderCommand(t, f, call)
	if denied.Error == nil || denied.Error.Code != "denied" || launches.Load() != 0 || f.offered.Load().(map[string]string)[call.Name] != "" {
		t.Fatalf("command without permission: %+v", denied)
	}
	commandRight(t, f, "give", ToolsGiven)
	answer, notice := runFolderCommand(t, f, call)
	description := f.offered.Load().(map[string]string)[call.Name]
	t.Logf("description: %s", description)
	data := answer.Data
	if !strings.Contains(description, f.id.String()) || len(description) > 1024 || launches.Load() != 1 || data == nil || data.Trust != "untrusted_command" || data.Outcome != "exited" || data.ExitCode == nil || *data.ExitCode != 0 || data.FilesTotal != 3 || notice.Sequence == 0 || notice.Applied != 3 {
		t.Fatalf("command: %+v %+v", answer, notice)
	}
	want := []commandFile{{"created.txt", "write", "applied", ""}, {"edit.txt", "write", "applied", ""}, {"empty.txt", "delete", "applied", ""}}
	if !slices.Equal(want, data.Files) || string(readTestFile(t, file("created.txt"))) != "fresh\r\n" || string(readTestFile(t, file("edit.txt"))) != "edited\r\n" {
		t.Fatalf("returned files: %+v", data.Files)
	}
	if _, err := os.Stat(file("empty.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deletion: %v", err)
	}
	out, stderr, err := f.service.CommandOutput(t.Context(), notice.Sequence)
	if err != nil || out != data.Stdout || !strings.Contains(out, "from-copy") || stderr != data.Stderr {
		t.Fatalf("owner output: %q %q %v", out, stderr, err)
	}
	page, err := f.service.ListFolderChanges(t.Context(), FolderChangesQuery{})
	if err != nil || len(page.Rows) != 1 || page.Rows[0].Sequence != notice.Sequence || page.Rows[0].Applied != 3 {
		t.Fatalf("group: %+v %v", page, err)
	}
	page, err = f.service.ListFolderChanges(t.Context(), FolderChangesQuery{CommandSequence: notice.Sequence})
	if err != nil || len(page.Rows) != 3 {
		t.Fatalf("entries: %+v %v", page, err)
	}
	for i, v := range page.Rows {
		if v.Path != want[2-i].Path || v.Outcome != "applied" || v.Sequence <= notice.Sequence || v.EarlierContent && !v.Kept {
			t.Fatalf("history: %+v", v)
		}
	}
	writeTestFile(t, file("created.txt"), []byte("outside"))
	for pass := range 2 {
		result, err := f.service.RestoreFolderChange(t.Context(), uuid.NewV7(), notice.Sequence)
		if err != nil || result.Restored != 2-2*pass || result.Unchanged != 2*pass || result.NotRestored != 1 || len(readTestFile(t, file("empty.txt"))) != 0 || string(readTestFile(t, file("edit.txt"))) != "old" || string(readTestFile(t, file("created.txt"))) != "outside" {
			t.Fatalf("restore: %+v %v", result, err)
		}
	}
}

func TestMidTurnCommandStopped(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		return
	}
	for _, stop := range []string{"cancelled", "right_taken"} {
		t.Run(stop, func(t *testing.T) {
			t.Parallel()
			var closed atomic.Bool
			f := newChangeFixture(t, func(deps *serviceDeps) {
				deps.runCommand = func(ctx context.Context, c winexec.Command) (winexec.Receipt, error) {
					r, err := c.Run(ctx)
					closed.Store(r.State == winexec.Closed && r.RootPID != 0 && r.RootExited && r.TreeExited)
					return r, err
				}
				deps.beforeSubmit = func(d []ledger.Draft) []ledger.Draft {
					if len(d) == 2 && d[1].Type == ledger.TypeRuntimeCommandEnded && !closed.Load() {
						t.Error("end before process-tree closure")
					}
					return d
				}
			})
			f.right(t, "give", "folder_read", ToolsGiven)
			commandRight(t, f, "give", ToolsGiven)
			f.pending.Store([]folderCall{folderCommand(f.id, `echo changed>held.txt&&for /L %i in (1,0,2) do @rem hold`)})
			_, cmd := f.send(t)
			// Wait for the real write, not merely admission or process creation.
			f.service.loop.mu.Lock()
			live := f.service.loop.turns[cmd.TurnID]
			f.service.loop.mu.Unlock()
			if live == nil {
				t.Fatal("turn closed before the command started")
			}
			for {
				paths, err := filepath.Glob(filepath.Join(f.root, "commands", "*", "runs", "*", "work", "c", "held.txt"))
				if err != nil {
					t.Fatal(err)
				}
				if len(paths) == 1 {
					if raw, _ := os.ReadFile(paths[0]); string(raw) == "changed\r\n" {
						break
					}
				}
				select {
				case <-live.done:
					_, events := f.finished(t, cmd.TurnID)
					commandAnswers(t, f.turnFixture, events)
					t.Fatal("turn ended before the held write")
				default:
					runtime.Gosched()
				}
			}
			if stop == "cancelled" {
				if _, err := f.view.Do(t.Context(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: f.origin.ContextID, Operation: "turn.cancel", Arguments: session.TurnCancel{TurnID: cmd.TurnID}}); err != nil {
					t.Fatal(err)
				}
			} else if !commandRight(t, f, "take", ToolsTaken).CommandStopped {
				t.Fatal("take did not stop the command")
			}
			_, events := f.finished(t, cmd.TurnID)
			answer, notice := commandAnswers(t, f.turnFixture, events)
			if !closed.Load() || notice.Outcome != "stopped" || notice.Closure != "closed" || notice.Reason != stop || notice.Applied != 0 || stop == "right_taken" && (answer.Error == nil || answer.Error.Code != "denied") {
				t.Fatalf("stop: %+v %+v", notice, answer)
			}
			if _, err := os.Stat(filepath.Join(f.path, "held.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("returned a stopped command's file: %v", err)
			}
		})
	}
}

func collectedCommand(c winexec.Command, changes ...winexec.CommandChange) (winexec.Receipt, error) {
	c.Collect(changes)
	return winexec.Receipt{State: winexec.Closed, Outcome: winexec.Exited, RootPID: 1, RootExited: true, TreeExited: true, ExitCodeKnown: true, OutputComplete: true, ResourcesReusable: true}, nil
}

func TestCommandReturnRules(t *testing.T) {
	t.Parallel()
	t.Run("project", func(t *testing.T) {
		t.Parallel()
		var pending atomic.Value
		f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
			model, _ := turnRequest(t, r)
			calls := pending.Swap([]folderCall(nil)).([]folderCall)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, turnAnthropic(model, calls, "done"))
		}, func(deps *serviceDeps) {
			deps.runCommand = func(_ context.Context, c winexec.Command) (winexec.Receipt, error) {
				return collectedCommand(c, winexec.CommandChange{Path: "result.txt", Data: []byte("in scratch")})
			}
		})
		scratch, _ := f.files(t, "")
		pending.Store([]folderCall{{"program", "command_run_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"","program":"cmd","args":["/d","/c","echo","echo"]}`, scratch.WorkspaceID)}})
		f.service.AttachFolders(f.workspace, testRoot(t), []string{testRoot(t)})
		commandRight(t, &changeFixture{turnFixture: f, agent: f.service.p.agents[f.origin.AgentID].directory}, "give", ToolsGiven)
		f.enable(t)
		_, cmd := f.send(t)
		_, events := f.finished(t, cmd.TurnID)
		answer, n := commandAnswers(t, f, events)
		if runtime.GOOS != "windows" {
			if n.Reason != "command_unsupported" {
				t.Fatalf("non-Windows: %+v", n)
			}
			return
		}
		if answer.Data == nil || n.Applied != 1 || !n.Project || string(readTestFile(t, filepath.Join(scratch.Dir, "result.txt"))) != "in scratch" {
			t.Fatalf("project: %+v %+v", answer, n)
		}
	})
	if runtime.GOOS != "windows" {
		return
	}
	var folder string
	f := newChangeFixture(t, func(deps *serviceDeps) {
		deps.runCommand = func(_ context.Context, c winexec.Command) (winexec.Receipt, error) {
			switch {
			case strings.Contains(string(c.CmdLine), "bounds"):
				changes := make([]winexec.CommandChange, 513)
				for i := range changes {
					changes[i].Path = fmt.Sprintf("new-%d", i)
				}
				return collectedCommand(c, changes...)
			case strings.Contains(string(c.CmdLine), "readonly"):
				return collectedCommand(c, winexec.CommandChange{Path: "forbidden.txt", Data: []byte("new")})
			default:
				if err := os.WriteFile(filepath.Join(folder, "old.txt"), []byte("outside"), 0600); err != nil {
					t.Error(err)
				}
				return collectedCommand(c, winexec.CommandChange{Path: "old.txt", Data: []byte("stale")}, winexec.CommandChange{Path: "unread.bin", Delete: true}, winexec.CommandChange{Path: "bad.bin", Cause: "not_text"}, winexec.CommandChange{Path: "ok.txt", Data: []byte("ok")})
			}
		}
	})
	folder = f.path
	commandRight(t, f, "give", ToolsGiven)
	f.right(t, "give", "folder_read", ToolsGiven)
	writeTestFile(t, filepath.Join(folder, "old.txt"), []byte("before"))
	writeTestFile(t, filepath.Join(folder, "unread.bin"), make([]byte, winexec.CommandFileBytes+1))
	a, n := runFolderCommand(t, f, folderCommand(f.id, "mixed"))
	want := []commandFile{{"bad.bin", "write", "not_applied", "not_text"}, {"ok.txt", "write", "applied", ""}, {"old.txt", "write", "not_applied", "conflict"}, {"unread.bin", "delete", "not_applied", "path_refused"}}
	if a.Data == nil || !slices.Equal(a.Data.Files, want) || a.Data.InputSkipped != 1 || n.Applied != 1 || n.NotReturned != 3 || string(readTestFile(t, filepath.Join(folder, "old.txt"))) != "outside" || string(readTestFile(t, filepath.Join(folder, "ok.txt"))) != "ok" || len(readTestFile(t, filepath.Join(folder, "unread.bin"))) != winexec.CommandFileBytes+1 {
		t.Fatalf("mixed: %+v %+v", a, n)
	}
	a, n = runFolderCommand(t, f, folderCommand(f.id, "bounds"))
	if a.Data == nil || a.Data.Reason != "command_return_bound" || n.Applied != 0 {
		t.Fatalf("bound: %+v %+v", a, n)
	}
	f.right(t, "take", "folder_change", ToolsTaken)
	a, n = runFolderCommand(t, f, folderCommand(f.id, "readonly"))
	if a.Data == nil || len(a.Data.Files) != 1 || a.Data.Files[0].Cause != "no_change_right" || n.Applied != 0 || n.NotReturned != 1 {
		t.Fatalf("read only: %+v %+v", a, n)
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 3 {
		t.Fatalf("unexpected writes: %v %v", entries, err)
	}
}

func TestCommandRecoveryAfterStop(t *testing.T) {
	if runtime.GOOS != "windows" {
		return
	}
	if stop := os.Getenv("DWARF_COMMAND_STOP"); stop != "" {
		f := newChangeFixture(t, func(deps *serviceDeps) {
			deps.runCommand = func(_ context.Context, c winexec.Command) (winexec.Receipt, error) {
				if stop == "request" {
					os.Exit(23)
				}
				return collectedCommand(c, winexec.CommandChange{Path: "a"}, winexec.CommandChange{Path: "b"}, winexec.CommandChange{Path: "c"}, winexec.CommandChange{Path: "d"})
			}
			applied := 0
			deps.afterFolderApply = func() {
				applied++
				if applied == 2 {
					os.Exit(23)
				}
			}
		})
		commandRight(t, f, "give", ToolsGiven)
		f.right(t, "give", "folder_read", ToolsGiven)
		writeTestFile(t, os.Getenv("DWARF_COMMAND_SIGNAL"), modelJSON([]string{f.root, f.path}))
		runFolderCommand(t, f, folderCommand(f.id, "four"))
		t.Fatal("child missed stop")
	}
	t.Parallel()
	for _, stop := range []string{"request", "second"} {
		t.Run(stop, func(t *testing.T) {
			container := testRoot(t)
			signal := filepath.Join(container, "signal")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestCommandRecoveryAfterStop$")
			cmd.Env = append(os.Environ(), "DWARF_COMMAND_STOP="+stop, "DWARF_COMMAND_SIGNAL="+signal, "TMP="+container, "TEMP="+container, "TMPDIR="+container)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 23 {
				t.Fatalf("child: %s %v", output, err)
			}
			var roots []string
			if json.Unmarshal(readTestFile(t, signal), &roots) != nil || len(roots) != 2 {
				t.Fatal("child signal")
			}
			want := 0
			if stop == "second" {
				want = 2
			}
			var tail uint64
			for pass := range 2 {
				tail = commandRestart(t, roots[0], want, pass, tail)
				entries, err := os.ReadDir(roots[1])
				if err != nil || len(entries) != want || want == 2 && (entries[0].Name() != "a" || entries[1].Name() != "b") {
					t.Fatalf("restart changed files: %v %v", entries, err)
				}
			}
		})
	}
}

func commandRestart(t *testing.T, root string, want, pass int, tail uint64) uint64 {
	t.Helper()
	ctx := t.Context()
	store, _, err := ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s, report, err := Open(ctx, store, root, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws, _, err := workspace.Open(ctx, store, root, workspace.Config{Capacity: &workspace.CapacityProfile{MaxFiles: 100, MaxBytes: 1 << 20, BytesInFlight: 2 << 20, CheckpointsPerPair: 4, GenerationWindow: 4}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	s.AttachFolders(ws, testRoot(t), []string{testRoot(t)})
	if _, err := s.RecoverFolderChanges(ctx); err != nil {
		t.Fatal(err)
	}
	reports, err := s.RecoverCommands(ctx)
	if err != nil || len(reports) != 1-pass {
		t.Fatalf("recovery reports: %+v %v", reports, err)
	}
	for _, r := range reports {
		if r.Applied != want || r.Unknown != 0 || r.Closure != "closed" || r.Cleanup != "removed" {
			t.Fatalf("recovery: %+v", r)
		}
		var line strings.Builder
		if err := terminal.WriteCommandRecovery(&line, r); err != nil {
			t.Fatal(err)
		}
		t.Logf("startup: %s", line.String())
	}
	for _, v := range report.PendingLoops {
		if v.ToolID != (uuid.UUID{}) {
			continue
		}
		if _, err := s.ReconcileLoop(ctx, LoopReconciliation{CommandID: uuid.NewV7(), TurnID: v.TurnID, ExpectedOwnerVersion: v.OwnerVersion}); err != nil {
			t.Fatal(err)
		}
	}
	var ends, tools int
	var seq uint64
	err = s.scan(ctx, 0, store.Durable(), func(c ledger.Commit) error {
		for _, r := range c.Records {
			switch r.Type {
			case ledger.TypeRuntimeCommandEnded:
				ends++
				seq = r.Seq
				v, err := ledger.DecodeRuntimeCommandEnded(r.Payload)
				if err != nil {
					return err
				}
				e := v.Submission.Arguments.(ledger.CommandEndArguments)
				if e.Reason != "host_lost" || want == 0 && (e.Outcome != "unknown" || e.Results != nil) || want == 2 && (e.Outcome != "exited" || e.Results == nil || e.ExitCode == nil || *e.ExitCode != 0) {
					t.Fatalf("ending: %+v", e)
				}
				if e.Results != nil {
					raw, err := s.readLoopObject(ctx, v.Submission.Origin, *e.Results)
					if err != nil {
						return err
					}
					res, err := ledger.DecodeCommandResults(raw)
					if err != nil || len(res.Entries) != 4 {
						t.Fatalf("results: %+v %v", res, err)
					}
					for i, e := range res.Entries {
						if i < 2 && (e.State != "applied" || e.Receipt == 0) || i >= 2 && (e.State != "not_applied" || e.Cause != "not_reached" || e.Receipt != 0) {
							t.Fatalf("entry: %+v", e)
						}
					}
				}
			case ledger.TypeRuntimeToolResult:
				tools++
				v, err := ledger.DecodeRuntimeToolResult(r.Payload)
				if err != nil || seq == 0 || v.EffectReceiptSequence != int64(seq) || want == 0 && v.Outcome != "unknown_effect" || want == 2 && v.Outcome != "unavailable" {
					t.Fatalf("interrupted tool: %+v %v", v, err)
				}
			}
		}
		return nil
	})
	if err != nil || ends != 1 || tools != 1 || pass == 1 && store.Durable() != tail {
		t.Fatalf("ends=%d tools=%d tail=%d before=%d: %v", ends, tools, store.Durable(), tail, err)
	}
	return store.Durable()
}

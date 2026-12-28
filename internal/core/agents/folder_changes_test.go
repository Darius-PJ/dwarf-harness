package agents

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type folderCall = struct{ ID, Name, Arguments string }

type changeFixture struct {
	*turnFixture
	path, agent      string
	id               uuid.UUID
	pending, offered atomic.Value
}

func newChangeFixture(t *testing.T, configure func(*serviceDeps)) *changeFixture {
	t.Helper()
	f := &changeFixture{path: filepath.Join(testRoot(t), "Notes")}
	if err := os.Mkdir(f.path, 0o700); err != nil {
		t.Fatal(err)
	}
	f.turnFixture = newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		calls := f.pending.Swap([]folderCall(nil)).([]folderCall)
		if len(calls) > 0 {
			var request struct {
				Tools []struct{ Name, Description string }
			}
			if err := json.Unmarshal(raw, &request); err != nil {
				t.Error(err)
			}
			offer := make(map[string]string)
			for _, tool := range request.Tools {
				offer[tool.Name] = tool.Description
			}
			f.offered.Store(offer)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, turnAnthropic(model, calls, "done"))
	}, configure)
	f.agent = f.service.p.agents[f.origin.AgentID].directory
	f.service.AttachFolders(f.workspace, testRoot(t), []string{testRoot(t)})
	if runtime.GOOS != "windows" {
		if refused := f.right(t, "give", "folder_change", ToolsFolderNotAllowed); refused.FolderReason != "unsupported" {
			t.Fatalf("unsupported give: %+v", refused)
		}
		return nil
	}
	f.id = f.right(t, "give", "folder_change", ToolsGiven).Folder.FolderID
	f.enable(t)
	return f
}

func (f *changeFixture) right(t *testing.T, action, right string, want ToolRightsOutcome) ToolRightsResult {
	t.Helper()
	got, err := f.service.ChangeToolRights(t.Context(), ToolRightsChange{CommandID: uuid.NewV7(), Agent: f.agent, Action: action, Right: right, FolderPath: f.path})
	if err != nil || got.Outcome != want {
		t.Fatalf("%s %s: %+v %v", action, right, got, err)
	}
	return got
}

func changeDigest(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func (f *changeFixture) call(name, op, path, expected, more string) folderCall {
	return folderCall{name, "file_" + op + "_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":%q,"expected_sha256":%q%s}`, f.id, path, expected, more)}
}

type folderAnswer struct {
	Status string               `json:"status"`
	Error  *modelToolCorrection `json:"error"`
	Data   struct {
		Path     string `json:"path"`
		NewPath  string `json:"new_path"`
		SHA256   string `json:"sha256"`
		Previous string `json:"previous_sha256"`
		Bytes    int    `json:"bytes"`
		Deleted  bool   `json:"deleted"`
	} `json:"data"`
}

func (f *changeFixture) run(t *testing.T, calls ...folderCall) ([]folderAnswer, []session.FolderNotice) {
	t.Helper()
	f.pending.Store(calls)
	command, _ := f.send(t)
	result, events := f.finished(t, command.Arguments.(session.MessageSend).TurnID)
	if result.Outcome != "finished" || result.ToolDispatches != int64(len(calls)) {
		t.Fatalf("%s: %+v", calls[0].ID, result)
	}
	var answers []folderAnswer
	var notices []session.FolderNotice
	for _, event := range events {
		switch event.Type {
		case "tool.output":
			raw, err := f.service.readLoopObject(t.Context(), f.origin, event.Data.(ledger.ObjectRef))
			var answer folderAnswer
			if err != nil || json.Unmarshal(raw, &answer) != nil {
				t.Fatalf("tool output: %q %v", raw, err)
			}
			t.Logf("answer %s: %s", calls[len(answers)].ID, raw)
			answers = append(answers, answer)
		case "folder.finished":
			notices = append(notices, event.Data.(session.FolderNotice))
		}
	}
	if len(answers) != len(calls) {
		t.Fatalf("%d answers to %d calls", len(answers), len(calls))
	}
	return answers, notices
}

func (f *changeFixture) applied(t *testing.T, call folderCall) (folderAnswer, session.FolderNotice) {
	t.Helper()
	answers, notices := f.run(t, call)
	if answers[0].Status != "ok" || len(notices) != 1 || notices[0].Outcome != "ok" || notices[0].Native != "applied" || notices[0].Change == 0 || notices[0].FolderID != f.id {
		t.Fatalf("%s: %+v %+v", call.ID, answers, notices)
	}
	return answers[0], notices[0]
}

func (f *changeFixture) checkFile(t *testing.T, path, want string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(f.path, path))
	if err != nil || string(body) != want {
		t.Fatalf("%s: got %q %v, want %q", path, body, err, want)
	}
}
func (f *changeFixture) absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(f.path, path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s not absent: %v", path, err)
	}
}
func (f *changeFixture) reopen(t *testing.T) {
	t.Helper()
	if report := serviceReopenPaid(t, f.turnFixture); len(report.PendingLoops) != 0 || len(report.Issues) != 0 {
		t.Fatalf("reopen: %+v", report)
	}
	f.service.AttachFolders(f.workspace, testRoot(t), []string{testRoot(t)})
}

func TestLoopFolderChange(t *testing.T) {
	t.Parallel()
	var take atomic.Bool
	var f *changeFixture
	f = newChangeFixture(t, func(deps *serviceDeps) {
		deps.afterFolderApply = func() {
			if !take.Swap(false) {
				return
			}
			// No gate is available here: a take must not need it.
			got, err := f.service.ChangeToolRights(t.Context(), ToolRightsChange{CommandID: uuid.NewV7(), Agent: f.agent, Action: "take", Right: "folder_change", FolderPath: f.path})
			if err != nil || got.Outcome != ToolsTaken {
				t.Errorf("take during turn: %+v %v", got, err)
			}
		}
	})
	if f == nil {
		return
	}
	const path = "sub/note.txt"
	first, second := changeDigest("red"), changeDigest("blue")
	create := f.call("create", "write", path, "absent", `,"text":"red"`)
	answer, notice := f.applied(t, create)
	if !notice.Created || answer.Data.SHA256 != first || answer.Data.Bytes != 3 || answer.Data.Previous != "" {
		t.Fatalf("create: %+v %+v", answer, notice)
	}
	f.checkFile(t, path, "red")
	offer := f.offered.Load().(map[string]string)
	for _, name := range []string{"file_write_v1", "file_edit_v1", "file_rename_v1", "file_delete_v1"} {
		desc := offer[name]
		t.Logf("description %s: %s", name, desc)
		if !strings.Contains(desc, f.id.String()) || strings.Contains(desc, filepath.Base(filepath.Dir(f.path))) {
			t.Fatalf("incorrect change offer: %s", desc)
		}
	}
	if offer["file_read_v1"] != "" || offer["file_search_v1"] != "" {
		t.Fatal("change also offered read")
	}
	edit := f.call("edit", "edit", path, first, `,"old_text":"red","new_text":"blue"`)
	answer, _ = f.applied(t, edit)
	if answer.Data.SHA256 != second || answer.Data.Previous != first || answer.Data.Bytes != 4 {
		t.Fatalf("edit: %+v", answer)
	}
	f.checkFile(t, path, "blue")
	bad, notices := f.run(t, f.call("stale", "delete", path, first, ""))
	if bad[0].Error == nil || bad[0].Error.Code != "conflict" || len(notices) != 1 || notices[0].Cause != "folder_conflict" || notices[0].Change != 0 {
		t.Fatalf("stale digest: %+v %+v", bad, notices)
	}
	f.checkFile(t, path, "blue")
	answer, notice = f.applied(t, f.call("rename", "rename", path, second, `,"new_path":"a"`))
	if answer.Data.Path != path || answer.Data.NewPath != "a" || answer.Data.SHA256 != second || notice.NewPath != "a" {
		t.Fatalf("move: %+v %+v", answer, notice)
	}
	f.absent(t, path)
	f.checkFile(t, "a", "blue")
	answer, _ = f.applied(t, f.call("delete", "delete", "a", second, ""))
	if !answer.Data.Deleted || answer.Data.Previous != second {
		t.Fatalf("delete: %+v", answer)
	}
	f.absent(t, "a")
	f.right(t, "give", "folder_read", ToolsGiven)
	take.Store(true)
	bad, notices = f.run(t, create, f.call("after-take", "delete", path, first, ""))
	if len(notices) != 1 || notices[0].Native != "applied" || notices[0].Outcome != "denied" || notices[0].Change == 0 {
		t.Fatalf("lost withheld change: %+v", notices)
	}
	for _, refusal := range bad {
		if refusal.Error == nil || refusal.Error.Code != "denied" || refusal.Error.Folder != nil {
			t.Fatalf("disclosed after take: %+v", refusal)
		}
	}
	f.checkFile(t, path, "red")
	read := folderCall{"read", "file_read_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":%q,"max_bytes":4096}`, f.id, path)}
	bad, readNotices := f.run(t, f.call("read-only", "delete", path, first, ""), read)
	if bad[1].Status != "ok" || bad[1].Data.SHA256 != first || len(readNotices) != 1 || readNotices[0].Operation != "folder.read" {
		t.Fatalf("read after change take: %+v %+v", bad, readNotices)
	}
	if bad[0].Error == nil || bad[0].Error.Code != "denied" || f.offered.Load().(map[string]string)["file_delete_v1"] != "" {
		t.Fatalf("read-only change: %+v", bad)
	}
	f.checkFile(t, path, "red")
	f.reopen(t)
	rights, err := f.service.ListToolRights(t.Context(), ToolRightsList{Agent: f.agent, Limit: 1})
	if err != nil || len(rights.Agents) != 1 {
		t.Fatalf("reopened rights: %+v %v", rights, err)
	}
	readHeld := false
	for _, right := range rights.Agents[0].Rights {
		if right.Folder.FolderID == f.id {
			if right.Right == "folder_change" {
				t.Fatal("reopen restored the taken change right")
			}
			readHeld = readHeld || right.Right == "folder_read"
		}
	}
	if !readHeld {
		t.Fatal("reopen lost the read right")
	}
	page, err := f.service.ListFolderChanges(t.Context(), FolderChangesQuery{Agent: f.agent, Limit: 2})
	if err != nil || len(page.Rows) != 2 || page.Rows[0].Sequence != notices[0].Change || !page.Rows[1].Deleted || !page.Rows[1].Kept || page.KeptBytes != 7 || page.NextBefore != page.Rows[1].Sequence {
		t.Fatalf("history: %+v %v", page, err)
	}
	t.Logf("history: %s", modelJSON(page))
	older, err := f.service.ListFolderChanges(t.Context(), FolderChangesQuery{BeforeSequence: page.NextBefore, ThroughSequence: &page.ThroughSequence})
	if err != nil || len(older.Rows) != 3 || older.Rows[0].NewPath != "a" || !older.Rows[2].Created || older.NextBefore != 0 {
		t.Fatalf("older changes: %+v %v", older, err)
	}
}

func TestFolderRestore(t *testing.T) {
	t.Parallel()
	f := newChangeFixture(t, nil)
	if f == nil {
		return
	}
	ctx := t.Context()
	const path = "sub/entry"
	old, newer := changeDigest("old"), changeDigest("new")
	_, rows := f.run(t,
		f.call("create", "write", path, "absent", `,"text":"old"`),
		f.call("edit", "edit", path, old, `,"old_text":"old","new_text":"new"`),
		f.call("rename", "rename", path, newer, `,"new_path":"a"`),
		f.call("delete", "delete", "a", newer, ""))
	if len(rows) != 4 {
		t.Fatalf("change rows: %+v", rows)
	}
	f.right(t, "take", "folder_change", ToolsTaken)
	f.reopen(t)
	put := func(id uuid.UUID, seq uint64, outcome, reason string) FolderRestoreResult {
		t.Helper()
		got, err := f.service.RestoreFolderChange(ctx, id, seq)
		t.Logf("restore @%d: %s", seq, modelJSON(got))
		if err != nil || got.Outcome != outcome || got.Reason != reason || (outcome == "applied") != (got.Sequence != 0) {
			t.Fatalf("restore @%d: %+v %v", seq, got, err)
		}
		return got
	}
	id := uuid.NewV7()
	undo := put(id, rows[3].Change, "applied", "")
	f.checkFile(t, "a", "new")
	put(uuid.NewV7(), rows[2].Change, "applied", "")
	f.absent(t, "a")
	f.checkFile(t, path, "new")
	if retry := put(id, rows[3].Change, "applied", ""); !retry.Replayed || retry.Sequence != undo.Sequence {
		t.Fatalf("restore retried: %+v", retry)
	}
	f.absent(t, "a")
	attempt, err := f.service.ListFolderChanges(ctx, FolderChangesQuery{Attempt: id})
	if err != nil || attempt.AttemptOutcome != "applied" || attempt.AttemptSequence != undo.Sequence {
		t.Fatalf("lost reply: %+v %v", attempt, err)
	}
	if _, err := f.service.RestoreFolderChange(ctx, id, rows[1].Change); !errors.Is(err, ErrCommandMismatch) {
		t.Fatalf("reused command: %v", err)
	}
	reverseEdit := put(uuid.NewV7(), rows[1].Change, "applied", "")
	f.checkFile(t, path, "old")
	put(uuid.NewV7(), reverseEdit.Sequence, "applied", "")
	f.checkFile(t, path, "new")
	writeTestFile(t, filepath.Join(f.path, path), []byte("outside"))
	put(uuid.NewV7(), rows[1].Change, "refused", "folder_conflict")
	f.checkFile(t, path, "outside")
	if err := os.Rename(filepath.Join(f.path, path), filepath.Join(f.path, "saved")); err != nil {
		t.Fatal(err)
	}
	put(uuid.NewV7(), rows[1].Change, "applied", "")
	f.checkFile(t, path, "old")
	f.checkFile(t, "saved", "outside")
	put(uuid.NewV7(), rows[1].Change, "unchanged", "")
	// The oldest kept copy (the edit's) must leave to keep the just-deleted file.
	f.service.folderCopies.limit = 12
	creation := put(uuid.NewV7(), rows[0].Change, "applied", "")
	f.absent(t, path)
	if !creation.FoldersMayRemain {
		t.Fatal("missing subfolder hint")
	}
	put(uuid.NewV7(), rows[1].Change, "refused", "folder_copy_gone")
	put(uuid.NewV7(), creation.Sequence, "applied", "")
	f.checkFile(t, path, "old")
	f.reopen(t)
	count, n, err := f.service.ClearFolderCopies(ctx)
	if err != nil || count != 4 || n != 12 {
		t.Fatalf("cleared %d files, %d bytes: %v", count, n, err)
	}
	put(uuid.NewV7(), rows[3].Change, "refused", "folder_copy_gone")
	f.checkFile(t, path, "old")
}

// Exit from the hook itself: a graceful Close would finish the pending tool.
// The parent waits for exit before opening the store or touching the target.
func TestFolderRecoveryAfterStop(t *testing.T) {
	if where := os.Getenv("DWARF_FOLDER_STOP"); where != "" {
		stop := func() { os.Exit(23) }
		f := newChangeFixture(t, func(deps *serviceDeps) {
			if where == "intent" {
				deps.afterFolderIntent = stop
			} else {
				deps.afterFolderApply = stop
			}
		})
		writeTestFile(t, filepath.Join(f.path, "entry"), []byte("old"))
		writeTestFile(t, os.Getenv("DWARF_FOLDER_SIGNAL"), modelJSON([]string{f.root, f.path}))
		f.run(t, f.call("replace", "write", "entry", changeDigest("old"), `,"text":"new"`))
		t.Fatal("child missed stop")
	}
	t.Parallel()
	if runtime.GOOS != "windows" {
		newChangeFixture(t, nil)
		return
	}
	for _, row := range []struct{ stop, content, outcome, tool string }{
		{"intent", "old", "not_applied", "unavailable"},
		{"rename", "new", "applied", "unavailable"},
		{"outside", "outside", "unknown", "unknown_effect"},
	} {
		t.Run(row.stop, func(t *testing.T) {
			container := testRoot(t)
			signal := filepath.Join(container, "signal")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestFolderRecoveryAfterStop$")
			cmd.Env = append(os.Environ(), "DWARF_FOLDER_STOP="+row.stop, "DWARF_FOLDER_SIGNAL="+signal, "TMP="+container, "TEMP="+container, "TMPDIR="+container)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 23 {
				t.Fatalf("stop %s: %v %s", row.stop, err, output)
			}
			var roots []string
			if err := json.Unmarshal(readTestFile(t, signal), &roots); err != nil || len(roots) != 2 {
				t.Fatalf("child signal: %v", err)
			}
			path := filepath.Join(roots[1], "entry")
			if row.stop == "outside" {
				writeTestFile(t, path, []byte("outside"))
			}
			before, err := os.Stat(path)
			if err != nil || !os.SameFile(before, before) || string(readTestFile(t, path)) != row.content {
				t.Fatalf("file at stop: %v", err)
			}
			for pass := range 2 {
				checkFolderRestart(t, roots[0], row.outcome, row.tool, pass)
				after, err := os.Stat(path)
				if err != nil || !os.SameFile(before, after) || string(readTestFile(t, path)) != row.content {
					t.Fatalf("recovery touched the file: %v", err)
				}
			}
		})
	}
}

func checkFolderRestart(t *testing.T, root, outcome, tool string, pass int) {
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
	reports, err := s.RecoverFolderChanges(ctx)
	if err != nil || len(reports) != 1-pass {
		t.Fatalf("recovery %d: %+v %v", pass, reports, err)
	}
	for _, r := range reports {
		if r.Outcome != outcome || r.Change == 0 || r.Path != "entry" || r.Folder != "Notes" || r.Reason == "" {
			t.Fatalf("recovery line: %+v", r)
		}
		var line strings.Builder
		if err := terminal.WriteFolderRecovery(&line, r); err != nil {
			t.Fatal(err)
		}
		t.Logf("startup: %s", line.String())
	}
	for _, pending := range report.PendingLoops {
		if pending.ToolID != (uuid.UUID{}) {
			continue
		}
		if _, err := s.ReconcileLoop(ctx, LoopReconciliation{CommandID: uuid.NewV7(), TurnID: pending.TurnID, ExpectedOwnerVersion: pending.OwnerVersion}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.ListFolderChanges(ctx, FolderChangesQuery{})
	if err != nil || len(page.Rows) != 1 || !page.Rows[0].Kept || page.Rows[0].Outcome != outcome {
		t.Fatalf("history after recovery: %+v %v", page, err)
	}
	var results, tools int
	var receipt uint64
	err = s.scan(ctx, 0, store.Durable(), func(c ledger.Commit) error {
		for _, r := range c.Records {
			switch r.Type {
			case ledger.TypeRuntimeFolderChangeResult:
				results++
				receipt = r.Seq
			case ledger.TypeRuntimeToolResult:
				tools++
				v, err := ledger.DecodeRuntimeToolResult(r.Payload)
				if err != nil || v.Outcome != tool || receipt == 0 || int64(receipt) != v.EffectReceiptSequence {
					return fmt.Errorf("recovered tool: %+v %v", v, err)
				}
			}
		}
		return nil
	})
	if err != nil || results != 1 || tools != 1 {
		t.Fatalf("%d decisions, %d tools: %v", results, tools, err)
	}
}

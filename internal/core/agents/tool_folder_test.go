package agents

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestLoopFolderReadOnlyAgent(t *testing.T) {
	t.Parallel()
	type call = struct{ ID, Name, Arguments string }
	var pending, offered, response atomic.Value
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		calls := pending.Swap([]call(nil)).([]call)
		if len(calls) > 0 {
			var request struct {
				Tools []struct{ Name, Description string }
			}
			if err := json.Unmarshal(raw, &request); err != nil {
				t.Error(err)
			}
			descriptions := make(map[string]string)
			for _, tool := range request.Tools {
				descriptions[tool.Name] = tool.Description
			}
			offered.Store(descriptions)
		} else {
			response.Store(raw)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, turnAnthropic(model, calls, "done"))
	}, nil)
	ctx := t.Context()
	s, general := f.service, bindingOf(f.origin)
	agent := s.p.agents[general.AgentID].directory
	root := testRoot(t)
	folder := filepath.Join(root, "undisclosed-parent", "Notes")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	request := func(action, right, path string) ToolRightsChange {
		return ToolRightsChange{CommandID: uuid.NewV7(), Agent: agent, Action: action, Right: right, FolderPath: path}
	}
	change := func(req ToolRightsChange, want ToolRightsOutcome) ToolRightsResult {
		t.Helper()
		got, err := s.ChangeToolRights(ctx, req)
		if err != nil || got.Outcome != want {
			t.Fatalf("%s %s %q: %+v %v", req.Action, req.Right, req.FolderPath, got, err)
		}
		t.Logf("%s %s %q: %s %s %s %q replayed=%t", req.Action, req.Right, req.FolderPath, got.Outcome, got.FolderReason, got.Folder.FolderID, got.FolderName, got.Replayed)
		return got
	}
	give := request("give", "folder_read", folder)
	program, appData := testRoot(t), testRoot(t)
	if runtime.GOOS != "windows" {
		s.AttachFolders(f.workspace, program, []string{appData})
		if result := change(give, ToolsFolderNotAllowed); result.FolderReason != "unsupported" {
			t.Fatalf("unsupported platform: %+v", result)
		}
		return
	}
	scratch, _ := f.files(t, "")
	const seed = "existing project content\n"
	writeTestFile(t, filepath.Join(scratch.Dir, "seed.txt"), []byte(seed))
	s.AttachFolders(f.workspace, program, []string{appData})
	repo := testRoot(t)
	for _, dir := range []string{"objects", "refs"} {
		if err := os.Mkdir(filepath.Join(repo, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(repo, "HEAD"), []byte("ref: refs/heads/main\n"))
	for _, path := range []string{appData, repo} {
		if got := change(request("give", "folder_read", path), ToolsFolderNotAllowed); got.FolderReason != "protected" {
			t.Fatalf("protected place: %+v", got)
		}
	}
	change(request("give", "folder_read", "Notes"), ToolsFolderPathInvalid)
	other := filepath.Join(root, "other", "Notes")
	for _, dir := range []string{other, filepath.Join(folder, ".git"), filepath.Join(folder, "sub")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const content = "private folder text\n"
	writeTestFile(t, filepath.Join(folder, "sub", "note.txt"), []byte(content))
	writeTestFile(t, filepath.Join(folder, "binary"), []byte{0xff})
	writeTestFile(t, filepath.Join(folder, "big"), bytes.Repeat([]byte("z"), 4097))
	outside := filepath.Join(root, "outside.txt")
	writeTestFile(t, outside, []byte("outside content"))
	link, skipped := "link.txt", int64(2)
	if err := os.Link(outside, filepath.Join(folder, link)); err != nil {
		t.Logf("hard link refused by host (%v); using Git data for refusal", err)
		link, skipped = ".git/HEAD", 1
	}
	// The two grants share numbering, never access to each other's files.
	first := change(request("give", "folder_change", other), ToolsGiven)
	given := change(give, ToolsGiven)
	if !first.ColonyUpgraded || given.ColonyUpgraded || given.FolderName != "Notes (2)" {
		t.Fatalf("first and second gives: %+v %+v", first, given)
	}
	id := given.Folder.FolderID
	page, err := s.ListToolRights(ctx, ToolRightsList{Agent: agent, Limit: 1})
	if err != nil || len(page.Agents) != 1 {
		t.Fatalf("rights page: %+v %v", page, err)
	}
	for _, right := range []ToolRightsResult{first, given} {
		if !slices.ContainsFunc(page.Agents[0].Rights, func(row ToolRightRow) bool {
			return row.Right == right.Right && row.Folder == right.Folder && row.FolderName == right.FolderName && row.AgentWide
		}) {
			t.Fatalf("missing folder right: %+v", page)
		}
	}
	work := f.workSetting(t, 83100, "Later")
	peer := f.contextSetting(t, registerPrivate(t, s, 61000))
	f.enable(t, work, peer)
	open := func(b Binding) session.Session {
		t.Helper()
		view, err := s.OpenSession(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(view.Close)
		return view
	}
	type output struct {
		Status string               `json:"status"`
		Data   json.RawMessage      `json:"data"`
		Error  *modelToolCorrection `json:"error"`
	}
	run := func(view session.Session, b Binding, calls ...call) (uuid.UUID, map[string]string, []output) {
		t.Helper()
		pending.Store(calls)
		response.Store([]byte(nil))
		start, err := view.Do(ctx, turnMessage(b.ContextID, "Inspect the files"))
		if err != nil {
			t.Fatal(err)
		}
		result, events := f.finishedFor(t, view, start.TurnID)
		if result.Outcome != "finished" || result.ToolDispatches != int64(len(calls)) {
			t.Fatalf("turn %s: %+v", calls[0].ID, result)
		}
		wire := response.Load().([]byte)
		if len(wire) == 0 || bytes.Contains(wire, []byte("undisclosed-parent")) || bytes.Contains(wire, []byte("outside content")) {
			t.Fatalf("missing continuation or private path/content sent on %s", calls[0].ID)
		}
		var results []output
		for _, event := range events {
			if event.Type != "tool.output" {
				continue
			}
			origin := ledger.Origin{AgentID: event.AgentID, SessionID: event.ExecutionSessionID, ContextID: event.ContextID}
			raw, err := s.readLoopObject(ctx, origin, event.Data.(ledger.ObjectRef))
			var got output
			if err != nil || json.Unmarshal(raw, &got) != nil {
				t.Fatalf("result: %s %v", raw, err)
			}
			t.Logf("%s: %s", calls[len(results)].ID, raw)
			results = append(results, got)
		}
		if len(results) != len(calls) {
			t.Fatalf("got %d results for %d calls", len(results), len(calls))
		}
		return start.TurnID, offered.Load().(map[string]string), results
	}
	read := func(name string, folderID uuid.UUID, path string) call {
		return call{name, "file_read_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":%q,"max_bytes":4096}`, folderID, path)}
	}
	search := func(mode, query string) call {
		return call{mode, "file_search_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"","mode":%q,"query":%q,"max_bytes":4096}`, id, mode, query)}
	}
	checkRead := func(got output, text string) {
		t.Helper()
		var file struct {
			SHA256, Text string
			Bytes        int
		}
		if got.Status != "ok" || json.Unmarshal(got.Data, &file) != nil || file.Text != text || file.Bytes != len(text) || file.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(text))) {
			t.Fatalf("bad read: %+v %s", got, got.Data)
		}
	}
	_, _, generalResults := run(f.view, general,
		read("general", id, "sub/note.txt"), read("project", scratch.WorkspaceID, "seed.txt"),
		call{"different-context", "file_read_v1", fmt.Sprintf(`{"schema":1,"workspace_id":%q,"task_context_id":%q,"path":"sub/note.txt","max_bytes":4096}`, id, work.Binding.ContextID)})
	checkRead(generalResults[0], content)
	checkRead(generalResults[1], seed)
	turn, offer, later := run(f.view, work.Binding,
		read("later", id, "sub/note.txt"), search("path", ""), search("text", "folder"),
		read("link", id, link), read("absent", id, "missing"), read("oversize", id, "big"),
		read("binary", id, "binary"), read("change-only", first.Folder.FolderID, "sub/note.txt"))
	checkRead(later[0], content)
	if !bytes.Contains(response.Load().([]byte), []byte("private folder text")) {
		t.Fatal("read text not delivered")
	}
	for _, name := range []string{"file_read_v1", "file_search_v1"} {
		desc := offer[name]
		t.Logf("%s: %s", name, desc)
		if !strings.Contains(desc, fmt.Sprintf(`%q = workspace_id %s`, given.FolderName, id)) || strings.Contains(desc, "undisclosed-parent") || strings.Contains(desc, first.Folder.FolderID.String()) {
			t.Fatalf("wrong folder disclosure: %s", desc)
		}
	}
	for _, name := range []string{"file_write_v1", "file_edit_v1", "file_rename_v1", "file_delete_v1"} {
		if !strings.Contains(offer[name], first.Folder.FolderID.String()) || strings.Contains(offer[name], id.String()) {
			t.Fatalf("wrong change authority for %s: %s", name, offer[name])
		}
	}
	var listing, text loopSearchResult
	if json.Unmarshal(later[1].Data, &listing) != nil || listing.Incomplete || listing.Skipped != skipped || !slices.Equal(listing.Matches, []loopSearchMatch{{Path: "big"}, {Path: "binary"}, {Path: "sub"}, {Path: "sub/note.txt"}}) {
		t.Fatalf("listing: %s", later[1].Data)
	}
	if json.Unmarshal(later[2].Data, &text) != nil || !text.Incomplete || text.Skipped != skipped+1 || len(text.Matches) != 1 || text.Matches[0].Path != "sub/note.txt" || text.Matches[0].Line != 1 {
		t.Fatalf("bounded text search: %s", later[2].Data)
	}
	for i, want := range []struct{ code, cause, path string }{{"denied", "folder_path_refused", link}, {"unavailable", "folder_file_absent", "missing"}, {"too_large", "folder_not_text", "big"}, {"unavailable", "folder_not_text", "binary"}} {
		got := later[i+3].Error
		if got == nil || got.Code != want.code || got.Folder == nil || *got.Folder != (folderFailure{Cause: want.cause, Path: want.path}) {
			t.Fatalf("refusal for %s: %+v", want.path, got)
		}
	}
	denied := func(got output) {
		t.Helper()
		if got.Status != "error" || got.Error == nil || got.Error.Code != "denied" || got.Error.Folder != nil || got.Data != nil {
			t.Fatalf("expected generic denial: %+v", got)
		}
	}
	denied(generalResults[2])
	denied(later[7])
	refused := func(view session.Session, b Binding, name string) {
		t.Helper()
		_, offer, results := run(view, b, read(name, id, "sub/note.txt"))
		if offer["file_read_v1"] != "" || offer["file_search_v1"] != "" {
			t.Fatalf("%s still offered folder tools", name)
		}
		denied(results[0])
	}
	refused(open(peer.Binding), peer.Binding, "other-agent")
	moved := filepath.Join(root, "moved")
	if err := os.Rename(folder, moved); err != nil {
		t.Fatal(err)
	}
	take := request("take", "folder_read", strings.ToLower(filepath.ToSlash(folder))+"/")
	change(take, ToolsTaken)
	if !change(give, ToolsGiven).Replayed || !change(take, ToolsTaken).Replayed {
		t.Fatal("lost-reply lookup consulted today's disk or rights")
	}
	refused(f.view, work.Binding, "after-take")
	change(request("take", "folder_change", ""), ToolsTaken)
	if err := os.Rename(moved, folder); err != nil {
		t.Fatal(err)
	}
	if restored := change(request("give", "folder_read", folder), ToolsGiven); restored.Folder != given.Folder || restored.FolderName != "Notes" {
		t.Fatalf("re-give after take: %+v", restored)
	}
	_, history := f.finishedFor(t, open(general), turn)
	for _, event := range history {
		if notice, ok := event.Data.(session.FolderNotice); ok && event.Type == "folder.finished" && notice.Path == link && notice.Operation == "folder.read" && notice.Folder == given.FolderName && notice.FolderID == id && notice.FolderPath == given.Folder.Path && notice.Outcome == "denied" && notice.Cause == "folder_path_refused" {
			t.Logf("fresh session: %s", modelJSON(notice))
			return
		}
	}
	t.Fatal("fresh session lost the original folder name or refusal")
}

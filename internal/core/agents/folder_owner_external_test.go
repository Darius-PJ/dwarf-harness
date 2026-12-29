package agents_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// Discard only a real applied reply, after the host has committed the change.
type loseRestoreReply struct {
	*launcherclient.Client
	wire *gatedTerminalTransport
}

func (c loseRestoreReply) RestoreFolder(ctx context.Context, id uuid.UUID, a launcher.FolderRestore) (launcher.FolderRestoreResult, error) {
	v, err := c.Client.RestoreFolder(ctx, id, a)
	if err == nil && v.Outcome == "applied" {
		_ = c.wire.Close()
		<-c.Done()
		return launcher.FolderRestoreResult{}, launcherclient.ErrConnectionLost
	}
	return v, err
}

func (c loseRestoreReply) ChangeServices(ctx context.Context, id uuid.UUID, q launcher.ServicesChange) (launcher.ServicesChangeResult, error) {
	v, err := c.Client.ChangeServices(ctx, id, q)
	if err == nil && v.Sequence != 0 {
		_ = c.wire.Close()
		<-c.Done()
		return launcher.ServicesChangeResult{}, launcherclient.ErrConnectionLost
	}
	return v, err
}

func ownerWindow(t *testing.T, ctx context.Context, fixture agents.TerminalHostFixture) (*terminalView, string, *gatedTerminalTransport, <-chan *gatedTerminalTransport, func()) {
	t.Helper()
	stop, _, _, _ := startTerminalHost(t, ctx, fixture)
	h, agent, transport, reopened := openOwnerWindow(t, ctx, fixture, true)
	return h, agent, transport, reopened, stop
}

func openOwnerWindow(t *testing.T, ctx context.Context, fixture agents.TerminalHostFixture, loseReply bool) (*terminalView, string, *gatedTerminalTransport, <-chan *gatedTerminalTransport) {
	t.Helper()
	client, transport, rows := terminalClient(t, ctx, fixture)
	connect := func(ctx context.Context, c *launcherclient.Client, rows []launcher.SessionRow) (terminal.Connection, error) {
		status, err := c.Status(ctx)
		if err != nil {
			c.Close()
			return terminal.Connection{}, err
		}
		a := terminal.Agent{AgentID: rows[0].AgentID, Name: rows[0].AgentName, SessionID: rows[0].SessionID, Session: c.Open(rows)}
		for _, row := range rows {
			a.Contexts = append(a.Contexts, terminal.Context{ContextID: row.ContextID, Title: row.Title})
		}
		return terminal.Connection{Agents: []terminal.Agent{a}, HostStatus: &status, HostID: c.Welcome.HostID, ConnectionID: c.Welcome.ConnectionID, Tools: c, Services: c, Folders: c, Inspector: c, Code: terminalCode, Done: c.Done(), Err: c.Err, Close: c.Close}, nil
	}
	first, err := connect(ctx, client, rows)
	if err != nil {
		t.Fatal(err)
	}
	if loseReply {
		first.Folders = loseRestoreReply{client, transport}
		first.Services = loseRestoreReply{client, transport}
	}
	reopened := make(chan *gatedTerminalTransport, 1)
	reconnect := func(ctx context.Context) (terminal.Connection, error) {
		next, wire, rows, err := dialTerminalClient(ctx, fixture)
		if err != nil {
			return terminal.Connection{}, err
		}
		reopened <- wire
		return connect(ctx, next, rows)
	}
	in, input := io.Pipe()
	output, out := io.Pipe()
	ctx, cancel := context.WithCancel(ctx)
	h := &terminalView{ctx: ctx, client: client, input: input, more: make(chan struct{}), done: make(chan struct{}), expectedDrop: true}
	go func() {
		h.err = terminal.Run(ctx, terminal.Config{Format: terminal.Plain, Connection: first, Reconnect: reconnect, Input: in, Output: out, Describe: describeTerminal})
		_ = in.Close()
		_ = out.Close()
	}()
	go func() {
		defer close(h.done)
		s := bufio.NewScanner(output)
		for s.Scan() {
			h.mu.Lock()
			h.lines = append(h.lines, s.Text())
			close(h.more)
			h.more = make(chan struct{})
			h.mu.Unlock()
		}
		if err := s.Err(); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = input.Close()
		<-h.done
		t.Logf("owner window:\n%s", h.text())
	})
	return h, rows[0].AgentName, transport, reopened
}

// Read to the end through the ordinary window. A pending scan asks for
// /more too, even though it hasn't returned any numbered entries yet.
func (h *terminalView) ownerHistory(t *testing.T, at *int, line string) string {
	t.Helper()
	before := h.text()
	h.send(t, line)
	for {
		*at = h.wait(t, *at+1, "DwarfHarness: ")
		text := h.line(*at)
		if !strings.HasPrefix(text, "DwarfHarness: ") {
			continue
		}
		switch {
		case strings.Contains(text, "/more"):
			h.send(t, "/more")
		case strings.Contains(text, "Beginning of"):
			return strings.TrimPrefix(h.text(), before)
		}
	}
}

func historyReference(t *testing.T, history, fragment string) string {
	t.Helper()
	for line := range strings.SplitSeq(history, "\n") {
		if strings.Contains(line, fragment) {
			_, suffix, _ := strings.Cut(line, "@")
			var n int
			if _, err := fmt.Sscanf(suffix, "%d", &n); err == nil {
				return fmt.Sprintf("@%d", n)
			}
		}
	}
	t.Fatal("missing window reference", fragment, history)
	return ""
}

func TestCommandOwnerCommands(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	fixture, provider := agents.NewFolderTerminalFixture(t, true)
	foreign := filepath.Join(fixture.Root, "folder-history", uuid.NewV7().String())
	if err := os.MkdirAll(foreign, 0700); err != nil {
		t.Fatal(err)
	}
	h, agent, transport, reopened, stop := ownerWindow(t, ctx, fixture)
	defer stop()
	at := h.wait(t, 0, "You're talking to")
	command := func(line string, want ...string) string {
		t.Helper()
		h.send(t, line)
		at = h.wait(t, at+1, want...)
		return h.line(at)
	}
	give, take := "/tools give "+agent+" ", "/tools take "+agent+" "
	command(give+"commands", "Given commands", "private copy")
	command("/tools "+agent, "commands   sandboxed, no network", "all contexts")
	if runtime.GOOS != "windows" {
		command(take+"commands", "Taken away commands")
		h.stop(t)
		return
	}
	command(give+"web https://example.org", "Given web")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "Work notes")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name, value string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if value == "" && os.IsNotExist(err) {
			return
		}
		if err != nil || string(b) != value || value == "" {
			t.Fatalf("%s: got %q %v, want %q (empty means absent)", name, b, err, value)
		}
	}
	write("edited.txt", "before")
	write("gone.txt", "old")
	command(give+"read folder "+dir, "Given read folder")
	command(give+"change folder "+dir, "Given change folder")
	list, err := h.client.ListTools(ctx, agent, nil)
	if err != nil || len(list.Agents) != 1 {
		t.Fatalf("rights: %+v %v", list, err)
	}
	var folder uuid.UUID
	for _, row := range list.Agents[0].Rights {
		if row.Right == "folder_read" {
			folder = row.Folder.FolderID
		}
	}
	if folder == (uuid.UUID{}) {
		t.Fatal("missing read grant")
	}
	provider <- folder
	start := command("change the three notes, then run the slow command", "Command @", "started in Work notes, without network: echo first")
	var n int64
	_, number, _ := strings.Cut(start, "Command @")
	if _, err := fmt.Sscanf(number, "%d", &n); err != nil || n <= 0 {
		t.Fatal("missing command number", start)
	}
	ref := fmt.Sprintf("@%d", n)
	at = h.wait(t, at+1, "Command "+ref, "exit code 1", "3 files", "/changes "+ref)
	if line := h.line(at); strings.Contains(line, "/cause") {
		t.Fatal("an exit code alone has no further cause", line)
	}
	at = h.wait(t, at+1, "was stopped", "ran longer than", "no files were returned")
	command(take+"commands", "Taken away commands")
	check("added.txt", "new")
	check("edited.txt", "after")
	check("gone.txt", "")
	before := h.text()
	command("/changes "+agent, "Kept copies:")
	group := strings.TrimPrefix(h.text(), before)
	if strings.Count(group, "command:") != 1 || !strings.Contains(group, "/changes "+ref) || strings.Contains(group, ".txt") {
		t.Fatal("expected one grouped change", group)
	}
	before = h.text()
	command("/changes "+ref, "Kept copies:")
	files := strings.TrimPrefix(h.text(), before)
	for _, item := range []string{`created "added.txt"`, `rewrote "edited.txt"`, `deleted "gone.txt"`} {
		if !strings.Contains(files, item) {
			t.Fatal("missing file", item, files)
		}
	}
	command("/restore "+ref, "unknown whether", "/reconnect")
	command("/reconnect", "/changes shows what was put back")
	if transport.count("folder.restore") != 1 || (<-reopened).count("folder.restore") != 0 {
		t.Fatal("restore repeated without the owner's say")
	}
	check("added.txt", "")
	check("edited.txt", "before")
	check("gone.txt", "old")
	before = h.text()
	command("/changes", "Kept copies:")
	if strings.Count(strings.TrimPrefix(h.text(), before), "put back @") != 3 {
		t.Fatal("lost reply hid individual restores")
	}
	command("/restore "+ref, "3 were already as before")
	h.stop(t)

	h, _, _, _ = openOwnerWindow(t, ctx, fixture, false)
	at = h.wait(t, 0, "You're talking to")
	history := h.ownerHistory(t, &at, "/timeline")
	if !strings.Contains(history, "echo first") || !strings.Contains(history, "exit code 1") || !strings.Contains(history, "3 files in Work notes") || !strings.Contains(history, "/changes "+ref) {
		t.Fatal("missing command or its file listing", history)
	}
	command("/cause "+historyReference(t, history, "ran longer than"), "was stopped", "ran longer than")
	before = h.text()
	command("/output "+ref, "output as_of=")
	output := strings.TrimPrefix(h.text(), before)
	// The published result strips CR but preserves tabs. Even a line that
	// looks like a landing must be visibly part of the untrusted output.
	if !strings.Contains(output, "Untrusted command output (command "+ref+"):\n"+
		"DwarfHarness output: stdout: from-copy\\tone\n"+
		"DwarfHarness output: DwarfHarness: LANDED\n"+
		"DwarfHarness output: stderr: problemhere\n"+
		"DwarfHarness output: second line\n") {
		t.Fatal("unmarked or damaged command output", output)
	}
	// Return to the post-command state, except for one outside edit.
	write("added.txt", "new")
	write("edited.txt", "outside")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	command("/restore "+ref, "Put back 2 files", "1 was not put back", "/changes "+ref)
	check("added.txt", "")
	check("edited.txt", "outside")
	check("gone.txt", "old")
	h.stop(t)
}

func TestFolderOwnerCommands(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	fixture, provider := agents.NewFolderTerminalFixture(t, false)
	h, agent, transport, reopened, stop := ownerWindow(t, ctx, fixture)
	client := h.client
	at := h.wait(t, 0, "You're talking to")
	command := func(line string, want ...string) string {
		t.Helper()
		h.send(t, line)
		at = h.wait(t, at+1, want...)
		return h.line(at)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Field notes")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	give := "/tools give " + agent
	read := give + ` read folder "` + path + `"`
	if runtime.GOOS != "windows" {
		command(read, "only on a local NTFS drive on Windows", "Nothing changed")
		h.stop(t)
		stop()
		return
	}
	protected := filepath.Join(fixture.TestOnlyProtectedRoot, "inside")
	if err := os.Mkdir(protected, 0700); err != nil {
		t.Fatal(err)
	}
	command(give+" read folder "+protected, "folder can't be given", "Nothing changed")
	command(give+" change folder relative", "full path", "Nothing changed")
	rights := func() map[string]uuid.UUID {
		t.Helper()
		v, err := client.ListTools(ctx, agent, nil)
		if err != nil || len(v.Agents) != 1 {
			t.Fatalf("agent rights: %+v, %v", v, err)
		}
		ids := make(map[string]uuid.UUID)
		for _, row := range v.Agents[0].Rights {
			if row.Folder != nil {
				ids[row.Right] = row.Folder.FolderID
			}
		}
		return ids
	}
	if got := rights(); len(got) != 0 {
		t.Fatal("bad paths granted access", got)
	}
	command(read, "Given read folder", path, "upgraded")
	command(give+" change folder "+path, "Given change folder", "without checks or your approval")
	command("/tools "+agent, "change folder", path, `agents see "Field notes"`, "all contexts")
	at = h.wait(t, at+1, "set up separately")
	ids := rights()
	if len(ids) != 2 || ids["folder_read"] != ids["folder_change"] || !strings.Contains(h.text(), `read folder "`+path+`" (agents see "Field notes")`) {
		t.Fatal("folder rights did not share one identity and name", ids)
	}
	provider <- ids["folder_change"]
	command("make and edit a note, then read a missing file", `created "note.txt" in Field notes`, "change @")
	at = h.wait(t, at+1, `edited "note.txt" in Field notes`, "/restore @")
	at = h.wait(t, at+1, `There is no file "missing.txt" in Field notes`, "/cause @")
	var cause int
	_, selector, _ := strings.Cut(h.line(at), "/cause @")
	if _, err := fmt.Sscanf(selector, "%d", &cause); err != nil {
		t.Fatal(err)
	}
	command(fmt.Sprintf("/cause @%d", cause), `There is no file "missing.txt" in Field notes`)
	check := func(want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(path, "note.txt"))
		if err != nil || string(data) != want {
			t.Fatalf("file: got %q, %v; want %q", data, err, want)
		}
	}
	check("blue")
	// A later result must not consume an intent: a page or time boundary
	// can separate the two. Each source has its own guarded description.
	history, err := client.Timeline(ctx, launcher.InspectTimeline{View: "plain"}, nil)
	var requested, applied int
	for {
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range history.Rows {
			if v := row.Folder; v != nil && v.Folder == "Field notes" && v.Path == "note.txt" {
				switch row.Status {
				case "requested":
					if v.Native != "" || v.Outcome != "" {
						t.Fatal("an intent borrowed a later result", row)
					}
					requested++
				case "applied":
					applied++
				}
			}
		}
		if !history.Next {
			break
		}
		history, err = client.InspectionNext(ctx, history.QueryID, nil)
	}
	if requested != 2 || applied != 2 {
		t.Fatalf("create and edit: %d requests, %d results", requested, applied)
	}
	command("/tools take "+agent+" change folder "+filepath.ToSlash(strings.ToLower(path))+"/", "Taken away change folder", "/restore still work")
	command("/tools take "+agent+" read folder", "Taken away read in every folder")
	if got := rights(); len(got) != 0 {
		t.Fatal("take left rights", got)
	}
	line := command("/changes "+agent, agent, `edited "note.txt"`, "earlier content kept")
	var edit int64
	_, number, _ := strings.Cut(line, "@")
	if _, err := fmt.Sscanf(number, "%d", &edit); err != nil || edit <= 0 {
		t.Fatal("missing intent number", line)
	}
	at = h.wait(t, at+1, `created "note.txt"`)
	command(fmt.Sprintf("/restore @%d", edit), "unknown whether", "/reconnect", "won't send")
	check("red")
	line = command("/reconnect", "earlier /restore command was applied", "change @")
	wire := <-reopened
	if transport.count("folder.restore") != 1 || wire.count("folder.restore") != 0 || wire.count("folder.changes") != 1 {
		t.Fatal("lost restore was not resolved by a single read")
	}
	var undo int64
	_, number, _ = strings.Cut(line, "change @")
	if _, err := fmt.Sscanf(number, "%d", &undo); err != nil || undo <= edit {
		t.Fatal("lookup did not find the new intent", line)
	}
	command(fmt.Sprintf("/restore @%d", undo), `Put back: "note.txt"`, "in Field notes")
	check("blue")
	command("/changes clear", "Dropped", "kept copies", "untouched")
	command(fmt.Sprintf("/restore @%d", edit), "no longer kept")
	command(fmt.Sprintf("/changes before @%d", undo), `edited "note.txt"`, "earlier content no longer kept")
	check("blue")
	h.stop(t)
	stop()
}

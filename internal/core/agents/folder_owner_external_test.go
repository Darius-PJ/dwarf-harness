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

func ownerWindow(t *testing.T, ctx context.Context, fixture agents.TerminalHostFixture) (*terminalView, string, *gatedTerminalTransport, <-chan *gatedTerminalTransport, func()) {
	t.Helper()
	stop, _, _, _ := startTerminalHost(t, ctx, fixture)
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
		return terminal.Connection{Agents: []terminal.Agent{a}, HostStatus: &status, HostID: c.Welcome.HostID, ConnectionID: c.Welcome.ConnectionID, Tools: c, Folders: c, Inspector: c, Code: terminalCode, Done: c.Done(), Err: c.Err, Close: c.Close}, nil
	}
	first, err := connect(ctx, client, rows)
	if err != nil {
		t.Fatal(err)
	}
	first.Folders = loseRestoreReply{client, transport}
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
	return h, rows[0].AgentName, transport, reopened, stop
}

func TestFolderOwnerCommands(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	fixture, provider := agents.NewFolderTerminalFixture(t)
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

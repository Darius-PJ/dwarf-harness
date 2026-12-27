package agents

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// terminalHarness runs the executable's terminal.Run over real Sessions with
// piped input and output. Waits are on output lines, never on time.
type terminalHarness struct {
	in         *io.PipeWriter
	interrupts chan os.Signal
	done       chan error
	mu         sync.Mutex
	lines      []string
	more       chan struct{}
	ended      chan struct{}
}

func terminalDescribe(err error) string {
	var validation *ValidationRefusal
	if errors.As(err, &validation) {
		return validation.Error()
	}
	var refusal *terminal.RefusalError
	if errors.As(err, &refusal) {
		return refusal.Error()
	}
	var busy *BusyError
	if errors.As(err, &busy) {
		return "busy: " + busy.Reason
	}
	for _, known := range []error{ErrDenied, ErrUnavailable, ErrClosed, ErrCommandMismatch, ErrInvalid, ErrNotBound} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return ""
}

func runTerminal(t *testing.T, views []terminal.Agent, interactive bool) *terminalHarness {
	t.Helper()
	return runTerminalConfig(t, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Agents: views}, Interactive: interactive})
}

func runTerminalConfig(t *testing.T, config terminal.Config) *terminalHarness {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	h := &terminalHarness{in: inW, interrupts: make(chan os.Signal, 1), done: make(chan error, 1), more: make(chan struct{}, 1), ended: make(chan struct{})}
	config.Input, config.Output, config.Interrupts, config.Describe = inR, outW, h.interrupts, terminalDescribe
	go func() {
		defer close(h.ended)
		scanner := bufio.NewScanner(outR)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			h.mu.Lock()
			h.lines = append(h.lines, scanner.Text())
			h.mu.Unlock()
			select {
			case h.more <- struct{}{}:
			default:
			}
		}
	}()
	go func() {
		err := terminal.Run(t.Context(), config)
		_ = outW.Close()
		h.done <- err
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return h
}

func (h *terminalHarness) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(h.in, line+"\n"); err != nil {
		t.Fatal("terminal input closed")
	}
}

// wait returns the index of the first line at or after from containing every
// part; a terminal that exits without one fails the test.
func (h *terminalHarness) wait(t *testing.T, from int, parts ...string) int {
	t.Helper()
	for {
		h.mu.Lock()
		for i := from; i < len(h.lines); i++ {
			if containsAll(h.lines[i], parts) {
				h.mu.Unlock()
				return i
			}
		}
		h.mu.Unlock()
		select {
		case <-h.more:
		case <-h.ended:
			h.mu.Lock()
			for i := from; i < len(h.lines); i++ {
				if containsAll(h.lines[i], parts) {
					h.mu.Unlock()
					return i
				}
			}
			h.mu.Unlock()
			t.Fatalf("terminal output ended without a line containing %q", parts)
		}
	}
}

func (h *terminalHarness) line(i int) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lines[i]
}

func (h *terminalHarness) all() []string {
	<-h.ended
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.lines)
}

func containsAll(line string, parts []string) bool {
	for _, part := range parts {
		if !strings.Contains(line, part) {
			return false
		}
	}
	return true
}

func TestTerminalTaskScratchCause(t *testing.T) {
	t.Parallel()
	var arguments string
	var posts atomic.Int64
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		if posts.Add(1) == 1 {
			_, _ = io.WriteString(w, turnAnthropic(model, turnCalls("file_read_v1", arguments), ""))
		} else {
			_, _ = io.WriteString(w, turnAnthropic(model, nil, "workspace refusal received"))
		}
	}, nil)
	registered := taskFileWorkspace(t, f)
	setting := f.workSetting(t, 84000, "Unready workspace")
	taskFileGrant(t, f, registered, setting.Binding, setting.Binding, "")
	// Registration remains recorded, but the real repository no longer proves
	// this colony's ownership. Creation must refuse without leaving a scratch.
	taskFileGit(t, filepath.Dir(registered.CommonDir), "update-ref", "-d", "refs/dwarf-harness/colony")
	arguments = fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"seed.txt","max_bytes":1024}`, registered.ID)
	f.enable(t, setting)
	inspector := &inspectionTestTerminal{service: f.service}
	h := runTerminalConfig(t, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Inspector: inspector, Agents: []terminal.Agent{
		{AgentID: setting.Binding.AgentID, Session: f.terminalView(t, setting.Binding), Contexts: []terminal.Context{{ContextID: setting.Binding.ContextID, Title: setting.DisplayTitle}}},
	}}})
	h.wait(t, 0, "ready")
	h.send(t, "Read the task file")
	started := h.wait(t, 0, "event turn.started")
	turn := turnFrom(t, h.line(started))
	line := h.wait(t, started, "event tool.finished", "unavailable", "/cause ")
	printed := h.line(line)
	command := printed[strings.Index(printed, "/cause "):]
	var selection struct {
		Tool uuid.UUID `json:"tool"`
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(command, "/cause ")), &selection) != nil || selection.Tool == (uuid.UUID{}) || !strings.Contains(printed, "tool="+selection.Tool.String()) {
		t.Fatalf("tool result did not print a usable cause selector: %s", printed)
	}
	result, _ := f.finished(t, turn)
	if result.Outcome != "finished" {
		t.Fatalf("unready workspace did not finish with a recorded refusal: %+v", result)
	}
	h.send(t, command)
	cause := h.wait(t, line, "code=file_workspace_unverified", "evidence=recorded", "next:")
	if !strings.Contains(h.line(cause), "doctor") || !strings.Contains(h.line(cause), "main") {
		t.Fatalf("cause omitted workspace recovery advice: %s", h.line(cause))
	}
	h.send(t, "/quit")
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	if inspector.query != nil {
		defer inspector.query.Close()
	}
	for _, line := range h.all() {
		if strings.Contains(line, registered.CommonDir) || strings.Contains(line, f.root) || strings.Contains(line, "workspace:") || strings.Contains(line, "canonical first-use sentinel") {
			t.Fatalf("terminal disclosed private failure detail: %s", line)
		}
	}
	assertNoTaskScratch(t, f, registered)
}

func terminalTail(id uuid.UUID) string {
	if id == (uuid.UUID{}) {
		return "--------"
	}
	s := id.String()
	return s[len(s)-8:]
}

func terminalLabel(agent, contextID, turn uuid.UUID) string {
	return "[" + terminalTail(agent) + "/" + terminalTail(contextID) + "/" + terminalTail(turn) + "]"
}

// turnFrom reads the full turn ID that ends a turn.started event line.
func turnFrom(t *testing.T, line string) uuid.UUID {
	t.Helper()
	fields := strings.Fields(line)
	id, err := uuid.Parse(fields[len(fields)-1])
	if err != nil {
		t.Fatal("turn.started line lacks its turn ID")
	}
	return id
}

func (f *turnFixture) terminalView(t *testing.T, binding Binding) session.Session {
	t.Helper()
	view, err := f.service.OpenSession(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

// Lines report the bound identities of their own event, turn or command; the
// selection moves twice while two agents' turns stream.
func TestTerminalAttribution(t *testing.T) {
	t.Parallel()
	gates := map[string]chan struct{}{"alpha": make(chan struct{}), "beta": make(chan struct{})}
	f := newTurnFixture(t, "anthropic", finalScript(t, []string{"alpha", "beta"}, gates, nil), nil)
	work := f.workSetting(t, 73000, "Alpha task")
	peerBinding := registerPrivate(t, f.service, 74000)
	f.raiseDispatchBound(t)
	f.enable(t, work, f.contextSetting(t, peerBinding))
	a, general, w, b, g := f.origin.AgentID, f.origin.ContextID, work.Binding.ContextID, peerBinding.AgentID, peerBinding.ContextID
	h := runTerminal(t, []terminal.Agent{
		{AgentID: a, Session: f.terminalView(t, bindingOf(f.origin)), Contexts: []terminal.Context{{ContextID: general, Title: "General work"}, {ContextID: w, Title: "Alpha task"}}},
		{AgentID: b, Session: f.terminalView(t, peerBinding), Contexts: []terminal.Context{{ContextID: g, Title: "General work"}}},
	}, false)
	i := h.wait(t, 0, "ready")
	h.send(t, "/context "+a.String()+" "+w.String())
	i = h.wait(t, i, "selected Alpha task")
	h.send(t, "alpha request")
	i = h.wait(t, i, "event turn.started")
	alpha := turnFrom(t, h.line(i))
	i = h.wait(t, i, "event tool.finished")
	h.send(t, "/context "+b.String()+" "+g.String())
	selectedPeer := h.wait(t, i, "selected General work")
	h.send(t, "beta request")
	i = h.wait(t, selectedPeer, "event turn.started")
	beta := turnFrom(t, h.line(i))
	h.wait(t, i, "event tool.finished")
	close(gates["alpha"])
	alphaFinal := h.wait(t, 0, "final (durable): alpha final answer.")
	alphaLive := h.wait(t, 0, "live (provisional): alpha commentary. alpha final answer.")
	close(gates["beta"])
	h.wait(t, 0, "final (durable): beta final answer.")
	h.send(t, "/quit")
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	if alphaLive > alphaFinal || alphaLive < selectedPeer {
		t.Fatal("provisional text did not precede the durable answer after the selection moved")
	}
	labels := map[uuid.UUID]string{alpha: terminalLabel(a, w, alpha), beta: terminalLabel(b, g, beta)}
	markers := map[string]uuid.UUID{"alpha ": alpha, "beta ": beta}
	for _, line := range h.all() {
		for turn, label := range labels {
			if strings.Contains(line, terminalTail(turn)) && !strings.HasPrefix(line, label+" ") {
				t.Fatalf("a line about a turn carried other identities: %q", line)
			}
		}
		for marker, turn := range markers {
			if strings.Contains(line, marker) && !strings.HasPrefix(line, labels[turn]+" ") {
				t.Fatalf("turn text was labelled by the selection: %q", line)
			}
		}
	}
}

// An interrupt cancels only the selected context's active turn and keeps the
// terminal; /cancel keeps the named turn's own context; an idle interrupt
// detaches.
func TestTerminalCancel(t *testing.T) {
	t.Parallel()
	t.Run("integrated_merge_back_wait", testTerminalIntegratedMergeCancel)
	t.Run("interrupt_and_named_cancel", func(t *testing.T) {
		t.Parallel()
		var posts atomic.Int64
		gates := map[string]chan struct{}{"held": make(chan struct{}), "moved": make(chan struct{})}
		entered := make(chan string, 2)
		script := finalScript(t, []string{"moved", "held"}, gates, entered)
		f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) { posts.Add(1); script(w, r) }, nil)
		work := f.workSetting(t, 75000, "Moved task")
		f.raiseDispatchBound(t)
		f.enable(t, work)
		a, general, w := f.origin.AgentID, f.origin.ContextID, work.Binding.ContextID
		h := runTerminal(t, []terminal.Agent{{AgentID: a, Session: f.terminalView(t, bindingOf(f.origin)), Contexts: []terminal.Context{{ContextID: general, Title: "General work"}, {ContextID: w, Title: "Moved task"}}}}, false)
		i := h.wait(t, 0, "ready")
		h.send(t, "held request")
		i = h.wait(t, i, "event turn.started")
		held := turnFrom(t, h.line(i))
		i = h.wait(t, i, "event tool.finished")
		if <-entered != "held" {
			t.Fatal("unexpected continuation")
		}
		h.interrupts <- os.Interrupt
		heldLines := []int{h.wait(t, i, "command turn.cancel accepted"), h.wait(t, i, "event turn.cancelled"), h.wait(t, i, "final (durable) none: the turn ended cancelled")}
		i = slices.Max(heldLines)
		h.send(t, "/context "+a.String()+" "+w.String())
		i = h.wait(t, i, "selected Moved task")
		h.send(t, "moved request")
		i = h.wait(t, i, "event turn.started")
		moved := turnFrom(t, h.line(i))
		i = h.wait(t, i, "event tool.finished")
		if <-entered != "moved" {
			t.Fatal("unexpected continuation")
		}
		h.send(t, "/context "+a.String()+" "+general.String())
		i = h.wait(t, i, "selected General work")
		h.send(t, "/cancel "+moved.String())
		// The final line follows owner.close: the status read below needs the
		// closed owner, which turn.cancelled (loop.end) alone does not imply.
		movedLines := []int{h.wait(t, i, "command turn.cancel accepted"), h.wait(t, i, "event turn.cancelled"), h.wait(t, i, "final (durable) none: the turn ended cancelled")}
		i = slices.Max(movedLines)
		h.send(t, "/status "+held.String())
		heldLines = append(heldLines, h.wait(t, i, "status state=cancelled"))
		h.send(t, "/cancel "+held.String())
		heldLines = append(heldLines, h.wait(t, i, "command turn.cancel too_late"))
		h.interrupts <- os.Interrupt
		h.wait(t, i, "interrupt idle prompt; detaching")
		if err := <-h.done; err != nil {
			t.Fatal(err)
		}
		for _, n := range heldLines {
			if !strings.HasPrefix(h.line(n), terminalLabel(a, general, held)+" ") {
				t.Fatalf("held turn's cancellation line lost its identity: %q", h.line(n))
			}
		}
		for _, n := range movedLines {
			if !strings.HasPrefix(h.line(n), terminalLabel(a, w, moved)+" ") {
				t.Fatalf("cancellation followed the selection: %q", h.line(n))
			}
		}
		for turn, contextID := range map[uuid.UUID]uuid.UUID{held: general, moved: w} {
			result, err := f.view.Do(context.Background(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: contextID, Operation: "turn.status", Arguments: session.TurnStatus{TurnID: turn}})
			if view, ok := result.Data.(session.TurnView); err != nil || !ok || view.State != "cancelled" {
				t.Fatal("a terminal cancellation was not the recorded ending")
			}
		}
		if posts.Load() != 4 {
			t.Fatalf("cancelled turns sent %d POSTs, want 2 each", posts.Load())
		}
	})
	t.Run("interactive_end_waits_for_turn", func(t *testing.T) {
		t.Parallel()
		gates := map[string]chan struct{}{"kept": make(chan struct{})}
		f := newTurnFixture(t, "anthropic", finalScript(t, []string{"kept"}, gates, nil), nil)
		f.raiseDispatchBound(t)
		f.enable(t)
		h := runTerminal(t, []terminal.Agent{{AgentID: f.origin.AgentID, Session: f.terminalView(t, bindingOf(f.origin)), Contexts: []terminal.Context{{ContextID: f.origin.ContextID, Title: "General work"}}}}, true)
		i := h.wait(t, 0, "ready")
		h.send(t, "kept request")
		i = h.wait(t, i, "event tool.finished")
		// A console interrupt also ends a pending read: that must not drain
		// Core under the active turn.
		_ = h.in.Close()
		i = h.wait(t, i, "input ended while the selected turn is active")
		close(gates["kept"])
		i = h.wait(t, i, "final (durable): kept final answer.")
		h.wait(t, i, "input ended; detaching")
		if err := <-h.done; err != nil {
			t.Fatal(err)
		}
	})
}

// The executable's terminal entry against the in-process loopback host: a real
// edit/read turn, a selection change during its output, a multiline /send, an
// interrupt cancellation, an idle exit and test-owner cleanup.
func TestTurnLoopTerminalSmoke(t *testing.T) {
	t.Parallel()
	var calls []struct{ ID, Name, Arguments string }
	var posts atomic.Int64
	heldEntered := make(chan struct{})
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		model, raw := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		switch {
		case bytes.Contains(raw, []byte("held smoke request")):
			close(heldEntered)
			<-r.Context().Done()
		case bytes.Contains(raw, []byte("work line one")):
			if !bytes.Contains(raw, []byte(`work line one\nwork line two`)) {
				t.Error("multiline /send text did not reach the model whole")
			}
			_, _ = io.WriteString(w, turnAnthropic(model, nil, "Work final answer."))
		case !bytes.Contains(raw, []byte("smoke request")):
			t.Error("unexpected request reached the provider")
		case !bytes.Contains(raw, []byte("tool_result")):
			_, _ = io.WriteString(w, turnAnthropic(model, calls, ""))
		default:
			if !bytes.Contains(raw, []byte("after smoke edit")) {
				t.Error("edited bytes absent from the continuation")
			}
			_, _ = io.WriteString(w, turnAnthropic(model, nil, "Smoke final answer."))
		}
	}, nil)
	scratch, _ := f.files(t, "safe")
	file := filepath.Join(scratch.Dir, "safe", "value.txt")
	if err := os.Mkdir(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	seeded := "before smoke edit"
	if err := os.WriteFile(file, []byte(seeded), 0600); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf(`"workspace_id":%q,"path":"safe/value.txt"`, scratch.WorkspaceID)
	calls = []struct{ ID, Name, Arguments string }{
		{"edit-one", "file_edit_v1", fmt.Sprintf(`{"schema":1,%s,"expected_sha256":%q,"old_text":"before","new_text":"after"}`, base, ledger.Digest(sha256.Sum256([]byte(seeded))).String())},
		{"read-one", "file_read_v1", fmt.Sprintf(`{"schema":1,%s,"max_bytes":1024}`, base)},
	}
	work := f.workSetting(t, 76000, "Smoke work")
	f.enable(t, work)
	a, general, w := f.origin.AgentID, f.origin.ContextID, work.Binding.ContextID
	h := runTerminal(t, []terminal.Agent{{AgentID: a, Session: f.terminalView(t, bindingOf(f.origin)), Contexts: []terminal.Context{{ContextID: general, Title: "General work"}, {ContextID: w, Title: "Smoke work"}}}}, false)
	i := h.wait(t, 0, "ready")
	h.send(t, "smoke request")
	i = h.wait(t, i, "event turn.started")
	smoke := turnFrom(t, h.line(i))
	h.send(t, "/context "+a.String()+" "+w.String())
	label := terminalLabel(a, general, smoke) + " "
	smokeLines := []int{
		h.wait(t, i, "event tool.started file_edit_v1 file.edit"), h.wait(t, i, "event tool.started file_read_v1 file.read"),
		h.wait(t, i, "event tool.finished ok"), h.wait(t, i, "live (provisional): Smoke final answer."),
		h.wait(t, i, "event turn.finished outcome=finished"), h.wait(t, i, "final (durable): Smoke final answer."),
	}
	selected := h.wait(t, i, "selected Smoke work")
	for _, n := range smokeLines {
		if !strings.HasPrefix(h.line(n), label) {
			t.Fatalf("smoke turn line lost its identity: %q", h.line(n))
		}
	}
	if text, err := f.view.FinalText(context.Background(), smoke); err != nil || text != "Smoke final answer." {
		t.Fatal("printed answer differs from the durable final message", err)
	}
	if actual, err := os.ReadFile(file); err != nil || string(actual) != "after smoke edit" {
		t.Fatal("the terminal's turn did not edit the actual file")
	}
	i = max(slices.Max(smokeLines), selected)
	h.send(t, fmt.Sprintf(`/send {"schema":1,"command_id":%q,"context_id":%q,"operation":"message.send","arguments":{"turn_id":%q,"text":"work line one\nwork line two"}}`, uuid.NewV7(), w, uuid.NewV7()))
	i = h.wait(t, i, "final (durable): Work final answer.")
	if !strings.HasPrefix(h.line(i), "["+terminalTail(a)+"/"+terminalTail(w)+"/") {
		t.Fatalf("work answer lost its context: %q", h.line(i))
	}
	h.send(t, "held smoke request")
	i = h.wait(t, i, "event turn.started")
	held := turnFrom(t, h.line(i))
	<-heldEntered
	h.interrupts <- os.Interrupt
	i = h.wait(t, i, "event turn.cancelled")
	if !strings.HasPrefix(h.line(i), terminalLabel(a, w, held)+" ") {
		t.Fatalf("cancellation reported another turn: %q", h.line(i))
	}
	h.interrupts <- os.Interrupt
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 4 {
		t.Fatalf("smoke sent %d POSTs, want 4", posts.Load())
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalInputBoundaries(t *testing.T) {
	// NO_COLOR is process state; this row deliberately does not run in parallel.
	t.Setenv("NO_COLOR", "")
	ctx := t.Context()
	const hostile = "hostile \x1b[31m\x1b]0;title\x07\u202e reversed"
	requests := make(chan []byte, 4)
	var posts atomic.Int64
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		model, raw := turnRequest(t, r)
		select {
		case requests <- raw:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if bytes.Contains(raw, []byte("disconnect-held")) {
			<-r.Context().Done()
			return
		}
		// The shared fixture uses Go quoting; controls require JSON quoting.
		text, _ := json.Marshal(hostile)
		answer := strings.Replace(turnAnthropic(model, nil, hostile), fmt.Sprintf("%q", hostile), string(text), 1)
		_, _ = io.WriteString(w, answer)
	}, nil)
	f.enable(t)
	lost := make(chan struct{})
	connectionErr := errors.New("test-owned lost connection")
	connection := terminal.Connection{Agents: []terminal.Agent{{AgentID: f.origin.AgentID, Session: f.terminalView(t, bindingOf(f.origin)), Contexts: []terminal.Context{{ContextID: f.origin.ContextID, Title: "General work"}}}}, Done: lost, Err: func() error {
		select {
		case <-lost:
			return connectionErr
		default:
			return nil
		}
	}, Code: func(error) string { return "host_connection_lost" }}
	h := runTerminalConfig(t, terminal.Config{Format: terminal.Log, Connection: connection})
	from := h.wait(t, 0, "ready")
	readRequest := func(quotedText string) {
		t.Helper()
		select {
		case raw := <-requests:
			if !bytes.Contains(raw, []byte(quotedText)) {
				t.Fatalf("message boundary changed: want %s in %s", quotedText, raw)
			}
		case <-ctx.Done():
			t.Fatal("message did not reach the provider:", ctx.Err())
		}
	}
	checkEscaped := func(start int) int {
		t.Helper()
		ended := h.wait(t, start, "event turn.finished")
		if !strings.Contains(h.line(ended), "outcome=finished") {
			t.Fatal("synthetic text did not finish:", h.line(ended))
		}
		end := h.wait(t, start, "final (durable): hostile")
		line := h.line(end)
		if strings.ContainsAny(line, "\x1b\x07\u202e") || !containsAll(line, []string{`\u001b[31m`, `\u001b]0;title\u0007`, `\u202e`}) {
			t.Fatal("terminal control text was not escaped:", line)
		}
		return end + 1
	}
	// Real pipe lines, not a batch/paste wrapper, each admit a separate turn.
	h.send(t, "piped line one")
	readRequest(`piped line one`)
	first := turnFrom(t, h.line(h.wait(t, from, "event turn.started")))
	from = checkEscaped(from)
	h.send(t, "piped line two")
	readRequest(`piped line two`)
	second := turnFrom(t, h.line(h.wait(t, from, "event turn.started")))
	from = checkEscaped(from)
	t.Setenv("NO_COLOR", "1")
	multiline := uuid.NewV7()
	h.send(t, fmt.Sprintf(`/send {"schema":1,"command_id":%q,"context_id":%q,"operation":"message.send","arguments":{"turn_id":%q,"text":"one escaped\nnewline"}}`, uuid.NewV7(), f.origin.ContextID, multiline))
	readRequest(`one escaped\nnewline`)
	from = checkEscaped(from)
	if first == second || first == multiline || second == multiline || posts.Load() != 3 {
		t.Fatal("pipe or escaped-newline messages were split or combined:", posts.Load())
	}
	h.send(t, "disconnect-held")
	active := turnFrom(t, h.line(h.wait(t, from, "event turn.started")))
	readRequest("disconnect-held")
	close(lost)
	h.wait(t, from, "host_connection_lost:")
	h.interrupts <- os.Interrupt
	select {
	case err := <-h.done:
		if !errors.Is(err, connectionErr) {
			t.Fatal("disconnected interrupt lost its exit error:", err)
		}
	case <-ctx.Done():
		t.Fatal("disconnected interrupt did not detach:", ctx.Err())
	}
	for _, line := range h.all() {
		if strings.ContainsAny(line, "\x1b\x07\u202e") {
			t.Fatal("raw terminal control escaped the renderer:", line)
		}
	}
	reader, err := ledger.OpenReader(filepath.Join(f.root, "log"), ledger.ReadOptions{Colony: f.store.Colony(), Through: ledger.ToEnd, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range commit.Records {
			if record.Type != ledger.TypeRuntimeContinuationChanged || record.TurnID != active {
				continue
			}
			owner, err := ledger.DecodeRuntimeContinuationChanged(record.Payload)
			if err != nil || owner.CancelCommandID != (uuid.UUID{}) {
				t.Fatal("disconnected interrupt wrote a cancellation:", owner, err)
			}
		}
	}
	if posts.Load() != 4 {
		t.Fatal("disconnected interrupt started provider work:", posts.Load())
	}
}

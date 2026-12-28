package agents_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// The helper alone owns Core. Views and the synthetic provider stay in the
// parent, and neither side fabricates a launcher response.
func TestTerminalHostChild(t *testing.T) {
	encoded := os.Getenv("DWARF_TERMINAL_HOST")
	if encoded == "" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var fixture agents.TerminalHostFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	h, failure := host.NewCandidate(fixture.Root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	var service *agents.Service
	bindings := func(ctx context.Context, s *agents.Service, settings terminal.Settings) (terminal.Settings, error) {
		service = s
		return fixture.Bindings(ctx, s, settings)
	}
	if failure := h.Start(t.Context(), host.Configuration{Load: fixture.Load(), Bindings: bindings}); failure != nil {
		t.Fatal(failure)
	}
	fmt.Fprintln(os.Stdout, "terminal-host-ready")
	var gate *agents.TerminalLiveGate
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		if gate == nil {
			turn, err := uuid.Parse(input.Text())
			if err != nil {
				t.Fatal(err)
			}
			gate, err = agents.CaptureTerminalLiveGate(t.Context(), service, turn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(gate.Release)
		} else {
			switch input.Text() {
			case "hold":
				if err := gate.Hold(); err != nil {
					t.Fatal(err)
				}
			case "state":
			case "release":
				gate.Release()
			default:
				t.Fatal("unknown native gate command", input.Text())
			}
		}
		subscribers, overflowed := gate.State()
		fmt.Fprintf(os.Stdout, "terminal-live-state %d %d\n", subscribers, overflowed)
	}
	if err := input.Err(); err != nil {
		t.Fatal(err)
	}
}

var terminalHostFixtureMu sync.Mutex

func terminalTestContext(t *testing.T) context.Context {
	t.Helper()
	// These fixtures share the golden-13 colony UUID. Unix endpoints key by
	// colony; Windows pipe names also include the fresh per-start host ID.
	if runtime.GOOS != "windows" {
		terminalHostFixtureMu.Lock()
		t.Cleanup(terminalHostFixtureMu.Unlock)
	}
	deadline := time.Now().Add(10 * time.Minute)
	if end, ok := t.Deadline(); ok && end.Add(-30*time.Second).Before(deadline) {
		deadline = end.Add(-30 * time.Second)
	}
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	t.Cleanup(cancel)
	return ctx
}

func startTerminalHost(t *testing.T, ctx context.Context, fixture agents.TerminalHostFixture) (func(), func(string) (int, int), func(), <-chan struct{}) {
	t.Helper()
	raw, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestTerminalHostChild$")
	cmd.Env = append(os.Environ(), "DWARF_TERMINAL_HOST="+base64.StdEncoding.EncodeToString(raw), "TMP="+root, "TEMP="+root, "TMPDIR="+root)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	drained, done := make(chan struct{}), make(chan struct{})
	ready, states := make(chan string, 1), make(chan string, 1)
	finished := make(chan struct{})
	var finishOnce sync.Once
	endInput := func() {
		finishOnce.Do(func() {
			close(finished)
			_ = stdin.Close()
		})
	}
	var detail bytes.Buffer
	go func() {
		defer close(drained)
		defer close(states)
		defer close(ready)
		scanner := bufio.NewScanner(stdout)
		first := true
		for scanner.Scan() {
			if first {
				ready <- scanner.Text()
				first = false
			} else if state, ok := strings.CutPrefix(scanner.Text(), "terminal-live-state "); ok {
				select {
				case states <- state:
				case <-finished:
				case <-ctx.Done():
				}
			} else {
				fmt.Fprintln(&detail, scanner.Text())
			}
		}
		if err := scanner.Err(); err != nil {
			fmt.Fprintln(&detail, "helper output:", err)
		}
	}()
	var exitErr error
	go func() {
		<-drained
		exitErr = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		endInput()
		select {
		case <-done:
		default:
			_ = cmd.Process.Kill()
			<-done
		}
	})
	select {
	case line := <-ready:
		if line != "terminal-host-ready" {
			endInput()
			_ = cmd.Process.Kill()
			<-done
			t.Fatalf("helper startup: %q %v; %s%s", line, exitErr, detail.String(), stderr.String())
		}
	case <-ctx.Done():
		t.Fatal("helper startup timed out:", ctx.Err())
	}
	stop := func() {
		endInput()
		<-done
		if exitErr != nil {
			t.Fatalf("helper exit: %v; %s%s", exitErr, detail.String(), stderr.String())
		}
	}
	kill := func() {
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal("kill helper:", err)
		}
		endInput()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("killed helper did not exit:", ctx.Err())
		}
		if exitErr == nil || cmd.ProcessState == nil || cmd.ProcessState.Success() {
			t.Fatal("helper kill was not positively reaped:", exitErr)
		}
	}
	control := func(command string) (int, int) {
		t.Helper()
		if _, err := fmt.Fprintln(stdin, command); err != nil {
			t.Fatal("native gate request:", err)
		}
		select {
		case state, ok := <-states:
			if !ok {
				<-done
				t.Fatalf("native gate helper exited: %v; %s%s", exitErr, detail.String(), stderr.String())
			}
			var subscribers, overflowed int
			if n, err := fmt.Sscanf(state, "%d %d", &subscribers, &overflowed); err != nil || n != 2 {
				t.Fatal("native gate observation:", state, err)
			}
			return subscribers, overflowed
		case <-done:
			t.Fatalf("native gate helper exited: %v; %s%s", exitErr, detail.String(), stderr.String())
		case <-ctx.Done():
			t.Fatal("native gate timed out:", ctx.Err())
		}
		return 0, 0
	}
	return stop, control, kill, done
}

type terminalStream struct {
	chunks chan string
	finish chan struct{}
	done   <-chan struct{}
}

type terminalProvider struct {
	posts atomic.Int64
	calls chan *terminalStream
}

func (p *terminalProvider) serve(w http.ResponseWriter, r *http.Request) {
	p.posts.Add(1)
	var request struct{ Model string }
	if json.NewDecoder(r.Body).Decode(&request) != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"terminal-answer\",\"type\":\"message\",\"role\":\"assistant\",\"model\":%q,\"content\":[],\"usage\":{\"input_tokens\":100,\"output_tokens\":1}}}\n\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n", request.Model)
	w.(http.Flusher).Flush()
	stream := &terminalStream{chunks: make(chan string), finish: make(chan struct{}), done: r.Context().Done()}
	select {
	case p.calls <- stream:
	case <-r.Context().Done():
		return
	}
	for {
		select {
		case text := <-stream.chunks:
			fmt.Fprintf(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":%q}}\n\n", text)
			w.(http.Flusher).Flush()
		case <-stream.finish:
			fmt.Fprint(w, "data: {\"type\":\"content_block_stop\",\"index\":0}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_details\":null},\"usage\":{\"input_tokens\":100,\"output_tokens\":20}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		case <-r.Context().Done():
			return
		}
	}
}

type gatedTerminalTransport struct {
	conn     *localipc.Conn
	mu       sync.Mutex
	gate     chan struct{}
	parked   chan struct{}
	ends     []string
	more     chan struct{}
	requests map[string]int
}

func (g *gatedTerminalTransport) ReadFrame(handshake bool) ([]byte, error) {
	g.mu.Lock()
	gate := g.gate
	if gate != nil && g.parked != nil {
		close(g.parked)
		g.parked = nil
	}
	g.mu.Unlock()
	if gate != nil {
		<-gate
	}
	raw, err := localipc.ReadFrame(g.conn, handshake)
	if err != nil {
		return nil, err
	}
	var frame struct{ Kind, Code string }
	if json.Unmarshal(raw, &frame) == nil && frame.Kind == "text_end" {
		g.mu.Lock()
		g.ends = append(g.ends, frame.Code)
		close(g.more)
		g.more = make(chan struct{})
		g.mu.Unlock()
	}
	return raw, nil
}
func (g *gatedTerminalTransport) WriteFrame(raw []byte) error {
	var frame struct{ Operation string }
	if json.Unmarshal(raw, &frame) == nil && frame.Operation != "" {
		g.mu.Lock()
		g.requests[frame.Operation]++
		g.mu.Unlock()
	}
	return localipc.WriteFrame(g.conn, raw)
}
func (g *gatedTerminalTransport) Close() error {
	err := g.conn.Close()
	g.release()
	return err
}
func (g *gatedTerminalTransport) hold() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gate, g.parked = make(chan struct{}), make(chan struct{})
	return g.parked
}
func (g *gatedTerminalTransport) release() {
	g.mu.Lock()
	if g.gate != nil {
		close(g.gate)
		g.gate = nil
	}
	g.mu.Unlock()
}
func (g *gatedTerminalTransport) count(operation string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.requests[operation]
}
func (g *gatedTerminalTransport) waitEnd(t *testing.T, ctx context.Context, code string, client *launcherclient.Client) {
	t.Helper()
	for {
		g.mu.Lock()
		for _, got := range g.ends {
			if got == code {
				g.mu.Unlock()
				return
			}
		}
		if len(g.ends) != 0 {
			ends := append([]string(nil), g.ends...)
			g.mu.Unlock()
			t.Fatal("unexpected text ending before", code, ends)
		}
		more := g.more
		g.mu.Unlock()
		select {
		case <-more:
		case <-client.Done():
			t.Fatalf("connection ended before %s: %v", code, client.Err())
		case <-ctx.Done():
			t.Fatal("missing text end", code, ctx.Err())
		}
	}
}

func terminalClient(t *testing.T, ctx context.Context, fixture agents.TerminalHostFixture) (*launcherclient.Client, *gatedTerminalTransport, []launcher.SessionRow) {
	t.Helper()
	client, transport, rows, err := dialTerminalClient(ctx, fixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if len(rows) != 2 || rows[0].AgentID != rows[1].AgentID || rows[0].SessionID != rows[1].SessionID {
		t.Fatal("fixture lacks two contexts of one execution session", rows)
	}
	return client, transport, rows
}

func dialTerminalClient(ctx context.Context, fixture agents.TerminalHostFixture) (*launcherclient.Client, *gatedTerminalTransport, []launcher.SessionRow, error) {
	owner, err := localipc.CurrentOwner()
	if err != nil {
		return nil, nil, nil, err
	}
	discovery, err := owner.ReadDiscovery(fixture.Root, fixture.ColonyID)
	if err != nil {
		return nil, nil, nil, err
	}
	conn, err := owner.Dial(discovery)
	if err != nil {
		return nil, nil, nil, err
	}
	transport := &gatedTerminalTransport{conn: conn, more: make(chan struct{}), requests: map[string]int{}}
	client, err := launcherclient.New(transport, fixture.ColonyID)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, err := client.AwaitReady(ctx); err != nil {
		client.Close()
		return nil, nil, nil, err
	}
	list, err := client.Sessions(ctx)
	if err != nil {
		client.Close()
		return nil, nil, nil, err
	}
	return client, transport, list.Rows, nil
}

func terminalCode(err error) string {
	var refusal *launcherclient.Refusal
	switch {
	case errors.As(err, &refusal):
		return string(refusal.Code)
	case errors.Is(err, launcher.ErrProtocol):
		return "protocol_error"
	case errors.Is(err, launcher.ErrIncompatible):
		return "incompatible"
	case errors.Is(err, launcherclient.ErrConnectionLost):
		return "host_connection_lost"
	default:
		return ""
	}
}
func describeTerminal(err error) string {
	code := terminalCode(err)
	if code == "" {
		return "refused"
	}
	cause := terminal.HostCauseFor(code)
	return code + ": " + cause.Cause + "; next: " + cause.Next
}

type terminalView struct {
	ctx          context.Context
	input        *io.PipeWriter
	client       *launcherclient.Client
	transport    *gatedTerminalTransport
	mu           sync.Mutex
	lines        []string
	live         map[string]*strings.Builder
	more         chan struct{}
	done         chan struct{}
	err          error
	expectedDrop bool
	interrupts   chan os.Signal
}

func openTerminalView(t *testing.T, ctx context.Context, fixture agents.TerminalHostFixture, gap, invalid bool) *terminalView {
	t.Helper()
	client, transport, rows := terminalClient(t, ctx, fixture)
	if invalid {
		rows = rows[:1]
		rows[0].ContextID = uuid.NewV7()
	}
	view := client.Open(rows)
	if gap {
		view = &futureTerminalCursor{Session: view}
	}
	a := terminal.Agent{AgentID: rows[0].AgentID, Name: rows[0].AgentName, SessionID: rows[0].SessionID, Session: view}
	for _, row := range rows {
		a.Contexts = append(a.Contexts, terminal.Context{ContextID: row.ContextID, Title: row.Title})
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(ctx)
	h := &terminalView{ctx: ctx, input: inW, client: client, transport: transport, live: map[string]*strings.Builder{}, more: make(chan struct{}), done: make(chan struct{}), interrupts: make(chan os.Signal, 1)}
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		scanner := bufio.NewScanner(outR)
		scanner.Buffer(make([]byte, 64<<10), 8<<20)
		for scanner.Scan() {
			line := scanner.Text()
			h.mu.Lock()
			h.lines = append(h.lines, line)
			if label, text, ok := strings.Cut(line, " live (provisional): "); ok {
				if h.live[label] == nil {
					h.live[label] = new(strings.Builder)
				}
				h.live[label].WriteString(text)
			}
			close(h.more)
			h.more = make(chan struct{})
			h.mu.Unlock()
		}
		if err := scanner.Err(); err != nil {
			t.Error(err)
		}
	}()
	reconnect := func(ctx context.Context) (terminal.Connection, error) {
		next, transport, rows, err := dialTerminalClient(ctx, fixture)
		if err != nil {
			return terminal.Connection{}, err
		}
		a := terminal.Agent{AgentID: rows[0].AgentID, Name: rows[0].AgentName, SessionID: rows[0].SessionID, Session: next.Open(rows)}
		for _, row := range rows {
			a.Contexts = append(a.Contexts, terminal.Context{ContextID: row.ContextID, Title: row.Title})
		}
		h.mu.Lock()
		h.client, h.transport, h.expectedDrop = next, transport, false
		h.mu.Unlock()
		return terminal.Connection{HostID: next.Welcome.HostID, Agents: []terminal.Agent{a}, Code: terminalCode, Done: next.Done(), Err: next.Err, Close: next.Close}, nil
	}
	go func() {
		h.err = terminal.Run(ctx, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{HostID: client.Welcome.HostID, Agents: []terminal.Agent{a}, Code: terminalCode, Done: client.Done(), Err: client.Err, Close: client.Close}, Reconnect: reconnect, Input: inR, Output: outW, Interrupts: h.interrupts, Describe: describeTerminal})
		_ = outW.Close()
		_ = inR.Close()
		<-scanned
		close(h.done)
	}()
	t.Cleanup(func() { cancel(); transport.release(); client.Close(); _ = inW.Close(); <-h.done })
	return h
}

func (h *terminalView) send(t *testing.T, text string) {
	t.Helper()
	if _, err := io.WriteString(h.input, text+"\n"); err != nil {
		t.Fatal(err)
	}
}
func (h *terminalView) wait(t *testing.T, from int, parts ...string) int {
	t.Helper()
	for {
		h.mu.Lock()
		for ; from < len(h.lines); from++ {
			match := true
			for _, part := range parts {
				if !strings.Contains(h.lines[from], part) {
					match = false
					break
				}
			}
			if match {
				h.mu.Unlock()
				return from
			}
		}
		more := h.more
		client := h.client
		connectionDone := client.Done()
		if h.expectedDrop {
			connectionDone = nil
		}
		h.mu.Unlock()
		select {
		case <-more:
		case <-h.done:
			t.Fatal("view ended without", parts, h.err)
		case <-connectionDone:
			t.Fatal("connection ended without", parts, client.Err())
		case <-h.ctx.Done():
			t.Fatal("missing line", parts, h.ctx.Err())
		}
	}
}
func (h *terminalView) line(i int) string { h.mu.Lock(); defer h.mu.Unlock(); return h.lines[i] }
func (h *terminalView) text() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.lines, "\n")
}
func (h *terminalView) waitLive(t *testing.T, label string, bytes int, hostDone <-chan struct{}) {
	t.Helper()
	for {
		h.mu.Lock()
		if b := h.live[label]; b != nil && b.Len() >= bytes {
			h.mu.Unlock()
			return
		}
		more := h.more
		client := h.client
		connectionDone := client.Done()
		if h.expectedDrop {
			connectionDone = nil
		}
		h.mu.Unlock()
		select {
		case <-more:
		case <-h.done:
			t.Fatal("live view ended", h.err)
		case <-connectionDone:
			t.Fatal("live connection ended", client.Err())
		case <-hostDone:
			t.Fatal("helper host exited before live bytes")
		case <-h.ctx.Done():
			t.Fatal("live bytes missing", h.ctx.Err())
		}
	}
}
func (h *terminalView) stop(t *testing.T) {
	t.Helper()
	h.send(t, "/quit")
	select {
	case <-h.done:
	case <-h.ctx.Done():
		t.Fatal("view did not detach:", h.ctx.Err())
	}
	if h.err != nil {
		t.Fatal(h.err)
	}
}
func (h *terminalView) ready(t *testing.T) {
	t.Helper()
	i := h.wait(t, 0, " snapshot through_seq=")
	h.wait(t, i+1, " ready ")
}

type futureTerminalCursor struct {
	session.Session
	moved bool
}

func (s *futureTerminalCursor) Since(ctx context.Context, after uint64, limit int) (session.EventPage, error) {
	if !s.moved {
		after, s.moved = math.MaxInt64, true
	}
	return s.Session.Since(ctx, after, limit)
}
func viewLabel(agent, contextID, turn uuid.UUID) string {
	tail := func(id uuid.UUID) string {
		if id == (uuid.UUID{}) {
			return "--------"
		}
		return id.String()[28:]
	}
	return "[" + tail(agent) + "/" + tail(contextID) + "/" + tail(turn) + "]"
}
func startedTurn(t *testing.T, h *terminalView, from int) uuid.UUID {
	t.Helper()
	i := h.wait(t, from, " event turn.started ")
	fields := strings.Fields(h.line(i))
	id, err := uuid.Parse(fields[len(fields)-1])
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (h *terminalView) connectionDone() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.expectedDrop {
		return nil
	}
	return h.client.Done()
}

func terminalNextStream(t *testing.T, ctx context.Context, provider *terminalProvider, h *terminalView) *terminalStream {
	t.Helper()
	select {
	case stream := <-provider.calls:
		return stream
	case <-h.connectionDone():
		t.Fatal("connection lost before provider request")
	case <-h.done:
		t.Fatal("view ended before provider request")
	case <-ctx.Done():
		t.Fatal("provider request missing:", ctx.Err())
	}
	return nil
}

func terminalChunk(t *testing.T, ctx context.Context, stream *terminalStream, h *terminalView, text string) {
	t.Helper()
	select {
	case stream.chunks <- text:
	case <-h.connectionDone():
		t.Fatal("connection lost before provider chunk")
	case <-h.done:
		t.Fatal("view ended before provider chunk")
	case <-ctx.Done():
		t.Fatal("provider chunk blocked:", ctx.Err())
	}
}

func TestTerminalReconnectAndRestart(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	provider := &terminalProvider{calls: make(chan *terminalStream)}
	fixture := agents.NewTerminalHostFixture(t, provider.serve, 4<<20)
	_, _, killHost, _ := startTerminalHost(t, ctx, fixture)
	first, second := fixture.Settings.Contexts[0], fixture.Settings.Contexts[1]
	h := openTerminalView(t, ctx, fixture, false, false)
	h.ready(t)
	oldHost := h.client.Welcome.HostID
	h.send(t, "/context "+first.AgentID.String()+" "+first.ContextID.String())
	h.send(t, "finished answer A")
	turnA := startedTurn(t, h, 0)
	streamA := terminalNextStream(t, ctx, provider, h)
	labelA := viewLabel(first.AgentID, first.ContextID, turnA)
	terminalChunk(t, ctx, streamA, h, "A before drop\n")
	from := h.wait(t, 0, labelA, "live (provisional): A before drop")

	list, err := h.client.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var revision int64
	for _, row := range list.Rows {
		if row.ContextID == second.ContextID {
			revision = row.ContextRevision
		}
	}
	command, turnC, queued := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	fixed := fmt.Sprintf(`/send {"schema":1,"command_id":%q,"context_id":%q,"operation":"message.send","expected":{"kind":"context","id":%q,"revision":%d},"arguments":{"turn_id":%q,"text":"held retry C"}}`, command, second.ContextID, second.ContextID, revision, turnC)
	labelC := viewLabel(second.AgentID, second.ContextID, turnC)
	parked := h.transport.hold()
	// Wake a possibly already blocked ReadFrame with a real passive request.
	// Once parked closes, the mutation's reply cannot have been read.
	marker := make(chan struct{})
	go func() { _, _ = h.client.Status(ctx); close(marker) }()
	select {
	case <-parked:
	case <-h.client.Done():
		t.Fatal("connection ended before the unread-reply gate")
	case <-ctx.Done():
		t.Fatal("unread-reply gate did not engage:", ctx.Err())
	}
	h.send(t, fixed)
	_ = terminalNextStream(t, ctx, provider, h)
	h.send(t, "/context "+second.AgentID.String()+" "+second.ContextID.String())
	h.send(t, fmt.Sprintf(`/send {"schema":1,"command_id":%q,"context_id":%q,"operation":"message.send","expected":{"kind":"context","id":%q,"revision":%d},"arguments":{"turn_id":%q,"text":"must never be replayed"}}`, queued, first.ContextID, first.ContextID, 0, uuid.NewV7()))
	h.send(t, "/context "+first.AgentID.String()+" "+first.ContextID.String())
	h.wait(t, from+1, "selected General work")
	h.mu.Lock()
	h.expectedDrop = true
	h.mu.Unlock()
	if err := h.transport.Close(); err != nil {
		t.Fatal("drop actual connection:", err)
	}
	select {
	case <-marker:
	case <-ctx.Done():
		t.Fatal("passive gate marker retained old connection")
	}
	lost := h.wait(t, from, "host_connection_lost:")
	unknown := h.wait(t, lost, labelC, "outcome_unknown:", command.String(), turnC.String(), "expected.kind=context", fmt.Sprintf("expected.revision=%d", revision))
	if strings.Contains(h.line(unknown), "refused:") || strings.Contains(h.line(unknown), "applied") {
		t.Fatal("uncertain mutation was described as settled:", h.line(unknown))
	}
	h.wait(t, lost, "not_sent:", queued.String())
	h.send(t, "disconnected work")
	h.wait(t, lost, "disconnected:")
	terminalChunk(t, ctx, streamA, h, "A after drop\n")
	h.send(t, "/reconnect")
	reconnected := h.wait(t, lost, oldHost.String(), "reconnected")
	h.wait(t, reconnected, "resumed after_seq=")
	h.wait(t, reconnected, labelA, "live (provisional): A after drop")
	h.wait(t, reconnected, labelC, "event turn.started")
	if strings.Contains(h.text(), "live_stream_lost:") || strings.Count(h.text(), "host_connection_lost:") != 1 {
		t.Fatal("same-host reconnect lost its live stream or repeated loss:", h.text())
	}
	beforeBindings, beforeAdmissions, before := agents.TerminalRequestRecords(t, fixture, command, turnC)
	h.send(t, fixed)
	retry := h.wait(t, reconnected, labelC, "command message.send", turnC.String())
	bindings, admissions, after := agents.TerminalRequestRecords(t, fixture, command, turnC)
	if beforeBindings != 1 || beforeAdmissions != 1 || bindings != 1 || admissions != 1 || after != before || provider.posts.Load() != 2 {
		t.Fatal("identical retry repeated binding, admission or provider work:", beforeBindings, beforeAdmissions, bindings, admissions, before, after, provider.posts.Load())
	}
	h.send(t, strings.Replace(fixed, "held retry C", "changed retry C", 1))
	h.wait(t, retry+1, labelC, "refused:", "command_mismatch")
	_, _, after = agents.TerminalRequestRecords(t, fixture, command, turnC)
	if after != before || provider.posts.Load() != 2 {
		t.Fatal("changed same-ID request appended or called provider")
	}
	h.send(t, "/cancel "+turnC.String())
	cancelled := h.wait(t, retry, labelC, "command turn.cancel accepted", "ending pending")
	h.wait(t, retry, labelC, "final (durable) none:", "cancelled")
	h.send(t, "/cancel "+turnC.String())
	h.wait(t, cancelled, labelC, "command turn.cancel too_late")
	close(streamA.finish)
	finishedA := h.wait(t, reconnected, labelA, "final (durable): A before drop")

	h.send(t, "streaming B")
	turnB := startedTurn(t, h, finishedA)
	streamB := terminalNextStream(t, ctx, provider, h)
	labelB := viewLabel(first.AgentID, first.ContextID, turnB)
	sentinel := "provisional-only-host-incarnation-sentinel"
	terminalChunk(t, ctx, streamB, h, sentinel+"\n")
	h.wait(t, finishedA, labelB, "live (provisional): "+sentinel)
	h.send(t, "/context "+second.AgentID.String()+" "+second.ContextID.String())
	selected := h.wait(t, finishedA, "selected Catch-up work")
	h.mu.Lock()
	h.expectedDrop = true
	h.mu.Unlock()
	killHost()
	lost = h.wait(t, selected, "host_connection_lost:")
	fixture.Settings.Contexts = fixture.Settings.Contexts[:1]
	// As in the executable's restart fixture, let the host bind the new
	// credential without trying to revoke the already-revoked first version.
	fixture.Settings.CredentialBindings[0].RevokePreviousVersion = uuid.UUID{}
	stopHost, _, _, _ := startTerminalHost(t, ctx, fixture)
	h.send(t, "/reconnect")
	restarted := h.wait(t, lost, "reconnected")
	if strings.Contains(h.line(restarted), oldHost.String()) {
		t.Fatal("restart reused the host incarnation")
	}
	h.wait(t, restarted, labelB, "live_stream_lost:")
	h.wait(t, restarted, "selection_unavailable:")
	h.wait(t, restarted, "resumed after_seq=")
	// Core, not the fixture, determines the interrupted turn's state.
	h.mu.Lock()
	client := h.client
	h.mu.Unlock()
	list, err = client.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	view := client.Open(list.Rows)
	result, err := view.Do(ctx, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: first.ContextID, Operation: "turn.status", Arguments: session.TurnStatus{TurnID: turnB}})
	view.Close()
	state, ok := result.Data.(session.TurnView)
	if err != nil || !ok || (state.State != "recovery_pending" && state.Result == nil) {
		t.Fatal("restarted Core did not reconcile the interrupted turn:", result, err)
	}
	if state.State == "recovery_pending" {
		h.wait(t, restarted, labelB, "unresumable")
	} else {
		h.wait(t, restarted, labelB, "status state="+state.State)
	}
	h.send(t, "no silently substituted context")
	h.wait(t, restarted+1, "selection_unavailable:")
	h.send(t, "/final "+turnA.String())
	h.wait(t, restarted, labelA, "final (durable): A before drop")
	h.send(t, "/context "+first.AgentID.String()+" "+first.ContextID.String())
	h.wait(t, restarted, "selected General work")
	h.stop(t)
	text := h.text()
	if strings.Count(text, sentinel) != 1 || provider.posts.Load() != 3 || strings.Count(text, labelA+" live (provisional): A before drop") != 1 || strings.Count(text, labelA+" live (provisional): A after drop") != 1 || strings.Count(text, labelC+" event turn.started ") != 1 || strings.Count(text, labelA+" event turn.finished ") != 1 {
		t.Fatal("reconnect repeated work, live text or durable events:", provider.posts.Load(), text)
	}
	bindings, admissions, _ = agents.TerminalRequestRecords(t, fixture, queued, uuid.UUID{})
	if bindings != 0 || admissions != 0 {
		t.Fatal("queued command was replayed")
	}
	agents.TerminalNoPersistedValue(t, fixture.Root, sentinel)
	stopHost()
}

func TestTerminalViewsCatchUp(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	provider := &terminalProvider{calls: make(chan *terminalStream)}
	fixture := agents.NewTerminalHostFixture(t, provider.serve, 4<<20)
	stopHost, _, _, _ := startTerminalHost(t, ctx, fixture)
	first, second := fixture.Settings.Contexts[0], fixture.Settings.Contexts[1]
	a, b := openTerminalView(t, ctx, fixture, false, false), openTerminalView(t, ctx, fixture, false, false)
	a.ready(t)
	b.ready(t)
	b.transport.hold()
	a.send(t, "/context "+first.AgentID.String()+" "+first.ContextID.String())
	a.send(t, "first request")
	turn1 := startedTurn(t, a, 0)
	stream := terminalNextStream(t, ctx, provider, a)
	terminalChunk(t, ctx, stream, a, "first durable answer.")
	close(stream.finish)
	label1 := viewLabel(first.AgentID, first.ContextID, turn1)
	a.wait(t, 0, label1, "final (durable): first durable answer.")
	b.transport.release()
	b.wait(t, 0, label1, "final (durable): first durable answer.")
	c := openTerminalView(t, ctx, fixture, true, false)
	c.ready(t)
	gap := c.wait(t, 0, " cursor_gap:")
	c.wait(t, gap+1, " snapshot through_seq=")
	last := c.wait(t, 0, label1, "last-result", turn1.String(), "outcome=finished", "sequence=")
	if !strings.Contains(c.line(last), "/final "+turn1.String()) || strings.Contains(c.text(), "first durable answer.") {
		t.Fatal("historical attach omitted final guidance or replayed answer text")
	}
	c.send(t, "/context "+second.AgentID.String()+" "+second.ContextID.String())
	c.send(t, "/final "+turn1.String())
	c.wait(t, 0, label1, "final (durable): first durable answer.")
	c.send(t, "/status "+turn1.String())
	c.wait(t, 0, label1, "status state=finished")
	failed := openTerminalView(t, ctx, fixture, false, true)
	failure := failed.wait(t, 0, " snapshot_failed:", "invalid_binding")
	failed.wait(t, failure+1, " ready ")
	failed.send(t, "/final "+turn1.String())
	failed.wait(t, failure+1, "refused: /final", "invalid_binding")
	failed.stop(t)
	if strings.Contains(failed.text(), " snapshot through_seq=") || failed.transport.count("session.events") != 0 || failed.transport.count("text.final") != 0 {
		t.Fatal("failed snapshot or final acquired a cursor or read an answer")
	}
	a.send(t, "/context "+second.AgentID.String()+" "+second.ContextID.String())
	from := a.wait(t, 0, "selected Catch-up work")
	a.send(t, "second request")
	turn2 := startedTurn(t, a, from)
	stream = terminalNextStream(t, ctx, provider, a)
	label2 := viewLabel(second.AgentID, second.ContextID, turn2)
	a.send(t, "/context "+first.AgentID.String()+" "+first.ContextID.String())
	a.wait(t, from, "selected General work")
	c.wait(t, 0, label2, "event turn.started")
	finalReads := c.transport.count("text.final")
	c.send(t, "/final "+turn2.String())
	c.wait(t, 0, label2, "final (durable) none: state=")
	if c.transport.count("text.final") != finalReads {
		t.Fatal("unfinished final fetched durable text")
	}
	terminalChunk(t, ctx, stream, a, "second durable answer.")
	close(stream.finish)
	for _, h := range []*terminalView{a, b, c} {
		h.wait(t, 0, label2, "final (durable): second durable answer.")
		h.stop(t)
	}
	for _, h := range []*terminalView{a, b, c} {
		text := h.text()
		wantFirst := 1
		if h == c {
			wantFirst = 0
		}
		if strings.Count(text, label1+" event turn.finished ") != wantFirst || strings.Count(text, label2+" event turn.finished ") != 1 {
			t.Fatal("view skipped or repeated a durable ending", text)
		}
		for _, line := range strings.Split(text, "\n") {
			for turn, label := range map[uuid.UUID]string{turn1: label1, turn2: label2} {
				if strings.Contains(line, turn.String()[28:]) && !strings.HasPrefix(line, label+" ") {
					t.Fatal("selection relabelled turn", line)
				}
			}
		}
	}
	if strings.Count(c.text(), " cursor_gap:") != 1 || strings.Count(c.text(), " snapshot through_seq=") != 2 {
		t.Fatal("gap did not take exactly one snapshot")
	}
	if provider.posts.Load() != 2 {
		t.Fatal("reads started provider work", provider.posts.Load())
	}
	stopHost()
}

func TestTerminalLiveReattach(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	provider := &terminalProvider{calls: make(chan *terminalStream)}
	fixture := agents.NewTerminalHostFixture(t, provider.serve, 4<<20)
	stopHost, control, _, hostDone := startTerminalHost(t, ctx, fixture)
	client, _, rows := terminalClient(t, ctx, fixture)
	view := client.Open(rows)
	first := fixture.Settings.Contexts[0]
	status, err := view.Do(ctx, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: first.ContextID, Operation: "context.status", Arguments: session.ContextStatus{}})
	if err != nil {
		t.Fatal(err)
	}
	turn := uuid.NewV7()
	_, err = view.Do(ctx, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: first.ContextID, Operation: "message.send", Expected: &session.ExpectedEntity{Kind: "context", ID: first.ContextID, Revision: int64(status.Data.(session.ContextView).Revision)}, Arguments: session.MessageSend{TurnID: turn, Text: "streaming request", Artifacts: []ledger.ArtifactRef{}}})
	if err != nil {
		t.Fatal(err)
	}
	var stream *terminalStream
	select {
	case stream = <-provider.calls:
	case <-hostDone:
		t.Fatal("helper host exited before provider call")
	case <-client.Done():
		t.Fatal("connection lost before provider call:", client.Err())
	case <-ctx.Done():
		t.Fatal("provider call missing:", ctx.Err())
	}
	_, sub, err := view.LiveText(ctx, turn)
	if err != nil || sub == nil {
		t.Fatal("initial live attach", err)
	}
	var aDone, bDone <-chan struct{}
	sendChunk := func(text string) {
		t.Helper()
		select {
		case stream.chunks <- text:
		case <-stream.done:
			t.Fatal("provider stream ended before chunk")
		case <-hostDone:
			t.Fatal("helper host exited before provider chunk")
		case <-client.Done():
			t.Fatal("connection lost before provider chunk:", client.Err())
		case <-aDone:
			t.Fatal("view A ended before provider chunk")
		case <-bDone:
			t.Fatal("view B ended before provider chunk")
		case <-ctx.Done():
			t.Fatal("provider chunk blocked:", ctx.Err())
		}
	}
	var want strings.Builder
	chunk := func(i, size int) string {
		prefix := fmt.Sprintf("%06d-é漢", i)
		return prefix + strings.Repeat("x", size-len(prefix))
	}
	// Eighty chunks force a multipart snapshot. This temporary observer proves
	// Core consumed them before either terminal attaches.
	for i := range 80 {
		text := chunk(i, 1000)
		want.WriteString(text)
		sendChunk(text)
		select {
		case delta, ok := <-sub.Deltas:
			if !ok || delta.Text != text {
				t.Fatal("initial provider chunk missing")
			}
		case <-hostDone:
			t.Fatal("helper host exited before initial provider chunk")
		case <-client.Done():
			t.Fatal("connection lost before initial provider chunk:", client.Err())
		case <-stream.done:
			t.Fatal("provider stream ended before initial chunk")
		case <-ctx.Done():
			t.Fatal("initial provider chunk timed out:", ctx.Err())
		}
	}
	sub.Close()
	a := openTerminalView(t, ctx, fixture, false, false)
	aDone = a.done
	a.ready(t)
	label := viewLabel(first.AgentID, first.ContextID, turn)
	a.waitLive(t, label, want.Len()-160, hostDone)
	subscribers, _ := control(turn.String())
	for subscribers > 1 {
		subscribers, _ = control("state")
	}
	if subscribers != 1 {
		t.Fatal("initial native subscriber missing:", subscribers)
	}
	b := openTerminalView(t, ctx, fixture, false, false)
	bDone = b.done
	b.ready(t)
	b.waitLive(t, label, want.Len()-160, hostDone)
	control("hold")
	// B's socket keeps draining. Five 64-KiB batches overflow its gated native
	// 64-entry queue with real 4-KiB deltas; A acknowledges each batch.
	for i := 80; i < 85; i++ {
		text := chunk(i, 64<<10)
		want.WriteString(text)
		sendChunk(text)
		a.waitLive(t, label, want.Len()-160, hostDone)
	}
	subscribers, overflowed := control("state")
	if subscribers != 1 || overflowed != 1 {
		t.Fatal("expected B overflow with A still attached:", subscribers, overflowed)
	}
	sentinel := "provisional-only-terminal-sentinel-é漢"
	text := sentinel + strings.Repeat("z", 1000-len(sentinel))
	want.WriteString(text)
	sendChunk(text)
	a.waitLive(t, label, want.Len()-160, hostDone)
	control("release")
	b.transport.waitEnd(t, ctx, "reattach_required", b.client)
	b.waitLive(t, label, want.Len()-160, hostDone)
	if a.transport.count("text.attach") != 1 || b.transport.count("text.attach") != 2 {
		t.Fatal("expected exactly one B reattach and no A reattach", a.transport.count("text.attach"), b.transport.count("text.attach"))
	}
	agents.TerminalNoPersistedValue(t, fixture.Root, sentinel)
	close(stream.finish)
	for _, h := range []*terminalView{a, b} {
		i := h.wait(t, 0, label, "final (durable)")
		if !strings.Contains(h.line(i), "final (durable):") {
			t.Fatal("stream did not finish with a durable answer", h.line(i))
		}
		h.stop(t)
		h.mu.Lock()
		got := h.live[label].String()
		h.mu.Unlock()
		if got != want.String() {
			t.Fatalf("live reattach duplicated or lost text: got %d bytes, want %d", len(got), want.Len())
		}
	}
	late, lateSub, err := view.LiveText(ctx, turn)
	if lateSub != nil {
		lateSub.Close()
	}
	if err != nil || late.Text != "" || late.FinalMessageObject == nil {
		t.Fatal("late attach retained provisional text or lost final reference", err)
	}
	if provider.posts.Load() != 1 {
		t.Fatal("live attaches started provider work", provider.posts.Load())
	}
	view.Close()
	client.Close()
	stopHost()
}

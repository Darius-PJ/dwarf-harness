package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
)

type childNotice struct {
	PID    int
	HostID uuid.UUID
}

var waitDetachedTestChild = func(pid int, crash bool, waiting func()) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	waiting()
	state, err := process.Wait()
	if err == nil && state.Success() == crash {
		return errors.New("host exit did not match its crash expectation")
	}
	return err
}

func TestMain(m *testing.M) {
	if os.Getenv("DWARF_HOST_TEST_HELPER") == "view" {
		control, err := host.Connect(os.Args[1])
		if err != nil {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stdout, "connected")
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = control.Close()
		os.Exit(0)
	}
	if os.Getenv("DWARF_HOST_TEST_HELPER") == "command" {
		if address := os.Getenv("DWARF_HOST_TEST_LIFELINE"); address != "" {
			hostCandidateOverride = func(candidate *host.Host) {
				line, err := net.Dial("tcp", address)
				if err != nil {
					os.Exit(2)
				}
				if json.NewEncoder(line).Encode(childNotice{os.Getpid(), candidate.Status().HostID}) != nil {
					os.Exit(2)
				}
				var goAhead [1]byte
				if _, err := io.ReadFull(line, goAhead[:]); err != nil {
					os.Exit(2)
				}
				// Only helper mode has a parent lifeline. A killed test process closes
				// this socket, so even an assertion failure cannot orphan a host.
				go func() { _, _ = io.Copy(io.Discard, line); os.Exit(1) }()
			}
		}
		reaper := os.Getenv("DWARF_HOST_TEST_REAPER")
		_ = os.Unsetenv("DWARF_HOST_TEST_REAPER")
		code := run(os.Args[1:], os.Stdin, os.Stdout, nil)
		if code == 0 && reaper != "" {
			var pid int
			if _, err := fmt.Fscan(os.Stdin, &pid); err != nil {
				os.Exit(2)
			}
			if err := waitDetachedTestChild(pid, reaper != "clean", func() { fmt.Fprintln(os.Stdout, "awaiting-host-exit") }); err != nil {
				os.Exit(2)
			}
		}
		os.Exit(code)
	}
	os.Exit(m.Run())
}

type testHostChild struct {
	childNotice
	line  net.Conn
	ended <-chan struct{}
}
type hostLifeline struct {
	listener   net.Listener
	notices    chan testHostChild
	mu         sync.Mutex
	lines      []net.Conn
	acceptDone chan struct{}
}

func newHostLifeline(t *testing.T, barrier bool) *hostLifeline {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lifeline := &hostLifeline{listener: listener, notices: make(chan testHostChild, 8), acceptDone: make(chan struct{})}
	go func() {
		defer close(lifeline.acceptDone)
		for {
			line, err := listener.Accept()
			if err != nil {
				return
			}
			lifeline.mu.Lock()
			lifeline.lines = append(lifeline.lines, line)
			lifeline.mu.Unlock()
			go func() {
				var notice childNotice
				if json.NewDecoder(line).Decode(&notice) != nil {
					_ = line.Close()
					return
				}
				ended := make(chan struct{})
				if !barrier {
					_, _ = line.Write([]byte{'g'})
				}
				lifeline.notices <- testHostChild{notice, line, ended}
				_, _ = io.Copy(io.Discard, line)
				close(ended)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-lifeline.acceptDone
		lifeline.mu.Lock()
		defer lifeline.mu.Unlock()
		for _, line := range lifeline.lines {
			_ = line.Close()
		}
	})
	return lifeline
}
func (l *hostLifeline) command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, args...)
	cmd.Env = append(os.Environ(), "DWARF_HOST_TEST_HELPER=command", "DWARF_HOST_TEST_LIFELINE="+l.listener.Addr().String())
	return cmd
}
func hostFixture(t *testing.T) (string, string) {
	t.Helper()
	root, _, origin := restartPrefix(t, 99)
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, integratedStartupSettings(t, root, origin)
}
func requireCommand(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("host command: %v\n%s", err, output)
	}
	return string(output)
}
func connectHost(t *testing.T, root string) *host.Control {
	t.Helper()
	control, err := host.Connect(root)
	if err != nil {
		t.Fatal(err)
	}
	return control
}
func shutdownTestHost(t *testing.T, l *hostLifeline, root string, child testHostChild) string {
	t.Helper()
	output := requireCommand(t, l.command(t, "--shutdown", "--colony-dir", root))
	<-child.ended
	store, _, err := ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal("shutdown retained writer lock", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return output
}
func TestHostConcurrentStart(t *testing.T) {
	// Helpers own process lifetimes and the fixture uses a credential environment.
	root, settings := hostFixture(t)
	line := newHostLifeline(t, false)
	start := make(chan struct{})
	type result struct {
		output []byte
		err    error
	}
	results := make(chan result, 2)
	for range 2 {
		cmd := line.command(t, "--host", "--no-terminal", "--colony-dir", root, "--settings", settings)
		go func() { <-start; output, err := cmd.CombinedOutput(); results <- result{output, err} }()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("simultaneous starts: %v %v\n%s\n%s", first.err, second.err, first.output, second.output)
	}
	child := <-line.notices
	control := connectHost(t, root)
	id := control.Welcome.HostID
	_ = control.Close()
	for _, output := range [][]byte{first.output, second.output} {
		if !bytes.Contains(output, []byte(id.String()+" ready")) {
			t.Fatalf("bootstrap did not report winner %s: %s", id, output)
		}
	}
	if id != child.HostID {
		t.Fatal("different host incarnation")
	}
	if store, _, err := ledgerstore.Open(root, ledger.Defined()); !errors.Is(err, ledgerstore.ErrLocked) {
		if store != nil {
			store.Close()
		}
		t.Fatalf("live host lock = %v", err)
	}
	shutdownTestHost(t, line, root, child)
}
func TestDetachedHostLifecycle(t *testing.T) {
	t.Run("managed", func(t *testing.T) {
		h := newSetupCLI(t)
		_, settings := h.agent(t, "Scout")
		name := "DWARF_MANAGED_HOST_" + strings.ReplaceAll(uuid.NewV7().String(), "-", "_")
		t.Setenv(name, "synthetic-managed-host-credential")
		h.apply(t, h.review(t, "credential bind", map[string]any{"provider": "anthropic", "source_kind": "environment", "source_locator": name}, "--context", "Scout/General work"))
		_, before := h.snapshot(t)
		line := newHostLifeline(t, false)
		output := requireCommand(t, line.command(t, "--host", "--no-terminal", "--colony-dir", h.colony))
		child := <-line.notices
		if !strings.Contains(output, child.HostID.String()+" ready") || strings.Contains(output, name) || strings.Contains(output, "synthetic-managed-host-credential") {
			t.Fatal("managed host did not reach ready with sanitized output", output)
		}
		shutdownTestHost(t, line, h.colony, child)
		_, after := h.snapshot(t)
		if len(after.Credentials) != 1 || after.Credentials[0].CredentialVersion == before.Credentials[0].CredentialVersion || after.CredentialVersions[settings.CredentialScopeID] != before.CredentialVersions[settings.CredentialScopeID]+1 {
			t.Fatal("detached managed startup did not rebind the selected credential once")
		}
		t.Setenv(name, "")
		refused, err := line.command(t, "--host", "--no-terminal", "--colony-dir", h.colony).CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("missing managed credential did not refuse: %v %s", err, refused)
		}
		requireSetupFailure(t, exit.ExitCode(), string(refused), "credential_invalid", "credential bind --input --review-out")
		if strings.Contains(string(refused), name) || !strings.Contains(string(refused), settings.CredentialScopeID.String()) {
			t.Fatal("managed host refusal leaked locator or omitted credential scope", string(refused))
		}
		failed := <-line.notices
		<-failed.ended
		_, unchanged := h.snapshot(t)
		if unchanged.ThroughSequence != after.ThroughSequence {
			t.Fatal("refused managed host startup published a credential or turn")
		}
	})
	root, settings := hostFixture(t)
	line := newHostLifeline(t, true)
	cmd := line.command(t, "--host", "--no-terminal", "--colony-dir", root, "--settings", settings)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child := <-line.notices
	watcher := connectHost(t, root)
	states := []string{watcher.Welcome.State}
	observed := make(chan error, 1)
	go func() {
		_, err := watcher.AwaitReady(func(status launcher.HostStatusResult) {
			if states[len(states)-1] != status.State {
				states = append(states, status.State)
			}
		})
		observed <- err
	}()
	if _, err := child.line.Write([]byte{'g'}); err != nil {
		t.Fatal(err)
	}
	if err := <-observed; err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("bootstrap: %v %s", err, output.String())
	}
	if !slices.Equal(states, []string{"booting", "recovering", "ready"}) {
		t.Fatalf("lifecycle = %v", states)
	}
	if !strings.Contains(output.String(), child.HostID.String()+" ready") || !strings.Contains(output.String(), "colony opened") || !strings.Contains(output.String(), "credential") {
		t.Fatal("ready bootstrap omitted startup summary", output.String())
	}
	_ = watcher.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	view := exec.Command(executable, root)
	view.Env = append(os.Environ(), "DWARF_HOST_TEST_HELPER=view")
	input, err := view.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	stdout, err := view.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := view.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = view.Process.Kill() })
	if text, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || text != "connected\n" {
		t.Fatalf("view did not attach: %q %v", text, err)
	}
	if err := view.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := view.Wait(); err == nil {
		t.Fatal("killed view reported success")
	}
	survivor := connectHost(t, root)
	if survivor.Welcome.HostID != child.HostID {
		t.Fatal("closing and killing views replaced the host")
	}
	_ = survivor.Close()
	final := shutdownTestHost(t, line, root, child)
	quiescing, stopped := strings.Index(final, " quiescing"), strings.Index(final, " stopped")
	if quiescing < 0 || stopped <= quiescing {
		t.Fatal("shutdown states out of order", final)
	}
}
func TestHostDiscoveryIsAdvisory(t *testing.T) {
	root, settings := hostFixture(t)
	line := newHostLifeline(t, false)
	bootstrap := line.command(t, "--host", "--no-terminal", "--colony-dir", root, "--settings", settings)
	bootstrap.Env = append(bootstrap.Env, "DWARF_HOST_TEST_REAPER=1")
	input, err := bootstrap.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	outputPipe, err := bootstrap.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = bootstrap.Process.Kill()
			_ = bootstrap.Wait()
		}
	})
	first := <-line.notices
	if _, err := fmt.Fprintln(input, first.PID); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(outputPipe)
	waiting := false
	for scanner.Scan() {
		if scanner.Text() == "awaiting-host-exit" {
			waiting = true
			break
		}
	}
	if !waiting {
		t.Fatal("bootstrap did not retain the crash child's wait", scanner.Err())
	}
	process, err := os.FindProcess(first.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = process.Release()
	if err := bootstrap.Wait(); err != nil {
		t.Fatal("bootstrap did not positively wait the crash child", err)
	}
	waited = true
	<-first.ended
	hintPath := filepath.Join(root, "run", "host.json")
	hintBefore, err := os.ReadFile(hintPath)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := line.command(t, "--host", "--no-terminal", "--colony-dir", root).CombinedOutput()
	if err == nil || !bytes.Contains(missing, []byte("settings_required")) {
		t.Fatalf("missing legacy settings: %v %s", err, missing)
	}
	hintAfter, err := os.ReadFile(hintPath)
	if err != nil || !bytes.Equal(hintBefore, hintAfter) {
		t.Fatal("refused bootstrap changed predecessor discovery", err)
	}
	select {
	case <-line.notices:
		t.Fatal("missing settings spawned a candidate")
	default:
	}
	output := requireCommand(t, line.command(t, "--host", "--no-terminal", "--colony-dir", root, "--settings", settings))
	second := <-line.notices
	if first.HostID == second.HostID || !strings.Contains(output, "previous_host_unclean") {
		t.Fatal("unclean restart did not change incarnation and report recovery", output)
	}
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	colony, err := ledgerstore.ReadColony(root)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := owner.ReadDiscovery(root, colony)
	if err != nil || discovery.HostID != second.HostID {
		t.Fatal("stale discovery was not replaced", err)
	}
	path := filepath.Join(root, "run", "host.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	forged := discovery
	forged.Endpoint = "another-endpoint"
	altered, err := json.Marshal(forged)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, altered, 0600); err != nil {
		t.Fatal(err)
	}
	refused, err := line.command(t, "--host", "--no-terminal", "--colony-dir", root, "--settings", settings).CombinedOutput()
	if err == nil || !bytes.Contains(refused, []byte("non_host_holder")) {
		t.Fatalf("forged discovery start: %v %s", err, refused)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	control := connectHost(t, root)
	if control.Welcome.HostID != second.HostID {
		t.Fatal("forged hint started another Core")
	}
	_ = control.Close()
	shutdownTestHost(t, line, root, second)
}
func TestStartRefusalLines(t *testing.T) {
	line := newHostLifeline(t, false)
	root, settings := hostFixture(t)
	for _, row := range []struct{ name, colony, settings, token string }{
		{"not_colony", t.TempDir(), settings, "startup refused: colony: code=storage_unavailable "},
		{"settings_unreadable", root, filepath.Join(t.TempDir(), "missing.json"), "startup refused: settings: code=review_invalid "},
	} {
		t.Run(row.name, func(t *testing.T) {
			output, err := line.command(t, "--host", "--no-terminal", "--colony-dir", row.colony, "--settings", row.settings).CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(output, []byte(row.token)) {
				t.Fatalf("startup refusal: %v %s", err, output)
			}
			if bytes.Contains(output, []byte(row.colony)) || bytes.Contains(output, []byte(row.settings)) {
				t.Fatal("startup refusal disclosed path")
			}
		})
	}
	output, err := line.command(t, "--shutdown", "--colony-dir", root).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(output, []byte("no_host")) {
		t.Fatalf("absent shutdown: %v %s", err, output)
	}
}

type terminalProcess struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	lines  chan string
	done   chan error
	output strings.Builder
	waited bool
}

func startTerminalProcess(t *testing.T, cmd *exec.Cmd) *terminalProcess {
	t.Helper()
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	p := &terminalProcess{cmd: cmd, input: input, lines: make(chan string, 1024), done: make(chan error, 1)}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		scanner := bufio.NewScanner(output)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		for scanner.Scan() {
			p.lines <- scanner.Text()
		}
		close(p.lines)
		p.done <- errors.Join(scanner.Err(), cmd.Wait())
	}()
	t.Cleanup(func() {
		_ = input.Close()
		if !p.waited {
			_ = cmd.Process.Kill()
			for range p.lines {
			}
			<-p.done
		}
	})
	return p
}
func (p *terminalProcess) until(t *testing.T, text string) string {
	t.Helper()
	for line := range p.lines {
		p.output.WriteString(line + "\n")
		if strings.Contains(line, text) {
			return line
		}
	}
	t.Fatalf("terminal ended before %q:\n%s", text, p.output.String())
	return ""
}
func (p *terminalProcess) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p.input, line+"\n"); err != nil {
		t.Fatal(err)
	}
}
func (p *terminalProcess) end(t *testing.T, want int) string {
	t.Helper()
	for line := range p.lines {
		p.output.WriteString(line + "\n")
	}
	err := <-p.done
	p.waited = true
	if want == 0 && err != nil {
		t.Fatalf("terminal exit: %v\n%s", err, p.output.String())
	}
	if want != 0 {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || want > 0 && exit.ExitCode() != want {
			t.Fatalf("terminal exit: %v, want %d\n%s", err, want, p.output.String())
		}
	}
	return p.output.String()
}

type terminalWire struct {
	conn    *localipc.Conn
	welcome launcher.Welcome
	next    int64
	bytes   bytes.Buffer
}

func connectTerminalWire(t *testing.T, root string) *terminalWire {
	t.Helper()
	colony, err := ledgerstore.ReadColony(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := owner.ReadDiscovery(root, colony)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := owner.Dial(discovery)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	p := &terminalWire{conn: conn, next: 1}
	hello := launcher.Hello{Kind: "hello", Versions: []int64{launcher.DraftVersion}, Profile: "base", ColonyID: colony, ConnectionID: uuid.NewV7()}
	raw, err := launcher.Encode(hello, "")
	if err != nil {
		t.Fatal(err)
	}
	p.bytes.Write(raw)
	if err := localipc.WriteFrame(conn, raw); err != nil {
		t.Fatal(err)
	}
	raw, err = localipc.ReadFrame(conn, true)
	if err != nil {
		t.Fatal(err)
	}
	p.bytes.Write(raw)
	message, err := launcher.Decode(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	p.welcome = message.(launcher.Welcome)
	return p
}
func (p *terminalWire) call(t *testing.T, request launcher.Request) launcher.Response {
	t.Helper()
	request.Envelope = launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: p.welcome.ConnectionID, Seq: p.next, Kind: "request"}
	request.RPCID = p.next
	p.next++
	// Intentional unknown operations enter the real pipe's strict decoder.
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	p.bytes.Write(raw)
	if err := localipc.WriteFrame(p.conn, raw); err != nil {
		t.Fatal(err)
	}
	for {
		raw, err = localipc.ReadFrame(p.conn, true)
		if err != nil {
			t.Fatal(err)
		}
		p.bytes.Write(raw)
		message, err := launcher.Decode(raw, request.Operation)
		if err != nil {
			t.Fatal(err)
		}
		if response, ok := message.(launcher.Response); ok {
			if response.RPCID != request.RPCID || !response.Last {
				t.Fatalf("unexpected response %+v", response)
			}
			return response
		}
		if _, ok := message.(launcher.HostState); !ok {
			t.Fatalf("unexpected message %T", message)
		}
	}
}
func (p *terminalWire) binding(t *testing.T) (launcher.Binding, launcher.SessionRow) {
	t.Helper()
	response := p.call(t, launcher.Request{Operation: "session.list", Arguments: launcher.SessionList{Limit: 128}})
	if response.Code != launcher.OK {
		t.Fatal(response.Code)
	}
	rows := response.Result.(launcher.SessionListResult).Rows
	if len(rows) != 1 {
		t.Fatalf("fixture contexts: %+v", rows)
	}
	row := rows[0]
	return launcher.Binding{ColonyID: p.welcome.ColonyID, AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID}, row
}
func liveRecords(t *testing.T, root string) []ledger.Record {
	t.Helper()
	colony, err := ledgerstore.ReadColony(root)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := ledger.OpenReader(filepath.Join(root, "log"), ledger.ReadOptions{Colony: colony, Through: ledger.ToEnd, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var out []ledger.Record
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, commit.Records...)
	}
}

func TestTerminalIsAView(t *testing.T) {
	root, settings := hostFixture(t)
	sentinel := "synthetic-host-secret-not-a-provider-key"
	t.Setenv("DWARF_INTEGRATED_SYNTHETIC_SOURCE", sentinel)
	line := newHostLifeline(t, false)
	first := startTerminalProcess(t, line.command(t, "--colony-dir", root, "--settings", settings))
	first.until(t, " ready ")
	child := <-line.notices
	second := startTerminalProcess(t, line.command(t, "--attach", "--colony-dir", root))
	second.until(t, " snapshot through_seq=")
	second.until(t, " ready ")
	first.send(t, "/quit")
	firstOutput := first.end(t, 0)
	if strings.Count(firstOutput, "host "+child.HostID.String()+" ready") != 1 {
		t.Fatal("default invocation repeated the ready host state", firstOutput)
	}
	if err := second.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	secondOutput := second.end(t, -1)
	wire := connectTerminalWire(t, root)
	if wire.welcome.HostID != child.HostID || wire.welcome.State != "ready" {
		t.Fatal("detaching views changed the host")
	}
	binding, _ := wire.binding(t)
	wire.call(t, launcher.Request{Operation: "host.status", Arguments: launcher.HostStatus{}})
	wire.call(t, launcher.Request{Operation: "context.status", Binding: &binding, Arguments: launcher.ContextStatus{}})
	wire.call(t, launcher.Request{Operation: "session.events", Binding: &binding, Arguments: launcher.SessionEvents{AfterSeq: 0, Limit: 128}})
	before := liveRecords(t, root)
	for _, operation := range []string{"tools.invoke", "grant.issue", "process.start"} {
		response := wire.call(t, launcher.Request{Operation: operation, Arguments: struct{}{}})
		if response.Code != launcher.InvalidCommand {
			t.Fatalf("unknown operation accepted: %s %+v", operation, response)
		}
	}
	after := liveRecords(t, root)
	if len(after) != len(before) {
		t.Fatal("unknown operations appended native, launcher or provider effects")
	}
	third := startTerminalProcess(t, line.command(t, "--attach", "--colony-dir", root))
	third.until(t, " snapshot through_seq=")
	third.until(t, " ready ")
	if !strings.Contains(third.output.String(), child.HostID.String()) || !strings.Contains(third.output.String(), "colony opened:") || !strings.Contains(third.output.String(), "credential scope=") {
		t.Fatal("reattach omitted the original host or startup summary")
	}
	third.send(t, "/shutdown")
	thirdOutput := third.end(t, 0)
	if q, s := strings.Index(thirdOutput, "host quiescing"), strings.Index(thirdOutput, "host stopped"); q < 0 || s <= q {
		t.Fatal("view shutdown did not observe quiescing then stopped", thirdOutput)
	}
	<-child.ended
	store, _, err := ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal("view shutdown retained writer lock", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, captured := range []string{firstOutput, secondOutput, thirdOutput, wire.bytes.String()} {
		if strings.Contains(captured, sentinel) || strings.Contains(captured, "DWARF_INTEGRATED_SYNTHETIC_SOURCE") {
			t.Fatal("IPC or terminal disclosed a credential value or locator")
		}
	}
	t.Logf("first view:\n%sreattached view:\n%s", firstOutput, thirdOutput)
}

func TestLauncherRetryAcrossRestart(t *testing.T) {
	h := newSetupCLI(t)
	scope, _ := h.agent(t, "Retry")
	h.apply(t, h.review(t, "grant issue", map[string]any{"origin": scope, "spec": map[string]any{
		"grant_id": uuid.NewV7(), "grantee": scope, "recipients": []ledger.Binding{scope},
		"operations": []string{"turn.start"}, "resources": []any{map[string]any{"kind": "context", "binding": scope, "scope": "context", "slots": []string{}}},
		"data_class": "private", "limits": ledger.Capacity{TurnSlots: 1}, "delegation_depth": 0, "lifetime": "until_revoked",
	}}))
	root := h.colony
	line := newHostLifeline(t, false)
	bootstrap := line.command(t, "--host", "--no-terminal", "--colony-dir", root)
	bootstrap.Env = append(bootstrap.Env, "DWARF_HOST_TEST_REAPER=1")
	parent := startTerminalProcess(t, bootstrap)
	child := <-line.notices
	parent.send(t, fmt.Sprint(child.PID))
	parent.until(t, "awaiting-host-exit")
	first := connectTerminalWire(t, root)
	binding, row := first.binding(t)
	command := uuid.NewV7()
	request := launcher.Request{Operation: "message.send", CommandID: command, Binding: &binding, Expected: &launcher.Expected{Kind: "context", ID: binding.ContextID, Revision: row.ContextRevision}, Arguments: launcher.MessageSend{TurnID: uuid.NewV7(), Text: "Refused before missing route admission."}}
	answer := first.call(t, request)
	if answer.Code != launcher.Unavailable {
		t.Fatalf("fixture must refuse before provider admission: %+v", answer)
	}
	bound, ok := answer.Result.(launcher.MutationResult)
	if !ok || bound.BindingSequence == 0 || bound.State != "bound" {
		t.Fatalf("fixture did not bind refused meaning: %+v", answer)
	}
	second := connectTerminalWire(t, root)
	retry := second.call(t, request)
	if retry.Code != answer.Code || retry.Result != answer.Result {
		t.Fatalf("same-ID retry changed answer: %+v %+v", answer, retry)
	}
	kill, err := os.FindProcess(child.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := kill.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = kill.Release()
	parent.end(t, 0)
	<-child.ended
	_ = first.conn.Close()
	_ = second.conn.Close()
	requireCommand(t, line.command(t, "--host", "--no-terminal", "--colony-dir", root))
	restarted := <-line.notices
	third := connectTerminalWire(t, root)
	retry = third.call(t, request)
	if retry.Code != answer.Code || retry.Result != answer.Result {
		t.Fatalf("restart changed bound retry: %+v %+v", answer, retry)
	}
	before := liveRecords(t, root)
	request.Arguments = launcher.MessageSend{TurnID: uuid.NewV7(), Text: "Changed meaning."}
	if response := third.call(t, request); response.Code != launcher.CommandMismatch {
		t.Fatalf("changed meaning accepted: %+v", response)
	}
	after := liveRecords(t, root)
	if len(after) != len(before) {
		t.Fatal("changed-meaning retry appended")
	}
	binds := 0
	for _, record := range after {
		if record.Type == ledger.TypeLauncherCommandBound {
			binds++
		}
	}
	if binds != 1 {
		t.Fatalf("same-ID retries wrote %d binds", binds)
	}
	shutdownTestHost(t, line, root, restarted)
}

func TestViewRefusalLines(t *testing.T) {
	root, settings := hostFixture(t)
	line := newHostLifeline(t, false)
	absent, err := line.command(t, "--attach", "--colony-dir", root).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(absent, []byte("no_host:")) {
		t.Fatalf("absent attach: %v %s", err, absent)
	}
	bootstrap := line.command(t, "--host", "--no-terminal", "--colony-dir", root, "--settings", settings)
	bootstrap.Env = append(bootstrap.Env, "DWARF_HOST_TEST_REAPER=1")
	parent := startTerminalProcess(t, bootstrap)
	child := <-line.notices
	parent.send(t, fmt.Sprint(child.PID))
	parent.until(t, "awaiting-host-exit")
	client, err := connectView(root)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := client.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
	row := rows[0]
	view := startTerminalProcess(t, line.command(t, "--attach", "--colony-dir", root, "--settings", settings))
	view.until(t, " ready ")
	if strings.Count(view.output.String(), "validation_disabled:") != 1 {
		t.Fatal("validation-disabled startup notice missing or repeated", view.output.String())
	}
	view.send(t, fmt.Sprintf(`/send {"schema":1,"command_id":%q,"context_id":%q,"operation":"message.send","expected":{"kind":"context","id":%q,"revision":%d},"arguments":{"turn_id":%q,"text":"Stale; never admitted."}}`, uuid.NewV7(), row.ContextID, row.ContextID, row.ContextRevision+1, uuid.NewV7()))
	view.until(t, "refused: message.send stale_revision")
	view.send(t, fmt.Sprintf(`/send {"schema":1,"command_id":%q,"context_id":%q,"operation":"validation.request","arguments":{"workspace_id":%q,"subject":{"kind":"canonical"}}}`, uuid.NewV7(), row.ContextID, uuid.NewV7()))
	refused := view.until(t, "refused: validation.request")
	if !strings.Contains(refused, "validation_disabled") || !strings.Contains(refused, "validation_capacity") {
		t.Fatal("validation refusal lost its own class/reason", refused)
	}
	view.send(t, fmt.Sprintf(`/send {"schema":1,"command_id":%q,"context_id":%q,"operation":"promotion.request","expected":{"kind":"context","id":%q,"revision":%d},"arguments":{"workspace_id":%q,"head":%q}}`, uuid.NewV7(), row.ContextID, row.ContextID, row.ContextRevision, uuid.NewV7(), uuid.NewV7()))
	promotion := view.until(t, "refused: promotion.request")
	binding := view.until(t, "state=bound")
	if !strings.Contains(promotion, "unavailable") || strings.Contains(promotion+binding, "applied") || strings.Contains(promotion+binding, "accepted") {
		t.Fatal("unavailable promotion was described as applied", promotion, binding)
	}
	kill, err := os.FindProcess(child.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := kill.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = kill.Release()
	parent.end(t, 0)
	<-child.ended
	view.until(t, "host_connection_lost:")
	view.send(t, "/reconnect")
	view.until(t, "no_host:")
	view.send(t, "not connected")
	view.until(t, "disconnected:")
	restart := line.command(t, "--host", "--no-terminal", "--colony-dir", root, "--settings", settings)
	restart.Env = append(restart.Env, "DWARF_HOST_TEST_REAPER=clean")
	restarted := startTerminalProcess(t, restart)
	next := <-line.notices
	restarted.send(t, fmt.Sprint(next.PID))
	restarted.until(t, "awaiting-host-exit")
	view.send(t, "/reconnect")
	view.until(t, next.HostID.String())
	view.until(t, "resumed after_seq=")
	view.send(t, "/quit")
	output := view.end(t, 0)
	wire := connectTerminalWire(t, root)
	if wire.welcome.HostID != next.HostID || wire.welcome.State != "ready" {
		t.Fatal("reconnected view exit changed the host")
	}
	wire.conn.Close()
	shutdownTestHost(t, line, root, next)
	restarted.end(t, 0)
	if strings.Count(output, "refused: validation.request") != 1 {
		t.Fatal("validation refusal duplicated", output)
	}
	t.Log(output)
}

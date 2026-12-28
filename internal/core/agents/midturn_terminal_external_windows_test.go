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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

func TestMidTurnChecksTerminal(t *testing.T) {
	if encoded := os.Getenv("DWARF_MIDTURN_TERMINAL_HOST"); encoded != "" {
		midTurnTerminalHostChild(t, encoded)
		return
	}
	t.Parallel()
	ctx := terminalTestContext(t)
	fixture, workspaceID := agents.NewMidTurnTerminalHostFixture(t)
	child := startMidTurnTerminalHost(t, ctx, fixture)
	view := openPromotionTerminal(t, ctx, fixture, uuid.UUID{})
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("detached transcript:\n%s\nhelper transcript:\n%s", view.text(), child.text())
		}
	})
	view.ready(t)
	child.wait(t, 0, "direct ", " ready ")
	setting := fixture.Settings.Contexts[0]
	view.send(t, "show the failed check and the count refusal")
	failed := view.wait(t, 0, "checks_failed", "outcome=failed", "next:")
	refused := view.wait(t, failed, "checks_run_bound", "name=mid_turn_checks.max_runs_per_turn", "next:")
	view.wait(t, refused, "final (durable): answer")
	child.wait(t, 0, "direct ", "final (durable): answer")
	var finished ledger.Record
	counts := make(map[string]int)
	midTurnTerminalScan(t, fixture, func(r ledger.Record) {
		counts[r.Type]++
		if r.Type == ledger.TypeValidationMidTurnCheckFinished {
			finished = r
		}
	})
	first, err := ledger.DecodeValidationMidTurnCheckFinished(finished.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if counts[ledger.TypeValidationMidTurnCheckStarted] != 1 || counts[ledger.TypeValidationMidTurnEnded] != 1 {
		t.Fatal("count refusal launched or lost the completed run:", counts)
	}
	label := "[" + setting.AgentID.String()[28:] + "/" + setting.ContextID.String()[28:] + "/" + finished.TurnID.String()[28:] + "]"
	facts := []string{label, "check=" + workspaceID.String() + ":first", "run=" + first.RunID.String(), "reason=" + first.Reason}
	for _, fact := range facts {
		if !strings.Contains(view.line(failed), fact) {
			t.Errorf("detached failure omitted %q: %s", fact, view.line(failed))
		}
	}
	child.wait(t, 0, append([]string{"direct ", "checks_failed", "outcome=failed", "next:"}, facts...)...)
	child.wait(t, 0, "direct ", "checks_run_bound", label, "next:")
	view.send(t, "exercise the audit publication fault")
	broken := view.wait(t, refused+1, "checks_recording_failed", "next:")
	child.wait(t, 0, "direct ", "checks_recording_failed", "next:")
	counts = make(map[string]int)
	var started ledger.Record
	midTurnTerminalScan(t, fixture, func(r ledger.Record) {
		counts[r.Type]++
		if r.Type == ledger.TypeValidationMidTurnCheckStarted {
			started = r
		}
	})
	second, err := ledger.DecodeValidationMidTurnCheckStarted(started.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if counts[ledger.TypeValidationMidTurnRequested] != 2 || counts[ledger.TypeValidationMidTurnCheckStarted] != 2 || counts[ledger.TypeValidationMidTurnCheckFinished] != 1 || counts[ledger.TypeValidationMidTurnEnded] != 1 {
		t.Fatal("publication fault retried, reused or hid an unfinished run:", counts)
	}
	if _, err := os.Stat(filepath.Join(fixture.Root, "validation", "runs", "m"+second.RunID.String())); err != nil {
		t.Fatal("failed run was released instead of retained:", err)
	}
	list, err := view.client.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	remote := view.client.Open(list.Rows)
	status, err := remote.Do(ctx, session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: setting.ContextID, Operation: "turn.status", Arguments: session.TurnStatus{TurnID: started.TurnID}})
	if err != nil {
		t.Fatal(err)
	}
	pending := false
	for _, effect := range status.Data.(session.TurnView).Pending {
		pending = pending || effect.Kind == "midturn_checks"
	}
	if !pending {
		t.Fatal("recording fault discarded its unresolved checks obligation")
	}
	for _, text := range []string{view.text(), child.text()} {
		if strings.Contains(text, "terminal check diagnostic") || strings.Contains(text, "synthetic audit-body publication failure") || strings.Contains(text, fixture.Root) {
			t.Fatal("terminal cause disclosed check output, raw error or host path")
		}
	}
	label = "[" + setting.AgentID.String()[28:] + "/" + setting.ContextID.String()[28:] + "/" + started.TurnID.String()[28:] + "]"
	for _, fact := range []string{label, second.RunID.String(), workspaceID.String() + ":first"} {
		if !strings.Contains(view.line(broken), fact) {
			t.Errorf("recording fault omitted %q: %s", fact, view.line(broken))
		}
	}
	view.stop(t)
	child.kill(t)
	t.Log("real_check_launches=2; direct and detached views share one real helper host")
}

func midTurnTerminalScan(t *testing.T, fixture agents.TerminalHostFixture, visit func(ledger.Record)) {
	t.Helper()
	reader, err := ledger.OpenReader(filepath.Join(fixture.Root, "log"), ledger.ReadOptions{Colony: fixture.ColonyID, Through: ledger.ToEnd, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range commit.Records {
			visit(record)
		}
	}
}

func midTurnTerminalHostChild(t *testing.T, encoded string) {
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
	t.Cleanup(func() { _ = h.Abort() })
	var service *agents.Service
	bindings := func(ctx context.Context, s *agents.Service, settings terminal.Settings) (terminal.Settings, error) {
		service = s
		return agents.BindMidTurnTerminalHost(ctx, s, fixture, settings)
	}
	if failure := h.Start(t.Context(), host.Configuration{Load: fixture.Load(), Bindings: bindings}); failure != nil {
		t.Fatal(failure)
	}
	setting := fixture.Settings.Contexts[0]
	view, err := service.OpenSession(t.Context(), agents.Binding{AgentID: setting.AgentID, ContextID: setting.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	out, writer := io.Pipe()
	defer writer.Close()
	go func() {
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			fmt.Fprintln(os.Stdout, "direct "+scanner.Text())
		}
	}()
	fmt.Fprintln(os.Stdout, "terminal-host-ready")
	config := terminal.Config{Format: terminal.Log, Input: os.Stdin, Output: writer, Interrupts: make(chan os.Signal, 1), Describe: terminalCode, Connection: terminal.Connection{Agents: []terminal.Agent{{AgentID: setting.AgentID, Session: view, Contexts: []terminal.Context{{ContextID: setting.ContextID, Title: setting.DisplayTitle}}}}}}
	if err := terminal.Run(t.Context(), config); err != nil {
		t.Fatal(err)
	}
}

type midTurnHostLines struct {
	ctx    context.Context
	cmd    *exec.Cmd
	input  io.WriteCloser
	mu     sync.Mutex
	lines  []string
	more   chan struct{}
	done   chan struct{}
	stderr bytes.Buffer
	err    error
	stop   sync.Once
}

func startMidTurnTerminalHost(t *testing.T, ctx context.Context, fixture agents.TerminalHostFixture) *midTurnHostLines {
	t.Helper()
	raw, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestMidTurnChecksTerminal$", "-test.timeout=10m")
	cmd.Env = append(os.Environ(), "DWARF_MIDTURN_TERMINAL_HOST="+base64.StdEncoding.EncodeToString(raw))
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	h := &midTurnHostLines{ctx: ctx, cmd: cmd, input: input, more: make(chan struct{}, 1), done: make(chan struct{})}
	cmd.Stderr = &h.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.kill(t) })
	go func() {
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			h.mu.Lock()
			h.lines = append(h.lines, scanner.Text())
			h.mu.Unlock()
			select {
			case h.more <- struct{}{}:
			default:
			}
		}
		h.err = cmd.Wait()
		close(h.done)
	}()
	h.wait(t, 0, "terminal-host-ready")
	return h
}

func (h *midTurnHostLines) text() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.lines, "\n")
}

func (h *midTurnHostLines) wait(t *testing.T, from int, parts ...string) int {
	t.Helper()
	for {
		h.mu.Lock()
		for ; from < len(h.lines); from++ {
			matched := true
			for _, part := range parts {
				matched = matched && strings.Contains(h.lines[from], part)
			}
			if matched {
				h.mu.Unlock()
				return from
			}
		}
		h.mu.Unlock()
		select {
		case <-h.more:
		case <-h.done:
			t.Fatalf("helper ended before %v: %v\n%s\n%s", parts, h.err, h.text(), h.stderr.String())
		case <-h.ctx.Done():
			t.Fatalf("helper omitted %v: %v\n%s", parts, h.ctx.Err(), h.text())
		}
	}
}

func (h *midTurnHostLines) kill(t *testing.T) {
	t.Helper()
	h.stop.Do(func() {
		_ = h.cmd.Process.Kill()
		_ = h.input.Close()
		select {
		case <-h.done:
		case <-time.After(30 * time.Second):
			t.Error("helper did not reap after kill")
		}
	})
}

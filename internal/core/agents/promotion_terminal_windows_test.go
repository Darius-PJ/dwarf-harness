package agents_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// This view uses the real launcher client and the executable's typed-refusal
// presentation policy, without synthetic replies or a second Core in the test.
func openPromotionTerminal(t *testing.T, ctx context.Context, f agents.TerminalHostFixture, only uuid.UUID) *terminalView {
	t.Helper()
	return promotionWindow(t, ctx, f, only, terminal.Log)
}

func promotionWindow(t *testing.T, ctx context.Context, f agents.TerminalHostFixture, only uuid.UUID, format terminal.Format) *terminalView {
	t.Helper()
	client, transport, rows, err := dialTerminalClient(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if len(rows) == 0 {
		t.Fatal("promotion fixture has no enabled context")
	}
	if only != (uuid.UUID{}) {
		for _, row := range rows {
			if row.ContextID == only {
				rows = []launcher.SessionRow{row}
				break
			}
		}
	}
	a := terminal.Agent{AgentID: rows[0].AgentID, Name: rows[0].AgentName, SessionID: rows[0].SessionID, Session: client.Open(rows)}
	for _, row := range rows {
		a.Contexts = append(a.Contexts, terminal.Context{ContextID: row.ContextID, Title: row.Title})
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(ctx)
	h := &terminalView{ctx: ctx, input: inW, client: client, transport: transport, more: make(chan struct{}), done: make(chan struct{})}
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		scanner := bufio.NewScanner(outR)
		scanner.Buffer(make([]byte, 64<<10), 8<<20)
		for scanner.Scan() {
			h.mu.Lock()
			h.lines = append(h.lines, scanner.Text())
			close(h.more)
			h.more = make(chan struct{})
			h.mu.Unlock()
		}
		if err := scanner.Err(); err != nil {
			t.Error(err)
		}
	}()
	describe := func(err error) string {
		var remote *launcherclient.Refusal
		if !errors.As(err, &remote) {
			return describeTerminal(err)
		}
		cause := terminal.HostCauseFor(string(remote.Code))
		if promotion, ok := terminal.PromotionCauseFor(remote.Reason); ok {
			cause = promotion
		}
		detail := string(remote.Code)
		if remote.Reason != "" {
			detail += ":" + remote.Reason
		}
		return detail + ": " + cause.Cause + "; next: " + cause.Next
	}
	go func() {
		h.err = terminal.Run(ctx, terminal.Config{Format: format, Connection: terminal.Connection{HostID: client.Welcome.HostID, ConnectionID: client.Welcome.ConnectionID, Agents: []terminal.Agent{a}, Code: terminalCode, Done: client.Done(), Err: client.Err, Close: client.Close}, Input: inR, Output: outW, Describe: describe})
		_ = outW.Close()
		_ = inR.Close()
		<-scanned
		close(h.done)
	}()
	t.Cleanup(func() { cancel(); transport.release(); client.Close(); _ = inW.Close(); <-h.done })
	return h
}

func promotionTerminalMark(h *terminalView) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.lines)
}

func promotionTerminalSend(t *testing.T, h *terminalView, contextID uuid.UUID, operation string, arguments any) uuid.UUID {
	t.Helper()
	id := uuid.NewV7()
	command := map[string]any{"schema": 1, "command_id": id, "context_id": contextID, "operation": operation, "arguments": arguments}
	if operation == "promotion.request" {
		list, err := h.client.Sessions(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range list.Rows {
			if row.ContextID == contextID {
				command["expected"] = map[string]any{"kind": "context", "id": contextID, "revision": row.ContextRevision}
				found = true
			}
		}
		if !found {
			t.Fatal("promotion context was not enabled")
		}
	}
	raw, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	h.send(t, "/send "+string(raw))
	return id
}

func TestPromotionLandFromTerminal(t *testing.T) {
	t.Parallel()
	f := agents.NewPromotionTerminalFixture(t)
	stop, _, _, _ := startTerminalHost(t, t.Context(), f.Host)
	h := promotionWindow(t, t.Context(), f.Host, f.Host.Settings.Contexts[0].ContextID, terminal.Plain)
	initial := agents.PromotionTerminalMain(t, f.CommonDir)
	h.send(t, "/land")
	f.NextCheck(t)("ok")
	landed := h.wait(t, 0, ": LANDED:")
	first := agents.PromotionTerminalMain(t, f.CommonDir)
	if first == initial {
		t.Fatal("reported landing without moving main", h.text())
	}

	edit := func(value string) {
		t.Helper()
		if err := os.WriteFile(f.SubjectPath, []byte("package check\n// "+value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit("broken")
	h.send(t, "/land")
	f.NextCheck(t)("required test failed")
	failed := h.wait(t, landed+1, "NOT LANDED:")
	if line := h.line(failed); !strings.Contains(line, "TestRequired") || !strings.Contains(line, "first") || agents.PromotionTerminalMain(t, f.CommonDir) != first {
		t.Fatal("missing test/check or rejection moved main", h.text())
	}
	retry := h.wait(t, failed+1, "/land ")
	_, choice, _ := strings.Cut(h.line(retry), "/land ")
	if !strings.Contains(choice, "/") || strings.Contains(choice, f.WorkspaceID.String()) {
		t.Fatal("missing named retry", h.text())
	}
	edit("fixed")
	h.send(t, "/land "+choice)
	f.NextCheck(t)("ok")
	h.wait(t, retry+1, ": LANDED:")
	h.stop(t)
	stop()
	counts := agents.PromotionTerminalRecords(t, f.Host)
	if agents.PromotionTerminalMain(t, f.CommonDir) == first || counts[ledger.TypePromotionAccepted] != 2 || counts[ledger.TypeValidationAttemptStarted] != 3 {
		t.Fatalf("wrong retry effect or number of checks: %v\n%s", counts, h.text())
	}
}

func TestPromotionTerminal(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	t.Cleanup(cancel)
	fixture := agents.NewPromotionTerminalFixture(t)
	// The unchanged S3 crash child owns a separate colony/process and pays
	// its own first seed build (PM Q3 corrects the assignment's one-colony text).
	recovery, request, thirdTip := agents.NewPromotionTerminalRecovery(t, ctx, fixture.Host)

	stop, _, _, _ := startTerminalHost(t, ctx, fixture.Host)
	h := openPromotionTerminal(t, ctx, fixture.Host, uuid.UUID{})
	h.ready(t)
	a, b, separate := fixture.Host.Settings.Contexts[0].ContextID, fixture.Host.Settings.Contexts[1].ContextID, fixture.Host.Settings.Contexts[2].ContextID
	first := promotionTerminalSend(t, h, a, "promotion.request", launcher.PromotionRequest{WorkspaceID: fixture.WorkspaceID})
	admission := h.wait(t, 0, "promotion.request admitted", "request="+first.String(), "receipt=", "effect=")
	if line := h.line(admission); strings.Contains(line, "accepted") || strings.Contains(line, "landed") {
		t.Fatal("admission was displayed as a landing", line)
	}
	releaseFirst := fixture.NextCheck(t)
	h.wait(t, admission+1, "promotion", "request="+first.String(), "phase=validating")
	releaseFirst("ok")
	h.wait(t, admission+1, "promotion", "request="+first.String(), "state=accepted")
	// No promotion.status was sent: the completion must arrive through the
	// terminal's existing Wake/read queue, not a manufactured Session event.
	acceptedMain := agents.PromotionTerminalMain(t, fixture.CommonDir)
	second := promotionTerminalSend(t, h, b, "promotion.request", launcher.PromotionRequest{WorkspaceID: fixture.WorkspaceID})
	h.wait(t, admission+1, "promotion.request admitted", "request="+second.String())
	releaseSecond := fixture.NextCheck(t)
	h.wait(t, admission+1, "promotion", "request="+second.String(), "phase=validating")
	// Cancel a local successor while its failing leader still owns the lane.
	// The successor must never launch, nor become dependency_failed.
	mark := promotionTerminalMark(h)
	third := promotionTerminalSend(t, h, b, "promotion.request", launcher.PromotionRequest{WorkspaceID: fixture.WorkspaceID, Head: second})
	h.wait(t, mark, "promotion.request admitted", "request="+third.String())
	h.stop(t)
	h = openPromotionTerminal(t, ctx, fixture.Host, uuid.UUID{})
	h.ready(t)
	queued := h.wait(t, 0, "promotion", "request="+third.String(), "state=pending")
	if strings.Contains(h.line(queued), "validation=") {
		t.Fatal("queued landing launched a validation", h.line(queued))
	}
	h.wait(t, 0, "promotion", "request="+second.String(), "state=pending", "phase=validating")
	h.wait(t, 0, "promotion", "request="+first.String(), "state=accepted")
	mark = promotionTerminalMark(h)
	promotionTerminalSend(t, h, b, "promotion.cancel", launcher.PromotionCancel{RequestID: third})
	cancelled := h.wait(t, mark, "promotion.cancel cancelled", "request="+third.String())
	if line := h.line(cancelled); strings.Contains(line, "accepted") || strings.Contains(line, "receipt=") || strings.Contains(line, "effect=") {
		t.Fatal("cancel was displayed as a landing or receipt", line)
	}
	cancelledView := h.wait(t, cancelled+1, "promotion", "request="+third.String(), "state=cancelled")
	if strings.Contains(h.line(cancelledView), "validation=") {
		t.Fatal("cancelled queued landing launched a validation", h.line(cancelledView))
	}
	mark = promotionTerminalMark(h)
	releaseSecond("required check failure")
	failed := h.wait(t, mark, "promotion", "request="+second.String(), "state=rejected", "reason=required_check_failed", "validation=")
	var validationID uuid.UUID
	for _, field := range strings.Fields(h.line(failed)) {
		if text, ok := strings.CutPrefix(field, "validation="); ok {
			var err error
			validationID, err = uuid.Parse(text)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if validationID == (uuid.UUID{}) {
		t.Fatal("rejected landing lost its validation identity")
	}
	h.wait(t, failed+1, "cause", "next:")
	h.wait(t, failed+1, "check", "name=first", "outcome=failed")
	h.wait(t, failed+1, "required", "package=example.test/check", "name=TestRequired", "outcome=failed")
	if agents.PromotionTerminalMain(t, fixture.CommonDir) != acceptedMain {
		t.Fatal("rejected landing moved canonical")
	}
	foreign := openPromotionTerminal(t, ctx, fixture.Host, separate)
	foreign.ready(t)
	mark = promotionTerminalMark(foreign)
	promotionTerminalSend(t, foreign, separate, "promotion.status", launcher.PromotionStatus{RequestID: second})
	denied := foreign.wait(t, mark, "refused:", "promotion.status", "unauthorized")
	for _, identity := range []uuid.UUID{second, validationID, fixture.WorkspaceID} {
		if strings.Contains(foreign.line(denied), identity.String()) {
			t.Fatal("foreign status refusal disclosed a landing identity", foreign.line(denied))
		}
	}
	foreign.stop(t)
	h.stop(t)
	h = openPromotionTerminal(t, ctx, fixture.Host, uuid.UUID{})
	h.ready(t)
	h.wait(t, 0, "promotion", "request="+second.String(), "state=rejected")
	mark = promotionTerminalMark(h)
	promotionTerminalSend(t, h, b, "promotion.status", launcher.PromotionStatus{RequestID: third})
	cancelledView = h.wait(t, mark, "promotion", "request="+third.String(), "state=cancelled")
	if strings.Contains(h.line(cancelledView), "validation=") {
		t.Fatal("leader failure launched the cancelled successor", h.line(cancelledView))
	}
	mark = promotionTerminalMark(h)
	promotionTerminalSend(t, h, a, "promotion.cancel", launcher.PromotionCancel{RequestID: first})
	late := h.wait(t, mark, "promotion.cancel too_late", "request="+first.String())
	h.wait(t, late+1, "promotion", "request="+first.String(), "state=accepted")
	h.stop(t)
	stop()
	counts := agents.PromotionTerminalRecords(t, fixture.Host)
	if counts[ledger.TypeValidationAttemptStarted] != 2 || counts[ledger.TypePromotionAccepted] != 1 {
		t.Fatalf("host terminal launched or accepted unexpected work: %v", counts)
	}
	t.Log("real check launches=2; two host attempts share one colony seed; queued cancellation launches=0")

	stopRecovery, _, _, _ := startTerminalHost(t, ctx, recovery.Host)
	h = openPromotionTerminal(t, ctx, recovery.Host, uuid.UUID{})
	h.ready(t)
	pending := h.wait(t, 0, "promotion", "request="+request.String(), "phase=recovery_pending")
	if strings.Contains(h.line(pending), "state=accepted") {
		t.Fatal("unresolved intent was displayed as accepted")
	}
	h.wait(t, pending+1, "next")
	mark = promotionTerminalMark(h)
	promotionTerminalSend(t, h, recovery.Host.Settings.Contexts[0].ContextID, "promotion.request", launcher.PromotionRequest{WorkspaceID: recovery.WorkspaceID, Head: request})
	h.wait(t, mark, "refused:", "promotion.request", "finalization_pending", "next:")
	h.stop(t)
	stopRecovery()
	counts = agents.PromotionTerminalRecords(t, recovery.Host)
	if counts[ledger.TypeValidationAttemptStarted] != 1 || counts[ledger.TypePromotionAccepted] != 0 || agents.PromotionTerminalMain(t, recovery.CommonDir) != thirdTip {
		t.Fatalf("pending recovery invented acceptance or changed canonical: %v", counts)
	}
	t.Log("real check launches=1; unchanged crash child's separate colony seed")
}

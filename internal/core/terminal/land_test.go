package terminal

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Run the ordinary line reader and worker against the framed peer. The test
// answers each landing frame explicitly; a stray mutation can't slip past.
type landWindow struct {
	t       *testing.T
	in      *io.PipeWriter
	calls   chan launcher.Request
	answers chan any
	output  chan string
	done    chan struct{}
	err     error
}

func (w *landWindow) Write(p []byte) (int, error) {
	w.output <- string(p)
	return len(p), nil
}

func landRow(name, title string) launcher.SessionRow {
	return launcher.SessionRow{AgentID: uuid.NewV7(), AgentName: name, SessionID: uuid.NewV7(), ContextID: uuid.NewV7(), Title: title}
}

func startLandWindow(t *testing.T, format Format, windows ...[]launcher.SessionRow) *landWindow {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	input, writer := io.Pipe()
	w := &landWindow{t: t, in: writer, calls: make(chan launcher.Request), answers: make(chan any), output: make(chan string, 128), done: make(chan struct{})}
	var connections []Connection
	for _, rows := range windows {
		peer := inspectionPeer(t, func(req launcher.Request) any {
			switch req.Operation {
			case "session.events":
				return nil // park until detach
			case "session.snapshot":
				part := launcher.SnapshotPart{ThroughSeq: 19}
				for _, row := range rows {
					if row.AgentID == req.Binding.AgentID {
						service := &launcher.ServiceView{AgentID: row.AgentID, State: "available", ThroughSequence: 19,
							Active: []launcher.ServiceCauseView{}, Pending: []launcher.ServiceCauseView{}, Unsupported: []launcher.ServiceCauseView{}}
						part.Contexts = append(part.Contexts, launcher.SnapshotContext{
							AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID, Title: row.Title,
							View:        launcher.ContextView{ContextID: row.ContextID, Revision: 2, ThroughSeq: 19, Turns: []launcher.TurnView{}, Service: service},
							Validations: []launcher.ValidationView{},
						})
					}
				}
				return part
			}
			select {
			case w.calls <- req:
			case <-ctx.Done():
				return nil
			}
			select {
			case result := <-w.answers:
				return result
			case <-ctx.Done():
				return nil
			}
		})
		c := Connection{HostID: peer.Welcome.HostID, ConnectionID: peer.Welcome.ConnectionID, Inspector: peer, Done: peer.Done(), Err: peer.Err,
			Tools:      peer,
			HostStatus: &launcher.HostStatusResult{State: "ready", Startup: &launcher.StartupSummary{}}}
		for remaining := rows; len(remaining) != 0; {
			row := remaining[0]
			a := Agent{AgentID: row.AgentID, Name: row.AgentName, SessionID: row.SessionID}
			for _, next := range remaining {
				if next.AgentID != row.AgentID {
					break
				}
				a.Contexts = append(a.Contexts, Context{ContextID: next.ContextID, Title: next.Title})
			}
			a.Session = peer.Open(remaining[:len(a.Contexts)])
			c.Agents = append(c.Agents, a)
			remaining = remaining[len(a.Contexts):]
		}
		connections = append(connections, c)
	}
	cfg := Config{Format: format, Connection: connections[0], Input: input, Output: w, Reconnect: func(context.Context) (Connection, error) {
		if len(connections) == 1 {
			return Connection{}, ErrConfig
		}
		connections = connections[1:]
		return connections[0], nil
	}}
	go func() {
		w.err = Run(ctx, cfg)
		input.Close()
		close(w.done)
	}()
	t.Cleanup(func() { cancel(); writer.Close(); <-w.done })
	for range windows[0] {
		w.status(uuid.UUID{})
	}
	return w
}

func (w *landWindow) send(line string) {
	w.t.Helper()
	if _, err := io.WriteString(w.in, line+"\n"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *landWindow) call(op string) launcher.Request {
	w.t.Helper()
	select {
	case req := <-w.calls:
		if req.Operation != op {
			w.t.Fatalf("expected %s, got %s %+v", op, req.Operation, req.Arguments)
		}
		return req
	case <-w.done:
		w.t.Fatalf("window closed before %s: %v", op, w.err)
		return launcher.Request{}
	}
}

func (w *landWindow) status(id uuid.UUID, views ...launcher.PromotionView) {
	w.t.Helper()
	req := w.call("promotion.status")
	if req.Arguments.(launcher.PromotionStatus).RequestID != id {
		w.t.Fatalf("wrong landing read: %+v, want %s", req.Arguments, id)
	}
	w.answers <- launcher.PromotionStatusResult{Views: append([]launcher.PromotionView{}, views...)}
}

func (w *landWindow) until(part string) string {
	w.t.Helper()
	var out strings.Builder
	for {
		select {
		case s := <-w.output:
			out.WriteString(s)
			if strings.Contains(s, part) {
				return out.String()
			}
		case req := <-w.calls:
			w.t.Fatalf("unexpected %s before %q: %s", req.Operation, part, &out)
		case <-w.done:
			w.t.Fatalf("window closed before %q: %v; %s", part, w.err, &out)
		}
	}
}

func (w *landWindow) finish() string {
	w.t.Helper()
	w.send("/quit")
	select {
	case req := <-w.calls:
		w.t.Fatal("unexpected request", req.Operation)
	case <-w.done:
		if w.err != nil {
			w.t.Fatal(w.err)
		}
	}
	var out strings.Builder
	for len(w.output) > 0 {
		out.WriteString(<-w.output)
	}
	return out.String()
}

func preparedLand() launcher.PromotionPrepareResult {
	return launcher.PromotionPrepareResult{ContextRevision: 7, ScratchState: "one", Target: &launcher.PromotionTarget{WorkspaceID: uuid.NewV7()}}
}

func landView(id uuid.UUID, state string) launcher.PromotionView {
	v := launcher.PromotionView{RequestID: id, State: state, Phase: "terminal", Visibility: "released", ThroughSequence: 35, Checks: []launcher.ValidationCheckView{}}
	if state == "pending" {
		v.Phase = "validating"
	}
	return v
}

func admissionFor(req launcher.Request) launcher.MutationResult {
	receipt, effect := int64(31), int64(29)
	return launcher.MutationResult{State: "resolved", Outcome: "accepted", BindingSequence: 22, RequestID: req.CommandID, NativeReceiptSequence: &receipt, NativeEffectSequence: &effect}
}

func TestLandRequestsOneLanding(t *testing.T) {
	t.Parallel()
	builder, scout := landRow("Builder", "Work"), landRow("Scout", "General work")
	w := startLandWindow(t, Plain, []launcher.SessionRow{builder, scout})
	land := func(line string, row launcher.SessionRow, p launcher.PromotionPrepareResult) {
		t.Helper()
		w.send(line)
		read := w.call("promotion.prepare")
		if read.Binding.ContextID != row.ContextID || read.Arguments.(launcher.PromotionPrepare).Attempt != nil {
			t.Fatal("prepared the wrong target", read)
		}
		w.send(line)
		w.until("already asking")
		w.send("/context Scout/General work")
		w.until("talking to Scout")
		w.answers <- p
		req := w.call("promotion.request")
		want := launcher.PromotionRequest{WorkspaceID: p.Target.WorkspaceID, Head: p.Target.Head, RestartFrom: p.Target.RestartFrom, RequireIdle: true}
		if req.Binding.ContextID != row.ContextID || req.Arguments != want || req.Expected == nil || *req.Expected != (launcher.Expected{Kind: "context", ID: row.ContextID, Revision: p.ContextRevision}) {
			t.Fatalf("wrong landing: %+v %+v", req, req.Expected)
		}
		w.answers <- admissionFor(req)
		w.status(req.CommandID, landView(req.CommandID, "accepted"))
		got := w.until("LANDED:")
		before, after, _ := strings.Cut(got, "To cancel: /land cancel "+row.AgentName+"/"+row.Title)
		if !strings.Contains(before, row.AgentName+", "+row.Title+":") || !strings.Contains(after, row.AgentName+", "+row.Title+": LANDED:") {
			t.Fatal("missing or misattributed request/result", got)
		}
		for _, id := range []uuid.UUID{row.AgentID, row.ContextID, req.CommandID, want.WorkspaceID, want.Head, want.RestartFrom} {
			if strings.Contains(got, id.String()) {
				t.Fatal("plain landing exposed an ID", got)
			}
		}
	}
	p := preparedLand()
	p.Target.Head = uuid.NewV7()
	land("/land", builder, p)
	w.send("/context Builder/Work")
	p = preparedLand()
	p.Target.RestartFrom = uuid.NewV7()
	land("/land Scout/General work", scout, p)
	w.finish()
}

func TestLandRefusesWithoutSending(t *testing.T) {
	t.Parallel()
	row, other := landRow("cancel", "Work"), landRow("Scout", "Work")
	duplicate := other
	duplicate.ContextID = uuid.NewV7()
	w := startLandWindow(t, Plain, []launcher.SessionRow{row, other, duplicate})
	w.send("/land Missing/Work\n/land Scout/Work\n/land @1\n/land cancel/Work")
	if req := w.call("promotion.prepare"); req.Binding.ContextID != row.ContextID {
		t.Fatal("cancel/Work wasn't taken as a name", req)
	}
	w.answers <- launcher.PromotionPrepareResult{ScratchState: "none"}
	got := w.until("no working copy")
	if strings.Count(got, "/context @") != 5 || !strings.Contains(got, "Work (2)") || !strings.Contains(got, "/land cancel [") {
		t.Fatal("missing choices or grammar", got)
	}
	for _, tc := range []struct {
		p    launcher.PromotionPrepareResult
		part string
	}{
		{launcher.PromotionPrepareResult{ScratchState: "several"}, "/timeline @"},
		{launcher.PromotionPrepareResult{ScratchState: "one", Target: preparedLand().Target, Working: true}, "still working"},
		{launcher.PromotionPrepareResult{ScratchState: "one", Target: preparedLand().Target, LandingRunning: true}, "running the required checks"},
	} {
		w.send("/land")
		w.call("promotion.prepare")
		w.answers <- tc.p
		if tc.p.LandingRunning {
			w.status(uuid.UUID{}, landView(uuid.NewV7(), "pending"))
		}
		w.until(tc.part)
	}
	w.send("/land")
	w.call("promotion.prepare")
	w.answers <- preparedLand()
	w.call("promotion.request")
	w.answers <- launcher.Response{Code: launcher.InvalidCommand, Refusal: &launcher.RefusalDetail{Class: "invalid", Reason: "land_changed"}}
	if got := w.finish(); !strings.Contains(got, "changed") || !strings.Contains(got, "/land cancel/Work") || strings.Contains(got, "LANDED:") {
		t.Fatal("changed head didn't require a fresh decision", got)
	}
}

func (w *landWindow) request() launcher.Request {
	w.t.Helper()
	w.send("/land")
	w.call("promotion.prepare")
	w.answers <- preparedLand()
	return w.call("promotion.request")
}

func (w *landWindow) lookup(req launcher.Request, outcome string) {
	w.t.Helper()
	read := w.call("promotion.prepare")
	a := read.Arguments.(launcher.PromotionPrepare).Attempt
	if a == nil || a.RequestID != req.CommandID || a.ConnectionID != req.ConnectionID || read.Binding.ContextID != req.Binding.ContextID {
		w.t.Fatal("expected only an original-connection lookup", read, a)
	}
	p := preparedLand()
	p.AttemptState = &outcome
	w.answers <- p
}

func TestLandUnknownOutcome(t *testing.T) {
	t.Parallel()
	rows := []launcher.SessionRow{landRow("Scout", "Work")}
	w := startLandWindow(t, Plain, rows, rows, rows)
	req := w.request()
	w.answers <- nil // lose the transport, not a refusal
	w.until("unknown whether this landing request was accepted")
	w.send("/reconnect")
	w.lookup(req, "admitted")
	w.status(req.CommandID, landView(req.CommandID, "accepted"))
	w.status(uuid.UUID{})
	if got := w.until("LANDED:"); !strings.Contains(got, "earlier landing request was accepted") {
		t.Fatal("missing original admission", got)
	}
	req = w.request()
	w.answers <- launcher.Response{Code: launcher.Unavailable, Refusal: &launcher.RefusalDetail{Class: "unavailable", Reason: "integration_unavailable"}}
	if got := w.until("whether this landing request was accepted"); strings.Contains(got, "was refused") {
		t.Fatal("uncertain append was reported as refused", got)
	}
	w.send("/land")
	w.lookup(req, "deciding")
	w.until("/reconnect, then /land Scout/Work")
	w.send("/land cancel Scout/Work")
	if read := w.call("promotion.prepare"); read.Arguments.(launcher.PromotionPrepare).Attempt == nil {
		t.Fatal("cancellation ignored the unanswered request", read)
	}
	w.answers <- launcher.Response{Code: launcher.Unavailable}
	if got := w.until("/reconnect, then /land Scout/Work"); !strings.Contains(got, "Restart the host") {
		t.Fatal("reconnecting alone cannot settle an uncertain append", got)
	}
	w.send("/reconnect")
	w.lookup(req, "not_admitted")
	w.status(uuid.UUID{})
	if got := w.finish(); !strings.Contains(got, "wasn't accepted") || !strings.Contains(got, "/land Scout/Work") {
		t.Fatal("missing verified non-admission", got)
	}

	// Drop the prepared command before the worker takes it. There must
	// be no lookup or replay when a new connection becomes available.
	r, out, _, _ := plainWindow()
	r.ctx = t.Context()
	r.install(r.connection.Connection)
	r.line("/land")
	j := r.pending[0]
	r.pending, r.inflight = nil, 1
	r.result(j, session.CommandResult{Data: session.PromotionPrepareResult{ScratchState: "one", Target: &session.PromotionTarget{WorkspaceID: uuid.NewV7()}}}, nil)
	r.lost(io.ErrUnexpectedEOF)
	if !strings.Contains(out.String(), "not sent") || strings.Contains(out.String(), "whether this landing") {
		t.Fatal("unsent request treated as sent", out)
	}
	r.install(r.connection.Connection)
	defer r.leave()
	r.resumeLandings()
	r.line("/land")
	if len(r.pending) != 1 || r.pending[0].command.Arguments != (session.PromotionPrepare{}) {
		t.Fatal("dropped request blocked a fresh preparation", r.pending)
	}
}

func TestLandCancel(t *testing.T) {
	t.Parallel()
	row := landRow("Scout", "Work")
	w := startLandWindow(t, Plain, []launcher.SessionRow{row, landRow("Builder", "Work")})
	a, b := uuid.NewV7(), uuid.NewV7()
	answer := func(id uuid.UUID, outcome, state string) {
		t.Helper()
		req := w.call("promotion.cancel")
		if req.Arguments.(launcher.PromotionCancel).RequestID != id || req.Binding.ContextID != row.ContextID {
			t.Fatal("cancel was retargeted", req)
		}
		w.answers <- launcher.PromotionResult{RequestID: id, Outcome: outcome, View: landView(id, state)}
	}
	w.send("/land cancel @1\n/land cancel")
	w.status(uuid.UUID{}, landView(uuid.NewV7(), "cancelled"))
	if got := w.until("nothing was cancelled"); !strings.Contains(got, "no landing to cancel") {
		t.Fatal("non-landing message accepted", got)
	}
	w.send("/land cancel")
	id := uuid.NewV7()
	w.status(uuid.UUID{}, landView(id, "pending"), landView(uuid.NewV7(), "accepted"))
	answer(id, "accepted", "cancelled")
	w.until("NOT LANDED: cancelled")
	w.send("/land cancel Scout/Work")
	w.status(uuid.UUID{}, landView(a, "pending"), landView(b, "pending"))
	var choices []string
	for len(choices) < 2 {
		text := w.until("/land cancel @")
		for line := range strings.Lines(text) {
			if _, n, ok := strings.Cut(line, "/land cancel @"); ok {
				choices = append(choices, "/land cancel @"+strings.TrimSpace(n))
			}
		}
	}
	w.send("/context Builder/Work\n" + choices[1])
	answer(b, "accepted", "cancelled")
	w.until("NOT LANDED: cancelled")
	w.send(choices[0])
	answer(a, "too_late", "accepted")
	if got := w.finish(); !strings.Contains(got, "Too late") || !strings.Contains(got, "Scout, Work: LANDED:") {
		t.Fatal("lost accepted result of late cancellation", got)
	}
}

func TestLandingTrackingRepairs(t *testing.T) {
	t.Parallel()
	r, out, _, _ := plainWindow()
	ids := r.selected
	a := r.agents[ids.agent]
	answer := func(views []session.PromotionView, err error) {
		t.Helper()
		if len(r.pending) == 0 {
			t.Fatal("tracking stopped without a landing result", out)
		}
		j := r.pending[0]
		r.pending = r.pending[1:]
		r.inflight++
		r.result(j, session.CommandResult{Data: views}, err)
	}
	old := session.PromotionView{RequestID: uuid.NewV7(), State: "accepted", ValidationID: uuid.NewV7(), Visibility: "released"}
	r.attachPromotions(a)
	r.observeValidation(message{ids: ids}, session.ValidationView{ValidationID: uuid.NewV7(), State: "finished", Visibility: "sealed"}, false)
	answer([]session.PromotionView{old}, nil)
	if strings.Contains(out.String(), "LANDED:") || !strings.Contains(out.String(), "withheld") {
		t.Fatal("unrelated check replayed an opening success", out)
	}
	fresh := old
	fresh.RequestID, fresh.ValidationID = uuid.NewV7(), uuid.NewV7()
	r.observeValidation(message{ids: ids}, session.ValidationView{ValidationID: fresh.ValidationID, State: "finished", Visibility: "sealed"}, false)
	answer([]session.PromotionView{fresh}, nil)
	if strings.Count(out.String(), "LANDED:") != 1 {
		t.Fatal("new success was suppressed", out)
	}
	live := session.PromotionView{RequestID: uuid.NewV7(), State: "pending", Visibility: "sealed"}
	r.attachPromotions(a)
	answer([]session.PromotionView{live}, nil)
	r.wakePromotions(a)
	answer([]session.PromotionView{fresh}, nil)
	r.connection.Stopping = func() bool { return true }
	out.Reset()
	answer(nil, &launcherclient.Refusal{Code: launcher.NotReady})
	if strings.Contains(out.String(), "/reconnect") || !strings.Contains(out.String(), "stopping") {
		t.Fatal("bad stopping advice", out)
	}
	r.connection.Stopping = nil
	r.attachPromotions(a)
	answer([]session.PromotionView{fresh}, nil)
	live.State = "cancelled"
	answer([]session.PromotionView{live}, nil)
	if !strings.Contains(out.String(), "NOT LANDED: cancelled") {
		t.Fatal("lost dropped landing after attach", out)
	}
	r.connection.ctx = t.Context()
	r.connection.Inspector = inspectionPeer(t, func(req launcher.Request) any {
		if q := req.Arguments.(launcher.InspectCause); q.ID != live.RequestID {
			t.Error("wrong landing", q)
		}
		return launcher.InspectionPage{Mode: "ordinary", QueryID: uuid.NewV7(), ThroughSequence: 44, Rows: []launcher.TimelineRow{{Kind: "cause", Purpose: "validation", Sequence: 40, RequestID: live.RequestID, ValidationID: uuid.NewV7(), Cause: &launcher.InspectionCause{Code: "definition_unavailable", Class: "refused", Evidence: "recorded"}}}}
	})
	out.Reset()
	inspectLine(t, r, fmt.Sprintf("/cause @%d", r.messages.last))
	if !strings.Contains(out.String(), "definition") || !strings.Contains(out.String(), "activate") {
		t.Fatal("lost missing definition repair", out)
	}
}

func TestLandLogFormat(t *testing.T) {
	t.Parallel()
	rows := []launcher.SessionRow{landRow("Builder", "Work")}
	w := startLandWindow(t, Log, rows, rows)
	req := w.request()
	w.answers <- nil
	w.until("unknown whether this landing request was accepted")
	w.send("/reconnect")
	w.lookup(req, "admitted")
	v := landView(req.CommandID, "pending")
	w.status(req.CommandID, v)
	w.status(uuid.UUID{}, v)
	w.send("/land cancel")
	w.status(uuid.UUID{}, v)
	cancel := w.call("promotion.cancel")
	if cancel.Arguments.(launcher.PromotionCancel).RequestID != req.CommandID {
		t.Fatal("wrong log cancellation", cancel)
	}
	w.answers <- launcher.PromotionResult{Outcome: "accepted", RequestID: req.CommandID, View: landView(req.CommandID, "cancelled")}
	got := w.finish()
	if !strings.Contains(got, "request="+req.CommandID.String()+" admission=admitted") || !strings.Contains(got, "promotion.cancel cancelled request="+req.CommandID.String()) {
		t.Fatal("missing technical lookup or cancel", got)
	}
}

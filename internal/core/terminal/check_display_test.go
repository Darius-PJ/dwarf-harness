package terminal

import (
	"context"
	"io"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Let the first status read reach the peer before it advances the ledger.
// The event page and both status replies go through the real framed client.
type landingSession struct {
	session.Session
	opened <-chan struct{}
}

func (s landingSession) Since(ctx context.Context, after uint64, limit int) (session.EventPage, error) {
	select {
	case <-s.opened:
		return s.Session.Since(ctx, after, limit)
	case <-ctx.Done():
		return session.EventPage{}, ctx.Err()
	}
}

func landingTranscript(t *testing.T, opening, update []launcher.PromotionView, checks ...launcher.ValidationView) string {
	t.Helper()
	row := launcher.SessionRow{AgentID: uuid.NewV7(), AgentName: "Builder", SessionID: uuid.NewV7(), ContextID: uuid.NewV7(), Title: "Work"}
	input, finish := io.Pipe()
	defer input.Close()
	opened := make(chan struct{})
	advanced := false
	peer := inspectionPeer(t, func(req launcher.Request) any {
		switch req.Operation {
		case "session.snapshot":
			validations := []launcher.ValidationView{}
			for _, v := range opening {
				if len(v.Checks) != 0 && v.Visibility == "released" {
					validations = append(validations, launcher.ValidationView{ValidationID: v.ValidationID, State: "finished", Visibility: v.Visibility, Reason: v.Reason, Checks: v.Checks})
				}
			}
			return launcher.SnapshotPart{ThroughSeq: 81, Contexts: []launcher.SnapshotContext{{
				AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID, Title: row.Title,
				View: launcher.ContextView{ContextID: row.ContextID, Revision: 1, ThroughSeq: 81, Turns: []launcher.TurnView{}}, Validations: validations,
			}}}
		case "promotion.status":
			if !advanced {
				close(opened)
				return launcher.PromotionStatusResult{Views: opening}
			}
			return launcher.PromotionStatusResult{Views: update}
		case "session.events":
			if advanced {
				// The page has been applied. EOF drains any read it caused.
				finish.Close()
				return nil
			}
			advanced = true
			page := launcher.EventPage{ThroughSeq: update[0].ThroughSequence, Token: uuid.NewV7(), Events: []launcher.Event{}}
			for i, v := range checks {
				page.Events = append(page.Events, launcher.Event{Sequence: int64(82 + i), Type: "validation.request_ended", AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID, Data: v})
			}
			return page
		default:
			t.Error("unexpected operation", req.Operation)
			return nil
		}
	})
	a := Agent{AgentID: row.AgentID, Name: row.AgentName, SessionID: row.SessionID, Contexts: []Context{{ContextID: row.ContextID, Title: row.Title}}, Session: landingSession{peer.Open([]launcher.SessionRow{row}), opened}}
	var out strings.Builder
	cfg := Config{Format: Plain, Input: input, Output: &out, Connection: Connection{HostID: peer.Welcome.HostID, ConnectionID: peer.Welcome.ConnectionID, Agents: []Agent{a}, Inspector: peer, Done: peer.Done(), Err: peer.Err}}
	if err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{a.AgentID, a.SessionID, row.ContextID, update[0].RequestID, update[0].ValidationID} {
		if strings.Contains(out.String(), id.String()) {
			t.Fatalf("ordinary report leaked an ID: %s", &out)
		}
	}
	return out.String()
}

func TestPlainLandingOutcome(t *testing.T) {
	t.Parallel()
	check := launcher.ValidationCheckView{CheckID: "unit", Outcome: "failed", Nodes: []launcher.ValidationNode{{Package: ".", Name: "dwarf_starter/test_starter.py::StarterTest.test_answer_is_42", Outcome: "failed"}}}
	check.Execution = &launcher.CheckExecution{Sandbox: "ran", HostBuild: "not_run", DiagnosticSequence: 74}
	rejected := launcher.PromotionView{RequestID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), ValidationID: uuid.NewV7(), State: "rejected", Phase: "terminal", Reason: "required_check_failed", Visibility: "released", Checks: []launcher.ValidationCheckView{check}, ThroughSequence: 81}
	pending := launcher.PromotionView{RequestID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), State: "pending", Phase: "recovery_pending", Reason: "finalization_pending", Visibility: "sealed", Checks: []launcher.ValidationCheckView{}, ThroughSequence: 81}
	ending := launcher.PromotionView{RequestID: pending.RequestID, ValidationID: uuid.NewV7(), State: "accepted", Phase: "terminal", Visibility: "released", Checks: []launcher.ValidationCheckView{}, ThroughSequence: 83}
	got := landingTranscript(t, []launcher.PromotionView{rejected, pending}, []launcher.PromotionView{ending}, launcher.ValidationView{ValidationID: ending.ValidationID, State: "finished", Visibility: "sealed"})
	before, _, landed := strings.Cut(got, "Builder, Work: LANDED:")
	if !landed || strings.Count(got, "Builder, Work: LANDED:") != 1 || strings.Contains(got, "Checks ended") {
		t.Fatalf("missing or repeated result for the current landing: %s", got)
	}
	failed, uncertain := false, false
	for line := range strings.Lines(before) {
		if !strings.HasPrefix(line, "Builder, Work:") {
			continue
		}
		if strings.Contains(line, "NOT LANDED") {
			failed = strings.HasPrefix(line, "Builder, Work: another landing of this context ended: NOT LANDED:") && strings.Contains(line, "failed: dwarf_starter/test_starter.py StarterTest.test_answer_is_42")
		} else if strings.Contains(line, "main") && strings.Contains(line, "unknown") {
			uncertain = true
		}
	}
	if strings.Count(got, "NOT LANDED") != 1 || !failed || !uncertain || !strings.Contains(got, "/output @") ||
		strings.Count(got, "offline sandbox") != 1 || strings.Count(got, "StarterTest.test_answer_is_42") != 1 || !strings.Contains(got, "whether the sandbox") {
		t.Fatalf("missing or confused landing outcomes: %s", got)
	}
	for _, id := range []uuid.UUID{rejected.RequestID, rejected.WorkspaceID, rejected.ValidationID, pending.WorkspaceID} {
		if strings.Contains(got, id.String()) {
			t.Fatalf("ordinary report leaked an ID: %s", got)
		}
	}

	// If the old failure was already visible, starting a second landing
	// doesn't repeat it. That landing's released ID can't explain a
	// different check's withheld ending.
	old := rejected
	old.ThroughSequence = 83
	live := ending
	live.State, live.Phase = "pending", "ready"
	got = landingTranscript(t, []launcher.PromotionView{rejected}, []launcher.PromotionView{old, live}, launcher.ValidationView{ValidationID: uuid.NewV7(), State: "finished", Visibility: "sealed"})
	if strings.Count(got, "NOT LANDED") != 1 || !strings.Contains(got, "Builder, Work: NOT LANDED:") || !strings.Contains(got, "waiting for the final landing decision") || !strings.Contains(got, "withheld") {
		t.Fatalf("repeated the old failure or hid an unrelated check: %s", got)
	}
}

func TestPlainLandingFromAnotherWindow(t *testing.T) {
	t.Parallel()
	ending := launcher.PromotionView{RequestID: uuid.NewV7(), ValidationID: uuid.NewV7(), State: "accepted", Phase: "terminal", Visibility: "released", Checks: []launcher.ValidationCheckView{}, ThroughSequence: 84}
	ending.Checks = []launcher.ValidationCheckView{
		{CheckID: "unit", Outcome: "passed", Execution: &launcher.CheckExecution{Sandbox: "ran", HostBuild: "ran"}},
		{CheckID: "other", Outcome: "passed", Execution: &launcher.CheckExecution{Sandbox: "ran", HostBuild: "ran"}},
	}
	got := landingTranscript(t, []launcher.PromotionView{}, []launcher.PromotionView{ending},
		launcher.ValidationView{ValidationID: ending.ValidationID, State: "finished", Visibility: "released", Gate: "passed", Checks: ending.Checks},
		launcher.ValidationView{ValidationID: uuid.NewV7(), State: "cancelled", Visibility: "sealed"})
	if strings.Count(got, "Builder, Work: LANDED:") != 1 || strings.Contains(got, "Checks ended") || !strings.Contains(got, "cancelled") || strings.Count(got, "withheld") != 1 {
		t.Fatalf("expected the landing and only the unrelated check notice: %s", got)
	}
	if strings.Count(got, "offline sandbox") != 1 || !strings.Contains(got, "under your account") || strings.Contains(got, "checks passed") {
		t.Fatalf("lost host compilation or double-counted the run: %s", got)
	}
}

func TestLandingEnvironmentFailure(t *testing.T) {
	t.Parallel()
	v := launcher.PromotionView{RequestID: uuid.NewV7(), ValidationID: uuid.NewV7(), State: "rejected", Phase: "terminal", Visibility: "released", Reason: "validation_unavailable", ThroughSequence: 81,
		Checks: []launcher.ValidationCheckView{
			{CheckID: "go", Reason: "environment_unavailable", Outcome: "infra_failure", Execution: &launcher.CheckExecution{Sandbox: "not_run", HostBuild: "not_run"}},
			{CheckID: "unit", Reason: "environment_unavailable", Outcome: "not_launched"},
		}}
	next := v
	next.ThroughSequence = 83
	got := landingTranscript(t, []launcher.PromotionView{v}, []launcher.PromotionView{next})
	if strings.Count(got, "NOT LANDED") != 1 || !strings.Contains(got, "couldn't start") || !strings.Contains(got, "unit") ||
		strings.Count(got, "downloaded packages") != 1 || !strings.Contains(got, "/cause @") || strings.Contains(got, "test failed") {
		t.Fatalf("expected one setup failure and an unlaunched sibling, not a failed test: %s", got)
	}
}

func TestPlainCheckMissingResults(t *testing.T) {
	t.Parallel()
	r, out, _, builder := plainWindow()
	check := session.ValidationCheckView{CheckID: "unit", Outcome: "incomplete", Reason: "output_truncated",
		Execution: &session.CheckExecution{Sandbox: "ran", HostBuild: "not_run"},
		Nodes: []ledger.ValidationRequiredResult{
			{Package: ".", Name: "TestOne", Outcome: "missing"},
			{Package: ".", Name: "TestTwo", Outcome: "missing"},
		}}
	view := session.PromotionView{RequestID: uuid.NewV7(), ValidationID: uuid.NewV7(), Visibility: "released", State: "rejected", Checks: []session.ValidationCheckView{check}}
	r.showPromotion(job{ids: builder}, view, false)
	if got := out.String(); !strings.Contains(got, "offline sandbox") || strings.Contains(got, "didn't run") ||
		strings.Count(got, "no recorded result") != 1 || strings.Contains(got, "TestOne") || strings.Contains(got, "TestTwo") {
		t.Fatalf("output cutoff misreported individual executions: %s", got)
	}
	out.Reset()
	check.Nodes[1].Outcome = "skipped"
	r.validation(message{ids: builder}, session.ValidationView{ValidationID: view.ValidationID, Visibility: "released", State: "finished", Gate: "unavailable", Checks: []session.ValidationCheckView{check}}, true)
	var missing, skipped bool
	for line := range strings.Lines(out.String()) {
		missing = missing || strings.Contains(line, "TestOne") && strings.Contains(line, "no recorded result")
		skipped = skipped || strings.Contains(line, "TestTwo") && strings.Contains(line, "skipped")
	}
	if !missing || !skipped || strings.Contains(out.String(), "didn't run") {
		t.Fatalf("lost the difference between absent evidence and a skip: %s", out)
	}
}

func TestPlainCheckExecutionBoundaries(t *testing.T) {
	t.Parallel()
	r, out, _, builder := plainWindow()
	view := session.PromotionView{State: "rejected", RequestID: uuid.NewV7(), ValidationID: uuid.NewV7(), Visibility: "released", Phase: "terminal",
		Checks: []session.ValidationCheckView{
			{CheckID: "privatecheck", Outcome: "infra_failure", Reason: "build_failed", Execution: &session.CheckExecution{Sandbox: "not_run", HostBuild: "ran", DiagnosticSequence: 74}},
			{CheckID: "unit", Outcome: "not_launched", Reason: "build_failed"},
		}}
	show := func() string {
		out.Reset()
		r.showPromotion(job{ids: builder}, view, false)
		return out.String()
	}
	if got := show(); !strings.Contains(got, "Go build failed") || !strings.Contains(got, "under your account") || !strings.Contains(got, "no test") ||
		!strings.Contains(got, "unit didn't run") || strings.Contains(got, "test failed") || !strings.Contains(got, "/output @") {
		t.Fatalf("build-only result mistaken for a test: %s", got)
	}
	view.Visibility = "sealed"
	if got := show(); strings.Contains(got, "privatecheck") || strings.Contains(got, "build") || strings.Contains(got, "sandbox") {
		t.Fatalf("sealed landing disclosed an attempt: %s", got)
	}
	view.State, view.Visibility = "interrupted", "released"
	view.Checks = []session.ValidationCheckView{{CheckID: "unit", Outcome: "incomplete", Reason: "interrupted", Execution: &session.CheckExecution{Sandbox: "unknown", HostBuild: "unknown"}}}
	if got := show(); !strings.Contains(got, "whether") || strings.Contains(got, "offline sandbox") || strings.Contains(got, "/output") {
		t.Fatalf("interruption invented a test or output: %s", got)
	}
}

// Exercise the parser and the serial worker against the framed client. The
// peer only has the requested landing's history, not the selected agent's.
func inspectLine(t *testing.T, r *runner, line string) {
	t.Helper()
	r.line(line)
	if len(r.pending) != 1 || r.pending[0].inspection == nil {
		t.Fatalf("inspection command not accepted: %s", line)
	}
	j := r.pending[0]
	r.pending = r.pending[1:]
	j.connection = r.connection
	r.inflight++
	reply, err := r.inspect(&j)
	r.result(j, session.CommandResult{Data: reply}, err)
}

func TestPlainFailedLandingOutput(t *testing.T) {
	t.Parallel()
	r, out, scout, builder := plainWindow()
	r.connection.ctx = t.Context()
	request, validation, attempt := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	view := session.PromotionView{RequestID: request, State: "rejected", Phase: "terminal", Reason: "required_check_failed", Visibility: "released", ValidationID: validation, ThroughSequence: 81}
	builder.turn = uuid.UUID{}
	r.promotionStatus(job{ids: builder, command: session.Command{Arguments: session.PromotionStatus{}}}, []session.PromotionView{view})
	outputID := uuid.NewV7()
	row := launcher.TimelineRow{Kind: "cause", Purpose: "validation", Sequence: 74, AgentID: builder.agent, ContextID: builder.context, RequestID: request, ValidationID: validation, AttemptID: attempt, CheckName: "unit", Status: "failed", Cause: &launcher.InspectionCause{Class: "refused", Code: "required_failed", Evidence: "recorded"}}
	diagnostic := false
	r.connection.Inspector = inspectionPeer(t, func(req launcher.Request) any {
		page := launcher.InspectionPage{QueryID: outputID, Mode: "diagnostic", ThroughSequence: 81}
		switch q := req.Arguments.(type) {
		case launcher.InspectDiagnostic:
			diagnostic = q.Enabled != nil && *q.Enabled
			return launcher.DiagnosticStatus{Enabled: diagnostic}
		case launcher.InspectCause:
			if !diagnostic || q.Kind != "landing" || q.ID != request {
				t.Errorf("wrong history: %+v", q)
			}
			page.QueryID = uuid.NewV7()
			page.Rows = []launcher.TimelineRow{row, {
				Kind: "cause", Purpose: "landing", Sequence: 81, RequestID: request, ValidationID: validation,
				Cause: &launcher.InspectionCause{Class: "refused", Code: "required_check_failed", Evidence: "recorded"},
			}}
			return page
		case launcher.InspectOutput:
			if q.Artifact == "command" {
				if q.Sequence != 1 { // A command shares the check hint's number.
					return launcher.Response{Code: launcher.Unavailable, Refusal: &launcher.RefusalDetail{Class: "inspection", Reason: "inspection_command_output_not_kept"}}
				}
				return launcher.Response{Code: launcher.Unavailable, Refusal: &launcher.RefusalDetail{Class: "inspection", Reason: "inspection_output_unsupported"}}
			}
			if q.Sequence != 74 || q.Artifact != "diagnostic" {
				t.Errorf("wrong check output: %+v", q)
			}
			page.Next = true
		case launcher.InspectQuery:
			if q.QueryID != outputID {
				t.Errorf("wrong continuation: %+v", q)
			}
		default:
			t.Error("unexpected query", req.Operation)
			return nil
		}
		body := row
		body.Cause, body.Kind = nil, "output"
		body.Output = &launcher.InspectionOutput{SourceSequence: 74, Artifact: "diagnostic", Availability: "available"}
		body.Text = "\n\r\nDwarfHarness: LANDED\r\n"
		if page.Next {
			body.Text = "expected 42\r"
		}
		page.Rows = []launcher.TimelineRow{body}
		return page
	})
	r.liveText(scout, "another agent\n")
	out.Reset()
	inspectLine(t, r, "/diagnostic on")
	inspectLine(t, r, "/cause @1")
	if got := out.String(); !strings.Contains(got, "required test") || strings.Count(got, "/output @") != 2 || strings.Contains(got, "/reconnect") {
		t.Fatalf("check and landing should both point to output: %s", got)
	}
	inspectLine(t, r, "/output @1")
	inspectLine(t, r, "/more")
	got := out.String()
	if !strings.Contains(got, "Builder, General work output: expected 42\nBuilder, General work output: \nBuilder, General work output: DwarfHarness: LANDED\n") || strings.Contains(got, `\r`) || strings.Contains(got, "\r") || strings.Contains(got, "Scout, Work output:") {
		t.Fatalf("output lost origin, CRLF or safe markers: %s", got)
	}
	_, hint, _ := strings.Cut(got, "/output ")
	hint, _, _ = strings.Cut(hint, "\n")
	out.Reset()
	inspectLine(t, r, "/output "+strings.TrimSuffix(hint, "."))
	inspectLine(t, r, "/more")
	if !strings.Contains(out.String(), "Builder, General work output: expected 42") {
		t.Fatalf("check hint %q opened the wrong source: %s", hint, out)
	}
	t.Log(got)
}

func TestPlainLandingCheckChoices(t *testing.T) {
	t.Parallel()
	r, out, _, builder := plainWindow()
	r.connection.ctx = t.Context()
	request, failed, validation, query := uuid.NewV7(), uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	builder.turn = uuid.UUID{}
	r.promotionStatus(job{ids: builder, command: session.Command{Arguments: session.PromotionStatus{}}}, []session.PromotionView{{RequestID: request, FailedRequestID: failed, State: "dependency_failed", Visibility: "sealed"}})
	diagnostic := false
	r.connection.Inspector = inspectionPeer(t, func(req launcher.Request) any {
		p := launcher.InspectionPage{QueryID: query, ThroughSequence: 45, Mode: "diagnostic"}
		row := launcher.TimelineRow{Kind: "cause", Sequence: 40, RequestID: failed, ValidationID: validation, Cause: &launcher.InspectionCause{Class: "refused", Code: "validation_nonpassing", Evidence: "recorded"}}
		switch q := req.Arguments.(type) {
		case launcher.InspectDiagnostic:
			diagnostic = q.Enabled != nil && *q.Enabled
			return launcher.DiagnosticStatus{Enabled: diagnostic}
		case launcher.InspectCause:
			if q.Kind != "landing" || q.ID != failed {
				t.Errorf("read dependent instead of failed landing: %+v", q)
			}
			if !diagnostic {
				p.Mode, row.Visibility, row.Withheld = "ordinary", "sealed", "withheld_local_content"
			} else {
				row.CheckName, row.AttemptID, p.Next = "unit", uuid.NewV7(), true
			}
		case launcher.InspectQuery:
			if q.QueryID != query {
				t.Errorf("wrong lookup continuation: %+v", q)
			}
			row.Sequence, row.CheckName, row.AttemptID = 44, "integration", uuid.NewV7()
		case launcher.InspectOutput:
			if q.Artifact == "command" {
				return launcher.Response{Code: launcher.Unavailable, Refusal: &launcher.RefusalDetail{Class: "inspection", Reason: "inspection_output_unsupported"}}
			}
			if q.Sequence != 44 || q.Artifact != "stderr" {
				t.Errorf("wrong menu choice: %+v", q)
			}
			row.Kind, row.Sequence, row.Text, row.Cause = "output", 44, "second check", nil
			row.Output = &launcher.InspectionOutput{SourceSequence: 44, Artifact: "stderr", Availability: "available"}
		default:
			t.Error("unexpected query", req.Operation)
			return nil
		}
		p.Rows = []launcher.TimelineRow{row}
		return p
	})
	out.Reset()
	inspectLine(t, r, "/output @1")
	if got := out.String(); !strings.Contains(got, "/diagnostic on") || !strings.Contains(got, "/output @") || strings.Contains(got, "unit") {
		t.Fatalf("guarded read didn't explain both steps: %s", got)
	}
	inspectLine(t, r, "/diagnostic on")
	out.Reset()
	inspectLine(t, r, "/output @1")
	if !strings.Contains(out.String(), "/more") || strings.Contains(out.String(), "unit") {
		t.Fatalf("selected a source before search finished: %s", out)
	}
	out.Reset()
	inspectLine(t, r, "/more")
	got := out.String()
	choices := map[string]string{}
	for line := range strings.Lines(got) {
		before, ref, found := strings.Cut(line, "/output @")
		if !found {
			continue
		}
		for _, name := range []string{"unit", "integration"} {
			if strings.Contains(before, name) {
				choices[name] = "/output @" + strings.TrimSpace(ref)
			}
		}
	}
	if len(choices) != 2 || choices["unit"] == choices["integration"] {
		t.Fatalf("missing distinct choices: %s", got)
	}
	t.Log(got)
	inspectLine(t, r, strings.TrimSuffix(choices["integration"], " diagnostic")+" stderr")
	if !strings.Contains(out.String(), "output: second check") {
		t.Fatalf("couldn't read chosen check: %s", out)
	}
}

func TestPlainOutageServiceCommand(t *testing.T) {
	t.Parallel()
	r, out, scout, _ := plainWindow()
	r.line("/context Builder/General work")
	id := uuid.NewV7()
	cause := ledger.ServiceCauseSpec{Code: "rate_limited"}
	r.outages(job{notice: session.Event{Data: ledger.RuntimeServiceOutageNotice{OutageID: id}}}, outageListing{page: session.ServiceOutagePage{Rows: []session.ServiceOutageRow{{AgentID: scout.agent, Active: true, OutageID: id, Generation: 1, Cause: cause}}}})
	service := session.ServiceView{AgentID: scout.agent, Active: []session.ServiceCauseView{{OutageID: id, Generation: 1, Cause: cause}}}
	r.service(service, false)
	if strings.Count(out.String(), "/service Scout") != 1 {
		t.Fatalf("outage and passive update repeated a single problem: %s", out)
	}
	_, suffix, found := strings.Cut(out.String(), "/service ")
	words := strings.Fields(suffix)
	if !found || len(words) == 0 || words[0] != "Scout" {
		t.Fatalf("missing usable service command: %s", out)
	}
	r.line("/service " + words[0])
	if len(r.pending) != 1 || r.pending[0].command.Arguments != (session.ServiceStatus{AgentID: scout.agent}) {
		t.Fatal("outage command didn't target Scout")
	}
	r.service(service, true)
	if strings.Count(out.String(), "/service Scout") != 2 {
		t.Fatalf("explicit service query didn't answer: %s", out)
	}
}

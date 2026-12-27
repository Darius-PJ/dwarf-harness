package terminal

import (
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestPlainLandingOutcome(t *testing.T) {
	t.Parallel()
	row := launcher.SessionRow{AgentID: uuid.NewV7(), AgentName: "Builder", SessionID: uuid.NewV7(), ContextID: uuid.NewV7(), Title: "Work"}
	check := launcher.ValidationCheckView{CheckID: "unit", Outcome: "failed", Nodes: []launcher.ValidationNode{{Package: "test_starter.py", Name: "StarterTest.test_answer_is_42", Outcome: "failed"}}}
	rejected := launcher.PromotionView{RequestID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), ValidationID: uuid.NewV7(), State: "rejected", Phase: "terminal", Reason: "required_check_failed", Visibility: "released", Checks: []launcher.ValidationCheckView{check}, ThroughSequence: 81}
	pending := launcher.PromotionView{RequestID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), State: "pending", Phase: "recovery_pending", Reason: "finalization_pending", Visibility: "sealed", Checks: []launcher.ValidationCheckView{}, ThroughSequence: 81}
	peer := inspectionPeer(t, func(req launcher.Request) any {
		switch req.Operation {
		case "session.snapshot":
			return launcher.SnapshotPart{ThroughSeq: 81, Contexts: []launcher.SnapshotContext{{
				AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID, Title: row.Title,
				View: launcher.ContextView{ContextID: row.ContextID, Revision: 1, ThroughSeq: 81, Turns: []launcher.TurnView{}}, Validations: []launcher.ValidationView{},
			}}}
		case "promotion.status":
			return launcher.PromotionStatusResult{Views: []launcher.PromotionView{rejected, pending}}
		default:
			t.Error("unexpected operation", req.Operation)
			return nil
		}
	})
	a := Agent{AgentID: row.AgentID, Name: row.AgentName, SessionID: row.SessionID, Contexts: []Context{{ContextID: row.ContextID, Title: row.Title}}, Session: peer.Open([]launcher.SessionRow{row})}
	var out strings.Builder
	cfg := Config{Format: Plain, Input: strings.NewReader("/quit\n"), Output: &out, Connection: Connection{HostID: peer.Welcome.HostID, Agents: []Agent{a}, Inspector: peer}}
	if err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	failed, uncertain := false, false
	for line := range strings.Lines(got) {
		if !strings.HasPrefix(line, "Builder, Work:") {
			continue
		}
		if strings.Contains(line, "NOT LANDED") {
			failed = strings.Contains(line, "test_starter.py StarterTest.test_answer_is_42")
		} else if strings.Contains(line, "main") && strings.Contains(line, "unknown") {
			uncertain = true
		}
	}
	if strings.Count(got, "NOT LANDED") != 1 || !failed || !uncertain || !strings.Contains(got, "/output @") {
		t.Fatalf("missing or confused landing outcomes: %s", got)
	}
	for _, id := range []uuid.UUID{a.AgentID, a.SessionID, row.ContextID, rejected.RequestID, rejected.WorkspaceID, rejected.ValidationID, pending.RequestID} {
		if strings.Contains(got, id.String()) {
			t.Fatalf("ordinary report leaked an ID: %s", got)
		}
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
	row := launcher.TimelineRow{Kind: "cause", Sequence: 74, AgentID: builder.agent, ContextID: builder.context, RequestID: request, ValidationID: validation, AttemptID: attempt, CheckName: "unit", Status: "failed", Cause: &launcher.InspectionCause{Class: "refused", Code: "required_check_failed", Evidence: "recorded"}}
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
			page.Rows = []launcher.TimelineRow{row, {Kind: "cause", Sequence: 81, RequestID: request, ValidationID: validation, Cause: row.Cause}}
			return page
		case launcher.InspectOutput:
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
	inspectLine(t, r, "/output @1")
	inspectLine(t, r, "/more")
	got := out.String()
	if !strings.Contains(got, "Builder, General work output: expected 42\nBuilder, General work output: \nBuilder, General work output: DwarfHarness: LANDED\n") || strings.Contains(got, `\r`) || strings.Contains(got, "\r") || strings.Contains(got, "Scout, Work output:") {
		t.Fatalf("output lost origin, CRLF or safe markers: %s", got)
	}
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
	inspectLine(t, r, choices["integration"]+" stderr")
	if !strings.Contains(out.String(), "output: second check") {
		t.Fatalf("couldn't read chosen check: %s", out)
	}
}

func TestPlainOutageServiceCommand(t *testing.T) {
	t.Parallel()
	r, out, scout, _ := plainWindow()
	r.line("/context Builder/General work")
	r.outages(job{}, outageListing{page: session.ServiceOutagePage{Rows: []session.ServiceOutageRow{{AgentID: scout.agent, Active: true, Cause: ledger.ServiceCauseSpec{Code: "rate_limited"}}}}})
	_, suffix, found := strings.Cut(out.String(), "/service ")
	words := strings.Fields(suffix)
	if !found || len(words) == 0 || words[0] != "Scout" {
		t.Fatalf("missing usable service command: %s", out)
	}
	r.line("/service " + words[0])
	if len(r.pending) != 1 || r.pending[0].command.Arguments != (session.ServiceStatus{AgentID: scout.agent}) {
		t.Fatal("outage command didn't target Scout")
	}
}

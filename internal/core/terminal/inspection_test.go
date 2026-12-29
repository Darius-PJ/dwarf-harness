package terminal

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestInspectionSelectionAndRefusals(t *testing.T) {
	t.Parallel()
	agent := uuid.NewV7()
	selection, err := parseTimeline(`{"from":"2026-12-01","until":"2026-12-02T01:00:00+01:00"}`, agent)
	if err != nil || selection.AgentID != agent || selection.From == nil || selection.Until == nil || *selection.Until-*selection.From != int64(24*time.Hour) {
		t.Fatalf("selection=%+v error=%v", selection, err)
	}
	for _, raw := range []string{`{"from":"secret/path"}`, `{"from":"2026-12-01","from":"2026-12-02"}`, `{"from":"2026-12-02","until":"2026-12-01"}`, `{"diagnostic":true}`, `{"from":"2026-12-01T00:00:00"}`} {
		_, err := parseTimeline(raw, agent)
		if err == nil || strings.Contains(err.Error(), "secret/path") {
			t.Fatalf("invalid selection: %v", err)
		}
	}
	if _, err := DecodeCommand([]byte(`{"schema":1,"command_id":"` + uuid.NewV7().String() + `","context_id":"` + uuid.NewV7().String() + `","operation":"inspect.diagnostic","arguments":{"enabled":true}}`)); err == nil {
		t.Fatal("/send admitted owner inspection")
	}
	r, out, a, _ := plainWindow()
	r.connection.ctx = t.Context()
	query, tool := uuid.NewV7(), uuid.NewV7()
	row := launcher.TimelineRow{Sequence: 18, SourceSequence: 16, Kind: ledger.TypeRuntimeCommandRequested, AgentID: a.agent,
		SessionID: uuid.NewV7(), ContextID: a.context, TurnID: a.turn, ToolID: tool, Operation: "command.run", Status: "requested",
		Command: &launcher.CommandNotice{ToolID: tool, Sequence: 18, Agent: "Scout", Workspace: "Notes", Containment: "appcontainer", Command: "echo ok", LimitMS: 120000}}
	r.connection.Inspector = inspectionPeer(t, func(req launcher.Request) any {
		page := launcher.InspectionPage{Kind: "timeline", QueryID: query, Mode: "ordinary", ThroughSequence: 30, Rows: []launcher.TimelineRow{row}}
		switch q := req.Arguments.(type) {
		case launcher.InspectTimeline:
			page.View = q.View
			if q.AgentID != a.agent {
				t.Errorf("wrong history after selecting Builder: %v", q.AgentID)
			}
			if q.From != nil {
				if q.View != "details" || *q.From != *selection.From || q.Until == nil || *q.Until != *selection.Until {
					t.Errorf("lost the requested time range or view: %+v", q)
				}
				page.Next = true
			}
		case launcher.InspectQuery:
			if q.QueryID != query {
				t.Error("continued another selection")
			}
			page.View = "details"
			page.Rows = []launcher.TimelineRow{{Sequence: 3, AgentID: a.agent, Kind: ledger.TypeRuntimeWorkDispatched}}
		default:
			t.Error("unexpected inspection", req.Operation)
			return nil
		}
		return page
	})
	r.line("/details on")
	inspectLine(t, r, "/timeline")
	if got := out.String(); !strings.Contains(got, "echo ok") || strings.Contains(got, tool.String()) || strings.Contains(got, row.Kind) {
		t.Fatalf("automatic details changed the plain view: %s", got)
	}
	inspectLine(t, r, `/timeline details {"from":"2026-12-01","until":"2026-12-02T01:00:00+01:00"}`)
	r.line("/context Builder/General work")
	out.Reset()
	inspectLine(t, r, "/more")
	if !strings.Contains(out.String(), ledger.TypeRuntimeWorkDispatched) {
		t.Fatalf("lost bookkeeping on continuation: %s", out)
	}
	out.Reset()
	inspectLine(t, r, "/timeline details @1")
	if got := out.String(); !strings.Contains(got, row.Kind) || !strings.Contains(got, tool.String()) || !strings.Contains(got, "echo ok") {
		t.Fatalf("command notice displaced technical evidence: %s", got)
	}
	for _, line := range []string{`/timeline @1 details`, `/timeline {"details":true}`, `/timeline details @1 secret/path`} {
		out.Reset()
		r.line(line)
		if len(r.pending) != 0 || strings.Contains(out.String(), "secret/path") || !strings.Contains(out.String(), "/help") {
			t.Fatalf("accepted or echoed bad timeline syntax: %s", out)
		}
	}
}

func TestTimelineRestoreAmbiguityRefuses(t *testing.T) {
	t.Parallel()
	r, out, _, _ := plainWindow()
	r.timelinePage(launcher.InspectionPage{View: "plain", Counted: 7, Rows: []launcher.TimelineRow{
		{Kind: ledger.TypeRuntimeFolderChangeResult, Sequence: 92, SourceSequence: 78, Status: "applied"},
		{Kind: ledger.TypeRuntimeTurnBound, Sequence: 61},
	}})
	r.window("Another report")
	r.timelinePage(launcher.InspectionPage{View: "plain", Rows: []launcher.TimelineRow{
		{Kind: ledger.TypeRuntimeFolderChangeResult, Sequence: 5, SourceSequence: 4, Status: "applied"},
	}})
	refuse := func(line string) {
		t.Helper()
		out.Reset()
		r.line(line)
		if len(r.pending) != 0 || !strings.Contains(out.String(), "/changes") {
			t.Fatalf("%s could restore the wrong file: %s", line, out)
		}
	}
	refuse("/restore @1")                 // message 1 names change 78, not durable change 1
	refuse("/restore @2")                 // a turn isn't a change
	for _, n := range []int64{3, 4, 78} { // live message, exact match, durable number
		r.line(fmt.Sprintf("/restore @%d", n))
		if len(r.pending) != 1 || r.pending[0].command.Arguments != (launcher.FolderRestore{IntentSequence: n}) {
			t.Fatalf("durable restore %d refused or redirected: %s", n, out)
		}
		r.pending = nil
	}
	for range len(r.messages.recent) {
		r.window("Later report")
	}
	refuse("/restore @4")
}

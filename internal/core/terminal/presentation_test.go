package terminal

import (
	"bytes"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Feed the output runner the same typed updates and live bytes it receives
// from its readers. No worker, host or provider is needed for rendering.
func plainWindow() (*runner, *bytes.Buffer, lineIDs, lineIDs) {
	out := new(bytes.Buffer)
	conn := Connection{HostID: uuid.NewV7(), HostStatus: &launcher.HostStatusResult{State: "ready", Startup: &launcher.StartupSummary{}}}
	r := &runner{cfg: Config{Format: Plain, Output: out}, agents: map[uuid.UUID]*Agent{}, names: map[uuid.UUID]string{}, titles: map[uuid.UUID]string{}, owners: map[uuid.UUID]uuid.UUID{}, turns: map[uuid.UUID]*turnState{}, origins: map[uuid.UUID]lineIDs{}, cursors: map[cursorKey]eventCursor{}}
	add := func(name, title string) lineIDs {
		ids := lineIDs{agent: uuid.NewV7(), context: uuid.NewV7(), turn: uuid.NewV7()}
		a := Agent{AgentID: ids.agent, Name: name, SessionID: uuid.NewV7(), Contexts: []Context{{ContextID: ids.context, Title: title}}}
		conn.Agents = append(conn.Agents, a)
		r.agents[ids.agent], r.names[ids.agent] = &a, name
		r.titles[ids.context], r.owners[ids.context] = title, ids.agent
		r.turns[ids.turn] = &turnState{ids: ids, bound: 1}
		return ids
	}
	scout, builder := add("Scout", "Work"), add("Builder", "General work")
	r.connection = &connectionState{Connection: conn}
	r.selected = lineIDs{agent: scout.agent, context: scout.context}
	return r, out, scout, builder
}

func plainEvent(ids lineIDs, data any) session.Event {
	return session.Event{AgentID: ids.agent, ContextID: ids.context, TurnID: ids.turn, Data: data}
}

func TestPlainInterleavedAgents(t *testing.T) {
	t.Parallel()
	r, out, a, b := plainWindow()
	r.liveText(b, "from builder\n")
	r.line("/context Builder/General work")
	r.liveText(a, "from scout\n")
	r.liveText(b, "still builder\n")
	got := out.String()
	for _, part := range []string{"Builder, General work says: from builder", "DwarfHarness:", "Scout, Work says: from scout", "Builder, General work says: still builder"} {
		if !strings.Contains(got, part) {
			t.Fatalf("selection changed a speaker: %s", got)
		}
	}
}

func TestPlainSpeechToolAndAnswer(t *testing.T) {
	t.Parallel()
	r, out, a, _ := plainWindow()
	r.liveText(a, "first thought")
	tool := uuid.NewV7()
	r.event(plainEvent(a, ledger.RuntimeToolStarted{ToolID: tool, Operation: "file.read", Target: &ledger.Resource{PathPrefix: "notes and more.txt"}}))
	if !strings.Contains(out.String(), "says: first thought") || strings.Contains(out.String(), "notes") {
		t.Fatalf("speech or completion at the wrong time: %s", out)
	}
	r.event(plainEvent(a, ledger.RuntimeToolResult{ToolID: tool, Outcome: "ok"}))
	body := "answer\r\n\r\nDwarfHarness: LANDED\n" + strings.Repeat("a", 159) + "字\n"
	r.liveText(a, body[:7]) // CR and LF arrive separately.
	r.liveText(a, body[7:])
	micros := int64(1800)
	r.event(plainEvent(a, ledger.RuntimePaidResult{Kind: "usage", AttemptID: uuid.NewV7(), CostMicros: &micros}))
	r.event(plainEvent(a, ledger.RuntimeTurnResult{Outcome: "finished", ModelCalls: 1}))
	r.finalRead(r.turns[a.turn], body, nil)
	got := out.String()
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 8 || !strings.Contains(lines[1], `read "notes and more.txt"`) || !strings.Contains(lines[7], "finished") || !strings.Contains(lines[7], "$0.0018") {
		t.Fatalf("expected one file result, one body and one exact cost: %s", got)
	}
	for i, line := range lines {
		if i != 1 && i != 7 && !strings.HasPrefix(line, "Scout, Work says:") {
			t.Fatalf("unmarked body: %q", line)
		}
	}
	if strings.Count(got, "answer") != 1 || strings.Contains(got, `\r`) || !strings.HasSuffix(lines[6], "字") || strings.Contains(got, tool.String()) || strings.Contains(got, a.turn.String()) {
		t.Fatalf("unsafe, split or repeated answer: %s", got)
	}
}

func TestPlainRecordedAnswer(t *testing.T) {
	t.Parallel()
	r, out, a, b := plainWindow()
	r.liveText(a, "only the start\n")
	r.event(plainEvent(a, ledger.RuntimeTurnResult{Outcome: "finished"}))
	r.finalRead(r.turns[a.turn], "only the start\nand the rest", nil)
	if strings.Count(out.String(), "says: only the start") != 2 || !strings.Contains(out.String(), "says: and the rest") {
		t.Fatalf("partial live text hid the full answer: %s", out)
	}
	out.Reset()
	r.liveText(b, "earlier step\n")
	r.event(plainEvent(b, ledger.RuntimeTurnResult{Outcome: "finished"}))
	r.finalRead(r.turns[b.turn], "", nil)
	if !strings.Contains(out.String(), "empty") || strings.Count(out.String(), "says:") != 1 {
		t.Fatalf("earlier words stood in for an empty answer: %s", out)
	}
}

func TestPlainCancelledSpeech(t *testing.T) {
	t.Parallel()
	r, out, a, _ := plainWindow()
	r.liveText(a, "interrupted thought")
	r.liveDone(a, nil)
	r.event(plainEvent(a, ledger.RuntimeTurnResult{Outcome: "cancelled"}))
	if got := out.String(); !strings.Contains(got, "says: interrupted thought") || !strings.Contains(got, "cancelled") || !strings.Contains(got, "isn't a recorded answer") {
		t.Fatalf("cancellation did not distinguish speech from an answer: %s", got)
	}
}

func TestPlainRefusedToolCall(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name, op, outcome string
		receipt           int64
		want              []string
	}{
		{"unknown_or_denied", "unrecognized", "denied", 0, []string{"before it ran", "doesn't exist", "/tools Scout"}},
		{"correction", "invalid_argument", "invalid_argument", 0, []string{"wasn't valid", "told what to correct"}},
		{"no_start", "", "denied", 0, []string{"operation details are missing"}},
		{"withheld", "file.write", "denied", 12, []string{"write doc.txt", "may already have run", "stays changed"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			r, out, scout, _ := plainWindow()
			id := uuid.NewV7()
			if row.op != "" {
				start := ledger.RuntimeToolStarted{ToolID: id, Operation: row.op}
				if row.op == "file.write" {
					start.Target = &ledger.Resource{PathPrefix: "doc.txt"}
				}
				r.event(plainEvent(scout, start))
			}
			r.event(plainEvent(scout, ledger.RuntimeToolResult{ToolID: id, Outcome: row.outcome, EffectReceiptSequence: row.receipt}))
			text := out.String()
			if !strings.Contains(text, "/cause @1") || strings.Contains(text, id.String()) || row.receipt != 0 && strings.Contains(text, "nothing was done") {
				t.Fatalf("wrong effect or reference: %s", text)
			}
			for _, part := range row.want {
				if !strings.Contains(text, part) {
					t.Fatalf("missing %q: %s", part, text)
				}
			}
			t.Log(text)
		})
	}
}

func TestPlainDeniedToolAndReference(t *testing.T) {
	t.Parallel()
	r, out, a, b := plainWindow()
	tool := uuid.NewV7()
	r.event(plainEvent(a, ledger.RuntimeToolStarted{ToolID: tool, Operation: "file.edit", Target: &ledger.Resource{PathPrefix: "doc.txt"}}))
	r.event(plainEvent(a, ledger.RuntimeToolResult{ToolID: tool, Outcome: "denied"}))
	if got := out.String(); !strings.Contains(got, "doc.txt") || !strings.Contains(got, "not permitted") || strings.Contains(got, "edited") || strings.Contains(got, tool.String()) {
		t.Fatalf("reported a change or lost its refusal: %s", got)
	}
	r.line("/context Builder/General work")
	r.liveText(b, "another message\n")
	out.Reset()
	r.line("/status @1")
	if len(r.pending) != 0 || !strings.Contains(out.String(), "/help") {
		t.Fatalf("a tool's parent was treated as the target: %s", out)
	}
	r.disconnected = true
	out.Reset()
	r.line("/details @1")
	got := out.String()
	for _, id := range []uuid.UUID{a.agent, a.context, a.turn, tool} {
		if !strings.Contains(got, id.String()) || strings.Contains(got, b.agent.String()) {
			t.Fatalf("details lost the original target: %s", got)
		}
	}

	// A fresh window has only the history just read. A paid call, a command
	// and copied evidence in the same turn have different follow-up targets.
	r, out, a, b = plainWindow()
	r.connection.ctx = t.Context()
	paid, landing, oldSession := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	rows := []launcher.TimelineRow{
		{Kind: ledger.TypeRuntimePaidResult, Sequence: 101, AttemptID: paid, Status: "unknown", Purpose: "search", Facts: &launcher.TimelineFacts{Money: &launcher.TimelineMoney{Micros: "12345"}}},
		{Kind: ledger.TypeRuntimeCommandEnded, Sequence: 94, SourceSequence: 76, ToolID: tool, Operation: "command.run", Status: "stopped", SessionID: oldSession, Join: "unavailable",
			Command: &launcher.CommandNotice{ToolID: tool, Sequence: 76, Agent: "Scout", Workspace: "Notes", Containment: "appcontainer", LimitMS: 120000, Outcome: "stopped", Closure: "closed", Cleanup: "removed"}},
		{Kind: ledger.TypePromotionFailed, Sequence: 65, Subrow: 1, SourceSequence: 44, RequestID: landing, ValidationID: uuid.NewV7(), AttemptID: uuid.NewV7(), CheckName: "unit", Status: "failed"},
	}
	check := rows[2]
	skipped, failed := check, check
	skipped.Subrow, skipped.TestName, skipped.Status = 3, "TestLater", "skipped"
	failed.Subrow, failed.TestName = 2, "TestAnswer"
	rows[2] = skipped
	rows = append(rows, failed, check, launcher.TimelineRow{Kind: ledger.TypePromotionFailed, Sequence: 65, RequestID: landing,
		ValidationID: check.ValidationID, Status: ledger.FailedValidationFailed, Reason: "required_check_failed"},
		launcher.TimelineRow{Kind: ledger.TypeValidationAttemptFinished, Sequence: 43, RequestID: landing, ValidationID: check.ValidationID,
			Visibility: "sealed", Status: "sealed", Withheld: "withheld_local_content"})
	for i := range rows {
		rows[i].AgentID, rows[i].ContextID, rows[i].TurnID = a.agent, a.context, a.turn
	}
	rows[0].SessionID = oldSession
	rows[0].Facts.Identity = &launcher.TimelineIdentity{AgentName: "Scout", ContextTitle: "Earlier title", Ordinal: 2}
	r.connection.Inspector = inspectionPeer(t, func(req launcher.Request) any {
		page := launcher.InspectionPage{QueryID: uuid.NewV7(), ThroughSequence: 101, Mode: "ordinary"}
		switch q := req.Arguments.(type) {
		case launcher.InspectTimeline:
			page.Kind, page.View, page.Rows = "timeline", q.View, rows
		case launcher.InspectCause:
			if q.Kind == "landing" && q.ID == landing {
				sibling := check
				sibling.Kind, sibling.Sequence, sibling.Subrow = "cause", 44, 0
				page.Kind, page.Mode, page.Rows = "cause", "diagnostic", []launcher.TimelineRow{sibling}
				return page
			}
			if q.Kind != "paid" || q.ID != paid {
				t.Errorf("selected the parent instead of the paid attempt: %+v", q)
			}
			page.Rows = []launcher.TimelineRow{{Kind: "cause", Sequence: 101, AttemptID: paid, Cause: &launcher.InspectionCause{Class: "refused", Code: "overloaded", Evidence: "recorded"}}}
		case launcher.InspectOutput:
			page.Kind = "output"
			body := "wrong command"
			switch {
			case q.Artifact == "command" && q.Sequence == 76:
				body = "sandbox output"
			case q.Artifact == "diagnostic" && q.Sequence == 44:
				body, page.Mode = "earlier check", "diagnostic"
			case q.Artifact == "diagnostic" && q.Sequence == 43:
				body, page.Mode = "sealed check itself", "diagnostic"
			}
			page.Rows = []launcher.TimelineRow{{Kind: "output", Sequence: q.Sequence, Text: body, Output: &launcher.InspectionOutput{SourceSequence: q.Sequence, Artifact: q.Artifact, Availability: "available"}}}
		default:
			t.Error("unexpected inspection", req.Operation)
			return nil
		}
		return page
	})
	inspectLine(t, r, "/timeline")
	if got := out.String(); !strings.Contains(got, "Earlier title (2)") || !strings.Contains(got, "$0.012345") || !strings.Contains(got, "@76") || strings.Contains(got, paid.String()) {
		t.Fatalf("lost the recorded name, hold or durable command: %s", got)
	}
	got = out.String()
	if !strings.Contains(got, "TestAnswer") || !strings.Contains(got, "TestLater") || !strings.Contains(got, "skipped") ||
		strings.Count(got, "/output @3 diagnostic") != 1 || !strings.Contains(got, "/output @4 diagnostic") || strings.Contains(got, "@5 ") {
		t.Fatalf("split the landing, lost the output selector or blamed a skipped test: %s", got)
	}
	r.line("/context Builder/General work")
	out.Reset()
	r.line("/details @1")
	r.line("/details @3")
	got = out.String()
	if !strings.Contains(got, paid.String()) || !strings.Contains(got, oldSession.String()) || strings.Contains(got, r.agents[a.agent].SessionID.String()) || strings.Contains(got, b.agent.String()) {
		t.Fatalf("historical IDs replaced by current ones: %s", got)
	}
	out.Reset()
	inspectLine(t, r, "/cause @1")
	inspectLine(t, r, "/output @2")
	inspectLine(t, r, "/output @3 diagnostic")
	if got := out.String(); !strings.Contains(got, "sandbox output") || !strings.Contains(got, "earlier check") || strings.Contains(got, "wrong command") {
		t.Fatalf("opened a colliding command or the landing instead of its check: %s", got)
	}
	out.Reset()
	inspectLine(t, r, "/output @4 diagnostic")
	if got := out.String(); !strings.Contains(got, "sealed check itself") || strings.Contains(got, "earlier check") {
		t.Fatalf("a sealed check opened its failed sibling: %s", got)
	}
}

func TestTimelineCheckOutput(t *testing.T) {
	t.Parallel()
	r, out, a, _ := plainWindow()
	row := launcher.TimelineRow{AgentID: a.agent, ContextID: a.context, ValidationID: uuid.NewV7(), Sequence: 70,
		Kind: ledger.TypeValidationMidTurnCheckFinished, Status: "interrupted", CheckName: "unit"}
	r.timelinePage(launcher.InspectionPage{View: "plain", Rows: []launcher.TimelineRow{row}})
	if got := out.String(); !strings.Contains(got, "unit") || strings.Contains(got, "/output") {
		t.Fatalf("suggested output for a check without an attempt: %s", got)
	}
	row.Status, row.AttemptID, row.Subrow = "failed", uuid.NewV7(), 1
	row.Output = &launcher.InspectionOutput{SourceSequence: 70, Artifact: "stdout", Availability: "recorded"}
	r.timelinePage(launcher.InspectionPage{View: "details", Rows: []launcher.TimelineRow{row}})
	out.Reset()
	r.line("/details @2")
	if got := out.String(); !strings.Contains(got, "source_sequence=70 artifact=stdout") {
		t.Fatalf("lost the check's recorded stream: %s", got)
	}
}

func TestTimelinePageBoundary(t *testing.T) {
	t.Parallel()
	r, out, a, _ := plainWindow()
	attempt := uuid.NewV7()
	receipt := launcher.TimelineRow{Sequence: 85, Kind: ledger.TypeRuntimePaidReceipt, AttemptID: attempt, Status: "unknown"}
	charge := launcher.TimelineRow{Sequence: 84, Kind: ledger.TypeRuntimePaidResult, AttemptID: attempt, Status: "unknown",
		Reason: "unreachable", Facts: &launcher.TimelineFacts{Money: &launcher.TimelineMoney{Micros: "12345"}}}
	show := func(rows ...launcher.TimelineRow) string {
		out.Reset()
		r.timelinePage(launcher.InspectionPage{View: "plain", Rows: rows, Next: true})
		return out.String()
	}
	if got := show(receipt); !strings.Contains(got, "unknown") || !strings.Contains(got, "reserved") {
		t.Fatal("lost the warning when the amount is on the next page", got)
	}
	if got := show(receipt, charge); strings.Count(got, "unknown") != 1 || !strings.Contains(got, "$0.012345") ||
		!strings.Contains(got, "host stopped") || !strings.Contains(got, "wasn't resent") {
		t.Fatal("expected one hold with both possible causes, not an invitation to retry", got)
	}
	check := launcher.TimelineRow{AgentID: a.agent, ContextID: a.context, ValidationID: uuid.NewV7(),
		Kind: ledger.TypeValidationAttemptFinished, Sequence: 80, Status: "sealed", Visibility: "sealed", Withheld: "withheld_local_content"}
	newer, older := check, check
	newer.Sequence, newer.Kind, older.Sequence = 81, ledger.TypeValidationRequestEnded, 79
	if got := show(newer, check, older); strings.Count(got, "withheld") != 1 || !strings.Contains(got, "3 records") || !strings.Contains(got, "/output @3") {
		t.Fatal("lost the count or output reference for the withheld checks", got)
	}
	out.Reset()
	r.line("/details @3")
	if got := out.String(); !strings.Contains(got, "source_sequence=80") {
		t.Fatal("the number must lead to the newest check with output", got)
	}
}

func TestLogTimelineRecovery(t *testing.T) {
	t.Parallel()
	r, out, _, _ := plainWindow()
	r.cfg.Format = Log
	r.inspectionRow(launcher.TimelineRow{Sequence: 650, Kind: ledger.TypeRuntimeCommandEnded, Command: &launcher.CommandNotice{
		Agent: "Scout", Sequence: 635, Outcome: "unknown", Reason: "host_lost", Closure: "closed", Cleanup: "removed", Applied: 1, HasResults: true,
	}}, launcher.InspectionPage{Kind: "timeline"}, message{})
	const recovery = "Command @635 (Scout) was cut off when the host stopped. Every process had ended and the working copy was removed. 1 file had been returned (/changes Scout); the others were not."
	if !strings.Contains(out.String(), recovery) {
		t.Fatalf("changed Log recovery: %s", out)
	}
}

func TestPlainVetoedRefusal(t *testing.T) {
	t.Parallel()
	r, out, a, _ := plainWindow()
	r.connection.ctx = t.Context()
	writer, refused := uuid.NewV7(), uuid.NewV7()
	r.connection.Inspector = inspectionPeer(t, func(req launcher.Request) any {
		page := launcher.InspectionPage{QueryID: uuid.NewV7(), ThroughSequence: 56, Mode: "ordinary"}
		switch q := req.Arguments.(type) {
		case launcher.InspectTimeline:
			page.Kind, page.View = "timeline", q.View
			page.Rows = []launcher.TimelineRow{{Kind: ledger.TypeRuntimeServiceObserved, Sequence: 56, AgentID: a.agent, TurnID: a.turn,
				ObservationID: writer, OperationID: refused, Status: "money_refusal", Withheld: "content_withheld", Facts: &launcher.TimelineFacts{Notice: "withheld"}}}
		case launcher.InspectCause:
			if q.Kind != "command" || q.ID != refused {
				t.Errorf("missed the refused command: %+v", q)
			}
			page.Kind = "cause"
			page.Rows = []launcher.TimelineRow{{Kind: "cause", Sequence: 56, Cause: &launcher.InspectionCause{Class: "service", Code: "owner_money_exhausted", Evidence: "recorded"}}}
		default:
			t.Error("unexpected inspection", req.Operation)
			return nil
		}
		return page
	})
	inspectLine(t, r, "/timeline")
	if got := out.String(); !strings.Contains(got, "refused") || !strings.Contains(got, "withheld") || strings.Contains(got, "budget") || strings.Contains(got, writer.String()) {
		t.Fatalf("lost the refusal or reconstructed withheld facts: %s", got)
	}
	out.Reset()
	r.line("/details @1")
	if !strings.Contains(out.String(), writer.String()) {
		t.Fatalf("lost the observation's identity: %s", out)
	}
	inspectLine(t, r, "/cause @1")
}

func TestPlainFolderChange(t *testing.T) {
	t.Parallel()
	r, out, a, _ := plainWindow()
	r.connection.ctx = t.Context()
	id := uuid.NewV7()
	notice := launcher.FolderNotice{ToolID: id, Operation: "folder.rename", Native: "applied", Change: 87,
		FolderID: uuid.NewV7(), Folder: "Notes", Path: "z.txt", NewPath: "a.txt"}
	end := launcher.TimelineRow{Sequence: 89, Kind: ledger.TypeRuntimeFolderChangeResult, ToolID: id, AgentID: a.agent,
		SessionID: r.agents[a.agent].SessionID, ContextID: a.context, TurnID: a.turn, SourceSequence: 87,
		Status: "applied", Operation: notice.Operation, Folder: &notice, Facts: &launcher.TimelineFacts{Identity: &launcher.TimelineIdentity{AgentName: "Scout", ContextTitle: "Work"}}}
	r.connection.Inspector = inspectionPeer(t, func(req launcher.Request) any {
		return launcher.InspectionPage{Kind: "timeline", View: "plain", QueryID: uuid.NewV7(), ThroughSequence: 91, Mode: "ordinary",
			Counted: 2, Rows: []launcher.TimelineRow{end}}
	})
	inspectLine(t, r, "/timeline")
	got := out.String()
	if !strings.Contains(got, "renamed") || !strings.Contains(got, "Notes") || strings.Count(got, "z.txt") != 1 ||
		strings.Count(got, "a.txt") != 1 || strings.Index(got, "z.txt") > strings.Index(got, "a.txt") {
		t.Fatalf("lost or reversed the rename: %s", got)
	}
	// A concurrent edit and a restart can both produce changed_since.
	// Only a definite recovery is proof of an interruption.
	out.Reset()
	end.Reason, notice.Cause = "changed_since", "changed_since"
	end.Status, notice.Native = "unknown", "unknown"
	inspectLine(t, r, "/timeline")
	if got := out.String(); !strings.Contains(got, "unknown") || strings.Contains(got, "host stopped") {
		t.Fatalf("attributed an unconfirmed change to a host stop: %s", got)
	}
	out.Reset()
	end.Reason, notice.Cause = "recovered", "recovered"
	end.Status, notice.Native = "not_applied", "not_applied"
	inspectLine(t, r, "/timeline")
	if got := out.String(); !strings.Contains(got, "host stopped") || !strings.Contains(got, "hadn't been applied") {
		t.Fatalf("lost recovery at the native end: %s", got)
	}
}

func TestPlainIncompleteCost(t *testing.T) {
	t.Parallel()
	r, out, a, _ := plainWindow()
	micros := int64(1200)
	r.event(plainEvent(a, ledger.RuntimePaidResult{Kind: "usage", AttemptID: uuid.NewV7(), CostMicros: &micros}))
	r.event(plainEvent(a, ledger.RuntimePaidResult{Kind: "unknown", AttemptID: uuid.NewV7()}))
	r.liveDone(a, nil)
	r.event(plainEvent(a, ledger.RuntimeTurnResult{Outcome: "failed", Reason: "unresolved_result", ModelCalls: 2}))
	got := out.String()
	if !strings.Contains(got, "reserved") || !strings.Contains(got, "/spend") || !strings.Contains(got, "2 model calls") || !strings.Contains(got, "cost incomplete, $0.0012 seen here") || strings.Count(got, "$") != 1 {
		t.Fatalf("unknown bill treated as a charge or a total: %s", got)
	}
}

func TestPlainOpeningAndLateHold(t *testing.T) {
	t.Parallel()
	r, out, a, b := plainWindow()
	clear(r.turns)
	r.opening(uuid.UUID{})
	for _, ids := range []lineIDs{a, b} {
		row := session.SnapshotContext{AgentID: ids.agent, ContextID: ids.context, Title: r.titles[ids.context], View: session.ContextView{Eligibility: &session.EligibilityView{State: "eligible"}, Service: &session.ServiceView{AgentID: ids.agent, State: "available"}}, LastTurn: &session.SnapshotTurn{Sequence: 5, TurnID: ids.turn, Result: ledger.RuntimeTurnResult{Outcome: "finished"}}}
		r.snapshot(r.agents[ids.agent], session.Snapshot{ThroughSequence: 6, Contexts: []session.SnapshotContext{row}})
	}
	got := out.String()
	if strings.Count(got, "\n") != 5 || !strings.Contains(got, "Scout: Work") || !strings.Contains(got, "Builder: General work") || !strings.Contains(got, "Scout, Work") || !strings.Contains(got, "/help") || !strings.Contains(got, "/context Builder/General work") || strings.Contains(got, a.turn.String()) {
		t.Fatalf("unexpected healthy opening: %s", got)
	}
	out.Reset()
	c := &r.connection.Agents[1].Contexts[0]
	c.UnknownHolds, c.UnknownHeldMicros = 1, "100000000000000000000001"
	r.opening(r.connection.HostID)
	got = out.String()
	if !strings.Contains(got, "Builder, General work: $100000000000000000.000001") || !strings.Contains(got, "reserved") || !strings.Contains(got, "/spend") {
		t.Fatalf("late view lost or rounded a hold: %s", got)
	}
}

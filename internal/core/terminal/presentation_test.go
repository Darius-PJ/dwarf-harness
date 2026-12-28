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

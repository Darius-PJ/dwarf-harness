package terminal

import (
	"bytes"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Model and tool text reach the owner's terminal; a control sequence there
// could rewrite earlier lines, retitle the window or hide a label.
func TestTerminalRender(t *testing.T) {
	t.Parallel()
	ids := lineIDs{agent: uuid.MustParse(testAgent), context: uuid.MustParse(testWork), turn: uuid.MustParse("019a3f00-0000-7000-8000-0000000b0002")}
	label := ids.label()
	if label != "[0000a001/0000c002/000b0002]" || (lineIDs{agent: ids.agent}).label() != "[0000a001/--------/--------]" {
		t.Fatal("labels lost the identities' random tails:", label)
	}
	text := "plain é漢字🙂\x1b[2J\x1b]0;title\x07\rover\u009b31m\u202edesrever\x7f\tend\xff\nsecond line\n\nfourth"
	got := render(label, "final (durable):", text)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("each text line was not labelled once: %q", got)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, label+" final (durable):") {
			t.Fatalf("unlabelled line %q", line)
		}
		for _, r := range line {
			if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 || r == 0x202e {
				t.Fatalf("control or format character reached the terminal in %q", line)
			}
		}
	}
	want := label + " final (durable): plain é漢字🙂\\u001b[2J\\u001b]0;title\\u0007\\rover\\u009b31m\\u202edesrever\\u007f\\tend\\xff"
	if lines[0] != want || lines[1] != label+" final (durable): second line" || lines[2] != label+" final (durable):" || lines[3] != label+" final (durable): fourth" {
		t.Fatalf("printable text changed or escapes are ambiguous: %q", got)
	}
}

func TestValidationVisibilityLines(t *testing.T) {
	t.Parallel()
	ids := lineIDs{agent: uuid.NewV7(), context: uuid.NewV7()}
	v := session.ValidationView{ValidationID: uuid.NewV7(), State: "ended", Visibility: "sealed", Gate: "failed", Reason: "check_failed", Checks: []session.ValidationCheckView{{CheckID: "private-check", Outcome: "failed"}}, Incident: &session.ValidationIncidentView{IncidentID: uuid.NewV7(), Version: 2, FailureGrade: "reproducible"}}
	sealed := renderValidationView(ids, v)
	fields := strings.Fields(sealed)
	if len(fields) != 5 || fields[0] != ids.label() || fields[1] != "validation" || fields[2] != "id="+v.ValidationID.String() || fields[3] != "state=ended" || fields[4] != "visibility=sealed" {
		t.Fatalf("sealed validation disclosed more than identity and lifecycle: %q", sealed)
	}
	v.Visibility = "released"
	released := renderValidationView(ids, v)
	for _, field := range []string{"incident_id=" + v.Incident.IncidentID.String(), "incident_version=2", "failure_grade=reproducible"} {
		if !strings.Contains(released, field) {
			t.Fatalf("released validation omitted %s: %q", field, released)
		}
	}
}

func TestValidationCauseLines(t *testing.T) {
	t.Parallel()
	ids := lineIDs{agent: uuid.NewV7(), context: uuid.NewV7()}
	view := session.ValidationView{
		ValidationID: uuid.NewV7(), State: "ended", Visibility: "released", Gate: "unavailable",
		Checks: []session.ValidationCheckView{{CheckID: "python-tests", Outcome: "infra_failure", Reason: "unittest_load_error"}},
	}
	released := renderValidationView(ids, view)
	lines := strings.Split(strings.TrimSuffix(released, "\n"), "\n")
	if len(lines) != 3 || !strings.Contains(lines[1], "check name=python-tests") ||
		!strings.Contains(lines[1], "reason=unittest_load_error") ||
		!strings.HasPrefix(lines[2], ids.label()+" next ") {
		t.Fatalf("released check omitted its cause or adjacent next line: %q", released)
	}
	view.Visibility = "sealed"
	sealed := renderValidationView(ids, view)
	fields := strings.Fields(sealed)
	if len(fields) != 5 || fields[0] != ids.label() || fields[1] != "validation" ||
		fields[2] != "id="+view.ValidationID.String() || fields[3] != "state=ended" || fields[4] != "visibility=sealed" {
		t.Fatalf("sealed validation disclosed more than identity and lifecycle: %q", sealed)
	}
}

func TestFinalOnceAfterStatus(t *testing.T) {
	t.Parallel()
	ids := lineIDs{agent: uuid.NewV7(), context: uuid.NewV7(), turn: uuid.NewV7()}
	ending := ledger.RuntimeTurnResult{Outcome: "cancelled", Reason: "cancelled"}
	var output bytes.Buffer
	r := runner{
		cfg:      Config{Output: &output},
		turns:    map[uuid.UUID]*turnState{ids.turn: {ids: ids, liveDone: true}},
		origins:  map[uuid.UUID]lineIDs{},
		inflight: 1,
	}
	// A current status can settle the turn before the event cursor catches up.
	r.result(job{ids: ids, command: session.Command{Operation: "turn.status"}},
		session.CommandResult{Data: session.TurnView{TurnID: ids.turn, State: "cancelled", Result: &ending}}, nil)
	r.event(session.Event{AgentID: ids.agent, ContextID: ids.context, TurnID: ids.turn, Type: "turn.finished", Data: ending})
	got := output.String()
	if count := strings.Count(got, ids.label()+" final (durable)"); count != 1 {
		t.Fatalf("final lines = %d, want one after status then ending event:\n%s", count, got)
	}
	if !strings.Contains(got, ids.label()+" event turn.finished") {
		t.Fatalf("settled turn lost its ending event:\n%s", got)
	}
}

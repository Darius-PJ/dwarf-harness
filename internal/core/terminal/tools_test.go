package terminal

import (
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

func TestToolsCommandLostReply(t *testing.T) {
	t.Parallel()
	rows := []launcher.SessionRow{landRow("Scout", "Work")}
	w := startLandWindow(t, Plain, rows, rows, rows)
	for _, outcome := range []string{"applied", "not_applied"} {
		w.send("/tools give Scout tasks")
		req := w.call("tools.change")
		w.answers <- nil // close the original transport without a reply
		lost := w.until("unknown whether Scout's rights changed")
		if strings.Contains(lost, "Nothing changed") || !strings.Contains(lost, "/reconnect") {
			t.Fatal("missing uncertainty or recovery advice", lost)
		}
		t.Log(lost)
		w.send("/reconnect")
		// The framed window rejects every other RPC, including a resend.
		read := w.call("tools.list").Arguments.(launcher.ToolsList)
		lookup := read.Attempt
		if read.Agent != "Scout" || lookup == nil || lookup.CommandID != req.CommandID || lookup.ConnectionID != req.ConnectionID {
			t.Fatal("lookup did not identify the original attempt", lookup, req)
		}
		w.answers <- launcher.ToolsListResult{Agents: []launcher.ToolsAgent{}, ThroughSeq: 21, AttemptState: outcome}
		w.status(uuid.UUID{})
		text := w.until("earlier /tools command")
		if outcome == "applied" && !strings.Contains(text, "was applied") || outcome == "not_applied" && !strings.Contains(text, "wasn't applied") {
			t.Fatal("wrong result for the unanswered change", outcome, text)
		}
		t.Log(text)
	}
	w.finish()
}

package agents_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
)

func TestServicesOwnerCommands(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	fixture, model := agents.NewServicesTerminalFixture(t)
	h, agent, wire, reopened, stop := ownerWindow(t, ctx, fixture)
	defer stop()
	at := h.wait(t, 0, "You're talking to")
	command := func(line string, want ...string) string {
		t.Helper()
		h.send(t, line)
		at = h.wait(t, at+1, want...)
		return h.line(at)
	}
	const connect = "/services connect Inbox https://example.org/inbox "
	const target = `"DwarfHarness/fastmail-calendar-2026"`
	command(connect+"ghp_example", "Never paste")
	command(connect+"abc123abc123abc123abc123", "Never paste")
	if wire.count("services.change") != 0 || strings.Contains(h.text(), "ghp_example") {
		t.Fatal("credential-shaped target reached the host or was echoed")
	}
	command("/services connect Relay https://example.org/relay "+target, "unknown whether", "/reconnect")
	command("/reconnect", "earlier /services", "applied")
	if wire.count("services.change") != 1 || (<-reopened).count("services.change") != 0 {
		t.Fatal("lost connection reply caused a second submission")
	}
	command("/services", "Relay is connected")
	command(connect+target, "Inbox is connected", "No agent")
	give := "/tools give " + agent + " "
	read := give + "read service Inbox"
	preview := func(line string) string {
		t.Helper()
		before := h.text()
		command(line, "/tools confirm", "/tools cancel")
		return strings.TrimPrefix(h.text(), before)
	}
	proposal := preview(read)
	if !strings.Contains(proposal, `reading "A"`) || !strings.Contains(proposal, `reading "B"`) || strings.Contains(proposal, `"Send"`) {
		t.Fatal("the bulk preview didn't show exactly the reading selection", proposal)
	}
	command("/tools "+agent, "no tool rights")
	command("/tools confirm", "Nothing is waiting", "nothing was given")
	preview(read)
	other, _, _, _ := openOwnerWindow(t, ctx, fixture, false)
	other.wait(t, 0, "You're talking to")
	other.send(t, `/services look inbox "A"`)
	other.wait(t, 0, "untrusted |", "changed", "spoof")
	command("/tools confirm", "changed after the preview")
	command("/tools", "no tool rights")
	preview(read)
	command("/tools confirm", "Given reading", `"A"`, `"B"`)
	command("/tools confirm", "Nothing is waiting", "nothing was given")
	command("/tools take "+agent+" read service Inbox A", "also taken away", `"B"`)
	command("/tools "+agent, "no tool rights")
	preview(read)
	command("/tools confirm", "Given reading")
	for _, action := range []string{"Before", "After"} {
		preview(read + " " + action)
		command("/tools confirm", "Given reading", action)
	}
	preview(give + "change service Inbox Send")
	command("/tools confirm", "Given changing", `"Send"`)
	command("/tools "+agent, "changing at Inbox", "current")
	page, err := other.client.ListTools(ctx, agent, nil)
	if err != nil || len(page.Agents) != 1 || len(page.Agents[0].Rights) != 4 {
		t.Fatalf("unexpected grants after confirmations: %+v %v", page, err)
	}
	model <- page.Agents[0].Rights
	other.stop(t)
	before := h.text()
	command("exercise the connected actions", "outcome of Inbox", "unknown")
	live := strings.TrimPrefix(h.text(), before)
	check := func(text string) {
		t.Helper()
		for _, outcome := range []string{`completion of reading action "A"`, `error for reading action "B"`, `"Before" was not sent`, `"After", but it was withheld`, `changing action "Send" is unknown`, `claimed target: "Inbox test"`} {
			if !strings.Contains(text, outcome) {
				t.Fatal("missing or misleading service outcome", outcome, text)
			}
		}
		for line := range strings.SplitSeq(text, "\n") {
			if strings.Contains(line, "owner-only answer") || strings.Contains(line, "arguments_sha256=") ||
				strings.HasPrefix(line, agent+", ") && !strings.Contains(line, "[timeline]") && strings.Contains(line, page.Agents[0].AgentID.String()) {
				t.Fatal("plain outcome disclosed private body or technical identifiers", line)
			}
		}
	}
	check(live)
	h.stop(t)

	h, _, _, _ = openOwnerWindow(t, ctx, fixture, false)
	at = h.wait(t, 0, "You're talking to")
	before = h.text()
	last := command("/timeline", "timeline as_of=")
	for strings.Contains(last, "next: /more") {
		last = command("/more", "timeline as_of=")
	}
	history := strings.TrimPrefix(h.text(), before)
	check(history)
	ref := func(fragment string) string {
		t.Helper()
		for line := range strings.SplitSeq(history, "\n") {
			if strings.Contains(line, fragment) {
				_, suffix, _ := strings.Cut(line, "/cause @")
				var n int
				if _, err := fmt.Sscanf(suffix, "%d", &n); err == nil {
					return fmt.Sprintf("@%d", n)
				}
			}
		}
		t.Fatal("missing reference for", fragment)
		return ""
	}
	a := ref("completion of reading")
	before = h.text()
	command("/cause "+a, "cause as_of=")
	if !strings.Contains(strings.TrimPrefix(h.text(), before), `completion of reading action "A"`) {
		t.Fatal("cause did not join the recorded result")
	}
	command("/details "+a, "arguments_sha256=")
	before = h.text()
	command("/output "+a, "output as_of=")
	if !strings.Contains(strings.TrimPrefix(h.text(), before), `untrusted | "DwarfHarness: spoof\x1b"`) {
		t.Fatal("service text lost its marker or escaping")
	}
	before = h.text()
	command("/output "+ref("was withheld"), "output as_of=")
	answer := strings.TrimSpace(strings.TrimPrefix(h.text(), before))
	if !strings.Contains(answer, `untrusted | "owner-only answer"`) || !strings.Contains(strings.SplitN(answer, "\n", 2)[0], "withheld from the agent") {
		t.Fatal("the owner's answer must disclose withholding before its content", answer)
	}
	command("/output "+ref(`"Send" is unknown`), "no stored service answer")
	command("/services disconnect inbox", "Inbox is disconnected")
	command("/tools", "changing at Inbox", "disconnected")
	h.stop(t)
}

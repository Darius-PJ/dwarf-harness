package agents_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
)

func TestToolsWebCommands(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	fixture, site := agents.NewWebTerminalFixture(t)
	h, agent, wire, _, stop := ownerWindow(t, ctx, fixture)
	at := h.wait(t, 0, "You're talking to")
	command := func(line string, want ...string) string {
		t.Helper()
		h.send(t, line)
		at = h.wait(t, at+1, want...)
		return h.line(at)
	}
	check := func(want ...string) {
		t.Helper()
		v, err := h.client.ListTools(ctx, agent, nil)
		if err != nil || len(v.Agents) != 1 {
			t.Fatalf("agent rights: %+v, %v", v, err)
		}
		held := make(map[string]int)
		for _, row := range v.Agents[0].Rights {
			if row.Right == "web" {
				if row.AllPublic {
					held["all"]++
				} else {
					held[row.Site]++
				}
			}
		}
		for _, site := range want {
			if held[site] != 1 {
				t.Fatalf("expected one grant for %s, got %v", site, held)
			}
			delete(held, site)
		}
		if len(held) != 0 {
			t.Fatal("unexpected grants", held)
		}
	}
	give, take := "/tools give "+agent+" web", "/tools take "+agent+" web"
	warn := func() { command(give+" all", "/tools confirm", "/tools cancel") }
	warn()
	check()
	command("/tools cancel", "nothing was sent")
	command("/tools confirm", "Nothing is waiting")
	warn()
	command("/tools "+agent, "no tool rights")
	command("/tools confirm", "Nothing is waiting")
	warn()
	if wire.count("tools.change") != 0 {
		t.Fatal("the warning, cancellation or an intervening command sent a change")
	}
	command("/tools confirm", "Given web all", "upgraded")
	command("/tools confirm", "Nothing is waiting")
	check("all")
	if wire.count("tools.change") != 1 {
		t.Fatal("one warning allowed multiple changes")
	}
	command(give+" https://EXAMPLE.org:443/hidden?masked", give+" https://example.org")
	command(give+" invalid-masked", "isn't a site")
	command(give+" https://example.org in Work", "For web:")
	check("all")
	command(give+" https://EXAMPLE.org:443/", "Given web https://example.org")
	command(give+" "+site, "Given web "+site)
	command("/tools", "set up separately")
	if text := h.text(); !strings.Contains(text, "web   "+site) || !strings.Contains(text, "web   all public websites") {
		t.Fatal("the list didn't distinguish a site from all public websites")
	}
	check("all", site, "https://example.org")
	command(take+" https://example.org", "Taken away web", take+" all")
	if line := command(take+" "+site, "Taken away web "+site); strings.Contains(line, take+" all") {
		t.Fatal("all public websites was said to still cover a local site")
	}
	command(give+" "+site, "Given web "+site)
	command(take+" all", "Taken away web all", take)
	check(site)

	command("read the pages", "read a page of "+site)
	at = h.wait(t, at+1, site, "HTTP 404")
	at = h.wait(t, at+1, give+" https://redirect.example")
	at = h.wait(t, at+1, give+" https://unlisted.example")
	at = h.wait(t, at+1, "/cause @")
	_, selector, _ := strings.Cut(h.line(at), "/cause @")
	var cause int
	if _, err := fmt.Sscanf(selector, "%d", &cause); err != nil {
		t.Fatal(err)
	}
	command(fmt.Sprintf("/cause @%d", cause), give+" https://unlisted.example")
	before := h.text()
	page := command(fmt.Sprintf("/timeline @%d", cause), "timeline as_of=")
	for strings.Contains(page, "next: /more") {
		page = command("/more", "timeline as_of=")
	}
	history := strings.TrimPrefix(h.text(), before)
	if !strings.Contains(history, give+" https://redirect.example") || !strings.Contains(history, give+" https://unlisted.example") || !strings.Contains(history, "HTTP 404") {
		t.Fatal("history lost the redirect, unlisted site or HTTP status")
	}
	command(take, "Taken away web")
	check()
	if text := h.text(); strings.Contains(text, "masked") || strings.Contains(text, "/hidden") || strings.Contains(text, site+"/page") {
		t.Fatal("window disclosed a page address or invalid site input")
	}
	h.stop(t)
	stop()
}

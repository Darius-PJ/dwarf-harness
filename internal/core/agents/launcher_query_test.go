package agents_test

import (
	"net/http"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
)

func TestLauncherSessionList(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	arrived, release := make(chan struct{}), make(chan struct{})
	fixture := agents.NewTerminalHostFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		select {
		case <-release:
			// The request reached the provider, but no billing result returns.
			panic(http.ErrAbortHandler)
		case <-r.Context().Done():
		}
	}, 4<<20)
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	stop, _, _, _ := startTerminalHost(t, ctx, fixture)
	h := openTerminalView(t, ctx, fixture, false, false)
	h.ready(t)
	first := fixture.Settings.Contexts[0]
	h.send(t, "/context "+first.AgentID.String()+" "+first.ContextID.String())
	h.send(t, "lose the provider response")
	turn := startedTurn(t, h, 0)
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check := func(count int64, micros string) {
		t.Helper()
		list, err := h.client.Sessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range list.Rows {
			if row.ContextID == first.ContextID {
				found = true
				if row.AgentName != "Ada-a1" || row.UnknownHolds != count || row.UnknownHeldMicros != micros {
					t.Fatalf("listed %+v, want Ada-a1 with %d unknown holds worth %s micros", row, count, micros)
				}
			} else if row.UnknownHolds != 0 || row.UnknownHeldMicros != "0" {
				t.Fatalf("hold attributed to another context: %+v", row)
			}
		}
		if !found || list.Health.UnlistedUnknownHolds != 0 {
			t.Fatalf("enabled origin missing or counted as unlisted: %+v", list)
		}
	}
	check(0, "0")
	unblock()
	h.wait(t, 0, viewLabel(first.AgentID, first.ContextID, turn), "event turn.failed")
	spend, err := h.client.Spend(ctx, launcher.InspectSpend{AgentID: first.AgentID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var held string
	for _, row := range spend.Rows {
		if row.Spend.Kind == "hold" && row.Status == "unknown" {
			held = row.Spend.HeldMicros
		}
	}
	if held == "" || held == "0" {
		t.Fatalf("no unknown reservation in /spend: %+v", spend.Rows)
	}
	check(1, held)
	h.stop(t)
	stop()
}

func TestTerminalCancelAtSelection(t *testing.T) {
	t.Parallel()
	ctx := terminalTestContext(t)
	provider := &terminalProvider{calls: make(chan *terminalStream)}
	fixture := agents.NewTerminalHostFixture(t, provider.serve, 4<<20)
	stop, _, _, _ := startTerminalHost(t, ctx, fixture)
	h := openTerminalView(t, ctx, fixture, false, false)
	h.ready(t)
	first, second := fixture.Settings.Contexts[0], fixture.Settings.Contexts[1]
	h.send(t, "/context Ada-a1/"+first.DisplayTitle)
	h.send(t, "stop this turn")
	turn := startedTurn(t, h, 0)
	terminalNextStream(t, ctx, provider, h)
	h.send(t, "/cancel\n/context Ada-a1/"+second.DisplayTitle)
	h.wait(t, 0, viewLabel(second.AgentID, second.ContextID, uuid.UUID{}), "selected")
	h.wait(t, 0, viewLabel(first.AgentID, first.ContextID, turn), "event turn.cancelled")
	reads := h.transport.count("turn.status")
	h.send(t, "/cancel Ada-a1/"+first.DisplayTitle)
	h.stop(t)
	if cancels := h.transport.count("turn.cancel"); cancels != 1 || h.transport.count("turn.status") != reads {
		t.Fatalf("idle cancellation sent a request: %d cancels, %d extra status reads", cancels, h.transport.count("turn.status")-reads)
	}
	stop()
}

package host

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

type nativePageSession struct {
	session.Session
	page session.EventPage
}

func (s nativePageSession) Since(context.Context, uint64, int) (session.EventPage, error) {
	return s.page, nil
}

func TestValidationEventProjection(t *testing.T) {
	t.Parallel()
	binding := launcher.Binding{ColonyID: uuid.NewV7(), AgentID: uuid.NewV7(), SessionID: uuid.NewV7(), ContextID: uuid.NewV7()}
	c := &connection{ctx: t.Context(), id: uuid.NewV7(), output: make(chan outbound, launcher.MaxResources), waits: map[uuid.UUID]waitToken{}, resourceChanged: make(chan struct{})}
	request := launcher.Request{RPCID: 1, Operation: "session.events", Binding: &binding}
	project := func(page session.EventPage, after int64) launcher.Response {
		t.Helper()
		c.events(request, nativePageSession{page: page}, launcher.SessionEvents{AfterSeq: after, Limit: launcher.MaxPageRows})
		message := <-c.output
		raw, err := launcher.Encode(*message.response, message.operation)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := launcher.Decode(raw, message.operation)
		if err != nil {
			t.Fatal(err)
		}
		c.outputWritten(message)
		request.RPCID++
		return frame.(launcher.Response)
	}
	var digest ledger.Digest
	for i := range digest {
		digest[i] = 0xaa
	}
	object := ledger.ObjectRef{SHA256: digest, Bytes: 5}
	event := func(sequence uint64, kind string, data any) session.Event {
		return session.Event{Sequence: sequence, Type: kind, AgentID: binding.AgentID, ExecutionSessionID: binding.SessionID, ContextID: binding.ContextID, Data: data}
	}
	wake := make(chan struct{})
	page := session.EventPage{Events: []session.Event{
		event(11, "tool.output", object),
		event(12, ledger.TypeValidationRequestEnded, session.ValidationView{}),
		event(13, "tool.output", ledger.ObjectRef{SHA256: digest, Bytes: 6}),
		event(14, ledger.TypeValidationHookRefused, session.ValidationHookRefusal{}),
	}, ThroughSequence: 17, Wake: wake}
	response := project(page, 10)
	if response.Code != launcher.OK {
		t.Fatalf("mixed event page refused: %s", response.Code)
	}
	got := response.Result.(launcher.EventPage)
	want := []launcher.Event{
		{Sequence: 11, Type: "tool.output", AgentID: binding.AgentID, SessionID: binding.SessionID, ContextID: binding.ContextID, Data: launcher.ObjectRef{SHA256: launcher.Digest(strings.Repeat("a", 64)), Bytes: 5}},
		{Sequence: 13, Type: "tool.output", AgentID: binding.AgentID, SessionID: binding.SessionID, ContextID: binding.ContextID, Data: launcher.ObjectRef{SHA256: launcher.Digest(strings.Repeat("a", 64)), Bytes: 6}},
	}
	if !reflect.DeepEqual(got.Events, want) || got.ThroughSeq != 17 {
		t.Fatalf("mixed page changed ordinary events or cursor: %#v", got)
	}

	page.Events = []session.Event{
		event(21, ledger.TypeValidationRequestEnded, session.ValidationView{}),
		event(22, ledger.TypeValidationHookRefused, session.ValidationHookRefusal{}),
	}
	page.ThroughSequence = 25
	response = project(page, 20)
	if response.Code != launcher.OK {
		t.Fatalf("validation-only event page refused: %s", response.Code)
	}
	got = response.Result.(launcher.EventPage)
	if len(got.Events) != 0 || got.ThroughSeq != 25 {
		t.Fatalf("validation-only page did not advance without disclosure: %#v", got)
	}

	page.Events = []session.Event{event(31, ledger.TypeValidationAttemptFinished, session.ValidationView{})}
	page.ThroughSequence = 31
	response = project(page, 30)
	if response.Code != launcher.InvalidCommand {
		t.Fatalf("another unsupported event kind was not refused: %s", response.Code)
	}
}

package host

import (
	"context"
	"encoding/json"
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
	released := session.ValidationView{ValidationID: uuid.NewV7(), State: "failed", Visibility: "released", Gate: "failed", Checks: []session.ValidationCheckView{{CheckID: "unit", Outcome: "failed", Nodes: []ledger.ValidationRequiredResult{{Package: "example", Name: "TestBehavior", Outcome: "fail"}}}}}
	sealed := session.ValidationView{ValidationID: uuid.NewV7(), State: "failed", Visibility: "sealed"}
	hook := session.ValidationHookRefusal{HookID: "after_turn", Reason: "validation_disabled"}
	page := session.EventPage{Events: []session.Event{
		event(11, "tool.output", object),
		event(12, ledger.TypeValidationRequestEnded, released),
		event(13, "tool.output", ledger.ObjectRef{SHA256: digest, Bytes: 6}),
		event(14, ledger.TypeValidationRequestEnded, sealed),
		event(15, ledger.TypeValidationHookRefused, hook),
	}, ThroughSequence: 17, Wake: wake}
	response := project(page, 10)
	if response.Code != launcher.OK {
		t.Fatalf("mixed event page refused: %s", response.Code)
	}
	got := response.Result.(launcher.EventPage)
	want := []launcher.Event{
		{Sequence: 11, Type: "tool.output", AgentID: binding.AgentID, SessionID: binding.SessionID, ContextID: binding.ContextID, Data: launcher.ObjectRef{SHA256: launcher.Digest(strings.Repeat("a", 64)), Bytes: 5}},
		{Sequence: 12, Type: ledger.TypeValidationRequestEnded, AgentID: binding.AgentID, SessionID: binding.SessionID, ContextID: binding.ContextID, Data: launcher.ValidationView{ValidationID: released.ValidationID, State: "failed", Visibility: "released", Gate: "failed", Checks: []launcher.ValidationCheckView{{CheckID: "unit", Outcome: "failed", Nodes: []launcher.ValidationNode{{Package: "example", Name: "TestBehavior", Outcome: "fail"}}}}}},
		{Sequence: 13, Type: "tool.output", AgentID: binding.AgentID, SessionID: binding.SessionID, ContextID: binding.ContextID, Data: launcher.ObjectRef{SHA256: launcher.Digest(strings.Repeat("a", 64)), Bytes: 6}},
		{Sequence: 14, Type: ledger.TypeValidationRequestEnded, AgentID: binding.AgentID, SessionID: binding.SessionID, ContextID: binding.ContextID, Data: launcher.ValidationView{ValidationID: sealed.ValidationID, State: "failed", Visibility: "sealed"}},
		{Sequence: 15, Type: ledger.TypeValidationHookRefused, AgentID: binding.AgentID, SessionID: binding.SessionID, ContextID: binding.ContextID, Data: launcher.ValidationHookRefusal{HookID: hook.HookID, Reason: hook.Reason}},
	}
	if !reflect.DeepEqual(got.Events, want) || got.ThroughSeq != 17 {
		t.Fatalf("mixed page changed ordinary events or cursor: %#v", got)
	}

	raw, err := json.Marshal(got.Events[3].Data)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || len(members) != 3 || members["validation_id"] == nil || members["state"] == nil || members["visibility"] == nil {
		t.Fatalf("sealed view disclosed detail: %s, %v", raw, err)
	}
	for _, member := range []string{`"reason":""`, `"gate":""`, `"checks":[]`, `"not_launched":[]`} {
		var invalid launcher.ValidationView
		if err := json.Unmarshal(append(append([]byte{}, raw[:len(raw)-1]...), []byte(","+member+"}")...), &invalid); err == nil {
			t.Fatalf("codec accepted sealed member %s", member)
		}
	}
	for range launcher.MaxResources + 1 {
		response = project(page, 10)
		if response.Code != launcher.OK {
			t.Fatalf("advanced pages exhausted wait tokens: %s", response.Code)
		}
	}
	token := response.Result.(launcher.EventPage).Token
	close(wake)
	wait := launcher.Request{RPCID: request.RPCID, Operation: "session.wait", Binding: &binding}
	c.waitEvents(wait, launcher.SessionWait{Token: token})
	message := <-c.output
	if message.response.Code != launcher.OK {
		t.Fatalf("last token did not wake: %s", message.response.Code)
	}
	c.outputWritten(message)

	page.Events = []session.Event{event(31, ledger.TypeValidationAttemptFinished, session.ValidationView{})}
	page.ThroughSequence = 31
	response = project(page, 30)
	if response.Code != launcher.InvalidCommand {
		t.Fatalf("another unsupported event kind was not refused: %s", response.Code)
	}
}

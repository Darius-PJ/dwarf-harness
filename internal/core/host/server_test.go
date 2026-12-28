package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

func TestHandshakeRefusals(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "colony")
	store, err := ledgerstore.Create(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	candidate, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := candidate.Abort(); err != nil {
			t.Error(err)
		}
	})
	status := candidate.Status()
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := owner.ReadDiscovery(root, status.ColonyID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		name    string
		version int64
		colony  uuid.UUID
		code    launcher.Code
	}{
		{"incompatible", launcher.DraftVersion + 1, status.ColonyID, launcher.Incompatible},
		{"older_window", launcher.DraftVersion - 1, status.ColonyID, launcher.Incompatible},
		{"wrong_colony", launcher.DraftVersion, uuid.NewV7(), launcher.WrongColony},
	} {
		t.Run(row.name, func(t *testing.T) {
			conn, err := owner.Dial(discovery)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			raw, err := json.Marshal(launcher.Hello{Kind: "hello", Versions: []int64{row.version}, Profile: "base", ColonyID: row.colony, ConnectionID: uuid.NewV7()})
			if err != nil {
				t.Fatal(err)
			}
			if err := localipc.WriteFrame(conn, raw); err != nil {
				t.Fatal(err)
			}
			raw, err = localipc.ReadFrame(conn, true)
			if err != nil {
				t.Fatal(err)
			}
			message, err := launcher.Decode(raw, "")
			if err != nil {
				t.Fatal(err)
			}
			refusal, ok := message.(launcher.Refused)
			if !ok || refusal.Code != row.code {
				t.Fatalf("handshake = %#v, want %s", message, row.code)
			}
		})
	}
}

func TestHostDispatch(t *testing.T) {
	root, settings, binding := compositionFixture(t)
	host, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := host.Abort(); err != nil {
			t.Error(err)
		}
	})
	if failure := host.Start(context.Background(), Configuration{Load: func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return settings, false, nil
	}}); failure != nil {
		t.Fatal(failure)
	}
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	status := host.Status()
	discovery, err := owner.ReadDiscovery(root, status.ColonyID)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := owner.Dial(discovery)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	id := uuid.NewV7()
	hello, err := launcher.Encode(launcher.Hello{Kind: "hello", Versions: []int64{launcher.DraftVersion}, Profile: "base", ColonyID: status.ColonyID, ConnectionID: id}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := localipc.WriteFrame(conn, hello); err != nil {
		t.Fatal(err)
	}
	raw, err := localipc.ReadFrame(conn, true)
	if err != nil {
		t.Fatal(err)
	}
	welcome, err := launcher.Decode(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := welcome.(launcher.Welcome); !ok || w.State != "ready" {
		t.Fatalf("welcome: %#v", welcome)
	}
	before := host.composition.Store.Durable()
	next := int64(1)
	call := func(operation string, args any, scope *launcher.Binding) launcher.Response {
		t.Helper()
		request := launcher.Request{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: id, Seq: next, Kind: "request"}, RPCID: next, Operation: operation, Binding: scope, Arguments: args}
		// json.Marshal can carry an intentionally unknown operation. Production
		// requests still enter the host's strict decoder through a real pipe.
		raw, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := localipc.WriteFrame(conn, raw); err != nil {
			t.Fatal(err)
		}
		raw, err = localipc.ReadFrame(conn, true)
		if err != nil {
			t.Fatal(err)
		}
		value, err := launcher.Decode(raw, operation)
		if err != nil {
			t.Fatal(err)
		}
		response, ok := value.(launcher.Response)
		if !ok || response.RPCID != next || response.Seq != next || !response.Last {
			t.Fatalf("response: %#v", value)
		}
		next++
		return response
	}
	list := call("session.list", launcher.SessionList{Limit: 1}, nil)
	if list.Code != launcher.OK {
		t.Fatalf("list: %#v", list)
	}
	page := list.Result.(launcher.SessionListResult)
	if len(page.Rows) != 1 || page.Rows[0].AgentID != binding.AgentID || page.Rows[0].ContextID != binding.ContextID {
		t.Fatalf("enabled views: %#v", page)
	}
	row := page.Rows[0]
	scope := &launcher.Binding{ColonyID: status.ColonyID, AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID}
	contextResult := call("context.status", launcher.ContextStatus{}, scope)
	if contextResult.Code != launcher.OK {
		t.Fatalf("context: %#v", contextResult)
	}
	view := contextResult.Result.(launcher.ContextView)
	if view.ContextID != row.ContextID || view.Revision != row.ContextRevision {
		t.Fatalf("context projection: %#v", view)
	}
	unknown := call("unknown.operation", struct{}{}, nil)
	if unknown.Code != launcher.InvalidCommand || host.composition.Store.Durable() != before {
		t.Fatalf("unknown operation: %#v", unknown)
	}
	if err := localipc.WriteFrame(conn, []byte(`{\"version\":1}`)); err != nil {
		t.Fatal(err)
	}
	raw, err = localipc.ReadFrame(conn, true)
	if err != nil {
		t.Fatal(err)
	}
	value, err := launcher.Decode(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	protocol, ok := value.(launcher.HostState)
	if !ok || protocol.Code != launcher.ProtocolError {
		t.Fatalf("malformed frame: %#v", value)
	}
	if _, err := localipc.ReadFrame(conn, true); !errors.Is(err, io.EOF) {
		t.Fatalf("protocol connection did not close: %v", err)
	}
	if host.composition.Store.Durable() != before {
		t.Fatal("read or protocol refusal appended a command")
	}
}

// Done is consulted by streamOutput only after it has exhausted its allowance.
// Observing that wait avoids a scheduler-dependent number of queued deltas.
type streamWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c streamWaitContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestStreamLeavesResponseRoom(t *testing.T) {
	t.Parallel()
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	colonyID, hostID := uuid.NewV7(), uuid.NewV7()
	listener, err := owner.Listen(colonyID, hostID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	root := t.TempDir()
	if err := owner.PrepareRun(root); err != nil {
		t.Fatal(err)
	}
	if err := owner.Publish(root, colonyID, hostID, listener.Endpoint()); err != nil {
		t.Fatal(err)
	}
	discovery, err := owner.ReadDiscovery(root, colonyID)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan *localipc.Conn, 1)
	acceptError := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		accepted <- conn
		acceptError <- err
	}()
	client, err := owner.Dial(discovery)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	server := <-accepted
	if err := <-acceptError; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := make(chan struct{}, 1)
	c := &connection{
		host: &Host{status: launcher.HostStatusResult{HostID: hostID, ColonyID: colonyID, State: "ready", LifecycleRevision: 3}},
		conn: server, decoder: launcher.NewServerDecoder(), next: 1,
		ctx: streamWaitContext{Context: ctx, waiting: waiting}, cancel: cancel,
		output: make(chan outbound, launcher.MaxResources), rpcs: map[int64]struct{}{}, resourceChanged: make(chan struct{}),
	}
	handshake := make(chan bool, 1)
	go func() { handshake <- c.handshake(false) }()
	hello := launcher.Hello{Kind: "hello", Versions: []int64{launcher.DraftVersion}, Profile: "base", ColonyID: colonyID, ConnectionID: uuid.NewV7()}
	raw, err := launcher.Encode(hello, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := localipc.WriteFrame(client, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := localipc.ReadFrame(client, true); err != nil {
		t.Fatal(err)
	}
	if !<-handshake {
		t.Fatal("handshake refused")
	}
	request := func(rpc int64) {
		t.Helper()
		r := launcher.Request{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: hello.ConnectionID, Seq: rpc, Kind: "request"}, RPCID: rpc, Operation: "host.status", Arguments: launcher.HostStatus{}}
		raw, err := launcher.Encode(r, "")
		if err == nil {
			err = localipc.WriteFrame(client, raw)
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err = localipc.ReadFrame(server, false)
		if err != nil {
			t.Fatal(err)
		}
		message, err := c.decoder.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		c.resources.Lock()
		c.rpcs[rpc] = struct{}{}
		c.resources.Unlock()
		c.dispatch(message.(launcher.Request))
	}
	produced := make(chan struct{})
	const deltas = 2 * launcher.MaxResources
	turnID, subscriptionID := uuid.NewV7(), uuid.NewV7()
	go func() {
		defer close(produced)
		for i := range deltas {
			if !c.streamOutput(outbound{delta: &launcher.TextDelta{SubscriptionID: subscriptionID, TurnID: turnID, Index: int64(i + 1), Text: "live"}}) {
				return
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-produced })
	// No output reader runs until the real producer is blocked on capacity.
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal("stream did not reach backpressure:", ctx.Err())
	}
	request(1)
	if ctx.Err() != nil {
		t.Fatal("stream backpressure closed the connection when a response became due")
	}
	written := make(chan error, 1)
	go func() {
		for range deltas + 1 {
			message := <-c.output
			if err := c.write(message); err != nil {
				written <- err
				return
			}
			c.outputWritten(message)
		}
		written <- nil
	}()
	foundResponse := false
	for range deltas + 1 {
		raw, err := localipc.ReadFrame(client, true)
		if err != nil {
			t.Fatal("connection lost while draining stream and response:", err)
		}
		message, err := launcher.Decode(raw, "host.status")
		if err != nil {
			t.Fatal(err)
		}
		if response, ok := message.(launcher.Response); ok {
			if response.RPCID != 1 || response.Code != launcher.OK || foundResponse {
				t.Fatalf("response behind stream: %#v", response)
			}
			foundResponse = true
		}
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	<-produced
	if !foundResponse {
		t.Fatal("stream drained without the due response")
	}
	// Reserving response room must not remove the unread-request flood limit.
	for rpc := int64(2); rpc < 2+2*launcher.MaxResources && ctx.Err() == nil; rpc++ {
		request(rpc)
	}
	if ctx.Err() == nil {
		t.Fatal("unread responses no longer bound a flooding connection")
	}
	if _, err := localipc.ReadFrame(client, true); !errors.Is(err, io.EOF) {
		t.Fatal("flooding connection was not closed:", err)
	}
}

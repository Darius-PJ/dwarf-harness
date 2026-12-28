package host

import (
	"context"
	"errors"
	"io"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
)

type outbound struct {
	response  *launcher.Response
	operation string
	state     *launcher.HostState
	delta     *launcher.TextDelta
	end       *launcher.TextEnd
	flushed   chan struct{}
}
type connection struct {
	host            *Host
	conn            *localipc.Conn
	mu              sync.Mutex // Decoder, outgoing ordinal and all writes have one owner gate.
	decoder         *launcher.Decoder
	id              uuid.UUID
	next            int64
	principal       launcher.Principal
	welcomed        bool // guarded by host.mu
	ctx             context.Context
	cancel          context.CancelFunc
	output          chan outbound
	workers         sync.WaitGroup
	resources       sync.Mutex
	rpcs            map[int64]struct{}
	waits           map[uuid.UUID]waitToken
	streams         map[uuid.UUID]textStream
	queued          int
	resourceChanged chan struct{}
	inspection      inspectionConnection
}

func (h *Host) accept() {
	defer h.serving.Done()
	for {
		conn, err := h.listener.Accept()
		if err != nil {
			h.mu.Lock()
			closing := h.closing
			h.mu.Unlock()
			if closing {
				return
			}
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		c := &connection{host: h, conn: conn, decoder: launcher.NewServerDecoder(), next: 1, ctx: ctx, cancel: cancel, output: make(chan outbound, launcher.MaxResources)}
		c.rpcs, c.waits, c.streams = make(map[int64]struct{}), make(map[uuid.UUID]waitToken), make(map[uuid.UUID]textStream)
		c.resourceChanged = make(chan struct{})
		h.mu.Lock()
		full := len(h.connections) >= launcher.MaxViews
		if h.closing {
			h.mu.Unlock()
			cancel()
			_ = conn.Close()
			return
		}
		if !full {
			h.connections[c] = struct{}{}
			h.serving.Add(1)
		}
		h.mu.Unlock()
		if full {
			// Bound even unauthenticated overflow to one handshake at a time.
			c.handshake(true)
			cancel()
			_ = conn.Close()
			continue
		}
		go func() {
			defer h.serving.Done()
			defer func() {
				cancel()
				_ = conn.Close()
				c.resources.Lock()
				for _, stream := range c.streams {
					stream.sub.Close()
				}
				c.resources.Unlock()
				c.workers.Wait()
				c.stopInspection()
				h.mu.Lock()
				delete(h.connections, c)
				h.mu.Unlock()
			}()
			c.run()
		}()
	}
}
func (c *connection) refuse(code launcher.Code) {
	raw, err := launcher.Encode(launcher.Refused{Kind: "refused", Code: code}, "")
	if err == nil {
		_ = localipc.WriteFrame(c.conn, raw)
	}
}
func (c *connection) handshake(full bool) bool {
	if c.conn.BeforeHello() != nil {
		c.refuse(launcher.Unauthorized)
		return false
	}
	raw, err := localipc.ReadFrame(c.conn, true)
	if err != nil {
		c.refuse(launcher.ProtocolError)
		return false
	}
	message, decodeErr := c.decoder.Decode(raw)
	// The bytes have been read but no claimed value is acted on before the
	// impersonated token has been checked on Windows.
	principal, err := c.conn.Authenticate()
	if err != nil {
		c.refuse(launcher.Unauthorized)
		return false
	}
	if decodeErr != nil {
		if errors.Is(decodeErr, launcher.ErrIncompatible) {
			c.refuse(launcher.Incompatible)
		} else {
			c.refuse(launcher.ProtocolError)
		}
		return false
	}
	hello, ok := message.(launcher.Hello)
	if !ok {
		c.refuse(launcher.ProtocolError)
		return false
	}
	status := c.host.Status()
	if hello.ColonyID != status.ColonyID {
		c.refuse(launcher.WrongColony)
		return false
	}
	if full {
		c.refuse(launcher.Busy)
		return false
	}
	c.id, c.principal = hello.ConnectionID, principal
	c.host.mu.Lock()
	if c.host.closing {
		c.host.mu.Unlock()
		return false
	}
	status = c.host.status
	c.welcomed = true
	c.host.mu.Unlock()
	welcome := launcher.Welcome{Kind: "welcome", Version: launcher.DraftVersion, Profile: "base", ConnectionID: c.id, HostID: status.HostID, ColonyID: status.ColonyID, Principal: principal, State: status.State, LifecycleRevision: status.LifecycleRevision, MaxFrameBytes: launcher.MaxFrameBytes}
	raw, err = launcher.Encode(welcome, "")
	if err != nil || c.decoder.AcceptWelcome(welcome) != nil {
		return false
	}
	return localipc.WriteFrame(c.conn, raw) == nil
}
func (c *connection) run() {
	if !c.handshake(false) {
		return
	}
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		for {
			select {
			case <-c.ctx.Done():
				return
			case message := <-c.output:
				if message.flushed != nil {
					close(message.flushed)
					c.outputWritten(message)
					continue
				}
				if err := c.write(message); err != nil {
					c.cancel()
					_ = c.conn.Close()
					return
				}
				c.outputWritten(message)
			}
		}
	}()
	for {
		raw, err := localipc.ReadFrame(c.conn, false)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				c.protocolFailure()
			}
			return
		}
		c.mu.Lock()
		message, err := c.decoder.Decode(raw)
		c.mu.Unlock()
		var refusal *launcher.RequestRefusal
		if err != nil && !errors.As(err, &refusal) {
			c.protocolFailure()
			return
		}
		request, ok := message.(launcher.Request)
		if !ok {
			c.protocolFailure()
			return
		}
		c.resources.Lock()
		full := c.resourceCount() >= launcher.MaxResources-1
		if !full {
			c.rpcs[request.RPCID] = struct{}{}
		}
		c.resources.Unlock()
		if full {
			c.respond(request, launcher.Busy, nil)
			continue
		}
		if refusal != nil {
			c.respond(request, refusal.Code, nil)
			continue
		}
		c.dispatch(request)
	}
}
func (c *connection) protocolFailure() {
	status := c.host.Status()
	_ = c.write(outbound{state: &launcher.HostState{HostID: status.HostID, State: status.State, LifecycleRevision: status.LifecycleRevision, Code: launcher.ProtocolError}})
}
func (c *connection) resourceCount() int {
	return len(c.rpcs) + len(c.waits) + len(c.streams) + c.queued
}
func (c *connection) outputWritten(message outbound) {
	c.resources.Lock()
	c.queued--
	if message.response != nil && message.response.Last {
		delete(c.rpcs, message.response.RPCID)
	}
	c.resourceFreed()
	c.resources.Unlock()
}

// resourceFreed is called only while resources is held.
func (c *connection) resourceFreed() {
	close(c.resourceChanged)
	c.resourceChanged = make(chan struct{})
}
func (c *connection) enqueue(message outbound) {
	if message.state != nil && message.state.State == "quiescing" {
		// transitionLocked owns h.mu here. Do not wait for a private veto
		// under that shared lock. The lifecycle drains this close before it
		// closes Store, including an idle query between row pages.
		c.host.submissions.Add(1)
		go func() {
			defer c.host.submissions.Done()
			c.stopInspection()
		}()
	}
	c.resources.Lock()
	if c.ctx.Err() != nil {
		c.resources.Unlock()
		return
	}
	if c.resourceCount() < launcher.MaxResources {
		c.output <- message
		c.queued++
		c.resources.Unlock()
		return
	}
	c.resources.Unlock()
	c.cancel()
	_ = c.conn.Close()
}

// Reserve half the resource budget for replies while stream output is blocked.
// Five agents need ten close/attach RPCs, five event pumps, one command worker
// and one host watch: at most 17 concurrent requests/waits. Conservatively,
// their request/reply pairs (34), five new streams, five wait tokens and seven
// serial RPC handoffs charge 51 slots. Existing streams, tokens and pending
// waits already count against the stream allowance; they are not free slots.
// The 64-slot reserve covers that burst, not arbitrary request fanout. Once
// wider pressure reaches MaxResources, enqueue still closes the connection.
const streamResponseReserve = launcher.MaxResources / 2

func (c *connection) streamOutput(message outbound) bool {
	for {
		c.resources.Lock()
		if c.ctx.Err() != nil {
			c.resources.Unlock()
			return false
		}
		if c.resourceCount() < launcher.MaxResources-streamResponseReserve {
			c.output <- message
			c.queued++
			c.resources.Unlock()
			return true
		}
		changed := c.resourceChanged
		c.resources.Unlock()
		select {
		case <-c.ctx.Done():
			return false
		case <-changed:
		}
	}
}
func (c *connection) write(message outbound) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	envelope := launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: c.next}
	var frame any
	if message.response != nil {
		envelope.Kind = "response"
		message.response.Envelope = envelope
		frame = *message.response
	} else if message.delta != nil {
		envelope.Kind = "text_delta"
		message.delta.Envelope = envelope
		frame = *message.delta
	} else if message.end != nil {
		envelope.Kind = "text_end"
		message.end.Envelope = envelope
		frame = *message.end
	} else {
		envelope.Kind = "host_state"
		message.state.Envelope = envelope
		frame = *message.state
	}
	raw, err := launcher.Encode(frame, message.operation)
	if err != nil {
		return err
	}
	if err := localipc.WriteFrame(c.conn, raw); err != nil {
		return err
	}
	c.next++
	if message.response != nil {
		return c.decoder.SentResponse(*message.response)
	}
	return nil
}
func (c *connection) respond(request launcher.Request, code launcher.Code, result any) {
	response := &launcher.Response{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: 1, Kind: "response"}, RPCID: request.RPCID, Code: code, Last: true, Result: result}
	if _, err := launcher.Encode(*response, request.Operation); err != nil {
		response.Code, response.Result = refusalCode(err), nil
	}
	c.enqueue(outbound{response: response, operation: request.Operation})
}

type operationHandler func(*connection, launcher.Request)

// The draft codec's per-row scope/expected/idempotency metadata is authoritative.
// Dispatch remains keyed by operation, not a global mutation/binding switch.
var operations = map[string]operationHandler{
	"tools.list":         (*connection).dispatchTools,
	"tools.change":       (*connection).dispatchTools,
	"tools.preview":      (*connection).dispatchTools,
	"services.list":      (*connection).dispatchTools,
	"services.change":    (*connection).dispatchTools,
	"folder.changes":     (*connection).dispatchTools,
	"folder.restore":     (*connection).dispatchTools,
	"folder.forget":      (*connection).dispatchTools,
	"task_list.set":      (*connection).dispatchTaskList,
	"task_list.status":   (*connection).dispatchTaskList,
	"inspect.timeline":   (*connection).dispatchInspection,
	"inspect.output":     (*connection).dispatchInspection,
	"inspect.cause":      (*connection).dispatchInspection,
	"inspect.spend":      (*connection).dispatchInspection,
	"inspect.tasks":      (*connection).dispatchInspection,
	"inspect.storage":    (*connection).dispatchInspection,
	"inspect.export":     (*connection).dispatchInspection,
	"inspect.next":       (*connection).dispatchInspection,
	"inspect.close":      (*connection).dispatchInspection,
	"inspect.diagnostic": (*connection).dispatchInspection,
	"host.status":        func(c *connection, r launcher.Request) { c.respond(r, launcher.OK, c.host.Status()) },
	"host.watch": func(c *connection, r launcher.Request) {
		c.workers.Add(1)
		go func() {
			defer c.workers.Done()
			status, err := c.host.watch(c.ctx, r.Arguments.(launcher.HostWatch).AfterRevision)
			if err == nil {
				c.respond(r, launcher.OK, status)
			}
		}()
	},
	"host.shutdown": func(c *connection, r launcher.Request) {
		code, status, start := c.host.shutdown(r)
		c.respond(r, code, status)
		if start {
			go c.host.drain()
		}
	},
}

func (c *connection) dispatch(request launcher.Request) {
	if _, ok := launcher.LookupOperation(request.Operation); !ok {
		c.respond(request, launcher.InvalidCommand, nil)
		return
	}
	if handler, ok := operations[request.Operation]; ok {
		handler(c, request)
		return
	}
	if c.host.Status().State != "ready" {
		c.respond(request, launcher.NotReady, nil)
		return
	}
	c.dispatchSession(request)
}

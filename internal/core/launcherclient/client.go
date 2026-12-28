package launcherclient

import (
	"context"
	"errors"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Transport is an already owner-authenticated endpoint. Its implementation owns
// the native frame guards; the client owns protocol ordering and multiplexing.
type Transport interface {
	ReadFrame(handshake bool) ([]byte, error)
	WriteFrame([]byte) error
	Close() error
}

var ErrConnectionLost = errors.New("host connection lost")

// Refusal retains only the code and bounded typed detail supplied by the host.
type Refusal struct {
	Code                                launcher.Code
	Class, Reason, Name                 string
	State                               string
	ScopeKind                           string
	ScopeID, RouteID, CredentialScopeID uuid.UUID
	Operation                           string
}

func (e *Refusal) Error() string { return "launcher: " + string(e.Code) }
func (e *Refusal) Is(target error) bool {
	return e.Code == launcher.StalePage && target == session.ErrServicePageStale ||
		e.Code == launcher.Held && target == session.ErrEligibilityHeld ||
		e.Code == launcher.CursorGap && target == session.ErrCursorGap ||
		e.Code == launcher.Closed && target == session.ErrClosed
}

func refusal(response launcher.Response) error {
	if response.Code == launcher.OK {
		return nil
	}
	e := &Refusal{Code: response.Code}
	if d := response.Refusal; d != nil {
		e.Class, e.Reason, e.Name = d.Class, d.Reason, d.Name
		e.ScopeKind, e.ScopeID, e.RouteID, e.CredentialScopeID, e.Operation = d.ScopeKind, d.ScopeID, d.RouteID, d.CredentialScopeID, d.Operation
	}
	return e
}

type pending struct {
	parts  []launcher.Response
	done   chan struct{}
	stream *textStream
	owner  *view
}

// Client owns one connection. A detached view never stops accepted host work.
type Client struct {
	transport Transport
	Welcome   launcher.Welcome
	write     sync.Mutex
	mu        sync.Mutex
	decoder   *launcher.Decoder
	next      int64
	calls     map[int64]*pending
	streams   map[uuid.UUID]*textStream
	status    launcher.HostStatusResult
	done      chan struct{}
	err       error
	closed    bool
}

func New(transport Transport, colony uuid.UUID) (*Client, error) {
	hello := launcher.Hello{Kind: "hello", Versions: []int64{launcher.DraftVersion}, Profile: "base", ColonyID: colony, ConnectionID: uuid.NewV7()}
	decoder, err := launcher.NewClientDecoder(hello)
	if err != nil {
		_ = transport.Close()
		return nil, err
	}
	raw, err := launcher.Encode(hello, "")
	if err == nil {
		err = transport.WriteFrame(raw)
	}
	if err != nil {
		_ = transport.Close()
		return nil, ErrConnectionLost
	}
	raw, err = transport.ReadFrame(true)
	if err != nil {
		_ = transport.Close()
		return nil, ErrConnectionLost
	}
	message, err := decoder.Decode(raw)
	if err != nil {
		_ = transport.Close()
		return nil, &Refusal{Code: launcher.ProtocolError}
	}
	if r, ok := message.(launcher.Refused); ok {
		_ = transport.Close()
		return nil, &Refusal{Code: r.Code}
	}
	welcome, ok := message.(launcher.Welcome)
	if !ok {
		_ = transport.Close()
		return nil, &Refusal{Code: launcher.ProtocolError}
	}
	c := &Client{transport: transport, Welcome: welcome, decoder: decoder, next: 1, calls: map[int64]*pending{}, streams: map[uuid.UUID]*textStream{}, done: make(chan struct{})}
	c.status = launcher.HostStatusResult{HostID: welcome.HostID, ColonyID: welcome.ColonyID, State: welcome.State, LifecycleRevision: welcome.LifecycleRevision}
	go c.read()
	return c, nil
}

// Stopping reports the latest lifecycle state received on this connection.
// Quiescing alone does not confirm a clean shutdown.
func (c *Client) Stopping() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status.State == "quiescing" || c.status.State == "stopped"
}

func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Err() error            { c.mu.Lock(); defer c.mu.Unlock(); return c.err }
func (c *Client) Close()                { c.finish(nil) }
func (c *Client) finish(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	if c.status.State == "stopped" {
		err = nil
	}
	c.err = err
	for _, stream := range c.streams {
		stream.endLocked(session.ErrClosed)
	}
	close(c.done)
	c.mu.Unlock()
	_ = c.transport.Close()
}

func (c *Client) updateStatusLocked(status launcher.HostStatusResult) error {
	if status.HostID != c.Welcome.HostID || status.ColonyID != c.Welcome.ColonyID {
		return launcher.ErrProtocol
	}
	if status.LifecycleRevision >= c.status.LifecycleRevision {
		c.status = status
	}
	return nil
}

func (c *Client) read() {
	for {
		raw, err := c.transport.ReadFrame(false)
		if err != nil {
			c.finish(ErrConnectionLost)
			return
		}
		c.mu.Lock()
		message, err := c.decoder.Decode(raw)
		if err == nil {
			switch p := message.(type) {
			case launcher.Response:
				call := c.calls[p.RPCID]
				if call == nil {
					err = launcher.ErrProtocol
					break
				}
				call.parts = append(call.parts, p)
				if status, ok := p.Result.(launcher.HostStatusResult); ok {
					err = c.updateStatusLocked(status)
				}
				if snapshot, ok := p.Result.(launcher.TextSnapshotPart); ok && snapshot.SubscriptionID != (uuid.UUID{}) {
					stream := &textStream{client: c, owner: call.owner, id: snapshot.SubscriptionID, high: uint64(snapshot.DeltaHighWater), deltas: make(chan session.TextDelta, launcher.MaxResources)}
					c.streams[stream.id], call.stream = stream, stream
					if stream.owner != nil && stream.owner.ctx.Err() != nil {
						stream.endLocked(session.ErrClosed)
					}
				}
				if p.Last {
					delete(c.calls, p.RPCID)
					close(call.done)
				}
			case launcher.HostState:
				status := c.status
				status.HostID, status.State, status.LifecycleRevision, status.Code = p.HostID, p.State, p.LifecycleRevision, p.Code
				err = c.updateStatusLocked(status)
			case launcher.TextDelta:
				if stream := c.streams[p.SubscriptionID]; stream != nil {
					stream.deltaLocked(p)
				} else {
					err = launcher.ErrProtocol
				}
			case launcher.TextEnd:
				if stream := c.streams[p.SubscriptionID]; stream != nil {
					end := error(nil)
					if p.Code == launcher.ReattachRequired {
						end = session.ErrReattachRequired
					} else if p.Code != launcher.OK {
						end = &Refusal{Code: p.Code}
					}
					if p.Cause != nil {
						end = &session.ChecksError{Cause: session.ChecksCause(*p.Cause), Err: end}
					}
					stream.endLocked(end)
					delete(c.streams, p.SubscriptionID)
				} else {
					err = launcher.ErrProtocol
				}
			default:
				err = launcher.ErrProtocol
			}
		}
		c.mu.Unlock()
		if err != nil {
			c.finish(&Refusal{Code: launcher.ProtocolError})
			return
		}
	}
}

func (c *Client) call(ctx context.Context, request launcher.Request, owner *view) (*pending, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.write.Lock()
	c.mu.Lock()
	var viewDone <-chan struct{}
	if owner != nil {
		viewDone = owner.ctx.Done()
		if owner.ctx.Err() != nil {
			c.mu.Unlock()
			c.write.Unlock()
			return nil, session.ErrClosed
		}
	}
	if c.closed {
		err := c.err
		if err == nil {
			err = session.ErrClosed
		}
		c.mu.Unlock()
		c.write.Unlock()
		return nil, err
	}
	request.Envelope = launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.Welcome.ConnectionID, Seq: c.next, Kind: "request"}
	request.RPCID = c.next
	raw, err := launcher.Encode(request, "")
	if err == nil {
		err = c.decoder.ExpectResponse(request)
	}
	if err != nil {
		c.mu.Unlock()
		c.write.Unlock()
		return nil, &Refusal{Code: launcher.InvalidCommand}
	}
	call := &pending{done: make(chan struct{}), owner: owner}
	c.calls[request.RPCID] = call
	c.next++
	c.mu.Unlock()
	err = c.transport.WriteFrame(raw)
	c.write.Unlock()
	if err != nil {
		c.finish(ErrConnectionLost)
	}
	select {
	case <-call.done:
		response := call.parts[len(call.parts)-1]
		err := refusal(response)
		if e, ok := err.(*Refusal); ok && e.Code == launcher.NotReady {
			c.mu.Lock()
			e.State = c.status.State
			c.mu.Unlock()
		}
		return call, err
	case <-c.done:
		// A final response may have arrived immediately before orderly closure.
		select {
		case <-call.done:
			return call, refusal(call.parts[len(call.parts)-1])
		default:
		}
		err := c.Err()
		if err == nil {
			err = session.ErrClosed
		}
		return nil, err
	case <-ctx.Done():
		// The reader still retires the response. Cancellation is delivery-only.
		return nil, ctx.Err()
	case <-viewDone:
		return nil, session.ErrClosed
	}
}

func (c *Client) Status(ctx context.Context) (launcher.HostStatusResult, error) {
	call, err := c.call(ctx, launcher.Request{Operation: "host.status", Arguments: launcher.HostStatus{}}, nil)
	if err != nil {
		return launcher.HostStatusResult{}, err
	}
	return call.parts[0].Result.(launcher.HostStatusResult), nil
}

func (c *Client) Sessions(ctx context.Context) (launcher.SessionListResult, error) {
	return c.sessions(ctx, false)
}

// WindowSessions also claims startup reports for the first terminal window.
func (c *Client) WindowSessions(ctx context.Context) (launcher.SessionListResult, error) {
	return c.sessions(ctx, true)
}

func (c *Client) sessions(ctx context.Context, window bool) (launcher.SessionListResult, error) {
	for attempt := 0; ; attempt++ {
		rows := []launcher.SessionRow{}
		args := launcher.SessionList{Limit: launcher.MaxPageRows, Window: window}
		for {
			call, err := c.call(ctx, launcher.Request{Operation: "session.list", Arguments: args}, nil)
			if errors.Is(err, session.ErrServicePageStale) && attempt < 2 {
				break
			}
			if err != nil {
				return launcher.SessionListResult{}, err
			}
			page := call.parts[0].Result.(launcher.SessionListResult)
			rows = append(rows, page.Rows...)
			if page.NextAgentID == (uuid.UUID{}) {
				page.Rows = rows
				return page, nil
			}
			args.AfterAgentID, args.AfterContextID, args.ThroughSeq = page.NextAgentID, page.NextContextID, &page.ThroughSeq
		}
	}
}

func (c *Client) Shutdown(ctx context.Context, observe func(string)) error {
	c.mu.Lock()
	revision := c.status.LifecycleRevision
	c.mu.Unlock()
	_, err := c.call(ctx, launcher.Request{Operation: "host.shutdown", CommandID: uuid.NewV7(), Expected: &launcher.Expected{Kind: "host", ID: c.Welcome.HostID, Revision: revision}, Arguments: launcher.HostShutdown{}}, nil)
	if err != nil {
		return err
	}
	if observe != nil {
		observe("quiescing")
	}
	for {
		c.mu.Lock()
		status := c.status
		c.mu.Unlock()
		if status.Code == launcher.ClosureUnconfirmed {
			return &Refusal{Code: status.Code}
		}
		if status.State == "stopped" {
			if observe != nil {
				observe("stopped")
			}
			return nil
		}
		_, err := c.call(ctx, launcher.Request{Operation: "host.watch", Arguments: launcher.HostWatch{AfterRevision: status.LifecycleRevision}}, nil)
		if err != nil {
			c.mu.Lock()
			stopped := c.status.State == "stopped"
			c.mu.Unlock()
			if stopped {
				if observe != nil {
					observe("stopped")
				}
				return nil
			}
			return err
		}
	}
}

func (c *Client) AwaitReady(ctx context.Context) (launcher.HostStatusResult, error) {
	status, err := c.Status(ctx)
	for err == nil && (status.State == "booting" || status.State == "recovering") {
		call, waitErr := c.call(ctx, launcher.Request{Operation: "host.watch", Arguments: launcher.HostWatch{AfterRevision: status.LifecycleRevision}}, nil)
		err = waitErr
		if err == nil {
			status = call.parts[0].Result.(launcher.HostStatusResult)
		}
	}
	if err == nil && status.State != "ready" {
		err = &Refusal{Code: launcher.NotReady, State: status.State}
	}
	return status, err
}

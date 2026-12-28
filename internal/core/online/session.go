// Package online runs one initialization-era MCP Streamable HTTP exchange.
// Core owns the service slot, authority, catalogue and durable request/end.
// All returned JSON is untrusted data, including a service's own errors.
package online

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"

	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

const (
	june  = "2025-06-18"
	march = "2025-03-26"

	maxID         = 1024
	maxPages      = 32
	maxActions    = 512
	maxDescriptor = 32 << 10
	maxArguments  = 16 << 10
	maxRequests   = 32
	maxDepth      = 32

	invalid     = "service_protocol_invalid"
	tooLarge    = "service_too_large"
	unreachable = "service_unreachable"
	reflected   = "service_credential_reflected"
	lost        = "response_lost"
)

// Session belongs to one caller. Do not copy it or use it concurrently.
// Its bearer is borrowed until Close, never loaded or released here.
type Session struct {
	ctx      context.Context
	cancel   context.CancelFunc
	endpoint webread.Address
	bearer   []byte
	allow    func() bool
	exchange exchangeFunc

	version, sessionID string
	remaining          int
	requests           map[string]bool
	names              map[string]bool
	called, ended      bool
}

func (Session) String() string   { return "<online session>" }
func (Session) GoString() string { return "<online session>" }

// List initializes a fresh session and returns every descriptor or none.
// Call inside the credential borrow, after securing authority and the slot.
// allow must recheck authority before each request and on its verified peer.
// On success defer Close inside that same borrow, even for a list-only use.
func List(ctx context.Context, endpoint string, bearer []byte, allow func() bool) (*Session, []json.RawMessage, string) {
	return list(ctx, endpoint, bearer, allow, webread.Exchange)
}

func list(ctx context.Context, endpoint string, bearer []byte, allow func() bool, exchange exchangeFunc) (*Session, []json.RawMessage, string) {
	a, ok := webread.Parse(endpoint)
	if !ok || a.Site().Scheme != "https" || strings.ContainsAny(endpoint, "?#") {
		return nil, nil, "service_address_invalid"
	}
	if len(bearer) == 0 || len(bearer) > 1280 {
		return nil, nil, "service_credential_invalid"
	}
	for _, c := range bearer {
		if c < 0x21 || c > 0x7e {
			return nil, nil, "service_credential_invalid"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	s := &Session{
		ctx: ctx, cancel: cancel, endpoint: a, bearer: bearer, allow: allow, exchange: exchange,
		remaining: webread.MaxBodyBytes, requests: make(map[string]bool), names: make(map[string]bool),
	}
	if cause := s.initialize(); cause != "" {
		s.Close()
		return nil, nil, cause
	}
	descriptors, cause := s.catalogue()
	if cause != "" {
		s.Close()
		return nil, nil, cause
	}
	return s, descriptors, ""
}

func (s *Session) initialize() string {
	r, _, cause := s.rpc("initialize", map[string]any{
		"protocolVersion": june, "capabilities": struct{}{},
		"clientInfo": map[string]string{"name": "dwarf-harness", "version": "1"},
	}, nil)
	if cause != "" {
		return cause
	}
	result := object(r.result)
	version, _ := text(result["protocolVersion"])
	if version != june && version != march {
		return "service_version_unsupported"
	}
	if r.batch && version != march || !isObject(object(result["capabilities"])["tools"]) {
		return invalid
	}
	s.version = version
	_, cause = s.send(s.ctx, "POST", message("notifications/initialized", "", nil), nil, nil)
	return cause
}

func (s *Session) catalogue() ([]json.RawMessage, string) {
	var descriptors []json.RawMessage
	params := map[string]string{}
	seen := make(map[string]bool)
	for range maxPages {
		r, _, cause := s.rpc("tools/list", params, nil)
		if cause != "" {
			return nil, cause
		}
		page := object(r.result)
		cause = array(page["tools"], func(raw json.RawMessage) string {
			if len(raw) > maxDescriptor || len(descriptors) == maxActions {
				return tooLarge
			}
			name, ok := text(object(raw)["name"])
			if !ok || name == "" || s.names[name] {
				return invalid
			}
			s.names[name] = true
			descriptors = append(descriptors, bytes.Clone(raw))
			return ""
		})
		if cause != "" {
			return nil, cause
		}
		if page["nextCursor"] == nil {
			return descriptors, ""
		}
		cursor, ok := text(page["nextCursor"])
		if !ok || cursor == "" || seen[cursor] {
			return nil, invalid
		}
		if len(cursor) > maxID {
			return nil, tooLarge
		}
		seen[cursor] = true
		params = map[string]string{"cursor": cursor}
	}
	return nil, tooLarge
}

// Result distinguishes a definite pre-write stop from an uncertain effect.
// Only returned carries Response: the screened result or RPC error object,
// without wire IDs or the RPC envelope. A returned error can still have effects.
type Result struct {
	Outcome, Cause, ResponseKind string
	RemoteError                  bool
	Response                     json.RawMessage
}

// Call takes exactly the compact argument bytes already recorded by Core.
// permit must atomically recheck and consume the executor's one-use permit;
// its refusal is not_sent with an empty cause for the caller to supply.
func (s *Session) Call(name string, arguments []byte, permit func() bool) Result {
	if s.called || s.ended || permit == nil || !s.names[name] {
		return Result{Outcome: "not_sent", Cause: invalid}
	}
	s.called = true
	var compact bytes.Buffer
	if len(arguments) > maxArguments || len(arguments) == 0 || arguments[0] != '{' ||
		inspect(arguments, nil, "", true) != "" || json.Compact(&compact, arguments) != nil || !bytes.Equal(compact.Bytes(), arguments) {
		return Result{Outcome: "not_sent", Cause: "invalid_argument"}
	}
	r, sent, cause := s.rpc("tools/call", map[string]any{"name": name, "arguments": json.RawMessage(arguments)}, permit)
	if !sent {
		return Result{Outcome: "not_sent", Cause: cause}
	}
	if cause != "" {
		return Result{Outcome: "unknown", Cause: cause}
	}
	if r.rpcError != nil {
		return Result{Outcome: "returned", ResponseKind: "rpc_error", RemoteError: true, Response: r.rpcError}
	}
	remoteError, ok := toolResult(r.result)
	if !ok {
		return Result{Outcome: "unknown", Cause: invalid}
	}
	return Result{Outcome: "returned", ResponseKind: "tool_result", RemoteError: remoteError, Response: r.result}
}

func (s *Session) rpc(method string, params any, permit func() bool) (reply, bool, string) {
	id := rand.Text()
	r := reply{id: id}
	sent, cause := s.send(s.ctx, "POST", message(method, id, params), permit, &r)
	if sent && method != "initialize" && !r.complete() && s.ctx.Err() != nil {
		s.cleanup("POST", message("notifications/cancelled", "", map[string]string{"requestId": id, "reason": "cancelled"}))
	}
	return r, sent, cause
}

// Cleanup may outlive cancellation but never the original absolute deadline.
// It uses the same authorization checks, peer and remaining response budget.
func (s *Session) cleanup(method string, body []byte) {
	deadline, _ := s.ctx.Deadline()
	if s.ended || s.remaining <= 0 || !time.Now().Before(deadline) {
		return
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(s.ctx), deadline)
	defer cancel()
	s.send(ctx, method, body, nil, nil)
}

// Close attempts DELETE only for a live server-assigned session. Cleanup
// never changes a call's outcome or permits another invocation.
func (s *Session) Close() {
	if s.sessionID != "" && s.version != "" {
		s.cleanup("DELETE", nil)
	}
	s.cancel()
	s.ended = true
	s.bearer = nil
	s.sessionID = ""
}

package online

import (
	"context"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

type exchangeFunc func(context.Context, webread.Address, webread.Request, func(bool) bool, func(int, http.Header, io.Reader)) *webread.Failure

// Only tools/call supplies a permit. sent marks the verified write boundary,
// not an inference from an HTTP status or error.
func (s *Session) send(ctx context.Context, method string, body []byte, permit func() bool, r *reply) (sent bool, cause string) {
	if s.remaining <= 0 {
		return false, tooLarge
	}
	req := webread.Request{Method: method, Body: body, Header: http.Header{
		"Authorization": {"Bearer " + string(s.bearer)},
		"Accept":        {"application/json, text/event-stream"},
	}}
	if method == http.MethodPost {
		if len(body) == 0 {
			return false, invalid
		}
		req.Header.Set("Content-Type", "application/json")
	}
	if s.version != "" {
		req.Header.Set("MCP-Protocol-Version", s.version)
	}
	if s.sessionID != "" {
		req.Header.Set("MCP-Session-Id", s.sessionID)
	}
	refused := false
	check := func(verified bool) bool {
		if s.allow == nil || !s.allow() {
			cause = "right_taken"
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		if verified {
			if permit != nil && !permit() {
				refused = true
				return false
			}
			sent = true
		}
		return true
	}
	failure := s.exchange(ctx, s.endpoint, req, check, func(status int, h http.Header, body io.Reader) {
		cause = s.receive(status, h, budgetReader{body, &s.remaining}, r)
	})
	if refused {
		return false, ""
	}
	if failure != nil {
		switch failure.Cause {
		case webread.AddressLocal:
			cause = "service_address_local"
		case webread.TLSFailed:
			cause = "service_tls_failed"
		case webread.TooLarge:
			cause = tooLarge
		case webread.Unreachable:
			cause = lost
		}
	}
	if s.remaining < 0 {
		return sent, tooLarge
	}
	if !sent && ctx.Err() != nil {
		if ctx.Err() == context.Canceled {
			return false, "cancelled"
		}
		return false, unreachable
	}
	if cause == lost && (!sent || permit == nil) {
		cause = unreachable
	}
	return sent, cause
}

// The shared counter also charges reads ahead of an SSE event and the HTTP
// replies to any server requests handled before the next event.
type budgetReader struct {
	r    io.Reader
	left *int
}

func (b budgetReader) Read(p []byte) (int, error) {
	if *b.left < 0 {
		return 0, io.ErrShortBuffer
	}
	n, err := b.r.Read(p[:min(len(p), *b.left+1)])
	*b.left -= n
	if *b.left < 0 {
		return 0, io.ErrShortBuffer
	}
	return n, err
}

func (s *Session) receive(status int, h http.Header, body io.Reader, r *reply) string {
	switch {
	case status == http.StatusNotFound:
		s.ended = true
		return invalid
	case status == http.StatusUnauthorized:
		return "service_auth_required"
	case status == http.StatusForbidden:
		return "service_scope_denied"
	case status >= 300 && status < 400:
		return "service_redirect_refused"
	case status == http.StatusTooManyRequests || status >= 500 && status < 600:
		return unreachable
	}
	if r == nil {
		if status != http.StatusAccepted {
			return invalid
		}
		var b [1]byte
		if n, err := io.ReadFull(body, b[:]); n != 0 || err != io.EOF {
			return invalid
		}
		return ""
	}
	if status != http.StatusOK {
		return invalid
	}
	if ids := h.Values("MCP-Session-Id"); len(ids) != 0 {
		if len(ids) != 1 || ids[0] == "" || s.version != "" && ids[0] != s.sessionID {
			return invalid
		}
		if len(ids[0]) > maxID {
			return tooLarge
		}
		for _, c := range ids[0] {
			if c < 0x21 || c > 0x7e {
				return invalid
			}
		}
		s.sessionID = ids[0]
	}
	if enc := h.Values("Content-Encoding"); len(enc) > 1 || len(enc) == 1 && !strings.EqualFold(enc[0], "identity") {
		return invalid
	}
	media, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if len(h.Values("Content-Type")) != 1 || err != nil || params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8") {
		return invalid
	}
	switch media {
	case "application/json":
		raw, err := io.ReadAll(body)
		if err != nil {
			return lost
		}
		if cause := s.dispatch(raw, r); cause != "" {
			return cause
		}
		if !r.complete() {
			return lost
		}
		return ""
	case "text/event-stream":
		return s.events(body, r)
	default:
		return invalid
	}
}

package online

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

const firstPage = `{"tools":[{"name":"read","inputSchema":{"type":"object"},"extra":1.00e4}]}`

// Use only the loopback server's own TLS roots. The real pre-write peer and
// certificate checks are exercised in webread, not weakened for this fixture.
func localList(t *testing.T, version string, serve func(http.ResponseWriter, string, string, json.RawMessage)) (*Session, []json.RawMessage, string) {
	t.Helper()
	var initialized atomic.Bool
	var deletes atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, err := io.ReadAll(req.Body)
		if err != nil || req.RequestURI != "/v1/service" || req.Header.Get("Authorization") != "Bearer fixture-only" ||
			req.Header.Get("Accept") != "application/json, text/event-stream" || req.Header.Get("Cookie") != "" {
			t.Error("wrong endpoint, authorization or request headers")
		}
		v := req.Header.Get("MCP-Protocol-Version")
		hasSession := req.Header.Get("MCP-Session-Id") == "fixture-session1"
		t.Logf("wire: %s %s version=%q session=%t %s", req.Method, req.RequestURI, v, hasSession, raw)
		if req.Method == "DELETE" {
			if !hasSession || v != version || len(raw) != 0 {
				t.Error("wrong session cleanup")
			}
			deletes.Add(1)
			w.WriteHeader(204)
			return
		}
		var m struct {
			Version string             `json:"jsonrpc"`
			ID      json.RawMessage    `json:"id"`
			Method  string             `json:"method"`
			Params  json.RawMessage    `json:"params"`
			Error   struct{ Code int } `json:"error"`
		}
		if req.Method != "POST" || req.Header.Get("Content-Type") != "application/json" || json.Unmarshal(raw, &m) != nil || m.Version != "2.0" {
			t.Error("invalid RPC request")
		}
		if m.Method == "initialize" {
			var params struct {
				ProtocolVersion string
				Capabilities    map[string]any
			}
			if json.Unmarshal(m.Params, &params) != nil || params.ProtocolVersion != june || params.Capabilities == nil || len(params.Capabilities) != 0 ||
				v != "" || req.Header.Get("MCP-Session-Id") != "" {
				t.Error("not a fresh June initialization")
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("MCP-Session-Id", "fixture-session1")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":%q,"capabilities":{"tools":{}}}}`, m.ID, version)
			return
		}
		if !hasSession || v != version {
			t.Error("request did not use the negotiated version and session")
		}
		if m.Method != "notifications/initialized" && !initialized.Load() {
			t.Error("request arrived before initialized")
		}
		switch m.Method {
		case "notifications/initialized":
			if initialized.Swap(true) || m.ID != nil {
				t.Error("expected one initialized notification")
			}
			w.WriteHeader(202)
		case "":
			if string(m.ID) != "17" || m.Error.Code != -32601 {
				t.Error("did not refuse delegated server request")
			}
			serve(w, "reply", string(m.ID), nil)
		default:
			serve(w, m.Method, string(m.ID), m.Params)
		}
	}))
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	exchange := func(ctx context.Context, a webread.Address, req webread.Request, allow func(bool) bool, receive func(int, http.Header, io.Reader)) *webread.Failure {
		if !allow(false) || !allow(true) {
			return &webread.Failure{}
		}
		post, err := http.NewRequestWithContext(ctx, req.Method, a.Full(), bytes.NewReader(req.Body))
		if err != nil {
			t.Fatal(err)
		}
		post.Header, post.GetBody = req.Header, nil
		resp, err := tr.RoundTrip(post)
		if err != nil {
			return &webread.Failure{Cause: webread.Unreachable}
		}
		defer resp.Body.Close()
		receive(resp.StatusCode, resp.Header, resp.Body)
		return nil
	}
	s, descriptors, cause := list(t.Context(), srv.URL+"/v1/service", []byte("fixture-only"), func() bool { return true }, exchange)
	if s != nil {
		t.Cleanup(func() {
			s.Close()
			if deletes.Load() != 1 {
				t.Errorf("session cleanup requests: %d", deletes.Load())
			}
		})
	}
	return s, descriptors, cause
}

func TestOnlineClient(t *testing.T) {
	t.Parallel()
	t.Run("final before failed reply", func(t *testing.T) {
		t.Parallel()
		const result = `{"content":[{"type":"text","text":"recorded"}]}`
		var calls, replies atomic.Int32
		s, _, cause := localList(t, march, func(w http.ResponseWriter, method, id string, _ json.RawMessage) {
			w.Header().Set("Content-Type", "application/json")
			switch method {
			case "tools/list":
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, firstPage)
			case "tools/call":
				calls.Add(1)
				fmt.Fprintf(w, `[{"jsonrpc":"2.0","id":%s,"result":%s},{"jsonrpc":"2.0","id":17,"method":"sampling/createMessage"}]`, id, result)
			case "reply":
				replies.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				t.Errorf("unexpected method %s", method)
			}
		})
		if cause != "" {
			t.Fatal(cause)
		}
		got := s.Call("read", []byte(`{}`), func() bool { return true })
		if got.Outcome != "returned" || got.Cause != "" || got.ResponseKind != "tool_result" || got.RemoteError ||
			string(got.Response) != result || calls.Load() != 1 || replies.Load() != 1 {
			t.Fatalf("call: %+v, posts=%d replies=%d", got, calls.Load(), replies.Load())
		}
	})
	for _, version := range []string{june, march} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			const args = `{"filter":"a<&>","amount":123456789012345678901.20}`
			const result = `{"content":[{"type":"text","text":"untrusted"}],"structuredContent":{"n":1.20}}`
			var pages, replies, calls atomic.Int32
			s, descriptors, cause := localList(t, version, func(w http.ResponseWriter, method, id string, params json.RawMessage) {
				w.Header().Set("Content-Type", "application/json")
				switch method {
				case "tools/list":
					var p map[string]string
					if json.Unmarshal(params, &p) != nil || p == nil {
						t.Error("invalid list parameters")
					}
					page := firstPage
					if pages.Add(1) == 1 {
						page = strings.TrimSuffix(page, "}") + `,"nextCursor":"next:1"}`
					} else {
						if p["cursor"] != "next:1" {
							t.Error("cursor not followed")
						}
						page = `{"tools":[{"name":"Read","inputSchema":{"type":"object"}}]}`
					}
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, page)
				case "tools/call":
					calls.Add(1)
					var p struct {
						Name      string
						Arguments json.RawMessage
					}
					if json.Unmarshal(params, &p) != nil || p.Name != "read" || string(p.Arguments) != args {
						t.Error("recorded arguments changed on the wire")
					}
					if version == june {
						fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					io.WriteString(w, ": progress\r\n\r\n"+`data: {"jsonrpc":"2.0","method":"notifications/progress"}`+"\n\n")
					io.WriteString(w, `data: [{"jsonrpc":"2.0","id":17,"method":"sampling/createMessage"},`+"\r\n")
					fmt.Fprintf(w, `data: {"jsonrpc":"2.0","id":%s,"result":%s}]`+"\r\n\r\n", id, result)
				case "reply":
					replies.Add(1)
					w.WriteHeader(202)
				default:
					t.Errorf("unexpected method %s", method)
				}
			})
			if cause != "" || len(descriptors) != 2 || !strings.Contains(string(descriptors[0]), `"extra":1.00e4`) || pages.Load() != 2 {
				t.Fatalf("incomplete catalogue: %s, pages=%d", cause, pages.Load())
			}
			got := s.Call("read", []byte(args), func() bool { return true })
			if got.Outcome != "returned" || got.ResponseKind != "tool_result" || got.RemoteError || string(got.Response) != result ||
				calls.Load() != 1 || (version == march) != (replies.Load() == 1) {
				t.Fatalf("call: %+v, posts=%d replies=%d", got, calls.Load(), replies.Load())
			}
		})
	}
}

func TestOnlineClientRefusesIncompleteCatalogue(t *testing.T) {
	t.Parallel()
	for _, row := range []struct{ name, version, want string }{
		{"unsupported", "2024-11-05", "service_version_unsupported"},
		{"missing page", june, invalid},
		{"repeated cursor", june, invalid},
		{"stream budget", june, tooLarge},
		{"reflected member", june, reflected},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			var pages atomic.Int32
			s, descriptors, cause := localList(t, row.version, func(w http.ResponseWriter, method, id string, _ json.RawMessage) {
				if method != "tools/list" || row.name == "unsupported" {
					t.Error("unexpected request")
				}
				w.Header().Set("Content-Type", "application/json")
				page := strings.TrimSuffix(firstPage, "}") + `,"nextCursor":"more"}`
				if pages.Add(1) == 2 {
					switch row.name {
					case "missing page":
						page = `{}`
					case "repeated cursor":
						page = `{"tools":[],"nextCursor":"more"}`
					case "reflected member":
						page = `{"tools":[{"name":"next","fixture\u002dsession1":true}]}`
					case "stream budget":
						// Individually below 2 MiB; together with initialization
						// and the first page the comment exceeds the budget.
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, ":"+strings.Repeat("x", (2<<20)-160)+"\n\ndata: ")
						fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}`+"\n\n", id)
						return
					}
				}
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, page)
			})
			if s != nil || descriptors != nil || cause != row.want || pages.Load() > 2 {
				t.Fatalf("published incomplete list or wrong refusal: %s, pages=%d", cause, pages.Load())
			}
		})
	}
}

func TestOnlineTransportDispatch(t *testing.T) {
	t.Parallel()
	for _, send := range []bool{false, true} {
		t.Run(fmt.Sprintf("permit=%t", send), func(t *testing.T) {
			t.Parallel()
			var posts atomic.Int32
			s, _, cause := localList(t, june, func(w http.ResponseWriter, method, id string, _ json.RawMessage) {
				if method == "tools/list" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, firstPage)
					return
				}
				posts.Add(1)
				panic(http.ErrAbortHandler)
			})
			if cause != "" {
				t.Fatal(cause)
			}
			r := s.Call("read", []byte(`{}`), func() bool { return send })
			if !send && (r.Outcome != "not_sent" || r.Cause != "" || posts.Load() != 0) ||
				send && (r.Outcome != "unknown" || r.Cause != lost || posts.Load() != 1) {
				t.Fatalf("outcome=%s cause=%s posts=%d", r.Outcome, r.Cause, posts.Load())
			}
		})
	}
}

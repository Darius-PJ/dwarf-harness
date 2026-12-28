package online

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// Arguments are already compact and validated. Do not re-escape their HTML
// characters, change number spellings or round-trip them through float64.
func message(method, id string, params any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(struct {
		Version string `json:"jsonrpc"`
		ID      string `json:"id,omitempty"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", id, method, params})
	if err != nil {
		return nil
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
}

type reply struct {
	id               string
	batch            bool
	result, rpcError json.RawMessage
}

func (r *reply) complete() bool { return r.result != nil || r.rpcError != nil }

func (s *Session) dispatch(raw []byte, r *reply) string {
	if cause := inspect(raw, s.bearer, s.sessionID, false); cause != "" {
		return cause
	}
	raw = bytes.TrimSpace(raw)
	if raw[0] != '[' {
		return s.handle(raw, r)
	}
	if s.version == june {
		return invalid
	}
	// A batch during initialize is provisional until the peer selects March.
	r.batch = true
	empty := true
	cause := array(raw, func(item json.RawMessage) string {
		empty = false
		return s.handle(item, r)
	})
	if empty {
		return invalid
	}
	return cause
}

func (s *Session) handle(raw json.RawMessage, r *reply) string {
	m := object(raw)
	if version, _ := text(m["jsonrpc"]); version != "2.0" {
		return invalid
	}
	id := m["id"]
	if m["method"] != nil {
		method, ok := text(m["method"])
		if !ok || method == "" || m["result"] != nil || m["error"] != nil || m["params"] != nil && !isObject(m["params"]) {
			return invalid
		}
		if id != nil {
			return s.respond(id, method)
		}
		if method == "notifications/tools/list_changed" && !s.called {
			return "service_catalogue_changed"
		}
		return ""
	}
	wire, ok := text(id)
	if len(wire) > maxID {
		return tooLarge
	}
	if !ok || wire != r.id || r.complete() || m["params"] != nil || (m["result"] == nil) == (m["error"] == nil) {
		return invalid
	}
	if value := m["error"]; value != nil {
		obj := object(value)
		if _, ok := text(obj["message"]); !ok || !integer(obj["code"]) {
			return invalid
		}
		r.rpcError = value
	} else {
		if !isObject(m["result"]) {
			return invalid
		}
		r.result = m["result"]
	}
	return ""
}

// Server requests never reach Core. Reply on a new POST to the same endpoint,
// without capabilities, client data or any opportunity to delegate a call.
func (s *Session) respond(id json.RawMessage, method string) string {
	name, isString := text(id)
	if !isString && !integer(id) {
		return invalid
	}
	if !isString {
		name = string(id)
	}
	if len(name) > maxID || len(s.requests) == maxRequests {
		return tooLarge
	}
	identity := "number:" + name
	if isString {
		identity = "string:" + name
	}
	if s.requests[identity] {
		return invalid
	}
	s.requests[identity] = true
	if s.ended {
		// A previous auxiliary POST got a 404. Validate the rest of the
		// incoming stream, but never write to the expired session.
		return ""
	}
	response := map[string]any{"jsonrpc": "2.0", "id": id}
	if method == "ping" {
		response["result"] = struct{}{}
	} else {
		response["error"] = map[string]any{"code": -32601, "message": "client feature unavailable"}
	}
	body, err := json.Marshal(response)
	if err != nil {
		return invalid
	}
	_, cause := s.send(s.ctx, "POST", body, nil, nil)
	if s.called {
		// During tools/call, delivery of our reply is best effort. The
		// action's answer may precede or follow this request; keep parsing
		// so it must still be valid, complete and unique.
		return ""
	}
	return cause
}

// The aggregate HTTP byte budget includes comments, blank lines and ignored
// fields. A response ends its request's stream; never resume it or open a GET.
func (s *Session) events(body io.Reader, r *reply) string {
	reader := bufio.NewReader(body)
	var data []byte
	first := true
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return lost
		}
		if !utf8.Valid(line) {
			return invalid
		}
		if first {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
			first = false
		}
		line = bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
		if len(line) == 0 {
			if len(data) == 0 {
				continue
			}
			if cause := s.dispatch(data, r); cause != "" {
				return cause
			}
			if r.complete() {
				return ""
			}
			data = data[:0]
			continue
		}
		field, value, _ := bytes.Cut(line, []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(field) {
		case "data":
			data = append(data, value...)
			data = append(data, '\n')
		case "id":
			if len(value) > maxID {
				return tooLarge
			}
		}
	}
}

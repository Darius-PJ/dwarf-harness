package online

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"strings"
)

// Reflected checks a literal or a JSON value during the live borrow. It also
// checks decoded member names and strings, not just their escaped spellings.
// Only session IDs of at least 16 visible ASCII characters are screened;
// shorter IDs can match ordinary text. This threshold never applies to the
// bearer. Arbitrary transformations by the recipient cannot be detected.
func (s *Session) Reflected(data []byte) bool {
	return inspect(data, s.bearer, s.sessionID, false) == reflected
}

// jsontext rejects duplicate names (including escape aliases), invalid UTF-8
// and broken surrogate pairs before any map decoding or publication.
func inspect(raw, bearer []byte, sessionID string, arguments bool) string {
	contains := func(data []byte) bool {
		return len(bearer) != 0 && bytes.Contains(data, bearer) || len(sessionID) >= 16 && bytes.Contains(data, []byte(sessionID))
	}
	if contains(raw) {
		return reflected
	}
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	done := false
	for {
		t, err := d.ReadToken()
		if err == io.EOF && done {
			return ""
		}
		if errors.Is(err, io.ErrUnexpectedEOF) || err == io.EOF {
			return lost
		}
		if err != nil || done {
			return invalid
		}
		if t.Kind() == '"' {
			v := t.String()
			if contains([]byte(v)) {
				return reflected
			}
			if arguments && strings.ContainsRune(v, 0) {
				return invalid
			}
		}
		if d.StackDepth() > maxDepth {
			return tooLarge
		}
		done = d.StackDepth() == 0
	}
}

func isObject(raw json.RawMessage) bool {
	return len(raw) != 0 && raw[0] == '{'
}

func object(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if !isObject(raw) || json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func text(raw json.RawMessage) (string, bool) {
	var v string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &v) != nil {
		return "", false
	}
	return v, true
}

// Walk an already screened array one element at a time. Raw bytes are
// borrowed only during visit, so a large page cannot allocate extra rows.
func array(raw json.RawMessage, visit func(json.RawMessage) string) string {
	if len(raw) == 0 || raw[0] != '[' {
		return invalid
	}
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	if _, err := d.ReadToken(); err != nil {
		return invalid
	}
	for d.PeekKind() != ']' {
		item, err := d.ReadValue()
		if err != nil {
			return invalid
		}
		if cause := visit(json.RawMessage(item)); cause != "" {
			return cause
		}
	}
	return ""
}

func integer(raw json.RawMessage) bool {
	return jsontext.Value(raw).Kind() == '0' && !bytes.ContainsAny(raw, ".eE")
}

func toolResult(raw json.RawMessage) (remoteError, valid bool) {
	m := object(raw)
	if v := m["structuredContent"]; v != nil && !isObject(v) {
		return false, false
	}
	if v := m["isError"]; v != nil && string(v) != "true" && string(v) != "false" {
		return false, false
	}
	cause := array(m["content"], func(item json.RawMessage) string {
		part := object(item)
		kind, ok := text(part["type"])
		if !ok || kind == "" {
			return invalid
		}
		if kind == "text" {
			if _, ok := text(part["text"]); !ok {
				return invalid
			}
		}
		return ""
	})
	return string(m["isError"]) == "true", cause == ""
}

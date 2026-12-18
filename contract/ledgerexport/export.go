package ledgerexport

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
	"uuid"
)

const (
	Format       = "dwarf-harness/ledger-export"
	Version      = 1
	MaxLineBytes = 2 << 20
	MaxBodyChunk = 16 << 10
)

var (
	ErrInvalid    = errors.New("ledger-export: invalid evidence")
	ErrIncomplete = errors.New("ledger-export: incomplete evidence")
	ErrVersion    = errors.New("ledger-export: unsupported format or version")
)

type Selector struct {
	Kind    string    `json:"kind"`
	AgentID uuid.UUID `json:"agent_id,omitzero"`
	From    *int64    `json:"from,omitempty"`
	Until   *int64    `json:"until,omitempty"`
	ID      uuid.UUID `json:"id,omitzero"`
}

func (s Selector) Validate() error {
	switch s.Kind {
	case "agent":
		if !validID(s.AgentID) || s.ID != (uuid.UUID{}) || s.From != nil && s.Until != nil && *s.From >= *s.Until {
			return ErrInvalid
		}
	case "turn", "task", "landing":
		if !validID(s.ID) || s.AgentID != (uuid.UUID{}) || s.From != nil || s.Until != nil {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

type Header struct {
	Kind            string    `json:"kind"`
	Format          string    `json:"format"`
	Version         int       `json:"version"`
	ColonyID        uuid.UUID `json:"colony_id"`
	ThroughSequence uint64    `json:"through_sequence"`
	Selector        Selector  `json:"selector"`
	Mode            string    `json:"mode"`
	Redacted        bool      `json:"redacted"`
}

type Withheld struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// Payload is a closed operational projection, never a source ledger payload.
// Facts is optional; an absent facts member is explained in Record.Withheld.
type Payload struct {
	Facts []Fact `json:"facts,omitempty"`
}

type Fact struct {
	Kind           string    `json:"kind"`
	AgentID        uuid.UUID `json:"agent_id,omitzero"`
	ContextID      uuid.UUID `json:"context_id,omitzero"`
	TurnID         uuid.UUID `json:"turn_id,omitzero"`
	OperationID    uuid.UUID `json:"operation_id,omitzero"`
	WorkID         uuid.UUID `json:"work_id,omitzero"`
	TaskID         uuid.UUID `json:"task_id,omitzero"`
	AssignmentID   uuid.UUID `json:"assignment_id,omitzero"`
	WorkspaceID    uuid.UUID `json:"workspace_id,omitzero"`
	RequestID      uuid.UUID `json:"request_id,omitzero"`
	GenerationID   uuid.UUID `json:"generation_id,omitzero"`
	ValidationID   uuid.UUID `json:"validation_id,omitzero"`
	AttemptID      uuid.UUID `json:"attempt_id,omitzero"`
	ToolID         uuid.UUID `json:"tool_id,omitzero"`
	RouteID        uuid.UUID `json:"route_id,omitzero"`
	SourceSequence uint64    `json:"source_sequence,omitempty"`
	Status         string    `json:"status,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	Operation      string    `json:"operation,omitempty"`
	Purpose        string    `json:"purpose,omitempty"`
	Visibility     string    `json:"visibility,omitempty"`
	CheckName      string    `json:"check_name,omitempty"`
	TestName       string    `json:"test_name,omitempty"`
	ChangedCount   uint64    `json:"changed_count,omitempty"`
	ChangedPath    string    `json:"changed_path,omitempty"`
	WorkspacePath  string    `json:"workspace_path,omitempty"`
}

type Record struct {
	Kind               string     `json:"kind"`
	Sequence           uint64     `json:"sequence"`
	SourceRecordHash   string     `json:"source_record_hash"`
	SourceCommitID     uuid.UUID  `json:"source_commit_id"`
	SourceCommitFirst  uint64     `json:"source_commit_first"`
	SourceCommitLast   uint64     `json:"source_commit_last"`
	Role               string     `json:"role"`
	Type               string     `json:"type"`
	TypeVersion        int        `json:"type_version"`
	EventTimeNS        int64      `json:"event_time_ns"`
	AgentID            uuid.UUID  `json:"agent_id,omitzero"`
	SessionID          uuid.UUID  `json:"session_id,omitzero"`
	ContextID          uuid.UUID  `json:"context_id,omitzero"`
	TurnID             uuid.UUID  `json:"turn_id,omitzero"`
	OperationID        uuid.UUID  `json:"operation_id,omitzero"`
	Payload            *Payload   `json:"payload"`
	Withheld           []Withheld `json:"withheld"`
	SupportForSequence uint64     `json:"support_for_sequence,omitempty"`
}

type Body struct {
	Kind           string  `json:"kind"`
	SourceSequence uint64  `json:"source_sequence"`
	ReferenceIndex uint64  `json:"reference_index"`
	Storage        string  `json:"storage"`
	SourceSHA256   string  `json:"source_sha256"`
	SourceBytes    uint64  `json:"source_bytes"`
	Status         string  `json:"status"`
	Encoding       string  `json:"encoding,omitempty"`
	ExportedSHA256 string  `json:"exported_sha256,omitempty"`
	ExportedBytes  *uint64 `json:"exported_bytes,omitempty"`
}

type BodyChunk struct {
	Kind           string `json:"kind"`
	SourceSequence uint64 `json:"source_sequence"`
	ReferenceIndex uint64 `json:"reference_index"`
	Ordinal        uint64 `json:"ordinal"`
	Data           []byte `json:"data"`
}

type Footer struct {
	Kind               string `json:"kind"`
	Records            uint64 `json:"records"`
	BodiesIncluded     uint64 `json:"bodies_included"`
	BodiesWithheld     uint64 `json:"bodies_withheld"`
	SupportUnavailable uint64 `json:"support_unavailable"`
	BytesBeforeFooter  uint64 `json:"bytes_before_footer"`
	ContentSHA256      string `json:"content_sha256"`
	Complete           bool   `json:"complete"`
}

// Line has exactly one variant. The pointed-to value fixes its JSON member order.
type Line struct {
	Header *Header
	Record *Record
	Body   *Body
	Chunk  *BodyChunk
	Footer *Footer
}

func (l Line) value() (any, error) {
	var value any
	n := 0
	if l.Header != nil {
		value = l.Header
		n++
	}
	if l.Record != nil {
		value = l.Record
		n++
	}
	if l.Body != nil {
		value = l.Body
		n++
	}
	if l.Chunk != nil {
		value = l.Chunk
		n++
	}
	if l.Footer != nil {
		value = l.Footer
		n++
	}
	if n != 1 {
		return nil, ErrInvalid
	}
	return value, nil
}

// Encoder and Decoder share the same streaming ordering/digest validator.
type Encoder struct {
	writer io.Writer
	state  streamState
	failed error
}

func NewEncoder(w io.Writer) *Encoder { return &Encoder{writer: w} }
func (e *Encoder) Write(line Line) error {
	if e.failed != nil {
		return e.failed
	}
	value, err := line.value()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if len(raw) > MaxLineBytes {
		return ErrInvalid
	}
	if err = e.state.accept(line, raw); err != nil {
		return err
	}
	n, err := e.writer.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	e.failed = err
	return err
}

// Footer returns the required terminal line without writing it. A file writer
// can Sync the prefix before calling Write with this line.
func (e *Encoder) Footer(supportUnavailable uint64) (Line, error) {
	if e.failed != nil {
		return Line{}, e.failed
	}
	if e.state.header == nil || e.state.done {
		return Line{}, ErrInvalid
	}
	if err := e.state.finishBody(); err != nil {
		return Line{}, err
	}
	f := e.state.footer()
	if supportUnavailable > 65536 {
		return Line{}, ErrInvalid
	}
	f.SupportUnavailable = supportUnavailable
	return Line{Footer: &f}, nil
}

type Decoder struct {
	reader *bufio.Reader
	state  streamState
	failed error
}

func NewDecoder(r io.Reader) *Decoder {
	return &Decoder{reader: bufio.NewReaderSize(r, MaxLineBytes+1)}
}
func (d *Decoder) Next() (Line, error) {
	if d.failed != nil {
		return Line{}, d.failed
	}
	raw, err := d.reader.ReadSlice('\n')
	if err != nil {
		if err == io.EOF && len(raw) == 0 && d.state.done {
			return Line{}, io.EOF
		}
		if err == io.EOF {
			err = ErrIncomplete
		}
		if err == bufio.ErrBufferFull {
			err = ErrInvalid
		}
		d.failed = err
		return Line{}, err
	}
	line, err := parseLine(raw)
	if err == nil {
		err = d.state.accept(line, raw)
	}
	if err != nil {
		d.failed = err
		return Line{}, err
	}
	return line, nil
}

// Validator accepts arbitrary transport chunk boundaries, holding at most one
// bounded line. Finish also requires that no bytes follow a valid footer.
type Validator struct {
	pending   []byte
	state     streamState
	failed    error
	validated uint64
}

// ValidatedBytes is the length of complete, validated lines after a successful
// Write. A file writer must retain any suffix beyond this watermark: accepting
// an incomplete line into the validator is not permission to disclose it.
func (v *Validator) ValidatedBytes() uint64 { return v.validated }
func (v *Validator) Write(raw []byte) (int, error) {
	if v.failed != nil {
		return 0, v.failed
	}
	n := len(raw)
	for len(raw) > 0 {
		end := bytes.IndexByte(raw, '\n')
		take := len(raw)
		if end >= 0 {
			take = end + 1
		}
		if len(v.pending)+take > MaxLineBytes {
			v.failed = ErrInvalid
			return 0, v.failed
		}
		v.pending = append(v.pending, raw[:take]...)
		raw = raw[take:]
		if end < 0 {
			break
		}
		line, err := parseLine(v.pending)
		if err == nil {
			err = v.state.accept(line, v.pending)
		}
		if err != nil {
			v.failed = err
			return 0, err
		}
		if uint64(len(v.pending)) > math.MaxUint64-v.validated {
			v.failed = ErrInvalid
			return 0, v.failed
		}
		v.validated += uint64(len(v.pending))
		v.pending = v.pending[:0]
	}
	return n, nil
}
func (v *Validator) Finish() error {
	if v.failed != nil {
		return v.failed
	}
	if len(v.pending) != 0 || !v.state.done {
		return ErrIncomplete
	}
	return nil
}

func parseLine(raw []byte) (Line, error) {
	if len(raw) > MaxLineBytes || len(raw) < 3 || raw[len(raw)-1] != '\n' || bytes.ContainsRune(raw[:len(raw)-1], '\r') || !utf8.Valid(raw) {
		return Line{}, ErrInvalid
	}
	if err := uniqueJSON(raw); err != nil {
		return Line{}, err
	}
	var head struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return Line{}, ErrInvalid
	}
	var line Line
	var target any
	var required []string
	switch head.Kind {
	case "header":
		line.Header = &Header{}
		target = line.Header
		required = []string{"kind", "format", "version", "colony_id", "through_sequence", "selector", "mode", "redacted"}
	case "record":
		line.Record = &Record{}
		target = line.Record
		required = []string{"kind", "sequence", "source_record_hash", "source_commit_id", "source_commit_first", "source_commit_last", "role", "type", "type_version", "event_time_ns", "payload", "withheld"}
	case "body":
		line.Body = &Body{}
		target = line.Body
		required = []string{"kind", "source_sequence", "reference_index", "storage", "source_sha256", "source_bytes", "status"}
	case "body_chunk":
		line.Chunk = &BodyChunk{}
		target = line.Chunk
		required = []string{"kind", "source_sequence", "reference_index", "ordinal", "data"}
	case "footer":
		line.Footer = &Footer{}
		target = line.Footer
		required = []string{"kind", "records", "bodies_included", "bodies_withheld", "support_unavailable", "bytes_before_footer", "content_sha256", "complete"}
	default:
		return Line{}, ErrInvalid
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil {
		return Line{}, ErrInvalid
	}
	for _, key := range required {
		value, ok := keys[key]
		if !ok || key != "payload" && bytes.Equal(value, []byte("null")) {
			return Line{}, ErrInvalid
		}
	}
	if head.Kind == "record" {
		var withheld []map[string]json.RawMessage
		if json.Unmarshal(keys["withheld"], &withheld) != nil {
			return Line{}, ErrInvalid
		}
		for _, entry := range withheld {
			if _, ok := entry["field"]; !ok {
				return Line{}, ErrInvalid
			}
			if _, ok := entry["reason"]; !ok {
				return Line{}, ErrInvalid
			}
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return Line{}, ErrInvalid
	}
	return line, nil
}

// JSON tokens retain integer precision and check duplicate keys at every depth.
func uniqueJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var visit func(int, bool) error
	visit = func(depth int, nullable bool) error {
		if depth > 64 {
			return ErrInvalid
		}
		token, err := decoder.Token()
		if err != nil || token == nil && !nullable {
			return ErrInvalid
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return ErrInvalid
				}
				name, ok := key.(string)
				if !ok || name == "" || seen[name] || strings.ContainsFunc(name, func(c rune) bool { return c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') }) {
					return ErrInvalid
				}
				seen[name] = true
				if err := visit(depth+1, depth == 0 && name == "payload"); err != nil {
					return err
				}
			}
			end, err := decoder.Token()
			if err != nil || end != json.Delim('}') {
				return ErrInvalid
			}
		case '[':
			for decoder.More() {
				if err := visit(depth+1, false); err != nil {
					return err
				}
			}
			end, err := decoder.Token()
			if err != nil || end != json.Delim(']') {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		return nil
	}
	if err := visit(0, false); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ErrInvalid
	}
	return nil
}

type streamState struct {
	header                              *Header
	digest                              hash.Hash
	bytes, records, included, withheld  uint64
	sequence, index, ordinal, bodyBytes uint64
	commitFirst, commitLast             uint64
	commitID                            uuid.UUID
	hasIndex                            bool
	body                                *Body
	bodyDigest                          hash.Hash
	done                                bool
}

func (s *streamState) footer() Footer {
	return Footer{Kind: "footer", Records: s.records, BodiesIncluded: s.included, BodiesWithheld: s.withheld, BytesBeforeFooter: s.bytes, ContentSHA256: hex.EncodeToString(s.digest.Sum(nil)), Complete: true}
}
func (s *streamState) finishBody() error {
	if s.body != nil && s.body.ExportedBytes != nil && (s.bodyBytes != *s.body.ExportedBytes || hex.EncodeToString(s.bodyDigest.Sum(nil)) != s.body.ExportedSHA256) {
		return ErrInvalid
	}
	s.body = nil
	s.bodyDigest = nil
	return nil
}
func (s *streamState) accept(line Line, raw []byte) error {
	if _, err := line.value(); err != nil {
		return err
	}
	if s.done {
		return ErrInvalid
	}
	if line.Header != nil {
		h := line.Header
		if s.header != nil || h.Kind != "header" {
			return ErrInvalid
		}
		if h.Format != Format || h.Version != Version {
			return ErrVersion
		}
		if !validID(h.ColonyID) || h.Selector.Validate() != nil || !h.Redacted || !slices.Contains([]string{"ordinary", "diagnostic"}, h.Mode) {
			return ErrInvalid
		}
		copy := *h
		s.header = &copy
		s.digest = sha256.New()
	} else {
		if s.header == nil {
			return ErrInvalid
		}
		if line.Chunk == nil {
			if err := s.finishBody(); err != nil {
				return err
			}
		}
		switch {
		case line.Record != nil:
			r := line.Record
			if r.Kind != "record" || r.Sequence <= s.sequence || r.Sequence > s.header.ThroughSequence || r.SourceCommitFirst == 0 || r.SourceCommitFirst > r.Sequence || r.SourceCommitLast < r.Sequence || r.SourceCommitLast > s.header.ThroughSequence || !validID(r.SourceCommitID) || !validHash(r.SourceRecordHash) || r.Type == "" || len(r.Type) > 256 || r.TypeVersion <= 0 || r.TypeVersion > math.MaxInt32 || r.Withheld == nil || !slices.Contains([]string{"selected", "support"}, r.Role) {
				return ErrInvalid
			}
			if r.Role == "support" && (r.SupportForSequence == 0 || r.SupportForSequence > s.header.ThroughSequence || r.SupportForSequence == r.Sequence) || r.Role == "selected" && r.SupportForSequence != 0 {
				return ErrInvalid
			}
			for _, id := range []uuid.UUID{r.AgentID, r.SessionID, r.ContextID, r.TurnID, r.OperationID} {
				if id != (uuid.UUID{}) && !validID(id) {
					return ErrInvalid
				}
			}
			if r.Payload == nil || len(r.Payload.Facts) == 0 {
				found := false
				for _, w := range r.Withheld {
					if w.Field == "" || w.Field == "/facts" {
						found = true
					}
				}
				if !found {
					return ErrInvalid
				}
			}
			for _, w := range r.Withheld {
				if !withheldField(w.Field) || !slices.Contains([]string{"unsupported_payload", "withheld_local_content", "content_withheld", "credential_guard_unavailable", "unsupported_body", "record_unavailable", "sealed"}, w.Reason) {
					return ErrInvalid
				}
			}
			if r.Payload != nil {
				for _, f := range r.Payload.Facts {
					if f.Kind == "" || s.header.Mode == "ordinary" && (f.ChangedPath != "" || f.WorkspacePath != "") {
						return ErrInvalid
					}
					for _, id := range []uuid.UUID{f.AgentID, f.ContextID, f.TurnID, f.OperationID, f.WorkID, f.TaskID, f.AssignmentID, f.WorkspaceID, f.RequestID, f.GenerationID, f.ValidationID, f.AttemptID, f.ToolID, f.RouteID} {
						if id != (uuid.UUID{}) && !validID(id) {
							return ErrInvalid
						}
					}
				}
			}
			if s.sequence < s.commitLast {
				if r.Sequence != s.sequence+1 || r.SourceCommitFirst != s.commitFirst || r.SourceCommitLast != s.commitLast || r.SourceCommitID != s.commitID {
					return ErrInvalid
				}
			} else if r.Sequence != r.SourceCommitFirst {
				return ErrInvalid
			}
			s.commitFirst, s.commitLast, s.commitID = r.SourceCommitFirst, r.SourceCommitLast, r.SourceCommitID
			s.sequence = r.Sequence
			s.hasIndex = false
			s.records++
		case line.Body != nil:
			b := line.Body
			if b.Kind != "body" || s.sequence == 0 || b.SourceSequence != s.sequence || s.hasIndex && b.ReferenceIndex <= s.index || !validHash(b.SourceSHA256) || !slices.Contains([]string{"body", "context_object"}, b.Storage) || !slices.Contains([]string{"included", "redacted", "not_selected", "artifact_unavailable", "artifact_missing", "artifact_corrupt", "credential_guard_unavailable", "unsupported_body", "content_withheld", "withheld_local_content", "sealed"}, b.Status) {
				return ErrInvalid
			}
			content := b.Status == "included" || b.Status == "redacted"
			if content {
				if b.ExportedBytes == nil || !validHash(b.ExportedSHA256) || !slices.Contains([]string{"utf8", "json", "base64"}, b.Encoding) || s.header.Mode == "ordinary" {
					return ErrInvalid
				}
				s.included++
				s.bodyDigest = sha256.New()
			} else {
				if b.ExportedBytes != nil || b.ExportedSHA256 != "" || b.Encoding != "" {
					return ErrInvalid
				}
				s.withheld++
			}
			copy := *b
			s.body = &copy
			s.index = b.ReferenceIndex
			s.hasIndex = true
			s.ordinal = 0
			s.bodyBytes = 0
		case line.Chunk != nil:
			c := line.Chunk
			if c.Kind != "body_chunk" || s.body == nil || s.body.ExportedBytes == nil || c.SourceSequence != s.sequence || c.ReferenceIndex != s.index || c.Ordinal != s.ordinal || len(c.Data) == 0 || len(c.Data) > MaxBodyChunk || uint64(len(c.Data)) > math.MaxUint64-s.bodyBytes || s.bodyBytes+uint64(len(c.Data)) > *s.body.ExportedBytes {
				return ErrInvalid
			}
			s.bodyDigest.Write(c.Data)
			s.bodyBytes += uint64(len(c.Data))
			s.ordinal++
		case line.Footer != nil:
			expected := s.footer()
			expected.SupportUnavailable = line.Footer.SupportUnavailable
			if s.sequence != s.commitLast || expected.SupportUnavailable > 65536 || *line.Footer != expected {
				return ErrInvalid
			}
			s.done = true
			return nil
		default:
			return ErrInvalid
		}
	}
	if uint64(len(raw)) > math.MaxUint64-s.bytes {
		return ErrInvalid
	}
	s.digest.Write(raw)
	s.bytes += uint64(len(raw))
	return nil
}
func withheldField(field string) bool {
	if field == "" || field == "/facts" || field == "/support" {
		return true
	}
	parts := strings.Split(field, "/")
	if len(parts) != 4 || parts[1] != "facts" || parts[2] == "" || len(parts[2]) > 1 && parts[2][0] == '0' || parts[3] != "changed_path" && parts[3] != "workspace_path" {
		return false
	}
	for _, c := range parts[2] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
func validHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func validID(id uuid.UUID) bool {
	text := id.String()
	return id != (uuid.UUID{}) && text[14] == '7' && strings.ContainsRune("89ab", rune(text[19]))
}

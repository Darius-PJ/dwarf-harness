package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
	"uuid"
)

// F3-165, version 1 (D215). Each effect is also its command's receipt.
const (
	TypeRuntimeOnlineServiceChanged  = "runtime.online_service_changed"
	TypeRuntimeOnlineActionRequested = "runtime.online_action_requested"
	TypeRuntimeOnlineActionEnded     = "runtime.online_action_ended"

	MaxOnlineObjectBytes     = 2 << 20
	MaxOnlineDescriptorBytes = 32 << 10
)

// ErrUnsupportedOnlineService stops consumption at an unfamiliar but
// well-formed operation, source, kind, outcome, response kind or cause.
var ErrUnsupportedOnlineService = errors.New("ledger: unsupported online service")

type OnlineCredentialSource struct {
	Kind    string `json:"kind"`
	Locator string `json:"locator"`
}

type OnlineConnectArguments struct {
	ServiceID       uuid.UUID              `json:"service_id"`
	ExpectedVersion int64                  `json:"expected_version"`
	Version         int64                  `json:"version"`
	Name            string                 `json:"name"`
	Endpoint        string                 `json:"endpoint"`
	Source          OnlineCredentialSource `json:"source"`
	BindingID       uuid.UUID              `json:"binding_id"`
	Catalogue       ObjectRef              `json:"catalogue"`
}

type OnlineCatalogueArguments struct {
	ServiceID       uuid.UUID `json:"service_id"`
	ExpectedVersion int64     `json:"expected_version"`
	Version         int64     `json:"version"`
	Source          string    `json:"source"`
	Catalogue       ObjectRef `json:"catalogue"`
}

type OnlineBindArguments struct {
	ServiceID       uuid.UUID `json:"service_id"`
	ExpectedVersion int64     `json:"expected_version"`
	Version         int64     `json:"version"`
	BindingID       uuid.UUID `json:"binding_id"`
}

type OnlineDisconnectArguments struct {
	ServiceID       uuid.UUID `json:"service_id"`
	ExpectedVersion int64     `json:"expected_version"`
	Version         int64     `json:"version"`
}

type OnlineCallArguments struct {
	ServiceID        uuid.UUID `json:"service_id"`
	ServiceVersion   int64     `json:"service_version"`
	BindingID        uuid.UUID `json:"binding_id"`
	Action           string    `json:"action"`
	Kind             string    `json:"kind"`
	Revision         int64     `json:"revision"`
	CatalogueSHA256  Digest    `json:"catalogue_sha256"`
	DescriptorSHA256 Digest    `json:"descriptor_sha256"`
	GrantID          uuid.UUID `json:"grant_id"`
	ToolID           uuid.UUID `json:"tool_id"`
	StartedSequence  int64     `json:"started_sequence"`
	RequestSHA256    Digest    `json:"request_sha256"`
	ArgumentsSHA256  Digest    `json:"arguments_sha256"`
	Target           string    `json:"target"`
}

type OnlineEndArguments struct {
	RequestSequence int64      `json:"request_sequence"`
	Outcome         string     `json:"outcome"`
	Cause           string     `json:"cause,omitempty"`
	ResponseKind    string     `json:"response_kind,omitempty"`
	RemoteError     bool       `json:"remote_error,omitempty"`
	ResponseObject  *ObjectRef `json:"response_object,omitempty"`
	ElapsedMS       int64      `json:"elapsed_ms"`
}

// OnlineSubmission is the canonical schema-19 preimage. Only online.call
// and online.end carry the originating agent, session, context and turn.
type OnlineSubmission struct {
	Schema    int64     `json:"schema"`
	Actor     string    `json:"actor"`
	Origin    Origin    `json:"origin,omitzero"`
	TurnID    uuid.UUID `json:"turn_id,omitzero"`
	Operation string    `json:"operation"`
	Arguments any       `json:"arguments"`
}

type RuntimeOnlineServiceChanged struct {
	CommandID        uuid.UUID        `json:"command_id"`
	SubmissionSHA256 Digest           `json:"submission_sha256"`
	Submission       OnlineSubmission `json:"submission"`
}

type RuntimeOnlineActionRequested RuntimeOnlineServiceChanged
type RuntimeOnlineActionEnded RuntimeOnlineServiceChanged

func validOnlineAction(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func validOnlineName(s string) bool {
	return len(s) <= 32 && loopToolName(s) && (s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z')
}

func validOnlineEndpoint(s string) bool {
	if len(s) > 2048 || !utf8.ValidString(s) || strings.ContainsAny(s, "?#") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

func validOnlineLocator(s string) bool {
	if s == "" || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return false
	}
	units := 0
	for _, r := range s {
		units++
		if r > 0xffff {
			units++
		}
	}
	return units <= 32767
}

func validOnlineObject(ref ObjectRef) bool {
	return validObject(ref) && ref.Bytes > 0 && ref.Bytes <= MaxOnlineObjectBytes
}

func (a OnlineEndArguments) check() error {
	if a.RequestSequence < 1 || a.ElapsedMS < 0 || !scopedToken(a.Outcome) ||
		a.Cause != "" && !scopedToken(a.Cause) || a.ResponseKind != "" && !scopedToken(a.ResponseKind) ||
		a.ResponseObject != nil && !validOnlineObject(*a.ResponseObject) {
		return errors.New("invalid online ending")
	}
	switch a.Outcome {
	case "returned":
		if a.Cause != "" || a.ResponseObject == nil || a.ResponseKind == "" || a.ResponseKind == "rpc_error" && !a.RemoteError {
			return errors.New("invalid returned response")
		}
		if a.ResponseKind != "tool_result" && a.ResponseKind != "rpc_error" {
			return ErrUnsupportedOnlineService
		}
	case "not_sent", "unknown":
		if a.ResponseObject != nil || a.ResponseKind != "" || a.RemoteError || a.Cause == "" {
			return errors.New("invalid online ending without response")
		}
		switch a.Cause {
		case "host_lost":
			if a.Outcome != "unknown" || a.ElapsedMS != 0 {
				return errors.New("invalid host loss ending")
			}
		case "service_disconnected", "service_action_changed", "service_action_missing", "service_catalogue_changed",
			"service_address_local", "service_tls_failed", "service_unreachable", "service_redirect_refused",
			"service_auth_required", "service_scope_denied", "service_protocol_invalid", "service_too_large",
			"service_credential_reflected", "cancelled", "right_taken", "response_lost":
		default:
			return ErrUnsupportedOnlineService
		}
	default:
		return ErrUnsupportedOnlineService
	}
	return nil
}

func (p OnlineSubmission) check() error {
	if p.Schema != 19 || p.Actor != "owner" && p.Actor != "core" && p.Actor != "agent" ||
		!validPath(p.Operation) || len(p.Operation) > 64 {
		return errors.New("invalid online submission")
	}
	switch p.Operation {
	case "online.call", "online.end":
		if !validOrigin(p.Origin) || !isV7(p.TurnID) {
			return errors.New("online action requires origin and turn")
		}
	case "online.connect", "online.catalogue", "online.bind", "online.disconnect":
		if p.Origin != (Origin{}) || p.TurnID != (uuid.UUID{}) {
			return errors.New("online service change forbids origin and turn")
		}
	}
	switch p.Operation {
	case "online.connect":
		a, ok := p.Arguments.(OnlineConnectArguments)
		if !ok || p.Actor != "owner" || !isV7(a.ServiceID) || a.ExpectedVersion != 0 || a.Version != 1 ||
			!validOnlineName(a.Name) || !validOnlineEndpoint(a.Endpoint) || !scopedToken(a.Source.Kind) ||
			!isV7(a.BindingID) || !validOnlineObject(a.Catalogue) {
			return errors.New("invalid online connection")
		}
		if a.Source.Kind != "windows_credential_manager" {
			return ErrUnsupportedOnlineService
		}
		if !validOnlineLocator(a.Source.Locator) {
			return errors.New("invalid online credential locator")
		}
	case "online.catalogue":
		a, ok := p.Arguments.(OnlineCatalogueArguments)
		if !ok || p.Actor == "agent" || !isV7(a.ServiceID) || a.ExpectedVersion < 1 || !nextScopedVersion(a.ExpectedVersion, a.Version) ||
			!validOnlineObject(a.Catalogue) || !scopedToken(a.Source) || a.Source == "look" && p.Actor != "owner" || a.Source == "observe" && p.Actor != "core" {
			return errors.New("invalid online catalogue change")
		}
		if a.Source != "look" && a.Source != "observe" {
			return ErrUnsupportedOnlineService
		}
	case "online.bind":
		a, ok := p.Arguments.(OnlineBindArguments)
		if !ok || p.Actor != "core" || !isV7(a.ServiceID) || a.ExpectedVersion < 1 || !nextScopedVersion(a.ExpectedVersion, a.Version) || !isV7(a.BindingID) {
			return errors.New("invalid online binding")
		}
	case "online.disconnect":
		a, ok := p.Arguments.(OnlineDisconnectArguments)
		if !ok || p.Actor != "owner" || !isV7(a.ServiceID) || a.ExpectedVersion < 1 || !nextScopedVersion(a.ExpectedVersion, a.Version) {
			return errors.New("invalid online disconnect")
		}
	case "online.call":
		a, ok := p.Arguments.(OnlineCallArguments)
		if !ok || p.Actor != "agent" || !isV7(a.ServiceID) || !isV7(a.BindingID) || !validOnlineAction(a.Action) ||
			!scopedToken(a.Kind) || a.Revision < 1 || a.Revision > a.ServiceVersion || a.CatalogueSHA256 == (Digest{}) ||
			a.DescriptorSHA256 == (Digest{}) || !isV7(a.GrantID) || !isV7(a.ToolID) || a.StartedSequence < 1 ||
			a.RequestSHA256 == (Digest{}) || a.ArgumentsSHA256 == (Digest{}) || len(a.Target) > 256 || !validationText(a.Target) {
			return errors.New("invalid online action request")
		}
		if a.Kind != "read" && a.Kind != "change" {
			return ErrUnsupportedOnlineService
		}
	case "online.end":
		a, ok := p.Arguments.(OnlineEndArguments)
		if !ok || p.Actor != "core" {
			return errors.New("invalid online action end")
		}
		return a.check()
	default:
		return ErrUnsupportedOnlineService
	}
	return nil
}

func readOnlineArguments(m *members, operation string) any {
	switch operation {
	case "online.connect":
		validationClosed(m, "service_id", "expected_version", "version", "name", "endpoint", "source", "binding_id", "catalogue")
		return OnlineConnectArguments{
			ServiceID: m.id("service_id"), ExpectedVersion: m.nat("expected_version", true), Version: m.nat("version", true),
			Name: m.text("name"), Endpoint: m.text("endpoint"), Source: graphObject(m, "source", func(b *members) OnlineCredentialSource {
				s := OnlineCredentialSource{Kind: b.text("kind")}
				if s.Kind == "windows_credential_manager" {
					validationClosed(b, "kind", "locator")
					s.Locator = b.text("locator")
				}
				return s
			}),
			BindingID: m.id("binding_id"), Catalogue: graphObject(m, "catalogue", readCommandObject),
		}
	case "online.catalogue":
		validationClosed(m, "service_id", "expected_version", "version", "source", "catalogue")
		return OnlineCatalogueArguments{m.id("service_id"), m.nat("expected_version", true), m.nat("version", true),
			m.text("source"), graphObject(m, "catalogue", readCommandObject)}
	case "online.bind":
		validationClosed(m, "service_id", "expected_version", "version", "binding_id")
		return OnlineBindArguments{m.id("service_id"), m.nat("expected_version", true), m.nat("version", true), m.id("binding_id")}
	case "online.disconnect":
		validationClosed(m, "service_id", "expected_version", "version")
		return OnlineDisconnectArguments{m.id("service_id"), m.nat("expected_version", true), m.nat("version", true)}
	case "online.call":
		validationClosed(m, "service_id", "service_version", "binding_id", "action", "kind", "revision", "catalogue_sha256",
			"descriptor_sha256", "grant_id", "tool_id", "started_sequence", "request_sha256", "arguments_sha256", "target")
		return OnlineCallArguments{
			ServiceID: m.id("service_id"), ServiceVersion: m.nat("service_version", true), BindingID: m.id("binding_id"),
			Action: m.text("action"), Kind: m.text("kind"), Revision: m.nat("revision", true), CatalogueSHA256: m.digest("catalogue_sha256"),
			DescriptorSHA256: m.digest("descriptor_sha256"), GrantID: m.id("grant_id"), ToolID: m.id("tool_id"),
			StartedSequence: m.nat("started_sequence", true), RequestSHA256: m.digest("request_sha256"),
			ArgumentsSHA256: m.digest("arguments_sha256"), Target: m.text("target"),
		}
	case "online.end":
		validationClosed(m, "request_sequence", "outcome", "cause", "response_kind", "remote_error", "response_object", "elapsed_ms")
		a := OnlineEndArguments{RequestSequence: m.nat("request_sequence", true), Outcome: m.text("outcome"),
			ResponseObject: optionalObject(m, "response_object", readCommandObject), ElapsedMS: m.nat("elapsed_ms", true)}
		a.Cause, _ = m.optionalText("cause")
		a.ResponseKind, _ = m.optionalText("response_kind")
		if raw, ok := m.get("remote_error", false); ok {
			if string(raw) != "true" {
				m.err = errors.New("remote_error must be true when present")
			}
			a.RemoteError = true
		}
		return a
	default:
		return nil // A future operation defines its own arguments.
	}
}

func readOnlineSubmission(m *members) OnlineSubmission {
	validationClosed(m, "schema", "actor", "origin", "turn_id", "operation", "arguments")
	p := OnlineSubmission{Schema: m.nat("schema", true), Actor: m.text("actor"), Operation: m.text("operation")}
	if _, ok := m.get("origin", false); ok {
		p.Origin = graphObject(m, "origin", func(b *members) Origin {
			validationClosed(b, "agent_id", "session_id", "context_id")
			return readOrigin(b)
		})
	}
	p.TurnID, _ = m.optionalID("turn_id")
	p.Arguments = graphObject(m, "arguments", func(b *members) any { return readOnlineArguments(b, p.Operation) })
	return p
}

func encodeOnlinePayload(typ string, p any, invalid error) (json.RawMessage, error) {
	if errors.Is(invalid, ErrUnsupportedOnlineService) {
		return nil, ErrUnsupportedOnlineService
	}
	return encodeScopedPayload(typ, p, invalid)
}

func decodeOnlinePayload(typ string, js json.RawMessage, decode func(*members) error) error {
	err := decodeScopedPayload(typ, js, decode)
	if errors.Is(err, ErrUnsupportedOnlineService) {
		return ErrUnsupportedOnlineService
	}
	return err
}

func (p OnlineSubmission) Encode() (json.RawMessage, error) {
	return encodeOnlinePayload("schema-19 submission", p, p.check())
}

// Digest covers only the compact schema-19 submission.
func (p OnlineSubmission) Digest() (Digest, error) {
	js, err := p.Encode()
	if err != nil {
		return Digest{}, err
	}
	return sha256.Sum256(js), nil
}

func DecodeOnlineSubmission(js json.RawMessage) (OnlineSubmission, error) {
	var p OnlineSubmission
	err := decodeOnlinePayload("schema-19 submission", js, func(m *members) error {
		p = readOnlineSubmission(m)
		return p.check()
	})
	if err != nil {
		return OnlineSubmission{}, err
	}
	return p, nil
}

func (p RuntimeOnlineServiceChanged) check(typ string) error {
	if !isV7(p.CommandID) || p.SubmissionSHA256 == (Digest{}) {
		return errors.New("invalid online command ID or digest")
	}
	digest, err := p.Submission.Digest()
	if err != nil {
		return err
	}
	want := TypeRuntimeOnlineServiceChanged
	switch p.Submission.Operation {
	case "online.call":
		want = TypeRuntimeOnlineActionRequested
	case "online.end":
		want = TypeRuntimeOnlineActionEnded
	}
	if typ != want || p.SubmissionSHA256 != digest {
		return errors.New("online record type or digest differs from submission")
	}
	return nil
}

func (p RuntimeOnlineServiceChanged) Encode() (json.RawMessage, error) {
	return encodeOnlinePayload(TypeRuntimeOnlineServiceChanged, p, p.check(TypeRuntimeOnlineServiceChanged))
}

func (p RuntimeOnlineActionRequested) Encode() (json.RawMessage, error) {
	return encodeOnlinePayload(TypeRuntimeOnlineActionRequested, p, RuntimeOnlineServiceChanged(p).check(TypeRuntimeOnlineActionRequested))
}

func (p RuntimeOnlineActionEnded) Encode() (json.RawMessage, error) {
	return encodeOnlinePayload(TypeRuntimeOnlineActionEnded, p, RuntimeOnlineServiceChanged(p).check(TypeRuntimeOnlineActionEnded))
}

func decodeOnlineRecord(typ string, js json.RawMessage) (RuntimeOnlineServiceChanged, error) {
	var p RuntimeOnlineServiceChanged
	err := decodeOnlinePayload(typ, js, func(m *members) error {
		validationClosed(m, "command_id", "submission_sha256", "submission")
		p.CommandID = m.id("command_id")
		p.SubmissionSHA256 = m.digest("submission_sha256")
		p.Submission = graphObject(m, "submission", readOnlineSubmission)
		return p.check(typ)
	})
	if err != nil {
		return RuntimeOnlineServiceChanged{}, err
	}
	return p, nil
}

func DecodeRuntimeOnlineServiceChanged(js json.RawMessage) (RuntimeOnlineServiceChanged, error) {
	return decodeOnlineRecord(TypeRuntimeOnlineServiceChanged, js)
}

func DecodeRuntimeOnlineActionRequested(js json.RawMessage) (RuntimeOnlineActionRequested, error) {
	p, err := decodeOnlineRecord(TypeRuntimeOnlineActionRequested, js)
	return RuntimeOnlineActionRequested(p), err
}

func DecodeRuntimeOnlineActionEnded(js json.RawMessage) (RuntimeOnlineActionEnded, error) {
	p, err := decodeOnlineRecord(TypeRuntimeOnlineActionEnded, js)
	return RuntimeOnlineActionEnded(p), err
}

// OnlineCatalogue is a host-private object, not a record. The descriptor
// includes all remote metadata; only the owner grant classifies the action.
type OnlineCatalogue struct {
	Schema    int64                  `json:"schema"`
	ServiceID uuid.UUID              `json:"service_id"`
	Entries   []OnlineCatalogueEntry `json:"entries"`
}

type OnlineCatalogueEntry struct {
	Name             string          `json:"name"`
	Revision         int64           `json:"revision"`
	DescriptorSHA256 Digest          `json:"descriptor_sha256"`
	Descriptor       json.RawMessage `json:"descriptor"`
}

// The JSON is already syntactically valid. Refuse unpaired UTF-16 escapes
// before encoding/json can collapse them into a literal replacement rune.
func pairedOnlineEscapes(raw []byte) bool {
	for {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return true
		}
		raw = raw[i+1:]
		if raw[0] != 'u' {
			raw = raw[1:]
			continue
		}
		r, _ := strconv.ParseUint(string(raw[1:5]), 16, 16)
		raw = raw[5:]
		if r < 0xd800 || r > 0xdfff {
			continue
		}
		if r > 0xdbff || len(raw) < 6 || raw[0] != '\\' || raw[1] != 'u' {
			return false
		}
		low, _ := strconv.ParseUint(string(raw[2:6]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return false
		}
		raw = raw[6:]
	}
}

func onlineDepthOK(v any, remaining int) bool {
	switch val := v.(type) {
	case map[string]any:
		if remaining == 0 {
			return false
		}
		for _, child := range val {
			if !onlineDepthOK(child, remaining-1) {
				return false
			}
		}
	case []any:
		if remaining == 0 {
			return false
		}
		for _, child := range val {
			if !onlineDepthOK(child, remaining-1) {
				return false
			}
		}
	}
	return true
}

// CanonicalOnlineDescriptor returns the complete descriptor with recursively
// sorted object keys. Number spellings and array order are significant.
func CanonicalOnlineDescriptor(raw json.RawMessage) (canonical json.RawMessage, digest Digest, name string, err error) {
	if len(raw) > MaxOnlineDescriptorBytes || checkPayload(raw) != nil || !pairedOnlineEscapes(raw) {
		return nil, Digest{}, "", fmt.Errorf("%w: invalid online descriptor", ErrInvalid)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if dec.Decode(&obj) != nil || !onlineDepthOK(obj, 32) {
		return nil, Digest{}, "", fmt.Errorf("%w: invalid online descriptor structure", ErrInvalid)
	}
	name, _ = obj["name"].(string)
	schema, _ := obj["inputSchema"].(map[string]any)
	if !validOnlineAction(name) || schema["type"] != "object" {
		return nil, Digest{}, "", fmt.Errorf("%w: invalid online action name or input schema", ErrInvalid)
	}
	canonical, err = json.Marshal(obj)
	if err != nil || len(canonical) > MaxOnlineDescriptorBytes {
		return nil, Digest{}, "", fmt.Errorf("%w: invalid canonical online descriptor", ErrInvalid)
	}
	return canonical, sha256.Sum256(canonical), name, nil
}

// canonicalize replaces descriptors only in a private copy of the entries.
func (p OnlineCatalogue) canonicalize() (json.RawMessage, error) {
	if p.Schema != 1 || !isV7(p.ServiceID) || p.Entries == nil || len(p.Entries) > 512 {
		return nil, fmt.Errorf("%w: invalid online catalogue", ErrInvalid)
	}
	for i := range p.Entries {
		e := &p.Entries[i]
		if e.Revision < 1 || i > 0 && p.Entries[i-1].Name >= e.Name || e.DescriptorSHA256 == (Digest{}) {
			return nil, fmt.Errorf("%w: invalid or unsorted online catalogue entry", ErrInvalid)
		}
		canonical, digest, name, err := CanonicalOnlineDescriptor(e.Descriptor)
		if err != nil || e.Name != name || e.DescriptorSHA256 != digest {
			return nil, fmt.Errorf("%w: invalid or mismatched online descriptor", ErrInvalid)
		}
		e.Descriptor = canonical
	}
	js, err := encodePayload("online catalogue", p, nil)
	if len(js) > MaxOnlineObjectBytes {
		return nil, fmt.Errorf("%w: online catalogue exceeds %d bytes", ErrInvalid, MaxOnlineObjectBytes)
	}
	return js, err
}

func (p OnlineCatalogue) Encode() (json.RawMessage, error) {
	p.Entries = slices.Clone(p.Entries)
	return p.canonicalize()
}

func (p OnlineCatalogue) Digest() (Digest, error) {
	js, err := p.Encode()
	if err != nil {
		return Digest{}, err
	}
	return sha256.Sum256(js), nil
}

func DecodeOnlineCatalogue(js json.RawMessage) (OnlineCatalogue, error) {
	if len(js) > MaxOnlineObjectBytes {
		return OnlineCatalogue{}, fmt.Errorf("%w: online catalogue exceeds %d bytes", ErrInvalid, MaxOnlineObjectBytes)
	}
	var p OnlineCatalogue
	err := decodePayload("online catalogue", js, func(m *members) error {
		validationClosed(m, "schema", "service_id", "entries")
		p.Schema = m.nat("schema", true)
		p.ServiceID = m.id("service_id")
		p.Entries = readScopedObjects(m, "entries", func(b *members) OnlineCatalogueEntry {
			validationClosed(b, "name", "revision", "descriptor_sha256", "descriptor")
			e := OnlineCatalogueEntry{Name: b.text("name"), Revision: b.nat("revision", true), DescriptorSHA256: b.digest("descriptor_sha256")}
			e.Descriptor, _ = b.get("descriptor", true)
			return e
		})
		return nil
	})
	if err == nil {
		_, err = p.canonicalize()
	}
	if err != nil {
		return OnlineCatalogue{}, err
	}
	return p, nil
}

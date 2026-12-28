package ledger

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"uuid"
)

// F3-164, version 1 (D212). Each effect is also its command's receipt.
const (
	TypeRuntimeCommandRequested = "runtime.command_requested"
	TypeRuntimeCommandReturning = "runtime.command_returning"
	TypeRuntimeCommandEnded     = "runtime.command_ended"

	// MaxCommandObjectBytes bounds each private manifest or results object.
	MaxCommandObjectBytes = 1 << 20
)

// ErrUnsupportedCommand stops consumption at a well-formed but unfamiliar
// command operation, kind, containment, outcome, closure, cleanup or state.
var ErrUnsupportedCommand = errors.New("ledger: unsupported command")

type CommandLimits struct {
	WallMS      int64 `json:"wall_ms"`
	UserCPUMS   int64 `json:"user_cpu_ms"`
	CPUPercent  int64 `json:"cpu_percent"`
	CommitBytes int64 `json:"commit_bytes"`
	Processes   int64 `json:"processes"`
	OutputBytes int64 `json:"output_bytes"`
}

type CommandRunArguments struct {
	ToolID          uuid.UUID     `json:"tool_id"`
	StartedSequence int64         `json:"started_sequence"`
	RequestSHA256   Digest        `json:"request_sha256"`
	CommandGrantID  uuid.UUID     `json:"command_grant_id"`
	ReadGrantID     uuid.UUID     `json:"read_grant_id"`
	NetworkGrantID  uuid.UUID     `json:"network_grant_id,omitzero"`
	WebGrantID      uuid.UUID     `json:"web_grant_id,omitzero"`
	WorkspaceID     uuid.UUID     `json:"workspace_id"`
	Kind            string        `json:"kind"`
	Path            string        `json:"path,omitempty"`
	Containment     string        `json:"containment"`
	Image           string        `json:"image"`
	Limits          CommandLimits `json:"limits"`
}

type CommandReturnArguments struct {
	RequestSequence int64     `json:"request_sequence"`
	ExitCode        int64     `json:"exit_code"`
	Manifest        ObjectRef `json:"manifest"`
}

type CommandEndArguments struct {
	RequestSequence int64      `json:"request_sequence"`
	Outcome         string     `json:"outcome"`
	Reason          string     `json:"reason,omitempty"`
	ExitCode        *int64     `json:"exit_code,omitempty"` // nil is distinct from exit 0.
	Closure         string     `json:"closure"`
	Cleanup         string     `json:"cleanup"`
	ElapsedMS       int64      `json:"elapsed_ms"`
	Results         *ObjectRef `json:"results,omitempty"`
}

// CommandSubmission is the canonical schema-18 preimage. Arguments is a
// CommandRunArguments, CommandReturnArguments or CommandEndArguments value.
type CommandSubmission struct {
	Schema    int64     `json:"schema"`
	Actor     string    `json:"actor"`
	Origin    Origin    `json:"origin"`
	TurnID    uuid.UUID `json:"turn_id"`
	Operation string    `json:"operation"`
	Arguments any       `json:"arguments"`
}

type RuntimeCommandRequested struct {
	CommandID        uuid.UUID         `json:"command_id"`
	SubmissionSHA256 Digest            `json:"submission_sha256"`
	Submission       CommandSubmission `json:"submission"`
}

type RuntimeCommandReturning RuntimeCommandRequested
type RuntimeCommandEnded RuntimeCommandRequested

// CommandManifest and CommandResults are agent-private objects, not records.
type CommandManifest struct {
	Schema  int64               `json:"schema"`
	Entries []FolderChangeEntry `json:"entries"`
}

type CommandResults struct {
	Schema  int64                `json:"schema"`
	Entries []CommandResultEntry `json:"entries"`
}

type CommandResultEntry struct {
	Path    string `json:"path"`
	State   string `json:"state"`
	Cause   string `json:"cause,omitempty"`
	Receipt int64  `json:"receipt,omitzero"` // Sequence of the folder result, if any.
}

func validCommandObject(ref ObjectRef) bool {
	return validObject(ref) && ref.Bytes > 0 && ref.Bytes <= MaxCommandObjectBytes
}

func (p CommandSubmission) check() error {
	if p.Schema != 18 || !validOrigin(p.Origin) || !isV7(p.TurnID) || p.Actor != "agent" && p.Actor != "core" ||
		!validPath(p.Operation) || len(p.Operation) > 64 {
		return errors.New("invalid command submission")
	}
	switch p.Operation {
	case "command.run":
		a, ok := p.Arguments.(CommandRunArguments)
		if !ok || p.Actor != "agent" || !isV7(a.ToolID) || a.StartedSequence < 1 || a.RequestSHA256 == (Digest{}) ||
			!isV7(a.CommandGrantID) || !isV7(a.ReadGrantID) || !isV7(a.WorkspaceID) ||
			a.NetworkGrantID != (uuid.UUID{}) && !isV7(a.NetworkGrantID) || a.WebGrantID != (uuid.UUID{}) && !isV7(a.WebGrantID) ||
			!scopedToken(a.Kind) || !scopedToken(a.Containment) || !ValidResourcePath(a.Path) || checkWindowsPath(a.Image) != nil {
			return errors.New("invalid command request")
		}
		l := a.Limits
		if l.WallMS < 1 || l.UserCPUMS < 1 || l.CPUPercent < 1 || l.CPUPercent > 100 || l.CommitBytes < 1 || l.Processes < 1 || l.OutputBytes < 1 {
			return errors.New("invalid command limits")
		}
		// The grant join, including presence by containment, belongs to replay.
		if a.Kind != "workspace" && a.Kind != "folder" || a.Containment != "appcontainer" && a.Containment != "restricted_token" {
			return ErrUnsupportedCommand
		}
	case "command.return":
		a, ok := p.Arguments.(CommandReturnArguments)
		if !ok || p.Actor != "core" || a.RequestSequence < 1 || a.ExitCode < 0 || a.ExitCode > math.MaxUint32 || !validCommandObject(a.Manifest) {
			return errors.New("invalid command return")
		}
	case "command.end":
		a, ok := p.Arguments.(CommandEndArguments)
		if !ok || p.Actor != "core" || a.RequestSequence < 1 || !scopedToken(a.Outcome) || a.Reason != "" && !scopedToken(a.Reason) ||
			a.ExitCode != nil && (*a.ExitCode < 0 || *a.ExitCode > math.MaxUint32) || !scopedToken(a.Closure) || !scopedToken(a.Cleanup) ||
			a.ElapsedMS < 0 || a.Results != nil && !validCommandObject(*a.Results) {
			return errors.New("invalid command ending")
		}
		if a.Outcome != "exited" && a.Outcome != "stopped" && a.Outcome != "unknown" && a.Outcome != "not_started" ||
			a.Closure != "closed" && a.Closure != "unconfirmed" && a.Closure != "not_started" ||
			a.Cleanup != "removed" && a.Cleanup != "pending" && a.Cleanup != "retained" {
			return ErrUnsupportedCommand
		}
	default:
		return ErrUnsupportedCommand
	}
	return nil
}

func readCommandRun(m *members) CommandRunArguments {
	validationClosed(m, "tool_id", "started_sequence", "request_sha256", "command_grant_id", "read_grant_id",
		"network_grant_id", "web_grant_id", "workspace_id", "kind", "path", "containment", "image", "limits")
	a := CommandRunArguments{
		ToolID: m.id("tool_id"), StartedSequence: m.nat("started_sequence", true), RequestSHA256: m.digest("request_sha256"),
		CommandGrantID: m.id("command_grant_id"), ReadGrantID: m.id("read_grant_id"), WorkspaceID: m.id("workspace_id"),
		Kind: m.text("kind"), Containment: m.text("containment"), Image: m.text("image"),
	}
	a.NetworkGrantID, _ = m.optionalID("network_grant_id")
	a.WebGrantID, _ = m.optionalID("web_grant_id")
	a.Path, _ = m.optionalText("path")
	a.Limits = graphObject(m, "limits", func(b *members) CommandLimits {
		validationClosed(b, "wall_ms", "user_cpu_ms", "cpu_percent", "commit_bytes", "processes", "output_bytes")
		return CommandLimits{b.nat("wall_ms", true), b.nat("user_cpu_ms", true), b.nat("cpu_percent", true),
			b.nat("commit_bytes", true), b.nat("processes", true), b.nat("output_bytes", true)}
	})
	return a
}

func readCommandObject(m *members) ObjectRef {
	validationClosed(m, "sha256", "bytes")
	return readObject(m)
}

func readCommandSubmission(m *members) CommandSubmission {
	validationClosed(m, "schema", "actor", "origin", "turn_id", "operation", "arguments")
	p := CommandSubmission{Schema: m.nat("schema", true), Actor: m.text("actor"), TurnID: m.id("turn_id"), Operation: m.text("operation")}
	p.Origin = graphObject(m, "origin", func(b *members) Origin {
		validationClosed(b, "agent_id", "session_id", "context_id")
		return readOrigin(b)
	})
	p.Arguments = graphObject(m, "arguments", func(b *members) any {
		switch p.Operation {
		case "command.run":
			return readCommandRun(b)
		case "command.return":
			validationClosed(b, "request_sequence", "exit_code", "manifest")
			return CommandReturnArguments{b.nat("request_sequence", true), b.nat("exit_code", true), graphObject(b, "manifest", readCommandObject)}
		case "command.end":
			validationClosed(b, "request_sequence", "outcome", "reason", "exit_code", "closure", "cleanup", "elapsed_ms", "results")
			a := CommandEndArguments{RequestSequence: b.nat("request_sequence", true), Outcome: b.text("outcome"),
				ExitCode: optionalScopedNat(b, "exit_code"), Closure: b.text("closure"), Cleanup: b.text("cleanup"),
				ElapsedMS: b.nat("elapsed_ms", true), Results: optionalObject(b, "results", readCommandObject)}
			a.Reason, _ = b.optionalText("reason")
			return a
		default:
			return nil // A future operation defines its own arguments.
		}
	})
	return p
}

// Use F0's strict payload codec at the record or object bound. Malformed
// members precede unsupported vocabulary, which is never ErrInvalid.
func encodeCommandPayload(typ string, limit int, p any, invalid error) (json.RawMessage, error) {
	if errors.Is(invalid, ErrUnsupportedCommand) {
		return nil, ErrUnsupportedCommand
	}
	js, err := encodePayload(typ, p, invalid)
	if len(js) > limit {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalid, typ, limit)
	}
	return js, err
}

func decodeCommandPayload(typ string, limit int, js json.RawMessage, decode func(*members) error) error {
	if len(js) > limit {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalid, typ, limit)
	}
	err := decodePayload(typ, js, decode)
	if errors.Is(err, ErrUnsupportedCommand) {
		return ErrUnsupportedCommand
	}
	return err
}

func (p CommandSubmission) Encode() (json.RawMessage, error) {
	return encodeCommandPayload("schema-18 submission", MaxScopedPayloadBytes, p, p.check())
}

// Digest covers only the compact schema-18 submission.
func (p CommandSubmission) Digest() (Digest, error) {
	js, err := p.Encode()
	if err != nil {
		return Digest{}, err
	}
	return Digest(sha256.Sum256(js)), nil
}

func DecodeCommandSubmission(js json.RawMessage) (CommandSubmission, error) {
	var p CommandSubmission
	err := decodeCommandPayload("schema-18 submission", MaxScopedPayloadBytes, js, func(m *members) error {
		p = readCommandSubmission(m)
		return p.check()
	})
	if err != nil {
		return CommandSubmission{}, err
	}
	return p, nil
}

func (p RuntimeCommandRequested) check(operation string) error {
	if !isV7(p.CommandID) || p.SubmissionSHA256 == (Digest{}) {
		return errors.New("invalid command ID or digest")
	}
	digest, err := p.Submission.Digest()
	if err != nil {
		return err
	}
	if p.Submission.Operation != operation || p.SubmissionSHA256 != digest {
		return errors.New("command record type or digest differs from submission")
	}
	return nil
}

func (p RuntimeCommandRequested) Encode() (json.RawMessage, error) {
	return encodeCommandPayload(TypeRuntimeCommandRequested, MaxScopedPayloadBytes, p, p.check("command.run"))
}

func (p RuntimeCommandReturning) Encode() (json.RawMessage, error) {
	return encodeCommandPayload(TypeRuntimeCommandReturning, MaxScopedPayloadBytes, p, RuntimeCommandRequested(p).check("command.return"))
}

func (p RuntimeCommandEnded) Encode() (json.RawMessage, error) {
	return encodeCommandPayload(TypeRuntimeCommandEnded, MaxScopedPayloadBytes, p, RuntimeCommandRequested(p).check("command.end"))
}

func decodeCommandRecord(typ, operation string, js json.RawMessage) (RuntimeCommandRequested, error) {
	var p RuntimeCommandRequested
	err := decodeCommandPayload(typ, MaxScopedPayloadBytes, js, func(m *members) error {
		validationClosed(m, "command_id", "submission_sha256", "submission")
		p.CommandID = m.id("command_id")
		p.SubmissionSHA256 = m.digest("submission_sha256")
		p.Submission = graphObject(m, "submission", readCommandSubmission)
		return p.check(operation)
	})
	if err != nil {
		return RuntimeCommandRequested{}, err
	}
	return p, nil
}

func DecodeRuntimeCommandRequested(js json.RawMessage) (RuntimeCommandRequested, error) {
	return decodeCommandRecord(TypeRuntimeCommandRequested, "command.run", js)
}

func DecodeRuntimeCommandReturning(js json.RawMessage) (RuntimeCommandReturning, error) {
	p, err := decodeCommandRecord(TypeRuntimeCommandReturning, "command.return", js)
	return RuntimeCommandReturning(p), err
}

func DecodeRuntimeCommandEnded(js json.RawMessage) (RuntimeCommandEnded, error) {
	p, err := decodeCommandRecord(TypeRuntimeCommandEnded, "command.end", js)
	return RuntimeCommandEnded(p), err
}

func (p CommandManifest) check() error {
	if p.Schema != 1 || len(p.Entries) < 1 || len(p.Entries) > 512 {
		return errors.New("invalid command manifest schema or count")
	}
	err := checkFolderEntryStates(p.Entries)
	if errors.Is(err, ErrUnsupportedFolderChange) {
		return ErrUnsupportedCommand
	}
	return err
}

func (p CommandManifest) Encode() (json.RawMessage, error) {
	return encodeCommandPayload("command manifest", MaxCommandObjectBytes, p, p.check())
}

func DecodeCommandManifest(js json.RawMessage) (CommandManifest, error) {
	var p CommandManifest
	err := decodeCommandPayload("command manifest", MaxCommandObjectBytes, js, func(m *members) error {
		validationClosed(m, "schema", "entries")
		p = CommandManifest{m.nat("schema", true), readScopedObjects(m, "entries", readFolderEntry)}
		return p.check()
	})
	if err != nil {
		return CommandManifest{}, err
	}
	return p, nil
}

func (p CommandResults) check() error {
	if p.Schema != 1 || len(p.Entries) < 1 || len(p.Entries) > 512 {
		return errors.New("invalid command results schema or count")
	}
	var unsupported error
	for i, e := range p.Entries {
		if e.Path == "" || !ValidResourcePath(e.Path) || i > 0 && p.Entries[i-1].Path >= e.Path ||
			!scopedToken(e.State) || e.Cause != "" && !scopedToken(e.Cause) || e.Receipt < 0 {
			return errors.New("invalid or unsorted command result entry")
		}
		if e.State != "applied" && e.State != "not_applied" && e.State != "unknown" {
			unsupported = ErrUnsupportedCommand
		}
	}
	return unsupported
}

func (p CommandResults) Encode() (json.RawMessage, error) {
	return encodeCommandPayload("command results", MaxCommandObjectBytes, p, p.check())
}

func DecodeCommandResults(js json.RawMessage) (CommandResults, error) {
	var p CommandResults
	err := decodeCommandPayload("command results", MaxCommandObjectBytes, js, func(m *members) error {
		validationClosed(m, "schema", "entries")
		p.Schema = m.nat("schema", true)
		p.Entries = readScopedObjects(m, "entries", func(b *members) CommandResultEntry {
			validationClosed(b, "path", "state", "cause", "receipt")
			e := CommandResultEntry{Path: b.text("path"), State: b.text("state")}
			e.Cause, _ = b.optionalText("cause")
			e.Receipt, _ = b.optionalNat("receipt")
			return e
		})
		return p.check()
	})
	if err != nil {
		return CommandResults{}, err
	}
	return p, nil
}

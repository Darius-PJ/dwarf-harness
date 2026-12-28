package ledger

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"uuid"
)

// F3-163, version 1 (D211). Each effect is also its command's receipt.
const (
	TypeRuntimeFolderChangeIntended = "runtime.folder_change_intended"
	TypeRuntimeFolderChangeResult   = "runtime.folder_change_result"
)

// ErrUnsupportedFolderChange stops consumption at a well-formed but
// unfamiliar operation, file state or outcome. It is not ErrInvalid.
var ErrUnsupportedFolderChange = errors.New("ledger: unsupported folder change")

// FolderFileState has a digest and length exactly for state file. The
// length can be zero. ObjectRef describes bytes, not a body reference.
type FolderFileState struct {
	State string `json:"state"`
	*ObjectRef
}

type FolderChangeEntry struct {
	Path   string          `json:"path"`
	Before FolderFileState `json:"before"`
	After  FolderFileState `json:"after"`
}

type FolderIntentArguments struct {
	FolderID        uuid.UUID           `json:"folder_id"`
	GrantID         uuid.UUID           `json:"grant_id,omitzero"`
	ToolID          uuid.UUID           `json:"tool_id,omitzero"`
	StartedSequence int64               `json:"started_sequence,omitzero"`
	RequestSHA256   Digest              `json:"request_sha256,omitzero"`
	RestoreOf       int64               `json:"restore_of,omitzero"`
	Entries         []FolderChangeEntry `json:"entries"`
}

type FolderResultArguments struct {
	IntentSequence int64  `json:"intent_sequence"`
	Outcome        string `json:"outcome"`
	Reason         string `json:"reason,omitempty"`
}

// FolderChangeSubmission is the canonical schema-17 preimage. Arguments
// is a FolderIntentArguments value, or FolderResultArguments for folder.finish.
type FolderChangeSubmission struct {
	Schema    int64     `json:"schema"`
	Actor     string    `json:"actor"`
	Origin    Origin    `json:"origin"`
	TurnID    uuid.UUID `json:"turn_id,omitzero"`
	Operation string    `json:"operation"`
	Arguments any       `json:"arguments"`
}

type RuntimeFolderChangeIntended struct {
	CommandID        uuid.UUID              `json:"command_id"`
	SubmissionSHA256 Digest                 `json:"submission_sha256"`
	Submission       FolderChangeSubmission `json:"submission"`
}

type RuntimeFolderChangeResult RuntimeFolderChangeIntended

func (s FolderFileState) check() error {
	switch s.State {
	case "absent":
		if s.ObjectRef != nil {
			return errors.New("absent file has content metadata")
		}
	case "file":
		if s.ObjectRef == nil || !validObject(*s.ObjectRef) {
			return errors.New("invalid file digest or length")
		}
	default:
		if !scopedToken(s.State) {
			return errors.New("invalid folder file state")
		}
		return ErrUnsupportedFolderChange
	}
	return nil
}

// Both an intent and a command manifest use these paths and file states.
func checkFolderEntryStates(entries []FolderChangeEntry) error {
	var unsupported error
	for i, e := range entries {
		if e.Path == "" || !ValidResourcePath(e.Path) || i > 0 && entries[i-1].Path >= e.Path {
			return errors.New("invalid or unsorted folder path")
		}
		for _, state := range []FolderFileState{e.Before, e.After} {
			if err := state.check(); err != nil {
				if err != ErrUnsupportedFolderChange {
					return err
				}
				unsupported = err
			}
		}
	}
	return unsupported
}

func checkFolderEntries(op string, entries []FolderChangeEntry) error {
	if len(entries) < 1 || len(entries) > 2 {
		return errors.New("invalid folder entry count")
	}
	if err := checkFolderEntryStates(entries); err != nil {
		return err
	}
	if len(entries) == 2 {
		// Byte sorting can put the destination before the source.
		from, to := entries[0], entries[1]
		if from.Before.State == "absent" {
			from, to = to, from
		}
		if (op == "folder.rename" || op == "folder.restore") &&
			from.Before.State == "file" && from.After.State == "absent" &&
			to.Before.State == "absent" && to.After.State == "file" && *from.Before.ObjectRef == *to.After.ObjectRef {
			return nil
		}
	} else {
		before, after := entries[0].Before.State == "file", entries[0].After.State == "file"
		switch op {
		case "folder.write":
			if after {
				return nil
			}
		case "folder.edit":
			if before && after {
				return nil
			}
		case "folder.delete":
			if before && !after {
				return nil
			}
		case "folder.restore", "folder.command_change":
			if before || after {
				return nil
			}
		}
	}
	return errors.New("folder entries do not match operation")
}

func (p FolderChangeSubmission) check() error {
	if p.Schema != 17 || !validOrigin(p.Origin) || p.TurnID != (uuid.UUID{}) && !isV7(p.TurnID) ||
		!validPath(p.Operation) || len(p.Operation) > 64 || p.Actor != "agent" && p.Actor != "owner" && p.Actor != "core" {
		return errors.New("invalid folder submission")
	}
	switch p.Operation {
	case "folder.write", "folder.edit", "folder.rename", "folder.delete", "folder.restore", "folder.command_change":
		a, ok := p.Arguments.(FolderIntentArguments)
		if !ok || !isV7(a.FolderID) {
			return errors.New("invalid folder intent arguments")
		}
		if p.Operation == "folder.restore" {
			if p.Actor != "owner" || p.TurnID != (uuid.UUID{}) || a.RestoreOf < 1 || a.GrantID != (uuid.UUID{}) ||
				a.ToolID != (uuid.UUID{}) || a.StartedSequence != 0 || a.RequestSHA256 != (Digest{}) {
				return errors.New("invalid owner restore binding")
			}
		} else if p.Actor != "agent" || !isV7(p.TurnID) || !isV7(a.GrantID) || !isV7(a.ToolID) ||
			a.StartedSequence < 1 || a.RequestSHA256 == (Digest{}) || a.RestoreOf != 0 {
			return errors.New("invalid agent folder change binding")
		}
		return checkFolderEntries(p.Operation, a.Entries)
	case "folder.finish":
		a, ok := p.Arguments.(FolderResultArguments)
		if !ok || p.Actor != "core" || a.IntentSequence < 1 || !scopedToken(a.Outcome) || a.Reason != "" && !scopedToken(a.Reason) {
			return errors.New("invalid folder result")
		}
		if a.Outcome != "applied" && a.Outcome != "not_applied" && a.Outcome != "unknown" {
			return ErrUnsupportedFolderChange
		}
		return nil
	default:
		return ErrUnsupportedFolderChange
	}
}

func readFolderFileState(m *members) FolderFileState {
	s := FolderFileState{State: m.text("state")}
	switch s.State {
	case "absent":
		validationClosed(m, "state")
	case "file":
		validationClosed(m, "state", "sha256", "bytes")
		ref := readObject(m)
		s.ObjectRef = &ref
	}
	return s
}

func readFolderIntent(m *members) FolderIntentArguments {
	validationClosed(m, "folder_id", "grant_id", "tool_id", "started_sequence", "request_sha256", "restore_of", "entries")
	a := FolderIntentArguments{FolderID: m.id("folder_id")}
	a.GrantID, _ = m.optionalID("grant_id")
	a.ToolID, _ = m.optionalID("tool_id")
	a.StartedSequence, _ = m.optionalNat("started_sequence")
	a.RequestSHA256, _ = m.optionalDigest("request_sha256")
	a.RestoreOf, _ = m.optionalNat("restore_of")
	a.Entries = readScopedObjects(m, "entries", readFolderEntry)
	return a
}

func readFolderEntry(m *members) FolderChangeEntry {
	validationClosed(m, "path", "before", "after")
	return FolderChangeEntry{m.text("path"), graphObject(m, "before", readFolderFileState), graphObject(m, "after", readFolderFileState)}
}

func readFolderChangeSubmission(m *members) FolderChangeSubmission {
	validationClosed(m, "schema", "actor", "origin", "turn_id", "operation", "arguments")
	p := FolderChangeSubmission{Schema: m.nat("schema", true), Actor: m.text("actor"), Operation: m.text("operation")}
	p.Origin = graphObject(m, "origin", func(b *members) Origin {
		validationClosed(b, "agent_id", "session_id", "context_id")
		return readOrigin(b)
	})
	p.TurnID, _ = m.optionalID("turn_id")
	p.Arguments = graphObject(m, "arguments", func(b *members) any {
		switch p.Operation {
		case "folder.write", "folder.edit", "folder.rename", "folder.delete", "folder.restore", "folder.command_change":
			return readFolderIntent(b)
		case "folder.finish":
			validationClosed(b, "intent_sequence", "outcome", "reason")
			a := FolderResultArguments{IntentSequence: b.nat("intent_sequence", true), Outcome: b.text("outcome")}
			a.Reason, _ = b.optionalText("reason")
			return a
		default:
			return nil // A future operation defines its own arguments.
		}
	})
	return p
}

// Preserve the unsupported sentinel without the scoped codec's ErrInvalid
// wrapper. Structural errors still take precedence over vocabulary checks.
func encodeFolderPayload(typ string, p any, invalid error) (json.RawMessage, error) {
	if errors.Is(invalid, ErrUnsupportedFolderChange) {
		return nil, ErrUnsupportedFolderChange
	}
	return encodeScopedPayload(typ, p, invalid)
}

func decodeFolderPayload(typ string, js json.RawMessage, decode func(*members) error) error {
	err := decodeScopedPayload(typ, js, decode)
	if errors.Is(err, ErrUnsupportedFolderChange) {
		return ErrUnsupportedFolderChange
	}
	return err
}

func (p FolderChangeSubmission) Encode() (json.RawMessage, error) {
	return encodeFolderPayload("schema-17 submission", p, p.check())
}

// Digest covers only the compact schema-17 submission.
func (p FolderChangeSubmission) Digest() (Digest, error) {
	js, err := p.Encode()
	if err != nil {
		return Digest{}, err
	}
	return Digest(sha256.Sum256(js)), nil
}

func DecodeFolderChangeSubmission(js json.RawMessage) (FolderChangeSubmission, error) {
	var p FolderChangeSubmission
	err := decodeFolderPayload("schema-17 submission", js, func(m *members) error {
		p = readFolderChangeSubmission(m)
		return p.check()
	})
	if err != nil {
		return FolderChangeSubmission{}, err
	}
	return p, nil
}

func (p RuntimeFolderChangeIntended) check(typ string) error {
	if !isV7(p.CommandID) || p.SubmissionSHA256 == (Digest{}) {
		return errors.New("invalid folder command or digest")
	}
	digest, err := p.Submission.Digest()
	if err != nil {
		return err
	}
	if (typ == TypeRuntimeFolderChangeResult) != (p.Submission.Operation == "folder.finish") || p.SubmissionSHA256 != digest {
		return errors.New("folder record type or digest differs from submission")
	}
	return nil
}

func (p RuntimeFolderChangeIntended) Encode() (json.RawMessage, error) {
	return encodeFolderPayload(TypeRuntimeFolderChangeIntended, p, p.check(TypeRuntimeFolderChangeIntended))
}

func (p RuntimeFolderChangeResult) Encode() (json.RawMessage, error) {
	return encodeFolderPayload(TypeRuntimeFolderChangeResult, p, RuntimeFolderChangeIntended(p).check(TypeRuntimeFolderChangeResult))
}

func decodeFolderChange(typ string, js json.RawMessage) (RuntimeFolderChangeIntended, error) {
	var p RuntimeFolderChangeIntended
	err := decodeFolderPayload(typ, js, func(m *members) error {
		validationClosed(m, "command_id", "submission_sha256", "submission")
		p.CommandID = m.id("command_id")
		p.SubmissionSHA256 = m.digest("submission_sha256")
		p.Submission = graphObject(m, "submission", readFolderChangeSubmission)
		return p.check(typ)
	})
	if err != nil {
		return RuntimeFolderChangeIntended{}, err
	}
	return p, nil
}

func DecodeRuntimeFolderChangeIntended(js json.RawMessage) (RuntimeFolderChangeIntended, error) {
	return decodeFolderChange(TypeRuntimeFolderChangeIntended, js)
}

func DecodeRuntimeFolderChangeResult(js json.RawMessage) (RuntimeFolderChangeResult, error) {
	p, err := decodeFolderChange(TypeRuntimeFolderChangeResult, js)
	return RuntimeFolderChangeResult(p), err
}

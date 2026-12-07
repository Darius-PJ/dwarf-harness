package ledger

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"uuid"
)

// F2-20 is proposed for freeze (D125). Availability adds no producer or gate.
const (
	TypePromotionReceipt      = "workspace.promotion_receipt"
	PromotionSubmissionSchema = 13
	MaxPromotionPayloadBytes  = 65_536
)

// PromotionSubmission is the schema-13 preimage, proposed for freeze (D125).
// Expected is absent or the origin's context target; nothing is normalized.
type PromotionSubmission struct {
	Schema    int64                    `json:"schema"`
	Actor     string                   `json:"actor"`
	Origin    Origin                   `json:"origin"`
	Operation string                   `json:"operation"`
	Expected  *LauncherTarget          `json:"expected,omitempty"`
	Arguments LauncherPromotionRequest `json:"arguments"`
}

func (p PromotionSubmission) check() error {
	if p.Schema != PromotionSubmissionSchema || p.Actor != "owner" || !validOrigin(p.Origin) || p.Operation != "promotion.request" {
		return errors.New("invalid promotion submission header")
	}
	if p.Expected != nil && (!p.Expected.valid() || p.Expected.Kind != "context" || p.Expected.ID != p.Origin.ContextID) {
		return errors.New("invalid promotion expected context")
	}
	a := p.Arguments
	if !isV7(a.WorkspaceID) || (a.Head != (uuid.UUID{}) && !isV7(a.Head)) || (a.RestartFrom != (uuid.UUID{}) && !isV7(a.RestartFrom)) {
		return errors.New("invalid promotion request arguments")
	}
	return nil
}

func (p PromotionSubmission) Encode() (json.RawMessage, error) {
	return encodePromotionPayload("promotion submission", p, p.check())
}

func DecodePromotionSubmission(js json.RawMessage) (PromotionSubmission, error) {
	var p PromotionSubmission
	err := decodePromotionPayload("promotion submission", js, func(m *members) error {
		p = readPromotionSubmission(m)
		_, err := p.Encode()
		return err
	})
	if err != nil {
		return PromotionSubmission{}, err
	}
	return p, nil
}

func readPromotionSubmission(m *members) PromotionSubmission {
	validationClosed(m, "schema", "actor", "origin", "operation", "expected", "arguments")
	return PromotionSubmission{
		Schema: m.nat("schema", true), Actor: m.text("actor"),
		Origin: graphObject(m, "origin", func(o *members) Origin {
			validationClosed(o, "agent_id", "session_id", "context_id")
			return readOrigin(o)
		}),
		Operation: m.text("operation"),
		Expected: optionalObject(m, "expected", func(e *members) LauncherTarget {
			validationClosed(e, "kind", "id", "revision")
			return readLauncherTarget(e)
		}),
		Arguments: graphObject(m, "arguments", func(a *members) LauncherPromotionRequest {
			validationClosed(a, "workspace_id", "head", "restart_from")
			p := LauncherPromotionRequest{WorkspaceID: a.id("workspace_id"), Head: readPromotionHead(a)}
			p.RestartFrom, _ = a.optionalID("restart_from")
			return p
		}),
	}
}

// PromotionReceipt is the admission receipt, proposed for freeze (D125).
// Its effect sequence names the group's workspace.promotion_admitted.
type PromotionReceipt struct {
	CommandID        uuid.UUID           `json:"command_id"`
	SubmissionSHA256 Digest              `json:"submission_sha256"`
	Submission       PromotionSubmission `json:"submission"`
	Outcome          string              `json:"outcome"`
	RequestID        uuid.UUID           `json:"request_id"`
	EffectSequence   int64               `json:"effect_sequence"`
}

func (p PromotionReceipt) check() error {
	js, err := p.Submission.Encode()
	if err != nil {
		return err
	}
	if !isV7(p.CommandID) || p.RequestID != p.CommandID || p.SubmissionSHA256 != Digest(sha256.Sum256(js)) || p.Outcome != "admitted" || p.EffectSequence <= 0 {
		return errors.New("promotion receipt differs from its submission or command")
	}
	return nil
}

func (p PromotionReceipt) Encode() (json.RawMessage, error) {
	return encodePromotionPayload(TypePromotionReceipt, p, p.check())
}

func DecodePromotionReceipt(js json.RawMessage) (PromotionReceipt, error) {
	var p PromotionReceipt
	err := decodePromotionPayload(TypePromotionReceipt, js, func(m *members) error {
		validationClosed(m, "command_id", "submission_sha256", "submission", "outcome", "request_id", "effect_sequence")
		p = PromotionReceipt{CommandID: m.id("command_id"), SubmissionSHA256: m.digest("submission_sha256"), Submission: graphObject(m, "submission", readPromotionSubmission), Outcome: m.text("outcome"), RequestID: m.id("request_id"), EffectSequence: m.nat("effect_sequence", true)}
		_, err := p.Encode()
		return err
	})
	if err != nil {
		return PromotionReceipt{}, err
	}
	return p, nil
}

func encodePromotionPayload(typ string, p any, invalid error) (json.RawMessage, error) {
	js, err := encodePayload(typ, p, invalid)
	if err == nil && len(js) > MaxPromotionPayloadBytes {
		err = fmt.Errorf("%w: promotion payload exceeds cap", ErrInvalid)
	}
	if err != nil {
		return nil, err
	}
	return js, nil
}

func decodePromotionPayload(typ string, js json.RawMessage, decode func(*members) error) error {
	if len(js) > MaxPromotionPayloadBytes {
		return fmt.Errorf("%w: promotion payload exceeds cap", ErrInvalid)
	}
	return decodePayload(typ, js, decode)
}

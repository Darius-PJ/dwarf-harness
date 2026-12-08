package ledger

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"uuid"
)

// MidTurnSubmission is schema 14, proposed for freeze (D125).
// Arguments is the matching typed effect, with expected_version only here.
type MidTurnSubmission struct {
	Schema          int64     `json:"schema"`
	Actor           string    `json:"actor"`
	Origin          Origin    `json:"origin"`
	TurnID          uuid.UUID `json:"turn_id"`
	Operation       string    `json:"operation"`
	ExpectedVersion int64     `json:"expected_version"`
	Arguments       any       `json:"arguments"`
}

type MidTurnRunArguments ValidationMidTurnRequested
type MidTurnCaptureArguments ValidationMidTurnCaptured
type MidTurnStartArguments ValidationMidTurnCheckStarted
type MidTurnFinishArguments ValidationMidTurnCheckFinished

type MidTurnEndArguments struct {
	RunID             uuid.UUID `json:"run_id"`
	Outcome           string    `json:"outcome"`
	Reason            string    `json:"reason"`
	CapturedSequence  int64     `json:"captured_sequence,omitempty"`
	FinishedSequences []int64   `json:"finished_sequences"`
	NotRunCheckIDs    []string  `json:"not_run_check_ids"`
	ResourceState     string    `json:"resource_state"`
	ChargedMS         int64     `json:"charged_ms"`
	ElapsedNS         *int64    `json:"elapsed_ns,omitempty"`
}

func (a MidTurnEndArguments) ending(version int64) ValidationMidTurnEnded {
	return ValidationMidTurnEnded{RunID: a.RunID, ExpectedVersion: version, Outcome: a.Outcome, Reason: a.Reason, CapturedSequence: a.CapturedSequence, FinishedSequences: a.FinishedSequences, NotRunCheckIDs: a.NotRunCheckIDs, ResourceState: a.ResourceState, ChargedMS: a.ChargedMS, ElapsedNS: a.ElapsedNS}
}

func (p MidTurnSubmission) check() error {
	if p.Schema != 14 || p.Actor != "core" || !validOrigin(p.Origin) || !isV7(p.TurnID) || p.ExpectedVersion < 0 || p.ExpectedVersion == math.MaxInt64 ||
		(p.Operation == "checks.run") != (p.ExpectedVersion == 0) {
		return errors.New("invalid mid-turn submission header")
	}
	valid := false
	switch a := p.Arguments.(type) {
	case MidTurnRunArguments:
		valid = p.Operation == "checks.run" && ValidationMidTurnRequested(a).check() == nil
	case MidTurnCaptureArguments:
		valid = p.Operation == "checks.capture" && ValidationMidTurnCaptured(a).check() == nil
	case MidTurnStartArguments:
		valid = p.Operation == "checks.start" && ValidationMidTurnCheckStarted(a).check() == nil
	case MidTurnFinishArguments:
		valid = p.Operation == "checks.finish" && ValidationMidTurnCheckFinished(a).check() == nil
	case MidTurnEndArguments:
		valid = p.Operation == "checks.end" && a.ending(p.ExpectedVersion).check() == nil
	}
	if !valid {
		return errors.New("mid-turn operation or argument mismatch")
	}
	return nil
}

func (p MidTurnSubmission) Encode() (json.RawMessage, error) {
	return encodeMidTurnPayload("schema-14 submission", p, p.check())
}

func readMidTurnSubmission(m *members) MidTurnSubmission {
	validationClosed(m, "schema", "actor", "origin", "turn_id", "operation", "expected_version", "arguments")
	p := MidTurnSubmission{Schema: m.nat("schema", true), Actor: m.text("actor"), Origin: graphObject(m, "origin", func(b *members) Origin {
		validationClosed(b, "agent_id", "session_id", "context_id")
		return readOrigin(b)
	}), TurnID: m.id("turn_id"), Operation: m.text("operation"), ExpectedVersion: m.nat("expected_version", true)}
	p.Arguments = graphObject(m, "arguments", func(b *members) any {
		switch p.Operation {
		case "checks.run":
			return MidTurnRunArguments(readMidTurnRequested(b))
		case "checks.capture":
			return MidTurnCaptureArguments(readMidTurnCaptured(b))
		case "checks.start":
			return MidTurnStartArguments(readMidTurnCheckStarted(b))
		case "checks.finish":
			return MidTurnFinishArguments(readMidTurnCheckFinished(b))
		case "checks.end":
			validationClosed(b, "run_id", "outcome", "reason", "captured_sequence", "finished_sequences", "not_run_check_ids", "resource_state", "charged_ms", "elapsed_ns")
			return readMidTurnEndArguments(b)
		default:
			b.err = errors.New("unknown mid-turn operation")
			return nil
		}
	})
	return p
}

func DecodeMidTurnSubmission(js json.RawMessage) (MidTurnSubmission, error) {
	var p MidTurnSubmission
	err := decodeMidTurnPayload("schema-14 submission", js, func(m *members) error { p = readMidTurnSubmission(m); return p.check() })
	if err != nil {
		return MidTurnSubmission{}, err
	}
	return p, nil
}

func midTurnSubmissionRun(p MidTurnSubmission) uuid.UUID {
	switch a := p.Arguments.(type) {
	case MidTurnRunArguments:
		return a.RunID
	case MidTurnCaptureArguments:
		return a.RunID
	case MidTurnStartArguments:
		return a.RunID
	case MidTurnFinishArguments:
		return a.RunID
	case MidTurnEndArguments:
		return a.RunID
	}
	return uuid.UUID{}
}

// ValidationMidTurnReceipt embeds its canonical submission, proposed for freeze (D125).
type ValidationMidTurnReceipt struct {
	CommandID        uuid.UUID         `json:"command_id"`
	SubmissionSHA256 Digest            `json:"submission_sha256"`
	Submission       MidTurnSubmission `json:"submission"`
	RunID            uuid.UUID         `json:"run_id"`
	EffectSequence   int64             `json:"effect_sequence"`
	Outcome          string            `json:"outcome"`
}

func (p ValidationMidTurnReceipt) check() error {
	js, err := p.Submission.Encode()
	if err != nil {
		return err
	}
	if !validationIDs(p.CommandID, p.RunID) || p.SubmissionSHA256 != Digest(sha256.Sum256(js)) ||
		p.RunID != midTurnSubmissionRun(p.Submission) || p.EffectSequence <= 0 || p.Outcome != "recorded" ||
		(p.Submission.Operation == "checks.run") != (p.CommandID == p.RunID) {
		return errors.New("mid-turn receipt differs from its submission")
	}
	return nil
}

func (p ValidationMidTurnReceipt) Encode() (json.RawMessage, error) {
	return encodeMidTurnPayload(TypeValidationMidTurnReceipt, p, p.check())
}

func DecodeValidationMidTurnReceipt(js json.RawMessage) (ValidationMidTurnReceipt, error) {
	var p ValidationMidTurnReceipt
	err := decodeMidTurnPayload(TypeValidationMidTurnReceipt, js, func(m *members) error {
		validationClosed(m, "command_id", "submission_sha256", "submission", "run_id", "effect_sequence", "outcome")
		p = ValidationMidTurnReceipt{CommandID: m.id("command_id"), SubmissionSHA256: m.digest("submission_sha256"), Submission: graphObject(m, "submission", readMidTurnSubmission), RunID: m.id("run_id"), EffectSequence: m.nat("effect_sequence", true), Outcome: m.text("outcome")}
		return p.check()
	})
	if err != nil {
		return ValidationMidTurnReceipt{}, err
	}
	return p, nil
}

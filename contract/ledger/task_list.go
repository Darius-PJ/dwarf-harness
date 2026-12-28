package ledger

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"uuid"
)

// F3-166 also uses TypeRuntimeCommandReceipt at version 2 (D208).
const TypeRuntimeTaskListChanged = "runtime.task_list_changed"

// TaskListLimits holds the fixed limits of one run, not remaining balances.
type TaskListLimits struct {
	MaxTurns        int64 `json:"max_turns"`
	DeadlineUTCNS   int64 `json:"deadline_utc_ns"`
	AllowanceMicros int64 `json:"allowance_micros"`
}

type RuntimeTaskListChanged struct {
	RunID           uuid.UUID      `json:"run_id"`
	ExpectedVersion int64          `json:"expected_version"`
	Version         int64          `json:"version"`
	Action          string         `json:"action"`
	State           string         `json:"state"`
	Limits          TaskListLimits `json:"limits"`
	TurnsStarted    int64          `json:"turns_started"`
	Reason          string         `json:"reason,omitempty"`
	Cause           string         `json:"cause,omitempty"`
	TaskBinding     *TaskBinding   `json:"task_binding,omitempty"`
	TurnID          uuid.UUID      `json:"turn_id,omitzero"`
	RelatedTaskID   uuid.UUID      `json:"related_task_id,omitzero"`
}

// RuntimeCommandReceiptV2 acknowledges only a schema-16 task list submission.
type RuntimeCommandReceiptV2 struct {
	CommandID        uuid.UUID          `json:"command_id"`
	SubmissionSHA256 Digest             `json:"submission_sha256"`
	Submission       TaskListSubmission `json:"submission"`
	Outcome          string             `json:"outcome"`
	EffectSequence   int64              `json:"effect_sequence"`
}

// Standalone and embedded values use the same readers and checks. The outer
// F3-15 decoder checks size and duplicate keys before reading any members.
func decodeTaskListValue[T interface{ check() error }](typ string, js json.RawMessage, read func(*members) T) (T, error) {
	var p T
	err := decodeLoopPayload(typ, js, func(m *members) error {
		p = read(m)
		return p.check()
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return p, nil
}

func (p TaskListLimits) check() error {
	if p.MaxTurns < 1 || p.DeadlineUTCNS < 1 || p.AllowanceMicros < 1 {
		return errors.New("invalid task list limits")
	}
	return nil
}

func (p TaskListLimits) Encode() (json.RawMessage, error) {
	return encodeLoopPayload("task list limits", p, p.check())
}

func readTaskListLimits(m *members) TaskListLimits {
	return TaskListLimits{m.nat("max_turns", true), m.nat("deadline_utc_ns", true), m.nat("allowance_micros", true)}
}

func DecodeTaskListLimits(js json.RawMessage) (TaskListLimits, error) {
	return decodeTaskListValue("task list limits", js, readTaskListLimits)
}

func validTaskListDetails(cause string, binding *TaskBinding, turn, related uuid.UUID) bool {
	return (cause == "" || scopedToken(cause)) && validTaskBinding(binding) &&
		(turn == (uuid.UUID{}) || isV7(turn)) && (related == (uuid.UUID{}) || isV7(related))
}

func (p RuntimeTaskListChanged) check() error {
	if !isV7(p.RunID) || !nextScopedVersion(p.ExpectedVersion, p.Version) || !scopedToken(p.Action) || !scopedToken(p.State) ||
		p.TurnsStarted < 0 || p.TurnsStarted > p.Limits.MaxTurns || p.Reason != "" && !scopedToken(p.Reason) ||
		!validTaskListDetails(p.Cause, p.TaskBinding, p.TurnID, p.RelatedTaskID) {
		return errors.New("invalid task list change")
	}
	return p.Limits.check()
}

func (p RuntimeTaskListChanged) Encode() (json.RawMessage, error) {
	return encodeLoopPayload(TypeRuntimeTaskListChanged, p, p.check())
}

func DecodeRuntimeTaskListChanged(js json.RawMessage) (RuntimeTaskListChanged, error) {
	return decodeTaskListValue(TypeRuntimeTaskListChanged, js, func(m *members) RuntimeTaskListChanged {
		p := RuntimeTaskListChanged{
			RunID: m.id("run_id"), ExpectedVersion: m.nat("expected_version", true), Version: m.nat("version", true),
			Action: m.text("action"), State: m.text("state"), Limits: graphObject(m, "limits", readTaskListLimits),
			TurnsStarted: m.nat("turns_started", true),
		}
		p.Reason, _ = m.optionalText("reason")
		p.Cause, _ = m.optionalText("cause")
		p.TaskBinding = optionalObject(m, "task_binding", readTaskBinding)
		p.TurnID, _ = m.optionalID("turn_id")
		p.RelatedTaskID, _ = m.optionalID("related_task_id")
		return p
	})
}

func (p RuntimeCommandReceiptV2) check() error {
	if !isV7(p.CommandID) || p.Outcome != "recorded" || p.EffectSequence < 1 || p.SubmissionSHA256 == (Digest{}) {
		return errors.New("invalid task list receipt")
	}
	js, err := p.Submission.Encode()
	if err != nil {
		return err
	}
	if p.SubmissionSHA256 != Digest(sha256.Sum256(js)) {
		return errors.New("task list receipt submission digest mismatch")
	}
	return nil
}

func (p RuntimeCommandReceiptV2) Encode() (json.RawMessage, error) {
	return encodeLoopPayload(TypeRuntimeCommandReceipt, p, p.check())
}

func DecodeRuntimeCommandReceiptV2(js json.RawMessage) (RuntimeCommandReceiptV2, error) {
	return decodeTaskListValue(TypeRuntimeCommandReceipt, js, func(m *members) RuntimeCommandReceiptV2 {
		return RuntimeCommandReceiptV2{m.id("command_id"), m.digest("submission_sha256"), graphObject(m, "submission", readTaskListSubmission), m.text("outcome"), m.nat("effect_sequence", true)}
	})
}

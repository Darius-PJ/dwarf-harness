package ledger

import (
	"encoding/json"
	"errors"
	"math"
	"uuid"
)

// TaskListSubmission is the canonical schema-16 preimage. Arguments is one
// of the four concrete values below, selected by Operation.
type TaskListSubmission struct {
	Schema          int64     `json:"schema"`
	Actor           string    `json:"actor"`
	Origin          Origin    `json:"origin"`
	Operation       string    `json:"operation"`
	RunID           uuid.UUID `json:"run_id"`
	ExpectedVersion int64     `json:"expected_version"`
	Arguments       any       `json:"arguments"`
}

type TaskListOnArguments struct {
	MaxTurns        int64 `json:"max_turns"`
	DurationNS      int64 `json:"duration_ns"`
	AllowanceMicros int64 `json:"allowance_micros"`
}

// TaskListEmptyArguments encodes the required {} for resume, off and stop.
type TaskListEmptyArguments struct{}

type TaskListTurnArguments struct {
	TurnID      uuid.UUID   `json:"turn_id"`
	TaskBinding TaskBinding `json:"task_binding"`
}

type TaskListEndArguments struct {
	Reason        string       `json:"reason"`
	Cause         string       `json:"cause,omitempty"`
	TaskBinding   *TaskBinding `json:"task_binding,omitempty"`
	TurnID        uuid.UUID    `json:"turn_id,omitzero"`
	RelatedTaskID uuid.UUID    `json:"related_task_id,omitzero"`
}

func (p TaskListOnArguments) check() error {
	if p.MaxTurns < 1 || p.DurationNS < 1 || p.AllowanceMicros < 1 {
		return errors.New("invalid task list on limits")
	}
	return nil
}

func (p TaskListOnArguments) Encode() (json.RawMessage, error) {
	return encodeLoopPayload("task_list.on arguments", p, p.check())
}

func readTaskListOn(m *members) TaskListOnArguments {
	forbidScoped(m, "reason", "cause", "task_binding", "turn_id", "related_task_id")
	return TaskListOnArguments{m.nat("max_turns", true), m.nat("duration_ns", true), m.nat("allowance_micros", true)}
}

func DecodeTaskListOnArguments(js json.RawMessage) (TaskListOnArguments, error) {
	return decodeTaskListValue("task_list.on arguments", js, readTaskListOn)
}

func (TaskListEmptyArguments) check() error { return nil }

func (p TaskListEmptyArguments) Encode() (json.RawMessage, error) {
	return encodeLoopPayload("task list empty arguments", p, nil)
}

func readTaskListEmpty(m *members) TaskListEmptyArguments {
	forbidScoped(m, "max_turns", "duration_ns", "allowance_micros", "reason", "cause", "task_binding", "turn_id", "related_task_id")
	return TaskListEmptyArguments{}
}

func DecodeTaskListEmptyArguments(js json.RawMessage) (TaskListEmptyArguments, error) {
	return decodeTaskListValue("task list empty arguments", js, readTaskListEmpty)
}

func (p TaskListTurnArguments) check() error {
	if !isV7(p.TurnID) || !validTaskBinding(&p.TaskBinding) {
		return errors.New("invalid task list turn binding")
	}
	return nil
}

func (p TaskListTurnArguments) Encode() (json.RawMessage, error) {
	return encodeLoopPayload("task_list.turn arguments", p, p.check())
}

func readTaskListTurn(m *members) TaskListTurnArguments {
	forbidScoped(m, "max_turns", "duration_ns", "allowance_micros", "reason", "cause", "related_task_id")
	return TaskListTurnArguments{m.id("turn_id"), graphObject(m, "task_binding", readTaskBinding)}
}

func DecodeTaskListTurnArguments(js json.RawMessage) (TaskListTurnArguments, error) {
	return decodeTaskListValue("task_list.turn arguments", js, readTaskListTurn)
}

func (p TaskListEndArguments) check() error {
	if !scopedToken(p.Reason) || !validTaskListDetails(p.Cause, p.TaskBinding, p.TurnID, p.RelatedTaskID) {
		return errors.New("invalid task list end")
	}
	return nil
}

func (p TaskListEndArguments) Encode() (json.RawMessage, error) {
	return encodeLoopPayload("task_list.end arguments", p, p.check())
}

func readTaskListEnd(m *members) TaskListEndArguments {
	forbidScoped(m, "max_turns", "duration_ns", "allowance_micros")
	p := TaskListEndArguments{Reason: m.text("reason")}
	p.Cause, _ = m.optionalText("cause")
	p.TaskBinding = optionalObject(m, "task_binding", readTaskBinding)
	p.TurnID, _ = m.optionalID("turn_id")
	p.RelatedTaskID, _ = m.optionalID("related_task_id")
	return p
}

func DecodeTaskListEndArguments(js json.RawMessage) (TaskListEndArguments, error) {
	return decodeTaskListValue("task_list.end arguments", js, readTaskListEnd)
}

func (p TaskListSubmission) check() error {
	if p.Schema != 16 || !validOrigin(p.Origin) || !isV7(p.RunID) || p.ExpectedVersion < 0 || p.ExpectedVersion == math.MaxInt64 {
		return errors.New("invalid task list submission schema, binding or expectation")
	}
	switch a := p.Arguments.(type) {
	case TaskListOnArguments:
		if p.Actor == "owner" && p.Operation == "task_list.on" {
			return a.check()
		}
	case TaskListEmptyArguments:
		if p.Actor == "owner" && (p.Operation == "task_list.resume" || p.Operation == "task_list.off" || p.Operation == "task_list.stop") {
			return nil
		}
	case TaskListTurnArguments:
		if p.Actor == "core" && p.Operation == "task_list.turn" {
			return a.check()
		}
	case TaskListEndArguments:
		if p.Actor == "core" && p.Operation == "task_list.end" {
			return a.check()
		}
	}
	return errors.New("task list operation, actor or argument mismatch")
}

func (p TaskListSubmission) Encode() (json.RawMessage, error) {
	return encodeLoopPayload("schema-16 submission", p, p.check())
}

func readTaskListSubmission(m *members) TaskListSubmission {
	p := TaskListSubmission{
		Schema: m.nat("schema", true), Actor: m.text("actor"), Origin: graphObject(m, "origin", readOrigin),
		Operation: m.text("operation"), RunID: m.id("run_id"), ExpectedVersion: m.nat("expected_version", true),
	}
	switch p.Operation {
	case "task_list.on":
		p.Arguments = graphObject(m, "arguments", readTaskListOn)
	case "task_list.resume", "task_list.off", "task_list.stop":
		p.Arguments = graphObject(m, "arguments", readTaskListEmpty)
	case "task_list.turn":
		p.Arguments = graphObject(m, "arguments", readTaskListTurn)
	case "task_list.end":
		p.Arguments = graphObject(m, "arguments", readTaskListEnd)
	}
	return p
}

func DecodeTaskListSubmission(js json.RawMessage) (TaskListSubmission, error) {
	return decodeTaskListValue("schema-16 submission", js, readTaskListSubmission)
}

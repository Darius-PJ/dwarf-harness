package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"uuid"
)

// F4-152's six version-1 types are frozen (D192).
const (
	TypeValidationMidTurnRequested     = "validation.midturn_requested"
	TypeValidationMidTurnCaptured      = "validation.midturn_captured"
	TypeValidationMidTurnCheckStarted  = "validation.midturn_check_started"
	TypeValidationMidTurnCheckFinished = "validation.midturn_check_finished"
	TypeValidationMidTurnEnded         = "validation.midturn_ended"
	TypeValidationMidTurnReceipt       = "validation.midturn_receipt"

	// MaxMidTurnPayloadBytes bounds input and compact output, including the
	// embedding receipt; frozen (D192).
	MaxMidTurnPayloadBytes = 64 << 10
)

type MidTurnCheck struct {
	CheckID           string `json:"check_id"`
	CheckSHA256       Digest `json:"check_sha256"`
	EnvironmentSHA256 Digest `json:"environment_sha256"`
	InventorySHA256   Digest `json:"inventory_sha256"`
}

type MidTurnBounds struct {
	MaxRunsPerTurn int64 `json:"max_runs_per_turn"`
	TotalMS        int64 `json:"total_ms"`
	StopGraceMS    int64 `json:"stop_grace_ms"`
}

type ValidationMidTurnRequested struct {
	RunID                 uuid.UUID      `json:"run_id"`
	ToolID                uuid.UUID      `json:"tool_id"`
	ToolStartedSequence   int64          `json:"tool_started_sequence"`
	RequestSHA256         Digest         `json:"request_sha256"`
	RootScratchID         uuid.UUID      `json:"root_scratch_id"`
	WorkspaceID           uuid.UUID      `json:"workspace_id"`
	ReadGrantID           uuid.UUID      `json:"read_grant_id"`
	ReadGrantSequence     int64          `json:"read_grant_sequence"`
	TurnBoundSequence     int64          `json:"turn_bound_sequence"`
	TurnPolicySHA256      Digest         `json:"turn_policy_sha256"`
	ActivationRecordHash  Digest         `json:"activation_record_hash"`
	CheckPolicyHash       Digest         `json:"check_policy_hash"`
	EnvironmentPolicyHash Digest         `json:"environment_policy_hash"`
	Checks                []MidTurnCheck `json:"checks"`
	Bounds                MidTurnBounds  `json:"bounds"`
	RunOrdinal            int64          `json:"run_ordinal"`
	SpentMS               int64          `json:"spent_ms"`
	BudgetMS              int64          `json:"budget_ms"`
	PinID                 uuid.UUID      `json:"pin_id"`
}

type ValidationMidTurnCaptured struct {
	RunID                      uuid.UUID `json:"run_id"`
	CaptureID                  uuid.UUID `json:"capture_id"`
	ScratchID                  uuid.UUID `json:"scratch_id"`
	ParentScratchID            uuid.UUID `json:"parent_scratch_id,omitzero"`
	ObjectFormat               string    `json:"object_format"`
	Tree                       string    `json:"tree"`
	CaptureInputsRevision      int64     `json:"capture_inputs_revision"`
	CaptureInputsSHA256        Digest    `json:"capture_inputs_sha256"`
	RawManifestSHA256          Digest    `json:"raw_manifest_sha256"`
	MaterializedManifestSHA256 Digest    `json:"materialized_manifest_sha256"`
	PinID                      uuid.UUID `json:"pin_id"`
}

type ValidationMidTurnCheckStarted struct {
	RunID         uuid.UUID `json:"run_id"`
	AttemptID     uuid.UUID `json:"attempt_id"`
	ExecutionID   uuid.UUID `json:"execution_id"`
	Ordinal       int64     `json:"ordinal"`
	CheckID       string    `json:"check_id"`
	RunnerSHA256  Digest    `json:"runner_sha256"`
	AdapterSHA256 Digest    `json:"adapter_sha256"`
	BindingSHA256 Digest    `json:"binding_sha256"`
	Backend       string    `json:"backend"`
	NativeRootID  uuid.UUID `json:"native_root_id,omitzero"`
	WallMS        int64     `json:"wall_ms"`
	StopGraceMS   int64     `json:"stop_grace_ms"`
}

type ValidationMidTurnCheckFinished struct {
	RunID        uuid.UUID                  `json:"run_id"`
	Ordinal      int64                      `json:"ordinal"`
	CheckID      string                     `json:"check_id"`
	Outcome      string                     `json:"outcome"`
	Reason       string                     `json:"reason"`
	Attempt      *ValidationAttemptFinished `json:"attempt,omitempty"`
	NativeState  string                     `json:"native_state"`
	NativeRootID uuid.UUID                  `json:"native_root_id,omitzero"`
	NativeRunID  uuid.UUID                  `json:"native_run_id,omitzero"`
	ElapsedNS    *int64                     `json:"elapsed_ns,omitempty"`
	Artifacts    []ValidationArtifact       `json:"artifacts"`
	PinID        uuid.UUID                  `json:"pin_id,omitzero"`
}

type ValidationMidTurnEnded struct {
	RunID             uuid.UUID `json:"run_id"`
	ExpectedVersion   int64     `json:"expected_version"`
	Outcome           string    `json:"outcome"`
	Reason            string    `json:"reason"`
	CapturedSequence  int64     `json:"captured_sequence,omitempty"`
	FinishedSequences []int64   `json:"finished_sequences"`
	NotRunCheckIDs    []string  `json:"not_run_check_ids"`
	ResourceState     string    `json:"resource_state"`
	ChargedMS         int64     `json:"charged_ms"`
	ElapsedNS         *int64    `json:"elapsed_ns,omitempty"`
}

// MidTurnBinding is the typed binding preimage, frozen (D192).
// NativeRootID is absent, not zero, when the backend has no native root.
type MidTurnBinding struct {
	Schema                     int64     `json:"schema"`
	ColonyID                   uuid.UUID `json:"colony_id"`
	Origin                     Origin    `json:"origin"`
	TurnID                     uuid.UUID `json:"turn_id"`
	ToolID                     uuid.UUID `json:"tool_id"`
	RunID                      uuid.UUID `json:"run_id"`
	CaptureID                  uuid.UUID `json:"capture_id"`
	MaterializedManifestSHA256 Digest    `json:"materialized_manifest_sha256"`
	AttemptID                  uuid.UUID `json:"attempt_id"`
	ExecutionID                uuid.UUID `json:"execution_id"`
	Ordinal                    int64     `json:"ordinal"`
	CheckSHA256                Digest    `json:"check_sha256"`
	EnvironmentSHA256          Digest    `json:"environment_sha256"`
	InventorySHA256            Digest    `json:"inventory_sha256"`
	ActivationRecordHash       Digest    `json:"activation_record_hash"`
	CheckPolicyHash            Digest    `json:"check_policy_hash"`
	EnvironmentPolicyHash      Digest    `json:"environment_policy_hash"`
	RunnerSHA256               Digest    `json:"runner_sha256"`
	AdapterSHA256              Digest    `json:"adapter_sha256"`
	NativeRootID               uuid.UUID `json:"native_root_id,omitzero"`
	WallMS                     int64     `json:"wall_ms"`
	StopGraceMS                int64     `json:"stop_grace_ms"`
	Backend                    string    `json:"backend"`
}

func encodeMidTurnPayload(typ string, p any, invalid error) (json.RawMessage, error) {
	js, err := encodePayload(typ, p, invalid)
	if err == nil && len(js) > MaxMidTurnPayloadBytes {
		err = fmt.Errorf("%w: %s exceeds mid-turn payload limit", ErrInvalid, typ)
	}
	if err != nil {
		return nil, err
	}
	return js, nil
}

func decodeMidTurnPayload(typ string, js json.RawMessage, decode func(*members) error) error {
	if len(js) > MaxMidTurnPayloadBytes {
		return fmt.Errorf("%w: %s exceeds mid-turn payload limit", ErrInvalid, typ)
	}
	return decodeValidationPayload(typ, js, decode)
}

func midTurnBackend(s string) bool { return scopedToken(strings.ReplaceAll(s, "-", "_")) }

func readMidTurnNativeID(m *members, key string) uuid.UUID {
	text, present := m.optionalText(key)
	if !present {
		return uuid.UUID{}
	}
	id, err := uuid.Parse(text)
	if err != nil || id == (uuid.UUID{}) || id.String() != text {
		m.err = fmt.Errorf("%s is not a nonzero canonical UUID", key)
	}
	return id
}

func readMidTurnElapsed(m *members) *int64 {
	if _, present := m.get("elapsed_ns", false); !present {
		return nil
	}
	n := m.nat("elapsed_ns", true)
	return &n
}

func (p ValidationMidTurnRequested) check() error {
	b := p.Bounds
	if !validationIDs(p.RunID, p.ToolID, p.RootScratchID, p.WorkspaceID, p.ReadGrantID, p.PinID) ||
		p.ToolStartedSequence <= 0 || p.ReadGrantSequence <= 0 || p.TurnBoundSequence <= 0 ||
		!validationDigests(p.RequestSHA256, p.TurnPolicySHA256, p.ActivationRecordHash, p.CheckPolicyHash, p.EnvironmentPolicyHash) ||
		b.MaxRunsPerTurn <= 0 || b.TotalMS <= 0 || b.StopGraceMS <= 0 || b.StopGraceMS >= b.TotalMS ||
		p.RunOrdinal <= 0 || p.RunOrdinal > b.MaxRunsPerTurn || p.SpentMS < 0 || p.SpentMS > b.TotalMS ||
		p.BudgetMS <= b.StopGraceMS || p.BudgetMS > b.TotalMS-p.SpentMS || len(p.Checks) == 0 {
		return errors.New("invalid mid-turn request")
	}
	seen := map[string]bool{}
	for _, c := range p.Checks {
		if !scopedToken(c.CheckID) || seen[c.CheckID] || !validationDigests(c.CheckSHA256, c.EnvironmentSHA256, c.InventorySHA256) {
			return errors.New("invalid mid-turn selected check")
		}
		seen[c.CheckID] = true
	}
	return nil
}

func (p ValidationMidTurnCaptured) check() error {
	if !validationIDs(p.RunID, p.CaptureID, p.ScratchID, p.PinID) || p.ParentScratchID != (uuid.UUID{}) && !isV7(p.ParentScratchID) ||
		!validGitID(p.Tree) || !(p.ObjectFormat == "sha1" && len(p.Tree) == 40 || p.ObjectFormat == "sha256" && len(p.Tree) == 64) ||
		p.CaptureInputsRevision <= 0 || !validationDigests(p.CaptureInputsSHA256, p.RawManifestSHA256, p.MaterializedManifestSHA256) {
		return errors.New("invalid mid-turn capture")
	}
	return nil
}

func (p ValidationMidTurnCheckStarted) check() error {
	if !validationIDs(p.RunID, p.AttemptID, p.ExecutionID) || p.Ordinal <= 0 || !scopedToken(p.CheckID) ||
		!validationDigests(p.RunnerSHA256, p.AdapterSHA256, p.BindingSHA256) || !midTurnBackend(p.Backend) || p.WallMS <= 0 || p.StopGraceMS <= 0 {
		return errors.New("invalid mid-turn check start")
	}
	return nil
}

func (p ValidationMidTurnCheckFinished) check() error {
	if !isV7(p.RunID) || p.Ordinal <= 0 || !scopedToken(p.CheckID) || !scopedToken(p.Reason) ||
		!slices.Contains([]string{"not_started", "closed", "quarantined"}, p.NativeState) ||
		p.NativeState != "not_started" && p.NativeRootID == (uuid.UUID{}) || p.ElapsedNS != nil && *p.ElapsedNS < 0 || p.Artifacts == nil {
		return errors.New("invalid mid-turn check finish")
	}
	if p.Attempt == nil {
		if p.Outcome != "interrupted" || p.Reason != "interrupted" || p.NativeRunID != (uuid.UUID{}) || p.ElapsedNS != nil {
			return errors.New("unobserved mid-turn attempt invents facts")
		}
	} else if p.Attempt.Execution != nil || p.Attempt.check() != nil || p.Attempt.ValidationID != p.RunID || p.Outcome != p.Attempt.Outcome || p.Reason != p.Attempt.Reason {
		return errors.New("mid-turn finish differs from nested attempt")
	}
	for i, a := range p.Artifacts {
		if !scopedToken(a.Kind) || a.SHA256 == (Digest{}) || a.Bytes < 0 || i > 0 && p.Artifacts[i-1].Kind >= a.Kind ||
			p.NativeState == "not_started" && a.Kind == "native_receipt" {
			return errors.New("invalid mid-turn artifact")
		}
	}
	if p.NativeState == "not_started" && p.NativeRunID != (uuid.UUID{}) {
		return errors.New("unstarted sandbox has a native run")
	}
	hasRefs := len(p.Artifacts) != 0 || p.Attempt != nil && len(p.Attempt.Artifacts) != 0
	if hasRefs != (p.PinID != (uuid.UUID{})) || p.PinID != (uuid.UUID{}) && !isV7(p.PinID) {
		return errors.New("mid-turn finish pin differs from artifacts")
	}
	return nil
}

func (p ValidationMidTurnEnded) check() error {
	if !isV7(p.RunID) || !validationVersion(p.ExpectedVersion) || !scopedToken(p.Reason) ||
		!slices.Contains([]string{"finished", "cancelled", "interrupted", "unavailable"}, p.Outcome) ||
		!slices.Contains([]string{"released", "not_started", "cleanup_pending", "quarantined"}, p.ResourceState) ||
		p.CapturedSequence < 0 || p.FinishedSequences == nil || p.NotRunCheckIDs == nil || p.ChargedMS < 0 || p.ElapsedNS != nil && *p.ElapsedNS < 0 {
		return errors.New("invalid mid-turn ending")
	}
	for i, seq := range p.FinishedSequences {
		if seq <= 0 || i > 0 && p.FinishedSequences[i-1] >= seq {
			return errors.New("invalid mid-turn finish sequences")
		}
	}
	seen := map[string]bool{}
	for _, id := range p.NotRunCheckIDs {
		if !scopedToken(id) || seen[id] {
			return errors.New("invalid mid-turn not-run checks")
		}
		seen[id] = true
	}
	return nil
}

func (p MidTurnBinding) Encode() (json.RawMessage, error) {
	var err error
	if p.Schema != 1 || !validOrigin(p.Origin) || !validationIDs(p.ColonyID, p.TurnID, p.ToolID, p.RunID, p.CaptureID, p.AttemptID, p.ExecutionID) ||
		p.Ordinal <= 0 || p.WallMS <= 0 || p.StopGraceMS <= 0 || !midTurnBackend(p.Backend) ||
		!validationDigests(p.MaterializedManifestSHA256, p.CheckSHA256, p.EnvironmentSHA256, p.InventorySHA256, p.ActivationRecordHash, p.CheckPolicyHash, p.EnvironmentPolicyHash, p.RunnerSHA256, p.AdapterSHA256) {
		err = errors.New("invalid mid-turn binding preimage")
	}
	return encodeMidTurnPayload("mid-turn binding preimage", p, err)
}

func readMidTurnRequested(m *members) ValidationMidTurnRequested {
	validationClosed(m, "run_id", "tool_id", "tool_started_sequence", "request_sha256", "root_scratch_id", "workspace_id", "read_grant_id", "read_grant_sequence", "turn_bound_sequence", "turn_policy_sha256", "activation_record_hash", "check_policy_hash", "environment_policy_hash", "checks", "bounds", "run_ordinal", "spent_ms", "budget_ms", "pin_id")
	return ValidationMidTurnRequested{
		RunID: m.id("run_id"), ToolID: m.id("tool_id"), ToolStartedSequence: m.nat("tool_started_sequence", true), RequestSHA256: m.digest("request_sha256"),
		RootScratchID: m.id("root_scratch_id"), WorkspaceID: m.id("workspace_id"), ReadGrantID: m.id("read_grant_id"), ReadGrantSequence: m.nat("read_grant_sequence", true),
		TurnBoundSequence: m.nat("turn_bound_sequence", true), TurnPolicySHA256: m.digest("turn_policy_sha256"), ActivationRecordHash: m.digest("activation_record_hash"),
		CheckPolicyHash: m.digest("check_policy_hash"), EnvironmentPolicyHash: m.digest("environment_policy_hash"),
		Checks: readScopedObjects(m, "checks", func(b *members) MidTurnCheck {
			validationClosed(b, "check_id", "check_sha256", "environment_sha256", "inventory_sha256")
			return MidTurnCheck{b.text("check_id"), b.digest("check_sha256"), b.digest("environment_sha256"), b.digest("inventory_sha256")}
		}),
		Bounds: graphObject(m, "bounds", func(b *members) MidTurnBounds {
			validationClosed(b, "max_runs_per_turn", "total_ms", "stop_grace_ms")
			return MidTurnBounds{b.nat("max_runs_per_turn", true), b.nat("total_ms", true), b.nat("stop_grace_ms", true)}
		}),
		RunOrdinal: m.nat("run_ordinal", true), SpentMS: m.nat("spent_ms", true), BudgetMS: m.nat("budget_ms", true), PinID: m.id("pin_id"),
	}
}

func readMidTurnCaptured(m *members) ValidationMidTurnCaptured {
	validationClosed(m, "run_id", "capture_id", "scratch_id", "parent_scratch_id", "object_format", "tree", "capture_inputs_revision", "capture_inputs_sha256", "raw_manifest_sha256", "materialized_manifest_sha256", "pin_id")
	p := ValidationMidTurnCaptured{RunID: m.id("run_id"), CaptureID: m.id("capture_id"), ScratchID: m.id("scratch_id"), ObjectFormat: m.text("object_format"), Tree: m.text("tree"), CaptureInputsRevision: m.nat("capture_inputs_revision", true), CaptureInputsSHA256: m.digest("capture_inputs_sha256"), RawManifestSHA256: m.digest("raw_manifest_sha256"), MaterializedManifestSHA256: m.digest("materialized_manifest_sha256"), PinID: m.id("pin_id")}
	p.ParentScratchID, _ = m.optionalID("parent_scratch_id")
	return p
}

func readMidTurnCheckStarted(m *members) ValidationMidTurnCheckStarted {
	validationClosed(m, "run_id", "attempt_id", "execution_id", "ordinal", "check_id", "runner_sha256", "adapter_sha256", "binding_sha256", "backend", "native_root_id", "wall_ms", "stop_grace_ms")
	return ValidationMidTurnCheckStarted{RunID: m.id("run_id"), AttemptID: m.id("attempt_id"), ExecutionID: m.id("execution_id"), Ordinal: m.nat("ordinal", true), CheckID: m.text("check_id"), RunnerSHA256: m.digest("runner_sha256"), AdapterSHA256: m.digest("adapter_sha256"), BindingSHA256: m.digest("binding_sha256"), Backend: m.text("backend"), NativeRootID: readMidTurnNativeID(m, "native_root_id"), WallMS: m.nat("wall_ms", true), StopGraceMS: m.nat("stop_grace_ms", true)}
}

// F4-152 embeds the original F4-17 attempt, not F4-167's execution facts.
func readMidTurnAttempt(m *members) ValidationAttemptFinished {
	forbidScoped(m, "execution")
	return readValidationFinishedArgument(m)
}

func readMidTurnCheckFinished(m *members) ValidationMidTurnCheckFinished {
	validationClosed(m, "run_id", "ordinal", "check_id", "outcome", "reason", "attempt", "native_state", "native_root_id", "native_run_id", "elapsed_ns", "artifacts", "pin_id")
	p := ValidationMidTurnCheckFinished{RunID: m.id("run_id"), Ordinal: m.nat("ordinal", true), CheckID: m.text("check_id"), Outcome: m.text("outcome"), Reason: m.text("reason"), Attempt: optionalObject(m, "attempt", readMidTurnAttempt), NativeState: m.text("native_state"), NativeRootID: readMidTurnNativeID(m, "native_root_id"), NativeRunID: readMidTurnNativeID(m, "native_run_id"), ElapsedNS: readMidTurnElapsed(m),
		Artifacts: readScopedObjects(m, "artifacts", func(b *members) ValidationArtifact {
			validationClosed(b, "kind", "sha256", "bytes", "complete")
			return ValidationArtifact{b.text("kind"), b.digest("sha256"), b.nat("bytes", true), b.boolean("complete")}
		}),
	}
	p.PinID, _ = m.optionalID("pin_id")
	return p
}

func readMidTurnEndArguments(m *members) MidTurnEndArguments {
	p := MidTurnEndArguments{RunID: m.id("run_id"), Outcome: m.text("outcome"), Reason: m.text("reason"), NotRunCheckIDs: readScopedStrings(m, "not_run_check_ids"), ResourceState: m.text("resource_state"), ChargedMS: m.nat("charged_ms", true), ElapsedNS: readMidTurnElapsed(m)}
	p.CapturedSequence, _ = m.optionalNat("captured_sequence")
	if raw, ok := m.get("finished_sequences", true); ok {
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) != nil || values == nil {
			m.err = errors.New("finished_sequences is not an array")
		} else {
			p.FinishedSequences = make([]int64, len(values))
			for i, value := range values {
				b := members{m: map[string]json.RawMessage{"sequence": value}}
				p.FinishedSequences[i] = b.nat("sequence", true)
				if b.err != nil {
					m.err = b.err
				}
			}
		}
	}
	return p
}

func readMidTurnEnded(m *members) ValidationMidTurnEnded {
	validationClosed(m, "run_id", "expected_version", "outcome", "reason", "captured_sequence", "finished_sequences", "not_run_check_ids", "resource_state", "charged_ms", "elapsed_ns")
	return readMidTurnEndArguments(m).ending(m.nat("expected_version", true))
}

func (p ValidationMidTurnRequested) Encode() (json.RawMessage, error) {
	return encodeMidTurnPayload(TypeValidationMidTurnRequested, p, p.check())
}
func (p ValidationMidTurnCaptured) Encode() (json.RawMessage, error) {
	return encodeMidTurnPayload(TypeValidationMidTurnCaptured, p, p.check())
}
func (p ValidationMidTurnCheckStarted) Encode() (json.RawMessage, error) {
	return encodeMidTurnPayload(TypeValidationMidTurnCheckStarted, p, p.check())
}
func (p ValidationMidTurnCheckFinished) Encode() (json.RawMessage, error) {
	return encodeMidTurnPayload(TypeValidationMidTurnCheckFinished, p, p.check())
}
func (p ValidationMidTurnEnded) Encode() (json.RawMessage, error) {
	return encodeMidTurnPayload(TypeValidationMidTurnEnded, p, p.check())
}

func DecodeValidationMidTurnRequested(js json.RawMessage) (ValidationMidTurnRequested, error) {
	var p ValidationMidTurnRequested
	err := decodeMidTurnPayload(TypeValidationMidTurnRequested, js, func(m *members) error { p = readMidTurnRequested(m); return p.check() })
	if err != nil {
		return ValidationMidTurnRequested{}, err
	}
	return p, nil
}
func DecodeValidationMidTurnCaptured(js json.RawMessage) (ValidationMidTurnCaptured, error) {
	var p ValidationMidTurnCaptured
	err := decodeMidTurnPayload(TypeValidationMidTurnCaptured, js, func(m *members) error { p = readMidTurnCaptured(m); return p.check() })
	if err != nil {
		return ValidationMidTurnCaptured{}, err
	}
	return p, nil
}
func DecodeValidationMidTurnCheckStarted(js json.RawMessage) (ValidationMidTurnCheckStarted, error) {
	var p ValidationMidTurnCheckStarted
	err := decodeMidTurnPayload(TypeValidationMidTurnCheckStarted, js, func(m *members) error { p = readMidTurnCheckStarted(m); return p.check() })
	if err != nil {
		return ValidationMidTurnCheckStarted{}, err
	}
	return p, nil
}
func DecodeValidationMidTurnCheckFinished(js json.RawMessage) (ValidationMidTurnCheckFinished, error) {
	var p ValidationMidTurnCheckFinished
	err := decodeMidTurnPayload(TypeValidationMidTurnCheckFinished, js, func(m *members) error { p = readMidTurnCheckFinished(m); return p.check() })
	if err != nil {
		return ValidationMidTurnCheckFinished{}, err
	}
	return p, nil
}
func DecodeValidationMidTurnEnded(js json.RawMessage) (ValidationMidTurnEnded, error) {
	var p ValidationMidTurnEnded
	err := decodeMidTurnPayload(TypeValidationMidTurnEnded, js, func(m *members) error { p = readMidTurnEnded(m); return p.check() })
	if err != nil {
		return ValidationMidTurnEnded{}, err
	}
	return p, nil
}

// MidTurnBodyRefs gives the payload-visible minimum, frozen (D192).
// Record, private-object and preimage hashes are not stored-body refs.
func MidTurnBodyRefs(payload any) ([]Digest, error) {
	var refs []Digest
	var err error
	switch p := payload.(type) {
	case ValidationMidTurnRequested:
		err = p.check()
		refs = []Digest{p.CheckPolicyHash, p.EnvironmentPolicyHash}
	case ValidationMidTurnCaptured:
		err = p.check()
		refs = []Digest{p.CaptureInputsSHA256, p.RawManifestSHA256, p.MaterializedManifestSHA256}
	case ValidationMidTurnCheckFinished:
		err = p.check()
		for _, a := range p.Artifacts {
			refs = append(refs, a.SHA256)
		}
		if p.Attempt != nil {
			for _, a := range p.Attempt.Artifacts {
				refs = append(refs, a.SHA256)
			}
		}
	case ValidationMidTurnCheckStarted:
		err = p.check()
	case ValidationMidTurnEnded:
		err = p.check()
	default:
		return nil, errors.New("not a mid-turn effect")
	}
	if err != nil {
		return nil, err
	}
	slices.SortFunc(refs, func(a, b Digest) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(refs), nil
}

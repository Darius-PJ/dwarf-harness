package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
)

type midTurnCheckResult struct {
	Name      string `json:"name"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
}

type midTurnToolResult struct {
	RunID   uuid.UUID            `json:"run_id"`
	Purpose string               `json:"purpose"`
	Checks  []midTurnCheckResult `json:"checks"`
}

func midTurnFactsFit(t *loopTurn, inv *loopInvocation, checks ledger.WorkspaceChecks, selected map[string]bool) bool {
	out := midTurnToolResult{RunID: inv.effectID, Purpose: "mid_turn", Checks: []midTurnCheckResult{}}
	for _, check := range checks.Checks {
		if selected[check.CheckID] {
			out.Checks = append(out.Checks, midTurnCheckResult{Name: checks.WorkspaceID.String() + ":" + check.CheckID, Outcome: "infra_failure", Reason: strings.Repeat("x", 64), Truncated: true})
		}
	}
	return int64(len(modelJSON(loopToolEnvelope{Schema: 1, ToolID: inv.id, Status: "ok", Data: out}))) <= t.policy.MaxResultBytes
}

func (s *Service) midTurnResult(ctx context.Context, run *midTurnRun, bound int64) (midTurnToolResult, error) {
	out := midTurnToolResult{RunID: run.request.RunID, Purpose: "mid_turn", Checks: []midTurnCheckResult{}}
	texts := make([]string, len(run.request.Checks))
	textCount := int64(0)
	for i, check := range run.request.Checks {
		row := midTurnCheckResult{Name: run.request.WorkspaceID.String() + ":" + check.CheckID, Outcome: "not_run", Reason: run.ending.Reason}
		if finish := run.attempts[i].finish; finish != nil {
			row.Outcome, row.Reason = finish.Outcome, finish.Reason
			if finish.Attempt != nil {
				bodies := map[ledger.Digest][]byte{}
				for _, artifact := range finish.Attempt.Artifacts {
					if artifact.Kind != "events" && artifact.Kind != "stderr" {
						continue
					}
					body, err := s.store.ReadBody(ctx, artifact.SHA256)
					if err != nil {
						return out, err
					}
					if int64(len(body)) != artifact.Bytes || ledger.Digest(sha256.Sum256(body)) != artifact.SHA256 {
						return out, ErrIntegrity
					}
					bodies[artifact.SHA256] = body
				}
				texts[i] = validation.DiagnosticText(*finish.Attempt, bodies)
			}
		}
		if texts[i] != "" {
			row.Truncated = true
			textCount++
		}
		out.Checks = append(out.Checks, row)
	}
	base := int64(len(modelJSON(loopToolEnvelope{Schema: 1, ToolID: run.request.ToolID, Status: "ok", Data: out})))
	if base > bound {
		return out, ErrTooLarge
	}
	if textCount == 0 {
		return out, nil
	}
	share := (bound - base) / textCount
	for i, text := range texts {
		if text == "" {
			continue
		}
		out.Checks[i].Output = midTurnTextPrefix(text, share)
		out.Checks[i].Truncated = len(out.Checks[i].Output) != len(text)
	}
	return out, nil
}

func midTurnTextPrefix(text string, share int64) string {
	low, high := 0, len(text)
	for low < high {
		middle := low + (high-low+1)/2
		end := middle
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end++
		}
		cost := int64(len(modelJSON(text[:end])) - 2)
		if end == len(text) {
			// Retaining everything changes true to false in this row.
			cost++
		}
		if cost <= share {
			low = end
		} else {
			high = middle - 1
		}
	}
	for low > 0 && low < len(text) && !utf8.RuneStart(text[low]) {
		low--
	}
	return text[:low]
}

func midTurnAllowed(t *loopTurn, inv *loopInvocation, code, field string, checks ledger.WorkspaceChecks) string {
	correction := &modelToolCorrection{Code: code, Field: field}
	for _, check := range checks.Checks {
		previous := correction.Allowed
		if previous != "" {
			correction.Allowed += "\n"
		}
		correction.Allowed += checks.WorkspaceID.String() + ":" + check.CheckID
		if int64(len(modelJSON(loopToolEnvelope{Schema: 1, ToolID: inv.id, Status: "error", Error: correction}))) > t.policy.MaxResultBytes {
			return previous
		}
	}
	return correction.Allowed
}

func midTurnCause(reason, field string) session.ChecksCause {
	cause := session.ChecksCause{Reason: reason}
	switch reason {
	case "checks_disabled", "unsupported_platform", "checks_invalid_names", "checks_undeclared", "checks_read_scope",
		"checks_run_bound", "checks_time_bound", "checks_result_bound", "checks_input_bound", "checks_queue_full",
		"checks_native_capacity", "checks_staging_capacity", "checks_priority_waiting", "checks_policy_changed", "checks_cancelled",
		"checks_storage_exposed", "checks_sandbox_unavailable", "checks_execution_incomplete", "checks_integrity",
		"checks_limit_cpu", "checks_limit_processes", "checks_limit_memory", "checks_build_unavailable",
		"checks_converter_unavailable", "checks_conversion_failed", "checks_build_recovery_pending",
		"checks_converter_recovery_pending", "checks_conversion_recovery_pending", "checks_seed_recovery_pending",
		"checks_interrupted", "checks_native_quarantined", "checks_content_invalid", "checks_recording_failed",
		"checks_cleanup_failed", "checks_stopping", "checks_recovery_pending", "checks_capture_busy",
		"checks_host_recovery_pending", "checks_host_include_denied":
		cause.Code = reason
	case "definition_unavailable", "environment_unavailable", "subject_unavailable", "checks_adapter_unsupported":
		cause.Code = "checks_inputs_invalid"
	case "checks_finished":
		cause.Code = "checks_finished"
	default:
		cause.Code = "checks_failed"
	}
	switch field {
	case "checks", "validation_capacity.mid_turn_checks", "mid_turn_checks.max_runs_per_turn",
		"mid_turn_checks.total_ms", "turn.deadline_utc_ns", "turn_policy.max_result_bytes",
		"validation_capacity.queued_jobs", "validation_capacity.jobs_per_pair",
		"validation_capacity.per_job.materialized_bytes":
		cause.Name = field
	default:
		if qualifiedCheckName(field) {
			cause.CheckName = field
		}
	}
	return cause
}

func qualifiedCheckName(name string) bool {
	if len(name) < 38 || len(name) > 101 || name[36] != ':' {
		return false
	}
	id, err := uuid.Parse(name[:36])
	if err != nil || !validID(id) || id.String() != name[:36] {
		return false
	}
	for i, c := range name[37:] {
		if !(c >= 'a' && c <= 'z' || i > 0 && (c >= '0' && c <= '9' || c == '_')) {
			return false
		}
	}
	return true
}

func refusedCheckCause(outcome string, correction *modelToolCorrection) session.ChecksCause {
	reason, field := "checks_failed", ""
	if correction != nil {
		reason, field = correction.Code, correction.Field
	}
	if outcome == "denied" {
		reason, field = "checks_read_scope", ""
	} else if outcome == "invalid_argument" && reason != "checks_undeclared" {
		reason = "checks_invalid_names"
	}
	return midTurnCause(reason, field)
}

// Notices project lifecycle facts only. No artifact read, diagnostic string,
// body digest or model-result data becomes an owner event.
func (s *Service) midTurnSessionEvent(ctx context.Context, record ledger.Record) (*session.Event, error) {
	event := session.Event{Sequence: record.Seq, AgentID: record.AgentID, ExecutionSessionID: record.ExecutionSessionID, ContextID: record.ContextID, TurnID: record.TurnID, OperationID: record.OperationID}
	var notice session.ChecksNotice
	switch record.Type {
	case ledger.TypeValidationMidTurnCheckFinished:
		finish, err := ledger.DecodeValidationMidTurnCheckFinished(record.Payload)
		if err != nil {
			return nil, err
		}
		event.Type = "checks.check_finished"
		notice.Outcome = finish.Outcome
		notice.Execution = (*session.CheckExecution)(inspection.CheckExecution(finish.Attempt, int64(record.Seq), true))
		notice.ResourceState = finish.NativeState
		notice.Cause = midTurnCause(finish.Reason, "")
		notice.Cause.RunID = finish.RunID
		s.mu.Lock()
		run := s.p.midturn[finish.RunID]
		if run != nil {
			notice.ToolID = run.request.ToolID
			notice.Cause.CheckName = run.request.WorkspaceID.String() + ":" + finish.CheckID
		}
		s.mu.Unlock()
		if run == nil {
			return nil, ErrIntegrity
		}
		if finish.Outcome == "passed" {
			notice.Cause.Code = "checks_finished"
		}
	case ledger.TypeValidationMidTurnEnded:
		end, err := ledger.DecodeValidationMidTurnEnded(record.Payload)
		if err != nil {
			return nil, err
		}
		event.Type = "checks.ended"
		notice.Outcome, notice.ResourceState = end.Outcome, end.ResourceState
		notice.Cause = midTurnCause(end.Reason, "")
		notice.Cause.RunID = end.RunID
		if end.ResourceState == "quarantined" {
			notice.Cause.Code = "checks_native_quarantined"
		}
		if end.Outcome == "finished" {
			notice.Cause.Code = "checks_finished"
		}
		s.mu.Lock()
		run := s.p.midturn[end.RunID]
		if run != nil {
			notice.ToolID = run.request.ToolID
		}
		s.mu.Unlock()
		if run == nil {
			return nil, ErrIntegrity
		}
	case ledger.TypeRuntimeToolResult:
		result, err := ledger.DecodeRuntimeToolResult(record.Payload)
		if err != nil {
			return nil, err
		}
		if result.Outcome == "ok" || result.EffectReceiptSequence != 0 {
			return nil, nil
		}
		var start ledger.RuntimeToolStarted
		_, err = s.readRange(ctx, uint64(result.StartedSequence)-2, uint64(result.StartedSequence)+1, nil, func(c ledger.Commit) error {
			for _, source := range c.Records {
				if source.Seq == uint64(result.StartedSequence) {
					var err error
					start, err = ledger.DecodeRuntimeToolStarted(source.Payload)
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if start.ToolName != "checks_run_v1" || start.ToolID != result.ToolID {
			return nil, nil
		}
		origin := ledger.Origin{AgentID: record.AgentID, SessionID: record.ExecutionSessionID, ContextID: record.ContextID}
		raw, err := s.readLoopObject(ctx, origin, result.ResultObject)
		if err != nil {
			return nil, err
		}
		var metadata struct {
			Error *modelToolCorrection `json:"error"`
		}
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, err
		}
		event.Type = "checks.refused"
		notice.ToolID, notice.Outcome = result.ToolID, result.Outcome
		notice.Cause = refusedCheckCause(result.Outcome, metadata.Error)
	default:
		return nil, nil
	}
	if notice.Cause.RunID != (uuid.UUID{}) {
		live := s.InspectionRunLive(notice.Cause.RunID)
		notice.Cause.LiveInHost = &live
	}
	event.Data = notice
	return &event, nil
}

// Empty-name discovery is a schema correction, not a checks.run admission.
// It still requires the same current full-root read as a recognized tool.
func (r *loopRuntime) midTurnDiscovery(t *loopTurn, inv *loopInvocation) error {
	s := r.service
	if err := s.midTurnToolAuthority(t, inv); err != nil {
		return err
	}
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	release, err := s.acquireScope(t.ctx, keyFor(ids, "context"))
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepareHistoryLocked(t.ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		inv.correction.Allowed = ""
		target := *inv.normalized.Target
		if _, _, err := s.midTurnReadScope(t.ctx, reads, t.origin, target, inv.grant); err != nil {
			return err
		}
		witnesses, err := s.validationWitnesses(t.ctx, reads, target.WorkspaceID, t.id, s.p.through)
		if err != nil {
			return err
		}
		active, err := ledger.DecodePolicyActivated(witnesses[ledger.TypePolicyActivated].Payload)
		if err != nil {
			return err
		}
		for _, policy := range active.WorkspacePolicies {
			if policy.WorkspaceID != target.WorkspaceID {
				continue
			}
			body, err := s.midTurnBody(t.ctx, reads, target.WorkspaceID, policy.CheckPolicyHash, "midturn-checks-policy:")
			if err != nil {
				return err
			}
			checks, _, err := ledger.LoadWorkspaceChecks(body)
			if err != nil {
				return err
			}
			inv.correction.Allowed = midTurnAllowed(t, inv, inv.correction.Code, inv.correction.Field, checks)
		}
		return nil
	})
}

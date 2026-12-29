package inspection

import (
	"context"
	"encoding/json"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// Verified tool-result causes admit the fixed first-use codes
// file_scratch_required, file_git_unavailable, file_inputs_unavailable,
// file_inputs_stale, file_workspace_unverified and file_scratch_failed.
// Unknown codes and ordinary denied keep their existing coarse fallback.

type causeState struct {
	selection                      launcher.InspectCause
	owner                          Owner
	ended, found, recordingFailure bool
	paid                           map[uuid.UUID]launcher.TimelineRow
	admitted                       map[uuid.UUID]bool
}

func NewCause(store Store, selection launcher.InspectCause, diagnostic bool, owner Owner) (*Query, error) {
	if selection.ID == (uuid.UUID{}) || !slices.Contains([]string{"turn", "tool", "paid", "landing", "command"}, selection.Kind) {
		return nil, fail("inspection_invalid_selection")
	}
	var veto Veto
	if owner != nil {
		veto = owner.InspectionVeto
	}
	consume := timelineConsumption()
	consume[ledger.TypeRuntimePaidReserved] = []int{1}
	consume[ledger.TypeRuntimePaidResult] = []int{1}
	consume[ledger.TypeRuntimeServiceObserved] = []int{1}
	q, err := newQuery(store, launcher.InspectTimeline{}, diagnostic, veto, consume)
	if err != nil {
		return nil, err
	}
	q.causes = &causeState{selection: selection, owner: owner, paid: make(map[uuid.UUID]launcher.TimelineRow), admitted: make(map[uuid.UUID]bool)}
	return q, nil
}

func (s *causeState) matches(row launcher.TimelineRow) bool {
	switch s.selection.Kind {
	case "turn":
		return row.TurnID == s.selection.ID
	case "tool":
		return row.ToolID == s.selection.ID
	case "paid":
		return row.AttemptID == s.selection.ID
	case "landing":
		return row.RequestID == s.selection.ID
	case "command":
		return row.OperationID == s.selection.ID
	}
	return false
}

func (q *Query) projectCauses(ctx context.Context, record ledger.Record, rows []launcher.TimelineRow) ([]launcher.TimelineRow, error) {
	c := q.causes
	if record.Type == ledger.TypeValidationMidTurnRequested {
		p, err := ledger.DecodeValidationMidTurnRequested(record.Payload)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 && c.matches(rows[0]) {
			c.admitted[p.ToolID] = true
		}
		if len(c.admitted)+len(c.paid)+q.state.size() > q.limits.joins {
			return nil, fail("inspection_range_too_large")
		}
	}
	if record.Type == ledger.TypeRuntimeServiceObserved {
		p, err := ledger.DecodeRuntimeServiceObserved(record.Payload)
		if err != nil {
			return nil, err
		}
		row := envelope(record)
		row.AgentID, row.TurnID, row.AttemptID, row.OperationID = p.AgentID, p.Source.TurnID, p.Source.AttemptID, p.Source.CommandID
		if p.Source.Origin != nil {
			row.AgentID, row.ContextID = p.Source.Origin.AgentID, p.Source.Origin.ContextID
		}
		if err := q.state.origins.attribute(&row); err != nil {
			return nil, err
		}
		if p.Cause == nil || !c.matches(row) {
			return nil, nil
		}
		spec := p.Cause
		code := spec.Code
		if !slices.Contains([]string{"credential_denied", "scoped_denied", "quota_exhausted", "rate_limited", "overloaded", "unreachable", "owner_money_exhausted", "private_integrity", "process_unconfirmed"}, code) {
			code = "service_cause_unsupported"
		}
		row.Kind = "cause"
		row.Cause = &launcher.InspectionCause{Class: "service", Code: code, Evidence: "recorded", CredentialScopeID: spec.CredentialScopeID}
		switch spec.ScopeKind {
		case "credential", "account", "account_route":
			row.Cause.ScopeKind, row.Cause.ScopeID = spec.ScopeKind, spec.CredentialScopeID
		case "agent", "private":
			row.Cause.ScopeKind, row.Cause.ScopeID = spec.ScopeKind, spec.AgentID
		case "colony", "provider_route", "endpoint":
			row.Cause.ScopeKind = spec.ScopeKind
		}
		if p.Source.Money != nil {
			row.Cause.ScopeKind, row.Cause.ScopeID = p.Source.Money.Scope.Kind, p.Source.Money.Scope.ID
		}
		if p.Source.SourceSequence != nil {
			row.SourceSequence = *p.Source.SourceSequence
		}
		c.found = true
		return []launcher.TimelineRow{row}, nil
	}
	if record.Type == ledger.TypeRuntimePaidReserved {
		p, err := ledger.DecodeRuntimePaidReserved(record.Payload)
		if err != nil {
			return nil, err
		}
		row := envelope(record)
		row.AttemptID, row.TurnID = p.AttemptID, p.ParentTurnID
		if c.matches(row) {
			c.paid[p.AttemptID] = row
			if len(c.paid)+len(c.admitted)+q.state.size() > q.limits.joins {
				return nil, fail("inspection_range_too_large")
			}
		}
		return nil, nil
	}
	if record.Type == ledger.TypeRuntimePaidResult {
		p, err := ledger.DecodeRuntimePaidResult(record.Payload)
		if err != nil {
			return nil, err
		}
		row := envelope(record)
		row.AttemptID = p.AttemptID
		if previous, ok := c.paid[p.AttemptID]; ok {
			if err := inherit(&row, previous); err != nil {
				return nil, err
			}
			delete(c.paid, p.AttemptID)
		}
		row.Status, row.Reason = p.Kind, p.ErrorClass
		if p.BoundViolation {
			row.Reason = "paid_violation"
		}
		rows = []launcher.TimelineRow{row}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	if !c.matches(row) {
		return nil, nil
	}
	// Ordinary landing reads may first see an attempt at the landing
	// itself. Diagnostic reads already saw the guarded original (or its
	// veto); never substitute a later copy for a vetoed finish.
	if c.selection.Kind == "landing" && !q.diagnostic && (record.Type == ledger.TypePromotionFailed || record.Type == ledger.TypePromotionAccepted) {
		var checks []launcher.TimelineRow
		for _, detail := range rows[1:] {
			if detail.Execution != nil {
				detail.Sequence = detail.SourceSequence
				checks = append(checks, checkCause(detail))
			}
		}
		if len(checks) > 0 {
			c.found = true
			return checks, nil
		}
	}
	if row.Execution != nil {
		// A successful check is a result for the selected tool or landing,
		// not the cause of an unrelated turn ending.
		if row.Status == "passed" && c.selection.Kind == "turn" {
			return nil, nil
		}
		c.found = true
		return []launcher.TimelineRow{checkCause(row)}, nil
	}
	if !q.diagnostic && row.Visibility == "sealed" && record.Type == ledger.TypeValidationAttemptFinished {
		return nil, nil
	}
	code := row.Reason
	evidence := "recorded"
	switch record.Type {
	case ledger.TypeRuntimeTurnResult:
		if row.Status == "finished" || row.Status == "yielded" && (code == "task_boundary" || code == "money_limit") {
			return nil, nil
		}
	case ledger.TypeRuntimeContinuationChanged:
		p, err := ledger.DecodeRuntimeContinuationChanged(record.Payload)
		if err != nil {
			return nil, err
		}
		if p.StopReason == "task_boundary" || p.StopReason == "money_limit" {
			return nil, nil
		}
		if p.StopReason != "" {
			code = p.StopReason
		}
		if code == "" || code == "none" {
			return nil, nil
		}
	case ledger.TypeRuntimeCommandRequested:
		code = "command_started"
	case ledger.TypeRuntimeToolResult:
		p, err := ledger.DecodeRuntimeToolResult(record.Payload)
		if err != nil {
			return nil, err
		}
		if p.Outcome == "ok" {
			delete(c.admitted, p.ToolID)
			// Even a successful tool may have withheld results. The host
			// adds the vetoed notice, never the untrusted result body.
			switch row.Operation {
			case "command.run":
				code = "command_finished"
			case "service.read", "service.change":
				code = "service_finished"
			case "web.search":
				code = "web_searched"
			default:
				return nil, nil
			}
			break
		}
		code = "cause_detail_not_recorded_or_unavailable"
		if row.Operation == "web.search" && p.Outcome == "busy" {
			code = "busy"
		}
		if row.Operation == "checks.run" && p.EffectReceiptSequence == 0 && !c.admitted[p.ToolID] {
			code = "checks_refused_before_admission"
		}
		if c.owner != nil {
			raw, err := c.owner.ReadInspectionObject(ctx, record, "result")
			if err == nil && c.owner.InspectionVeto(JSON, raw) == Clean {
				var metadata struct {
					Error *struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if json.Unmarshal(raw, &metadata) == nil && metadata.Error != nil {
					// Only declared correction categories become public facts;
					// arbitrary result values and member paths are never echoed.
					if slices.Contains([]string{
						"checks_disabled", "checks_undeclared", "checks_invalid_names", "checks_read_scope", "checks_run_bound", "checks_time_bound", "checks_result_bound", "checks_input_bound", "checks_queue_full", "checks_native_capacity", "checks_capture_busy", "checks_recording_failed", "checks_recovery_pending", "checks_stopping",
						"checks_staging_capacity",
						"file_scratch_required", "file_git_unavailable", "file_inputs_unavailable", "file_inputs_stale", "file_workspace_unverified", "file_scratch_failed",
					}, metadata.Error.Code) {
						row.Reason = metadata.Error.Code
						if code != "checks_refused_before_admission" {
							code = metadata.Error.Code
						}
					}
				}
			}
		}
		if code == "cause_detail_not_recorded_or_unavailable" {
			evidence = "not_recorded"
		}
		delete(c.admitted, p.ToolID)
	case ledger.TypePromotionFailed:
	case ledger.TypeValidationAttemptFinished, ledger.TypeValidationRequestEnded, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded, ledger.TypeValidationHookRefused:
		switch record.Type {
		case ledger.TypeValidationRequestEnded:
			ended, err := ledger.DecodeValidationRequestEnded(record.Payload)
			if err != nil {
				return nil, err
			}
			if ended.Outcome == "finished" {
				return nil, nil
			}
		case ledger.TypeValidationMidTurnEnded:
			ended, err := ledger.DecodeValidationMidTurnEnded(record.Payload)
			if err != nil {
				return nil, err
			}
			if ended.Outcome == "finished" {
				return nil, nil
			}
			if ended.ResourceState == "quarantined" {
				code = "checks_native_quarantined"
			}
		}
		if row.Status == "passed" || row.Status == "succeeded" {
			return nil, nil
		}
		if row.Purpose == "mid_turn" {
			// Keep the notice's closed categories; unknown reasons use its default.
			switch code {
			case "checks_disabled", "unsupported_platform", "checks_invalid_names", "checks_undeclared", "checks_read_scope",
				"checks_run_bound", "checks_time_bound", "checks_result_bound", "checks_input_bound", "checks_queue_full",
				"checks_native_capacity", "checks_priority_waiting", "checks_policy_changed", "checks_cancelled",
				"checks_staging_capacity", "checks_storage_exposed", "checks_sandbox_unavailable", "checks_execution_incomplete", "checks_integrity",
				"checks_limit_cpu", "checks_limit_processes", "checks_limit_memory", "checks_build_unavailable",
				"checks_converter_unavailable", "checks_conversion_failed", "checks_build_recovery_pending",
				"checks_converter_recovery_pending", "checks_conversion_recovery_pending", "checks_seed_recovery_pending",
				"checks_interrupted", "checks_native_quarantined", "checks_content_invalid", "checks_recording_failed",
				"checks_cleanup_failed", "checks_stopping", "checks_recovery_pending", "checks_capture_busy",
				"checks_host_recovery_pending", "checks_host_include_denied", "checks_finished":
			case "interrupted":
				code = "checks_interrupted"
			case "definition_unavailable", "environment_unavailable", "subject_unavailable", "checks_adapter_unsupported":
				code = "checks_inputs_invalid"
			default:
				code = "checks_failed"
			}
		}
	case ledger.TypeRuntimePaidResult:
		if code == "" {
			return nil, nil
		}
	default:
		return nil, nil
	}
	if row.Visibility == "sealed" && !q.diagnostic {
		code = "cause_detail_not_recorded_or_unavailable"
		evidence = "not_recorded"
	}
	if code == "" {
		code = "cause_not_recorded"
		evidence = "not_recorded"
	}
	if slices.Contains([]string{"budget_exposure", "paid_prepare", "authority_lost"}, code) {
		evidence = "not_recorded"
	}
	row.Kind = "cause"
	row.Output = nil
	row.Cause = &launcher.InspectionCause{Class: "refused", Code: code, Evidence: evidence, Operation: row.Operation}
	if code == "command_started" || code == "command_finished" {
		row.Cause.Class = "command"
	} else if code == "web_searched" {
		row.Cause.Class = "search"
	}
	if c.owner != nil && row.ValidationID != (uuid.UUID{}) {
		row.Cause.LiveInHost = c.owner.InspectionRunLive(row.ValidationID)
	}
	c.found = true
	if code == "checks_recording_failed" {
		c.recordingFailure = true
	}
	return []launcher.TimelineRow{row}, nil
}

func checkCause(row launcher.TimelineRow) launcher.TimelineRow {
	code := row.Reason
	if row.Status == "passed" {
		code = "checks_finished"
	} else if code == "" {
		code = "checks_failed"
	}
	row.Kind = "cause"
	row.Cause = &launcher.InspectionCause{Class: "check", Code: code, Evidence: "recorded"}
	return row
}

func (q *Query) endCauses() []launcher.TimelineRow {
	c := q.causes
	c.ended = true
	var rows []launcher.TimelineRow
	if c.owner != nil && c.selection.Kind == "turn" {
		for _, live := range c.owner.InspectionCauses(c.selection.ID) {
			if live.TurnID != c.selection.ID || live.Code == "checks_recording_failed" && c.recordingFailure {
				continue
			}
			row := launcher.TimelineRow{Kind: "cause", AgentID: live.AgentID, ContextID: live.ContextID, TurnID: live.TurnID, ValidationID: live.RunID, Cause: &launcher.InspectionCause{Class: live.Class, Code: live.Code, Evidence: "live", ScopeKind: live.ScopeKind, ScopeID: live.ScopeID, RouteID: live.RouteID, CredentialScopeID: live.CredentialScopeID, Operation: live.Operation, LiveInHost: live.LiveInHost}}
			rows = append(rows, row)
			if len(rows) == launcher.MaxInspectionRows {
				break
			}
		}
	}
	if !c.found && len(rows) == 0 {
		rows = append(rows, launcher.TimelineRow{Kind: "cause", Cause: &launcher.InspectionCause{Class: "unavailable", Code: "cause_not_recorded", Evidence: "not_recorded"}})
	}
	return rows
}

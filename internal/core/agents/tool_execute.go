package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type loopToolEnvelope struct {
	Schema int                  `json:"schema"`
	ToolID uuid.UUID            `json:"tool_id"`
	Status string               `json:"status"`
	Data   any                  `json:"data,omitempty"`
	Error  *modelToolCorrection `json:"error,omitempty"`
}

func loopNativeOperation(operation string) bool {
	return onlineCall(operation) || isFolderChange(operation) || operation == "web.search" || operation == "command.run" || operation == "checks.run" || strings.HasPrefix(operation, "file.") || strings.HasPrefix(operation, "task.") && operation != "task.inspect" && operation != "task.list" || operation == "private.read" || operation == "private.write" || operation == "artifact.read"
}
func (r *loopRuntime) passiveGrant(t *loopTurn, inv *loopInvocation) (uuid.UUID, error) {
	s := r.service
	s.mu.Lock()
	defer s.mu.Unlock()
	bound := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	var grant uuid.UUID
	err := s.prepareHistoryLocked(t.ctx, &historyReadSet{}, &bound, true, func(reads *historyReadSet) error {
		grant = uuid.UUID{}
		for _, id := range s.ownGrantIDs(t.origin) {
			var err error
			if inv.folder.FolderID != (uuid.UUID{}) {
				err = s.authorizeFolder(t.ctx, reads, t.origin, id, inv.normalized.Operation, inv.folder.FolderID, s.p.through)
			} else {
				err = s.loopPassiveAuthority(t.ctx, reads, t.origin, ledger.RuntimeToolStarted{Operation: inv.normalized.Operation, GrantID: id}, s.p.through)
			}
			if err == nil {
				grant = id
				return nil
			} else if !errors.Is(err, ErrDenied) {
				return err
			}
		}
		return ErrDenied
	})
	return grant, err
}
func (r *loopRuntime) toolAuthority(t *loopTurn, inv *loopInvocation) error {
	if onlineCall(inv.normalized.Operation) || inv.normalized.Operation == "service.inspect" {
		return r.service.selectOnline(t, inv)
	}
	if inv.normalized.Operation == "web.search" {
		return r.service.selectSearchGrant(t, inv)
	}
	if inv.normalized.Operation == "command.run" {
		return r.service.selectCommand(t, inv)
	}
	if inv.normalized.Operation == "web.read" {
		site := inv.normalized.webAddress.Site()
		grant, err := r.service.webGrant(t.ctx, t.origin, site)
		if errors.Is(err, errWebUnlisted) {
			inv.correction = webCorrection(&webread.Failure{Cause: webread.SiteUnlisted, Site: site})
			return ErrDenied
		}
		inv.grant = grant
		return err
	}
	if inv.normalized.Operation == "checks.run" {
		return r.service.midTurnToolAuthority(t, inv)
	}
	if inv.normalized.Operation == "tools.discover" || inv.normalized.Operation == "task.list" || inv.folder.FolderID != (uuid.UUID{}) {
		grant, err := r.passiveGrant(t, inv)
		inv.grant = grant
		return err
	}
	if inv.normalized.Target == nil {
		return ErrDenied
	}
	target := *inv.normalized.Target
	if inv.normalized.Operation == "context.inspect" {
		target.Slots = []string{"continuation", "handoff", "memory", "transcript"}
	}
	if inv.normalized.Operation == "artifact.read" {
		s := r.service
		s.mu.Lock()
		defer s.mu.Unlock()
		bound := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
		var chain []grantRules
		err := s.prepareHistoryLocked(t.ctx, &historyReadSet{}, &bound, true, func(reads *historyReadSet) error {
			var err error
			chain, err = s.artifactAuthority(t.ctx, reads, t.origin, target.Artifact, uuid.UUID{}, s.p.through, nil)
			return err
		})
		if err == nil {
			inv.grant = chain[0].id
		}
		return err
	}
	grant, err := r.service.loopGrant(t.ctx, t.origin, inv.normalized.Operation, []ledger.Resource{target}, 0)
	if err == nil {
		inv.grant = grant
	}
	return err
}

func (r *loopRuntime) tool(t *loopTurn) error {
	if reason := r.service.loopBoundary(t); reason != "" {
		return r.noteStop(t, reason)
	}
	inv := &t.tools[0]
	if inv.completed {
		return r.deliverTool(t, inv)
	}
	denied := false
	if inv.correction != nil && (inv.correction.Web != nil || inv.correction.Code == "unrecognized" || inv.name == "tools_invoke_v1" && inv.correction.Field == "tool_path") {
		denied = true
	}
	for inv.started == nil {
		if err := r.eligibilityBoundary(t); err != nil {
			return err
		}
		if inv.correction != nil && inv.normalized.Operation == "checks.run" && inv.normalized.Target != nil {
			if err := r.midTurnDiscovery(t, inv); err != nil {
				if loopBusy(err) {
					return err
				}
				denied = true
			}
		}
		if inv.correction == nil && !denied {
			if err := r.toolAuthority(t, inv); err != nil {
				if loopBusy(err) {
					return err
				}
				if !errors.Is(err, ErrDenied) && !errors.Is(err, ErrNotBound) {
					return err
				}
				denied = true
			}
		}
		request := inv.normalized.Bytes
		operation, name := inv.normalized.Operation, inv.normalized.ToolName
		var target *ledger.Resource
		var grant, effect uuid.UUID
		if denied || inv.correction != nil {
			operation, name = "invalid_argument", inv.name
			if denied {
				operation, name = "unrecognized", "unrecognized"
			}
			digest := inv.rawSHA256
			if digest == (ledger.Digest{}) {
				digest = sha256.Sum256(inv.normalized.Bytes)
			}
			request = modelJSON(struct {
				Schema             int           `json:"schema"`
				ToolName           string        `json:"tool_name"`
				RawArgumentsSHA256 ledger.Digest `json:"raw_arguments_sha256"`
			}{1, name, digest})
		} else {
			target = inv.normalized.Target
			if loopNativeOperation(operation) {
				effect = inv.effectID
			} else {
				grant = inv.grant
			}
		}
		if err := r.eligibilityBoundary(t); err != nil {
			return err
		}
		owner, err := r.recordPending(t, ledger.ContinuationPending{Kind: "tool", ID: inv.id, CommandID: effect, ExpectedVersion: 1})
		if err != nil {
			return err
		}
		if owner.Snapshot.StopReason != "" {
			return ErrContinuationStale
		}
		ref, err := r.service.publishLoopObject(t.ctx, t.origin, t.credential, request)
		if err != nil {
			return err
		}
		start := ledger.RuntimeToolStarted{ToolID: inv.id, ParentTurnID: t.id, AttemptID: inv.attempt, ProviderCallID: inv.callID, ToolName: name, ToolSchema: 1, RequestObject: ref, RequestSHA256: ref.SHA256, Operation: operation, Target: target, GrantID: grant, EffectCommandID: effect}
		g, err := r.service.commitLoop(t.ctx, uuid.NewV7(), ledger.LoopSubmission{Schema: 6, Actor: "agent", Origin: t.origin, TurnID: t.id, Operation: "tool.begin", Arguments: ledger.LoopToolBeginArguments(start)}, nil)
		if !denied && (inv.folder.FolderID != (uuid.UUID{}) || operation == "web.read" || operation == "service.inspect") && errors.Is(err, ErrDenied) {
			// The grant was taken between selection and the start's commit.
			// Only the unrecognized form may now be recorded.
			denied = true
			continue
		}
		if err != nil {
			return err
		}
		inv.started = g
	}
	owner, err := r.recordPending(t, ledger.ContinuationPending{Kind: "tool", ID: inv.id, CommandID: inv.started.start.EffectCommandID, ExpectedVersion: 1, SourceSequence: int64(inv.started.first + 1)})
	if err != nil {
		return err
	}
	if owner.Snapshot.StopReason != "" {
		return ErrContinuationStale
	}
	inv.token = owner.token(inv.id)
	if inv.started.start.Operation == "unrecognized" {
		denied = true
	}
	var data any
	var receipt uint64
	outcome := "ok"
	var correction *modelToolCorrection
	if denied {
		outcome, correction = "denied", &modelToolCorrection{Code: "denied"}
		if inv.correction != nil && inv.correction.Web != nil {
			correction = inv.correction
		}
	} else if inv.correction != nil {
		outcome, correction = "invalid_argument", inv.correction
	} else {
		// A re-run after tool.result met a moved ledger tail resumes at the
		// journal write: the executed result is retained until tool.result
		// commits, and the tool never runs twice.
		if inv.executed == nil {
			if reason := r.service.loopBoundary(t); reason != "" {
				return r.noteStop(t, reason)
			}
			if err := r.eligibilityBoundary(t); err != nil {
				return err
			}
			if inv.normalized.Operation == "service.inspect" {
				data, err = r.inspectOnline(t, inv)
			} else if onlineCall(inv.normalized.Operation) {
				data, receipt, correction, err = r.runOnline(t, inv)
				if errors.Is(err, ErrRecoveryPending) {
					return ErrRecoveryPending
				}
			} else if inv.normalized.Operation == "command.run" {
				data, receipt, correction, err = r.runCommand(t, inv)
				if errors.Is(err, ErrRecoveryPending) {
					return ErrRecoveryPending
				}
			} else if inv.normalized.Operation == "checks.run" {
				data, receipt, err = r.checks(t, inv)
			} else if inv.normalized.Operation == "web.read" {
				data, correction, err = r.readWeb(t, inv)
			} else if inv.normalized.Operation == "web.search" {
				data, receipt, correction, err = r.runSearch(t, inv)
				if errors.Is(err, ErrRecoveryPending) {
					if loopBusy(err) {
						// Re-enter only the pending ending. A search never
						// parks the owning tool behind a paid slot.
						return nil
					}
					return err
				}
			} else if isFolderChange(inv.normalized.Operation) {
				data, receipt, correction, err = r.changeFolder(t, inv)
				if errors.Is(err, ErrRecoveryPending) {
					return err
				}
			} else if inv.folder.FolderID != (uuid.UUID{}) {
				data, correction, err = r.readFolder(t, inv)
			} else if strings.HasPrefix(inv.normalized.Operation, "file.") {
				data, receipt, err = r.file(t, inv)
			} else {
				data, receipt, err = r.coreTool(t, inv)
			}
			if loopBusy(err) || errors.Is(err, session.ErrEligibilityHeld) {
				return err
			}
			if inv.normalized.Operation == "checks.run" && errors.Is(err, ErrDenied) {
				return r.noteStop(t, "authority_lost")
			}
			executed := loopToolExecution{data: data, receipt: receipt, outcome: "ok"}
			if err != nil {
				executed.outcome = loopToolError(err)
				executed.correction = &modelToolCorrection{Code: executed.outcome}
				if correction != nil {
					executed.outcome, executed.correction = correction.Code, correction
				}
				var scratchRefusal *fileScratchRefusal
				if errors.As(err, &scratchRefusal) {
					executed.outcome = scratchRefusal.outcome
					executed.correction = &modelToolCorrection{Code: scratchRefusal.reason}
				}
				var refusal *midTurnRefusal
				if errors.As(err, &refusal) {
					executed.outcome = refusal.outcome
					executed.correction = &modelToolCorrection{Code: refusal.reason, Field: refusal.name, Allowed: refusal.allowed}
					if refusal.reason == "checks_content_invalid" {
						executed.correction = &modelToolCorrection{Code: "unavailable"}
					}
				}
			}
			inv.executed = &executed
			ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
			if _, err := queryHistory(context.Background(), r.service, &ids, func(reads *historyReadSet) (continuationState, error) {
				return r.service.continuationCallback(context.Background(), reads, inv.token)
			}); err != nil {
				return err
			}
		}
		data, receipt, outcome, correction = inv.executed.data, inv.executed.receipt, inv.executed.outcome, inv.executed.correction
		// Native effects and reads already checked their own authority. This
		// final gate also covers unlocked result formatting/catalogue disclosure.
		if outcome == "ok" || inv.online != nil && data != nil || correction != nil && (correction.Folder != nil || correction.Web != nil && inv.started.start.Operation != "web.search" || correction.Command != nil) {
			if e := r.recheckTool(t, inv); e != nil {
				data = nil
				outcome, correction = "denied", &modelToolCorrection{Code: "denied"}
			}
		}
	}
	_, err = r.recordToolResult(t, inv, outcome, data, correction, receipt)
	if err != nil {
		return err
	}
	return r.deliverTool(t, inv)
}

func (r *loopRuntime) deliverTool(t *loopTurn, inv *loopInvocation) error {
	raw, outcome := inv.delivery, inv.resultOutcome
	var delivered struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(raw, &delivered) != nil {
		return ErrIntegrity
	}
	if outcome == "unknown_effect" {
		return r.noteStop(t, "unresolved_result")
	}
	owner, err := r.completeOwner(t, inv.token, nil)
	if err != nil {
		return err
	}
	r.mu.Lock()
	current := t.owner.Version == owner.Snapshot.Version
	r.mu.Unlock()
	if !current {
		return ErrContinuationStale
	}
	isError := delivered.Status != "ok"
	t.toolResults = append(t.toolResults, providers.Block{Type: "tool_result", ToolUseID: inv.callID, Content: []providers.Text{{Type: "text", Text: string(raw)}}, IsError: &isError})
	r.mu.Lock()
	t.tools = t.tools[1:]
	remaining := len(t.tools)
	r.mu.Unlock()
	if remaining == 0 {
		next := t.request
		next.Messages = append(slices.Clone(next.Messages), providers.Message{Role: "user", Content: t.toolResults})
		if _, err := requestStorageBound(next); err != nil {
			return err
		}
		t.request, t.toolResults = next, nil
	}
	return nil
}
func loopToolError(err error) string {
	var revision *RevisionError
	var assignment *AssignmentError
	switch {
	case errors.Is(err, errLoopUnknownEffect):
		return "unknown_effect"
	case errors.Is(err, ErrDenied), errors.Is(err, ErrNotBound):
		return "denied"
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, workspace.ErrBusy), errors.Is(err, workspace.ErrMergeBackPending):
		return "busy"
	case errors.Is(err, errLoopFileConflict), errors.As(err, &revision), errors.As(err, &assignment):
		return "conflict"
	case errors.Is(err, ErrInvalid):
		return "invalid_argument"
	default:
		return "unavailable"
	}
}
func (r *loopRuntime) recheckTool(t *loopTurn, inv *loopInvocation) error {
	if reason := r.service.loopBoundary(t); reason != "" {
		return ErrDenied
	}
	return r.toolResultAuthority(t.ctx, t, inv)
}

func (r *loopRuntime) toolResultAuthority(ctx context.Context, t *loopTurn, inv *loopInvocation) error {
	s := r.service
	if inv.online != nil {
		return s.onlineBoundary(ctx, t, inv, nil)
	}
	if inv.normalized.Operation == "command.run" {
		return s.commandBoundary(ctx, t, inv)
	}
	if inv.normalized.Operation == "web.read" {
		return s.webDisclosure(ctx, t, inv)
	}
	if inv.normalized.Operation == "web.search" {
		return s.searchDisclosure(ctx, t, inv)
	}
	if inv.normalized.Operation == "checks.run" {
		bound := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
		release, err := s.acquireScope(ctx, keyFor(bound, "context"))
		if err != nil {
			return err
		}
		defer release()
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.prepareHistoryLocked(ctx, &historyReadSet{}, &bound, true, func(reads *historyReadSet) error {
			if _, err := s.continuationCallback(ctx, reads, inv.token); err != nil {
				return err
			}
			if err := s.guardedContinuation(ctx, reads, t.origin, t.id, "tool", inv.id, inv.started.start.EffectCommandID, s.p.through); err != nil {
				return err
			}
			if err := s.guardEligibility(t.origin, eligibilityWork{turn: t.id}, s.p.through); err != nil {
				return err
			}
			return s.loopPassiveAuthority(ctx, reads, t.origin, ledger.RuntimeToolStarted{Operation: "checks.run", Target: inv.normalized.Target, GrantID: inv.grant}, s.p.through)
		})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bound := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	return s.prepareHistoryLocked(ctx, &historyReadSet{}, &bound, true, func(reads *historyReadSet) error {
		if inv.folder.FolderID != (uuid.UUID{}) {
			if isFolderChange(inv.normalized.Operation) {
				if _, err := s.continuationCallback(ctx, reads, inv.token); err != nil {
					return err
				}
				if err := s.guardedContinuation(ctx, reads, t.origin, t.id, "tool", inv.id, inv.started.start.EffectCommandID, s.p.through); err != nil {
					return err
				}
				if err := s.guardEligibility(t.origin, eligibilityWork{turn: t.id}, s.p.through); err != nil {
					return err
				}
			}
			return s.authorizeFolder(ctx, reads, t.origin, inv.grant, inv.normalized.Operation, inv.folder.FolderID, s.p.through)
		}
		if inv.normalized.Operation == "artifact.read" {
			_, err := s.artifactAuthority(ctx, reads, t.origin, inv.normalized.Target.Artifact, inv.grant, s.p.through, nil)
			return err
		}
		return s.loopPassiveAuthority(ctx, reads, t.origin, ledger.RuntimeToolStarted{Operation: inv.normalized.Operation, Target: inv.normalized.Target, GrantID: inv.grant}, s.p.through)
	})
}
func (r *loopRuntime) recordToolResult(t *loopTurn, inv *loopInvocation, outcome string, data any, correction *modelToolCorrection, receipt uint64) ([]byte, error) {
	id := inv.started.start.ToolID
	value := loopToolEnvelope{Schema: 1, ToolID: id, Status: "ok", Data: data}
	if correction != nil {
		value.Status, value.Data, value.Error = "error", nil, correction
		if onlineCall(inv.started.start.Operation) {
			value.Data = data
		}
	}
	if correction != nil && correction.Allowed != "" && inv.normalized.Operation == "checks.run" {
		if err := r.service.midTurnToolAuthority(t, inv); err != nil {
			outcome, correction = "denied", &modelToolCorrection{Code: "denied"}
			value = loopToolEnvelope{Schema: 1, ToolID: id, Status: "error", Error: correction}
		}
	}
	raw := modelJSON(value)
	action := onlineCall(inv.started.start.Operation)
	if reply, ok := value.Data.(onlineData); ok && action && int64(len(raw)) > t.policy.MaxResultBytes {
		reply.Truncated, reply.Data = true, nil
		value.Data = reply
		raw = modelJSON(value)
	}
	if int64(len(raw)) > t.policy.MaxResultBytes {
		if action {
			if outcome != "unknown_effect" && outcome != "denied" {
				outcome = "unavailable"
			}
			correction = &modelToolCorrection{Code: outcome}
		} else if correction != nil && correction.Folder != nil {
			// Even an escaped path alone may exceed the turn's bound.
			correction = &modelToolCorrection{Code: outcome, Folder: &folderFailure{Cause: correction.Folder.Cause}}
		} else {
			outcome = "too_large"
			correction = &modelToolCorrection{Code: outcome}
			if inv.normalized.Operation == "folder.read" {
				correction.Folder = &folderFailure{Cause: "folder_not_text"}
			}
		}
		value = loopToolEnvelope{Schema: 1, ToolID: id, Status: "error", Error: correction}
		raw = modelJSON(value)
	}
	if int64(len(raw)) > t.policy.MaxResultBytes {
		return nil, ErrTooLarge
	}
	var ref ledger.ObjectRef
	var err error
	fixed := loopRefusal{Schema: 1, ToolID: id, Status: "error"}
	if correction != nil {
		fixed.Error.Code = correction.Code
	}
	if correction != nil && value.Data == nil && correction.OnlineCause == "" && correction.Folder == nil && correction.Web == nil && correction.Command == nil && correction.Field == "" && correction.Allowed == "" && loopMetadata(fixed) {
		raw = modelJSON(fixed)
		ref, err = r.service.publishLoopMetadata(context.Background(), t.origin, t.credential, fixed)
	} else {
		ref, err = r.service.publishLoopObject(context.Background(), t.origin, t.credential, raw)
	}
	if err != nil {
		// No content-bearing fallback: only this fixed refusal may survive a
		// revoked borrow or a literal credential echo in tool/file output.
		if outcome != "unknown_effect" || inv.started.start.Operation != "web.search" && !action {
			outcome = "unavailable"
		}
		fixed := loopRefusal{Schema: 1, ToolID: id, Status: "error", Error: loopFixedError{Code: outcome}}
		raw = modelJSON(fixed)
		ref, err = r.service.publishLoopMetadata(context.Background(), t.origin, t.credential, fixed)
		if outcome != "unknown_effect" {
			if stopErr := r.noteStop(t, "content_invalid"); stopErr != nil {
				return nil, stopErr
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if correction == nil && outcome == "ok" || action && value.Data != nil || correction != nil && (correction.Folder != nil || correction.Command != nil ||
		correction.Web != nil && inv.started.start.Operation == "web.read" ||
		correction.Allowed != "" && inv.normalized.Operation == "checks.run") {
		if e := r.toolResultAuthority(context.Background(), t, inv); e != nil {
			outcome = "denied"
			fixed := loopRefusal{Schema: 1, ToolID: id, Status: "error", Error: loopFixedError{Code: outcome}}
			raw = modelJSON(fixed)
			ref, err = r.service.publishLoopMetadata(context.Background(), t.origin, t.credential, fixed)
			if err != nil {
				return nil, err
			}
		}
	}
	_, err = r.service.commitLoop(context.Background(), uuid.NewV7(), ledger.LoopSubmission{Schema: 6, Actor: "core", Origin: t.origin, TurnID: t.id, Operation: "tool.result", ExpectedVersion: 1, Arguments: ledger.LoopToolResultArguments{ToolID: id, StartedSequence: int64(inv.started.first + 1), Outcome: outcome, ResultObject: ref, EffectReceiptSequence: int64(receipt)}}, nil)
	if err == nil {
		r.mu.Lock()
		if !inv.counted {
			t.toolCalls++
			inv.counted = true
		}
		r.mu.Unlock()
		inv.started, inv.executed = nil, nil
		inv.completed, inv.delivery, inv.resultOutcome = true, raw, outcome
	}
	return raw, err
}
func (r *loopRuntime) stopTool(t *loopTurn, inv *loopInvocation) error {
	if inv.started == nil {
		return nil
	}
	if onlineCall(inv.started.start.Operation) {
		g, err := r.service.lookupOnline(context.Background(), inv.started.start)
		if err != nil {
			return err
		}
		var receipt uint64
		outcome := "denied"
		if g != nil {
			receipt = g.sequence
			if g.end().Outcome == "unknown" {
				outcome = "unknown_effect"
			}
		}
		_, err = r.recordToolResult(t, inv, outcome, nil, &modelToolCorrection{Code: outcome}, receipt)
		return err
	}
	if inv.started.start.Operation == "web.search" {
		end, err := r.service.endSearch(t, inv)
		if err != nil {
			return err
		}
		outcome := "unavailable"
		if end.kind == "unknown" {
			outcome = "unknown_effect"
		}
		_, err = r.recordToolResult(t, inv, outcome, nil, &modelToolCorrection{Code: outcome}, end.receipt)
		return err
	}
	if inv.started.start.Operation == "command.run" {
		p, err := r.service.lookupCommand(context.Background(), inv.started.start.EffectCommandID)
		if err != nil {
			return err
		}
		outcome := "unavailable"
		if p.End != nil && p.End.Outcome == "unknown" {
			outcome = "unknown_effect"
		}
		_, err = r.recordToolResult(t, inv, outcome, nil, &modelToolCorrection{Code: outcome}, p.EndSequence)
		return err
	}
	if isFolderChange(inv.started.start.Operation) {
		status, err := r.service.lookupFolder(context.Background(), inv.started.start.EffectCommandID)
		if err != nil {
			return err
		}
		if status.intent != nil && status.decision.Sequence == 0 {
			return ErrRecoveryPending
		}
		outcome := "unavailable"
		if status.decision.Outcome == "unknown" {
			outcome = "unknown_effect"
		}
		_, err = r.recordToolResult(t, inv, outcome, nil, &modelToolCorrection{Code: outcome}, status.decision.Sequence)
		return err
	}
	if inv.started.start.Operation == "checks.run" {
		sequence, err := r.service.stopMidTurn(context.Background(), inv.started.start.EffectCommandID, "cancelled", "checks_cancelled")
		if err != nil {
			return err
		}
		_, err = r.recordToolResult(t, inv, "unavailable", nil, &modelToolCorrection{Code: "unavailable"}, sequence)
		return err
	}
	s := r.service
	var sequence uint64
	outcome := "unavailable"
	if effect := inv.started.start.EffectCommandID; effect != (uuid.UUID{}) {
		s.mu.Lock()
		var match commandMatch
		var work scopedWorkState
		bound := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
		err := s.prepareHistoryLocked(context.Background(), &historyReadSet{}, &bound, true, func(reads *historyReadSet) error {
			work = scopedWorkState{}
			var err error
			match, err = s.findCommand(context.Background(), reads, effect, 0, s.p.through)
			if err == nil && match.scoped != nil && match.scoped.admission != nil {
				work, _, err = s.loadWork(context.Background(), reads, match.scoped.admission.WorkID, s.p.through)
			}
			return err
		})
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if match.found {
			if match.scoped == nil {
				return ErrIntegrity
			}
			sequence = match.scoped.first + uint64(match.scoped.receiptIndex)
			if match.scoped.admission != nil {
				if work.ended {
					sequence = work.receipt.Sequence
					if work.outcome == "unknown" {
						outcome = "unknown_effect"
					}
				} else {
					nativeOutcome := "released_unsent"
					if work.dispatched {
						nativeOutcome, outcome = "unknown", "unknown_effect"
					}
					receipt, err := s.EndLocal(context.Background(), LocalEnding{CommandID: uuid.NewV7(), WorkID: work.admission.WorkID, ExpectedVersion: uint64(work.version), Outcome: nativeOutcome})
					if err != nil {
						return err
					}
					sequence = receipt.Sequence
				}
			}
		}
	}
	if inv.executed != nil {
		executed := *inv.executed
		if executed.receipt != 0 {
			sequence = executed.receipt
		}
		_, err := r.recordToolResult(t, inv, executed.outcome, executed.data, executed.correction, sequence)
		return err
	}
	_, err := r.recordToolResult(t, inv, outcome, nil, &modelToolCorrection{Code: outcome}, sequence)
	return err
}

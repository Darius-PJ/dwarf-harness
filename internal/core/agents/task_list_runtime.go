package agents

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// An activation is intentionally not reconstructed from history. The scheduler
// owns the first group of fields under runtime.mu. Only one worker at a time
// uses the second group; pending survives a busy native admission.
type taskListRun struct {
	agent, id                      uuid.UUID
	deadline                       int64
	running, expired, cancel, hold bool
	waitGeneration                 uint64
	turn, completed                *loopTurn
	owner                          uuid.UUID
	ownerFailed                    *ledger.TaskListEndArguments

	pending   ledger.TaskListTurnArguments
	last      ledger.TaskBinding
	before    listProgress
	unchanged int
	refusal   *ledger.TaskListEndArguments
}

type listProgress struct {
	handoff   Head
	scratches []workspace.ContextScratch
}

func (s *Service) listProgress(t ledger.RuntimeTaskChanged, trees listTrees) (listProgress, error) {
	b := t.Assignment.Assignee
	var p listProgress
	if scope := s.p.scopes[scopeKey{b.AgentID, b.ContextID}]; scope != nil {
		p.handoff = scope.heads["handoff"]
	}
	var err error
	p.scratches, err = trees.get(b.ContextID)
	return p, err
}

func (p listProgress) changed(before listProgress) bool {
	if p.handoff.Bytes != 0 && p.handoff != before.handoff {
		return true
	}
	for _, scratch := range p.scratches {
		tip := scratch.AnchorTree
		for _, prev := range before.scratches {
			if prev.ScratchID == scratch.ScratchID {
				tip = prev.TipTree
				break
			}
		}
		if tip != scratch.TipTree {
			return true
		}
	}
	return false
}

func (r *loopRuntime) listTurnFinished(t *loopTurn) {
	run := r.lists[t.origin.AgentID]
	if run == nil || run.turn != t && run.owner != t.id {
		return
	}
	broken := t.terminalError != nil || t.ending == nil
	if run.turn == t {
		run.turn = nil
		if !broken {
			run.completed = t
			return
		}
	} else {
		run.owner, run.hold = uuid.UUID{}, false
		if !broken && t.ending.outcome != "failed" && t.ending.outcome != "interrupted" {
			return
		}
	}
	run.ownerFailed = &ledger.TaskListEndArguments{Reason: "turn_failed", TurnID: t.id, TaskBinding: t.settings.TaskBinding}
}

func listStop(t ledger.RuntimeTaskChanged, reason, cause string, related uuid.UUID) ledger.TaskListEndArguments {
	end := ledger.TaskListEndArguments{Reason: reason, Cause: cause, RelatedTaskID: related}
	if t.Assignment != nil {
		end.TaskBinding = new(listBinding(t))
	}
	return end
}

func (r *loopRuntime) selectListTask(ctx context.Context, reads *historyReadSet, tasks []scopedTaskState, last ledger.TaskBinding) (scopedTaskState, ledger.TaskListEndArguments, error) {
	var end ledger.TaskListEndArguments
	for _, task := range tasks {
		if task.record.State == "active" && listBinding(task.record) == last {
			return task, end, nil
		}
	}
	for _, task := range tasks {
		t := task.record
		switch t.State {
		case "submitted":
			if err := guardReviewTask(r.service.p.reviews[t.TaskID], taskRules(t), "complete"); err != nil {
				end = listStop(t, "review_needed", "", uuid.UUID{})
			}
			return task, end, nil
		case "active":
			return task, end, nil
		}
		state, reason, err := r.service.taskReadiness(ctx, reads, t, nil, true)
		if err != nil || state != "waiting_blocked" {
			return task, end, err
		}
		switch reason {
		case "dependency":
			continue
		case "input":
			reason = "answer_needed"
		case "explicit_hold":
			reason = "decision_needed"
		case "review":
			reason = "review_needed"
		default:
			reason = "prerequisite_missing"
		}
		return task, listStop(t, reason, "", uuid.UUID{}), nil
	}
	end.Reason = "list_done"
	if len(tasks) != 0 {
		end.Reason = "no_ready_task"
	}
	return scopedTaskState{}, end, nil
}

func (run *taskListRun) judge(ctx context.Context, s *Service, reads *historyReadSet, trees listTrees, t *loopTurn) (int, ledger.TaskListEndArguments, error) {
	end := ledger.TaskListEndArguments{TurnID: t.id, TaskBinding: &run.last}
	switch {
	case t.ending.outcome == "cancelled":
		end.Reason = "turn_cancelled"
	case t.ending.reason == "money_limit":
		end.Reason = "money_limit"
	case t.ending.outcome == "interrupted" || t.ending.outcome == "failed" && t.ending.reason != "loop_limit":
		end.Reason = "turn_failed"
	}
	if end.Reason != "" {
		return 0, end, nil
	}
	task, found, err := s.loadTask(ctx, reads, run.last.TaskID, s.p.through)
	if err != nil {
		return 0, end, err
	}
	switch {
	case task.record.State == "failed":
		end.Reason = "task_failed"
	case task.record.State == "cancelled":
		end.Reason = "task_cancelled"
	case !found || task.record.Assignment == nil || listBinding(task.record) != run.last:
		end.Reason = "assignment_changed"
	case task.record.State == "active":
		after, err := s.listProgress(task.record, trees)
		if err != nil {
			return 0, end, err
		}
		if !after.changed(run.before) {
			if run.unchanged != 0 {
				end.Reason = "no_progress"
			}
			return run.unchanged + 1, end, nil
		}
	}
	return 0, end, nil
}

func listEnd(end ledger.TaskListEndArguments) listDecision {
	return listDecision{action: "end", arguments: end}
}

// Called under Service.mu, which also orders changes of activation. All
// history and workspace misses restart this decision at the refreshed tail.
func (r *loopRuntime) listBoundary(ctx context.Context, reads *historyReadSet, trees listTrees, state taskListState, run *taskListRun) (listDecision, error) {
	s := r.service
	r.mu.Lock()
	active := !r.stopping && r.lists[run.agent] == run
	completed, failed := run.completed, run.ownerFailed
	hold := run.hold || validID(run.owner) || r.messages[run.agent] != 0
	r.mu.Unlock()
	if !active || s.loopClosing || state.snapshot.State != "on" || run.id != state.snapshot.RunID {
		return listDecision{}, nil
	}
	// A broken quantum can leave native work for recovery. Disarm the
	// activation durably; the unended work still prevents a fresh start.
	if failed != nil {
		return listEnd(*failed), nil
	}
	if w, ok := s.p.work[state.lastTurn.TurnID]; ok && !w.ended {
		// A failed finish or uncertain start needs native recovery first.
		return listDecision{}, &TaskListRefusal{Code: "turn_unended"}
	}
	if run.refusal != nil {
		return listEnd(*run.refusal), nil
	}
	d := listDecision{wait: true}
	if completed != nil {
		count, end, err := run.judge(ctx, s, reads, trees, completed)
		if err != nil || end.Reason != "" {
			return listEnd(end), err
		}
		d.judged, d.unchanged = true, count
	}
	if hold {
		return d, nil
	}
	task, end, err := r.selectListTask(ctx, reads, s.assignedTasks(run.agent), run.last)
	if err != nil || end.Reason != "" && end.Reason != "prerequisite_missing" {
		return listEnd(end), err
	}
	t := task.record
	binding := listBinding(t)
	origin := s.listOrigin(t)
	pending := validID(run.pending.TurnID)
	if pending && (binding != run.pending.TaskBinding || t.State != "active") {
		return listEnd(ledger.TaskListEndArguments{Reason: "start_refused", Cause: "unavailable", TurnID: run.pending.TurnID, TaskBinding: &run.pending.TaskBinding}), nil
	}
	d.task, d.wait, d.session = task, false, origin.SessionID
	if t.State != "submitted" {
		now, err := s.samplePaidLocked()
		if err != nil {
			return listEnd(listStop(t, "start_refused", "integrity", uuid.UUID{})), nil
		}
		missing, err := r.listNeeds(ctx, reads, task, now)
		if err != nil {
			return d, err
		}
		if len(missing) > 0 {
			return listEnd(listStop(t, "prerequisite_missing", missing[0].Cause, uuid.UUID{})), nil
		}
		if end.Reason != "" {
			return listEnd(end), nil
		}
		if run.last != binding {
			end, err := s.listDependencies(ctx, reads, trees, t)
			if err != nil || end.Reason != "" {
				return listEnd(end), err
			}
		}
		if reason := state.limit(now, pending); reason != "" {
			return listEnd(listStop(t, reason, "", uuid.UUID{})), nil
		}
		ready, _, err := s.operationReadiness(ctx, reads, origin, "turn.start", listTurnTarget(origin), true)
		if err != nil {
			return d, err
		}
		if ready == "ready_queued" {
			d.wait = true
			return d, nil
		}
		if ready != "ready" {
			return listEnd(listStop(t, "prerequisite_missing", "", uuid.UUID{})), nil
		}
		if t.State == "active" {
			d.before, err = s.listProgress(t, trees)
			if !pending {
				d.action = "turn"
				d.arguments = ledger.TaskListTurnArguments{TaskBinding: binding, TurnID: uuid.NewV7()}
			}
			return d, err
		}
	}
	operation, cause := "task.start", "right_task_start"
	if t.State == "submitted" {
		operation, cause = "task.complete", "right_task_complete"
	}
	d.grant, err = s.loopGrantLocked(ctx, reads, origin, operation, []ledger.Resource{{Kind: "task", TaskID: t.TaskID}}, 0)
	if errors.Is(err, ErrDenied) {
		return listEnd(listStop(t, "prerequisite_missing", cause, uuid.UUID{})), nil
	}
	return d, err
}

var errListReplan = &TaskListRefusal{Code: "boundary_changed"}

// Revalidate the decision immediately before a scoped append. An unchanged
// prefix fixes assignment, order, rights and limits, but not the RAM hold or
// the clock. A changed prefix sends the worker back to the whole decision.
func (r *loopRuntime) listGuard(run *taskListRun, through uint64, completion bool) func() error {
	return func() error {
		s := r.service
		r.mu.Lock()
		active := r.lists[run.agent] == run && !r.stopping && !run.hold && !validID(run.owner) && run.ownerFailed == nil && r.messages[run.agent] == 0
		r.mu.Unlock()
		if !active || s.loopClosing || through != s.p.through {
			return errListReplan
		}
		if !completion {
			now, err := s.deps.reviewClock()
			if err != nil || now >= run.deadline || now < max(s.reviewSample, s.p.reviewFloor) {
				return errListReplan
			}
		}
		return nil
	}
}

func listMutation(t ledger.RuntimeTaskChanged, action string) TaskMutation {
	return TaskMutation{CommandID: uuid.NewV7(), TaskID: t.TaskID, ExpectedVersion: uint64(t.Version), ExpectedAssignmentID: t.Assignment.AssignmentID, ExpectedGeneration: t.Assignment.Generation, Action: action}
}

func listRefusalCause(err error) string {
	var cause *RefusalCause
	switch {
	case errors.As(err, &cause):
		if validScopedToken(cause.Code) {
			return cause.Code
		}
		return "unavailable"
	case errors.Is(err, ErrDenied):
		return "denied"
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, session.ErrEligibilityHeld):
		return "eligibility_held"
	case errors.Is(err, ErrIntegrity):
		return "integrity"
	default:
		return "unavailable"
	}
}

// A start releases its own temporary reservations, which also signal the
// scheduler. Like a quantum, park after those signals unless another holder
// released capacity during the attempt. Zero means retry without parking.
func (r *loopRuntime) listParkCheck() func() uint64 {
	s := r.service
	s.mu.Lock()
	preparing, holds, releases := s.preparing, maps.Clone(s.p.book.preparing), r.releases.Load()
	s.mu.Unlock()
	return func() uint64 {
		s.mu.Lock()
		defer s.mu.Unlock()
		generation := r.generation.Load()
		if preparing != s.preparing || releases != r.releases.Load() || !maps.Equal(holds, s.p.book.preparing) {
			return 0
		}
		return generation
	}
}

func (r *loopRuntime) listStep(run *taskListRun) {
	ctx, s := context.Background(), r.service
	var parked uint64
	defer func() {
		r.mu.Lock()
		r.starting--
		run.running, run.waitGeneration = false, parked
		r.changedLocked()
		r.mu.Unlock()
		// Revisit a wake received while this worker was running, without
		// generating a new release and immediately retrying our own busy.
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}()
	for {
		s.mu.Lock()
		generation := r.generation.Load()
		d, group, err := s.listJournalLocked(ctx, run.agent, uuid.NewV7(), func(reads *historyReadSet, trees listTrees, state taskListState) (listDecision, error) {
			return r.listBoundary(ctx, reads, trees, state, run)
		})
		r.mu.Lock()
		active := r.lists[run.agent] == run && !r.stopping
		if active && err == nil && d.judged {
			run.completed, run.unchanged = nil, d.unchanged
		}
		ended := group != nil && d.action == "end"
		disarmed := err == nil && !d.wait && d.task.record.Assignment == nil
		if active && (ended || disarmed || err != nil && !finishBusy(err)) {
			delete(r.lists, run.agent)
			r.failure = errors.Join(r.failure, err)
			active = false
		}
		r.mu.Unlock()
		s.mu.Unlock()
		if !active {
			return
		}
		if d.wait || err != nil {
			parked = generation
			return
		}
		t := d.task.record
		b := t.Assignment.Assignee
		ids := submissionIDs{b.AgentID, d.session, b.ContextID}
		park := r.listParkCheck()
		if t.State == "active" {
			if group != nil {
				run.pending = d.arguments.(ledger.TaskListTurnArguments)
				d.through = group.first + 2
			}
			if run.last != run.pending.TaskBinding {
				run.unchanged = 0
			}
			run.before = d.before
			setting := r.settings[Binding(b)]
			input := listInput(d.task, setting, run.pending.TurnID)
			r.mu.Lock()
			r.bindingLists[input.TurnID] = run
			r.mu.Unlock()
			_, err = r.start(ctx, &historyReadSet{}, ids, uuid.NewV7(), input, nil, run, d.through)
			r.mu.Lock()
			delete(r.bindingLists, input.TurnID)
			r.mu.Unlock()
			if err == nil {
				run.last, run.pending = run.pending.TaskBinding, ledger.TaskListTurnArguments{}
				return
			}
		} else {
			m := listMutation(t, "start")
			if t.State == "submitted" {
				m.Action, m.Submission = "complete", t.Submission
			}
			m.GrantID = d.grant
			_, err = s.executeScopedGuarded(ctx, scopedCaller{actor: "agent", binding: Binding(b), fixed: ids}, "task."+m.Action, m, r.listGuard(run, d.through, m.Action == "complete"))
		}
		if err == nil || errors.Is(err, errListReplan) {
			continue
		}
		if finishBusy(err) {
			parked = park()
			s.mu.Lock()
			if d.through != s.p.through || run.deadline <= s.reviewSample {
				parked = 0
			}
			s.mu.Unlock()
			return
		}
		end := listStop(t, "start_refused", listRefusalCause(err), uuid.UUID{})
		end.TurnID = run.pending.TurnID
		if errors.Is(err, ErrReviewRequired) {
			end.Reason, end.Cause = "review_needed", ""
		}
		run.refusal = &end
	}
}

func listInput(task scopedTaskState, setting LoopContextSettings, id uuid.UUID) session.MessageSend {
	t, ref := task.record, listDescription(task)
	text := fmt.Sprintf(`Core started this turn from your task list; it is not a message from the owner.
Task: %s
task_id %s  assignment_id %s  generation %d  version %d
description: source_sequence %d  sha256 %s  bytes %d
This turn allows at most %d model calls and %d tool calls.
Work only on this task.
- Not finished: write where you are in this context's handoff (core_memory_v1, slot handoff) and end the turn. Core starts another turn on this task.
- You need an answer or a decision from the owner: use core_task_v1, action wait, wait_reason input (an answer) or explicit_hold (a decision), then end the turn.
- Done: use core_task_v1, action submit. The submission is an artifact you may read; the description reference above is accepted when you have no other. A final answer alone does not finish the task.`, setting.DisplayTitle, t.TaskID, t.Assignment.AssignmentID, t.Assignment.Generation, t.Version, ref.SourceSequence, ref.SHA256, ref.Bytes, setting.Policy.MaxModelCalls, setting.Policy.MaxToolCalls)
	return session.MessageSend{TurnID: id, Text: text, Artifacts: []ledger.ArtifactRef{ref}}
}

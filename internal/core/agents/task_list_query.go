package agents

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// TaskListStatus is a trusted colony-owner query, not an agent entrance.
func (s *Service) TaskListStatus(ctx context.Context, agentID uuid.UUID) (TaskListView, error) {
	return queryHistory(ctx, s, nil, func(*historyReadSet) (TaskListView, error) {
		if _, ok := s.p.agents[agentID]; !ok {
			return TaskListView{}, ErrNotBound
		}
		run := s.p.taskLists[agentID]
		if run.unsupported {
			return TaskListView{}, &TaskListRefusal{Code: "unsupported"}
		}
		if run.snapshot.Version == 0 {
			return TaskListView{}, &TaskListRefusal{Code: "no_run"}
		}
		view := TaskListView{AgentID: agentID, Change: run.snapshot, LastTurn: run.lastTurn, ThroughSequence: s.p.through,
			SettledMicros: paidInteger(run.settled).String(), HeldMicros: paidInteger(run.held).String(), RemainingMicros: run.remaining().String()}
		if view.Change.TaskBinding != nil {
			view.Change.TaskBinding = new(*view.Change.TaskBinding)
		}
		if r := s.loop; r != nil {
			r.mu.Lock()
			live := r.lists[agentID]
			view.Armed = live != nil && !r.stopping
			view.Holding = view.Armed && live.hold
			view.TurnRunning = r.turns[run.lastTurn.TurnID] != nil
			r.mu.Unlock()
		}
		if w, ok := s.p.work[run.lastTurn.TurnID]; ok && !w.ended {
			view.TurnRunning = true
		}
		return view, nil
	})
}

// SetTaskList is for the authenticated colony owner only. Native request
// retries resolve before any dry run and never arm, clear a hold or cancel.
func (s *Service) SetTaskList(ctx context.Context, req TaskListRequest) (TaskListResult, error) {
	var result TaskListResult
	if !validID(req.AgentID) || !validID(req.CommandID) {
		return result, ErrInvalid
	}
	var args any = ledger.TaskListEmptyArguments{}
	switch req.Action {
	case "on":
		if _, err := req.Limits.Encode(); err != nil {
			return result, &TaskListRefusal{Code: "invalid_limits"}
		}
		args = req.Limits
	case "resume", "off", "stop":
		if req.Limits != (ledger.TaskListOnArguments{}) {
			return result, &TaskListRefusal{Code: "invalid_limits"}
		}
	default:
		return result, ErrInvalid
	}
	if err := s.enter(ctx); err != nil {
		return result, err
	}
	defer s.active.Done()
	s.mu.Lock()
	r := s.loop
	d, group, err := s.listJournalLocked(ctx, req.AgentID, req.CommandID, func(reads *historyReadSet, trees listTrees, run taskListState) (listDecision, error) {
		var d listDecision
		m, err := s.findCommand(ctx, reads, req.CommandID, 0, s.p.through)
		if err != nil {
			return d, err
		}
		if m.found {
			if m.taskList == nil {
				return d, ErrCommandMismatch
			}
			sub := m.taskList.receipt.Submission
			a := s.p.agents[req.AgentID]
			origin := ledger.Origin{AgentID: req.AgentID, SessionID: a.session, ContextID: a.general}
			if sub.Actor != "owner" || sub.Origin != origin || sub.Operation != "task_list."+req.Action || !sameScopedValue(sub.Arguments, args) {
				return d, ErrCommandMismatch
			}
			return listDecision{prior: m.taskList}, nil
		}
		if r == nil || s.loopClosing {
			return d, ErrUnavailable
		}
		r.mu.Lock()
		live := r.lists[req.AgentID]
		stopping, held := r.stopping, live != nil && live.hold
		running := r.turns[run.lastTurn.TurnID] != nil
		r.mu.Unlock()
		if stopping {
			return d, ErrClosed
		}
		if req.Action != "on" && run.snapshot.Version == 0 {
			return d, &TaskListRefusal{Code: "no_run"}
		}
		if req.Action == "off" || req.Action == "stop" {
			if req.Action == "stop" && run.snapshot.Reason == "owner_off" {
				if w, ok := s.p.work[run.lastTurn.TurnID]; running || ok && !w.ended {
					return listDecision{cancelOnly: true}, nil
				}
			}
			if run.snapshot.State != "on" {
				return d, &TaskListRefusal{Code: "no_run"}
			}
			return listDecision{action: req.Action, arguments: args}, nil
		}
		if live != nil {
			if req.Action == "resume" && held {
				return listDecision{clearHold: true}, nil
			}
			return d, &TaskListRefusal{Code: "already_on"}
		}
		if validID(run.lastTurn.TurnID) {
			work, found, err := s.loadWork(ctx, reads, run.lastTurn.TurnID, s.p.through)
			if err != nil {
				return d, err
			}
			if running || found && !work.ended {
				return d, &TaskListRefusal{Code: "turn_unended"}
			}
		}
		now, err := s.samplePaidLocked()
		if err != nil {
			return d, err
		}
		if req.Action == "on" {
			if len(s.p.taskLists) == 0 && !req.NoticeShown {
				return d, &TaskListRefusal{Code: "upgrade_notice_required"}
			}
			if req.Limits.DurationNS > math.MaxInt64-now {
				return d, &TaskListRefusal{Code: "invalid_limits"}
			}
			run = taskListState{}
			run.snapshot.Limits = ledger.TaskListLimits{MaxTurns: req.Limits.MaxTurns, DeadlineUTCNS: now + req.Limits.DurationNS, AllowanceMicros: req.Limits.AllowanceMicros}
		}
		if err := r.dryList(ctx, reads, trees, req.AgentID, run, now); err != nil {
			return d, err
		}
		return listDecision{action: req.Action, arguments: args, limits: run.snapshot.Limits}, nil
	})
	if err != nil {
		s.mu.Unlock()
		return result, err
	}
	if d.prior != nil {
		s.mu.Unlock()
		return TaskListResult{Receipt: d.prior.receipt, Change: d.prior.change, Duplicate: true}, nil
	}
	r.mu.Lock()
	var cancel *loopTurn
	if d.clearHold {
		if live := r.lists[req.AgentID]; live != nil {
			live.hold = false
		}
		result.HoldCleared = true
	} else {
		if d.cancelOnly {
			result.Change = s.p.taskLists[req.AgentID].snapshot
		} else {
			result.Change, result.Receipt = group.change, group.receipt
		}
		switch req.Action {
		case "on", "resume":
			r.lists[req.AgentID] = &taskListRun{agent: req.AgentID, id: group.change.RunID, deadline: group.change.Limits.DeadlineUTCNS}
		case "off", "stop":
			if live := r.lists[req.AgentID]; live != nil {
				live.cancel = req.Action == "stop"
			}
			delete(r.lists, req.AgentID)
			id := s.p.taskLists[req.AgentID].lastTurn.TurnID
			if binding := r.bindingLists[id]; binding != nil && req.Action == "stop" {
				binding.cancel = true
			}
			t := r.turns[id]
			w, found := s.p.work[id]
			result.TurnRunning = t != nil || found && !w.ended
			if req.Action == "stop" && t != nil && t.state != "admitted" {
				cancel = t
			}
		}
	}
	r.changedLocked()
	r.mu.Unlock()
	s.mu.Unlock()
	r.notify()
	if cancel != nil {
		_, _, err = s.stopContinuation(context.Background(), cancel.origin, cancel.id, uuid.NewV7(), "cancelled", "owner")
	}
	return result, err
}

func (s *Service) assignedTasks(agent uuid.UUID) []scopedTaskState {
	var tasks []scopedTaskState
	for _, t := range s.p.tasks {
		if a := t.record.Assignment; a != nil && a.Assignee.AgentID == agent && !terminalTask(t.record.State) {
			tasks = append(tasks, t)
		}
	}
	slices.SortFunc(tasks, func(a, b scopedTaskState) int { return bytes.Compare(a.record.TaskID[:], b.record.TaskID[:]) })
	return tasks
}

func listBinding(t ledger.RuntimeTaskChanged) ledger.TaskBinding {
	return ledger.TaskBinding{TaskID: t.TaskID, AssignmentID: t.Assignment.AssignmentID, Generation: t.Assignment.Generation}
}

func listDescription(task scopedTaskState) ledger.ArtifactRef {
	return ledger.ArtifactRef{SourceSequence: int64(task.descriptionSequence), SHA256: task.record.Description.SHA256, Bytes: task.record.Description.Bytes}
}

func (s *Service) listOrigin(t ledger.RuntimeTaskChanged) ledger.Origin {
	b := t.Assignment.Assignee
	return ledger.Origin{AgentID: b.AgentID, SessionID: s.p.agents[b.AgentID].session, ContextID: b.ContextID}
}

func (run taskListState) limit(now int64, allocated bool) string {
	switch {
	case now >= run.snapshot.Limits.DeadlineUTCNS:
		return "time_limit"
	case !allocated && run.snapshot.TurnsStarted >= run.snapshot.Limits.MaxTurns:
		return "turn_limit"
	case run.remaining().Sign() <= 0:
		return "money_limit"
	}
	return ""
}

// Check every listed context on enable/resume, and use the same checks when
// the live boundary actually selects a task. These checks confer no rights.
func (r *loopRuntime) listNeeds(ctx context.Context, reads *historyReadSet, task scopedTaskState, now int64) ([]TaskListNeed, error) {
	s, t := r.service, task.record
	origin := s.listOrigin(t)
	var needs []TaskListNeed
	add := func(cause string) {
		needs = append(needs, TaskListNeed{ContextID: origin.ContextID, TaskID: t.TaskID, Cause: cause})
	}
	setting, ok := r.settings[bindingOf(origin)]
	if !ok || setting.TaskBinding == nil || *setting.TaskBinding != listBinding(t) {
		add("settings_missing")
	}
	if ok {
		route := s.p.paidRoutes[setting.RouteID]
		digest, _ := route.Profile.SHA256()
		profile := providerProfile(route.Profile)
		if !route.Enabled || route.Version != setting.ExpectedRouteVersion || route.CredentialScopeID != setting.CredentialScopeID || setting.MaxOutputTokens > route.Profile.OutputMax || s.p.retiredProfiles[digest] || profile.Current(now) != nil || s.paidDestination(profile) != nil {
			add("route_unavailable")
		}
		if !validID(s.loopCredential(setting, route)) {
			add("credential_missing")
		}
		scopes := []ledger.PaidScope{{Kind: "colony"}, {Kind: "agent", ID: origin.AgentID}, {Kind: "credential", ID: setting.CredentialScopeID}}
		if err := s.p.book.paidAuthority(scopes); err != nil {
			var cause *RefusalCause
			if !errors.As(err, &cause) {
				return nil, err
			}
			add(cause.Code)
		}
	}
	check := func(operation, cause string, resource ledger.Resource) error {
		_, err := s.loopGrantLocked(ctx, reads, origin, operation, []ledger.Resource{resource}, 0)
		if errors.Is(err, ErrDenied) {
			add(cause)
			return nil
		}
		return err
	}
	if err := check("turn.start", "right_turn_start", listTurnTarget(origin)); err != nil {
		return nil, err
	}
	if ok {
		if err := check("model.call", "right_model_call", ledger.Resource{Kind: "external", ResourceKey: "paid-route/" + setting.RouteID.String()}); err != nil {
			return nil, err
		}
	}
	for _, action := range []string{"start", "submit", "complete"} {
		if action == "start" && t.State != "waiting" {
			continue
		}
		if err := check("task."+action, "right_task_"+action, ledger.Resource{Kind: "task", TaskID: t.TaskID}); err != nil {
			return nil, err
		}
	}
	if _, err := s.artifactAuthority(ctx, reads, origin, listDescription(task), uuid.UUID{}, s.p.through, nil); err != nil {
		if !errors.Is(err, ErrDenied) {
			return nil, err
		}
		add("right_description_read")
	}
	return needs, nil
}

func listTurnTarget(origin ledger.Origin) ledger.Resource {
	return ledger.Resource{Kind: "context", Binding: ledger.Binding(bindingOf(origin)), Scope: "context", Slots: []string{}}
}

func (s *Service) listDependencies(ctx context.Context, reads *historyReadSet, trees listTrees, t ledger.RuntimeTaskChanged) (ledger.TaskListEndArguments, error) {
	var end ledger.TaskListEndArguments
	for _, id := range t.Dependencies {
		dep, found, err := s.loadTask(ctx, reads, id, s.p.through)
		if err != nil {
			return end, err
		}
		if !found || dep.record.State != "completed" || dep.record.Assignment == nil {
			continue
		}
		source, err := trees.get(dep.record.Assignment.Assignee.ContextID)
		if err != nil {
			return end, err
		}
		for _, scratch := range source {
			if !scratch.Landed {
				return listStop(t, "dependency_unlanded", "", id), nil
			}
		}
		for _, scratch := range source {
			if scratch.RepresentedSequence == 0 {
				continue
			}
			target, err := trees.get(t.Assignment.Assignee.ContextID)
			if err != nil {
				return end, err
			}
			for _, other := range target {
				if scratch.WorkspaceID == other.WorkspaceID && other.CreationSequence < scratch.RepresentedSequence {
					return listStop(t, "dependency_stale", "", id), nil
				}
			}
		}
	}
	return end, nil
}

func (r *loopRuntime) dryList(ctx context.Context, reads *historyReadSet, trees listTrees, agent uuid.UUID, run taskListState, now int64) error {
	tasks := r.service.assignedTasks(agent)
	choice, end, err := r.selectListTask(ctx, reads, tasks, ledger.TaskBinding{})
	if err != nil {
		return err
	}
	refuse := func(e ledger.TaskListEndArguments) error {
		return &TaskListRefusal{Code: "nothing_to_do", Reason: e.Reason, TaskBinding: e.TaskBinding, RelatedTaskID: e.RelatedTaskID}
	}
	if end.Reason != "" && end.Reason != "prerequisite_missing" {
		return refuse(end)
	}
	var missing []TaskListNeed
	var dependency ledger.TaskListEndArguments
	needsTurn := false
	for _, task := range tasks {
		rows, err := r.listNeeds(ctx, reads, task, now)
		if err != nil {
			return err
		}
		missing = append(missing, rows...)
		if task.record.State != "submitted" {
			needsTurn = true
		}
		if dependency.Reason == "" {
			dependency, err = r.service.listDependencies(ctx, reads, trees, task.record)
			if err != nil {
				return err
			}
		}
	}
	if len(missing) != 0 {
		return &TaskListRefusal{Code: "prerequisite_missing", Reason: "prerequisite_missing", Missing: missing}
	}
	if end.Reason != "" {
		return refuse(end)
	}
	if dependency.Reason != "" {
		return refuse(dependency)
	}
	if needsTurn {
		if reason := run.limit(now, false); reason != "" {
			return &TaskListRefusal{Code: "limit_used", Reason: reason, TaskBinding: new(listBinding(choice.record))}
		}
	}
	return nil
}

package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// A decision either drafts one list group, selects one scoped operation, or
// waits. Only the decision from the final, still-current prefix is acted on.
type listDecision struct {
	action         string
	arguments      any
	limits         ledger.TaskListLimits
	task           scopedTaskState
	grant, session uuid.UUID
	before         listProgress
	judged         bool
	unchanged      int
	through        uint64
	prior          *taskListGroup
	clearHold      bool
	cancelOnly     bool
	noticeShown    bool
	wait           bool
}

type listTrees map[uuid.UUID][]workspace.ContextScratch

type needTrees struct{ contextID uuid.UUID }

func (e *needTrees) Error() string { return "agents: need context scratch facts" }

func (trees listTrees) get(id uuid.UUID) ([]workspace.ContextScratch, error) {
	v, ok := trees[id]
	if !ok {
		return nil, &needTrees{id}
	}
	return v, nil
}

// listJournalLocked is called with Service.mu. Workspace snapshots are never
// taken under an agents lock. A changed tail invalidates all such snapshots,
// including when the history planner yielded to resolve a cold read.
func (s *Service) listJournalLocked(ctx context.Context, agent, command uuid.UUID, decide func(*historyReadSet, listTrees, taskListState) (listDecision, error)) (listDecision, *taskListGroup, error) {
	reads := &historyReadSet{}
	var prefix uint64
	trees := listTrees{}
	for moved := 0; ; {
		var decision listDecision
		var drafts []ledger.Draft
		var group *taskListGroup
		err := s.prepareHistoryLocked(ctx, reads, nil, true, func(reads *historyReadSet) error {
			drafts, group = nil, nil
			if _, ok := s.p.agents[agent]; !ok {
				return ErrNotBound
			}
			run := s.p.taskLists[agent]
			if run.unsupported {
				return &TaskListRefusal{Code: "unsupported"}
			}
			if prefix != s.p.through {
				clear(trees)
				prefix = s.p.through
			}
			var err error
			decision, err = decide(reads, trees, run)
			decision.through = prefix
			if err != nil || decision.action == "" {
				return err
			}
			if err := s.guardLauncherMatch(ctx, reads, commandMatch{command: ledger.Command{CommandID: command}}, prefix); err != nil {
				return err
			}
			if err := s.loopEffectAvailable(ctx, reads, command, prefix); err != nil {
				return err
			}
			if turn, err := s.promisedContinuation(ctx, reads, command, prefix); err != nil {
				return err
			} else if validID(turn) {
				return ErrCommandMismatch
			}
			a := s.p.agents[agent]
			origin := ledger.Origin{AgentID: agent, SessionID: a.session, ContextID: a.general}
			drafts, err = listDrafts(command, origin, run.snapshot, decision, prefix+1)
			if err != nil {
				return err
			}
			group, err = decodeTaskListFamily(drafts, prefix+1)
			if err != nil {
				return err
			}
			_, err = s.planTaskList(ctx, reads, group)
			if err == nil && decision.action == "on" && !decision.noticeShown && s.p.firstColonyUpgrade == 0 {
				return &TaskListRefusal{Code: "upgrade_notice_required"}
			}
			return err
		})
		var need *needTrees
		if errors.As(err, &need) {
			ws := s.loop.workspace
			s.mu.Unlock()
			v, err := ws.ContextScratches(need.contextID)
			s.mu.Lock()
			if err != nil {
				return decision, nil, err
			}
			trees[need.contextID] = v
			continue
		}
		if err != nil || group == nil {
			return decision, nil, err
		}
		committed, err := s.store.SubmitAt(ctx, prefix, drafts[0], drafts[1:])
		if errors.Is(err, ledgerstore.ErrTailMoved) {
			moved++
			if moved == tailAttempts {
				return decision, nil, &BusyError{Reason: "ledger_tail"}
			}
			continue
		}
		if err != nil {
			if errors.Is(err, appender.ErrUncertain) || errors.Is(err, appender.ErrPoisoned) {
				s.poisoned = true
			}
			if errors.Is(err, ledgerstore.ErrCommandMismatch) {
				err = ErrCommandMismatch
			}
			return decision, nil, err
		}
		if err := s.acknowledgeLocked(max(s.p.through, committed.Last)); err != nil {
			s.poisoned = true
			return decision, nil, err
		}
		if committed.Duplicate {
			m, err := s.findCommand(context.Background(), nil, command, committed.First-1, committed.Last)
			if err != nil {
				return decision, nil, err
			}
			if m.taskList == nil || m.command != group.command {
				return decision, nil, ErrCommandMismatch
			}
			return listDecision{prior: m.taskList}, nil, nil
		}
		return decision, group, nil
	}
}

func listDrafts(id uuid.UUID, origin ledger.Origin, old ledger.RuntimeTaskListChanged, d listDecision, first uint64) ([]ledger.Draft, error) {
	if old.Version == math.MaxInt64 {
		return nil, ErrTooLarge
	}
	change := ledger.RuntimeTaskListChanged{RunID: old.RunID, ExpectedVersion: old.Version, Version: old.Version + 1, State: "on", Action: d.action, Limits: old.Limits, TurnsStarted: old.TurnsStarted}
	actor := "owner"
	switch a := d.arguments.(type) {
	case ledger.TaskListOnArguments:
		change.RunID, change.Limits, change.TurnsStarted = uuid.NewV7(), d.limits, 0
	case ledger.TaskListEmptyArguments:
		if d.action != "resume" {
			change.State, change.Reason = "stopped", "owner_"+d.action
		}
	case ledger.TaskListTurnArguments:
		actor = "core"
		change.TurnsStarted++
		change.TurnID, change.TaskBinding = a.TurnID, &a.TaskBinding
	case ledger.TaskListEndArguments:
		actor = "core"
		change.State, change.Reason, change.Cause = "stopped", a.Reason, a.Cause
		change.TaskBinding, change.TurnID, change.RelatedTaskID = a.TaskBinding, a.TurnID, a.RelatedTaskID
	default:
		return nil, ErrInvalid
	}
	sub := ledger.TaskListSubmission{Schema: 16, Actor: actor, Origin: origin, Operation: "task_list." + d.action, RunID: change.RunID, ExpectedVersion: old.Version, Arguments: d.arguments}
	if change.Reason != "" && !taskListKnownReason(change.Reason) {
		return nil, ErrInvalid
	}
	raw, err := sub.Encode()
	if err != nil {
		return nil, err
	}
	digest := ledger.Digest(sha256.Sum256(raw))
	payloads := []paidEncoding{ledger.Command{CommandID: id, SubmissionSHA256: digest}, change, ledger.RuntimeCommandReceiptV2{CommandID: id, SubmissionSHA256: digest, Submission: sub, Outcome: "recorded", EffectSequence: int64(first) + 1}}
	types := []string{ledger.TypeCommand, ledger.TypeRuntimeTaskListChanged, ledger.TypeRuntimeCommandReceipt}
	drafts := make([]ledger.Draft, len(payloads))
	for i, value := range payloads {
		raw, err := value.Encode()
		if err != nil {
			return nil, err
		}
		drafts[i] = ledger.Draft{Type: types[i], TypeVersion: 1, Actor: ledger.Actor(actor), AgentID: origin.AgentID, ExecutionSessionID: origin.SessionID, ContextID: origin.ContextID, OperationID: id, Payload: raw}
	}
	drafts[1].Actor, drafts[2].TypeVersion = ledger.ActorCore, 2
	return drafts, nil
}

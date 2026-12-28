package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type listFixture struct {
	*turnFixture
	posts atomic.Int32
}

type listCalls = []struct{ ID, Name, Arguments string }

func newListFixture(t *testing.T, respond func(int, []byte) listCalls, config func(*serviceDeps)) *listFixture {
	t.Helper()
	f := &listFixture{}
	f.turnFixture = newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, body := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		n := int(f.posts.Add(1))
		var calls listCalls
		if respond != nil {
			calls = respond(n, body)
		}
		_, _ = io.WriteString(w, turnAnthropic(model, calls, "Task turn ended."))
	}, config)
	f.raiseDispatchBound(t, &f.setting)
	return f
}

func (f *listFixture) grantTask(t *testing.T, b Binding, task uuid.UUID, recipient Binding, operations ...string) uuid.UUID {
	t.Helper()
	id := uuid.NewV7()
	spec := GrantSpec{GrantID: id, Grantee: b, Operations: operations, Resources: []ledger.Resource{{Kind: "task", TaskID: task}}, DataClass: "task", Recipients: []Binding{recipient}, Limits: paidPhysicalCapacity(), Lifetime: "until_revoked"}
	if _, err := f.service.IssueGrant(t.Context(), bindingOf(f.origin), GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(f.service.p.authority), Spec: spec}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *listFixture) task(t *testing.T, n int, delegated, complete bool, dependencies ...uuid.UUID) LoopContextSettings {
	t.Helper()
	owner := bindingOf(f.origin)
	work := scopedWorkContext(t, f.service, owner, 73000+10*n, 73001+10*n)
	setting := f.contextSetting(t, work)
	id := privateID(76000 + n)
	assignment := ledger.AssignmentInput{AssignmentID: uuid.NewV7(), Assignee: ledger.Binding(work)}
	q := TaskCreation{CommandID: uuid.NewV7(), TaskID: id, Description: fmt.Appendf(nil, "Perform numbered assignment %d.", n), AcceptanceSHA256: sha256.Sum256([]byte("accept")), Dependencies: append([]uuid.UUID{}, dependencies...), Audience: []uuid.UUID{owner.AgentID}, Assignment: &assignment}
	var other Binding
	if delegated {
		other = registerPrivate(t, f.service, 78800)
		if _, err := f.service.ConfigureCapacity(t.Context(), owner, CapacitySpec{CommandID: uuid.NewV7(), Scope: ledger.ScopeKey{Kind: "agent", ID: other.AgentID}, Limits: paidPhysicalCapacity()}); err != nil {
			t.Fatal(err)
		}
		q.Assignment = nil
		q.Audience = append(q.Audience, other.AgentID)
	}
	if _, err := f.service.CreateTask(t.Context(), owner, q); err != nil {
		t.Fatal(err)
	}
	if delegated {
		grant := f.grantTask(t, other, id, work, "task.assign")
		if _, err := scopedBound(t, f.service, other).AssignTask(t.Context(), TaskAssignment{CommandID: uuid.NewV7(), GrantID: grant, TaskID: id, ExpectedVersion: 1, Assignment: assignment}); err != nil {
			t.Fatal(err)
		}
	}
	ops := []string{"task.inspect", "task.start", "task.submit", "task.wait"}
	if complete {
		ops = append(ops, "task.complete")
	}
	f.grantTask(t, work, id, work, ops...)
	setting.DisplayTitle, setting.TaskBinding = fmt.Sprintf("Assignment %d", n), &ledger.TaskBinding{TaskID: id, AssignmentID: assignment.AssignmentID, Generation: 1}
	return setting
}

func (f *listFixture) action(t *testing.T, setting LoopContextSettings, action string) listCalls {
	t.Helper()
	view, err := f.service.TaskStatus(context.Background(), TaskLookup{TaskID: setting.TaskBinding.TaskID})
	if err != nil {
		t.Error(err)
		return nil
	}
	task := view.Task
	fields := fmt.Sprintf(`"submission":{"kind":"artifact","artifact":%s}`, modelJSON(view.DescriptionRef))
	if action == "wait" {
		fields = `"wait_reason":"input"`
	}
	return turnCalls("core_task_v1", fmt.Sprintf(`{"schema":1,"action":%q,"task_id":%q,"expected_version":%d,"assignment_id":%q,"generation":1,%s}`, action, task.TaskID, task.Version, setting.TaskBinding.AssignmentID, fields))
}

func (f *listFixture) on() TaskListRequest {
	return TaskListRequest{AgentID: f.origin.AgentID, CommandID: uuid.NewV7(), Action: "on", NoticeShown: true, Limits: ledger.TaskListOnArguments{MaxTurns: 8, DurationNS: int64(time.Hour), AllowanceMicros: 4000000}}
}

func (f *listFixture) set(t *testing.T, req TaskListRequest) TaskListResult {
	t.Helper()
	result, err := f.service.SetTaskList(t.Context(), req)
	if err != nil {
		var refusal *TaskListRefusal
		errors.As(err, &refusal)
		t.Fatalf("%s: %v (%#v)", req.Action, err, refusal)
	}
	return result
}

func (f *listFixture) command(t *testing.T, action string) TaskListResult {
	t.Helper()
	return f.set(t, TaskListRequest{AgentID: f.origin.AgentID, CommandID: uuid.NewV7(), Action: action})
}

func (f *listFixture) status(t *testing.T) TaskListView {
	t.Helper()
	v, err := f.service.TaskListStatus(t.Context(), f.origin.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *listFixture) stopped(t *testing.T, reason string) TaskListView {
	t.Helper()
	r := f.service.loop
	for {
		r.mu.Lock()
		changed := r.changed
		failure := r.failure
		r.mu.Unlock()
		v := f.status(t)
		if !v.Armed {
			if v.Change.Reason != reason {
				t.Fatalf("want %s; stopped with %+v, runtime %v, posts %d", reason, v, failure, f.posts.Load())
			}
			return v
		}
		select {
		case <-changed:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
}

func TestTaskListNoProgress(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, nil, nil)
	setting := f.task(t, 1, false, true)
	f.enable(t, setting)
	f.set(t, f.on())
	v := f.stopped(t, "no_progress")
	if v.Change.TurnsStarted != 2 || f.posts.Load() != 2 || *v.Change.TaskBinding != *setting.TaskBinding {
		t.Fatalf("wrong unchanged turn count: %+v, posts %d", v, f.posts.Load())
	}
}

func TestTaskListRefusesMissingRight(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, nil, nil)
	setting := f.task(t, 1, false, false)
	f.enable(t, setting)
	before := f.store.Durable()
	request := f.on()
	request.NoticeShown = false
	_, err := f.service.SetTaskList(t.Context(), request)
	var refusal *TaskListRefusal
	if !errors.As(err, &refusal) || refusal.Code != "prerequisite_missing" || len(refusal.Missing) != 1 || refusal.Missing[0] != (TaskListNeed{setting.Binding.ContextID, setting.TaskBinding.TaskID, "right_task_complete"}) || before != f.store.Durable() {
		t.Fatalf("missing complete right: %#v, err %v, tail %d -> %d", refusal, err, before, f.store.Durable())
	}
}

func TestTaskListRunsThreeTasks(t *testing.T) {
	t.Parallel()
	var f *listFixture
	var one, two, three LoopContextSettings
	f = newListFixture(t, func(n int, body []byte) listCalls {
		if n == 1 {
			if !bytes.Contains(body, []byte(`Assigned work:\nCore started this turn`)) || !bytes.Contains(body, []byte(`Task description:\nPerform numbered assignment 1.`)) {
				t.Error("missing assignment provenance or description")
			}
			return nil
		}
		if n > 4 {
			t.Errorf("unexpected request %d", n)
			return nil
		}
		setting := []LoopContextSettings{one, two, three}[n-2]
		if !bytes.Contains(body, []byte("Task: "+setting.DisplayTitle)) {
			t.Error("out-of-order assignment", n)
		}
		if n == 2 && !bytes.Contains(body, []byte("Prior assigned work: Core started a turn on this task.")) {
			t.Error("lost prior assignment provenance")
		}
		return f.action(t, setting, "submit")
	}, nil)
	one = f.task(t, 1, false, true)
	two = f.task(t, 2, true, true)
	three = f.task(t, 3, false, true, two.TaskBinding.TaskID)
	f.enable(t, one, two, three)
	q := f.on()
	q.Limits.MaxTurns = 4
	f.set(t, q)
	v := f.stopped(t, "list_done")
	if v.Change.TurnsStarted != 4 || f.posts.Load() != 4 {
		t.Fatalf("wrong list count: %+v", v)
	}
	for _, setting := range []LoopContextSettings{one, two, three} {
		view, err := f.service.TaskStatus(t.Context(), TaskLookup{TaskID: setting.TaskBinding.TaskID})
		if err != nil || view.Task.State != "completed" || view.Task.Submission == nil || view.Task.Submission.Artifact != view.DescriptionRef {
			t.Fatalf("task not completed with submitted description: %+v, %v", view, err)
		}
	}
}

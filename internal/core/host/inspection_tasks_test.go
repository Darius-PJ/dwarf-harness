package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

type taskCommitInspector struct {
	terminal.Inspector
	commit func()
}

func (i taskCommitInspector) Tasks(ctx context.Context, q launcher.InspectTasks, progress func()) (launcher.InspectionPage, error) {
	p, err := i.Inspector.Tasks(ctx, q, progress)
	if err == nil {
		i.commit()
	}
	return p, err
}

func TestInspectionTasksTerminal(t *testing.T) {
	// The fixture binds an environment credential; no provider request is made.
	ctx := context.Background()
	root, settings, binding := compositionFixture(t)
	h, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	if failure = h.Start(ctx, Configuration{Load: func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return settings, false, nil
	}}); failure != nil {
		t.Fatal(failure)
	}
	service := h.composition.Service
	capacity := ledger.Capacity{TurnSlots: 3, LocalSlots: 4, BufferBytes: 1 << 20, LocalUnits: 100, MaxOperationBytes: 1 << 20}
	snapshot, err := service.OwnerSetupSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []ledger.ScopeKey{{Kind: "colony"}, {Kind: "agent", ID: binding.AgentID}} {
		if _, err := service.ConfigureCapacity(ctx, binding, agents.CapacitySpec{CommandID: uuid.NewV7(), ExpectedVersion: uint64(snapshot.CapacityVersions[scope]), Scope: scope, Limits: capacity}); err != nil {
			t.Fatal(err)
		}
	}
	for n := range 33 {
		work := agents.Binding{AgentID: binding.AgentID, ContextID: uuid.NewV7()}
		if _, err := service.CreateContext(ctx, agents.ContextCreation{Binding: work, CommandID: uuid.NewV7(), Kind: "work"}); err != nil {
			t.Fatal(err)
		}
		task, assignment := uuid.NewV7(), uuid.NewV7()
		if _, err := service.CreateTask(ctx, binding, agents.TaskCreation{CommandID: uuid.NewV7(), TaskID: task, Description: []byte("inspection task"), AcceptanceSHA256: ledger.Digest(sha256.Sum256([]byte("accepted"))), Audience: []uuid.UUID{binding.AgentID}, Assignment: &ledger.AssignmentInput{AssignmentID: assignment, Assignee: ledger.Binding(work)}}); err != nil {
			t.Fatal(err)
		}
		if n < 2 {
			for _, spec := range []agents.GrantSpec{
				{GrantID: uuid.NewV7(), Grantee: work, Operations: []string{"task.start"}, Resources: []ledger.Resource{{Kind: "task", TaskID: task}}, DataClass: "task", Recipients: []agents.Binding{work}, Limits: capacity, Lifetime: "until_revoked"},
				{GrantID: uuid.NewV7(), Grantee: work, Operations: []string{"turn.start"}, Resources: []ledger.Resource{{Kind: "context", Binding: ledger.Binding(work), Scope: "context", Slots: []string{"continuation", "handoff", "memory", "transcript"}}}, DataClass: "private", Recipients: []agents.Binding{work}, Limits: capacity, Lifetime: "until_revoked"},
			} {
				state, err := service.OwnerSetupSnapshot(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = service.IssueGrant(ctx, binding, agents.GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(state.AuthorityVersion), Spec: spec}); err != nil {
					t.Fatal(err)
				}
			}
			if n == 1 {
				if _, err := service.TransitionTask(ctx, binding, agents.TaskMutation{CommandID: uuid.NewV7(), TaskID: task, ExpectedVersion: 1, ExpectedAssignmentID: assignment, ExpectedGeneration: 1, Action: "start"}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	facts, err := service.ListTaskFacts(ctx, agents.TaskFactsQuery{AgentID: binding.AgentID, Limit: 64})
	if err != nil {
		t.Fatal(err)
	}
	if facts.Counts.WaitingReady != 1 || facts.Counts.Active != 1 || facts.Counts.WaitingBlocked != 31 {
		t.Fatalf("fixture: %+v", facts.Counts)
	}
	run := func(script string, stale bool) string {
		t.Helper()
		client := inspectionClient(t, h, root)
		list, err := client.Sessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows := list.Rows
		var inspector terminal.Inspector = client
		if stale {
			inspector = taskCommitInspector{client, func() {
				if _, err := service.CreateContext(ctx, agents.ContextCreation{Binding: agents.Binding{AgentID: binding.AgentID, ContextID: uuid.NewV7()}, CommandID: uuid.NewV7(), Kind: "work"}); err != nil {
					t.Fatal(err)
				}
			}}
		}
		var output bytes.Buffer
		err = terminal.Run(ctx, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Inspector: inspector, HostID: client.Welcome.HostID, Agents: []terminal.Agent{{AgentID: binding.AgentID, SessionID: rows[0].SessionID, Session: stoppedInspectionPump{client.Open(rows)}, Contexts: []terminal.Context{{ContextID: binding.ContextID, Title: terminal.GeneralTitle}}}}, Done: client.Done(), Err: client.Err, Close: client.Close}, Input: strings.NewReader(script), Output: &output})
		if err != nil {
			t.Fatal(err)
		}
		return output.String()
	}
	before := inspectionTree(t, root)
	height := h.composition.Store.Durable()
	ordinary := run("/service\n/outages\n", false)
	printed := run("/service\n/outages\n/tasks\n/more\n/spend\n", false)
	for _, bucket := range [][]agents.TaskFact{facts.WaitingReady, facts.WaitingBlocked, facts.Active} {
		for _, f := range bucket {
			token := "task=" + f.TaskID.String() + " "
			if strings.Count(printed, token) != 1 || !strings.Contains(printed, fmt.Sprintf("assignment=%s generation=%d", f.Assignment.AssignmentID, f.Assignment.Generation)) || f.Reason != "" && !strings.Contains(printed, "reason="+f.Reason) {
				t.Fatalf("task omitted, duplicated or changed: %+v\n%s", f, printed)
			}
		}
	}
	if !strings.Contains(printed, "waiting_ready=1 waiting_blocked=31 active=1") || !strings.Contains(printed, "currency=USD settled_micros=0 held_micros=0 attempts=0 empty") {
		t.Fatal(printed)
	}
	for _, line := range strings.Split(ordinary, "\n") {
		if strings.Contains(line, " service agent=") || strings.Contains(line, "[terminal] outages ") {
			if !strings.Contains(printed, line) {
				t.Fatalf("service/outage changed: %q", line)
			}
		}
	}
	if height != h.composition.Store.Durable() || !maps.Equal(before, inspectionTree(t, root)) {
		t.Fatal("read changed colony files")
	}
	stale := run("/tasks\n/more\n/diagnostic status\n", true)
	if !strings.Contains(stale, "task_facts_stale") || !strings.Contains(stale, "run /tasks again") || !strings.Contains(stale, "diagnostic off") {
		t.Fatal(stale)
	}
}

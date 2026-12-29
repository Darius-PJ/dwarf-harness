package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
)

func toolRightsFixture(t *testing.T) (*serviceFixture, Binding, uuid.UUID) {
	t.Helper()
	f := newServiceFixture(t, serviceDeps{})
	b := registerPrivate(t, f.service, 100)
	scopedEnrol(t, f.service, b, scopedCapacity(), 300, b.AgentID)
	ws, project := privateWorkspace(t, f)
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}
	return f, b, project.ID
}

func toolFileGrant(b Binding, project uuid.UUID, operations ...string) GrantSpec {
	return GrantSpec{GrantID: uuid.NewV7(), Grantee: b, Operations: operations, Resources: []ledger.Resource{{Kind: "workspace", Binding: ledger.Binding(b), WorkspaceID: project}}, DataClass: "workspace", Recipients: []Binding{b}, Limits: scopedCapacity(), Lifetime: "until_revoked"}
}

func toolChange(t *testing.T, s *Service, action, right string, project uuid.UUID, want ToolRightsOutcome) ToolRightsResult {
	t.Helper()
	result, err := s.ChangeToolRights(context.Background(), ToolRightsChange{CommandID: uuid.NewV7(), Agent: "scout-100", Action: action, Right: right, WorkspaceID: project})
	if err != nil || result.Outcome != want {
		t.Fatalf("%s %s: got %s, want %s: %v", action, right, result.Outcome, want, err)
	}
	return result
}

func toolDecision(t *testing.T, s *Service, caller Binding, op string, resource ledger.Resource, want bool) uuid.UUID {
	t.Helper()
	origin := originOf(scopedBound(t, s, caller).ids)
	grant, err := s.loopGrant(context.Background(), origin, op, []ledger.Resource{resource}, 0)
	if want && err != nil || !want && !errors.Is(err, ErrDenied) {
		t.Fatalf("%s allowed=%t: grant=%s error=%v", op, want, grant, err)
	}
	return grant
}

func TestTimelineRightBoundOrigin(t *testing.T) {
	t.Parallel()
	origin := ledger.Origin{AgentID: uuid.NewV7(), SessionID: uuid.NewV7(), ContextID: uuid.NewV7()}
	sub := ledger.ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: origin.AgentID, Action: "give", Right: "web", Web: ledger.ToolRightsWeb{Access: "site", Origin: ledger.WebSite{Scheme: "https", Host: "example.org", Port: 443}}}
	digest, err := sub.Digest()
	if err != nil {
		t.Fatal(err)
	}
	kind, operations, _ := ledger.ToolRightsBundle(sub.Right)
	grant := ledger.RuntimeGrantIssuedV2{GrantID: uuid.NewV7(), AuthorityVersion: 1, Grantee: ledger.ToolRightsGrantee{Scope: "agent", AgentID: origin.AgentID}, Operations: operations, Region: toolRegion(kind, sub)}
	drafts, err := toolRightsDrafts(origin, ledger.Command{CommandID: uuid.NewV7(), SubmissionSHA256: digest}, sub, grant, 1)
	if err != nil {
		t.Fatal(err)
	}
	c := replayDraftCommit(drafts, 51)
	right, err := TimelineRight(c, 1)
	if err != nil || right.Site != "https://example.org" {
		t.Fatalf("recorded scope: %+v %v", right, err)
	}
	// The receipt is outside a page showing the effect. A valid digest
	// there must not authorize disclosure for a different session.
	c.Records[2].ExecutionSessionID = uuid.NewV7()
	if _, err := TimelineRight(c, 1); err == nil {
		t.Fatal("accepted another session's receipt")
	}
}

func TestToolRightsV1ColonyUnchanged(t *testing.T) {
	t.Parallel()
	f, b, project := toolRightsFixture(t)
	other := registerPrivate(t, f.service, 200)
	files := toolFileGrant(b, project, "file.read")
	issueScopedRoot(t, f.service, b, 400, files)
	scopedCreate(t, f.service, b, 401, 402, b.AgentID)
	task := ledger.Resource{Kind: "task", TaskID: privateID(401)}
	issueScopedRoot(t, f.service, b, 403, GrantSpec{GrantID: privateID(404), Grantee: b, Operations: []string{"task.inspect"}, Resources: []ledger.Resource{task}, DataClass: "task", Recipients: []Binding{b}, Limits: scopedCapacity(), Lifetime: "until_revoked"})
	before := f.store.Durable()
	reopenScoped(t, f, DefaultLimits())
	view, err := f.service.ListToolRights(context.Background(), ToolRightsList{Limit: 1})
	if err != nil || len(view.Agents) != 1 || view.NextAgentID != b.AgentID || !slices.ContainsFunc(view.Agents[0].Rights, func(r ToolRightRow) bool { return r.Right == "checks" && r.Derived && r.WorkspaceID == project }) {
		t.Fatalf("first page omitted legacy checks: %+v %v", view, err)
	}
	page, err := f.service.ListToolRights(context.Background(), ToolRightsList{Limit: 1, AfterAgentID: view.NextAgentID, ThroughSequence: &view.ThroughSequence})
	if err != nil || len(page.Agents) != 1 || page.Agents[0].AgentID != other.AgentID || len(page.Agents[0].Rights) != 0 || f.store.Durable() != before {
		t.Fatalf("read changed colony or leaked rights: %+v %v", page, err)
	}
	for _, caller := range []Binding{b, other} {
		toolDecision(t, f.service, caller, "file.read", files.Resources[0], caller == b)
		toolDecision(t, f.service, caller, "checks.run", files.Resources[0], caller == b)
		toolDecision(t, f.service, caller, "task.inspect", task, caller == b)
	}
}

func TestToolRightsGiveCoversLaterContext(t *testing.T) {
	t.Parallel()
	f, b, project := toolRightsFixture(t)
	other := registerPrivate(t, f.service, 200)
	work := scopedWorkContext(t, f.service, b, 110, 111)
	given := toolChange(t, f.service, "give", "read", project, ToolsGiven)
	if !given.ColonyUpgraded || given.MoreContexts != 2 {
		t.Fatalf("wrong upgrade or coverage: %+v", given)
	}
	later := scopedWorkContext(t, f.service, b, 120, 121)
	for _, caller := range []Binding{b, work, later, other} {
		own := ledger.Resource{Kind: "workspace", WorkspaceID: project, Binding: ledger.Binding(caller), PathPrefix: "source/file.go"}
		toolDecision(t, f.service, caller, "file.read", own, caller != other)
		toolDecision(t, f.service, caller, "file.search", own, caller != other)
	}
	root := ledger.Resource{Kind: "workspace", WorkspaceID: project, Binding: ledger.Binding(b)}
	toolDecision(t, f.service, work, "file.read", root, false)
	toolDecision(t, f.service, b, "checks.run", root, false)
	before := f.store.Durable()
	toolChange(t, f.service, "give", "read", project, ToolsAlreadyHeld)
	if f.store.Durable() != before {
		t.Fatal("duplicate give appended")
	}
}

func TestToolRightsTakeFromMixedGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, b, project := toolRightsFixture(t)
	childOwner := registerPrivate(t, f.service, 200)
	child := toolFileGrant(childOwner, project, "file.read", "file.write")
	root := toolFileGrant(b, project, "file.read", "file.write", "grant.issue")
	root.Resources = append(root.Resources, child.Resources[0])
	root.Recipients, root.DelegationDepth = []Binding{childOwner}, 1
	child.ParentGrantID = root.GrantID
	issueScopedRoot(t, f.service, b, 401, root)
	issuer := scopedBound(t, f.service, b)
	if _, err := issuer.IssueGrant(ctx, GrantIssue{CommandID: privateID(402), GrantID: root.GrantID, ExpectedAuthorityVersion: 1, Spec: child}); err != nil {
		t.Fatal(err)
	}
	lookup := CapacityLookup{Scope: ledger.ScopeKey{Kind: "grant", ID: root.GrantID}}
	before, err := f.service.CapacityStatus(ctx, lookup)
	if err != nil || before.Used.LocalUnits != 1 {
		t.Fatalf("child issuance was not charged: %+v %v", before, err)
	}
	work := scopedWorkContext(t, f.service, b, 110, 111)
	workRoot := ledger.Resource{Kind: "workspace", WorkspaceID: project, Binding: ledger.Binding(work)}
	toolChange(t, f.service, "give", "change", project, ToolsGiven)
	wide := toolDecision(t, f.service, work, "file.write", workRoot, true)
	toolDecision(t, f.service, childOwner, "file.write", child.Resources[0], true)
	taken := toolChange(t, f.service, "take", "change", project, ToolsTaken)
	toolDecision(t, f.service, b, "file.write", root.Resources[0], false)
	toolDecision(t, f.service, work, "file.write", workRoot, false)
	toolDecision(t, f.service, childOwner, "file.write", child.Resources[0], false)
	toolDecision(t, f.service, childOwner, "file.read", child.Resources[0], true)
	toolDecision(t, f.service, b, "file.read", root.Resources[0], true)
	child.GrantID = uuid.NewV7()
	if _, err := issuer.IssueGrant(ctx, GrantIssue{CommandID: uuid.NewV7(), GrantID: root.GrantID, ExpectedAuthorityVersion: uint64(taken.Receipt.AuthorityVersion), Spec: child}); !errors.Is(err, ErrDenied) {
		t.Fatalf("re-delegated a taken operation: %v", err)
	}
	after, err := f.service.CapacityStatus(ctx, lookup)
	if err != nil || after.Used != before.Used || after.Held != before.Held {
		t.Fatalf("take reset usage: %+v %v", after, err)
	}
	toolChange(t, f.service, "give", "change", project, ToolsGiven)
	fresh := toolDecision(t, f.service, b, "file.write", root.Resources[0], true)
	if fresh == wide || fresh == root.GrantID || toolDecision(t, f.service, work, "file.write", workRoot, true) != fresh {
		t.Fatal("give restored an old grant")
	}
	toolDecision(t, f.service, childOwner, "file.write", child.Resources[0], false)
	toolDecision(t, f.service, b, "file.write", workRoot, false)
}

func TestToolRightsChecksFollowRead(t *testing.T) {
	t.Parallel()
	f, b, project := toolRightsFixture(t)
	root := toolFileGrant(b, project, "file.read")
	issueScopedRoot(t, f.service, b, 400, root)
	target := root.Resources[0]
	toolDecision(t, f.service, b, "checks.run", target, true)
	toolChange(t, f.service, "take", "checks", project, ToolsTaken)
	toolDecision(t, f.service, b, "checks.run", target, false)
	toolDecision(t, f.service, b, "file.read", target, true)
	issueScopedRoot(t, f.service, b, 401, toolFileGrant(b, project, "file.read"))
	toolDecision(t, f.service, b, "checks.run", target, true)
	taken := toolChange(t, f.service, "take", "read", uuid.UUID{}, ToolsTaken)
	if len(taken.ChecksStopped) != 1 || taken.ChecksStopped[0].ContextID != b.ContextID || taken.ChecksStopped[0].WorkspaceID != project {
		t.Fatalf("lost derived checks not reported once: %+v", taken)
	}
	toolDecision(t, f.service, b, "file.read", target, false)
	toolDecision(t, f.service, b, "checks.run", target, false)
	toolChange(t, f.service, "give", "checks", project, ToolsGiven)
	toolDecision(t, f.service, b, "checks.run", target, true)
	toolDecision(t, f.service, b, "file.read", target, false)
	issueScopedRoot(t, f.service, b, 402, toolFileGrant(b, project, "file.read"))
	if r := toolChange(t, f.service, "take", "read", project, ToolsTaken); len(r.ChecksStopped) != 0 {
		t.Fatalf("reported losing independent checks: %+v", r)
	}
}

func TestToolRightsFinishCompletesOwnTask(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// One assignment is under review; another is waiting in a different
	// context of the same agent and has no setup grant for completion.
	f, _ := openReviewFixture(t, 18)
	s := f.service
	change := func(action, right string, want ToolRightsOutcome) {
		t.Helper()
		result, err := s.ChangeToolRights(ctx, ToolRightsChange{CommandID: uuid.NewV7(), Agent: "Worker-a1", Action: action, Right: right})
		if err != nil || result.Outcome != want {
			t.Fatalf("%s %s: got %s, want %s: %v", action, right, result.Outcome, want, err)
		}
	}
	view, err := s.TaskStatus(ctx, TaskLookup{TaskID: reviewGoldenID(0x201)})
	if err != nil {
		t.Fatal(err)
	}
	a := view.Task.Assignment
	work := Binding(a.Assignee)
	worker := scopedBound(t, s, work)
	issueScopedRoot(t, s, reviewOwner(), 400, privateScopedGrant(work, 401, scopedCapacity(), "turn.start"))
	change("give", "tasks", ToolsGiven)
	target := ledger.Resource{Kind: "task", TaskID: view.Task.TaskID}
	tasks := toolDecision(t, s, work, "task.start", target, true)
	m := TaskMutation{CommandID: uuid.NewV7(), GrantID: tasks, TaskID: target.TaskID, ExpectedVersion: 1, ExpectedAssignmentID: a.AssignmentID, ExpectedGeneration: a.Generation, Action: "start"}
	if _, err := worker.TransitionTask(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.CommandID, m.ExpectedVersion, m.Action = uuid.NewV7(), 2, "submit"
	m.Submission = &ledger.SubjectRef{Kind: "artifact", Artifact: view.DescriptionRef}
	if _, err := worker.TransitionTask(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.CommandID, m.ExpectedVersion, m.Action = uuid.NewV7(), 3, "complete"
	if _, err := worker.TransitionTask(ctx, m); !errors.Is(err, ErrDenied) {
		t.Fatalf("tasks alone allowed completion: %v", err)
	}

	change("give", "finish", ToolsGiven)
	m.GrantID = toolDecision(t, s, work, "task.complete", target, true)
	pending := reviewTaskMutation(t, s, "complete")
	pending.GrantID = m.GrantID
	other := scopedBound(t, s, Binding{reviewOwner().AgentID, reviewGoldenID(0xd3)})
	if _, err := other.TransitionTask(ctx, pending); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("finish bypassed a pending review: %v", err)
	}
	change("take", "finish", ToolsTaken)
	m.CommandID = uuid.NewV7()
	if _, err := worker.TransitionTask(ctx, m); !errors.Is(err, ErrDenied) {
		t.Fatalf("finish survived take: %v", err)
	}
	change("give", "finish", ToolsGiven)
	m.CommandID, m.GrantID = uuid.NewV7(), toolDecision(t, s, work, "task.complete", target, true)
	if _, err := worker.TransitionTask(ctx, m); err != nil {
		t.Fatal(err)
	}
	if done, err := s.TaskStatus(ctx, TaskLookup{TaskID: m.TaskID}); err != nil || done.Task.State != "completed" {
		t.Fatalf("task state after finish: %s, %v", done.Task.State, err)
	}
}

func TestToolRightsSurviveRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, b, project := toolRightsFixture(t)
	work := scopedWorkContext(t, f.service, b, 110, 111)
	task := scopedNewTask(400, 401, uuid.UUID{}, b.AgentID)
	task.Assignment = &ledger.AssignmentInput{AssignmentID: privateID(402), Assignee: ledger.Binding(work)}
	if _, err := f.service.CreateTask(ctx, b, task); err != nil {
		t.Fatal(err)
	}
	give := ToolRightsChange{CommandID: uuid.NewV7(), Agent: "Scout-100", Action: "give", Right: "read", WorkspaceID: project}
	result, err := f.service.ChangeToolRights(ctx, give)
	if err != nil || result.Outcome != ToolsGiven {
		t.Fatalf("initial give: %+v %v", result, err)
	}
	target := ledger.Resource{Kind: "workspace", WorkspaceID: project, Binding: ledger.Binding(b)}
	masked := toolDecision(t, f.service, b, "file.read", target, true)
	toolChange(t, f.service, "give", "tasks", uuid.UUID{}, ToolsGiven)
	take := toolChange(t, f.service, "take", "read", project, ToolsTaken)
	query := ToolRightsList{Limit: 10, Attempt: take.Receipt.CommandID}
	before, err := f.service.ListToolRights(ctx, query)
	if err != nil || !before.Applied || take.ColonyUpgraded {
		t.Fatalf("missing change or repeated upgrade: %+v %v", before, err)
	}
	reopenScoped(t, f, DefaultLimits())
	after, err := f.service.ListToolRights(ctx, query)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("reopened list: %+v, want %+v: %v", after, before, err)
	}
	cold, err := f.service.GrantStatus(ctx, GrantLookup{GrantID: masked})
	if err != nil || cold.AgentGrant == nil || !cold.Revoked || cold.Current || !slices.Contains(cold.TakenOperations, "file.read") {
		t.Fatalf("cold read forgot mask: %+v %v", cold, err)
	}
	toolDecision(t, f.service, b, "file.read", target, false)
	assigned := ledger.Resource{Kind: "task", TaskID: task.TaskID}
	toolDecision(t, f.service, work, "task.inspect", assigned, true)
	toolDecision(t, f.service, b, "task.inspect", assigned, false)
	tail := f.store.Durable()
	replay, err := f.service.ChangeToolRights(ctx, give)
	if err != nil || !replay.Replayed || replay.Receipt != result.Receipt || replay.Sequence != result.Sequence || replay.Outcome != result.Outcome || !replay.ColonyUpgraded {
		t.Fatalf("retry changed the original result: %+v %v", replay, err)
	}
	give.Right = "change"
	if _, err := f.service.ChangeToolRights(ctx, give); !errors.Is(err, ErrCommandMismatch) || f.store.Durable() != tail {
		t.Fatalf("reused command changed meaning: %v", err)
	}
	give.CommandID = uuid.NewV7()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ChangeToolRights(ctx, give); !errors.Is(err, appender.ErrClosed) || f.store.Durable() != tail {
		t.Fatalf("closed appender: %v", err)
	}
	reopenScoped(t, f, DefaultLimits())
	query.Attempt = give.CommandID
	failed, err := f.service.ListToolRights(ctx, query)
	if err != nil || failed.Applied || !reflect.DeepEqual(failed.Agents, before.Agents) {
		t.Fatalf("failed append changed state: %+v %v", failed, err)
	}
}

func TestLoopOffersOnlyHeldTools(t *testing.T) {
	t.Parallel()
	f, b, project := toolRightsFixture(t)
	ids := scopedBound(t, f.service, b).ids
	offer := func() providers.Request {
		t.Helper()
		var request providers.Request
		if err := f.service.offerTools(context.Background(), ids, nil, &request); err != nil {
			t.Fatal(err)
		}
		return request
	}
	if empty := offer(); empty.Tools != nil || empty.ToolChoice != nil {
		t.Fatal("empty offer included tools or a choice")
	}
	toolChange(t, f.service, "give", "tasks", uuid.UUID{}, ToolsGiven)
	var names []string
	for _, tool := range offer().Tools {
		names = append(names, tool.Name)
	}
	if !slices.Equal(names, []string{"core_status_v1", "core_task_v1", "tools_discover_v1", "tools_invoke_v1"}) {
		t.Fatalf("target-free task offer: %v", names)
	}
	issueScopedRoot(t, f.service, b, 401, privateScopedGrant(b, 400, scopedCapacity(), "private.read"))
	for _, right := range []string{"read", "change", "checks"} {
		toolChange(t, f.service, "give", right, project, ToolsGiven)
	}
	all := offer()
	if !reflect.DeepEqual(all.Tools, modelToolDefinitions()) || all.ToolChoice == nil || all.ToolChoice.Type != "auto" {
		t.Fatal("full offer changed tool order, definition bytes or choice")
	}
}

func TestLoopNamesGivenProjects(t *testing.T) {
	t.Parallel()
	var offer atomic.Value
	var read atomic.Bool
	f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		var request struct {
			Tools []struct{ Name, Description string }
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Error(err)
		}
		descriptions := make(map[string]string)
		for _, tool := range request.Tools {
			descriptions[tool.Name] = tool.Description
		}
		offer.Store(descriptions)
		w.Header().Set("Content-Type", "text/event-stream")
		if read.Swap(false) {
			// The provider knows the file name, but must learn the ID from
			// this context's offer, not the owner's setup or a previous turn.
			_, id, _ := strings.Cut(descriptions["file_read_v1"], " = workspace_id ")
			args := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"seed.txt","max_bytes":1024}`, strings.TrimSuffix(id, "."))
			_, _ = io.WriteString(w, turnAnthropic(model, turnCalls("file_read_v1", args), ""))
			return
		}
		_, _ = io.WriteString(w, turnAnthropic(model, nil, "done"))
	}, nil)
	project := taskFileWorkspace(t, f)
	general := bindingOf(f.origin)
	taskFileGrant(t, f, project, general, general, "")
	work := f.workSetting(t, 83100, "Later")
	agent := f.service.p.agents[general.AgentID].directory
	f.enable(t, work)
	turn := func(b Binding, askRead bool) map[string]string {
		t.Helper()
		read.Store(askRead)
		start, err := f.view.Do(t.Context(), turnMessage(b.ContextID, "Inspect seed.txt"))
		if err != nil {
			t.Fatal(err)
		}
		result, events := f.finished(t, start.TurnID)
		if result.Outcome != "finished" || result.ModelCalls == 0 {
			t.Fatalf("turn failed: %s/%s", result.Outcome, result.Reason)
		}
		if askRead {
			results := taskFileResults(t, f, b, events)
			if len(results) != 1 || results[0].Status != "ok" || !bytes.Contains(modelJSON(results[0].Data), []byte("canonical first-use sentinel")) {
				t.Fatalf("could not read using only the offered project: %+v", results)
			}
			t.Logf("Later read with the offered ID: %s", modelJSON(results[0].Data))
		}
		return offer.Load().(map[string]string)
	}
	change := func(action string, want ToolRightsOutcome) {
		t.Helper()
		result, err := f.service.ChangeToolRights(t.Context(), ToolRightsChange{CommandID: uuid.NewV7(), Agent: agent, Action: action, Right: "read", WorkspaceID: project.ID})
		if err != nil || result.Outcome != want {
			t.Fatalf("%s: %+v %v", action, result, err)
		}
	}
	for name, description := range turn(general, false) {
		if strings.Contains(description, "workspace_id") {
			t.Fatalf("setup-only %s named a project: %s", name, description)
		}
	}
	change("give", ToolsGiven)
	given := turn(general, false)
	folder := filepath.Base(filepath.Dir(filepath.FromSlash(project.CommonDir)))
	want := fmt.Sprintf(`Projects given to this agent for it: %q = workspace_id %s.`, folder, project.ID)
	for _, name := range []string{"file_read_v1", "file_search_v1"} {
		if !strings.HasSuffix(given[name], want) {
			t.Fatalf("%s did not identify the granted folder and ID: %s", name, given[name])
		}
		t.Logf("%s: %s", name, given[name])
	}
	if write := given["file_write_v1"]; write == "" || strings.Contains(write, "workspace_id") {
		t.Fatalf("setup write described an agent-wide project: %s", write)
	}
	turn(work.Binding, true)
	change("take", ToolsTaken)
	after := turn(work.Binding, false)
	if after["file_read_v1"] != "" || after["file_search_v1"] != "" {
		t.Fatalf("read tools still offered after take: %v", after)
	}
}

func TestLoopTakeDuringTurnRefusesNextCall(t *testing.T) {
	t.Parallel()
	var posts atomic.Int64
	var f *turnFixture
	var args string
	var take ToolRightsChange
	var version atomic.Int64
	f = newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		var calls []struct{ ID, Name, Arguments string }
		switch posts.Add(1) {
		case 1:
			calls = []struct{ ID, Name, Arguments string }{{"first", "file_read_v1", args}}
		case 2:
			// This HTTP exchange is the barrier: Core already disclosed
			// read one, and cannot see read two before this response.
			if !bytes.Contains(raw, []byte("first disclosure")) {
				t.Error("first read did not reach the provider")
			}
			result, err := f.service.ChangeToolRights(context.Background(), take)
			if err != nil || result.Outcome != ToolsTaken {
				t.Errorf("owner take: %+v %v", result, err)
			}
			version.Store(result.Receipt.AuthorityVersion)
			calls = []struct{ ID, Name, Arguments string }{{"second", "file_read_v1", args}, {"invented", "tools_give_v1", `{"schema":1,"right":"read"}`}}
		default:
			_, _ = io.WriteString(w, turnAnthropic(model, nil, "answer"))
			return
		}
		_, _ = io.WriteString(w, turnAnthropic(model, calls, ""))
	}, nil)
	// Only the new agent-wide grant can reach value.txt. The prefix
	// grant must be masked by the same take, not skipped.
	scratch, legacy := f.files(t, "other")
	if err := os.WriteFile(filepath.Join(scratch.Dir, "value.txt"), []byte("first disclosure"), 0600); err != nil {
		t.Fatal(err)
	}
	args = fmt.Sprintf(`{"schema":1,"workspace_id":%q,"path":"value.txt","max_bytes":1024}`, scratch.WorkspaceID)
	take = ToolRightsChange{CommandID: uuid.NewV7(), Agent: strings.ToUpper(f.service.p.agents[f.origin.AgentID].directory), Action: "take", Right: "read", WorkspaceID: scratch.WorkspaceID}
	give := take
	give.CommandID, give.Action = uuid.NewV7(), "give"
	if result, err := f.service.ChangeToolRights(context.Background(), give); err != nil || result.Outcome != ToolsGiven {
		t.Fatalf("agent-wide read: %+v %v", result, err)
	}
	f.enable(t)
	_, start := f.send(t)
	result, events := f.finished(t, start.TurnID)
	var calls []ledger.RuntimeToolResult
	for _, event := range events {
		if call, ok := event.Data.(ledger.RuntimeToolResult); ok {
			calls = append(calls, call)
		}
	}
	if result.Outcome != "finished" || len(calls) != 3 || calls[0].Outcome != "ok" || calls[0].EffectReceiptSequence == 0 {
		t.Fatalf("first read or turn failed: %s/%s %+v", result.Outcome, result.Reason, calls)
	}
	for _, call := range calls[1:] {
		if call.Outcome != "denied" || call.EffectReceiptSequence != 0 {
			t.Fatalf("call after take: %+v", call)
		}
	}
	f.service.mu.Lock()
	actual := f.service.p.authority
	f.service.mu.Unlock()
	if actual != version.Load() {
		t.Fatal("invented model tool changed authority")
	}
	view, err := f.service.GrantStatus(context.Background(), GrantLookup{GrantID: legacy})
	if err != nil || !slices.Contains(view.TakenOperations, "file.read") || !slices.Contains(view.TakenOperations, "file.search") {
		t.Fatalf("take missed the prefix grant: %+v %v", view, err)
	}
}

package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

func listHost(t *testing.T, root string, settings terminal.Settings) *Host {
	t.Helper()
	h, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	if failure := h.Start(t.Context(), Configuration{Load: func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return settings, false, nil
	}}); failure != nil {
		t.Fatal(failure)
	}
	return h
}

func TestTaskListOwnerOnly(t *testing.T) {
	root, settings, binding := compositionFixture(t)
	h := listHost(t, root, settings)
	client := inspectionClient(t, h, root)
	list, err := client.Sessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	q := launcher.TaskListSet{Action: "on", AgentID: binding.AgentID, MaxTurns: 8, DurationNS: int64(30 * time.Minute), AllowanceMicros: 2500000}
	before := h.composition.Store.Durable()
	result, err := client.SetTaskList(t.Context(), uuid.NewV7(), q)
	if err != nil || result.Outcome != "nothing_to_do" || result.Reason != "list_done" {
		t.Fatalf("authenticated owner did not reach the native dry run: %+v: %v", result, err)
	}
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	colony := h.Status().ColonyID
	discovery, err := owner.ReadDiscovery(root, colony)
	if err != nil {
		t.Fatal(err)
	}
	for _, handshake := range []bool{false, true} {
		conn, err := owner.Dial(discovery)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		id := uuid.NewV7()
		request := launcher.Request{Envelope: launcher.Envelope{Kind: "request", Version: launcher.DraftVersion, ConnectionID: id, Seq: 1}, RPCID: 1, CommandID: uuid.NewV7(), Operation: "task_list.set", Arguments: q}
		// The two refused frames are deliberately outside the client API.
		exchange := func(frame any) any {
			t.Helper()
			raw, err := json.Marshal(frame)
			if err != nil {
				t.Fatal(err)
			}
			if err := localipc.WriteFrame(conn, raw); err != nil {
				t.Fatal(err)
			}
			raw, err = localipc.ReadFrame(conn, true)
			if err != nil {
				t.Fatal(err)
			}
			value, err := launcher.Decode(raw, request.Operation)
			if err != nil {
				t.Fatal(err)
			}
			return value
		}
		if !handshake {
			if reply, ok := exchange(request).(launcher.Refused); !ok || reply.Code != launcher.ProtocolError {
				t.Fatalf("pre-handshake change not refused: %+v", reply)
			}
			continue
		}
		if _, ok := exchange(launcher.Hello{Kind: "hello", Versions: []int64{launcher.DraftVersion}, Profile: "base", ColonyID: colony, ConnectionID: id}).(launcher.Welcome); !ok {
			t.Fatal("owner handshake refused")
		}
		request.Binding = &launcher.Binding{ColonyID: colony, AgentID: binding.AgentID, SessionID: list.Rows[0].SessionID, ContextID: binding.ContextID}
		if reply, ok := exchange(request).(launcher.Response); !ok || reply.Code != launcher.InvalidBinding {
			t.Fatalf("context-bound change not refused: %+v", reply)
		}
	}
	if h.composition.Store.Durable() != before {
		t.Fatal("refused attempts wrote history")
	}
}

// Only the completion of a submitted task is ready. No turn or provider is
// needed, and a zero spending ceiling also prevents a paid dispatch.
func submittedList(t *testing.T, root string, settings *terminal.Settings, owner agents.Binding) uuid.UUID {
	t.Helper()
	ctx := t.Context()
	store, _, err := ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := agents.OpenPaid(ctx, store, root, agents.DefaultLimits(), agents.PaidOptions{Limits: agents.DefaultPaidLimits()})
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	defer func() {
		if err := errors.Join(s.Close(), store.Close()); err != nil {
			t.Error(err)
		}
	}()
	work := agents.Binding{AgentID: owner.AgentID, ContextID: uuid.NewV7()}
	if _, err := s.CreateContext(ctx, agents.ContextCreation{Binding: work, CommandID: uuid.NewV7(), Kind: "work"}); err != nil {
		t.Fatal(err)
	}
	capacity := ledger.Capacity{TurnSlots: 3, LocalSlots: 4, BufferBytes: 1 << 20, LocalUnits: 100, MaxOperationBytes: 1 << 20}
	for _, scope := range []ledger.ScopeKey{{Kind: "colony"}, {Kind: "agent", ID: owner.AgentID}} {
		if _, err := s.ConfigureCapacity(ctx, owner, agents.CapacitySpec{CommandID: uuid.NewV7(), Scope: scope, Limits: capacity}); err != nil {
			t.Fatal(err)
		}
	}
	task, assignment := uuid.NewV7(), uuid.NewV7()
	if _, err := s.CreateTask(ctx, owner, agents.TaskCreation{CommandID: uuid.NewV7(), TaskID: task, Description: []byte("Record the plan"), AcceptanceSHA256: sha256.Sum256([]byte("plan")), Audience: []uuid.UUID{owner.AgentID}, Assignment: &ledger.AssignmentInput{AssignmentID: assignment, Assignee: ledger.Binding(work)}}); err != nil {
		t.Fatal(err)
	}
	setting := settings.Contexts[0]
	setting.ContextID, setting.DisplayTitle = work.ContextID, "Plan"
	setting.TaskBinding = &ledger.TaskBinding{TaskID: task, AssignmentID: assignment, Generation: 1}
	settings.Contexts = append(settings.Contexts, setting)
	now := time.Now().Add(-time.Minute).UnixNano()
	profile := ledger.Profile{Schema: 1, CapabilityVersion: "synthetic-capability", TariffVersion: "synthetic-tariff", Provider: "anthropic", Authority: "api.anthropic.com", Method: "POST", Path: "/v1/messages", APIVersion: "2026-10-21", ModelID: "claude-haiku-4-5-20251001", Region: "global", RequestedTier: "standard_only", AllowedServedTiers: []string{"standard"}, Speed: "standard", ContextMax: 200000, InputMax: 196000, OutputMax: 8192, UsageSchema: "anthropic-messages-text/v1", CacheClasses: []string{"input.cache_read", "input.cache_write_1h", "input.cache_write_5m"}, ToolChoices: []string{"auto", "none"}, NoChargeRules: []string{}, Tariff: ledger.Tariff{Currency: "USD"}, VerifiedUTCNS: now, ExpiresUTCNS: now + int64(24*time.Hour)}
	for _, class := range []string{"input.cache_read", "input.cache_write_1h", "input.cache_write_5m", "input.uncached", "output.generated"} {
		profile.Tariff.Rates = append(profile.Tariff.Rates, ledger.TariffRate{Class: class, Numerator: "1", Denominator: "1"})
	}
	for _, topic := range []string{"endpoint_api_version", "inclusive_usage", "lifecycle", "local_tool_billing", "model_limits", "no_charge_billing", "tariff", "tier_region_speed"} {
		profile.Sources = append(profile.Sources, ledger.ProfileSource{Topic: topic, URL: "https://platform.claude.com/synthetic/" + topic, RetrievedUTCNS: now, Quote: "Synthetic test facts, not provider pricing evidence."})
	}
	raw, err := profile.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigurePaidRoute(ctx, owner, agents.PaidRouteConfiguration{CommandID: uuid.NewV7(), RouteID: setting.RouteID, Enabled: true, CredentialScopeID: setting.CredentialScopeID, Profile: raw}); err != nil {
		t.Fatal(err)
	}
	model := uuid.NewV7()
	for _, spec := range []agents.GrantSpec{
		{GrantID: model, Grantee: work, Operations: []string{"model.call"}, Resources: []ledger.Resource{{Kind: "external", ResourceKey: "paid-route/" + setting.RouteID.String()}}, DataClass: "external", Recipients: []agents.Binding{work}, Limits: capacity, Lifetime: "until_revoked"},
		{GrantID: uuid.NewV7(), Grantee: work, Operations: []string{"turn.start"}, Resources: []ledger.Resource{{Kind: "context", Binding: ledger.Binding(work), Scope: "context", Slots: []string{"continuation", "handoff", "memory", "transcript"}}}, DataClass: "private", Recipients: []agents.Binding{work}, Limits: capacity, Lifetime: "until_revoked"},
		{GrantID: uuid.NewV7(), Grantee: work, Operations: []string{"task.inspect", "task.start", "task.submit", "task.complete"}, Resources: []ledger.Resource{{Kind: "task", TaskID: task}}, DataClass: "task", Recipients: []agents.Binding{work}, Limits: capacity, Lifetime: "until_revoked"},
	} {
		state, err := s.OwnerSetupSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.IssueGrant(ctx, owner, agents.GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(state.AuthorityVersion), Spec: spec}); err != nil {
			t.Fatal(err)
		}
	}
	m := agents.TaskMutation{CommandID: uuid.NewV7(), TaskID: task, ExpectedVersion: 1, ExpectedAssignmentID: assignment, ExpectedGeneration: 1, Action: "start"}
	if _, err := s.TransitionTask(ctx, owner, m); err != nil {
		t.Fatal(err)
	}
	view, err := s.TaskStatus(ctx, agents.TaskLookup{TaskID: task})
	if err != nil {
		t.Fatal(err)
	}
	m.CommandID, m.ExpectedVersion, m.Action = uuid.NewV7(), 2, "submit"
	m.Submission = &ledger.SubjectRef{Kind: "artifact", Artifact: view.DescriptionRef}
	if _, err := s.TransitionTask(ctx, owner, m); err != nil {
		t.Fatal(err)
	}
	return model
}

func TestContinueCommand(t *testing.T) {
	ctx := t.Context()
	root, settings, binding := compositionFixture(t)
	model := submittedList(t, root, &settings, binding)
	h := listHost(t, root, settings)
	run := func(script string) string {
		t.Helper()
		client := inspectionClient(t, h, root)
		list, err := client.Sessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		status, err := client.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a := terminal.Agent{AgentID: binding.AgentID, Name: list.Rows[0].AgentName, SessionID: list.Rows[0].SessionID, Session: client.Open(list.Rows)}
		for _, row := range list.Rows {
			a.Contexts = append(a.Contexts, terminal.Context{ContextID: row.ContextID, Title: row.Title})
		}
		conn := terminal.Connection{TaskLists: client, Inspector: client, Agents: []terminal.Agent{a}, HostStatus: &status, ConnectionID: client.Welcome.ConnectionID, HostID: client.Welcome.HostID, Done: client.Done(), Err: client.Err, Close: client.Close}
		var out strings.Builder
		if err := terminal.Run(ctx, terminal.Config{Format: terminal.Plain, Connection: conn, Input: strings.NewReader(script + "\n/quit\n"), Output: &out}); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s\n%s", script, out.String())
		return out.String()
	}
	before := h.composition.Store.Durable()
	if got := run("/continue on Scout-0 1 30m $2.50"); !strings.Contains(got, "Scout-0/Plan: a spending ceiling") || !strings.Contains(got, "host is stopped") || strings.Contains(got, "/tools give") || h.composition.Store.Durable() != before {
		t.Fatalf("missing setup was not identified before upgrading: %s", got)
	}
	// The host binds the environment credential during startup.
	for _, scope := range []ledger.PaidScope{{Kind: "colony"}, {Kind: "agent", ID: binding.AgentID}, {Kind: "credential", ID: settings.Contexts[0].CredentialScopeID}, {Kind: "grant", ID: model}} {
		if _, err := h.composition.Service.ConfigureSpend(ctx, binding, agents.SpendConfiguration{CommandID: uuid.NewV7(), Scope: scope, Terms: agents.SpendTermsInput{Enabled: true, Mode: "finite", USD: "0.000000", PeriodKind: "utc_day"}}); err != nil {
			t.Fatal(scope, err)
		}
	}
	before = h.composition.Store.Durable()
	if got := run("/continue on Scout-0 8 30m"); !strings.Contains(got, "all three are required") || h.composition.Store.Durable() != before {
		t.Fatalf("missing money was not refused locally: %s", got)
	}
	got := run("/continue on Scout-0 8 30m $2.50\n/continue status Scout-0")
	upgrade, on := strings.Index(got, "This change upgrades the colony"), strings.Index(got, "Continuing is on for Scout-0: at most 8 turns")
	if upgrade < 0 || on <= upgrade || !strings.Contains(got, "(30m), at most $2.50") || !strings.Contains(got, "Turns: 0 of 8.") || !strings.Contains(got, "$2.50 left of $2.50") || strings.Contains(got, binding.AgentID.String()) {
		t.Fatalf("missing notice, limits or status: %s", got)
	}
	// A second window can read the recorded change even after the first
	// one closed, without issuing the command again.
	client := inspectionClient(t, h, root)
	list, err := client.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := client.Open(list.Rows).Since(ctx, before, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		if change, ok := e.Data.(session.TaskListChange); ok && e.AgentID == binding.AgentID && e.Type == "continue.changed" && change.Change.Action == "on" && change.Change.Limits.AllowanceMicros == 2500000 {
			return
		}
	}
	t.Fatalf("second window missed the new run: %+v", page.Events)
}

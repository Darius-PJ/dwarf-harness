package launcher

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
	"uuid"
)

func testID(n byte) uuid.UUID           { return uuid.UUID{0: 1, 6: 0x70, 8: 0x80, 15: n} }
func testEnvelope(kind string) Envelope { return Envelope{DraftVersion, testID(1), 1, kind} }
func testHello() Hello                  { return Hello{"hello", []int64{DraftVersion}, "base", testID(2), testID(1)} }
func testWelcome() Welcome {
	uid := uint32(1000)
	return Welcome{"welcome", DraftVersion, "base", testID(1), testID(3), testID(2), Principal{Kind: "unix_uid", UID: &uid}, "ready", 3, MaxFrameBytes}
}
func mustEncode(t *testing.T, v any, op string) []byte {
	t.Helper()
	raw, err := Encode(v, op)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func readyServer(t *testing.T) *Decoder {
	t.Helper()
	d := NewServerDecoder()
	if _, err := d.Decode(mustEncode(t, testHello(), "")); err != nil {
		t.Fatal(err)
	}
	if err := d.AcceptWelcome(testWelcome()); err != nil {
		t.Fatal(err)
	}
	return d
}

type shortWriter struct{ bytes.Buffer }

func (w *shortWriter) Write(p []byte) (int, error) { return w.Buffer.Write(p[:min(3, len(p))]) }

func TestPromotionPrepareRoundTrip(t *testing.T) {
	t.Parallel()
	binding := &Binding{testID(2), testID(4), testID(5), testID(6)}
	request := Request{Envelope: testEnvelope("request"), RPCID: 1, Operation: "promotion.prepare", Binding: binding, Arguments: PromotionPrepare{}}
	response := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Last: true}
	roundTrip := func(frame any) {
		t.Helper()
		got, err := Decode(mustEncode(t, frame, request.Operation), request.Operation)
		if err != nil || !reflect.DeepEqual(got, frame) {
			t.Fatalf("%s: got %#v, want %#v: %v", request.Operation, got, frame, err)
		}
	}

	roundTrip(request)
	response.Result = PromotionPrepareResult{ContextRevision: 3, Working: true, ScratchState: "none"}
	roundTrip(response)
	bad := bytes.Replace(mustEncode(t, response, request.Operation), []byte(`"none"`), []byte(`"one"`), 1)
	if _, err := Decode(bad, request.Operation); !errors.Is(err, ErrProtocol) {
		t.Fatalf("one scratch without a target: %v", err)
	}

	request.Arguments = PromotionPrepare{Attempt: &PromotionAttempt{RequestID: testID(8), ConnectionID: testID(7)}}
	roundTrip(request)
	admitted := "admitted"
	response.Result = PromotionPrepareResult{ContextRevision: 4, LandingRunning: true, ScratchState: "one", Target: &PromotionTarget{WorkspaceID: testID(10), Head: testID(8)}, AttemptState: &admitted}
	roundTrip(response)

	request.Operation, request.CommandID = "promotion.request", testID(9)
	request.Expected = &Expected{Kind: "context", ID: binding.ContextID, Revision: 4}
	request.Arguments = PromotionRequest{WorkspaceID: testID(10), RestartFrom: testID(8), RequireIdle: true}
	roundTrip(request)
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()
	frames := []any{
		testHello(), testWelcome(), Refused{"refused", Unauthorized},
		HostState{testEnvelope("host_state"), testID(3), "quiescing", 4, ""},
		TextDelta{testEnvelope("text_delta"), testID(7), testID(8), 1, "a\U0001f642"},
		TextEnd{testEnvelope("text_end"), testID(7), Closed, nil},
		TextEnd{testEnvelope("text_end"), testID(7), Unavailable, &ChecksCause{Code: "checks_recording_failed", Reason: "checks_recording_failed", RunID: testID(9), CheckName: testID(10).String() + ":unit"}},
	}
	windows := testWelcome()
	windows.Principal = Principal{Kind: "windows_logon", UserSID: "S-1-5-21-1000", AuthenticationID: "0000000000000001"}
	frames = append(frames, windows)
	for _, frame := range frames {
		raw := mustEncode(t, frame, "")
		var w shortWriter
		if err := WriteFrame(&w, raw); err != nil {
			t.Fatal(err)
		}
		body, err := ReadFrame(&w)
		if err != nil || !bytes.Equal(body, raw) {
			t.Fatalf("frame bytes: %v", err)
		}
		got, err := Decode(body, "")
		if err != nil || !reflect.DeepEqual(frame, got) {
			t.Fatalf("%T round-trip: got %#v, err %v", frame, got, err)
		}
		if _, err := ReadFrame(&w); err != io.EOF {
			t.Fatalf("clean detach: %v", err)
		}
	}
	status := HostStatusResult{HostID: testID(3), ColonyID: testID(2), State: "ready", LifecycleRevision: 3, Startup: &StartupSummary{Conditions: []string{"previous_host_unclean"}, Credentials: []CredentialVersion{{testID(4), "synthetic", testID(5), 0}}}}
	status.Startup.Validation = &ValidationStartup{Disabled: "validation_disabled", Requests: []ValidationRecovery{{ValidationID: testID(24), State: "interrupted", Reason: "host_restart"}}, More: 2}
	status.Startup.MidTurn = &MidTurnStartup{Disabled: "checks_disabled", Runs: []MidTurnRecovery{{RunID: testID(25), State: "interrupted", Reason: "interrupted", Directory: "validation/runs/retained-root"}}, More: 1}
	validation := ValidationView{ValidationID: testID(24), State: "failed", Visibility: "released", Reason: "check_failed", Gate: "failed", Checks: []ValidationCheckView{{CheckID: "unit", Outcome: "failed", Nodes: []ValidationNode{{Package: "example", Name: "TestBehavior", Outcome: "fail"}}}}}
	landing := PromotionView{RequestID: testID(9), State: "rejected", Phase: "terminal", Reason: "required_check_failed", Visibility: "released", WorkspaceID: testID(10), ValidationID: testID(24), Checks: validation.Checks, ThroughSequence: 17}
	heldLanding := PromotionView{RequestID: testID(11), State: "pending", Phase: "recovery_pending", Reason: "finalization_pending", Visibility: "sealed", WorkspaceID: testID(10), Checks: []ValidationCheckView{}, ThroughSequence: 17}
	turn := TurnView{TurnID: testID(8), State: "running", Reason: "", BoundSequence: 10, OwnerVersion: 1, Generation: 1, Pending: []Pending{}, DeadlineUTCNS: 100}
	eligibility := EligibilityView{State: "eligible", Reason: "ready", Version: 1, ThroughSequence: 10}
	service := ServiceView{AgentID: testID(4), State: "available", Active: []ServiceCauseView{}, Pending: []ServiceCauseView{}, Unsupported: []ServiceCauseView{}, ThroughSequence: 10}
	digest := Digest(strings.Repeat("a", 64))
	object := ObjectRef{digest, 5}
	source := ServiceSource{Kind: "paid_refusal", ObservationID: testID(20), ObservedThrough: 10, ObservedUTCNS: 100, Reason: "rate_limited"}
	changed := ServiceChanged{AgentID: testID(4), CauseID: testID(21), Version: 1, Generation: 1, Phase: "lost", FirstSource: source, OutageID: testID(22), Source: source}
	notice := OutageNotice{testID(22), testID(21), "began", testID(23), 11}
	payload := RecordPayload{"runtime.turn_result", 1, []byte(`{"turn_id":"01000000-0000-7000-8000-000000000008","bound_sequence":10,"outcome":"finished","reason":"natural_stop","model_calls":1,"tool_dispatches":0,"ending_sequence":11}`)}
	httpStatus := 404
	exit := int64(0)
	pin := ServiceAction{Name: "check", Revision: 2, DescriptorSHA256: digest, ReadOnlyHint: true}
	give := ToolsChange{Agent: "Scout", Action: "give", Right: "service_read", Service: &ToolsService{Name: "Inbox", ServiceID: testID(15), AgentID: testID(4), Action: "*", Catalogue: digest, Actions: []ServiceAction{pin}}}
	events := []Event{
		{Sequence: 11, Type: "turn.finished", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(8), Data: payload},
		{Sequence: 12, Type: "tool.output", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), Data: object},
		{Sequence: 13, Type: "eligibility.changed", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), Data: eligibility},
		{Sequence: 14, Type: "service.changed", AgentID: testID(4), Data: changed},
		{Sequence: 14, Type: "outage.joined", AgentID: testID(4), Data: changed},
		{Sequence: 15, Type: "outage.began", Data: notice},
		{Sequence: 16, Type: "validation.request_ended", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), OperationID: testID(25), Data: validation},
		{Sequence: 17, Type: "validation.hook_refused", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), Data: ValidationHookRefusal{HookID: "after_turn", Reason: "validation_disabled"}},
		{Sequence: 17, Type: "folder.finished", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(8), Data: FolderNotice{ToolID: testID(7), Operation: "folder.edit", Outcome: "ok", FolderID: testID(12), Folder: "Notes", FolderPath: `C:\Notes`, Path: "draft.txt", Change: 14, Native: "applied"}},
		{Sequence: 17, Type: "checks.check_finished", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(8), Data: ChecksNotice{ToolID: testID(7), Outcome: "failed", ResourceState: "closed", Cause: ChecksCause{Code: "checks_failed", Reason: "required_failed", RunID: testID(9), CheckName: testID(10).String() + ":unit"}}},
		{Sequence: 17, Type: "web.refused", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(8), Data: WebNotice{ToolID: testID(7), Outcome: "unavailable", Cause: WebCause{Code: "web_http_status", Site: "https://example.org", HTTPStatus: &httpStatus}}},
		{Sequence: 18, Type: "command.started", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(8), Data: CommandNotice{Sequence: 18, ToolID: testID(7), Agent: "Scout", Workspace: "Notes", Containment: "appcontainer", Command: "echo ok", LimitMS: 120000}},
		{Sequence: 22, Type: "command.finished", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(8), Data: CommandNotice{Sequence: 18, ToolID: testID(7), Agent: "Scout", Workspace: "Notes", Containment: "appcontainer", LimitMS: 120000, Outcome: "exited", ExitCode: &exit, Closure: "closed", Cleanup: "removed"}},
		{Sequence: 27, Type: "service.finished", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(8), Data: OnlineNotice{ToolID: testID(7), ServiceID: testID(15), BindingID: testID(16), Name: "Inbox", Action: pin.Name, Kind: "read", Revision: 2, DescriptorSHA256: digest, ArgumentsSHA256: digest, Target: "message", RequestSequence: 24, EndSequence: 26, Outcome: "returned", Withheld: true}},
	}
	mutation := MutationResult{RequestID: testID(9), BindingSequence: 12, State: "resolved", Outcome: "applied", TurnID: testID(8)}
	snapshot := SnapshotPart{ThroughSeq: 17, Contexts: []SnapshotContext{{
		AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), Title: "Synthetic",
		View:        ContextView{ContextID: testID(6), Revision: 1, ThroughSeq: 17, Turns: []TurnView{}},
		LastTurn:    &SnapshotTurn{Sequence: 11, TurnID: testID(8), Result: RecordPayload{"runtime.turn_result", 1, []byte(`{"turn_id":"01000000-0000-7000-8000-000000000008","bound_sequence":10,"outcome":"finished","reason":"natural_stop","model_calls":1,"tool_dispatches":0,"final_message_object":{"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","bytes":5},"ending_sequence":11}`)}},
		Validations: []ValidationView{{ValidationID: testID(24), State: "failed", Visibility: "sealed"}},
	}}}
	folder := &ToolsFolder{FolderID: testID(12), Platform: "windows", Name: "Notes", Path: `C:\Notes`, Volume: "1234567890abcdef", File: "1234567890abcdef1234567890abcdef"}
	edit := FolderChange{Sequence: 14, Agent: "Scout", Folder: folder.Name, FolderPath: folder.Path, FolderID: folder.FolderID, Operation: "folder.edit", Path: "draft.txt", Outcome: "applied", EarlierContent: true, Kept: true}
	group := FolderChange{Sequence: 11, Agent: "Scout", Folder: folder.Name, FolderID: folder.FolderID, Operation: "command.run", Applied: 3, Unknown: 1, Outcome: "exited"}
	rows := []struct {
		op                string
		arguments, result any
		expected          string
	}{
		{"host.status", HostStatus{}, status, ""},
		{"host.watch", HostWatch{2}, status, ""},
		{"host.shutdown", HostShutdown{}, HostStatusResult{HostID: testID(3), ColonyID: testID(2), State: "quiescing", LifecycleRevision: 4}, "host"},
		{"session.list", SessionList{Limit: 128, Window: true}, SessionListResult{
			FolderRecovery:  []FolderRecovery{{Agent: "Scout", Folder: "Notes", Path: "draft.txt", Change: 9, Outcome: "unknown", EarlierContent: true, Kept: true}},
			CommandRecovery: []CommandRecovery{{Sequence: 6, Agent: "Scout", Interrupted: true, Closure: "unconfirmed", Cleanup: "retained", Directory: `C:\Work\copy`}},
			Rows: []SessionRow{{
				AgentID: testID(4), AgentName: "Scout", SessionID: testID(5), ContextID: testID(6), Title: "Synthetic", ContextRevision: 1,
				UnknownHolds: 2, UnknownHeldMicros: "18446744073709551614", QuarantinedChecks: 1,
			}},
			Health: SessionHealth{
				UnlistedUnknownHolds: 1, UnlistedUnknownHeldMicros: "325", UnlistedQuarantinedChecks: 3,
				CheckRecoveryPending: 4, ChecksFault: "checks_recording_failed", CheckUpgrade: "startup",
			},
			ThroughSeq: 10,
		}, ""},
		{"services.list", ServicesList{Attempt: &ToolsAttempt{CommandID: testID(9), ConnectionID: testID(7)}, ServiceID: testID(15)}, ServicesListResult{AttemptState: "applied", Rows: []ServiceConnection{{ServiceID: testID(15), Name: "Inbox"}}}, ""},
		{"services.change", ServicesChange{Action: "look", Name: "Inbox", ServiceID: testID(15), Tool: pin.Name}, ServicesChangeResult{Sequence: 17, Entries: []ServiceAction{pin}, Catalogue: digest, Descriptor: `{"name":"check"}`}, ""},
		{"tools.preview", ToolsPreview{Agent: "Scout", Right: "service_read", Name: "Inbox"}, ToolsPreviewResult{Give: &give}, ""},
		{"tools.change", give, ToolsChangeResult{Outcome: "given", AgentName: "Scout", AgentID: testID(4), Right: give.Right, Service: give.Service, Projects: []string{}, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}, ChecksStopped: []ToolsChecksStopped{}}, ""},
		{"tools.list", ToolsList{Limit: 1, Attempt: &ToolsAttempt{CommandID: testID(9), ConnectionID: testID(7)}}, ToolsListResult{
			Agents: []ToolsAgent{{
				AgentID: testID(4), AgentName: "Scout", OtherOperations: []string{"model.call"},
				ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{{testID(6), "Work"}}},
				Rights:        []ToolsRight{{GrantID: testID(11), WorkspaceID: testID(10), Project: "Notes", Right: "read", Operations: []string{"file.read", "file.search"}, AgentWide: true, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}}},
			}}, ThroughSeq: 17, AttemptState: "applied",
		}, ""},
		{"tools.change", ToolsChange{Agent: "Scout", Action: "take", Right: "commands"}, ToolsChangeResult{
			Outcome: "taken", AgentName: "Scout", AgentID: testID(4), Right: "commands", CommandStopped: true,
			Projects: []string{}, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}, ChecksStopped: []ToolsChecksStopped{},
		}, ""},
		{"tools.change", ToolsChange{Agent: "Scout", Action: "take", Right: "read", Project: "Notes"}, ToolsChangeResult{
			Outcome: "taken", AgentName: "Scout", AgentID: testID(4), Right: "read", WorkspaceID: testID(10), Project: "Notes", Projects: []string{"Notes"},
			ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{{testID(6), "Work"}}, MoreContexts: 1},
			ChecksStopped: []ToolsChecksStopped{{WorkspaceID: testID(10), Project: "Notes", ContextID: testID(6), Title: "Work"}}, ColonyUpgraded: true,
		}, ""},
		{"tools.change", ToolsChange{Agent: "Scout", Action: "give", Right: "folder_change", Folder: &FolderSelector{Path: folder.Path}}, ToolsChangeResult{
			Outcome: "given", AgentName: "Scout", AgentID: testID(4), Right: "folder_change", Folder: folder, Projects: []string{},
			ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{{testID(6), "Work"}}}, ChecksStopped: []ToolsChecksStopped{},
		}, ""},
		{"tools.list", ToolsList{Limit: 1}, ToolsListResult{Agents: []ToolsAgent{{
			AgentID: testID(4), AgentName: "Scout", OtherOperations: []string{}, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}},
			Rights: []ToolsRight{{GrantID: testID(11), Folder: folder, Right: "folder_read", Operations: []string{"folder.read", "folder.search"}, AgentWide: true, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}}},
		}}, ThroughSeq: 17}, ""},
		{"tools.change", ToolsChange{Agent: "Scout", Action: "give", Right: "web", Web: &WebSelector{All: true}}, ToolsChangeResult{
			Outcome: "confirmation_required", AgentName: "Scout", Right: "web", Projects: []string{}, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}, ChecksStopped: []ToolsChecksStopped{},
		}, ""},
		{"tools.change", ToolsChange{Agent: "Scout", Action: "give", Right: "web", Web: &WebSelector{All: true}, AllWebsitesConfirmed: true}, ToolsChangeResult{
			Outcome: "given", AgentName: "Scout", AgentID: testID(4), Right: "web", AllPublicHeld: true, SitesLeft: 1,
			Projects: []string{}, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{{testID(6), "Work"}}}, ChecksStopped: []ToolsChecksStopped{},
		}, ""},
		{"tools.change", ToolsChange{Agent: "Scout", Action: "give", Right: "web", Web: &WebSelector{Site: "https://example.org/page"}}, ToolsChangeResult{
			Outcome: "site_invalid", AgentName: "Scout", Right: "web", SuggestedSite: "https://example.org",
			Projects: []string{}, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}, ChecksStopped: []ToolsChecksStopped{},
		}, ""},
		{"tools.list", ToolsList{Limit: 1}, ToolsListResult{Agents: []ToolsAgent{{
			AgentID: testID(4), AgentName: "Scout", OtherOperations: []string{}, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}},
			Rights: []ToolsRight{
				{GrantID: testID(11), Site: "https://example.org", Right: "web", Operations: []string{"web.read"}, AgentWide: true, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}},
				{GrantID: testID(12), AllPublic: true, Right: "web", Operations: []string{"web.read"}, AgentWide: true, ToolsCoverage: ToolsCoverage{Contexts: []ToolsContext{}}},
			},
		}}, ThroughSeq: 17}, ""},
		{"folder.changes", FolderChanges{Agent: "Scout", BeforeSequence: 15, Limit: 20}, FolderChangesResult{Rows: []FolderChange{edit}, ThroughSeq: 17, KeptBytes: 7, LimitBytes: 64 << 20}, ""},
		{"folder.changes", FolderChanges{Attempt: &ToolsAttempt{CommandID: testID(9), ConnectionID: testID(7)}}, FolderChangesResult{Rows: []FolderChange{}, ThroughSeq: 21, AttemptSequence: 19, AttemptOutcome: "applied"}, ""},
		{"folder.restore", FolderRestore{IntentSequence: 14}, FolderRestoreResult{Original: &edit, Sequence: 19, Outcome: "applied"}, ""},
		{"folder.changes", FolderChanges{CommandSequence: 11}, FolderChangesResult{Rows: []FolderChange{{Sequence: 14, Agent: "Scout", Folder: folder.Name, FolderID: folder.FolderID, Operation: "folder.command_change", Path: "draft.txt", Outcome: "applied"}}, ThroughSeq: 17}, ""},
		{"folder.restore", FolderRestore{IntentSequence: 11}, FolderRestoreResult{Original: &group, Outcome: "applied", Restored: 2, NotRestored: 1, Unchanged: 1}, ""},
		{"folder.forget", FolderForget{}, FolderForgetResult{Count: 2, Bytes: 14}, ""},
		{"message.send", MessageSend{testID(8), "hello", []ArtifactRef{{10, digest, 5}}}, mutation, "context"},
		{"turn.cancel", TurnCancel{testID(8)}, mutation, "continuation"},
		{"promotion.request", PromotionRequest{WorkspaceID: testID(10), Head: testID(11)}, mutation, "context"},
		{"promotion.request", PromotionRequest{WorkspaceID: testID(10)}, mutation, "context"},
		{"promotion.status", PromotionStatus{}, PromotionStatusResult{Views: []PromotionView{landing, heldLanding}}, ""},
		{"promotion.status", PromotionStatus{RequestID: testID(9)}, PromotionStatusResult{Views: []PromotionView{landing}}, ""},
		{"promotion.cancel", PromotionCancel{RequestID: testID(9)}, PromotionResult{RequestID: testID(9), Outcome: "applied", View: landing}, ""},
		{"turn.status", TurnStatus{testID(8)}, turn, ""},
		{"context.status", ContextStatus{}, ContextView{ContextID: testID(6), Revision: 1, Turns: []TurnView{turn}, ThroughSeq: 10, Eligibility: &eligibility, Service: &service}, ""},
		{"session.events", SessionEvents{0, 128}, EventPage{events, 22, testID(12)}, ""},
		{"session.snapshot", SessionSnapshot{}, snapshot, ""},
		{"session.wait", SessionWait{testID(12)}, EmptyResult{}, ""},
		{"text.attach", TextAttach{testID(8)}, TextSnapshotPart{Text: "snapshot", DeltaHighWater: 2, State: "provisional", SubscriptionID: testID(7)}, ""},
		{"text.close", TextClose{testID(7)}, EmptyResult{}, ""},
		{"text.final", TextFinal{testID(8)}, TextPart{"final"}, ""},
		{"service.status", ServiceStatus{}, service, ""},
		{"service.outages", ServiceOutages{Limit: 128}, ServiceOutagePage{Rows: []ServiceOutageRow{{OutageID: testID(22), CauseID: testID(21), AgentID: testID(4), Cause: ServiceCause{Family: "paid", Code: "rate_limited", ScopeKind: "provider", Provider: "synthetic"}, Generation: 1, Active: true, BeginNoticeID: testID(23), BeginSequence: 15, Members: []uuid.UUID{testID(4)}, ActiveMembers: []uuid.UUID{testID(4)}}}, ThroughSequence: 15}, ""},
		{"validation.request", ValidationRequest{WorkspaceID: testID(10), Subject: ValidationSubject{Kind: "canonical"}}, validation, ""},
		{"validation.status", ValidationStatus{ValidationID: testID(24)}, validation, ""},
		{"validation.cancel", ValidationCancel{ValidationID: testID(24)}, validation, ""},
	}
	for _, row := range rows {
		t.Run(row.op, func(t *testing.T) {
			t.Parallel()
			request := Request{Envelope: testEnvelope("request"), RPCID: 1, Operation: row.op, Arguments: row.arguments}
			spec, _ := LookupOperation(row.op)
			if spec.Scope == SessionScope {
				request.Binding = &Binding{testID(2), testID(4), testID(5), testID(6)}
			}
			if row.expected != "" {
				id := testID(6)
				if row.expected == "host" {
					id = testID(3)
				}
				if row.expected == "continuation" {
					id = testID(8)
				}
				request.Expected, request.CommandID = &Expected{row.expected, id, 1}, testID(9)
			}
			if spec.NeedsCommandID {
				request.CommandID = testID(9)
			}
			server := readyServer(t)
			got, err := server.Decode(mustEncode(t, request, ""))
			if err != nil || !reflect.DeepEqual(request, got) {
				t.Fatalf("request: got %#v, err %v", got, err)
			}
			client, err := NewClientDecoder(testHello())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Decode(mustEncode(t, testWelcome(), "")); err != nil {
				t.Fatal(err)
			}
			if err := client.ExpectResponse(request); err != nil {
				t.Fatal(err)
			}
			response := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Last: true, Result: row.result}
			got, err = client.Decode(mustEncode(t, response, row.op))
			if err != nil || !reflect.DeepEqual(response, got) {
				t.Fatalf("response: got %#v, err %v", got, err)
			}
			if err := server.SentResponse(response); err != nil {
				t.Fatal(err)
			}
			refusal := response
			refusal.Code, refusal.Result = Unavailable, nil
			refusal.Refusal = &RefusalDetail{Class: "validation_disabled", Reason: "validation_capacity", Name: "unit"}
			if decoded, err := Decode(mustEncode(t, refusal, row.op), row.op); err != nil || !reflect.DeepEqual(refusal, decoded) {
				t.Fatalf("refusal detail: %#v, %v", decoded, err)
			}
			if row.expected != "" && row.expected != "host" {
				held := response
				held.Code, held.Result = Held, HeldResult{Eligibility: EligibilityView{State: "held", Reason: "no_goal", Version: 1, ThroughSequence: 10}}
				got, err := Decode(mustEncode(t, held, row.op), row.op)
				if err != nil || !reflect.DeepEqual(held, got) {
					t.Fatalf("held result: got %#v, err %v", got, err)
				}
			}
		})
	}
	// Escapes and a multibyte code point at the cut exercise byte caps rather
	// than rune counts. Every part is decoded and concatenated losslessly.
	text := strings.Repeat("x", MaxTextBytes-1) + "\U0001f642" + strings.Repeat("\t", MaxTextBytes)
	for _, op := range []string{"text.attach", "text.final"} {
		response := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Result: TextPart{text}}
		if op == "text.attach" {
			response.Result = TextSnapshotPart{Text: text, DeltaHighWater: 2, State: "provisional", SubscriptionID: testID(7)}
		}
		parts, err := ChunkText(response, op)
		if err != nil {
			t.Fatal(err)
		}
		var rebuilt strings.Builder
		for i, part := range parts {
			raw := mustEncode(t, part, op)
			got, err := Decode(raw, op)
			if err != nil {
				t.Fatal(err)
			}
			p := got.(Response)
			if p.Part != int64(i) || p.Last != (i == len(parts)-1) || p.Seq != int64(i+1) {
				t.Fatal("noncontiguous text parts")
			}
			var chunk string
			if i == 0 && op == "text.attach" {
				s := p.Result.(TextSnapshotPart)
				chunk = s.Text
				if s.DeltaHighWater != 2 || s.SubscriptionID != testID(7) {
					t.Fatal("lost snapshot boundary")
				}
			} else {
				chunk = p.Result.(TextPart).Text
			}
			if !utf8.ValidString(chunk) || len(chunk) > MaxTextBytes || len(raw) > MaxFrameBytes {
				t.Fatal("invalid chunk boundary")
			}
			rebuilt.WriteString(chunk)
		}
		if rebuilt.String() != text {
			t.Fatal("text was truncated or reordered")
		}
	}
}

type headerOnly struct {
	header   *bytes.Reader
	bodyRead bool
}

func (r *headerOnly) Read(p []byte) (int, error) {
	if r.header.Len() == 0 {
		r.bodyRead = true
		return 0, errors.New("body must not be read")
	}
	return r.header.Read(p)
}
func TestRefusals(t *testing.T) {
	t.Parallel()
	runs := make([]MidTurnRecovery, 33)
	for i := range runs {
		runs[i] = MidTurnRecovery{RunID: testID(byte(i + 25)), State: "interrupted", Reason: "interrupted"}
	}
	for _, row := range []struct {
		name  string
		value MidTurnStartup
	}{
		{"midturn_runs_bound", MidTurnStartup{Runs: runs}},
		{"midturn_disabled", MidTurnStartup{Disabled: "validation_disabled", Runs: []MidTurnRecovery{}}},
		{"midturn_directory_line", MidTurnStartup{Runs: []MidTurnRecovery{{RunID: testID(25), State: "interrupted", Reason: "interrupted", Directory: "retained\nforged"}}}},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			response := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Last: true, Result: HostStatusResult{HostID: testID(3), ColonyID: testID(2), State: "ready", LifecycleRevision: 3, Startup: &StartupSummary{Conditions: []string{}, Credentials: []CredentialVersion{}, MidTurn: &row.value}}}
			if _, err := Encode(response, "host.status"); !errors.Is(err, ErrProtocol) {
				t.Fatalf("accepted unsafe startup metadata: %v", err)
			}
		})
	}
	for _, row := range []struct {
		name   string
		length uint32
	}{{"zero_length", 0}, {"cap_plus_one", MaxFrameBytes + 1}, {"uint32_max", 0xffffffff}} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], row.length)
			r := &headerOnly{header: bytes.NewReader(header[:])}
			body, err := ReadFrame(r)
			if err == nil || body != nil || r.bodyRead {
				t.Fatal("invalid length reached the body")
			}
		})
	}
	t.Run("truncated_body", func(t *testing.T) {
		t.Parallel()
		if _, err := ReadFrame(bytes.NewReader([]byte{0, 0, 0, 2, '{'})); err != io.ErrUnexpectedEOF {
			t.Fatalf("got %v", err)
		}
	})
	for _, row := range []struct {
		op     string
		args   any
		member string
	}{
		{"promotion.request", PromotionRequest{WorkspaceID: testID(10), RestartFrom: testID(11)}, "workspace_id"},
		{"promotion.request", PromotionRequest{WorkspaceID: testID(10), RestartFrom: testID(11)}, "restart_from"},
		{"promotion.status", PromotionStatus{RequestID: testID(9)}, "request_id"},
		{"promotion.cancel", PromotionCancel{RequestID: testID(9)}, "request_id"},
		{"turn.cancel", TurnCancel{TurnID: testID(8)}, "turn_id"},
	} {
		t.Run("zero_"+row.op+"_"+row.member, func(t *testing.T) {
			t.Parallel()
			request := Request{Envelope: testEnvelope("request"), RPCID: 1, Operation: row.op, Arguments: row.args, Binding: &Binding{testID(2), testID(4), testID(5), testID(6)}}
			spec, _ := LookupOperation(row.op)
			if spec.NeedsCommandID {
				request.CommandID = testID(9)
			}
			if spec.NeedsExpected {
				id := testID(6)
				if row.op == "turn.cancel" {
					id = testID(8)
				}
				request.Expected = &Expected{spec.ExpectedKinds[0], id, 1}
			}
			raw := mustEncode(t, request, "")
			prefix := []byte(`"` + row.member + `":"`)
			at := bytes.Index(raw, prefix) + len(prefix)
			if at < len(prefix) {
				t.Fatal("missing UUID member")
			}
			copy(raw[at:at+36], "00000000-0000-0000-0000-000000000000")
			if _, err := Decode(raw, ""); err == nil {
				t.Fatal("accepted zero outside promotion head")
			}
		})
	}
	hello := string(mustEncode(t, testHello(), ""))
	// Replace the entire offer, independent of the current draft number.
	before, offer, _ := strings.Cut(hello, `"versions":[`)
	_, after, _ := strings.Cut(offer, "]")
	rows := []struct{ name, raw string }{
		{"duplicate_plain", strings.Replace(hello, `"kind":"hello"`, `"kind":"hello","kind":"hello"`, 1)},
		{"duplicate_escaped", strings.Replace(hello, `"kind":"hello"`, `"kind":"hello","\u006bind":"hello"`, 1)},
		{"null", strings.Replace(hello, `"profile":"base"`, `"profile":null`, 1)},
		{"trailing_data", hello + `{}`},
		{"unpaired_surrogate", strings.Replace(hello, `"base"`, `"\ud800"`, 1)},
		{"depth_33", `{"kind":"hello","extra":` + strings.Repeat(`[`, 32) + `0` + strings.Repeat(`]`, 32) + `}`},
		{"unknown_kind", strings.Replace(hello, `"hello"`, `"future"`, 1)},
		{"other_version", before + `"versions":[5]` + after},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Decode([]byte(row.raw), ""); err == nil {
				t.Fatal("accepted invalid frame")
			}
		})
	}
	request := Request{Envelope: testEnvelope("request"), RPCID: 7, Operation: "host.status", Arguments: HostStatus{}}
	raw := mustEncode(t, request, "")
	t.Run("unknown_operation", func(t *testing.T) {
		t.Parallel()
		d := readyServer(t)
		unknown := bytes.Replace(raw, []byte(`"host.status"`), []byte(`"future.op"`), 1)
		got, err := d.Decode(unknown)
		var refusal *RequestRefusal
		if !errors.As(err, &refusal) || refusal.RPCID != 7 || refusal.Code != InvalidCommand || got.(Request).RPCID != 7 {
			t.Fatalf("lost RPC: %#v %v", got, err)
		}
		response := Response{Envelope: testEnvelope("response"), RPCID: 7, Code: InvalidCommand, Last: true}
		if err := d.SentResponse(response); err != nil {
			t.Fatal(err)
		}
		next := request
		next.Seq = 2
		next.RPCID = 8
		if _, err := d.Decode(mustEncode(t, next, "")); err != nil {
			t.Fatalf("unknown operation killed connection: %v", err)
		}
	})
	t.Run("request_before_hello", func(t *testing.T) {
		t.Parallel()
		unknown := bytes.Replace(raw, []byte(`"host.status"`), []byte(`"future.op"`), 1)
		if _, err := NewServerDecoder().Decode(unknown); !errors.Is(err, ErrProtocol) {
			t.Fatalf("prehello request was not a protocol failure: %v", err)
		}
	})
	for _, row := range []struct {
		name string
		seq  int64
	}{{"seq_repeat", 1}, {"seq_gap", 3}} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			d := readyServer(t)
			if _, err := d.Decode(raw); err != nil {
				t.Fatal(err)
			}
			next := request
			next.Seq = row.seq
			next.RPCID = 8
			if _, err := d.Decode(mustEncode(t, next, "")); err == nil {
				t.Fatal("accepted noncontiguous sequence")
			}
		})
	}
	t.Run("snapshot_mixed_heights", func(t *testing.T) {
		t.Parallel()
		request := Request{Envelope: testEnvelope("request"), RPCID: 1, Operation: "session.snapshot", Binding: &Binding{testID(2), testID(4), testID(5), testID(6)}, Arguments: SessionSnapshot{}}
		server := readyServer(t)
		if _, err := server.Decode(mustEncode(t, request, "")); err != nil {
			t.Fatal(err)
		}
		client, err := NewClientDecoder(testHello())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Decode(mustEncode(t, testWelcome(), "")); err != nil {
			t.Fatal(err)
		}
		if err := client.ExpectResponse(request); err != nil {
			t.Fatal(err)
		}
		response := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Result: SnapshotPart{ThroughSeq: 10, Contexts: []SnapshotContext{}}}
		if _, err := client.Decode(mustEncode(t, response, request.Operation)); err != nil {
			t.Fatal(err)
		}
		if err := server.SentResponse(response); err != nil {
			t.Fatal(err)
		}
		response.Seq, response.Part, response.Last = 2, 1, true
		response.Result = SnapshotPart{ThroughSeq: 11, Contexts: []SnapshotContext{}}
		if _, err := client.Decode(mustEncode(t, response, request.Operation)); !errors.Is(err, ErrProtocol) {
			t.Fatalf("client accepted mixed snapshot heights: %v", err)
		}
		if err := server.SentResponse(response); !errors.Is(err, ErrProtocol) {
			t.Fatalf("server accepted mixed snapshot heights: %v", err)
		}
	})
}

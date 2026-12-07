package launcherclient

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

type pipeTransport struct {
	reader *os.File
	writer *os.File
}

func (p pipeTransport) ReadFrame(bool) ([]byte, error) { return launcher.ReadFrame(p.reader) }
func (p pipeTransport) WriteFrame(raw []byte) error    { return launcher.WriteFrame(p.writer, raw) }
func (p pipeTransport) Close() error                   { return errors.Join(p.reader.Close(), p.writer.Close()) }

// The peer speaks real framed protocol over OS pipes; it does not implement
// Session or substitute native behaviour. Each test owns the returned response.
func pipeClient(t *testing.T, respond func(launcher.Request) any) (*Client, launcher.SessionRow) {
	t.Helper()
	toServer, clientWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	clientReader, fromServer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	colony := uuid.NewV7()
	row := launcher.SessionRow{AgentID: uuid.NewV7(), SessionID: uuid.NewV7(), ContextID: uuid.NewV7(), Title: "General work", ContextRevision: 1}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer toServer.Close()
		defer fromServer.Close()
		decoder := launcher.NewServerDecoder()
		raw, err := launcher.ReadFrame(toServer)
		if err != nil {
			t.Error(err)
			return
		}
		message, err := decoder.Decode(raw)
		if err != nil {
			t.Error(err)
			return
		}
		hello := message.(launcher.Hello)
		uid := uint32(1000)
		welcome := launcher.Welcome{Kind: "welcome", Version: launcher.DraftVersion, Profile: "base", ConnectionID: hello.ConnectionID, HostID: uuid.NewV7(), ColonyID: colony, Principal: launcher.Principal{Kind: "unix_uid", UID: &uid}, State: "ready", LifecycleRevision: 3, MaxFrameBytes: launcher.MaxFrameBytes}
		raw, err = launcher.Encode(welcome, "")
		if err != nil {
			t.Error(err)
			return
		}
		if err = decoder.AcceptWelcome(welcome); err != nil {
			t.Error(err)
			return
		}
		if err = launcher.WriteFrame(fromServer, raw); err != nil {
			t.Error(err)
			return
		}
		for sequence := int64(1); ; sequence++ {
			raw, err := launcher.ReadFrame(toServer)
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			message, err := decoder.Decode(raw)
			if err != nil {
				t.Error(err)
				return
			}
			request := message.(launcher.Request)
			var result any
			if request.Operation == "host.status" {
				result = launcher.HostStatusResult{HostID: welcome.HostID, ColonyID: colony, State: "ready", LifecycleRevision: 3}
			} else {
				result = respond(request)
			}
			response := launcher.Response{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: hello.ConnectionID, Seq: sequence, Kind: "response"}, RPCID: request.RPCID, Part: 0, Last: true, Code: launcher.OK, Result: result}
			raw, err = launcher.Encode(response, request.Operation)
			if err != nil {
				t.Error(err)
				return
			}
			if err = launcher.WriteFrame(fromServer, raw); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	client, err := New(pipeTransport{clientReader, clientWriter}, colony)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); <-done })
	return client, row
}

func TestMutationNeedsExpected(t *testing.T) {
	client, row := pipeClient(t, func(request launcher.Request) any {
		t.Errorf("missing expectation fetched or dispatched %s", request.Operation)
		return nil
	})
	view := client.Open([]launcher.SessionRow{row})
	for operation, arguments := range map[string]any{
		"message.send":      session.MessageSend{TurnID: uuid.NewV7(), Text: "not dispatched"},
		"turn.cancel":       session.TurnCancel{TurnID: uuid.NewV7()},
		"promotion.request": session.PromotionRequest{WorkspaceID: uuid.NewV7(), Head: uuid.NewV7()},
	} {
		_, err := view.Do(context.Background(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: row.ContextID, Operation: operation, Arguments: arguments})
		var refusal *Refusal
		if !errors.As(err, &refusal) || refusal.Code != launcher.InvalidCommand {
			t.Fatalf("missing expectation accepted: %s %v", operation, err)
		}
	}
	// The ordered marker proves no preceding revision lookup or mutation frame.
	if _, err := client.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestValidationEventDecode(t *testing.T) {
	validation, operation, workspace := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	hook := "after_edit"
	want := session.ValidationView{ValidationID: validation, State: "ended", Visibility: "released", Gate: "fail", Checks: []session.ValidationCheckView{{CheckID: "build", EnvironmentID: "go", Outcome: "failed", Reason: "required_node_failed", Nodes: []ledger.ValidationRequiredResult{{Package: "example", Name: "TestEdge", Outcome: "failed"}}}}}
	refusal := session.ValidationHookRefusal{HookID: hook, Reason: "validation_disabled"}
	client, row := pipeClient(t, func(request launcher.Request) any {
		if request.Operation != "session.events" {
			t.Errorf("unexpected request %s", request.Operation)
			return nil
		}
		b := request.Binding
		return launcher.EventPage{ThroughSeq: 11, Token: uuid.NewV7(), Events: []launcher.Event{
			{Sequence: 8, Type: "validation.request_ended", AgentID: b.AgentID, SessionID: b.SessionID, ContextID: b.ContextID, OperationID: operation, Data: launcher.ValidationView{ValidationID: validation, State: "ended", Visibility: "released", Gate: "fail", Checks: []launcher.ValidationCheckView{{CheckID: "build", EnvironmentID: "go", Outcome: "failed", Reason: "required_node_failed", Nodes: []launcher.ValidationNode{{Package: "example", Name: "TestEdge", Outcome: "failed"}}}}}},
			{Sequence: 10, Type: "validation.hook_refused", AgentID: b.AgentID, SessionID: b.SessionID, ContextID: b.ContextID, TurnID: workspace, Data: launcher.ValidationHookRefusal{HookID: hook, Reason: "validation_disabled"}},
		}}
	})
	view := client.Open([]launcher.SessionRow{row})
	page, err := view.Since(context.Background(), 0, 128)
	if err != nil {
		t.Fatal(err)
	}
	if page.ThroughSequence != 11 || len(page.Events) != 2 || !reflect.DeepEqual(page.Events[0].Data, want) || !reflect.DeepEqual(page.Events[1].Data, refusal) {
		t.Fatalf("validation page changed native meaning: %+v", page)
	}
	if page.Events[0].OperationID != operation || page.Events[1].TurnID != workspace || page.Events[0].AgentID != row.AgentID || page.Events[0].ExecutionSessionID != row.SessionID || page.Events[0].ContextID != row.ContextID {
		t.Fatal("validation event lost origin")
	}
}

func TestServiceEligibilityDecode(t *testing.T) {
	authority, object, input := ledger.Digest{1}, ledger.Digest{2}, ledger.Digest{3}
	causeID, scopeID, observation, attempt := uuid.NewV7(), uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	operation, action, turn, start, admission := uuid.NewV7(), uuid.NewV7(), uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	task, assignment := uuid.NewV7(), uuid.NewV7()
	region, sourceSequence, due := "global", int64(6), int64(100+ledger.ServiceGraceNS)
	client, row := pipeClient(t, func(request launcher.Request) any {
		b := request.Binding
		source := launcher.ServiceSource{Kind: "paid_call", ObservationID: observation, ObservedThrough: 7, SourceSequence: &sourceSequence, Origin: &launcher.Origin{AgentID: b.AgentID, SessionID: b.SessionID, ContextID: b.ContextID}, TurnID: turn, AttemptID: attempt, Object: &launcher.ObjectRef{SHA256: launcher.Digest(object.String()), Bytes: 13}, ObservedUTCNS: 100, Reason: "rate_limited", Provenance: "provider_response"}
		firstTurn := launcher.EligibilityTurn{ContextID: b.ContextID, TurnID: turn, StartCommandID: start, AdmissionCommandID: admission, InputSHA256: launcher.Digest(input.String()), TaskBinding: &launcher.TaskBinding{TaskID: task, AssignmentID: assignment, Generation: 3}}
		eligibility := launcher.EligibilityView{State: "first_action_required", Reason: "first_action", Version: 2, OperationID: operation, ThroughSequence: 11, FirstAction: &launcher.EligibilityFirstAction{
			Declaration: launcher.EligibilityDeclaration{ActionID: action, InitialTurn: firstTurn, PermittedTurn: firstTurn},
			Disposition: "terminal", FirstAdmittedTurn: &firstTurn, FirstAdmittedSequence: 1, NativeSequence: 1, BoundSequence: 2, NativeEndingSequence: 3,
		}}
		switch request.Operation {
		case "session.events":
			return launcher.EventPage{ThroughSeq: 11, Token: uuid.NewV7(), Events: []launcher.Event{
				{Sequence: 8, Type: "service.changed", AgentID: b.AgentID, Data: launcher.ServiceChanged{AgentID: b.AgentID, CauseID: causeID, Version: 1, Generation: 1, Phase: "pending", FirstSource: source, DueUTCNS: &due, Source: source}},
				{Sequence: 10, Type: "eligibility.changed", AgentID: b.AgentID, SessionID: b.SessionID, ContextID: b.ContextID, OperationID: operation, Data: eligibility},
			}}
		case "context.status":
			cause := launcher.ServiceCause{Family: "provider", Code: "rate_limited", ScopeKind: "account_route", Provider: "synthetic", CredentialScopeID: scopeID, Model: "demo", Region: &region, AuthoritySHA256: launcher.Digest(authority.String())}
			service := launcher.ServiceView{AgentID: b.AgentID, State: "available", Active: []launcher.ServiceCauseView{}, Pending: []launcher.ServiceCauseView{{CauseID: causeID, Cause: cause, CauseVersion: 1, MemberVersion: 1, Generation: 1, Phase: "pending", FirstSource: &source, DueUTCNS: &due}}, Unsupported: []launcher.ServiceCauseView{}, ThroughSequence: 11, SourceThrough: 7, Recovery: launcher.ServiceRecovery{RetainedSources: 1}}
			return launcher.ContextView{ContextID: b.ContextID, Revision: 4, Turns: []launcher.TurnView{}, ThroughSeq: 11, Eligibility: &eligibility, Service: &service}
		default:
			t.Errorf("unexpected request %s", request.Operation)
			return nil
		}
	})
	source := ledger.ServiceSource{Kind: "paid_call", ObservationID: observation, ObservedThrough: 7, SourceSequence: &sourceSequence, Origin: &ledger.Origin{AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID}, TurnID: turn, AttemptID: attempt, Object: &ledger.ObjectRef{SHA256: object, Bytes: 13}, ObservedUTCNS: 100, Reason: "rate_limited", Provenance: "provider_response"}
	firstTurn := ledger.EligibilityTurn{ContextID: row.ContextID, TurnID: turn, StartCommandID: start, AdmissionCommandID: admission, InputSHA256: input, TaskBinding: &ledger.TaskBinding{TaskID: task, AssignmentID: assignment, Generation: 3}}
	eligibility := session.EligibilityView{State: "first_action_required", Reason: "first_action", Version: 2, OperationID: operation, ThroughSequence: 11, FirstAction: &session.EligibilityFirstAction{
		Declaration: ledger.EligibilityFirstAction{ActionID: action, InitialTurn: firstTurn, PermittedTurn: firstTurn},
		Disposition: "terminal", FirstAdmittedTurn: &firstTurn, FirstAdmittedSequence: 1, NativeSequence: 1, BoundSequence: 2, NativeEndingSequence: 3,
	}}
	changed := ledger.RuntimeServiceAgentChanged{AgentID: row.AgentID, CauseID: causeID, Version: 1, Generation: 1, Phase: "pending", FirstSource: source, DueUTCNS: &due, Source: source}
	cause := ledger.ServiceCauseSpec{Family: "provider", Code: "rate_limited", ScopeKind: "account_route", Provider: "synthetic", CredentialScopeID: scopeID, Model: "demo", Region: &region, AuthoritySHA256: authority}
	service := session.ServiceView{AgentID: row.AgentID, State: "available", Pending: []session.ServiceCauseView{{CauseID: causeID, Cause: cause, CauseVersion: 1, MemberVersion: 1, Generation: 1, Phase: "pending", FirstSource: source, DueUTCNS: &due}}, ThroughSequence: 11, SourceThrough: 7, Recovery: session.ServiceRecovery{RetainedSources: 1}}
	view := client.Open([]launcher.SessionRow{row})
	page, err := view.Since(context.Background(), 0, 128)
	if err != nil {
		t.Fatal(err)
	}
	if page.ThroughSequence != 11 || len(page.Events) != 2 || !reflect.DeepEqual(page.Events[0].Data, changed) || !reflect.DeepEqual(page.Events[1].Data, eligibility) {
		t.Fatalf("service/eligibility page changed native meaning: %+v", page)
	}
	result, err := view.Do(context.Background(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: row.ContextID, Operation: "context.status", Arguments: session.ContextStatus{}})
	if err != nil {
		t.Fatal(err)
	}
	want := session.ContextView{ContextID: row.ContextID, Revision: 4, ThroughSequence: 11, Eligibility: &eligibility, Service: &service}
	if !reflect.DeepEqual(result.Data, want) {
		t.Fatalf("context status changed native meaning: got %#v, want %#v", result.Data, want)
	}
}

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

type pipeReply struct {
	code      launcher.Code
	result    any
	following []any
}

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
	row := launcher.SessionRow{AgentID: uuid.NewV7(), AgentName: "Scout", SessionID: uuid.NewV7(), ContextID: uuid.NewV7(), Title: "General work", ContextRevision: 1, UnknownHeldMicros: "0"}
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
		sequence := int64(1)
		for {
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
			var following []any
			if reply, ok := result.(pipeReply); ok {
				response.Code, response.Result, following = reply.code, reply.result, reply.following
			}
			raw, err = launcher.Encode(response, request.Operation)
			if err != nil {
				t.Error(err)
				return
			}
			if err = decoder.SentResponse(response); err != nil {
				t.Error(err)
				return
			}
			if err = launcher.WriteFrame(fromServer, raw); err != nil {
				t.Error(err)
				return
			}
			sequence++
			for _, frame := range following {
				envelope := launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: hello.ConnectionID, Seq: sequence}
				switch p := frame.(type) {
				case launcher.TextEnd:
					envelope.Kind = "text_end"
					p.Envelope = envelope
					frame = p
				case launcher.TextDelta:
					envelope.Kind = "text_delta"
					p.Envelope = envelope
					frame = p
				default:
					t.Errorf("unsupported following frame %T", frame)
					return
				}
				raw, err = launcher.Encode(frame, "")
				if err == nil {
					err = launcher.WriteFrame(fromServer, raw)
				}
				if err != nil {
					t.Error(err)
					return
				}
				sequence++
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

func TestSessionsRestartsStalePage(t *testing.T) {
	t.Parallel()
	first := launcher.SessionRow{AgentID: uuid.NewV7(), AgentName: "Scout", SessionID: uuid.NewV7(), ContextID: uuid.NewV7(), Title: "First", ContextRevision: 1, UnknownHeldMicros: "0"}
	health := launcher.SessionHealth{UnlistedUnknownHeldMicros: "0"}
	second := first
	second.ContextID, second.Title = uuid.NewV7(), "Second"
	attempts := make(chan int, 6)
	attempt := 0
	client, _ := pipeClient(t, func(request launcher.Request) any {
		args := request.Arguments.(launcher.SessionList)
		if args.ThroughSeq == nil {
			attempt++
			attempts <- attempt
			return launcher.SessionListResult{Rows: []launcher.SessionRow{first}, Health: health, ThroughSeq: int64(attempt), NextAgentID: first.AgentID, NextContextID: first.ContextID}
		}
		if attempt != 3 {
			return pipeReply{code: launcher.StalePage}
		}
		return launcher.SessionListResult{Rows: []launcher.SessionRow{second}, Health: health, ThroughSeq: int64(attempt)}
	})
	list, err := client.Sessions(context.Background())
	if err != nil || !reflect.DeepEqual(list.Rows, []launcher.SessionRow{first, second}) || len(attempts) != 3 {
		t.Fatalf("restart retained a stale prefix or failed to finish: rows=%v attempts=%d err=%v", list.Rows, len(attempts), err)
	}
	list, err = client.Sessions(context.Background())
	if !errors.Is(err, session.ErrServicePageStale) || len(list.Rows) != 0 || len(attempts) != 6 {
		t.Fatalf("unbounded or partial stale listing: rows=%v attempts=%d err=%v", list.Rows, len(attempts), err)
	}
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

func TestMutationViewOnRefusal(t *testing.T) {
	t.Parallel()
	turn, requestID := uuid.NewV7(), uuid.NewV7()
	receipt, effect := int64(13), int64(12)
	calls := 0
	client, row := pipeClient(t, func(request launcher.Request) any {
		if request.Operation != "message.send" {
			t.Errorf("unexpected request %s", request.Operation)
		}
		calls++
		if calls == 1 {
			return pipeReply{code: launcher.Unavailable, result: launcher.MutationResult{RequestID: requestID, BindingSequence: 10, State: "bound", TurnID: turn}}
		}
		return pipeReply{code: launcher.InProgress, result: launcher.MutationResult{RequestID: requestID, BindingSequence: 10, State: "resolved", Outcome: "applied", NativeReceiptSequence: &receipt, NativeEffectSequence: &effect, TurnID: turn}}
	})
	view := client.Open([]launcher.SessionRow{row})
	command := session.Command{Schema: 1, CommandID: requestID, ContextID: row.ContextID, Operation: "message.send", Expected: &session.ExpectedEntity{Kind: "context", ID: row.ContextID, Revision: 1}, Arguments: session.MessageSend{TurnID: turn, Text: "one submission"}}
	result, err := view.Do(context.Background(), command)
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != launcher.Unavailable {
		t.Fatalf("bound refusal lost: %+v, %v", result, err)
	}
	want := session.MutationView{RequestID: requestID, BindingSequence: 10, State: "bound", TurnID: turn}
	if result.Outcome != "refused" || result.Data != want {
		t.Fatalf("bound identity lost or reported success: %+v", result)
	}
	result, err = view.Do(context.Background(), command)
	if !errors.As(err, &refusal) || refusal.Code != launcher.InProgress {
		t.Fatalf("duplicate claim became success: %+v, %v", result, err)
	}
	want.State, want.Outcome = "resolved", "applied"
	want.NativeReceiptSequence, want.NativeEffectSequence = uint64(receipt), uint64(effect)
	if result.Outcome != "refused" || result.Data != want {
		t.Fatalf("duplicate claim lost its witness or reported success: %+v", result)
	}
}

func TestTypedTextEnd(t *testing.T) {
	t.Parallel()
	t.Run("reattach", func(t *testing.T) {
		t.Parallel()
		client, row := pipeClient(t, func(request launcher.Request) any {
			id := uuid.NewV7()
			return pipeReply{code: launcher.OK, result: launcher.TextSnapshotPart{State: "provisional", SubscriptionID: id}, following: []any{launcher.TextEnd{SubscriptionID: id, Code: launcher.ReattachRequired}}}
		})
		view := client.Open([]launcher.SessionRow{row})
		_, sub, err := view.LiveText(context.Background(), uuid.NewV7())
		if err != nil || sub == nil {
			t.Fatalf("attach: %v", err)
		}
		for range sub.Deltas {
			t.Fatal("unexpected delta")
		}
		if !errors.Is(sub.Err(), session.ErrReattachRequired) {
			t.Fatalf("lost reattach cause: %v", sub.Err())
		}
	})
	t.Run("other_end", func(t *testing.T) {
		t.Parallel()
		client, row := pipeClient(t, func(request launcher.Request) any {
			id := uuid.NewV7()
			return pipeReply{code: launcher.OK, result: launcher.TextSnapshotPart{State: "provisional", SubscriptionID: id}, following: []any{launcher.TextEnd{SubscriptionID: id, Code: launcher.TooLarge}}}
		})
		view := client.Open([]launcher.SessionRow{row})
		_, sub, err := view.LiveText(context.Background(), uuid.NewV7())
		if err != nil || sub == nil {
			t.Fatalf("attach: %v", err)
		}
		for range sub.Deltas {
			t.Fatal("unexpected delta")
		}
		var refusal *Refusal
		if !errors.As(sub.Err(), &refusal) || refusal.Code != launcher.TooLarge || errors.Is(sub.Err(), session.ErrReattachRequired) {
			t.Fatalf("stream failure became a gap: %v", sub.Err())
		}
	})
	t.Run("view_close", func(t *testing.T) {
		t.Parallel()
		id, turn := uuid.NewV7(), uuid.NewV7()
		client, row := pipeClient(t, func(request launcher.Request) any {
			if request.Operation == "text.attach" {
				return launcher.TextSnapshotPart{State: "provisional", SubscriptionID: id}
			}
			return pipeReply{code: launcher.OK, result: launcher.ContextView{ContextID: request.Binding.ContextID, Revision: 3, ThroughSeq: 7, Turns: []launcher.TurnView{}}, following: []any{
				launcher.TextDelta{SubscriptionID: id, TurnID: turn, Index: 1, Text: "late"},
				launcher.TextEnd{SubscriptionID: id, Code: launcher.Closed},
			}}
		})
		a, b := client.Open([]launcher.SessionRow{row}), client.Open([]launcher.SessionRow{row})
		_, sub, err := a.LiveText(context.Background(), turn)
		if err != nil || sub == nil {
			t.Fatalf("attach: %v", err)
		}
		a.Close()
		for range sub.Deltas {
			t.Fatal("closed view delivered a delta")
		}
		if !errors.Is(sub.Err(), session.ErrClosed) {
			t.Fatalf("view close left its stream live: %v", sub.Err())
		}
		result, err := b.Do(context.Background(), session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: row.ContextID, Operation: "context.status", Arguments: session.ContextStatus{}})
		if err != nil || result.Data.(session.ContextView).Revision != 3 {
			t.Fatalf("view close killed its sibling: %+v, %v", result, err)
		}
		// This response follows the late delta and end on the same connection.
		if _, err := client.Status(context.Background()); err != nil {
			t.Fatalf("late frames killed the shared connection: %v", err)
		}
	})
}

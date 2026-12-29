package launcherclient

import (
	"context"
	"math"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

type view struct {
	client   *Client
	bindings map[uuid.UUID]launcher.Binding
	first    launcher.Binding
	ctx      context.Context
	cancel   context.CancelFunc
	once     sync.Once
}

// Open binds an agent view to the current session.list rows, never to names.
func (c *Client) Open(rows []launcher.SessionRow) session.Session {
	ctx, cancel := context.WithCancel(context.Background())
	v := &view{client: c, bindings: map[uuid.UUID]launcher.Binding{}, ctx: ctx, cancel: cancel}
	for i, row := range rows {
		b := launcher.Binding{ColonyID: c.Welcome.ColonyID, AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID}
		v.bindings[row.ContextID] = b
		if i == 0 {
			v.first = b
		}
	}
	return v
}
func (v *view) Close() {
	v.once.Do(func() {
		v.client.mu.Lock()
		defer v.client.mu.Unlock()
		v.cancel()
		for _, stream := range v.client.streams {
			if stream.owner == v {
				stream.endLocked(session.ErrClosed)
			}
		}
	})
}
func (v *view) request(ctx context.Context, request launcher.Request) (*pending, error) {
	if v.ctx.Err() != nil {
		return nil, session.ErrClosed
	}
	return v.client.call(ctx, request, v)
}

func (v *view) Do(ctx context.Context, command session.Command) (session.CommandResult, error) {
	out := session.CommandResult{CommandID: command.CommandID, Outcome: "refused"}
	spec, ok := launcher.LookupOperation(command.Operation)
	if !ok || spec.Scope != launcher.SessionScope || command.Schema != 1 || command.CommandID[6]>>4 != 7 || command.CommandID[8]&0xc0 != 0x80 || (command.Expected != nil) != spec.NeedsExpected {
		return out, &Refusal{Code: launcher.InvalidCommand}
	}
	binding, ok := v.bindings[command.ContextID]
	if !ok {
		return out, &Refusal{Code: launcher.InvalidBinding}
	}
	request := launcher.Request{Operation: command.Operation, Binding: &binding}
	if spec.NeedsCommandID {
		request.CommandID = command.CommandID
	}
	if command.Expected != nil {
		request.Expected = &launcher.Expected{Kind: command.Expected.Kind, ID: command.Expected.ID, Revision: command.Expected.Revision}
	}
	switch a := command.Arguments.(type) {
	case session.MessageSend:
		args := launcher.MessageSend{TurnID: a.TurnID, Text: a.Text}
		for _, ref := range a.Artifacts {
			args.Artifacts = append(args.Artifacts, launcher.ArtifactRef{SourceSequence: ref.SourceSequence, SHA256: launcher.Digest(ref.SHA256.String()), Bytes: ref.Bytes})
		}
		request.Arguments = args
	case session.TurnCancel:
		request.Arguments = launcher.TurnCancel(a)
	case session.TurnStatus:
		request.Arguments = launcher.TurnStatus(a)
	case session.ContextStatus:
		request.Arguments = launcher.ContextStatus{}
	case session.PromotionPrepare:
		request.Arguments = launcher.PromotionPrepare{Attempt: (*launcher.PromotionAttempt)(a.Attempt)}
	case session.PromotionRequest:
		request.Arguments = launcher.PromotionRequest(a)
	case session.PromotionStatus:
		request.Arguments = launcher.PromotionStatus(a)
	case session.PromotionCancel:
		request.Arguments = launcher.PromotionCancel(a)
	case session.ServiceStatus:
		request.Arguments = launcher.ServiceStatus(a)
	case session.ServiceOutages:
		if a.ThroughSequence > math.MaxInt64 {
			return out, &Refusal{Code: launcher.InvalidCommand}
		}
		args := launcher.ServiceOutages{OutageID: a.OutageID, Limit: int64(a.Limit), ThroughSequence: int64(a.ThroughSequence)}
		if a.After != nil {
			n := a.After
			args.After = &launcher.ServiceOutageCursor{OutageID: n.OutageID, AgentID: n.AgentID, ThroughSequence: int64(n.ThroughSequence), CallerID: n.CallerID, FilterAgentID: n.FilterAgentID, FilterCauseID: n.FilterCauseID, FilterOutageID: n.FilterOutageID}
		}
		request.Arguments = args
	case session.ValidationRequest:
		request.Arguments = launcher.ValidationRequest{WorkspaceID: a.WorkspaceID, Subject: launcher.ValidationSubject(a.Subject)}
	case session.ValidationStatus:
		request.Arguments = launcher.ValidationStatus(a)
	case session.ValidationCancel:
		request.Arguments = launcher.ValidationCancel(a)
	case session.ValidationReproduce:
		request.Arguments = launcher.ValidationReproduce{IncidentID: a.IncidentID, ExpectedIncidentVersion: a.ExpectedIncidentVersion, Mode: a.Mode}
	default:
		return out, &Refusal{Code: launcher.InvalidCommand}
	}
	call, err := v.request(ctx, request)
	if call == nil {
		return out, err
	}
	response := call.parts[0]
	if p, ok := response.Result.(launcher.PromotionPrepareResult); ok {
		args := request.Arguments.(launcher.PromotionPrepare)
		if (args.Attempt != nil) != (p.AttemptState != nil) {
			return out, launcher.ErrProtocol
		}
	}
	mutation, isMutation := response.Result.(launcher.MutationResult)
	if isMutation {
		data := session.MutationView{RequestID: mutation.RequestID, BindingSequence: uint64(mutation.BindingSequence), State: mutation.State, Outcome: mutation.Outcome, TurnID: mutation.TurnID}
		if mutation.NativeReceiptSequence != nil {
			data.NativeReceiptSequence = uint64(*mutation.NativeReceiptSequence)
		}
		if mutation.NativeEffectSequence != nil {
			data.NativeEffectSequence = uint64(*mutation.NativeEffectSequence)
		}
		out.Data = data
	}
	// A resolved-looking payload never overrides a non-ok response code.
	if err != nil {
		if held, ok := response.Result.(launcher.HeldResult); ok {
			eligibility, conversionErr := nativeEligibility(held.Eligibility)
			if conversionErr != nil {
				return out, conversionErr
			}
			out.Data = eligibility
		}
		return out, err
	}
	if isMutation {
		out.TurnID = mutation.TurnID
		if mutation.State != "resolved" {
			return out, &Refusal{Code: launcher.InProgress}
		}
		out.Outcome = mutation.Outcome
		if mutation.NativeReceiptSequence != nil {
			out.ReceiptSequence = uint64(*mutation.NativeReceiptSequence)
		}
		if mutation.NativeEffectSequence != nil {
			out.EffectSequence = uint64(*mutation.NativeEffectSequence)
		}
		return out, nil
	}
	out.Outcome = "ok"
	if command.Operation == "validation.request" || command.Operation == "validation.cancel" || command.Operation == "validation.reproduce" {
		out.Outcome = "accepted"
	}
	out.Data, err = nativeResult(response.Result)
	if promotion, ok := out.Data.(session.PromotionResult); ok && err == nil {
		out.Outcome = promotion.Outcome
	}
	return out, err
}

func (v *view) Snapshot(ctx context.Context) (session.Snapshot, error) {
	call, err := v.request(ctx, launcher.Request{Operation: "session.snapshot", Binding: &v.first, Arguments: launcher.SessionSnapshot{}})
	if err != nil {
		return session.Snapshot{}, err
	}
	out := session.Snapshot{ThroughSequence: uint64(call.parts[0].Result.(launcher.SnapshotPart).ThroughSeq), Contexts: []session.SnapshotContext{}}
	for _, response := range call.parts {
		part := response.Result.(launcher.SnapshotPart)
		for _, row := range part.Contexts {
			if row.AgentID != v.first.AgentID || row.SessionID != v.first.SessionID {
				return session.Snapshot{}, launcher.ErrProtocol
			}
			view, err := nativeResult(row.View)
			if err != nil {
				return session.Snapshot{}, launcher.ErrProtocol
			}
			native := session.SnapshotContext{AgentID: row.AgentID, ExecutionSessionID: row.SessionID, ContextID: row.ContextID, Title: row.Title, View: view.(session.ContextView), Validations: []session.ValidationView{}}
			if native.View.Turns == nil {
				native.View.Turns = []session.TurnView{}
			}
			if last := row.LastTurn; last != nil {
				result, err := ledger.DecodeRuntimeTurnResult(last.Result.Payload)
				if err != nil || result.TurnID != last.TurnID {
					return session.Snapshot{}, launcher.ErrProtocol
				}
				native.LastTurn = &session.SnapshotTurn{Sequence: uint64(last.Sequence), TurnID: last.TurnID, Result: result}
			}
			for _, validation := range row.Validations {
				native.Validations = append(native.Validations, nativeValidation(validation))
			}
			out.Contexts = append(out.Contexts, native)
		}
	}
	return out, nil
}

func (v *view) Since(ctx context.Context, after uint64, limit int) (session.EventPage, error) {
	if after > math.MaxInt64 {
		return session.EventPage{}, &Refusal{Code: launcher.InvalidCommand}
	}
	if limit == 0 {
		limit = launcher.MaxPageRows
	}
	call, err := v.request(ctx, launcher.Request{Operation: "session.events", Binding: &v.first, Arguments: launcher.SessionEvents{AfterSeq: int64(after), Limit: int64(limit)}})
	if err != nil {
		return session.EventPage{}, err
	}
	page := call.parts[0].Result.(launcher.EventPage)
	out := session.EventPage{ThroughSequence: uint64(page.ThroughSeq), Events: []session.Event{}}
	for _, event := range page.Events {
		data, err := nativeEvent(event)
		if err != nil {
			return session.EventPage{}, err
		}
		out.Events = append(out.Events, session.Event{Sequence: uint64(event.Sequence), Type: event.Type, AgentID: event.AgentID, ExecutionSessionID: event.SessionID, ContextID: event.ContextID, TurnID: event.TurnID, OperationID: event.OperationID, WebSite: event.WebSite, Data: data})
	}
	wake := make(chan struct{})
	out.Wake = wake
	if out.ThroughSequence != after {
		// The next page replaces this unused token on the same binding.
		close(wake)
	} else {
		go func() {
			defer close(wake)
			_, _ = v.request(ctx, launcher.Request{Operation: "session.wait", Binding: &v.first, Arguments: launcher.SessionWait{Token: page.Token}})
		}()
	}
	return out, nil
}

func nativeDigest(p launcher.Digest) (ledger.Digest, error) {
	if p == "" {
		return ledger.Digest{}, nil
	}
	digest, err := ledger.ParseDigest(string(p))
	if err != nil {
		return ledger.Digest{}, launcher.ErrProtocol
	}
	return digest, nil
}
func nativeEligibilityTurn(p launcher.EligibilityTurn) (ledger.EligibilityTurn, error) {
	out := ledger.EligibilityTurn{ContextID: p.ContextID, TurnID: p.TurnID, StartCommandID: p.StartCommandID, AdmissionCommandID: p.AdmissionCommandID}
	if p.TaskBinding != nil {
		task := ledger.TaskBinding(*p.TaskBinding)
		out.TaskBinding = &task
	}
	var err error
	out.InputSHA256, err = nativeDigest(p.InputSHA256)
	return out, err
}
func nativeEligibility(p launcher.EligibilityView) (session.EligibilityView, error) {
	out := session.EligibilityView{State: p.State, Reason: p.Reason, Version: p.Version, OperationID: p.OperationID, ThroughSequence: uint64(p.ThroughSequence)}
	if f := p.FirstAction; f != nil {
		d := f.Declaration
		first := &session.EligibilityFirstAction{Declaration: ledger.EligibilityFirstAction{ActionID: d.ActionID}, Disposition: f.Disposition, FirstAdmittedSequence: uint64(f.FirstAdmittedSequence), NativeSequence: uint64(f.NativeSequence), BoundSequence: uint64(f.BoundSequence), NativeEndingSequence: uint64(f.NativeEndingSequence)}
		var err error
		first.Declaration.InitialTurn, err = nativeEligibilityTurn(d.InitialTurn)
		if err != nil {
			return out, err
		}
		first.Declaration.PermittedTurn, err = nativeEligibilityTurn(d.PermittedTurn)
		if err != nil {
			return out, err
		}
		if d.Refusal != nil {
			refusal := ledger.EligibilityRefusal(*d.Refusal)
			first.Declaration.Refusal = &refusal
		}
		if f.FirstAdmittedTurn != nil {
			turn, err := nativeEligibilityTurn(*f.FirstAdmittedTurn)
			if err != nil {
				return out, err
			}
			first.FirstAdmittedTurn = &turn
		}
		out.FirstAction = first
	}
	return out, nil
}
func nativeValidation(p launcher.ValidationView) session.ValidationView {
	out := session.ValidationView{ValidationID: p.ValidationID, State: p.State, Visibility: p.Visibility, Reason: p.Reason, Gate: p.Gate, NotLaunched: p.NotLaunched}
	if p.Incident != nil {
		out.Incident = &session.ValidationIncidentView{IncidentID: p.Incident.IncidentID, Version: p.Incident.Version, FailureGrade: p.Incident.FailureGrade}
	}
	for _, c := range p.Checks {
		check := session.ValidationCheckView{CheckID: c.CheckID, EnvironmentID: c.EnvironmentID, Outcome: c.Outcome, Reason: c.Reason, MoreNodes: int(c.MoreNodes)}
		check.Execution = (*session.CheckExecution)(c.Execution)
		for _, node := range c.Nodes {
			check.Nodes = append(check.Nodes, ledger.ValidationRequiredResult{Package: node.Package, Name: node.Name, Outcome: node.Outcome})
		}
		out.Checks = append(out.Checks, check)
	}
	return out
}
func nativePromotion(p launcher.PromotionView) session.PromotionView {
	checks := nativeValidation(launcher.ValidationView{Checks: p.Checks}).Checks
	if checks == nil {
		checks = []session.ValidationCheckView{}
	}
	return session.PromotionView{RequestID: p.RequestID, State: p.State, Phase: p.Phase, Reason: p.Reason, Visibility: p.Visibility, WorkspaceID: p.WorkspaceID, ValidationID: p.ValidationID, FailedRequestID: p.FailedRequestID, Checks: checks, CheckStopping: p.CheckStopping, ThroughSequence: uint64(p.ThroughSequence)}
}

func nativeTurn(p launcher.TurnView) (session.TurnView, error) {
	out := session.TurnView{TurnID: p.TurnID, State: p.State, Reason: p.Reason, ModelCalls: p.ModelCalls, ToolDispatches: p.ToolDispatches, BoundSequence: uint64(p.BoundSequence), OwnerVersion: p.OwnerVersion, OperationID: p.OperationID, Generation: p.Generation, SavedPhase: p.SavedPhase, ResumeState: p.ResumeState, WaitReason: p.WaitReason, DeadlineUTCNS: p.DeadlineUTCNS}
	for _, row := range p.Pending {
		pending := ledger.ContinuationPending{Kind: row.Kind, ID: row.ID, CommandID: row.CommandID, ExpectedVersion: row.ExpectedVersion}
		if row.SourceSequence != nil {
			pending.SourceSequence = *row.SourceSequence
		}
		out.Pending = append(out.Pending, pending)
	}
	if p.Result != nil {
		result, err := ledger.DecodeRuntimeTurnResult(p.Result.Payload)
		if err != nil || result.TurnID != p.TurnID {
			return out, launcher.ErrProtocol
		}
		out.Result = &result
	}
	if p.Eligibility != nil {
		eligibility, err := nativeEligibility(*p.Eligibility)
		if err != nil {
			return out, err
		}
		out.Eligibility = &eligibility
	}
	return out, nil
}
func nativeCause(p launcher.ServiceCause) (ledger.ServiceCauseSpec, error) {
	out := ledger.ServiceCauseSpec{Family: p.Family, Code: p.Code, ScopeKind: p.ScopeKind, Provider: p.Provider, CredentialScopeID: p.CredentialScopeID, CredentialVersion: p.CredentialVersion, Model: p.Model, Region: p.Region, AgentID: p.AgentID, ContextID: p.ContextID, PrivateScope: p.PrivateScope, Revision: p.Revision}
	var err error
	out.AuthoritySHA256, err = nativeDigest(p.AuthoritySHA256)
	return out, err
}
func nativeSource(p launcher.ServiceSource) (ledger.ServiceSource, error) {
	out := ledger.ServiceSource{Kind: p.Kind, ObservationID: p.ObservationID, ObservedThrough: p.ObservedThrough, SourceSequence: p.SourceSequence, CommandID: p.CommandID, TurnID: p.TurnID, AttemptID: p.AttemptID, ObservedUTCNS: p.ObservedUTCNS, ClockHeld: p.ClockHeld, Reason: p.Reason, Provenance: p.Provenance, ResetUTCNS: p.ResetUTCNS, FailedWorkCount: p.FailedWorkCount, ExecutionRunID: p.ExecutionRunID, ExecutionProof: p.ExecutionProof}
	var err error
	out.SubmissionSHA256, err = nativeDigest(p.SubmissionSHA256)
	if err != nil {
		return out, err
	}
	out.WorksetSHA256, err = nativeDigest(p.WorksetSHA256)
	if err != nil {
		return out, err
	}
	if p.Origin != nil {
		origin := ledger.Origin(*p.Origin)
		out.Origin = &origin
	}
	if p.Object != nil {
		digest, err := nativeDigest(p.Object.SHA256)
		if err != nil {
			return out, err
		}
		out.Object = &ledger.ObjectRef{SHA256: digest, Bytes: p.Object.Bytes}
	}
	if m := p.Money; m != nil {
		money := &ledger.ServiceMoney{Scope: ledger.PaidScope(m.Scope), Period: m.Period, SpendSequence: m.SpendSequence, Mode: m.Mode, OccupiedMicros: m.OccupiedMicros, CeilingMicros: m.CeilingMicros, Coverage: m.Coverage, EligibleWorkCount: m.EligibleWorkCount, FailedWorkCount: m.FailedWorkCount}
		money.WorksetSHA256, err = nativeDigest(m.WorksetSHA256)
		if err != nil {
			return out, err
		}
		out.Money = money
	}
	if p.Completion != nil {
		c := p.Completion
		out.Completion = &ledger.ServiceCompletion{Provider: c.Provider, Terminal: c.Terminal, NativeResultSequence: c.NativeResultSequence, FinancialKind: c.FinancialKind}
		if c.Permit != nil {
			permit := ledger.ServiceCompletionPermit(*c.Permit)
			out.Completion.Permit = &permit
		}
	}
	return out, nil
}
func nativeService(p launcher.ServiceView) (session.ServiceView, error) {
	out := session.ServiceView{AgentID: p.AgentID, State: p.State, ThroughSequence: uint64(p.ThroughSequence), SourceThrough: p.SourceThrough, Recovery: session.ServiceRecovery{UncoveredObservations: int(p.Recovery.UncoveredObservations), RetainedSources: int(p.Recovery.RetainedSources), LastErrorClass: p.Recovery.LastErrorClass}}
	for _, group := range []struct {
		wire   []launcher.ServiceCauseView
		native *[]session.ServiceCauseView
	}{{p.Active, &out.Active}, {p.Pending, &out.Pending}, {p.Unsupported, &out.Unsupported}} {
		for _, row := range group.wire {
			cause, err := nativeCause(row.Cause)
			if err != nil {
				return out, err
			}
			value := session.ServiceCauseView{CauseID: row.CauseID, OutageID: row.OutageID, Cause: cause, CauseVersion: row.CauseVersion, MemberVersion: row.MemberVersion, Generation: row.Generation, Phase: row.Phase, Condition: row.Condition, DueUTCNS: row.DueUTCNS}
			if row.FirstSource != nil {
				value.FirstSource, err = nativeSource(*row.FirstSource)
				if err != nil {
					return out, err
				}
			}
			*group.native = append(*group.native, value)
		}
	}
	return out, nil
}
func nativeResult(value any) (any, error) {
	switch p := value.(type) {
	case launcher.PromotionPrepareResult:
		out := session.PromotionPrepareResult{
			ContextRevision: p.ContextRevision, Working: p.Working, LandingRunning: p.LandingRunning,
			ScratchState: p.ScratchState, Target: (*session.PromotionTarget)(p.Target),
		}
		if p.AttemptState != nil {
			out.AttemptState = *p.AttemptState
		}
		return out, nil
	case launcher.PromotionStatusResult:
		out := make([]session.PromotionView, 0, len(p.Views))
		for _, view := range p.Views {
			out = append(out, nativePromotion(view))
		}
		return out, nil
	case launcher.PromotionResult:
		outcome := ""
		switch p.Outcome {
		case "accepted":
			outcome = "cancelled"
		case "too_late":
			outcome = "too_late"
		case "applied":
			outcome = "already_terminal"
		default:
			return nil, launcher.ErrProtocol
		}
		return session.PromotionResult{RequestID: p.RequestID, Outcome: outcome, View: nativePromotion(p.View)}, nil
	case launcher.ValidationView:
		return nativeValidation(p), nil
	case launcher.TurnView:
		return nativeTurn(p)
	case launcher.ContextView:
		out := session.ContextView{ContextID: p.ContextID, Revision: uint64(p.Revision), ThroughSequence: uint64(p.ThroughSeq)}
		for _, row := range p.Turns {
			turn, err := nativeTurn(row)
			if err != nil {
				return nil, err
			}
			out.Turns = append(out.Turns, turn)
		}
		if p.Eligibility != nil {
			eligibility, err := nativeEligibility(*p.Eligibility)
			if err != nil {
				return nil, err
			}
			out.Eligibility = &eligibility
		}
		if p.Service != nil {
			service, err := nativeService(*p.Service)
			if err != nil {
				return nil, err
			}
			out.Service = &service
		}
		return out, nil
	case launcher.ServiceView:
		return nativeService(p)
	case launcher.ServiceOutagePage:
		out := session.ServiceOutagePage{ThroughSequence: uint64(p.ThroughSequence)}
		for _, row := range p.Rows {
			cause, err := nativeCause(row.Cause)
			if err != nil {
				return nil, err
			}
			out.Rows = append(out.Rows, session.ServiceOutageRow{OutageID: row.OutageID, CauseID: row.CauseID, AgentID: row.AgentID, Cause: cause, Generation: row.Generation, Active: row.Active, Unsupported: row.Unsupported, BeginNoticeID: row.BeginNoticeID, EndNoticeID: row.EndNoticeID, BeginSequence: uint64(row.BeginSequence), EndSequence: uint64(row.EndSequence), Members: row.Members, ActiveMembers: row.ActiveMembers})
		}
		if p.Next != nil {
			n := p.Next
			out.Next = &session.ServiceOutageCursor{OutageID: n.OutageID, AgentID: n.AgentID, ThroughSequence: uint64(n.ThroughSequence), CallerID: n.CallerID, FilterAgentID: n.FilterAgentID, FilterCauseID: n.FilterCauseID, FilterOutageID: n.FilterOutageID}
		}
		return out, nil
	default:
		return nil, launcher.ErrIncompatible
	}
}
func nativeEvent(event launcher.Event) (any, error) {
	switch p := event.Data.(type) {
	case launcher.TaskBinding:
		return ledger.TaskBinding(p), nil
	case launcher.TaskListNotice:
		change, err := ledger.DecodeRuntimeTaskListChanged(p.Change.Payload)
		if err != nil {
			return nil, launcher.ErrProtocol
		}
		return session.TaskListChange{Change: change, TaskContextID: p.TaskContextID, RelatedContextID: p.RelatedContextID, RemainingMicros: p.RemainingMicros}, nil
	case launcher.OnlineNotice:
		n := session.OnlineNotice{ToolID: p.ToolID, ServiceID: p.ServiceID, BindingID: p.BindingID, Name: p.Name, Action: p.Action, Kind: p.Kind, Revision: p.Revision,
			Target: p.Target, RequestSequence: p.RequestSequence, EndSequence: p.EndSequence, Outcome: p.Outcome, Cause: p.Cause, RemoteError: p.RemoteError, Withheld: p.Withheld}
		n.DescriptorSHA256, _ = ledger.ParseDigest(string(p.DescriptorSHA256))
		if p.RequestSequence != 0 {
			n.ArgumentsSHA256, _ = ledger.ParseDigest(string(p.ArgumentsSHA256))
		}
		return n, nil
	case launcher.CommandNotice:
		return session.CommandNotice(p), nil
	case launcher.WebNotice:
		return session.WebNotice{ToolID: p.ToolID, Outcome: p.Outcome, Cause: session.WebCause(p.Cause)}, nil
	case launcher.WebSearched:
		return session.WebSearched(p), nil
	case launcher.FolderNotice:
		return session.FolderNotice{
			ToolID: p.ToolID, Operation: p.Operation, Outcome: p.Outcome, FolderID: p.FolderID,
			Folder: p.Folder, FolderPath: p.FolderPath, Path: p.Path, NewPath: p.NewPath, Cause: p.Cause,
			Change: uint64(p.Change), Native: p.Native, Created: p.Created,
		}, nil
	case launcher.ChecksNotice:
		return session.ChecksNotice{ToolID: p.ToolID, Outcome: p.Outcome, ResourceState: p.ResourceState, Cause: session.ChecksCause(p.Cause), Execution: (*session.CheckExecution)(p.Execution)}, nil
	case launcher.ValidationView:
		return nativeValidation(p), nil
	case launcher.ValidationHookRefusal:
		return session.ValidationHookRefusal(p), nil
	case launcher.EligibilityView:
		return nativeEligibility(p)
	case launcher.ObjectRef:
		digest, err := ledger.ParseDigest(string(p.SHA256))
		return ledger.ObjectRef{SHA256: digest, Bytes: p.Bytes}, err
	case launcher.ServiceChanged:
		out := ledger.RuntimeServiceAgentChanged{AgentID: p.AgentID, CauseID: p.CauseID, ExpectedVersion: p.ExpectedVersion, Version: p.Version, Generation: p.Generation, Phase: p.Phase, DueUTCNS: p.DueUTCNS, OutageID: p.OutageID}
		var err error
		out.FirstSource, err = nativeSource(p.FirstSource)
		if err != nil {
			return out, err
		}
		out.Source, err = nativeSource(p.Source)
		return out, err
	case launcher.OutageNotice:
		return ledger.RuntimeServiceOutageNotice(p), nil
	case launcher.RecordPayload:
		var value any
		var err error
		switch p.RecordType {
		case ledger.TypeRuntimeTurnBound:
			value, err = ledger.DecodeRuntimeTurnBound(p.Payload)
		case ledger.TypeRuntimeToolStarted:
			value, err = ledger.DecodeRuntimeToolStarted(p.Payload)
		case ledger.TypeRuntimeToolResult:
			value, err = ledger.DecodeRuntimeToolResult(p.Payload)
		case ledger.TypeRuntimePaidResult:
			value, err = ledger.DecodeRuntimePaidResult(p.Payload)
		case ledger.TypeRuntimeTurnResult:
			value, err = ledger.DecodeRuntimeTurnResult(p.Payload)
		default:
			return nil, launcher.ErrIncompatible
		}
		if err != nil {
			return nil, launcher.ErrProtocol
		}
		return value, nil
	default:
		return nil, launcher.ErrIncompatible
	}
}

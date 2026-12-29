package host

import (
	"context"
	"errors"
	"math"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type submissionClaim struct {
	principal ledger.LauncherPrincipal
	digest    ledger.Digest
}
type waitToken struct {
	binding launcher.Binding
	wake    <-chan struct{}
}
type textStream struct {
	binding launcher.Binding
	sub     *session.TextSubscription
}

func refusalCode(err error) launcher.Code {
	var busy *agents.BusyError
	detail, workspaceError := workspaceRefusal(err)
	switch {
	case err == nil:
		return launcher.OK
	case errors.Is(err, agents.ErrCommandMismatch):
		return launcher.CommandMismatch
	case errors.Is(err, agents.ErrRevision), errors.Is(err, agents.ErrContinuationStale):
		return launcher.StaleRevision
	case errors.Is(err, session.ErrServicePageStale):
		return launcher.StalePage
	case errors.Is(err, session.ErrEligibilityHeld):
		return launcher.Held
	case errors.Is(err, agents.ErrRecoveryPending):
		return launcher.RecoveryPending
	case errors.As(err, &busy):
		return launcher.Busy
	case errors.Is(err, agents.ErrTooLarge), errors.Is(err, launcher.ErrTooLarge):
		return launcher.TooLarge
	case errors.Is(err, agents.ErrNotBound):
		return launcher.InvalidBinding
	case errors.Is(err, agents.ErrDenied):
		return launcher.Unauthorized
	case workspaceError:
		if detail != nil && detail.Class == "busy" {
			return launcher.Busy
		}
		return launcher.Unavailable
	case errors.Is(err, session.ErrCursorGap):
		return launcher.CursorGap
	case errors.Is(err, session.ErrReattachRequired):
		return launcher.ReattachRequired
	case errors.Is(err, agents.ErrInvalid):
		return launcher.InvalidCommand
	case errors.Is(err, session.ErrClosed), errors.Is(err, agents.ErrClosed):
		return launcher.Closed
	default:
		return launcher.Unavailable
	}
}

func workspaceRefusal(err error) (*launcher.RefusalDetail, bool) {
	var busy *workspace.BusyError
	var unavailable *workspace.UnavailableError
	var refused *workspace.RefusalError
	class, reason := "unavailable", ""
	switch {
	case errors.As(err, &busy):
		class, reason = "busy", busy.Reason
	case errors.As(err, &unavailable):
		reason = unavailable.Reason
	case errors.As(err, &refused):
		reason = refused.Reason
	default:
		return nil, false
	}
	if len(reason) == 0 || len(reason) > 64 {
		return nil, true
	}
	for _, c := range reason {
		if c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return nil, true
		}
	}
	return &launcher.RefusalDetail{Class: class, Reason: reason}, true
}

// Refusal detail is typed, bounded metadata, never an originating error string.
func (c *connection) respondError(r launcher.Request, code launcher.Code, data any, err error) {
	var detail *launcher.RefusalDetail
	var validation *agents.ValidationRefusal
	var busy *agents.BusyError
	var paid *agents.RefusalCause
	if errors.As(err, &validation) {
		detail = &launcher.RefusalDetail{Class: validation.Class, Reason: validation.Reason, Name: validation.Name}
	} else if errors.As(err, &busy) {
		reason := busy.Reason
		if reason == "" {
			reason = "private_capacity"
		}
		detail = &launcher.RefusalDetail{Class: "busy", Reason: reason, ScopeKind: busy.Scope.Kind, ScopeID: busy.Scope.ID, Operation: r.Operation}
	} else if errors.As(err, &paid) {
		detail = &launcher.RefusalDetail{Class: string(code), Reason: paid.Code, ScopeKind: paid.Scope.Kind, ScopeID: paid.Scope.ID, RouteID: paid.RouteID, CredentialScopeID: paid.CredentialScopeID, Operation: r.Operation}
	} else if errors.Is(err, agents.ErrDenied) {
		detail = &launcher.RefusalDetail{Class: "denied", Reason: "required_authority_missing", Operation: r.Operation}
	} else {
		detail, _ = workspaceRefusal(err)
	}
	if detail == nil || code == launcher.OK {
		c.respond(r, code, data)
		return
	}
	response := &launcher.Response{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: 1, Kind: "response"}, RPCID: r.RPCID, Code: code, Last: true, Result: data, Refusal: detail}
	if _, encodeErr := launcher.Encode(*response, r.Operation); encodeErr != nil {
		c.respond(r, code, data)
		return
	}
	c.enqueue(outbound{response: response, operation: r.Operation})
}

func nativePrincipal(p launcher.Principal) ledger.LauncherPrincipal {
	out := ledger.LauncherPrincipal{Kind: p.Kind, UserSID: p.UserSID, AuthenticationID: p.AuthenticationID}
	if p.UID != nil {
		uid := int64(*p.UID)
		out.UID = &uid
	}
	return out
}

func (c *connection) sessionView(r launcher.Request) (session.Session, error) {
	if r.Binding == nil || r.Binding.ColonyID != c.host.Status().ColonyID {
		return nil, agents.ErrNotBound
	}
	page, err := c.host.composition.Service.LauncherSessions(c.ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range page.Rows {
		o := row.Origin
		if o.AgentID == r.Binding.AgentID && o.SessionID == r.Binding.SessionID && o.ContextID == r.Binding.ContextID {
			return c.host.composition.Service.OpenSession(c.ctx, agents.Binding{AgentID: o.AgentID, ContextID: o.ContextID})
		}
	}
	return nil, agents.ErrNotBound
}

// Sample before reading the receipt. A connection stays welcomed through
// its last worker, so once absent it cannot submit after that read.
func (h *Host) welcomed(id uuid.UUID) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for peer := range h.connections {
		if peer.welcomed && peer.id == id {
			return true
		}
	}
	return false
}

func (c *connection) dispatchSession(r launcher.Request) {
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		if r.Operation == "session.list" {
			c.listSessions(r)
			return
		}
		var deciding bool
		if a, ok := r.Arguments.(launcher.PromotionPrepare); ok && a.Attempt != nil {
			deciding = c.host.welcomed(a.Attempt.ConnectionID)
		}
		view, err := c.sessionView(r)
		if err != nil {
			c.respondError(r, refusalCode(err), nil, err)
			return
		}
		if r.Operation == "text.attach" {
			c.attachText(r, view)
			return
		}
		defer view.Close()
		spec, _ := launcher.LookupOperation(r.Operation)
		if spec.Idempotency == launcher.LauncherBind {
			c.submit(r)
			return
		}
		command := session.Command{Schema: 1, CommandID: uuid.NewV7(), ContextID: r.Binding.ContextID, Operation: r.Operation}
		switch a := r.Arguments.(type) {
		case launcher.TurnStatus:
			command.Arguments = session.TurnStatus{TurnID: a.TurnID}
		case launcher.ContextStatus:
			command.Arguments = session.ContextStatus{}
		case launcher.ServiceStatus:
			command.Arguments = session.ServiceStatus{AgentID: a.AgentID}
		case launcher.ServiceOutages:
			command.Arguments = session.ServiceOutages{OutageID: a.OutageID, After: nativeOutageCursor(a.After), Limit: int(a.Limit), ThroughSequence: uint64(a.ThroughSequence)}
		case launcher.ValidationRequest:
			command.Arguments = session.ValidationRequest{WorkspaceID: a.WorkspaceID, Subject: session.ValidationSubject(a.Subject)}
		case launcher.ValidationStatus:
			command.Arguments = session.ValidationStatus{ValidationID: a.ValidationID}
		case launcher.PromotionPrepare:
			command.Arguments = session.PromotionPrepare{Attempt: (*session.PromotionAttempt)(a.Attempt)}
		case launcher.PromotionStatus:
			command.Arguments = session.PromotionStatus{RequestID: a.RequestID}
		case launcher.PromotionCancel:
			command.Arguments = session.PromotionCancel{RequestID: a.RequestID}
		case launcher.ValidationCancel:
			command.Arguments = session.ValidationCancel{ValidationID: a.ValidationID}
		case launcher.ValidationReproduce:
			command.Arguments = session.ValidationReproduce{IncidentID: a.IncidentID, ExpectedIncidentVersion: a.ExpectedIncidentVersion, Mode: a.Mode}
		case launcher.SessionEvents:
			c.events(r, view, a)
			return
		case launcher.SessionSnapshot:
			c.snapshot(r, view)
			return
		case launcher.SessionWait:
			c.waitEvents(r, a)
			return
		case launcher.TextClose:
			c.closeText(r, a)
			return
		case launcher.TextFinal:
			text, err := view.FinalText(c.ctx, a.TurnID)
			if err != nil {
				c.respondError(r, refusalCode(err), nil, err)
				return
			}
			c.textParts(r, launcher.TextPart{Text: text})
			return
		default:
			c.respond(r, launcher.InvalidCommand, nil)
			return
		}
		callContext := c.ctx
		if spec.Idempotency == launcher.NativeReceipt || spec.Idempotency == launcher.NativeState {
			h := c.host
			h.mu.Lock()
			if h.status.State != "ready" {
				h.mu.Unlock()
				c.respond(r, launcher.NotReady, nil)
				return
			}
			h.submissions.Add(1)
			h.mu.Unlock()
			defer h.submissions.Done()
			command.CommandID = r.CommandID
			callContext = context.Background()
		}
		result, err := view.Do(callContext, command)
		if err != nil {
			c.respondError(r, refusalCode(err), nil, err)
			return
		}
		if p, ok := result.Data.(session.PromotionPrepareResult); ok {
			out := launcher.PromotionPrepareResult{
				ContextRevision: p.ContextRevision, Working: p.Working, LandingRunning: p.LandingRunning,
				ScratchState: p.ScratchState, Target: (*launcher.PromotionTarget)(p.Target),
			}
			if p.AttemptState != "" {
				if p.AttemptState == "deciding" && !deciding {
					p.AttemptState = "not_admitted"
				}
				out.AttemptState = &p.AttemptState
			}
			c.respond(r, launcher.OK, out)
			return
		}
		data, err := wireResult(result.Data)
		c.respondError(r, refusalCode(err), data, err)
	}()
}

func (c *connection) listSessions(r launcher.Request) {
	a := r.Arguments.(launcher.SessionList)
	page, err := c.host.composition.Service.LauncherSessionList(c.ctx)
	if err != nil {
		c.respondError(r, refusalCode(err), nil, err)
		return
	}
	if a.ThroughSeq != nil && *a.ThroughSeq != int64(page.Through) {
		c.respond(r, launcher.StalePage, nil)
		return
	}
	out := launcher.SessionListResult{
		Rows:       []launcher.SessionRow{},
		ThroughSeq: int64(page.Through),
		Health:     launcher.SessionHealth(page.Health),
	}
	for _, row := range page.Rows {
		o := row.Origin
		if a.AfterAgentID != (uuid.UUID{}) && (o.AgentID.String() < a.AfterAgentID.String() || o.AgentID == a.AfterAgentID && o.ContextID.String() <= a.AfterContextID.String()) {
			continue
		}
		if len(out.Rows) == int(a.Limit) {
			last := out.Rows[len(out.Rows)-1]
			out.NextAgentID, out.NextContextID = last.AgentID, last.ContextID
			break
		}
		out.Rows = append(out.Rows, launcher.SessionRow{
			AgentID: o.AgentID, AgentName: row.AgentName, SessionID: o.SessionID, ContextID: o.ContextID,
			Title: row.Title, ContextRevision: int64(row.Revision),
			UnknownHolds: row.UnknownHolds, UnknownHeldMicros: row.UnknownHeldMicros, QuarantinedChecks: row.QuarantinedChecks,
		})
	}
	// Session probes and stale partial pages must not consume the startup report.
	if a.Window && out.NextAgentID == (uuid.UUID{}) {
		c.host.mu.Lock()
		if c.host.composition.windowAttached && out.Health.CheckUpgrade == "resumed" {
			out.Health.CheckUpgrade = ""
		}
		c.host.composition.windowAttached = true
		reports := c.host.composition.FolderRecovery
		c.host.composition.FolderRecovery = nil
		commands := c.host.composition.CommandRecovery
		c.host.composition.CommandRecovery = nil
		out.DisabledServices = c.host.composition.DisabledServices
		c.host.composition.DisabledServices = nil
		c.host.mu.Unlock()
		for _, v := range commands {
			out.CommandRecovery = append(out.CommandRecovery, launcher.CommandRecovery(v))
		}
		for _, v := range reports {
			out.FolderRecovery = append(out.FolderRecovery, launcher.FolderRecovery{
				Agent: v.Agent, Folder: v.Folder, Path: v.Path, NewPath: v.NewPath,
				Change: int64(v.Change), RestoreOf: int64(v.RestoreOf), Outcome: v.Outcome, Reason: v.Reason,
				Created: v.Created, Deleted: v.Deleted, EarlierContent: v.EarlierContent, Kept: v.Kept,
			})
		}
	}
	c.respond(r, launcher.OK, out)
}

func launcherMeaning(r launcher.Request) (ledger.LauncherMeaning, error) {
	if r.Binding == nil || r.Expected == nil {
		return ledger.LauncherMeaning{}, agents.ErrInvalid
	}
	b := r.Binding
	m := ledger.LauncherMeaning{Version: ledger.LauncherMeaningVersion, Origin: ledger.Origin{AgentID: b.AgentID, SessionID: b.SessionID, ContextID: b.ContextID}, CommandID: r.CommandID, Operation: r.Operation, Expected: ledger.LauncherTarget(*r.Expected)}
	switch a := r.Arguments.(type) {
	case launcher.MessageSend:
		input := ledger.LauncherMessageSend{TurnID: a.TurnID, Text: a.Text, Artifacts: []ledger.ArtifactRef{}}
		for _, ref := range a.Artifacts {
			digest, err := ledger.ParseDigest(string(ref.SHA256))
			if err != nil {
				return m, agents.ErrInvalid
			}
			input.Artifacts = append(input.Artifacts, ledger.ArtifactRef{SourceSequence: ref.SourceSequence, SHA256: digest, Bytes: ref.Bytes})
		}
		m.Arguments = input
	case launcher.TurnCancel:
		m.Arguments = ledger.LauncherTurnCancel{TurnID: a.TurnID}
	case launcher.PromotionRequest:
		m.Arguments = ledger.LauncherPromotionRequest{WorkspaceID: a.WorkspaceID, Head: a.Head, RestartFrom: a.RestartFrom}
	default:
		return m, agents.ErrInvalid
	}
	return m, nil
}

func (c *connection) submit(r launcher.Request) {
	meaning, err := launcherMeaning(r)
	if err != nil {
		c.respondError(r, refusalCode(err), nil, err)
		return
	}
	digest, err := meaning.Digest()
	if err != nil {
		c.respond(r, launcher.InvalidCommand, nil)
		return
	}
	principal := nativePrincipal(c.principal)
	h := c.host
	h.mu.Lock()
	if h.status.State != "ready" {
		h.mu.Unlock()
		c.respond(r, launcher.NotReady, nil)
		return
	}
	if claim, exists := h.submitting[r.CommandID]; exists {
		h.mu.Unlock()
		if claim.digest != digest || !claim.principal.SameIdentity(principal) {
			c.respond(r, launcher.CommandMismatch, nil)
			return
		}
		result, err := h.composition.Service.LauncherRequestStatus(c.ctx, principal, meaning.Origin, r.CommandID)
		if err != nil || result.BindingSequence == 0 {
			c.respond(r, launcher.InProgress, nil)
			return
		}
		if result.State != "resolved" {
			result.State = "in_progress"
		}
		c.respond(r, launcher.InProgress, wireMutation(result, launcher.InProgress))
		return
	}
	if h.submitting == nil {
		h.submitting = make(map[uuid.UUID]submissionClaim)
	}
	h.submitting[r.CommandID] = submissionClaim{principal, digest}
	h.submissions.Add(1)
	h.mu.Unlock()
	claimHeld := true
	releaseClaim := func() {
		if !claimHeld {
			return
		}
		h.mu.Lock()
		delete(h.submitting, r.CommandID)
		claimHeld = false
		h.mu.Unlock()
	}
	defer h.submissions.Done()
	defer releaseClaim()
	// A connection owns delivery only. Its cancellation cannot kill an accepted
	// mutation or erase the host's claim before native acceptance is observed.
	submit := h.composition.Service.SubmitLauncher
	if a, ok := r.Arguments.(launcher.PromotionRequest); ok && a.RequireIdle {
		submit = h.composition.Service.SubmitLanding
	}
	result, err := submit(context.Background(), principal, meaning)
	// The claim describes the native call, not response delivery.
	releaseClaim()
	code := refusalCode(err)
	if result.State == "admitted_unbound" {
		code = launcher.RecoveryPending
	}
	var data any
	if result.BindingSequence != 0 {
		data = wireMutation(result, code)
	}
	var held *agents.EligibilityHeldError
	if errors.As(err, &held) {
		data = launcher.HeldResult{Eligibility: wireEligibility(held.EligibilityView), BindingSequence: int64(result.BindingSequence)}
	}
	c.respondError(r, code, data, err)
}

func wireMutation(r agents.LauncherResult, code launcher.Code) launcher.MutationResult {
	out := launcher.MutationResult{RequestID: r.RequestID, BindingSequence: int64(r.BindingSequence), State: r.State, Outcome: r.Outcome, TurnID: r.TurnID}
	if code != launcher.OK {
		out.Code = code
	}
	if r.ReceiptSequence != 0 {
		n := int64(r.ReceiptSequence)
		out.NativeReceiptSequence = &n
	}
	if r.EffectSequence != 0 {
		n := int64(r.EffectSequence)
		out.NativeEffectSequence = &n
	}
	return out
}

func (c *connection) events(r launcher.Request, view session.Session, a launcher.SessionEvents) {
	page, err := view.Since(c.ctx, uint64(a.AfterSeq), int(a.Limit))
	if err != nil {
		c.respondError(r, refusalCode(err), nil, err)
		return
	}
	out := launcher.EventPage{Events: []launcher.Event{}, ThroughSeq: int64(page.ThroughSequence), Token: uuid.NewV7()}
	for _, event := range page.Events {
		data, err := wireEvent(event)
		if err != nil {
			c.respondError(r, refusalCode(err), nil, err)
			return
		}
		out.Events = append(out.Events, launcher.Event{Sequence: int64(event.Sequence), Type: event.Type, AgentID: event.AgentID, SessionID: event.ExecutionSessionID, ContextID: event.ContextID, TurnID: event.TurnID, OperationID: event.OperationID, WebSite: event.WebSite, Data: data})
	}
	c.resources.Lock()
	for id, token := range c.waits {
		if token.binding == *r.Binding {
			delete(c.waits, id)
			c.resourceFreed()
		}
	}
	if c.resourceCount() >= launcher.MaxResources-1 {
		c.resources.Unlock()
		c.respond(r, launcher.Busy, nil)
		return
	}
	c.waits[out.Token] = waitToken{*r.Binding, page.Wake}
	c.resources.Unlock()
	response := &launcher.Response{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: 1, Kind: "response"}, RPCID: r.RPCID, Code: launcher.OK, Last: true, Result: out}
	if _, err := launcher.Encode(*response, r.Operation); err != nil {
		c.resources.Lock()
		delete(c.waits, out.Token)
		c.resourceFreed()
		c.resources.Unlock()
		c.respondError(r, refusalCode(err), nil, err)
		return
	}
	c.streamOutput(outbound{response: response, operation: r.Operation})
}
func (c *connection) waitEvents(r launcher.Request, a launcher.SessionWait) {
	c.resources.Lock()
	token, ok := c.waits[a.Token]
	if ok && token.binding == *r.Binding {
		delete(c.waits, a.Token)
	} else {
		ok = false
	}
	c.resourceFreed()
	c.resources.Unlock()
	if !ok {
		c.respond(r, launcher.InvalidCommand, nil)
		return
	}
	select {
	case <-c.ctx.Done():
	case <-token.wake:
		c.respond(r, launcher.OK, launcher.EmptyResult{})
	}
}

func (c *connection) snapshot(r launcher.Request, view session.Session) {
	snapshot, err := view.Snapshot(c.ctx)
	if err != nil {
		c.respondError(r, refusalCode(err), nil, err)
		return
	}
	parts, err := c.snapshotParts(r, snapshot)
	if err != nil {
		c.respondError(r, refusalCode(err), nil, err)
		return
	}
	for i := range parts {
		if !c.streamOutput(outbound{response: &parts[i], operation: r.Operation}) {
			return
		}
	}
}

// Prepare every part before sending any. Reserve the full frame-sequence width
// because the connection writer assigns the actual sequence after queueing.
func (c *connection) snapshotParts(r launcher.Request, snapshot session.Snapshot) ([]launcher.Response, error) {
	const maxSequence = 1<<63 - 1
	if snapshot.ThroughSequence > maxSequence {
		return nil, launcher.ErrProtocol
	}
	var parts []launcher.Response
	current := launcher.SnapshotPart{ThroughSeq: int64(snapshot.ThroughSequence), Contexts: []launcher.SnapshotContext{}}
	response := func(last bool) launcher.Response {
		return launcher.Response{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: maxSequence, Kind: "response"}, RPCID: r.RPCID, Code: launcher.OK, Part: int64(len(parts)), Last: last, Result: current}
	}
	for _, row := range snapshot.Contexts {
		if row.AgentID != r.Binding.AgentID || row.ExecutionSessionID != r.Binding.SessionID || row.View.ThroughSequence != snapshot.ThroughSequence || row.View.ContextID != row.ContextID {
			return nil, launcher.ErrProtocol
		}
		view, err := wireResult(row.View)
		if err != nil {
			return nil, err
		}
		wire := launcher.SnapshotContext{AgentID: row.AgentID, SessionID: row.ExecutionSessionID, ContextID: row.ContextID, Title: row.Title, View: view.(launcher.ContextView), Validations: []launcher.ValidationView{}}
		if last := row.LastTurn; last != nil {
			if last.Sequence == 0 || last.Sequence > snapshot.ThroughSequence || last.Result.TurnID != last.TurnID {
				return nil, launcher.ErrProtocol
			}
			raw, err := last.Result.Encode()
			if err != nil {
				return nil, err
			}
			wire.LastTurn = &launcher.SnapshotTurn{Sequence: int64(last.Sequence), TurnID: last.TurnID, Result: launcher.RecordPayload{RecordType: ledger.TypeRuntimeTurnResult, RecordVersion: 1, Payload: raw}}
		}
		for _, validation := range row.Validations {
			wire.Validations = append(wire.Validations, wireValidation(validation))
		}
		if len(current.Contexts) == launcher.MaxPageRows {
			parts = append(parts, response(false))
			current.Contexts = []launcher.SnapshotContext{}
		}
		current.Contexts = append(current.Contexts, wire)
		if _, err := launcher.Encode(response(false), r.Operation); err != nil {
			if !errors.Is(err, launcher.ErrTooLarge) || len(current.Contexts) == 1 {
				return nil, err
			}
			current.Contexts = current.Contexts[:len(current.Contexts)-1]
			parts = append(parts, response(false))
			current.Contexts = []launcher.SnapshotContext{wire}
			if _, err := launcher.Encode(response(false), r.Operation); err != nil {
				return nil, err
			}
		}
	}
	final := response(true)
	if _, err := launcher.Encode(final, r.Operation); err != nil {
		return nil, err
	}
	return append(parts, final), nil
}

func (c *connection) textParts(r launcher.Request, data any) bool {
	response := launcher.Response{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: 1, Kind: "response"}, RPCID: r.RPCID, Code: launcher.OK, Last: true, Result: data}
	parts, err := launcher.ChunkText(response, r.Operation)
	if err != nil {
		c.respondError(r, refusalCode(err), nil, err)
		return false
	}
	for i := range parts {
		if !c.streamOutput(outbound{response: &parts[i], operation: r.Operation}) {
			return false
		}
	}
	return true
}
func (c *connection) attachText(r launcher.Request, view session.Session) {
	defer view.Close()
	a := r.Arguments.(launcher.TextAttach)
	snapshot, sub, err := view.LiveText(c.ctx, a.TurnID)
	if err != nil {
		c.respondError(r, refusalCode(err), nil, err)
		return
	}
	out := launcher.TextSnapshotPart{Text: snapshot.Text, DeltaHighWater: int64(snapshot.DeltaHighWater), State: snapshot.State, FinalMessageObject: wireObject(snapshot.FinalMessageObject)}
	if sub == nil {
		c.textParts(r, out)
		return
	}
	defer sub.Close()
	id := uuid.NewV7()
	c.resources.Lock()
	if c.resourceCount() >= launcher.MaxResources-1 {
		c.resources.Unlock()
		c.respond(r, launcher.Busy, nil)
		return
	}
	c.streams[id] = textStream{*r.Binding, sub}
	c.resources.Unlock()
	defer func() { c.resources.Lock(); delete(c.streams, id); c.resourceFreed(); c.resources.Unlock() }()
	out.SubscriptionID = id
	if !c.textParts(r, out) {
		return
	}
	highWater := snapshot.DeltaHighWater
	for {
		select {
		case <-c.ctx.Done():
			return
		case delta, ok := <-sub.Deltas:
			if !ok {
				code := refusalCode(sub.Err())
				if sub.Err() == nil || errors.Is(sub.Err(), session.ErrFinished) {
					code = launcher.OK
				}
				end := &launcher.TextEnd{SubscriptionID: id, Code: code}
				var cause *session.ChecksError
				if errors.As(sub.Err(), &cause) {
					value := launcher.ChecksCause(cause.Cause)
					end.Cause = &value
				}
				c.streamOutput(outbound{end: end})
				return
			}
			frame := &launcher.TextDelta{Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: 1, Kind: "text_delta"}, SubscriptionID: id, TurnID: a.TurnID, Index: int64(delta.Index), Text: delta.Text}
			if _, err := launcher.Encode(*frame, ""); err != nil || delta.Index != highWater+1 {
				code := launcher.ReattachRequired
				if err != nil {
					code = refusalCode(err)
				}
				c.streamOutput(outbound{end: &launcher.TextEnd{SubscriptionID: id, Code: code}})
				return
			}
			highWater = delta.Index
			if !c.streamOutput(outbound{delta: frame}) {
				return
			}
		}
	}
}
func (c *connection) closeText(r launcher.Request, a launcher.TextClose) {
	c.resources.Lock()
	stream, ok := c.streams[a.SubscriptionID]
	ok = ok && stream.binding == *r.Binding
	c.resources.Unlock()
	if !ok {
		c.respond(r, launcher.InvalidCommand, nil)
		return
	}
	stream.sub.Close()
	c.respond(r, launcher.OK, launcher.EmptyResult{})
}

func wireDigest(d ledger.Digest) launcher.Digest {
	if d == (ledger.Digest{}) {
		return ""
	}
	return launcher.Digest(d.String())
}
func wireObject(v *ledger.ObjectRef) *launcher.ObjectRef {
	if v == nil {
		return nil
	}
	return &launcher.ObjectRef{SHA256: wireDigest(v.SHA256), Bytes: v.Bytes}
}
func wireEligibilityTurn(v ledger.EligibilityTurn) launcher.EligibilityTurn {
	out := launcher.EligibilityTurn{ContextID: v.ContextID, TurnID: v.TurnID, StartCommandID: v.StartCommandID, AdmissionCommandID: v.AdmissionCommandID, InputSHA256: wireDigest(v.InputSHA256)}
	if v.TaskBinding != nil {
		task := launcher.TaskBinding(*v.TaskBinding)
		out.TaskBinding = &task
	}
	return out
}
func wireEligibility(v session.EligibilityView) launcher.EligibilityView {
	out := launcher.EligibilityView{State: v.State, Reason: v.Reason, Version: v.Version, OperationID: v.OperationID, ThroughSequence: int64(v.ThroughSequence)}
	if f := v.FirstAction; f != nil {
		d := f.Declaration
		first := &launcher.EligibilityFirstAction{Declaration: launcher.EligibilityDeclaration{ActionID: d.ActionID, InitialTurn: wireEligibilityTurn(d.InitialTurn), PermittedTurn: wireEligibilityTurn(d.PermittedTurn)}, Disposition: f.Disposition, FirstAdmittedSequence: int64(f.FirstAdmittedSequence), NativeSequence: int64(f.NativeSequence), BoundSequence: int64(f.BoundSequence), NativeEndingSequence: int64(f.NativeEndingSequence)}
		if d.Refusal != nil {
			refusal := launcher.EligibilityRefusal(*d.Refusal)
			first.Declaration.Refusal = &refusal
		}
		if f.FirstAdmittedTurn != nil {
			turn := wireEligibilityTurn(*f.FirstAdmittedTurn)
			first.FirstAdmittedTurn = &turn
		}
		out.FirstAction = first
	}
	return out
}
func wireTurn(v session.TurnView) (launcher.TurnView, error) {
	out := launcher.TurnView{TurnID: v.TurnID, State: v.State, Reason: v.Reason, ModelCalls: v.ModelCalls, ToolDispatches: v.ToolDispatches, BoundSequence: int64(v.BoundSequence), OwnerVersion: v.OwnerVersion, OperationID: v.OperationID, Generation: v.Generation, SavedPhase: v.SavedPhase, ResumeState: v.ResumeState, WaitReason: v.WaitReason, DeadlineUTCNS: v.DeadlineUTCNS, Pending: []launcher.Pending{}}
	for _, p := range v.Pending {
		pending := launcher.Pending{Kind: p.Kind, ID: p.ID, CommandID: p.CommandID, ExpectedVersion: p.ExpectedVersion}
		if p.SourceSequence != 0 {
			n := p.SourceSequence
			pending.SourceSequence = &n
		}
		out.Pending = append(out.Pending, pending)
	}
	if v.Result != nil {
		raw, err := v.Result.Encode()
		if err != nil {
			return out, err
		}
		out.Result = &launcher.RecordPayload{RecordType: ledger.TypeRuntimeTurnResult, RecordVersion: 1, Payload: raw}
	}
	if v.Eligibility != nil {
		eligibility := wireEligibility(*v.Eligibility)
		out.Eligibility = &eligibility
	}
	return out, nil
}
func wireCause(v ledger.ServiceCauseSpec) launcher.ServiceCause {
	return launcher.ServiceCause{Family: v.Family, Code: v.Code, ScopeKind: v.ScopeKind, Provider: v.Provider, CredentialScopeID: v.CredentialScopeID, CredentialVersion: v.CredentialVersion, Model: v.Model, Region: v.Region, AuthoritySHA256: wireDigest(v.AuthoritySHA256), AgentID: v.AgentID, ContextID: v.ContextID, PrivateScope: v.PrivateScope, Revision: v.Revision}
}
func wireSource(v ledger.ServiceSource) launcher.ServiceSource {
	out := launcher.ServiceSource{Kind: v.Kind, ObservationID: v.ObservationID, ObservedThrough: v.ObservedThrough, SourceSequence: v.SourceSequence, CommandID: v.CommandID, SubmissionSHA256: wireDigest(v.SubmissionSHA256), TurnID: v.TurnID, AttemptID: v.AttemptID, Object: wireObject(v.Object), ObservedUTCNS: v.ObservedUTCNS, ClockHeld: v.ClockHeld, Reason: v.Reason, Provenance: v.Provenance, ResetUTCNS: v.ResetUTCNS, WorksetSHA256: wireDigest(v.WorksetSHA256), FailedWorkCount: v.FailedWorkCount, ExecutionRunID: v.ExecutionRunID, ExecutionProof: v.ExecutionProof}
	if v.Origin != nil {
		origin := launcher.Origin(*v.Origin)
		out.Origin = &origin
	}
	if m := v.Money; m != nil {
		out.Money = &launcher.ServiceMoney{Scope: launcher.PaidScope(m.Scope), Period: m.Period, SpendSequence: m.SpendSequence, Mode: m.Mode, OccupiedMicros: m.OccupiedMicros, CeilingMicros: m.CeilingMicros, Coverage: m.Coverage, WorksetSHA256: wireDigest(m.WorksetSHA256), EligibleWorkCount: m.EligibleWorkCount, FailedWorkCount: m.FailedWorkCount}
	}
	if v.Completion != nil {
		p := v.Completion
		out.Completion = &launcher.ServiceCompletion{Provider: p.Provider, Terminal: p.Terminal, NativeResultSequence: p.NativeResultSequence, FinancialKind: p.FinancialKind}
		if p.Permit != nil {
			permit := launcher.ServiceCompletionPermit(*p.Permit)
			out.Completion.Permit = &permit
		}
	}
	return out
}
func wireService(v session.ServiceView) launcher.ServiceView {
	out := launcher.ServiceView{AgentID: v.AgentID, State: v.State, ThroughSequence: int64(v.ThroughSequence), SourceThrough: v.SourceThrough, Recovery: launcher.ServiceRecovery{UncoveredObservations: int64(v.Recovery.UncoveredObservations), RetainedSources: int64(v.Recovery.RetainedSources), LastErrorClass: v.Recovery.LastErrorClass}}
	rows := func(values []session.ServiceCauseView) []launcher.ServiceCauseView {
		result := make([]launcher.ServiceCauseView, 0, len(values))
		for _, p := range values {
			row := launcher.ServiceCauseView{CauseID: p.CauseID, OutageID: p.OutageID, Cause: wireCause(p.Cause), CauseVersion: p.CauseVersion, MemberVersion: p.MemberVersion, Generation: p.Generation, Phase: p.Phase, Condition: p.Condition, DueUTCNS: p.DueUTCNS}
			if p.FirstSource.Kind != "" {
				source := wireSource(p.FirstSource)
				row.FirstSource = &source
			}
			result = append(result, row)
		}
		return result
	}
	out.Active, out.Pending, out.Unsupported = rows(v.Active), rows(v.Pending), rows(v.Unsupported)
	return out
}
func nativeOutageCursor(v *launcher.ServiceOutageCursor) *session.ServiceOutageCursor {
	if v == nil {
		return nil
	}
	return &session.ServiceOutageCursor{OutageID: v.OutageID, AgentID: v.AgentID, ThroughSequence: uint64(v.ThroughSequence), CallerID: v.CallerID, FilterAgentID: v.FilterAgentID, FilterCauseID: v.FilterCauseID, FilterOutageID: v.FilterOutageID}
}
func wireValidation(v session.ValidationView) launcher.ValidationView {
	out := launcher.ValidationView{ValidationID: v.ValidationID, State: v.State, Visibility: v.Visibility, Reason: v.Reason, Gate: v.Gate, NotLaunched: v.NotLaunched}
	if v.Incident != nil {
		out.Incident = &launcher.ValidationIncidentView{IncidentID: v.Incident.IncidentID, Version: v.Incident.Version, FailureGrade: v.Incident.FailureGrade}
	}
	for _, check := range v.Checks {
		row := launcher.ValidationCheckView{CheckID: check.CheckID, EnvironmentID: check.EnvironmentID, Outcome: check.Outcome, Reason: check.Reason, MoreNodes: int64(check.MoreNodes)}
		row.Execution = (*launcher.CheckExecution)(check.Execution)
		for _, node := range check.Nodes {
			row.Nodes = append(row.Nodes, launcher.ValidationNode{Package: node.Package, Name: node.Name, Outcome: node.Outcome})
		}
		out.Checks = append(out.Checks, row)
	}
	return out
}

func wirePromotion(v session.PromotionView) (launcher.PromotionView, error) {
	if v.ThroughSequence > math.MaxInt64 {
		return launcher.PromotionView{}, agents.ErrInvalid
	}
	checks := wireValidation(session.ValidationView{Checks: v.Checks}).Checks
	if checks == nil {
		checks = []launcher.ValidationCheckView{}
	}
	return launcher.PromotionView{RequestID: v.RequestID, State: v.State, Phase: v.Phase, Reason: v.Reason, Visibility: v.Visibility, WorkspaceID: v.WorkspaceID, ValidationID: v.ValidationID, FailedRequestID: v.FailedRequestID, Checks: checks, CheckStopping: v.CheckStopping, ThroughSequence: int64(v.ThroughSequence)}, nil
}

func wireResult(v any) (any, error) {
	switch p := v.(type) {
	case []session.PromotionView:
		if len(p) > launcher.MaxPageRows {
			return nil, launcher.ErrTooLarge
		}
		out := launcher.PromotionStatusResult{Views: []launcher.PromotionView{}}
		for _, view := range p {
			row, err := wirePromotion(view)
			if err != nil {
				return nil, err
			}
			out.Views = append(out.Views, row)
		}
		return out, nil
	case session.PromotionResult:
		outcome := ""
		switch p.Outcome {
		case "cancelled":
			outcome = "accepted"
		case "too_late":
			outcome = "too_late"
		case "already_terminal":
			outcome = "applied"
		default:
			return nil, agents.ErrInvalid
		}
		view, err := wirePromotion(p.View)
		if err != nil {
			return nil, err
		}
		return launcher.PromotionResult{RequestID: p.RequestID, Outcome: outcome, View: view}, nil
	case session.ValidationView:
		return wireValidation(p), nil
	case session.TurnView:
		return wireTurn(p)
	case session.ContextView:
		out := launcher.ContextView{ContextID: p.ContextID, Revision: int64(p.Revision), ThroughSeq: int64(p.ThroughSequence), Turns: []launcher.TurnView{}}
		for _, turn := range p.Turns {
			row, err := wireTurn(turn)
			if err != nil {
				return nil, err
			}
			out.Turns = append(out.Turns, row)
		}
		if p.Eligibility != nil {
			eligibility := wireEligibility(*p.Eligibility)
			out.Eligibility = &eligibility
		}
		if p.Service != nil {
			service := wireService(*p.Service)
			out.Service = &service
		}
		return out, nil
	case session.ServiceView:
		return wireService(p), nil
	case session.ServiceOutagePage:
		out := launcher.ServiceOutagePage{Rows: []launcher.ServiceOutageRow{}, ThroughSequence: int64(p.ThroughSequence)}
		for _, row := range p.Rows {
			out.Rows = append(out.Rows, launcher.ServiceOutageRow{OutageID: row.OutageID, CauseID: row.CauseID, AgentID: row.AgentID, Cause: wireCause(row.Cause), Generation: row.Generation, Active: row.Active, Unsupported: row.Unsupported, BeginNoticeID: row.BeginNoticeID, EndNoticeID: row.EndNoticeID, BeginSequence: int64(row.BeginSequence), EndSequence: int64(row.EndSequence), Members: row.Members, ActiveMembers: row.ActiveMembers})
		}
		if n := p.Next; n != nil {
			out.Next = &launcher.ServiceOutageCursor{OutageID: n.OutageID, AgentID: n.AgentID, ThroughSequence: int64(n.ThroughSequence), CallerID: n.CallerID, FilterAgentID: n.FilterAgentID, FilterCauseID: n.FilterCauseID, FilterOutageID: n.FilterOutageID}
		}
		return out, nil
	default:
		return nil, agents.ErrInvalid
	}
}

func wireWebNotice(v session.WebNotice) launcher.WebNotice {
	return launcher.WebNotice{ToolID: v.ToolID, Outcome: v.Outcome, Cause: launcher.WebCause(v.Cause)}
}

func wireEvent(e session.Event) (any, error) {
	record := func(typ string, raw []byte, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return launcher.RecordPayload{RecordType: typ, RecordVersion: 1, Payload: raw}, nil
	}
	switch v := e.Data.(type) {
	case ledger.TaskBinding:
		return launcher.TaskBinding(v), nil
	case session.TaskListChange:
		raw, err := v.Change.Encode()
		if err != nil {
			return nil, err
		}
		return launcher.TaskListNotice{Change: launcher.RecordPayload{RecordType: ledger.TypeRuntimeTaskListChanged, RecordVersion: 1, Payload: raw}, TaskContextID: v.TaskContextID, RelatedContextID: v.RelatedContextID, RemainingMicros: v.RemainingMicros}, nil
	case session.OnlineNotice:
		return wireOnlineNotice(v), nil
	case session.CommandNotice:
		return launcher.CommandNotice(v), nil
	case session.FolderNotice:
		return wireFolderNotice(v), nil
	case session.WebNotice:
		return wireWebNotice(v), nil
	case session.WebSearched:
		return launcher.WebSearched(v), nil
	case session.ChecksNotice:
		return launcher.ChecksNotice{ToolID: v.ToolID, Outcome: v.Outcome, ResourceState: v.ResourceState, Cause: launcher.ChecksCause(v.Cause), Execution: (*launcher.CheckExecution)(v.Execution)}, nil
	case session.ValidationView:
		if e.Type != ledger.TypeValidationRequestEnded {
			return nil, agents.ErrInvalid
		}
		return wireValidation(v), nil
	case session.ValidationHookRefusal:
		if e.Type != ledger.TypeValidationHookRefused {
			return nil, agents.ErrInvalid
		}
		return launcher.ValidationHookRefusal{HookID: v.HookID, Reason: v.Reason}, nil
	case session.EligibilityView:
		return wireEligibility(v), nil
	case ledger.RuntimeServiceAgentChanged:
		return launcher.ServiceChanged{AgentID: v.AgentID, CauseID: v.CauseID, ExpectedVersion: v.ExpectedVersion, Version: v.Version, Generation: v.Generation, Phase: v.Phase, FirstSource: wireSource(v.FirstSource), DueUTCNS: v.DueUTCNS, OutageID: v.OutageID, Source: wireSource(v.Source)}, nil
	case ledger.RuntimeServiceOutageNotice:
		return launcher.OutageNotice(v), nil
	case ledger.ObjectRef:
		return *wireObject(&v), nil
	case ledger.RuntimeTurnBound:
		raw, err := v.Encode()
		return record(ledger.TypeRuntimeTurnBound, raw, err)
	case ledger.RuntimeToolStarted:
		raw, err := v.Encode()
		return record(ledger.TypeRuntimeToolStarted, raw, err)
	case ledger.RuntimeToolResult:
		raw, err := v.Encode()
		return record(ledger.TypeRuntimeToolResult, raw, err)
	case ledger.RuntimePaidResult:
		raw, err := v.Encode()
		return record(ledger.TypeRuntimePaidResult, raw, err)
	case ledger.RuntimeTurnResult:
		raw, err := v.Encode()
		return record(ledger.TypeRuntimeTurnResult, raw, err)
	default:
		return nil, agents.ErrInvalid
	}
}

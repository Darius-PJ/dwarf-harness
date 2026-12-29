package agents

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

type loopSession struct {
	service       *Service
	ids           submissionIDs
	mu            sync.Mutex
	closed        bool
	subscriptions []*session.TextSubscription
}

func (s *Service) OpenSession(ctx context.Context, binding Binding) (session.Session, error) {
	if s == nil {
		return nil, ErrNotBound
	}
	ids, err := s.initialIDs(ctx, &historyReadSet{}, binding, false)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loop == nil || s.loopClosing {
		return nil, ErrUnavailable
	}
	return &loopSession{service: s, ids: ids}, nil
}
func (v *loopSession) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return
	}
	v.closed = true
	for _, sub := range v.subscriptions {
		sub.Close()
	}
	v.subscriptions = nil
}
func (v *loopSession) usable() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return session.ErrClosed
	}
	return nil
}
func (v *loopSession) bound(ctx context.Context, reads *historyReadSet, contextID uuid.UUID) (submissionIDs, error) {
	if err := v.usable(); err != nil {
		return submissionIDs{}, err
	}
	ids, err := v.service.initialIDs(ctx, reads, Binding{AgentID: v.ids.agent, ContextID: contextID}, false)
	if err == nil && ids.session != v.ids.session {
		err = ErrNotBound
	}
	return ids, err
}

// Keep the floor across both the launcher preflight and native message start.
// A message in another context can still use a free turn slot.
func (r *loopRuntime) ownerMessage(agent uuid.UUID) func() {
	r.mu.Lock()
	r.messages[agent]++
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.messages[agent]--
		if r.messages[agent] == 0 {
			delete(r.messages, agent)
		}
		r.mu.Unlock()
		r.notify()
	}
}

func (r *loopRuntime) messageBusy(agent uuid.UUID, err error) error {
	var busy *BusyError
	if !errors.As(err, &busy) || busy.Reason != "context_active" && (busy.waitKind != "" || !strings.HasSuffix(busy.Reason, "_capacity")) {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if run := r.lists[agent]; run != nil {
		run.hold = true
		return &BusyError{Reason: "continuing_turn_active"}
	}
	return err
}

// A waiting task cannot admit a turn. Only the two owner-answerable waits
// are released, by ordinary owner commands, before binding the message.
// Historical commands go through the existing retry and identity checks.
func (r *loopRuntime) answerTask(ctx context.Context, origin ledger.Origin, command uuid.UUID, input session.MessageSend, expected *session.ExpectedEntity, launcher *ledger.LauncherMeaning) error {
	s := r.service
	ids := submissionIDs{origin.AgentID, origin.SessionID, origin.ContextID}
	task, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (*ledger.RuntimeTaskChanged, error) {
		binding := r.settings[bindingOf(origin)].TaskBinding
		var answer *ledger.RuntimeTaskChanged
		if binding != nil {
			t := s.p.tasks[binding.TaskID].record
			if t.State == "waiting" && (t.WaitReason == "input" || t.WaitReason == "explicit_hold") && t.Assignment != nil && t.Assignment.Assignee == ledger.Binding(bindingOf(origin)) && listBinding(t) == *binding {
				answer = &t
			}
		}
		r.mu.Lock()
		armed := r.lists[origin.AgentID] != nil
		r.mu.Unlock()
		if !armed && answer == nil {
			return nil, nil
		}
		if s.loopClosing || !s.p.registeredOrigin(origin) {
			return nil, ErrNotBound
		}
		if m, err := s.findCommand(ctx, reads, command, 0, s.p.through); err != nil || m.found {
			return nil, err
		}
		if _, found, err := s.loadWork(ctx, reads, input.TurnID, s.p.through); err != nil || found {
			return nil, err
		}
		if s.p.taskLists[origin.AgentID].turns[input.TurnID] {
			return nil, ErrCommandMismatch
		}
		prior, err := s.launcherBinding(ctx, reads, command, s.p.through)
		if err != nil {
			return nil, err
		}
		if prior != nil {
			if launcher != nil || expected == nil {
				return nil, nil
			}
			meaning := ledger.LauncherMeaning{Version: ledger.LauncherMeaningVersion, Origin: origin, TaskBinding: binding, CommandID: command, Operation: "message.send", Expected: ledger.LauncherTarget(*expected), Arguments: ledger.LauncherMessageSend{TurnID: input.TurnID, Text: input.Text, Artifacts: input.Artifacts}}
			digest, err := meaning.Digest()
			if err != nil || prior.bound.RequestID != command || prior.bound.RequestSHA256 != digest {
				return nil, ErrCommandMismatch
			}
		}
		if launcher != nil && launcher.TaskBinding != nil && !sameScopedValue(launcher.TaskBinding, binding) {
			return nil, ErrCommandMismatch
		}
		if expected != nil {
			if err := s.checkLauncherContext(origin, ledger.LauncherTarget(*expected)); err != nil {
				return nil, err
			}
		}
		if _, err := s.loopGrantLocked(ctx, reads, origin, "turn.start", []ledger.Resource{listTurnTarget(origin)}, 0); err != nil {
			return nil, err
		}
		if _, err := s.classifyFirstAction(origin, command, input, binding); err != nil {
			return nil, nil
		}
		if armed {
			state, _, err := s.operationReadiness(ctx, reads, origin, "turn.start", listTurnTarget(origin), true)
			if err != nil {
				return nil, err
			}
			if state == "ready_queued" {
				return nil, &BusyError{Reason: "context_active"}
			}
		}
		return answer, nil
	})
	if loopBusy(err) {
		return r.messageBusy(origin.AgentID, err)
	}
	if err != nil || task == nil {
		return err
	}
	m := listMutation(*task, "resume")
	if _, err := s.TransitionTask(ctx, bindingOf(origin), m); err != nil {
		return err
	}
	m.CommandID, m.Action, m.ExpectedVersion = uuid.NewV7(), "start", m.ExpectedVersion+1
	_, err = s.TransitionTask(ctx, bindingOf(origin), m)
	return err
}

func (v *loopSession) Do(ctx context.Context, command session.Command) (session.CommandResult, error) {
	result := session.CommandResult{CommandID: command.CommandID, Outcome: "refused"}
	if command.Schema != 1 || !validID(command.CommandID) || !validID(command.ContextID) {
		return result, ErrInvalid
	}
	reads := &historyReadSet{}
	ids, err := v.bound(ctx, reads, command.ContextID)
	if err != nil {
		return result, err
	}
	s, r := v.service, v.service.loop
	switch args := command.Arguments.(type) {
	case session.MessageSend:
		if command.Operation != "message.send" || !validID(args.TurnID) || !utf8.ValidString(args.Text) || len(args.Text) > maxObjectBytes || len(args.Artifacts) > s.limits.MaxSelectedObjects {
			return result, ErrInvalid
		}
		defer r.ownerMessage(ids.agent)()
		var g *loopGroup
		err := r.answerTask(ctx, originOf(ids), command.CommandID, args, command.Expected, nil)
		if err == nil {
			g, err = r.start(ctx, reads, ids, command.CommandID, args, command.Expected, nil, 0)
			if loopBusy(err) {
				err = r.messageBusy(ids.agent, err)
			}
		}
		if err != nil {
			var held *EligibilityHeldError
			if errors.As(err, &held) {
				result.Outcome, result.Data = "held", held.EligibilityView
			}
			if result.Data == nil {
				eligibility, viewErr := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (session.EligibilityView, error) {
					return s.filterEligibility(ctx, reads, originOf(ids), eligibilityView(s.p.agents[ids.agent].eligibility, s.p.through))
				})
				if viewErr == nil {
					result.Data = eligibility
				}
			}
			return result, err
		}
		return session.CommandResult{CommandID: command.CommandID, Outcome: "applied", ReceiptSequence: g.first + 2, EffectSequence: uint64(g.receipt.EffectSequence), TurnID: args.TurnID, Data: g.receipt}, nil
	case session.TurnCancel:
		if command.Operation != "turn.cancel" || !validID(args.TurnID) {
			return result, ErrInvalid
		}
		if command.Expected != nil && (command.Expected.Kind != "continuation" || command.Expected.ID != args.TurnID || command.Expected.Revision < 0) {
			return result, ErrInvalid
		}
		return v.cancelTurn(ctx, reads, ids, command.CommandID, args.TurnID, command.Expected)
	case session.TurnStatus:
		if command.Operation != "turn.status" || !validID(args.TurnID) {
			return result, ErrInvalid
		}
		view, err := v.status(ctx, reads, ids, args.TurnID)
		if err != nil {
			return result, err
		}
		return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", TurnID: args.TurnID, Data: view}, nil
	case session.ServiceStatus:
		if command.Operation != "service.status" || args.AgentID != (uuid.UUID{}) && !validID(args.AgentID) {
			return result, ErrInvalid
		}
		agent := args.AgentID
		if agent == (uuid.UUID{}) {
			agent = ids.agent
		}
		view, err := s.ServiceStatus(ctx, agent)
		return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", Data: view}, err
	case session.ServiceOutages:
		if command.Operation != "service.outages" || args.OutageID != (uuid.UUID{}) && !validID(args.OutageID) {
			return result, ErrInvalid
		}
		if args.After != nil && args.ThroughSequence != 0 && args.After.ThroughSequence != args.ThroughSequence {
			return result, ErrServicePageStale
		}
		q := ServiceOutageQuery{CallerID: ids.session, OutageID: args.OutageID, Limit: args.Limit, Next: args.After}
		// A supplied first-page head is also a current-head assertion.
		if q.Next == nil && args.ThroughSequence != 0 {
			q.Next = &ServiceOutageCursor{ThroughSequence: args.ThroughSequence, CallerID: ids.session, FilterOutageID: args.OutageID}
		}
		page, err := s.ServiceOutages(ctx, q)
		return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", Data: page}, err
	case session.ContextStatus:
		if command.Operation != "context.status" {
			return result, ErrInvalid
		}
		s.mu.Lock()
		var view session.ContextView
		err := s.prepareHistoryLocked(ctx, reads, &ids, true, func(reads *historyReadSet) error {
			var err error
			view, err = v.contextStatusLocked(ctx, reads, ids)
			return err
		})
		s.mu.Unlock()
		if err != nil {
			return result, err
		}
		return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", Data: view}, nil
	case session.ValidationRequest:
		if command.Operation != "validation.request" || command.Expected != nil {
			return result, ErrInvalid
		}
		view, err := s.requestValidation(ctx, ids, command.CommandID, args, ledger.ValidationTrigger{Kind: "explicit"}, uuid.UUID{})
		return session.CommandResult{CommandID: command.CommandID, Outcome: "accepted", Data: view}, err
	case session.ValidationStatus:
		if command.Operation != "validation.status" || command.Expected != nil {
			return result, ErrInvalid
		}
		view, err := s.validationStatus(ctx, ids, args.ValidationID)
		return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", Data: view}, err
	case session.ValidationCancel:
		if command.Operation != "validation.cancel" || command.Expected != nil {
			return result, ErrInvalid
		}
		view, err := s.cancelValidation(ctx, ids, command.CommandID, args.ValidationID)
		return session.CommandResult{CommandID: command.CommandID, Outcome: "accepted", Data: view}, err
	case session.ValidationReproduce:
		if command.Operation != "validation.reproduce" || command.Expected != nil {
			return result, ErrInvalid
		}
		view, err := s.reproduceValidation(ctx, ids, command.CommandID, args)
		return session.CommandResult{CommandID: command.CommandID, Outcome: "accepted", Data: view}, err
	case session.PromotionPrepare:
		if command.Operation != "promotion.prepare" || command.Expected != nil ||
			args.Attempt != nil && (!validID(args.Attempt.RequestID) || !validID(args.Attempt.ConnectionID)) {
			return result, ErrInvalid
		}
		preparation, err := s.preparePromotion(ctx, ids, args.Attempt)
		if err != nil {
			return result, err
		}
		return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", Data: preparation}, nil
	case session.PromotionRequest:
		if command.Operation != "promotion.request" || !validID(args.WorkspaceID) || args.RequireIdle && command.Expected == nil {
			return result, ErrInvalid
		}
		promotion, err := s.requestPromotion(ctx, ids, command, args)
		if err != nil {
			return result, err
		}
		return session.CommandResult{CommandID: command.CommandID, Outcome: promotion.Outcome, ReceiptSequence: promotion.ReceiptSequence, EffectSequence: promotion.EffectSequence, Data: promotion}, nil
	case session.PromotionStatus:
		if command.Operation != "promotion.status" || command.Expected != nil || args.RequestID != (uuid.UUID{}) && !validID(args.RequestID) {
			return result, ErrInvalid
		}
		views, err := s.promotionStatus(ctx, ids, args.RequestID)
		if err != nil {
			return result, err
		}
		return session.CommandResult{CommandID: command.CommandID, Outcome: "ok", Data: views}, nil
	case session.PromotionCancel:
		if command.Operation != "promotion.cancel" || command.Expected != nil || !validID(args.RequestID) {
			return result, ErrInvalid
		}
		promotion, err := s.cancelPromotion(ctx, ids, args.RequestID)
		if err != nil {
			return result, err
		}
		return session.CommandResult{CommandID: command.CommandID, Outcome: promotion.Outcome, Data: promotion}, nil
	default:
		return result, ErrInvalid
	}
}
func (v *loopSession) status(ctx context.Context, reads *historyReadSet, ids submissionIDs, id uuid.UUID) (session.TurnView, error) {
	s := v.service
	s.mu.Lock()
	defer s.mu.Unlock()
	var view session.TurnView
	err := s.prepareHistoryLocked(ctx, reads, &ids, true, func(reads *historyReadSet) error {
		var err error
		view, err = v.statusLocked(ctx, reads, ids, id)
		return err
	})
	return view, err
}

// statusLocked runs inside the caller's prepared history phase.
func (v *loopSession) statusLocked(ctx context.Context, reads *historyReadSet, ids submissionIDs, id uuid.UUID) (session.TurnView, error) {
	r, s := v.service.loop, v.service
	var view session.TurnView
	err := func() error {
		view = session.TurnView{}
		target := ledger.Resource{Kind: "context", Binding: ledger.Binding(bindingOf(originOf(ids))), Scope: "context", Slots: []string{}}
		if _, err := s.loopGrantLocked(ctx, reads, originOf(ids), "turn.inspect", []ledger.Resource{target}, 0); err != nil {
			return err
		}
		eligibility, err := s.filterEligibility(ctx, reads, originOf(ids), eligibilityView(s.p.agents[ids.agent].eligibility, s.p.through))
		if err != nil {
			return err
		}
		held := errors.Is(s.guardEligibility(originOf(ids), eligibilityWork{turn: id}, s.p.through), session.ErrEligibilityHeld)
		liveView := false
		defer func() {
			view.Eligibility = &eligibility
			if liveView && held && view.Result == nil && view.SavedPhase != "stopping" && view.SavedPhase != "finishing" {
				view.State = "eligibility_held"
			}
		}()
		r.mu.Lock()
		live := r.turns[id]
		if live != nil && live.state == "admitted" {
			// Still binding: no owner or binding yet; report from the journal.
			live = nil
		}
		if live != nil && live.origin == originOf(ids) {
			view = r.turnView(live)
			liveView = true
		}
		r.mu.Unlock()
		if live != nil {
			if view.TurnID == (uuid.UUID{}) {
				return ErrDenied
			}
			owner, err := s.loadContinuation(ctx, reads, id, s.p.through)
			if err != nil {
				return err
			}
			if owner.Origin != originOf(ids) {
				return ErrDenied
			}
			copyContinuationView(&view, owner)
			view.Pending = s.p.remainingContinuationPending(owner.Snapshot.Pending)
			// A stop or resume can already be durable while the worker still
			// carries the preceding park's RAM label. That is runnable work,
			// not a park under the new owner snapshot.
			if view.State == "waiting_resource" && owner.Snapshot.State != "waiting_resource" {
				view.State = "ready"
			}
			if owner.Snapshot.State != "terminal" {
				return nil
			}
			view = session.TurnView{}
			liveView = false
		}
		err = nil
		var bound uint64
		var result *ledger.RuntimeTurnResult
		bound, result, err = s.foldTurnResult(ctx, reads, directoryKey{kind: directoryTurnStatus, id: id}, directoryReadSelection{Purpose: "loop_status", Origin: originOf(ids)}, func(record ledger.Record) bool {
			return record.AgentID == ids.agent && record.ExecutionSessionID == ids.session && record.ContextID == ids.context && record.TurnID == id
		})
		view = session.TurnView{BoundSequence: bound}
		if result != nil {
			view.State, view.Reason, view.ModelCalls, view.ToolDispatches, view.Result = result.Outcome, result.Reason, result.ModelCalls, result.ToolDispatches, result
		}
		if err != nil {
			return err
		}
		owner, err := s.loadContinuation(ctx, reads, id, s.p.through)
		if err != nil {
			return err
		}
		if owner.Snapshot.Version != 0 {
			if owner.Origin != originOf(ids) {
				return ErrDenied
			}
			copyContinuationView(&view, owner)
			view.Pending = s.p.remainingContinuationPending(owner.Snapshot.Pending)
		}
		return nil
	}()
	view.TurnID = id
	if view.State == "" {
		view.State = "recovery_pending"
	}
	if err == nil && view.BoundSequence == 0 {
		err = ErrUnavailable
	}
	return view, err
}

func (v *loopSession) contextStatusLocked(ctx context.Context, reads *historyReadSet, ids submissionIDs) (session.ContextView, error) {
	s := v.service
	st := s.p.scopes[keyFor(ids, "context")]
	view := session.ContextView{ContextID: ids.context, Revision: st.revision, ThroughSequence: s.p.through, Turns: []session.TurnView{}}
	service := s.serviceViewLocked(ids.agent)
	view.Service = &service
	for _, turn := range s.p.pendingLoopViews() {
		if turn.Origin == originOf(ids) && turn.ToolID == (uuid.UUID{}) {
			status, err := v.statusLocked(ctx, reads, ids, turn.TurnID)
			if err != nil {
				return view, err
			}
			view.Turns = append(view.Turns, status)
		}
	}
	eligibility, err := s.filterEligibility(ctx, reads, originOf(ids), eligibilityView(s.p.agents[ids.agent].eligibility, s.p.through))
	if err != nil {
		return view, err
	}
	view.Eligibility = &eligibility
	return view, nil
}

func (v *loopSession) cancelTurn(ctx context.Context, reads *historyReadSet, ids submissionIDs, command, id uuid.UUID, expected *session.ExpectedEntity) (session.CommandResult, error) {
	result := session.CommandResult{CommandID: command, Outcome: "refused", TurnID: id}
	s := v.service
	// Historical retries resolve globally before selecting a live cancellation.
	s.mu.Lock()
	var match commandMatch
	err := s.prepareHistoryLocked(ctx, reads, &ids, true, func(reads *historyReadSet) error {
		var err error
		match, err = s.findCommand(ctx, reads, command, 0, s.p.through)
		return err
	})
	s.mu.Unlock()
	if err != nil {
		return result, err
	}
	if match.found {
		if g := match.continuation; g != nil {
			if g.receipt.Submission.Operation != "owner.stop" || g.receipt.Submission.Actor != "owner" || g.receipt.Submission.Origin != originOf(ids) || g.change.TurnID != id || g.change.StopReason != "cancelled" {
				return result, ErrCommandMismatch
			}
			if expected != nil && g.receipt.Submission.ExpectedVersion != expected.Revision {
				return result, ErrCommandMismatch
			}
			receipt := g.result()
			return session.CommandResult{CommandID: command, Outcome: "accepted", TurnID: id, ReceiptSequence: receipt.Sequence, EffectSequence: receipt.EffectSequence, Data: receipt}, nil
		}
		if match.scoped == nil || match.scoped.receipt.Submission.Operation != "turn.cancel" || match.scoped.receipt.Submission.Origin != originOf(ids) || match.scoped.ending == nil || match.scoped.ending.WorkID != id {
			return result, ErrCommandMismatch
		}
		receipt := scopedReceipt(match.scoped)
		return session.CommandResult{CommandID: command, Outcome: "applied", TurnID: id, ReceiptSequence: receipt.Sequence, EffectSequence: match.scoped.first + uint64(match.scoped.effectIndex), Data: receipt}, nil
	}
	var versions []int64
	if expected != nil {
		versions = []int64{expected.Revision}
	}
	receipt, outcome, err := s.stopContinuation(ctx, originOf(ids), id, command, "cancelled", "owner", versions...)
	if err != nil {
		return result, err
	}
	return session.CommandResult{CommandID: command, Outcome: outcome, TurnID: id, ReceiptSequence: receipt.Sequence, EffectSequence: receipt.EffectSequence, Data: receipt}, nil
}

// Only the asked origin belongs on a successful read's line. The request
// object contains the path and query too; never forward those to the window.
func (s *Service) webStartSite(ctx context.Context, event session.Event) string {
	start := event.Data.(ledger.RuntimeToolStarted)
	if start.Operation != "web.read" {
		return ""
	}
	origin := ledger.Origin{AgentID: event.AgentID, SessionID: event.ExecutionSessionID, ContextID: event.ContextID}
	raw, err := s.readLoopObject(ctx, origin, start.RequestObject)
	if err != nil {
		return ""
	}
	return requestSite(raw, start.Operation)
}

func requestSite(raw []byte, operation string) string {
	var request struct {
		Operation string `json:"operation"`
		Arguments struct {
			URL string `json:"url"`
		} `json:"arguments"`
	}
	if json.Unmarshal(raw, &request) != nil || request.Operation != operation {
		return ""
	}
	address, ok := webread.Parse(request.Arguments.URL)
	if !ok {
		return ""
	}
	return webread.SiteText(address.Site())
}

// Project only durable evidence. If an object is unavailable keep the generic
// line; neither today's grants nor the contents of a site or folder tell us
// what happened during the call.
func (s *Service) toolNotice(ctx context.Context, event *session.Event, through uint64) error {
	result := event.Data.(ledger.RuntimeToolResult)
	record, found, err := s.sourceRecord(ctx, nil, result.StartedSequence, through)
	if err != nil || !found || record.Type != ledger.TypeRuntimeToolStarted {
		return nil
	}
	start, err := ledger.DecodeRuntimeToolStarted(record.Payload)
	if err != nil || start.ToolID != result.ToolID {
		return nil
	}
	origin := ledger.Origin{AgentID: event.AgentID, SessionID: event.ExecutionSessionID, ContextID: event.ContextID}
	if onlineCall(start.Operation) {
		notice, err := s.onlineNotice(ctx, origin, start, result, through)
		if err != nil {
			return err
		}
		event.Type, event.Data = "service.finished", notice
	} else if start.Operation == "command.run" {
		notice, err := s.commandFinished(ctx, origin, start, result, through)
		if errors.Is(err, ledger.ErrUnsupportedCommand) {
			return err
		}
		if err == nil && notice != nil {
			event.Type, event.Data = "command.finished", *notice
		}
	} else if strings.HasPrefix(start.Operation, "folder.") {
		if notice := s.folderNotice(ctx, origin, start, result, through); notice != nil {
			event.Type, event.Data = "folder.finished", *notice
		}
	} else if start.Operation == "web.search" {
		s.searchNotice(ctx, event, origin, result, through)
	} else if result.Outcome != "ok" && (start.Operation == "web.read" || start.Operation == "unrecognized") {
		if notice := s.webNotice(ctx, origin, start, result); notice != nil {
			event.Type, event.Data = "web.refused", *notice
		}
	}
	return nil
}

func (s *Service) commandNotice(ctx context.Context, request *commandGroup, through uint64) session.CommandNotice {
	a := request.request()
	n := session.CommandNotice{ToolID: a.ToolID, Sequence: request.sequence, LimitMS: a.Limits.WallMS, Containment: a.Containment, Project: a.Kind == "workspace"}
	s.mu.Lock()
	n.Agent = s.p.agents[request.sub.Origin.AgentID].directory
	ws := s.folderHost.workspace
	if !n.Project {
		n.Workspace = folderBase(s.p.folders[a.WorkspaceID].Path)
	}
	s.mu.Unlock()
	if n.Project && ws != nil {
		projects, _ := ws.ListWorkspaces()
		for _, w := range projects {
			if w.ID == a.WorkspaceID {
				dir := filepath.FromSlash(w.CommonDir)
				if filepath.Base(dir) == ".git" {
					dir = filepath.Dir(dir)
				}
				n.Workspace = filepath.Base(dir)
				break
			}
		}
	}
	record, ok, err := s.sourceRecord(ctx, nil, a.StartedSequence, through)
	if err != nil || !ok {
		return n
	}
	start, err := ledger.DecodeRuntimeToolStarted(record.Payload)
	if err != nil {
		return n
	}
	raw, err := s.readLoopObject(ctx, request.sub.Origin, start.RequestObject)
	if err == nil {
		n.Command = commandSummary(raw)
	}
	return n
}

func commandSummary(raw []byte) string {
	var invocation modelToolInvocation
	var args commandArgs
	if decodeLoopJSON(raw, &invocation) != nil || decodeLoopJSON(invocation.Arguments, &args) != nil {
		return ""
	}
	command := args.Command
	if args.Program != "" {
		command = strings.Join(append([]string{args.Program}, args.Args...), " ")
	}
	if text := []rune(command); len(text) > 80 {
		return string(text[:79]) + "…"
	}
	return command
}

type commandEnvelope struct {
	Schema int                  `json:"schema"`
	ToolID uuid.UUID            `json:"tool_id"`
	Status string               `json:"status"`
	Data   *commandResult       `json:"data"`
	Error  *modelToolCorrection `json:"error"`
}

func (s *Service) commandEnvelope(ctx context.Context, origin ledger.Origin, result ledger.RuntimeToolResult) (commandEnvelope, error) {
	raw, err := s.readLoopObject(ctx, origin, result.ResultObject)
	if err != nil {
		return commandEnvelope{}, err
	}
	return decodeCommandEnvelope(raw, result)
}

func decodeCommandEnvelope(raw []byte, result ledger.RuntimeToolResult) (commandEnvelope, error) {
	var v commandEnvelope
	if decodeLoopJSON(raw, &v) != nil || v.Schema != 1 || v.ToolID != result.ToolID {
		return commandEnvelope{}, ErrIntegrity
	}
	if result.Outcome == "ok" {
		if v.Status != "ok" || v.Error != nil || v.Data == nil || v.Data.Trust != "untrusted_command" {
			return commandEnvelope{}, ErrIntegrity
		}
	} else if v.Status != "error" || v.Error == nil || v.Error.Code != result.Outcome || v.Data != nil {
		return commandEnvelope{}, ErrIntegrity
	}
	return v, nil
}

func (s *Service) commandFinished(ctx context.Context, origin ledger.Origin, start ledger.RuntimeToolStarted, result ledger.RuntimeToolResult, through uint64) (*session.CommandNotice, error) {
	output, _ := s.commandEnvelope(ctx, origin, result)
	if result.EffectReceiptSequence == 0 {
		if result.Outcome == "denied" {
			return nil, nil
		}
		s.mu.Lock()
		agent := s.p.agents[origin.AgentID].directory
		s.mu.Unlock()
		n := session.CommandNotice{ToolID: start.ToolID, Agent: agent, Outcome: "not_started"}
		if output.Error != nil && output.Error.Command != nil {
			n.Reason = output.Error.Command.Cause
		}
		if n.Reason == "command_storage_exposed" || n.Reason == "command_storage_location" {
			n.Directory = s.colony
		}
		return &n, nil
	}
	record, ok, err := s.sourceRecord(ctx, nil, result.EffectReceiptSequence, through)
	if err != nil || !ok {
		return nil, err
	}
	effect, err := ledger.DecodeRuntimeCommandEnded(record.Payload)
	if err != nil {
		return nil, commandDecodeError(err, record.Seq)
	}
	end := effect.Submission.Arguments.(ledger.CommandEndArguments)
	request, err := s.commandAt(ctx, nil, end.RequestSequence, through)
	if err != nil || request == nil || request.request().ToolID != start.ToolID {
		return nil, err
	}
	n := s.commandNotice(ctx, request, through)
	n.Outcome, n.Reason, n.ExitCode, n.Closure, n.Cleanup = end.Outcome, end.Reason, end.ExitCode, end.Closure, end.Cleanup
	n.HasResults = end.Results != nil
	n.Withheld = result.Outcome == "denied" || result.Outcome == "unavailable" && (end.Outcome == "exited" || end.Outcome == "stopped")
	if end.Cleanup != "removed" {
		n.Directory = s.commandRoot(request)
	}
	if end.Reason == "command_storage_exposed" || end.Reason == "command_storage_location" {
		n.Directory = s.colony
	}
	err = s.commandCounts(ctx, origin, end.Results, record.Seq, output.Data, &n)
	return &n, err
}

// The results object covers manifest entries even when the display list
// was cut. The published total also counts refused, unmanifestable names.
func (s *Service) commandCounts(ctx context.Context, origin ledger.Origin, ref *ledger.ObjectRef, seq uint64, data *commandResult, n *session.CommandNotice) error {
	if ref != nil {
		raw, err := s.readLoopObject(ctx, origin, *ref)
		if err != nil {
			return err
		}
		if err := countCommandResults(raw, n); err != nil {
			return commandDecodeError(err, seq)
		}
	}
	if data != nil {
		n.NotReturned = max(n.NotReturned, data.FilesTotal-n.Applied-n.Unknown)
	}
	return nil
}

func countCommandResults(raw []byte, n *session.CommandNotice) error {
	res, err := ledger.DecodeCommandResults(raw)
	if err != nil {
		return err
	}
	for _, e := range res.Entries {
		switch e.State {
		case "applied":
			n.Applied++
		case "unknown":
			n.Unknown++
		default:
			n.NotReturned++
		}
		if e.Cause == "right_taken" || e.Cause == "not_reached" {
			n.ReturnStopped = true
		}
	}
	return nil
}
func (s *Service) commandToolResult(ctx context.Context, request *commandGroup, through uint64) (ledger.RuntimeToolResult, error) {
	var result ledger.RuntimeToolResult
	key := directoryKey{kind: directoryToolResult, id: request.request().ToolID}
	if rows, hit, err := s.history.occurrences(key, request.sequence, through); hit && err == nil && len(rows) == 1 && ctx.Err() == nil {
		if f, row, ok := s.history.fileFact(rows[0].sequence, through); ok && f.key == key && row.link == request.sub.TurnID {
			if v, err := ledger.DecodeRuntimeToolResult(f.payload); err == nil && v.ToolID == key.id {
				return v, nil
			}
		}
	}
	err := s.scanDirectory(ctx, key, request.sequence, through, func(c ledger.Commit) error {
		for _, record := range c.Records {
			if record.Type != ledger.TypeRuntimeToolResult || record.TurnID != request.sub.TurnID {
				continue
			}
			v, err := ledger.DecodeRuntimeToolResult(record.Payload)
			if err != nil {
				return err
			}
			if v.ToolID == request.request().ToolID {
				result = v
			}
		}
		return nil
	})
	return result, err
}

// CommandOutput returns exactly the untrusted streams in the published tool
// result, never a second copy of a withheld or unabridged stream.
func (s *Service) CommandOutput(ctx context.Context, sequence uint64) (stdout, stderr string, err error) {
	if err := s.enter(ctx); err != nil {
		return "", "", err
	}
	defer s.active.Done()
	through, err := queryHistory(ctx, s, nil, func(*historyReadSet) (uint64, error) { return s.p.through, nil })
	if err != nil {
		return "", "", err
	}
	request, err := s.commandAt(ctx, nil, int64(sequence), through)
	if err != nil {
		return "", "", err
	}
	if request == nil {
		return "", "", ErrNotBound
	}
	result, err := s.commandToolResult(ctx, request, through)
	if err != nil {
		return "", "", err
	}
	if result.Outcome != "ok" {
		return "", "", ErrUnavailable
	}
	output, err := s.commandEnvelope(ctx, request.sub.Origin, result)
	if err != nil {
		return "", "", err
	}
	return output.Data.Stdout, output.Data.Stderr, nil
}

// Never put the query, provider output or the text of a refusal on the
// event channel. A stopped search may have only a fixed result object.
func (s *Service) searchNotice(ctx context.Context, event *session.Event, origin ledger.Origin, result ledger.RuntimeToolResult, through uint64) {
	raw, err := s.readLoopObject(ctx, origin, result.ResultObject)
	if err != nil {
		return
	}
	var cause session.WebCause
	if result.Outcome != "ok" && result.EffectReceiptSequence > 0 {
		record, found, err := s.sourceRecord(ctx, nil, result.EffectReceiptSequence-1, through)
		if err != nil || !found || record.Type != ledger.TypeRuntimePaidResult {
			return
		}
		ending, err := ledger.DecodeRuntimePaidResult(record.Payload)
		if err != nil {
			return
		}
		cause.Sent = ending.Kind != "released_unsent"
		if ending.Kind == "unknown" {
			a, err := queryHistory(ctx, s, nil, func(reads *historyReadSet) (paidAttempt, error) {
				a, _, err := s.loadPaid(ctx, reads, ending.AttemptID, s.p.through, ledger.Digest{})
				return a, err
			})
			if err != nil || !searchProfile(a.profile) {
				return
			}
			cause.NeededMicros = &a.admission.Quote.MaximumMicros
		}
	}
	projectSearchNotice(raw, event, result, cause)
}

func projectSearchNotice(raw []byte, event *session.Event, result ledger.RuntimeToolResult, cause session.WebCause) {
	var output struct {
		Schema int                  `json:"schema"`
		ToolID uuid.UUID            `json:"tool_id"`
		Status string               `json:"status"`
		Data   *searchData          `json:"data,omitempty"`
		Error  *modelToolCorrection `json:"error,omitempty"`
	}
	if decodeLoopJSON(raw, &output) != nil || output.Schema != 1 || output.ToolID != result.ToolID {
		return
	}
	if result.Outcome == "ok" {
		d := output.Data
		if output.Status != "ok" || output.Error != nil || d == nil || d.Trust != "untrusted_web" || d.Results == nil || d.Withheld < 0 || d.Withheld+len(d.Results) > 5 || len(d.Sites) > 3 || len(d.Sites) > d.Withheld {
			return
		}
		for _, site := range d.Sites {
			if parsed, ok := webread.ParseSite(site); !ok || webread.SiteText(parsed) != site {
				return
			}
		}
		event.Type, event.Data = "web.searched", session.WebSearched{ToolID: result.ToolID, Results: len(d.Results), Withheld: d.Withheld, WithheldSites: d.Sites}
		return
	}
	if output.Status != "error" || output.Data != nil || output.Error == nil || output.Error.Code != result.Outcome {
		return
	}
	if failure := output.Error.Web; failure != nil {
		switch failure.Cause {
		case "search_money":
			if !slices.Contains([]string{"budget_exposure", "spend_ceiling_missing", "spend_disabled", "paid_violation", "limit_used"}, failure.Refusal) || failure.NeededMicros == nil || *failure.NeededMicros < 0 {
				return
			}
			cause.Refusal, cause.NeededMicros = failure.Refusal, failure.NeededMicros
		case "search_no_sites", "search_site_limit", "search_route_unavailable", "search_answer_invalid", "search_unresolved":
		default:
			return
		}
		cause.Code = failure.Cause
	} else {
		switch result.Outcome {
		case "denied":
			cause.Code = "search_right_taken"
		case "unavailable":
			cause.Code = "search_stopped"
		case "unknown_effect":
			cause.Code = "search_unresolved"
		default:
			return
		}
	}
	event.Type, event.Data = "web.refused", session.WebNotice{ToolID: result.ToolID, Outcome: result.Outcome, Cause: cause}
}

func (s *Service) webNotice(ctx context.Context, origin ledger.Origin, start ledger.RuntimeToolStarted, result ledger.RuntimeToolResult) *session.WebNotice {
	raw, err := s.readLoopObject(ctx, origin, result.ResultObject)
	if err != nil {
		return nil
	}
	return projectWebNotice(raw, start, result)
}

func projectWebNotice(raw []byte, start ledger.RuntimeToolStarted, result ledger.RuntimeToolResult) *session.WebNotice {
	var output loopToolEnvelope
	if decodeLoopJSON(raw, &output) != nil || output.Schema != 1 || output.ToolID != start.ToolID ||
		output.Status != "error" || output.Data != nil || output.Error == nil || output.Error.Code != result.Outcome {
		return nil
	}
	notice := &session.WebNotice{ToolID: start.ToolID, Outcome: result.Outcome}
	failure := output.Error.Web
	if failure == nil {
		if start.Operation != "web.read" || output.Error.Field != "" || output.Error.Allowed != "" || output.Error.Folder != nil {
			return nil
		}
		switch result.Outcome {
		case "denied":
			notice.Cause.Code = "web_right_taken"
		case "unavailable":
			notice.Cause.Code = "web_stopped"
		default:
			return nil
		}
		return notice
	}
	site, ok := webread.ParseSite(failure.Site)
	if !ok || webread.SiteText(site) != failure.Site || webOutcome(failure.Cause) != result.Outcome ||
		(start.Operation == "unrecognized") != (failure.Cause == webread.SiteUnlisted) ||
		(failure.Cause == webread.HTTPStatus) != (failure.HTTPStatus != nil) ||
		failure.HTTPStatus != nil && (*failure.HTTPStatus < 0 || *failure.HTTPStatus > 999) {
		return nil
	}
	notice.Cause = session.WebCause{Code: failure.Cause, Site: failure.Site, HTTPStatus: failure.HTTPStatus}
	return notice
}

func (s *Service) folderNotice(ctx context.Context, origin ledger.Origin, start ledger.RuntimeToolStarted, result ledger.RuntimeToolResult, through uint64) *session.FolderNotice {
	raw, err := s.readLoopObject(ctx, origin, start.RequestObject)
	var request modelToolInvocation
	var args folderFileArgs
	if err != nil || decodeLoopJSON(raw, &request) != nil || request.Operation != start.Operation || decodeLoopJSON(request.Arguments, &args) != nil {
		return nil
	}
	raw, err = s.readLoopObject(ctx, origin, result.ResultObject)
	var output struct {
		ToolID uuid.UUID            `json:"tool_id"`
		Error  *modelToolCorrection `json:"error"`
	}
	if err != nil || json.Unmarshal(raw, &output) != nil || output.ToolID != start.ToolID {
		return nil
	}
	s.mu.Lock()
	folder, ok := s.p.folders[args.WorkspaceID]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	notice := &session.FolderNotice{
		ToolID: start.ToolID, Operation: start.Operation, Outcome: result.Outcome,
		FolderID: folder.FolderID, Folder: request.Folder, FolderPath: folder.Path, Path: args.Path,
		NewPath: args.NewPath, Created: start.Operation == "folder.write" && args.ExpectedSHA256 == "absent",
	}
	if output.Error != nil && output.Error.Folder != nil {
		notice.Cause = output.Error.Folder.Cause
	}
	if result.EffectReceiptSequence != 0 {
		r, found, err := s.sourceRecord(ctx, nil, result.EffectReceiptSequence, through)
		if err != nil || !found || r.Type != ledger.TypeRuntimeFolderChangeResult {
			return nil
		}
		v, err := ledger.DecodeRuntimeFolderChangeResult(r.Payload)
		if err != nil {
			return nil
		}
		end := v.Submission.Arguments.(ledger.FolderResultArguments)
		notice.Change, notice.Native = uint64(end.IntentSequence), end.Outcome
		if notice.Cause == "" {
			notice.Cause = end.Reason
		}
	}
	return notice
}

var errLoopPageFull = errors.New("loop event page complete")

func (v *loopSession) Since(ctx context.Context, cursor uint64, limit int) (session.EventPage, error) {
	if err := v.usable(); err != nil {
		return session.EventPage{}, err
	}
	if limit == 0 {
		limit = 128
	}
	if limit < 1 || limit > 128 {
		return session.EventPage{}, ErrInvalid
	}
	s, r := v.service, v.service.loop
	r.mu.Lock()
	wake := r.changed
	r.mu.Unlock()
	if err := s.enter(ctx); err != nil {
		return session.EventPage{}, err
	}
	defer s.active.Done()
	s.mu.Lock()
	if err := s.refreshLocked(ctx, &historyReadSet{}, s.store.Durable()); err != nil {
		s.mu.Unlock()
		return session.EventPage{}, err
	}
	through, firstFolder, firstWeb := s.p.through, s.p.firstFolderUpgrade, s.p.firstWebUpgrade
	firstCommand, firstSearch := s.p.firstCommandUpgrade, s.p.firstSearchUpgrade
	firstOnline := s.p.online.firstGive
	ids, err := s.bindingLocked(Binding{v.ids.agent, v.ids.context}, false)
	s.mu.Unlock()
	if err != nil || ids.session != v.ids.session {
		return session.EventPage{}, ErrNotBound
	}
	if cursor > through {
		return session.EventPage{}, session.ErrCursorGap
	}
	page := session.EventPage{Events: []session.Event{}, ThroughSequence: cursor, Wake: wake}
	if cursor == through {
		return page, nil
	}
	hint := s.history.checkpoint(cursor)
	size := 0
	checkpoint, err := s.readRange(ctx, cursor, through, hint, func(c ledger.Commit) error {
		next, err := serviceSessionEvents(c, v.ids.agent)
		if err != nil {
			return err
		}
		for _, record := range c.Records {
			if record.AgentID != v.ids.agent || record.ExecutionSessionID != v.ids.session {
				continue
			}
			if notice, err := s.midTurnSessionEvent(ctx, record); err != nil {
				return err
			} else if notice != nil {
				next = append(next, *notice)
			}
			if isValidationType(record.Type) {
				events, err := s.validationSessionEvents(ids, record)
				if err != nil {
					return err
				}
				next = append(next, events...)
				continue
			}
			if record.Type == ledger.TypeRuntimeEligibilityChanged {
				g, err := decodeEligibilityGroup(draftsOf(c), c.First)
				if err != nil {
					return err
				}
				view := session.EligibilityView{State: g.change.State, Reason: g.change.Reason, Version: g.change.Version, OperationID: g.change.OperationID, ThroughSequence: record.Seq}
				if first := g.change.FirstAction; first != nil {
					view.FirstAction = &session.EligibilityFirstAction{Declaration: *first}
				}
				next = append(next, session.Event{Sequence: record.Seq, Type: "eligibility.changed", AgentID: record.AgentID, ExecutionSessionID: record.ExecutionSessionID, ContextID: record.ContextID, OperationID: record.OperationID, Data: view})
				continue
			}
			if record.Type == ledger.TypeRuntimeCommandRequested {
				request, err := decodeCommandFamily(draftsOf(c), c.First)
				if err != nil {
					return err
				}
				notice := s.commandNotice(ctx, request, through)
				next = append(next, session.Event{Sequence: record.Seq, Type: "command.started", AgentID: record.AgentID, ExecutionSessionID: record.ExecutionSessionID, ContextID: record.ContextID, TurnID: record.TurnID, OperationID: record.OperationID, Data: notice})
				continue
			}
			events, err := loopEvents(record)
			if err != nil {
				return err
			}
			if record.Type == ledger.TypeRuntimeToolStarted && len(events) != 0 && firstWeb != 0 && record.Seq > firstWeb {
				events[0].WebSite = s.webStartSite(ctx, events[0])
			}
			if record.Type == ledger.TypeRuntimeToolResult && (firstFolder != 0 && record.Seq > firstFolder || firstCommand != 0 && record.Seq > firstCommand ||
				firstOnline != 0 && record.Seq > firstOnline || firstSearch != 0 && record.Seq > firstSearch || firstWeb != 0 && record.Seq > firstWeb && events[0].Data.(ledger.RuntimeToolResult).Outcome != "ok") {
				if err := s.toolNotice(ctx, &events[0], through); err != nil {
					return err
				}
			}
			next = append(next, events...)
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if len(page.Events)+len(next) > limit || size+len(raw) > 1<<20 {
			if len(page.Events) == 0 {
				return ErrTooLarge
			}
			return errLoopPageFull
		}
		page.Events = append(page.Events, next...)
		size += len(raw)
		page.ThroughSequence = c.Last
		return nil
	})
	if joined, ok := err.(interface{ Unwrap() []error }); ok && errors.Is(err, errLoopPageFull) {
		// Remove only our early-stop sentinel, retaining any actual Close
		// failure. A cut needs its own completed numeric proof pass.
		var remaining []error
		for _, cause := range joined.Unwrap() {
			if cause != errLoopPageFull {
				remaining = append(remaining, cause)
			}
		}
		err = errors.Join(remaining...)
		if err == nil {
			checkpoint, err = s.readRange(ctx, cursor, page.ThroughSequence, hint, func(ledger.Commit) error { return nil })
		}
	}
	if err == nil {
		s.history.putCheckpoint(page.ThroughSequence, checkpoint)
	}
	if err == nil {
		_, err = queryHistory(ctx, s, &ids, func(reads *historyReadSet) (struct{}, error) {
			for i := range page.Events {
				event := &page.Events[i]
				if notice, ok := event.Data.(session.TaskListChange); ok {
					change := notice.Change
					task, related, err := s.listContexts(ctx, reads, change.TaskBinding, change.RelatedTaskID)
					if err != nil {
						return struct{}{}, err
					}
					notice.TaskContextID, notice.RelatedContextID = task, related
					notice.RemainingMicros = ""
					if run := s.p.taskLists[event.AgentID]; run.snapshot.RunID == change.RunID {
						notice.RemainingMicros = run.remaining().String()
					}
					event.Data = notice
				}
				if view, ok := event.Data.(session.ValidationView); ok {
					if err := s.validationAuthorizeLocked(ids, uuid.UUID{}); err != nil {
						return struct{}{}, err
					}
					if request := s.p.validation.requests[view.ValidationID]; request != nil {
						event.Data = s.validationViewLocked(ids, request)
					}
				}
				if view, ok := event.Data.(session.EligibilityView); ok {
					filtered, err := s.filterEligibility(ctx, reads, originOf(ids), view)
					if err != nil {
						return struct{}{}, err
					}
					event.Data = filtered
				}
			}
			return struct{}{}, nil
		})
	}
	if err != nil {
		// Only a pure cursor failure is recoverable. A joined read/close
		// failure keeps its class rather than starting snapshot recovery.
		cause := err
		for cause != nil && cause != ledger.ErrCursor {
			if joined, ok := cause.(interface{ Unwrap() []error }); ok {
				causes := joined.Unwrap()
				if len(causes) != 1 {
					break
				}
				cause = causes[0]
			} else {
				cause = errors.Unwrap(cause)
			}
		}
		if cause == ledger.ErrCursor {
			err = errors.Join(session.ErrCursorGap, err)
		}
		return session.EventPage{Events: []session.Event{}, ThroughSequence: cursor, Wake: wake}, err
	}
	return page, err
}

// F3-91 has colony envelopes. Only its typed payloads bypass the ordinary
// agent/session filter; no private or financial event gets that exception.
func serviceSessionEvents(c ledger.Commit, agent uuid.UUID) ([]session.Event, error) {
	var events []session.Event
	hasNotice := false
	for _, record := range c.Records {
		hasNotice = hasNotice || record.Type == ledger.TypeRuntimeServiceOutageNotice
	}
	for _, record := range c.Records {
		e := session.Event{Sequence: record.Seq, OperationID: record.OperationID}
		switch record.Type {
		case ledger.TypeRuntimeServiceAgentChanged:
			m, err := ledger.DecodeRuntimeServiceAgentChanged(record.Payload)
			if err != nil {
				return nil, err
			}
			e.AgentID, e.Data = m.AgentID, m
			if m.AgentID == agent {
				e.Type = "service.changed"
				events = append(events, e)
			}
			if m.Phase == "lost" && !hasNotice {
				e.Type = "outage.joined"
				events = append(events, e)
			}
		case ledger.TypeRuntimeServiceOutageNotice:
			n, err := ledger.DecodeRuntimeServiceOutageNotice(record.Payload)
			if err != nil {
				return nil, err
			}
			if n.Edge == "began" || n.Edge == "ended" {
				e.Type, e.Data = "outage."+n.Edge, n
				events = append(events, e)
			}
		}
	}
	return events, nil
}
func loopEvents(record ledger.Record) ([]session.Event, error) {
	e := session.Event{Sequence: record.Seq, AgentID: record.AgentID, ExecutionSessionID: record.ExecutionSessionID, ContextID: record.ContextID, TurnID: record.TurnID, OperationID: record.OperationID}
	var err error
	switch record.Type {
	case ledger.TypeRuntimeTaskListChanged:
		change, err := ledger.DecodeRuntimeTaskListChanged(record.Payload)
		if err != nil {
			return nil, err
		}
		e.Type, e.Data = "continue.changed", session.TaskListChange{Change: change}
	case ledger.TypeRuntimeTaskChanged:
		if record.Actor != ledger.ActorAgent {
			return nil, nil
		}
		task, err := ledger.DecodeRuntimeTaskChanged(record.Payload)
		if err != nil || task.State != "completed" || task.Assignment == nil {
			return nil, err
		}
		e.Type, e.ContextID, e.Data = "task.completed", task.Assignment.Assignee.ContextID, listBinding(task)
	case ledger.TypeRuntimeTurnBound:
		e.Type = "turn.started"
		e.Data, err = ledger.DecodeRuntimeTurnBound(record.Payload)
	case ledger.TypeRuntimeToolStarted:
		e.Type = "tool.started"
		e.Data, err = ledger.DecodeRuntimeToolStarted(record.Payload)
		if err == nil && e.Data.(ledger.RuntimeToolStarted).Operation == "command.run" {
			return nil, nil // a refusal before dispatch has no started event
		}
	case ledger.TypeRuntimeToolResult:
		result, err := ledger.DecodeRuntimeToolResult(record.Payload)
		if err != nil {
			return nil, err
		}
		e.Type, e.Data = "tool.finished", result
		output := e
		output.Type, output.Data = "tool.output", result.ResultObject
		return []session.Event{e, output}, nil
	case ledger.TypeRuntimePaidResult:
		e.Type = "usage"
		e.Data, err = ledger.DecodeRuntimePaidResult(record.Payload)
	case ledger.TypeRuntimeTurnResult:
		result, decodeErr := ledger.DecodeRuntimeTurnResult(record.Payload)
		err = decodeErr
		e.Type, e.Data = "turn.failed", result
		if result.Outcome == "finished" {
			e.Type = "turn.finished"
		} else if result.Outcome == "cancelled" {
			e.Type = "turn.cancelled"
		} else if result.Outcome == "yielded" {
			e.Type = "turn.yielded"
		}
	default:
		return nil, nil
	}
	return []session.Event{e}, err
}
func (v *loopSession) LiveText(ctx context.Context, id uuid.UUID) (session.TextSnapshot, *session.TextSubscription, error) {
	if err := v.usable(); err != nil {
		return session.TextSnapshot{}, nil, err
	}
	r := v.service.loop
	r.mu.Lock()
	t := r.turns[id]
	if t != nil && (t.origin.AgentID != v.ids.agent || t.origin.SessionID != v.ids.session) {
		t = nil
	}
	r.mu.Unlock()
	if t == nil {
		return v.lateText(ctx, id)
	}
	snapshot, sub, err := t.live.attach()
	if err != nil {
		return snapshot, nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		sub.Close()
		return session.TextSnapshot{}, nil, session.ErrClosed
	}
	// Completed subscriptions retain no live text and need no view cleanup.
	active := v.subscriptions[:0]
	for _, old := range v.subscriptions {
		if old.Err() == nil {
			active = append(active, old)
		}
	}
	v.subscriptions = append(active, sub)
	return snapshot, sub, nil
}
func (v *loopSession) lateText(ctx context.Context, id uuid.UUID) (session.TextSnapshot, *session.TextSubscription, error) {
	s := v.service
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := v.ids
	var result *ledger.RuntimeTurnResult
	err := s.prepareHistoryLocked(ctx, &historyReadSet{}, &ids, true, func(reads *historyReadSet) error {
		var err error
		_, result, err = s.foldTurnResult(ctx, reads, directoryKey{kind: directoryTurnResult, id: id}, directoryReadSelection{Purpose: "loop_late_text", Origin: originOf(ids)}, func(record ledger.Record) bool {
			return record.Type == ledger.TypeRuntimeTurnResult && record.TurnID == id && record.AgentID == ids.agent && record.ExecutionSessionID == ids.session
		})
		return err
	})
	if err != nil {
		return session.TextSnapshot{}, nil, err
	}
	if result == nil {
		return session.TextSnapshot{}, nil, ErrUnavailable
	}
	return session.TextSnapshot{State: result.Outcome, FinalMessageObject: result.FinalMessageObject}, nil, nil
}

// turnResultAnswer is both loop folds' history answer. The result crosses as
// its payload bytes, since RuntimeTurnResult carries a Digest that
// encoding/json cannot decode, and returns through DecodeRuntimeTurnResult.
type turnResultAnswer struct {
	BoundSequence uint64
	Result        []byte
}

// foldTurnResult reads the bound sequence and turn result of the records keep
// selects, at the current accepted boundary.
func (s *Service) foldTurnResult(ctx context.Context, reads *historyReadSet, key directoryKey, selection directoryReadSelection, keep func(ledger.Record) bool) (uint64, *ledger.RuntimeTurnResult, error) {
	v, err := foldDirectory(ctx, s, reads, key, 0, s.p.through, selection, func(v *turnResultAnswer, c ledger.Commit) error {
		for _, record := range c.Records {
			if !keep(record) {
				continue
			}
			switch record.Type {
			case ledger.TypeRuntimeTurnBound:
				v.BoundSequence = record.Seq
			case ledger.TypeRuntimeTurnResult:
				if _, err := ledger.DecodeRuntimeTurnResult(record.Payload); err != nil {
					return err
				}
				v.Result = slices.Clone(record.Payload)
			}
		}
		return nil
	})
	if err != nil || v.Result == nil {
		return v.BoundSequence, nil, err
	}
	result, err := ledger.DecodeRuntimeTurnResult(v.Result)
	if err != nil {
		return v.BoundSequence, nil, err
	}
	return v.BoundSequence, &result, nil
}

// FinalText reads a finished turn's durable answer through the loop's own
// final-message path. Only a turn result recorded for this view's agent and
// session selects the origin; every other turn, an unended turn, a turn with
// no final message and a source without a current private.read chain are
// refused alike with ErrDenied.
func (v *loopSession) FinalText(ctx context.Context, id uuid.UUID) (string, error) {
	if err := v.usable(); err != nil {
		return "", err
	}
	if !validID(id) {
		return "", ErrInvalid
	}
	s := v.service
	if err := s.enter(ctx); err != nil {
		return "", err
	}
	defer s.active.Done()
	s.mu.Lock()
	err := s.refreshLocked(ctx, &historyReadSet{}, s.store.Durable())
	through := s.p.through
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	var origin ledger.Origin
	var final *ledger.ObjectRef
	err = s.scanDirectory(ctx, directoryKey{kind: directoryTurnResult, id: id}, 0, through, func(c ledger.Commit) error {
		for _, record := range c.Records {
			if record.Type != ledger.TypeRuntimeTurnResult || record.TurnID != id || record.AgentID != v.ids.agent || record.ExecutionSessionID != v.ids.session {
				continue
			}
			result, err := ledger.DecodeRuntimeTurnResult(record.Payload)
			if err != nil {
				return err
			}
			origin, final = ledger.Origin{AgentID: record.AgentID, SessionID: record.ExecutionSessionID, ContextID: record.ContextID}, nil
			if result.Outcome == "finished" {
				final = result.FinalMessageObject
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if final == nil {
		return "", ErrDenied
	}
	// The manifest read itself carries no grant; an empty answer must still
	// require the source context's current private.read chain.
	if _, err := s.loopGrant(ctx, origin, "private.read", []ledger.Resource{loopPrivateTarget(origin)}, final.Bytes); err != nil {
		return "", err
	}
	return s.loop.finalText(ctx, origin, id, *final)
}

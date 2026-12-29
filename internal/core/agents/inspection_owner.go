package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// InspectionVeto snapshots all resident versions, not just the selected origin.
// The connection's private leaf may span this call; no shared Core lock spans a
// Secret borrow. Revoked/released versions and never-held secrets are not known.
func (s *Service) InspectionVeto(class inspection.ContentClass, body []byte) inspection.VetoResult {
	s.mu.Lock()
	secrets := s.serviceSecretsLocked()
	if s.paid != nil {
		for _, secret := range s.paid.secrets {
			secrets = append(secrets, secret)
		}
	}
	for id := range s.p.paidCredentials {
		if s.paid == nil || s.paid.secrets[id] == nil {
			s.mu.Unlock()
			return inspection.GuardUnavailable
		}
	}
	s.mu.Unlock()
	if !inspectionContent(body, class, nil) {
		return inspection.Undecodable
	}
	for _, secret := range secrets {
		matched := false
		if secret == nil {
			return inspection.GuardUnavailable
		}
		err := secret.WithBytes(func(key []byte) error {
			matched = bytes.Contains(body, key)
			inspectionContent(body, class, func(text string) {
				if bytes.Contains([]byte(text), key) {
					matched = true
				}
			})
			return nil
		})
		if err != nil {
			return inspection.GuardUnavailable
		}
		if matched {
			return inspection.Match
		}
	}
	return inspection.Clean
}

func inspectionContent(body []byte, class inspection.ContentClass, visit func(string)) bool {
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return false
	}
	if class == inspection.Text {
		return true
	}
	jsonTokens := func(raw []byte) bool {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		depth, roots := 0, 0
		for {
			token, err := d.Token()
			if err == io.EOF {
				return depth == 0 && roots == 1
			}
			if err != nil {
				return false
			}
			if delim, ok := token.(json.Delim); ok {
				if delim == '{' || delim == '[' {
					if depth == 0 {
						roots++
					}
					depth++
				} else {
					depth--
					if depth < 0 {
						return false
					}
				}
			} else {
				if depth == 0 {
					roots++
				}
				if text, ok := token.(string); ok && visit != nil {
					visit(text)
				}
			}
			if roots > 1 {
				return false
			}
		}
	}
	switch class {
	case inspection.JSON:
		return jsonTokens(body)
	case inspection.JSONLines, inspection.CutJSONLines:
		if class == inspection.CutJSONLines && len(body) > 0 && body[len(body)-1] != '\n' {
			body = body[:bytes.LastIndexByte(body, '\n')+1]
		}
		for line := range bytes.SplitSeq(body, []byte{'\n'}) {
			if len(bytes.TrimSpace(line)) > 0 && !jsonTokens(line) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// InspectionToolNotice projects an already selected start or result with the
// same disclosure veto as the rest of the page.
func (s *Service) InspectionToolNotice(ctx context.Context, sequence, through int64) any {
	if sequence <= 0 || through < sequence || s.enter(ctx) != nil {
		return nil
	}
	defer s.active.Done()
	record, ok, err := s.sourceRecord(ctx, nil, sequence, uint64(through))
	if err != nil || !ok {
		return nil
	}
	var notice any
	switch record.Type {
	case ledger.TypeRuntimeCommandRequested:
		request, err := s.commandAt(ctx, nil, sequence, uint64(through))
		if err != nil || request == nil {
			return nil
		}
		notice = s.commandNotice(ctx, request, uint64(through))
	case ledger.TypeRuntimeToolResult:
		events, err := loopEvents(record)
		if err != nil || len(events) == 0 || s.toolNotice(ctx, &events[0], uint64(through)) != nil {
			return nil
		}
		notice = events[0].Data
	default:
		return nil
	}
	switch v := notice.(type) {
	case session.FolderNotice:
		v.FolderPath = "" // Historical label only, never the root path.
		notice = v
	case session.WebNotice, session.WebSearched, session.CommandNotice, session.OnlineNotice:
	default:
		return nil
	}
	raw, err := json.Marshal(notice)
	if err != nil || s.InspectionVeto(inspection.JSON, raw) != inspection.Clean {
		return nil
	}
	return notice
}

// OnlineOutput is an owner-only lookup by tool result, never an object or
// end supplied by a caller. InspectionToolNotice verifies the start, request
// and effect receipt join. No other record can produce an OnlineNotice.
func (s *Service) OnlineOutput(ctx context.Context, sequence, through int64) (session.OnlineNotice, ledger.Record, []byte, error) {
	notice, ok := s.InspectionToolNotice(ctx, sequence, through).(session.OnlineNotice)
	if !ok || notice.EndSequence == 0 || notice.Outcome != "returned" || notice.Cause == "service_credential_reflected" {
		return notice, ledger.Record{}, nil, ErrUnavailable
	}
	if err := s.enter(ctx); err != nil {
		return notice, ledger.Record{}, nil, err
	}
	defer s.active.Done()
	end, found, err := s.sourceRecord(ctx, nil, int64(notice.EndSequence), uint64(through))
	if err != nil {
		return notice, ledger.Record{}, nil, err
	}
	if !found || end.Type != ledger.TypeRuntimeOnlineActionEnded {
		return notice, ledger.Record{}, nil, ErrUnavailable
	}
	raw, err := s.ReadInspectionObject(ctx, end, "result")
	return notice, end, raw, err
}

// ReadInspectionObject accepts references only from a verified operational
// record. It never uses a supplied path, a materialization or a current head.
func (s *Service) ReadInspectionObject(ctx context.Context, source ledger.Record, artifact string) ([]byte, error) {
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.active.Done()
	if source.ColonyID != s.store.Colony() || source.Seq == 0 || source.Seq > s.store.Durable() {
		return nil, ErrInvalid
	}
	var ref ledger.ObjectRef
	switch source.Type {
	case ledger.TypeRuntimeOnlineActionEnded:
		// Unlike per-context tool objects this namespace also holds private
		// catalogues. Accept only the response selected by this exact receipt.
		actual, found, err := s.sourceRecord(ctx, nil, int64(source.Seq), s.store.Durable())
		if err != nil {
			return nil, err
		}
		if !found || actual.Type != source.Type || !bytes.Equal(actual.Payload, source.Payload) {
			return nil, ErrInvalid
		}
		p, err := ledger.DecodeRuntimeOnlineActionEnded(source.Payload)
		if err != nil || artifact != "result" || p.Submission.Origin != (ledger.Origin{AgentID: source.AgentID, SessionID: source.ExecutionSessionID, ContextID: source.ContextID}) || p.Submission.TurnID != source.TurnID {
			return nil, ErrInvalid
		}
		end := p.Submission.Arguments.(ledger.OnlineEndArguments)
		if end.ResponseObject == nil {
			return nil, ErrUnavailable
		}
		raw, err := s.readOnline(*end.ResponseObject)
		if err == nil && s.InspectionVeto(inspection.JSON, raw) != inspection.Clean {
			return nil, ErrDenied
		}
		return raw, err
	case ledger.TypeRuntimeToolStarted:
		p, err := ledger.DecodeRuntimeToolStarted(source.Payload)
		if err != nil {
			return nil, err
		}
		if artifact != "argument" {
			return nil, ErrInvalid
		}
		ref = p.RequestObject
	case ledger.TypeRuntimeToolResult:
		p, err := ledger.DecodeRuntimeToolResult(source.Payload)
		if err != nil {
			return nil, err
		}
		if artifact != "result" {
			return nil, ErrInvalid
		}
		ref = p.ResultObject
	case ledger.TypeRuntimeTurnResult:
		p, err := ledger.DecodeRuntimeTurnResult(source.Payload)
		if err != nil {
			return nil, err
		}
		if artifact != "final" || p.FinalMessageObject == nil {
			return nil, ErrInvalid
		}
		ref = *p.FinalMessageObject
	default:
		return nil, ErrInvalid
	}
	s.mu.Lock()
	a, ok := s.p.agents[source.AgentID]
	valid := ok && a.session == source.ExecutionSessionID && source.ContextID != (uuid.UUID{})
	directory := a.directory
	s.mu.Unlock()
	if !valid {
		return nil, ErrNotBound
	}
	path, err := newPrivateScope(s.colony, directory, source.ContextID.String(), &s.dirs)
	if err != nil {
		return nil, err
	}
	return readObject(path, Head{SHA256: ref.SHA256, Bytes: ref.Bytes})
}

type inspectionCauseRing struct {
	// Leaf: only copies of closed values; never acquire any lock under mu.
	mu          sync.Mutex
	rows        [32]inspection.Cause
	next, count int
}

func (r *inspectionCauseRing) capture(c inspection.Cause) {
	if c.Code == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.count {
		if r.rows[i].TurnID == c.TurnID {
			r.rows[i] = c
			return
		}
	}
	r.rows[r.next] = c
	r.next = (r.next + 1) % len(r.rows)
	r.count = min(r.count+1, len(r.rows))
}
func inspectionCause(origin ledger.Origin, turn uuid.UUID, err error, wait string) inspection.Cause {
	c := inspection.Cause{AgentID: origin.AgentID, ContextID: origin.ContextID, TurnID: turn, Class: "unavailable", LiveInHost: true}
	var paid *RefusalCause
	var busy *BusyError
	var checks *session.ChecksError
	switch {
	case errors.As(err, &paid):
		c.Code, c.ScopeKind, c.ScopeID, c.RouteID, c.CredentialScopeID = paid.Code, paid.Scope.Kind, paid.Scope.ID, paid.RouteID, paid.CredentialScopeID
		if errors.Is(err, ErrDenied) {
			c.Class = "denied"
		}
	case errors.As(err, &busy):
		c.Class, c.Code, c.ScopeKind, c.ScopeID = "busy", busy.Reason, busy.Scope.Kind, busy.Scope.ID
	case errors.As(err, &checks):
		c.Code, c.RunID = checks.Cause.Code, checks.Cause.RunID
	case errors.Is(err, ErrDenied):
		c.Class, c.Code = "denied", "required_authority_missing"
	case errors.Is(err, session.ErrEligibilityHeld):
		c.Class, c.Code = "denied", "eligibility_held"
	case err != nil:
		c.Code = loopFailureReason(err)
	case wait != "":
		c.Class, c.Code = "busy", wait
	}
	return c
}

func (s *Service) InspectionCauses(turn uuid.UUID) []inspection.Cause {
	s.mu.Lock()
	r := s.loop
	var rows []inspection.Cause
	if runtime := s.validation; runtime != nil && runtime.midTurnFailure != nil {
		for id, plan := range runtime.pending {
			run := s.p.midturn[id]
			if plan.midturn == nil || run == nil || run.ending != nil || run.turn != turn {
				continue
			}
			rows = append(rows, inspection.Cause{Class: "unavailable", Code: "checks_recording_failed", AgentID: run.origin.AgentID, ContextID: run.origin.ContextID, TurnID: turn, RunID: id, LiveInHost: true})
			if len(rows) == 32 {
				break
			}
		}
	}
	s.mu.Unlock()
	if r != nil {
		r.ownerCauses.mu.Lock()
		for i := 0; i < r.ownerCauses.count && len(rows) < 32; i++ {
			c := r.ownerCauses.rows[i]
			if c.TurnID == turn {
				rows = append(rows, c)
			}
		}
		r.ownerCauses.mu.Unlock()
	}
	return rows
}

func (s *Service) InspectionRunLive(run uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.validation != nil && s.validation.pending[run].midturn != nil
}

// NewInspectionSpend creates operation-local state only. Neither the live book,
// Service.mu nor the history cache participates in this fixed-height fold.
func (s *Service) NewInspectionSpend(selection inspection.SpendSelection) inspection.SpendFold {
	if selection.From != nil {
		selection.From = new(*selection.From)
	}
	if selection.Until != nil {
		selection.Until = new(*selection.Until)
	}
	return &inspectionSpend{selection: selection, attempts: map[uuid.UUID]paidAttempt{}, routes: map[uuid.UUID]ledger.Profile{}}
}

type inspectionSpend struct {
	selection inspection.SpendSelection
	attempts  map[uuid.UUID]paidAttempt
	routes    map[uuid.UUID]ledger.Profile
}

func (s *inspectionSpend) Visit(c ledger.Commit, agent uuid.UUID) error {
	var admitted uuid.UUID
	err := visitPaidHistory(c, s.attempts, s.routes, func(v ledger.RuntimePaidReserved, origin ledger.Origin) (bool, error) {
		if agent == (uuid.UUID{}) || origin.AgentID != (uuid.UUID{}) && origin.AgentID != agent {
			return false, &inspection.Failure{Code: "inspection_inconsistent"}
		}
		selected := (s.selection.AgentID == (uuid.UUID{}) || agent == s.selection.AgentID) &&
			(s.selection.From == nil || v.AdmissionUTCNS >= *s.selection.From) &&
			(s.selection.Until == nil || v.AdmissionUTCNS < *s.selection.Until)
		if selected {
			if len(s.attempts) >= inspection.MaxSpendAttempts {
				return false, &inspection.Failure{Code: "spend_range_too_large"}
			}
			admitted = v.AttemptID
		}
		return selected, nil
	})
	if err != nil {
		var failure *inspection.Failure
		if errors.As(err, &failure) {
			return err
		}
		return &inspection.Failure{Code: "inspection_inconsistent"}
	}
	if admitted != (uuid.UUID{}) {
		a := s.attempts[admitted]
		a.origin.AgentID = agent
		s.attempts[admitted] = a
	}
	if len(s.routes) > 4096 {
		return &inspection.Failure{Code: "inspection_range_too_large"}
	}
	return nil
}

func (s *inspectionSpend) Rows() []inspection.SpendRow {
	type groupKey struct {
		agent                  uuid.UUID
		provider, purpose, day string
	}
	type totals struct {
		settled, held big.Int
		attempts      int64
	}
	groups := map[groupKey]*totals{}
	var holds []inspection.SpendRow
	total := totals{}
	for id, a := range s.attempts {
		key := groupKey{agent: a.origin.AgentID, provider: a.admission.Request.Provider, day: time.Unix(0, a.admission.AdmissionUTCNS).UTC().Format("2006-01-02")}
		if searchProfile(a.profile) {
			key.purpose = "search"
		}
		g := groups[key]
		if g == nil {
			g = &totals{}
			groups[key] = g
		}
		g.attempts++
		g.settled.Add(&g.settled, big.NewInt(a.cost))
		total.attempts++
		total.settled.Add(&total.settled, big.NewInt(a.cost))
		if a.held || a.state == "unknown" {
			maximum := new(big.Int)
			kind := "unresolved"
			if a.held {
				maximum.SetInt64(a.admission.Quote.MaximumMicros)
				kind = "hold"
			}
			g.held.Add(&g.held, maximum)
			total.held.Add(&total.held, maximum)
			state := a.state
			if state == "reserved" && a.intent != nil {
				state = "sent"
			}
			holds = append(holds, inspection.SpendRow{Kind: kind, AgentID: key.agent, AttemptID: id, Provider: key.provider, Purpose: key.purpose, Day: key.day, State: state, AdmissionUTCNS: a.admission.AdmissionUTCNS, SettledMicros: big.NewInt(a.cost).String(), HeldMicros: maximum.String(), Attempts: 1})
		}
	}
	keys := make([]groupKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b groupKey) int {
		if n := bytes.Compare(a.agent[:], b.agent[:]); n != 0 {
			return n
		}
		if n := strings.Compare(a.provider, b.provider); n != 0 {
			return n
		}
		if n := strings.Compare(a.purpose, b.purpose); n != 0 {
			return n
		}
		return strings.Compare(a.day, b.day)
	})
	rows := make([]inspection.SpendRow, 0, len(keys)+len(holds)+1)
	for _, key := range keys {
		g := groups[key]
		rows = append(rows, inspection.SpendRow{Kind: "group", AgentID: key.agent, Provider: key.provider, Purpose: key.purpose, Day: key.day, SettledMicros: g.settled.String(), HeldMicros: g.held.String(), Attempts: g.attempts})
	}
	slices.SortFunc(holds, func(a, b inspection.SpendRow) int { return bytes.Compare(a.AttemptID[:], b.AttemptID[:]) })
	rows = append(rows, holds...)
	return append(rows, inspection.SpendRow{Kind: "total", SettledMicros: total.settled.String(), HeldMicros: total.held.String(), Attempts: total.attempts})
}

// InspectionTasks adapts the owner evaluator without a second readiness fold.
func (s *Service) InspectionTasks(ctx context.Context, agent uuid.UUID, cursor *inspection.TaskCursor) (inspection.TaskPage, error) {
	query := TaskFactsQuery{AgentID: agent, Limit: min(32, s.limits.MaxLiveTasks)}
	if cursor != nil {
		query.Cursor = &TaskFactsCursor{ColonyID: s.store.Colony(), Actor: "owner", AgentID: agent, ThroughSequence: cursor.Through, AfterTaskID: cursor.After}
	}
	facts, err := s.ListTaskFacts(ctx, query)
	if err != nil {
		code := "inspection_read_failed"
		if errors.Is(err, ErrTaskFactsStale) {
			code = "task_facts_stale"
		}
		return inspection.TaskPage{}, &inspection.Failure{Code: code}
	}
	page := inspection.TaskPage{Through: facts.ThroughSequence, WaitingReady: facts.Counts.WaitingReady, WaitingBlocked: facts.Counts.WaitingBlocked, Active: facts.Counts.Active, Rows: []inspection.TaskRow{}}
	for _, bucket := range [][]TaskFact{facts.WaitingReady, facts.WaitingBlocked, facts.Active} {
		for _, f := range bucket {
			page.Rows = append(page.Rows, inspection.TaskRow{TaskID: f.TaskID, Version: f.Version, AssignmentID: f.Assignment.AssignmentID, Generation: f.Assignment.Generation, AgentID: f.Assignment.Assignee.AgentID, ContextID: f.Assignment.Assignee.ContextID, Sequence: f.Sequence, State: f.State, Readiness: f.Readiness, Reason: f.Reason})
		}
	}
	if facts.Next != nil {
		page.Next = &inspection.TaskCursor{Through: facts.Next.ThroughSequence, After: facts.Next.AfterTaskID}
	}
	return page, nil
}

// InspectionStorage copies ownership under Service.mu. No directory or policy
// body is opened until that lock has been released.
func (s *Service) InspectionStorage(ctx context.Context) (inspection.StorageSnapshot, error) {
	done, err := s.scopedQuery(ctx, &historyReadSet{}, nil)
	if err != nil {
		return inspection.StorageSnapshot{}, err
	}
	snapshot := inspection.StorageSnapshot{Through: s.p.through, RunsRoot: filepath.Join(s.colony, "validation", "runs"), CurrentKeys: map[string]bool{}, KeysKnown: true}
	snapshot.SeedsRoot = snapshot.RunsRoot
	runtime := s.validation
	if runtime == nil {
		done()
		return snapshot, nil
	}
	if runtime.engine != nil {
		snapshot.RunsRoot, snapshot.SeedsRoot = runtime.engine.StorageRoots()
	}
	// Pending plans are also excluded: they can become live after this copy,
	// before their first started record is durable.
	owned := map[uuid.UUID]bool{}
	for id := range runtime.live {
		owned[id] = true
	}
	for id := range runtime.pending {
		owned[id] = true
	}
	for id, request := range s.p.validation.requests {
		for _, attempt := range request.attempts {
			if owned[id] || request.ending == nil {
				row := inspection.StorageRun{Path: validationRunRoot(runtime, request.request, attempt), RunID: attempt.queued.RunID, State: request.state, Live: owned[id]}
				if request.request.Backend == ledger.ValidationSandboxBackend {
					native := inspection.StorageNative{Path: filepath.Join(row.Path, "n"), RootID: attempt.queued.RunID}
					if f := attempt.finished; f != nil && f.Execution.Sandbox == "ran" && pendingHostStage(f) == "" {
						native.RunID = f.ProcessRunID
					}
					row.Native = append(row.Native, native)
				}
				snapshot.Runs = append(snapshot.Runs, row)
			}
		}
	}
	for id, run := range s.p.midturn {
		if !owned[id] && (run.ending == nil || run.ending.ResourceState != "quarantined" && run.ending.ResourceState != "cleanup_pending") {
			continue
		}
		state := "running"
		if run.ending != nil {
			state = run.ending.ResourceState
		}
		row := inspection.StorageRun{Path: midTurnRoot(runtime, id), RunID: id, State: state, Live: owned[id]}
		for _, attempt := range run.attempts {
			if attempt.start == nil || attempt.start.NativeRootID == (uuid.UUID{}) {
				continue
			}
			native := inspection.StorageNative{Path: validation.MidTurnLayout(row.Path, attempt.start.ExecutionID, attempt.start.NativeRootID).Native, RootID: attempt.start.NativeRootID}
			if attempt.finish != nil {
				native.RunID = attempt.finish.NativeRunID
			}
			row.Native = append(row.Native, native)
		}
		snapshot.Runs = append(snapshot.Runs, row)
	}
	ws := runtime.workspace
	done()
	if ws == nil {
		return snapshot, nil
	}
	active, err := ws.ActivePolicy(ctx, ledger.ActorOwner)
	if err != nil {
		var unavailable *workspace.UnavailableError
		if !errors.As(err, &unavailable) || unavailable.Reason != "no_active_policy" {
			snapshot.KeysKnown = false
		}
		return snapshot, nil
	}
	for _, workspacePolicy := range active.Target.WorkspacePolicies {
		raw, err := s.store.ReadBody(ctx, workspacePolicy.EnvironmentPolicyHash)
		if err != nil || ledger.Digest(sha256.Sum256(raw)) != workspacePolicy.EnvironmentPolicyHash {
			snapshot.KeysKnown = false
			continue
		}
		policy, _, err := ledger.LoadEnvironmentPolicy(raw)
		if err != nil || policy.WorkspaceID != workspacePolicy.WorkspaceID {
			snapshot.KeysKnown = false
			continue
		}
		for _, environment := range policy.Environments {
			seed, converter, err := validation.StorageKeys(environment)
			if err != nil {
				snapshot.KeysKnown = false
				continue
			}
			if seed != "" {
				snapshot.CurrentKeys[seed] = true
			}
			if converter != "" {
				snapshot.CurrentKeys[converter] = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return inspection.StorageSnapshot{}, err
	}
	return snapshot, nil
}

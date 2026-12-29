package launcher

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
	"uuid"
)

type Scope string

const (
	HostScope        Scope = "host"
	SessionScope     Scope = "session"
	ColonyOwnerScope Scope = "colony_owner"
)

type Idempotency string

const (
	NoIdempotency   Idempotency = "none"
	LauncherBind    Idempotency = "f7_30_bind"
	NativeReceipt   Idempotency = "native_receipt"
	NativeState     Idempotency = "native_state"
	HostIncarnation Idempotency = "host_incarnation_ram"
)

// OperationSpec is the per-operation admission contract. No global expected
// kind or binding rule prevents a later colony-owner table row.
type OperationSpec struct {
	Scope          Scope
	NeedsCommandID bool
	NeedsExpected  bool
	ExpectedKinds  []string
	Idempotency    Idempotency
}
type operation struct {
	OperationSpec
	arguments    func([]byte) (any, error)
	result       func([]byte) (any, error)
	argumentType reflect.Type
	resultType   reflect.Type
}

func operationOf[A, R any](scope Scope, idempotency Idempotency, expected ...string) operation {
	return operation{OperationSpec{scope, idempotency != NoIdempotency, len(expected) != 0, expected, idempotency}, readAs[A], readAs[R], reflect.TypeFor[A](), reflect.TypeFor[R]()}
}

var operations = map[string]operation{
	"inspect.timeline":     operationOf[InspectTimeline, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.output":       operationOf[InspectOutput, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.cause":        operationOf[InspectCause, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.spend":        operationOf[InspectSpend, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.tasks":        operationOf[InspectTasks, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.storage":      operationOf[InspectStorage, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.export":       operationOf[InspectExport, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.next":         operationOf[InspectQuery, InspectionPage](ColonyOwnerScope, NoIdempotency),
	"inspect.close":        operationOf[InspectQuery, EmptyResult](ColonyOwnerScope, NoIdempotency),
	"inspect.diagnostic":   operationOf[InspectDiagnostic, DiagnosticStatus](ColonyOwnerScope, NoIdempotency),
	"host.status":          operationOf[HostStatus, HostStatusResult](HostScope, NoIdempotency),
	"host.watch":           operationOf[HostWatch, HostStatusResult](HostScope, NoIdempotency),
	"host.shutdown":        operationOf[HostShutdown, HostStatusResult](HostScope, HostIncarnation, "host"),
	"session.list":         operationOf[SessionList, SessionListResult](HostScope, NoIdempotency),
	"tools.list":           operationOf[ToolsList, ToolsListResult](ColonyOwnerScope, NoIdempotency),
	"tools.change":         operationOf[ToolsChange, ToolsChangeResult](ColonyOwnerScope, NativeReceipt),
	"tools.preview":        operationOf[ToolsPreview, ToolsPreviewResult](ColonyOwnerScope, NoIdempotency),
	"services.list":        operationOf[ServicesList, ServicesListResult](ColonyOwnerScope, NoIdempotency),
	"services.change":      operationOf[ServicesChange, ServicesChangeResult](ColonyOwnerScope, NativeReceipt),
	"folder.changes":       operationOf[FolderChanges, FolderChangesResult](ColonyOwnerScope, NoIdempotency),
	"folder.restore":       operationOf[FolderRestore, FolderRestoreResult](ColonyOwnerScope, NativeReceipt),
	"folder.forget":        operationOf[FolderForget, FolderForgetResult](ColonyOwnerScope, NoIdempotency),
	"task_list.set":        operationOf[TaskListSet, TaskListResult](ColonyOwnerScope, NativeReceipt),
	"task_list.status":     operationOf[TaskListStatus, TaskListResult](ColonyOwnerScope, NoIdempotency),
	"message.send":         operationOf[MessageSend, MutationResult](SessionScope, LauncherBind, "context"),
	"turn.cancel":          operationOf[TurnCancel, MutationResult](SessionScope, LauncherBind, "continuation"),
	"promotion.prepare":    operationOf[PromotionPrepare, PromotionPrepareResult](SessionScope, NoIdempotency),
	"promotion.request":    operationOf[PromotionRequest, MutationResult](SessionScope, LauncherBind, "context"),
	"promotion.status":     operationOf[PromotionStatus, PromotionStatusResult](SessionScope, NoIdempotency),
	"promotion.cancel":     operationOf[PromotionCancel, PromotionResult](SessionScope, NativeState),
	"turn.status":          operationOf[TurnStatus, TurnView](SessionScope, NoIdempotency),
	"context.status":       operationOf[ContextStatus, ContextView](SessionScope, NoIdempotency),
	"session.events":       operationOf[SessionEvents, EventPage](SessionScope, NoIdempotency),
	"session.snapshot":     operationOf[SessionSnapshot, SnapshotPart](SessionScope, NoIdempotency),
	"session.wait":         operationOf[SessionWait, EmptyResult](SessionScope, NoIdempotency),
	"text.attach":          operationOf[TextAttach, TextSnapshotPart](SessionScope, NoIdempotency),
	"text.close":           operationOf[TextClose, EmptyResult](SessionScope, NoIdempotency),
	"text.final":           operationOf[TextFinal, TextPart](SessionScope, NoIdempotency),
	"service.status":       operationOf[ServiceStatus, ServiceView](SessionScope, NoIdempotency),
	"service.outages":      operationOf[ServiceOutages, ServiceOutagePage](SessionScope, NoIdempotency),
	"validation.request":   operationOf[ValidationRequest, ValidationView](SessionScope, NativeReceipt),
	"validation.status":    operationOf[ValidationStatus, ValidationView](SessionScope, NoIdempotency),
	"validation.cancel":    operationOf[ValidationCancel, ValidationView](SessionScope, NativeReceipt),
	"validation.reproduce": operationOf[ValidationReproduce, ValidationView](SessionScope, NativeReceipt),
}

func LookupOperation(name string) (OperationSpec, bool) {
	op, ok := operations[name]
	spec := op.OperationSpec
	spec.ExpectedKinds = slices.Clone(spec.ExpectedKinds)
	return spec, ok
}

// RequestRefusal is an effect-free per-RPC refusal, not a connection failure.
// In particular unknown operations retain RPCID and permit the next frame.
type RequestRefusal struct {
	RPCID int64
	Code  Code
}

func (e *RequestRefusal) Error() string { return "launcher: request refused: " + string(e.Code) }

// Encode writes one canonical draft JSON object, without its length header.
// responseOperation is required only for a response, since it is correlated
// locally by rpc_id rather than redundantly carried on the wire.
func Encode(message any, responseOperation string) ([]byte, error) {
	switch p := message.(type) {
	case Hello, Welcome, Refused, HostState, TextDelta, TextEnd:
	case Request:
		op, ok := operations[p.Operation]
		if !ok {
			return nil, &RequestRefusal{p.RPCID, InvalidCommand}
		}
		if reflect.TypeOf(p.Arguments) != op.argumentType {
			return nil, ErrProtocol
		}
	case Response:
		op, ok := operations[responseOperation]
		if !ok && p.Result != nil {
			return nil, ErrIncompatible
		}
		want := op.resultType
		if responseOperation == "text.attach" && p.Part > 0 {
			want = reflect.TypeFor[TextPart]()
		}
		if p.Code == Held && op.Idempotency == LauncherBind {
			want = reflect.TypeFor[HeldResult]()
		}
		if p.Result != nil && reflect.TypeOf(p.Result) != want {
			return nil, ErrProtocol
		}
	default:
		return nil, ErrProtocol
	}
	if err := validateValue(message); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(message)
	if err != nil {
		return nil, ErrProtocol
	}
	if len(raw) > MaxFrameBytes {
		return nil, ErrTooLarge
	}
	if _, err := Decode(raw, responseOperation); err != nil {
		return nil, err
	}
	return raw, nil
}

// Decode first checks the envelope, then selects arguments/results from the
// operation table. It does not authenticate a peer or authorize a projection.
func Decode(raw []byte, responseOperation string) (any, error) {
	if len(raw) > MaxFrameBytes {
		return nil, ErrTooLarge
	}
	n, err := parseStrict(raw)
	if err != nil || n.kind != 'o' {
		return nil, ErrProtocol
	}
	kind := n.members["kind"]
	if kind == nil || kind.kind != 's' {
		return nil, ErrProtocol
	}
	switch kind.text {
	case "hello":
		return readAs[Hello](raw)
	case "welcome":
		return readAs[Welcome](raw)
	case "refused":
		return readAs[Refused](raw)
	case "host_state":
		return readAs[HostState](raw)
	case "text_delta":
		return readAs[TextDelta](raw)
	case "text_end":
		return readAs[TextEnd](raw)
	case "request":
		if err := checkShape(n, reflect.TypeFor[Request]()); err != nil {
			return nil, err
		}
		var p Request
		wire := struct {
			*Request
			Arguments json.RawMessage `json:"arguments"`
		}{Request: &p}
		if json.Unmarshal(raw, &wire) != nil || validateValue(p.Envelope) != nil || p.RPCID <= 0 {
			return nil, ErrProtocol
		}
		op, ok := operations[p.Operation]
		if !ok {
			return p, &RequestRefusal{p.RPCID, InvalidCommand}
		}
		if (p.Binding != nil) != (op.Scope == SessionScope) {
			return p, &RequestRefusal{p.RPCID, InvalidBinding}
		}
		if (p.CommandID != (uuid.UUID{})) != op.NeedsCommandID || (p.Expected != nil) != op.NeedsExpected || p.Expected != nil && !slices.Contains(op.ExpectedKinds, p.Expected.Kind) {
			return p, &RequestRefusal{p.RPCID, InvalidCommand}
		}
		p.Arguments, err = op.arguments(wire.Arguments)
		if err != nil {
			return nil, err
		}
		if p.Expected != nil {
			if p.Expected.Kind == "context" && p.Binding != nil && p.Expected.ID != p.Binding.ContextID {
				return p, &RequestRefusal{p.RPCID, InvalidBinding}
			}
			if a, ok := p.Arguments.(TurnCancel); ok && p.Expected.ID != a.TurnID {
				return p, &RequestRefusal{p.RPCID, InvalidCommand}
			}
		}
		return p, nil
	case "response":
		if err := checkShape(n, reflect.TypeFor[Response]()); err != nil {
			return nil, err
		}
		var p Response
		wire := struct {
			*Response
			Result json.RawMessage `json:"result"`
		}{Response: &p}
		if json.Unmarshal(raw, &wire) != nil || validateValue(p.Envelope) != nil || p.RPCID <= 0 {
			return nil, ErrProtocol
		}
		if !validCode(p.Code) {
			return nil, ErrIncompatible
		}
		if err := validateValue(p); err != nil {
			return nil, err
		}
		if len(wire.Result) == 0 {
			if p.Code == OK || p.Code == Held && operations[responseOperation].Idempotency == LauncherBind || !p.Last || p.Part != 0 {
				return nil, ErrProtocol
			}
			return p, nil
		}
		if responseOperation == "session.snapshot" && p.Code != OK {
			return nil, ErrProtocol
		}
		op, ok := operations[responseOperation]
		if !ok {
			return nil, ErrIncompatible
		}
		decode := op.result
		if responseOperation == "text.attach" && p.Part > 0 {
			decode = readAs[TextPart]
		}
		if p.Code == Held && op.Idempotency == LauncherBind {
			decode = readAs[HeldResult]
		}
		if responseOperation != "text.attach" && responseOperation != "text.final" && responseOperation != "session.snapshot" && (p.Part != 0 || !p.Last) {
			return nil, ErrProtocol
		}
		p.Result, err = decode(wire.Result)
		if page, ok := p.Result.(InspectionPage); ok && page.View != "" && responseOperation != "inspect.timeline" && responseOperation != "inspect.next" {
			return nil, ErrProtocol
		}
		return p, err
	default:
		return nil, ErrProtocol
	}
}

func validCode(code Code) bool {
	return slices.Contains([]Code{OK, NotReady, Unauthorized, Incompatible, WrongColony, InvalidBinding, InvalidCommand, CommandMismatch, StaleRevision, StalePage, CursorGap, ReattachRequired, Busy, Held, Unavailable, RecoveryPending, InProgress, TooLarge, ProtocolError, Closed, ClosureUnconfirmed}, code)
}
func lifecycle(state string, revision int64) bool {
	return revision == int64(slices.Index([]string{"booting", "recovering", "ready", "quiescing", "stopped"}, state)+1) && revision > 0
}
func validSID(s string) bool {
	parts := strings.Split(s, "-")
	if len(parts) < 3 || len(parts) > 18 || parts[0] != "S" || parts[1] != "1" {
		return false
	}
	for i, p := range parts[2:] {
		bits := 32
		if i == 0 {
			bits = 48
		}
		n, err := strconv.ParseUint(p, 10, bits)
		if err != nil || strconv.FormatUint(n, 10) != p {
			return false
		}
	}
	return true
}

func validateValue(value any) error {
	if err := validateInspection(value); err != nil {
		return err
	}
	switch p := value.(type) {
	case Hello:
		if p.Kind != "hello" {
			return ErrProtocol
		}
		if p.Profile != "base" || len(p.Versions) != 1 || p.Versions[0] != DraftVersion {
			return ErrIncompatible
		}
	case Welcome:
		if p.Kind != "welcome" || p.MaxFrameBytes != MaxFrameBytes || !lifecycle(p.State, p.LifecycleRevision) {
			return ErrProtocol
		}
		if p.Profile != "base" || p.Version != DraftVersion {
			return ErrIncompatible
		}
	case Refused:
		if p.Kind != "refused" || !slices.Contains([]Code{Unauthorized, Incompatible, WrongColony, Busy, ProtocolError, Unavailable}, p.Code) {
			return ErrProtocol
		}
	case Principal:
		if p.Kind == "unix_uid" {
			if p.UID == nil || p.UserSID != "" || p.AuthenticationID != "" {
				return ErrProtocol
			}
		} else if p.Kind == "windows_logon" {
			if p.UID != nil || !validSID(p.UserSID) || !lowerHex(p.AuthenticationID, 16) {
				return ErrProtocol
			}
		} else {
			return ErrIncompatible
		}
	case Envelope:
		if p.Version != DraftVersion {
			return ErrIncompatible
		}
		if p.Seq <= 0 || !slices.Contains([]string{"request", "response", "host_state", "text_delta", "text_end"}, p.Kind) {
			return ErrProtocol
		}
	case HostState:
		if p.Kind != "host_state" || !lifecycle(p.State, p.LifecycleRevision) {
			return ErrProtocol
		}
	case HostStatusResult:
		if !lifecycle(p.State, p.LifecycleRevision) || p.Startup != nil && p.LifecycleRevision < 3 {
			return ErrProtocol
		}
	case StartupSummary:
		if len(p.Conditions) > 8 {
			return ErrProtocol
		}
		for _, condition := range p.Conditions {
			if !slices.Contains([]string{"process_unconfirmed", "private_integrity", "service_recovery_pending", "previous_host_unclean"}, condition) {
				return ErrIncompatible
			}
		}
	case ValidationStartup:
		if len(p.Requests) > 32 || p.More < 0 || p.Disabled != "" && p.Disabled != "validation_disabled" && p.Disabled != "unsupported_platform" {
			return ErrProtocol
		}
	case MidTurnStartup:
		if len(p.Runs) > 32 || p.More < 0 || p.Disabled != "" && p.Disabled != "checks_disabled" {
			return ErrProtocol
		}
	case MidTurnRecovery:
		if !refusalToken(p.State) || !refusalToken(p.Reason) || len(p.Directory) > 32767 || strings.ContainsFunc(p.Directory, func(r rune) bool { return r < 0x20 || r >= 0x7f && r <= 0x9f }) {
			return ErrProtocol
		}
	case RefusalDetail:
		if !refusalToken(p.Class) || !refusalToken(p.Reason) || len(p.Name) > 256 || p.ScopeKind != "" && !refusalToken(p.ScopeKind) || len(p.Operation) > 128 {
			return ErrProtocol
		}
	case Response:
		if p.Code == OK && p.Refusal != nil {
			return ErrProtocol
		}
	case ValidationSubject:
		observation := p.ObservationID != (uuid.UUID{})
		request, generation := p.RequestID != (uuid.UUID{}), p.GenerationID != (uuid.UUID{})
		if p.Kind == "canonical" && !observation && !request && !generation ||
			p.Kind == "observation" && observation && !request && !generation ||
			p.Kind == "generation" && !observation && request && generation {
			break
		}
		return ErrProtocol
	case ValidationView:
		if !slices.Contains([]string{"sealed", "obsolete", "released"}, p.Visibility) ||
			p.Visibility != "released" && (p.Reason != "" || p.Gate != "" || p.Checks != nil || p.NotLaunched != nil || p.Incident != nil) {
			return ErrProtocol
		}
	case PromotionPrepareResult:
		if p.ContextRevision < 0 || !slices.Contains([]string{"none", "one", "several"}, p.ScratchState) ||
			(p.ScratchState == "one") != (p.Target != nil) ||
			p.AttemptState != nil && !slices.Contains([]string{"admitted", "not_admitted", "deciding"}, *p.AttemptState) {
			return ErrProtocol
		}
	case PromotionTarget:
		if p.Head != (uuid.UUID{}) && p.RestartFrom != (uuid.UUID{}) {
			return ErrProtocol
		}
	case PromotionView:
		if !slices.Contains([]string{"pending", "finalizing", "accepted", "no_change", "rejected", "conflict", "cancelled", "interrupted", "dependency_failed", "unknown_failure"}, p.State) ||
			!slices.Contains([]string{"captured", "preparing", "validating", "ready", "finalizing", "terminal", "recovery_pending", "requirements_refresh_required"}, p.Phase) ||
			!slices.Contains([]string{"sealed", "obsolete", "released"}, p.Visibility) ||
			p.Reason != "" && !refusalToken(p.Reason) || p.Checks == nil || p.ThroughSequence < 0 ||
			p.Visibility != "released" && (len(p.Checks) != 0 || p.ValidationID != (uuid.UUID{})) {
			return ErrProtocol
		}
	case PromotionStatusResult:
		if p.Views == nil || len(p.Views) > MaxPageRows {
			return ErrProtocol
		}
	case PromotionResult:
		if !slices.Contains([]string{"accepted", "too_late", "applied"}, p.Outcome) || p.View.RequestID != p.RequestID {
			return ErrProtocol
		}
	case TaskListSet:
		switch p.Action {
		case "on":
			if p.MaxTurns <= 0 || p.DurationNS <= 0 || p.AllowanceMicros <= 0 {
				return ErrProtocol
			}
		case "off", "stop", "resume":
			if p.MaxTurns != 0 || p.DurationNS != 0 || p.AllowanceMicros != 0 || p.NoticeShown {
				return ErrProtocol
			}
		default:
			return ErrProtocol
		}
	case TaskListResult:
		if p.ThroughSeq < 0 || p.EffectSequence < 0 || len(p.Tasks) > 32 || p.Unfinished < len(p.Tasks) ||
			!slices.Contains([]string{"applied", "status", "already_on", "no_run", "turn_unended", "limit_used", "prerequisite_missing", "nothing_to_do", "upgrade_notice_required", "invalid_limits", "unsupported"}, p.Outcome) {
			return ErrProtocol
		}
		if p.Outcome == "applied" || p.Outcome == "status" {
			if p.RunID == (uuid.UUID{}) || p.MaxTurns <= 0 || p.DeadlineUTCNS <= 0 || p.AllowanceMicros <= 0 || p.TurnsStarted < 0 || p.TurnsStarted > p.MaxTurns || p.State != "on" && p.State != "stopped" {
				return ErrProtocol
			}
		}
	case TaskListNotice:
		if p.Change.RecordType != "runtime.task_list_changed" {
			return ErrProtocol
		}
	case ServicesList:
		if (p.Attempt != nil) != (p.ServiceID != (uuid.UUID{})) {
			return ErrProtocol
		}
	case ServicesListResult:
		if len(p.Rows) > 16 || !slices.Contains([]string{"", "applied", "deciding", "not_applied"}, p.AttemptState) {
			return ErrProtocol
		}
	case ServiceConnection:
		if p.Name == "" || p.Disabled != "" && !refusalToken(p.Disabled) {
			return ErrProtocol
		}
	case ServicesChange:
		if p.Name == "" || !slices.Contains([]string{"connect", "look", "disconnect"}, p.Action) ||
			(p.Action == "connect") != (p.CredentialTarget != "") || (p.Action == "connect") != (p.Endpoint != "") ||
			p.Action != "look" && p.Tool != "" {
			return ErrProtocol
		}
	case ServicesChangeResult:
		if p.Sequence > math.MaxInt64 || p.Cause == "" && p.Sequence == 0 || p.Cause != "" && !refusalToken(p.Cause) ||
			len(p.Entries) > 512 || p.Descriptor != "" && len(p.Entries) != 1 {
			return ErrProtocol
		}
	case ServiceAction:
		if p.Name == "" || len(p.Name) > 128 || p.Revision < 1 || !slices.Contains([]string{"", "current", "stale", "disconnected"}, p.Status) {
			return ErrProtocol
		}
	case ToolsPreview:
		if !serviceRight(p.Right) || p.Agent == "" || p.Name == "" || p.Action == "*" || p.Right == "service_change" && p.Action == "" {
			return ErrProtocol
		}
	case ToolsPreviewResult:
		if (p.Give == nil) != (p.Cause != "") || p.Cause != "" && !refusalToken(p.Cause) ||
			p.Give != nil && (p.Give.Action != "give" || p.Give.Service == nil) {
			return ErrProtocol
		}
	case OnlineNotice:
		if p.Kind != "read" && p.Kind != "change" || !slices.Contains([]string{"returned", "not_sent", "unknown"}, p.Outcome) ||
			p.Outcome != "returned" && (p.RemoteError || p.Withheld) || p.Cause != "" && !refusalToken(p.Cause) ||
			p.Revision < 0 || p.EndSequence > math.MaxInt64 || (p.RequestSequence == 0) != (p.EndSequence == 0) ||
			p.RequestSequence == 0 && p.Outcome != "not_sent" || p.RequestSequence != 0 &&
			(p.RequestSequence >= p.EndSequence || p.ServiceID == (uuid.UUID{}) || p.BindingID == (uuid.UUID{}) || p.ArgumentsSHA256 == "") {
			return ErrProtocol
		}
	case ToolsList:
		if p.Limit < 1 || p.Limit > MaxPageRows || (p.AfterAgentID != (uuid.UUID{})) != (p.ThroughSeq != nil) || p.ThroughSeq != nil && *p.ThroughSeq < 0 {
			return ErrProtocol
		}
	case ToolsListResult:
		if len(p.Agents) > MaxPageRows || p.ThroughSeq < 0 || p.AgentUnknown && len(p.Agents) != 0 ||
			!slices.Contains([]string{"", "applied", "deciding", "not_applied"}, p.AttemptState) {
			return ErrProtocol
		}
	case ToolsAgent:
		if !agentName(p.AgentName) {
			return ErrProtocol
		}
	case ToolsCoverage:
		if p.MoreContexts < 0 {
			return ErrProtocol
		}
	case ToolsRight:
		if !toolRight(p.Right) || len(p.Operations) == 0 || isFolderRight(p.Right) != (p.Folder != nil) ||
			serviceRight(p.Right) != (p.Service != nil) || p.Service != nil && (p.Project != "" || p.WorkspaceID != (uuid.UUID{}) || len(p.Service.Actions) == 0) ||
			(p.Folder != nil || p.Right == "web" || p.Right == "commands" || p.Right == "search") && (p.Project != "" || p.WorkspaceID != (uuid.UUID{})) ||
			(p.Right == "search") != (p.Provider != "") || (p.Provider == "") != (p.Model == "") ||
			(p.Right == "web") != (p.Site != "" || p.AllPublic) || p.AllPublic && p.Site != "" {
			return ErrProtocol
		}
	case ToolsChange:
		if p.Agent == "" || p.Action != "give" && p.Action != "take" || !toolRight(p.Right) || !validServiceChange(p) ||
			p.Project != "" && (p.Right == "tasks" || p.Right == "finish" || p.Right == "web" || p.Right == "commands" || p.Right == "search" || isFolderRight(p.Right)) ||
			p.Search != nil && (p.Right != "search" || p.Action != "give") ||
			p.Web != nil && (p.Right != "web" || p.Web.All && p.Web.Site != "") ||
			p.AllWebsitesConfirmed && (p.Action != "give" || p.Web == nil || !p.Web.All) ||
			p.Folder != nil && (!isFolderRight(p.Right) || p.Folder.Path == "") ||
			isFolderRight(p.Right) && p.Action == "give" && p.Folder == nil {
			return ErrProtocol
		}
	case ToolsChangeResult:
		shown := len(p.Collateral)
		if p.Service != nil {
			shown += len(p.Service.Actions)
		}
		if !toolRight(p.Right) || !slices.Contains([]string{"given", "taken", "already_held", "not_held", "agent_unknown", "project_required", "project_unknown", "grant_spans_projects", "grant_limit", "too_many_grants", "folder_path_invalid", "folder_not_allowed", "confirmation_required", "site_invalid", "search_route_missing", "search_route_choice", "search_route_held", "service_refused"}, p.Outcome) ||
			(p.ServiceCause != "") != (p.Outcome == "service_refused") || p.ServiceCause != "" && !refusalToken(p.ServiceCause) ||
			!serviceRight(p.Right) && (p.Service != nil || p.ServiceCause != "") ||
			(len(p.Collateral) != 0 || p.MoreServiceActions != 0) && (p.Outcome != "taken" || p.Service == nil) ||
			shown > 512 || p.MoreServiceActions < 0 || p.MoreServiceActions != 0 && shown != 512 ||
			serviceRight(p.Right) && (p.Project != "" || p.WorkspaceID != (uuid.UUID{}) || (p.Outcome == "given" || p.Outcome == "taken") && !p.Replayed && p.Service == nil) ||
			p.SitesLeft < 0 || p.SuggestedSite != "" && p.Outcome != "site_invalid" ||
			p.Right != "web" && (p.Site != "" || p.Outcome == "site_invalid" || p.Outcome == "confirmation_required") ||
			p.Right != "search" && p.Right != "web" && (p.AllPublicHeld || p.SitesLeft != 0) ||
			(p.Right == "web" || p.Right == "commands" || p.Right == "search") && (p.Project != "" || p.WorkspaceID != (uuid.UUID{})) ||
			p.Right != "search" && (strings.HasPrefix(p.Outcome, "search_") || p.Provider != "" || p.Model != "" || p.HoldMicros != 0 || p.FeeMicros != 0) ||
			(p.Outcome == "search_route_choice") != (len(p.Candidates) > 0) || slices.Contains(p.Candidates, "") ||
			(p.Provider == "") != (p.Model == "") || p.FeeMicros < 0 || p.HoldMicros < p.FeeMicros ||
			p.Right == "search" && (p.Outcome == "given" && !p.Replayed || p.Outcome == "search_route_held") && p.Model == "" ||
			p.CommandStopped && (p.Outcome != "taken" || p.Replayed) ||
			(p.Outcome == "folder_not_allowed") != (p.FolderReason != "") ||
			!slices.Contains([]string{"", "protected", "unsupported"}, p.FolderReason) ||
			!isFolderRight(p.Right) && (p.Folder != nil || strings.HasPrefix(p.Outcome, "folder_")) ||
			isFolderRight(p.Right) && (p.Project != "" || p.WorkspaceID != (uuid.UUID{}) || p.Outcome == "given" && !p.Replayed && p.Folder == nil) {
			return ErrProtocol
		}
	case ToolsFolder:
		if p.Platform != "windows" || p.Path == "" || p.Volume == "" || p.File == "" {
			return ErrProtocol
		}
	case FolderChanges:
		if p.Limit < 0 || p.Limit > 20 || p.BeforeSequence < 0 || p.ThroughSeq != nil && *p.ThroughSeq < 0 ||
			p.CommandSequence < 0 || p.CommandSequence != 0 && p.Agent != "" ||
			p.Attempt != nil && (p.Agent != "" || p.ThroughSeq != nil || p.BeforeSequence != 0 || p.CommandSequence != 0) {
			return ErrProtocol
		}
	case FolderChangesResult:
		if p.Rows == nil || len(p.Rows) > 20 || p.ThroughSeq < 0 || p.NextBefore < 0 || p.KeptBytes < 0 || p.LimitBytes < 0 || p.AttemptSequence < 0 ||
			!slices.Contains([]string{"", "not_found", "deciding", "applied", "not_applied", "unknown"}, p.AttemptOutcome) ||
			p.AgentUnknown && p.CommandUnknown || (p.AgentUnknown || p.CommandUnknown) && p.AttemptOutcome != "" ||
			(p.AgentUnknown || p.CommandUnknown || p.AttemptOutcome != "") && (len(p.Rows) != 0 || p.NextBefore != 0) ||
			p.AttemptOutcome != "deciding" && (p.AttemptSequence == 0) != (p.AttemptOutcome == "" || p.AttemptOutcome == "not_found") {
			return ErrProtocol
		}
	case FolderChange:
		if p.Sequence <= 0 || p.RestoreOf < 0 || !agentName(p.Agent) || p.Kept && !p.EarlierContent {
			return ErrProtocol
		}
		if p.Operation == "command.run" {
			if p.Applied < 0 || p.NotReturned < 0 || p.Unknown < 0 || !slices.Contains([]string{"exited", "deciding", "stopped", "unknown", "not_started"}, p.Outcome) {
				return ErrProtocol
			}
		} else if p.Applied != 0 || p.NotReturned != 0 || p.Unknown != 0 ||
			!slices.Contains([]string{"folder.write", "folder.edit", "folder.rename", "folder.delete", "folder.restore", "folder.command_change"}, p.Operation) ||
			!slices.Contains([]string{"applied", "not_applied", "unknown", "deciding"}, p.Outcome) {
			return ErrProtocol
		}
	case FolderRestore:
		if p.IntentSequence <= 0 {
			return ErrProtocol
		}
	case FolderRestoreResult:
		if p.Sequence < 0 || (p.Original == nil) != (p.Outcome == "not_found") ||
			p.Restored < 0 || p.Unchanged < 0 || p.NotRestored < 0 ||
			(p.Restored != 0 || p.Unchanged != 0 || p.NotRestored != 0) && (p.Original == nil || p.Original.Operation != "command.run") ||
			!slices.Contains([]string{"applied", "not_applied", "unknown", "unchanged", "not_found", "refused"}, p.Outcome) {
			return ErrProtocol
		}
	case FolderForgetResult:
		if p.Count < 0 || p.Bytes < 0 {
			return ErrProtocol
		}
	case CommandNotice:
		if !agentName(p.Agent) || p.Sequence > math.MaxInt64 || p.LimitMS < 0 || p.Applied < 0 || p.NotReturned < 0 || p.Unknown < 0 ||
			(p.Outcome == "exited") != (p.ExitCode != nil) || p.ExitCode != nil && (*p.ExitCode < 0 || *p.ExitCode > math.MaxUint32) ||
			p.Reason != "" && !refusalToken(p.Reason) || utf8.RuneCountInString(p.Command) > 80 {
			return ErrProtocol
		}
		if p.Sequence == 0 {
			if p.Outcome != "not_started" || p.Containment != "" || p.Closure != "" || p.Cleanup != "" {
				return ErrProtocol
			}
		} else if p.LimitMS == 0 || p.Containment != "appcontainer" ||
			!slices.Contains([]string{"", "exited", "stopped", "not_started", "unknown"}, p.Outcome) ||
			(p.Outcome == "") != (p.Closure == "") || (p.Outcome == "") != (p.Cleanup == "") ||
			!slices.Contains([]string{"", "closed", "not_started", "unconfirmed"}, p.Closure) ||
			!slices.Contains([]string{"", "removed", "pending", "retained"}, p.Cleanup) {
			return ErrProtocol
		}
	case CommandRecovery:
		if !agentName(p.Agent) || p.Sequence == 0 || p.Sequence > math.MaxInt64 || p.Applied < 0 || p.Unknown < 0 ||
			p.Closure != "closed" && p.Closure != "unconfirmed" ||
			!slices.Contains([]string{"removed", "pending", "retained"}, p.Cleanup) {
			return ErrProtocol
		}
	case WebSearched:
		if p.Results < 0 || p.Results > 5 || p.Withheld < 0 || p.Withheld > 5-p.Results ||
			len(p.WithheldSites) > 3 || len(p.WithheldSites) > p.Withheld || slices.Contains(p.WithheldSites, "") {
			return ErrProtocol
		}
	case WebNotice:
		c := p.Cause
		if strings.HasPrefix(c.Code, "search_") {
			if !validSearchRefusal(p) {
				return ErrProtocol
			}
			break
		}
		if c.Sent || c.Refusal != "" || c.NeededMicros != nil ||
			(c.Code == "web_http_status") != (c.HTTPStatus != nil) ||
			c.HTTPStatus != nil && (*c.HTTPStatus < 0 || *c.HTTPStatus > 999) ||
			(c.Site == "") != (c.Code == "web_right_taken" || c.Code == "web_stopped") {
			return ErrProtocol
		}
		switch p.Outcome {
		case "denied":
			if !slices.Contains([]string{"web_site_unlisted", "web_redirect_unlisted", "web_address_local", "web_right_taken"}, c.Code) {
				return ErrProtocol
			}
		case "unavailable":
			if !slices.Contains([]string{"web_unreachable", "web_tls_failed", "web_http_status", "web_redirect_refused", "web_not_text", "web_stopped"}, c.Code) {
				return ErrProtocol
			}
		case "too_large":
			if c.Code != "web_too_large" {
				return ErrProtocol
			}
		default:
			return ErrProtocol
		}
	case FolderNotice:
		if p.Change < 0 || (p.Change == 0) != (p.Native == "") ||
			!slices.Contains([]string{"", "applied", "not_applied", "unknown"}, p.Native) ||
			!slices.Contains([]string{"folder.read", "folder.search", "folder.write", "folder.edit", "folder.rename", "folder.delete"}, p.Operation) {
			return ErrProtocol
		}
	case FolderRecovery:
		if p.Change <= 0 || p.RestoreOf < 0 || p.Kept && !p.EarlierContent || !slices.Contains([]string{"applied", "not_applied", "unknown"}, p.Outcome) {
			return ErrProtocol
		}
	case SessionList:
		if p.Limit < 1 || p.Limit > MaxPageRows || (p.AfterAgentID == (uuid.UUID{})) != (p.AfterContextID == (uuid.UUID{})) || (p.AfterAgentID != (uuid.UUID{})) != (p.ThroughSeq != nil) {
			return ErrProtocol
		}
	case SessionRow:
		if !agentName(p.AgentName) || !validHolds(p.UnknownHolds, p.UnknownHeldMicros) || p.QuarantinedChecks < 0 {
			return ErrProtocol
		}
	case SessionHealth:
		if !validHolds(p.UnlistedUnknownHolds, p.UnlistedUnknownHeldMicros) || p.UnlistedQuarantinedChecks < 0 || p.CheckRecoveryPending < 0 ||
			!slices.Contains([]string{"", "checks_recording_failed", "check_state_unknown"}, p.ChecksFault) ||
			!slices.Contains([]string{"", "request", "startup", "resumed"}, p.CheckUpgrade) {
			return ErrProtocol
		}
	case SessionListResult:
		if len(p.Rows) > MaxPageRows || (p.NextAgentID == (uuid.UUID{})) != (p.NextContextID == (uuid.UUID{})) {
			return ErrProtocol
		}
	case SnapshotPart:
		if p.ThroughSeq < 0 || p.Contexts == nil || len(p.Contexts) > MaxPageRows {
			return ErrProtocol
		}
		for _, row := range p.Contexts {
			if row.View.ThroughSeq != p.ThroughSeq || row.View.ContextID != row.ContextID || row.Validations == nil {
				return ErrProtocol
			}
			if last := row.LastTurn; last != nil && (last.Sequence <= 0 || last.Sequence > p.ThroughSeq || last.Result.RecordType != "runtime.turn_result") {
				return ErrProtocol
			}
		}
	case SessionEvents:
		if p.Limit < 1 || p.Limit > MaxPageRows {
			return ErrProtocol
		}
	case ServiceOutages:
		if p.Limit < 0 || p.Limit > MaxPageRows || p.After != nil && p.ThroughSequence != 0 && p.After.ThroughSequence != p.ThroughSequence {
			return ErrProtocol
		}
	case ServiceOutagePage:
		if len(p.Rows) > MaxPageRows {
			return ErrProtocol
		}
	case ServiceSource:
		if p.Kind == "" || p.Reason == "" || p.ObservationID == (uuid.UUID{}) || p.ObservedUTCNS <= 0 {
			return ErrProtocol
		}
	case EventPage:
		if len(p.Events) > MaxPageRows {
			return ErrProtocol
		}
	case ArtifactRef:
		if p.SourceSequence <= 0 || p.Bytes <= 0 {
			return ErrProtocol
		}
	case RecordPayload:
		if p.RecordVersion != 1 || !slices.Contains([]string{"runtime.turn_bound", "runtime.tool_started", "runtime.tool_result", "runtime.paid_result", "runtime.turn_result", "runtime.task_list_changed"}, p.RecordType) {
			return ErrIncompatible
		}
	case TurnView:
		if p.Result != nil && p.Result.RecordType != "runtime.turn_result" {
			return ErrProtocol
		}
	case MutationResult:
		if !slices.Contains([]string{"bound", "in_progress", "admitted_unbound", "recovery_pending", "resolved"}, p.State) || (p.State == "resolved") != (p.Outcome != "") || p.Outcome != "" && !slices.Contains([]string{"applied", "accepted", "too_late", "interrupted"}, p.Outcome) || p.BindingSequence <= 0 {
			return ErrProtocol
		}
		if p.NativeReceiptSequence != nil && *p.NativeReceiptSequence <= 0 || p.NativeEffectSequence != nil && *p.NativeEffectSequence <= 0 {
			return ErrProtocol
		}
	case TextDelta:
		if p.Kind != "text_delta" || p.Index <= 0 || len(p.Text) > MaxTextBytes {
			return ErrProtocol
		}
	case TextEnd:
		if p.Kind != "text_end" || p.Code == "" || p.Code == OK && p.Cause != nil {
			return ErrProtocol
		}
	case ChecksCause:
		if !slices.Contains([]string{"checks_disabled", "unsupported_platform", "checks_invalid_names", "checks_undeclared", "checks_read_scope", "checks_run_bound", "checks_time_bound", "checks_result_bound", "checks_input_bound", "checks_queue_full", "checks_native_capacity", "checks_priority_waiting", "checks_policy_changed", "checks_cancelled", "checks_interrupted", "checks_native_quarantined", "checks_content_invalid", "checks_recording_failed", "checks_cleanup_failed", "checks_stopping", "checks_recovery_pending", "checks_capture_busy", "checks_host_recovery_pending", "checks_inputs_invalid", "checks_failed", "checks_finished",
			"checks_staging_capacity", "checks_storage_exposed", "checks_sandbox_unavailable", "checks_execution_incomplete", "checks_integrity",
			"checks_limit_cpu", "checks_limit_processes", "checks_limit_memory", "checks_build_unavailable",
			"checks_converter_unavailable", "checks_conversion_failed", "checks_build_recovery_pending",
			"checks_converter_recovery_pending", "checks_conversion_recovery_pending", "checks_seed_recovery_pending",
			"checks_host_include_denied"}, p.Code) || !refusalToken(p.Reason) {
			return ErrProtocol
		}
		if !slices.Contains([]string{"", "checks", "validation_capacity.mid_turn_checks", "mid_turn_checks.max_runs_per_turn", "mid_turn_checks.total_ms", "turn.deadline_utc_ns", "turn_policy.max_result_bytes", "validation_capacity.queued_jobs", "validation_capacity.jobs_per_pair", "validation_capacity.per_job.materialized_bytes"}, p.Name) {
			return ErrProtocol
		}
		if p.RunID != (uuid.UUID{}) && (p.RunID[6]>>4 != 7 || p.RunID[8]&0xc0 != 0x80) {
			return ErrProtocol
		}
		if p.CheckName != "" {
			if len(p.CheckName) < 38 || len(p.CheckName) > 101 || p.CheckName[36] != ':' || !refusalToken(p.CheckName[37:]) || p.CheckName[37] < 'a' || p.CheckName[37] > 'z' {
				return ErrProtocol
			}
			id, err := uuid.Parse(p.CheckName[:36])
			if err != nil || id.String() != p.CheckName[:36] || id[6]>>4 != 7 || id[8]&0xc0 != 0x80 {
				return ErrProtocol
			}
		}
	case CheckExecution:
		if p.DiagnosticSequence < 0 || !slices.Contains([]string{"", "ran", "not_run", "unknown"}, p.Sandbox) ||
			!slices.Contains([]string{"", "ran", "not_run", "unknown"}, p.HostBuild) || p.Sandbox == "" && p.HostBuild != "" {
			return ErrProtocol
		}
	case ChecksNotice:
		if p.ToolID == (uuid.UUID{}) || !refusalToken(p.Outcome) || !slices.Contains([]string{"", "not_started", "closed", "released", "quarantined", "cleanup_pending"}, p.ResourceState) {
			return ErrProtocol
		}
	case TextPart:
		if len(p.Text) > MaxTextBytes {
			return ErrTooLarge
		}
	case TextSnapshotPart:
		if len(p.Text) > MaxTextBytes || (p.State == "provisional") != (p.SubscriptionID != (uuid.UUID{})) {
			return ErrProtocol
		}
	case Code:
		if p != "" && !validCode(p) {
			return ErrIncompatible
		}
	case Event:
		if p.Sequence <= 0 || p.WebSite != "" && p.Type != "tool.started" {
			return ErrProtocol
		}
		typ, record := eventDataType(p.Type)
		if typ == nil {
			return ErrIncompatible
		}
		if reflect.TypeOf(p.Data) != typ {
			return ErrProtocol
		}
		if p.Type == "service.finished" && p.TurnID == (uuid.UUID{}) {
			return ErrProtocol
		}
		if cmd, ok := p.Data.(CommandNotice); ok && ((p.Type == "command.started") != (cmd.Outcome == "") ||
			p.Type == "command.started" && cmd.Sequence != uint64(p.Sequence) || p.TurnID == (uuid.UUID{})) {
			return ErrProtocol
		}
		if tagged, ok := p.Data.(RecordPayload); ok && tagged.RecordType != record {
			return ErrProtocol
		}
		agent, session, context := p.AgentID != (uuid.UUID{}), p.SessionID != (uuid.UUID{}), p.ContextID != (uuid.UUID{})
		switch p.Type {
		case "service.changed", "outage.joined":
			if !agent || session || context || p.TurnID != (uuid.UUID{}) || p.Data.(ServiceChanged).AgentID != p.AgentID {
				return ErrProtocol
			}
		case "outage.began", "outage.ended":
			if agent || session || context || p.TurnID != (uuid.UUID{}) || "outage."+p.Data.(OutageNotice).Edge != p.Type {
				return ErrProtocol
			}
		default:
			if !agent || !session || !context {
				return ErrProtocol
			}
		}
	}
	v := reflect.ValueOf(value)
	if !v.IsValid() {
		return nil
	}
	if v.Type() == uuidType || v.Type() == rawType {
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) {
			return ErrProtocol
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return validateValue(v.Elem().Interface())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if err := validateValue(v.Field(i).Interface()); err != nil {
				return err
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			if err := validateValue(v.Index(i).Interface()); err != nil {
				return err
			}
		}
	}
	return nil
}

func validSearchRefusal(p WebNotice) bool {
	c := p.Cause
	if c.Site != "" || c.HTTPStatus != nil || c.NeededMicros != nil && *c.NeededMicros < 0 ||
		(c.Code == "search_money" || c.Code == "search_unresolved") != (c.NeededMicros != nil) ||
		c.Code != "search_money" && c.Refusal != "" {
		return false
	}
	switch c.Code {
	case "search_no_sites", "search_site_limit":
		return !c.Sent && p.Outcome == "denied"
	case "search_route_unavailable":
		return !c.Sent && p.Outcome == "unavailable"
	case "search_money":
		return !c.Sent && p.Outcome == "denied" && slices.Contains([]string{"budget_exposure", "spend_ceiling_missing", "spend_disabled", "paid_violation", "limit_used"}, c.Refusal)
	case "search_answer_invalid":
		return c.Sent && p.Outcome == "unavailable"
	case "search_unresolved":
		return c.Sent && p.Outcome == "unknown_effect"
	case "search_right_taken":
		return p.Outcome == "denied"
	case "search_stopped":
		return p.Outcome == "unavailable"
	}
	return false
}

// ToolRights returns the standalone right words, in display order.
// The terminal spells folder rights as "read folder" and "change folder".
func ToolRights() []string {
	return []string{"read", "change", "checks", "tasks", "finish", "web", "search", "commands"}
}

func toolRight(right string) bool {
	return isFolderRight(right) || serviceRight(right) || slices.Contains(ToolRights(), right)
}

func isFolderRight(right string) bool {
	return right == "folder_read" || right == "folder_change"
}

func validHolds(count int64, micros string) bool {
	if count < 0 || micros == "" || len(micros) > 38 || count == 0 && micros != "0" || len(micros) > 1 && micros[0] == '0' {
		return false
	}
	for _, c := range micros {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// The registered agent directory basename, never a path.
func agentName(name string) bool {
	if len(name) == 0 || len(name) > 128 {
		return false
	}
	for i, c := range name {
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || c != '_' && c != '-') {
			return false
		}
	}
	upper := strings.ToUpper(name)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	return !(len(upper) == 4 && (upper[:3] == "COM" || upper[:3] == "LPT") && upper[3] >= '1' && upper[3] <= '9')
}

func eventDataType(kind string) (reflect.Type, string) {
	record := map[string]string{"turn.started": "runtime.turn_bound", "tool.started": "runtime.tool_started", "tool.finished": "runtime.tool_result", "usage": "runtime.paid_result", "turn.finished": "runtime.turn_result", "turn.cancelled": "runtime.turn_result", "turn.failed": "runtime.turn_result", "turn.yielded": "runtime.turn_result"}[kind]
	if record != "" {
		return reflect.TypeFor[RecordPayload](), record
	}
	switch kind {
	case "task.completed":
		return reflect.TypeFor[TaskBinding](), ""
	case "continue.changed":
		return reflect.TypeFor[TaskListNotice](), ""
	case "service.finished":
		return reflect.TypeFor[OnlineNotice](), ""
	case "command.started", "command.finished":
		return reflect.TypeFor[CommandNotice](), ""
	case "folder.finished":
		return reflect.TypeFor[FolderNotice](), ""
	case "web.refused":
		return reflect.TypeFor[WebNotice](), ""
	case "web.searched":
		return reflect.TypeFor[WebSearched](), ""
	case "checks.check_finished", "checks.ended", "checks.refused":
		return reflect.TypeFor[ChecksNotice](), ""
	case "tool.output":
		return reflect.TypeFor[ObjectRef](), ""
	case "eligibility.changed":
		return reflect.TypeFor[EligibilityView](), ""
	case "validation.request_ended":
		return reflect.TypeFor[ValidationView](), ""
	case "validation.hook_refused":
		return reflect.TypeFor[ValidationHookRefusal](), ""
	case "service.changed", "outage.joined":
		return reflect.TypeFor[ServiceChanged](), ""
	case "outage.began", "outage.ended":
		return reflect.TypeFor[OutageNotice](), ""
	default:
		return nil, ""
	}
}
func (e Event) MarshalJSON() ([]byte, error) {
	if err := validateValue(e); err != nil {
		return nil, err
	}
	type plain Event
	return json.Marshal(plain(e))
}
func (e *Event) UnmarshalJSON(raw []byte) error {
	n, err := parseStrict(raw)
	if err != nil {
		return err
	}
	if err := checkShape(n, reflect.TypeFor[Event]()); err != nil {
		return err
	}
	type plain Event
	var p plain
	wire := struct {
		*plain
		Data json.RawMessage `json:"data"`
	}{plain: &p}
	if json.Unmarshal(raw, &wire) != nil {
		return ErrProtocol
	}
	typ, _ := eventDataType(p.Type)
	if typ == nil {
		return ErrIncompatible
	}
	v := reflect.New(typ)
	if err := decodeTyped(wire.Data, v.Interface()); err != nil {
		return err
	}
	p.Data = v.Elem().Interface()
	if err := validateValue(Event(p)); err != nil {
		return err
	}
	*e = Event(p)
	return nil
}

func refusalToken(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func (v *ValidationView) UnmarshalJSON(raw []byte) error {
	type plain ValidationView
	var p plain
	if err := decodeTyped(raw, &p); err != nil {
		return err
	}
	if p.Visibility != "released" {
		n, err := parseStrict(raw)
		if err != nil {
			return err
		}
		for _, key := range []string{"reason", "gate", "checks", "not_launched", "incident"} {
			if n.members[key] != nil {
				return ErrProtocol
			}
		}
	}
	if err := validateValue(ValidationView(p)); err != nil {
		return err
	}
	*v = ValidationView(p)
	return nil
}

// Decoder checks one incoming direction. Use serially. A server must explicitly
// AcceptWelcome only after native authentication; a client tracks each outgoing
// request so its responses have a known type and contiguous part ordinals.
type Decoder struct {
	server    bool
	hello     Hello
	helloSeen bool
	welcomed  bool
	closed    bool
	next      int64
	calls     map[int64]pendingCall
}
type pendingCall struct {
	operation       string
	part            int64
	snapshotThrough int64
}

func NewServerDecoder() *Decoder {
	return &Decoder{server: true, next: 1, calls: map[int64]pendingCall{}}
}
func NewClientDecoder(hello Hello) (*Decoder, error) {
	if _, err := Encode(hello, ""); err != nil {
		return nil, err
	}
	return &Decoder{hello: hello, helloSeen: true, next: 1, calls: map[int64]pendingCall{}}, nil
}
func (d *Decoder) AcceptWelcome(w Welcome) error {
	if !d.server || !d.helloSeen || d.welcomed || d.closed || w.ConnectionID != d.hello.ConnectionID || w.ColonyID != d.hello.ColonyID {
		return ErrProtocol
	}
	if _, err := Encode(w, ""); err != nil {
		return err
	}
	d.welcomed = true
	return nil
}
func (d *Decoder) ExpectResponse(request Request) error {
	if d.server || !d.welcomed || d.closed || request.ConnectionID != d.hello.ConnectionID {
		return ErrProtocol
	}
	if _, err := Encode(request, ""); err != nil {
		return err
	}
	return d.addCall(request.RPCID, request.Operation)
}
func (d *Decoder) addCall(id int64, operation string) error {
	if _, exists := d.calls[id]; exists || len(d.calls) >= MaxResources {
		return ErrProtocol
	}
	d.calls[id] = pendingCall{operation: operation}
	return nil
}

// SentResponse retires a server RPC only on its final part. The writer calls it
// in send order; it never cancels the native operation associated with the RPC.
func (d *Decoder) SentResponse(response Response) error {
	if !d.server || !d.welcomed || d.closed || response.ConnectionID != d.hello.ConnectionID {
		return ErrProtocol
	}
	call, ok := d.calls[response.RPCID]
	if !ok {
		return ErrProtocol
	}
	if _, err := Encode(response, call.operation); err != nil {
		return err
	}
	return d.finishPart(response)
}
func (d *Decoder) finishPart(p Response) error {
	call, ok := d.calls[p.RPCID]
	if !ok || p.Part != call.part || p.Part == math.MaxInt64 {
		return ErrProtocol
	}
	if part, ok := p.Result.(SnapshotPart); ok {
		if p.Part == 0 {
			call.snapshotThrough = part.ThroughSeq
		} else if part.ThroughSeq != call.snapshotThrough {
			return ErrProtocol
		}
	}
	if p.Last {
		delete(d.calls, p.RPCID)
	} else {
		call.part++
		d.calls[p.RPCID] = call
	}
	return nil
}
func (d *Decoder) Decode(raw []byte) (message any, err error) {
	if d.closed {
		return nil, ErrProtocol
	}
	defer func() {
		var refusal *RequestRefusal
		if err != nil && !errors.As(err, &refusal) {
			d.closed = true
		}
	}()
	if !d.welcomed {
		if len(raw) > MaxFrameBytes {
			return nil, ErrTooLarge
		}
		n, parseErr := parseStrict(raw)
		if parseErr != nil || n.kind != 'o' {
			return nil, ErrProtocol
		}
		kind := n.members["kind"]
		if kind == nil || kind.kind != 's' || d.server && (d.helloSeen || kind.text != "hello") || !d.server && kind.text != "welcome" && kind.text != "refused" {
			return nil, ErrProtocol
		}
		message, err = Decode(raw, "")
		if err != nil {
			return nil, err
		}
		if d.server {
			h, ok := message.(Hello)
			if !ok || d.helloSeen {
				return nil, ErrProtocol
			}
			d.hello, d.helloSeen = h, true
		} else {
			switch p := message.(type) {
			case Welcome:
				if p.ConnectionID != d.hello.ConnectionID || p.ColonyID != d.hello.ColonyID {
					return nil, ErrProtocol
				}
				d.welcomed = true
			case Refused:
				d.closed = true
			default:
				return nil, ErrProtocol
			}
		}
		return message, nil
	}
	if len(raw) > MaxFrameBytes {
		return nil, ErrTooLarge
	}
	if _, err = parseStrict(raw); err != nil {
		return nil, err
	}
	var header struct {
		Envelope
		RPCID int64 `json:"rpc_id"`
	}
	if json.Unmarshal(raw, &header) != nil || validateValue(header.Envelope) != nil || header.ConnectionID != d.hello.ConnectionID || header.Seq != d.next || d.next == 0 {
		return nil, ErrProtocol
	}
	if d.server && header.Kind != "request" || !d.server && header.Kind == "request" {
		return nil, ErrProtocol
	}
	operation := ""
	if header.Kind == "response" {
		call, ok := d.calls[header.RPCID]
		if !ok {
			return nil, ErrProtocol
		}
		operation = call.operation
	}
	message, err = Decode(raw, operation)
	var refusal *RequestRefusal
	if err != nil && !errors.As(err, &refusal) {
		return nil, err
	}
	if header.Seq == math.MaxInt64 {
		d.next = 0
	} else {
		d.next++
	}
	if p, ok := message.(Request); ok {
		if e := d.addCall(p.RPCID, p.Operation); e != nil {
			return nil, e
		}
	}
	if p, ok := message.(Response); ok {
		if e := d.finishPart(p); e != nil {
			return nil, e
		}
	}
	return message, err
}

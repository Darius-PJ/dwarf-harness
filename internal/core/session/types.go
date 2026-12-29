package session

import (
	"context"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

var (
	ErrReattachRequired = errors.New("session: reattach required")
	ErrCursorGap        = errors.New("session: cursor gap")
	ErrFinished         = errors.New("session: finished")
	ErrClosed           = errors.New("session: closed")
	ErrEligibilityHeld  = errors.New("session: eligibility held")
	ErrServicePageStale = errors.New("agents: service outage page is stale")
)

// CommandRecovery reports a startup observation, not another execution.
type CommandRecovery struct {
	Sequence                           uint64
	Agent, Directory, Closure, Cleanup string
	Interrupted, Project               bool
	Applied, Unknown                   int
}

// OnlineNotice joins a single tool result to its durable service ending.
// Action and target are untrusted labels, not instructions or resources.
type OnlineNotice struct {
	ToolID           uuid.UUID     `json:"tool_id"`
	ServiceID        uuid.UUID     `json:"service_id"`
	BindingID        uuid.UUID     `json:"binding_id,omitzero"`
	Name             string        `json:"name"`
	Action           string        `json:"action"`
	Kind             string        `json:"kind"`
	Revision         int64         `json:"revision"`
	DescriptorSHA256 ledger.Digest `json:"descriptor_sha256"`
	ArgumentsSHA256  ledger.Digest `json:"arguments_sha256,omitzero"`
	Target           string        `json:"target"`
	RequestSequence  uint64        `json:"request_sequence,omitempty"`
	EndSequence      uint64        `json:"end_sequence,omitempty"`
	Outcome          string        `json:"outcome"`
	Cause            string        `json:"cause,omitempty"`
	RemoteError      bool          `json:"remote_error,omitempty"`
	Withheld         bool          `json:"withheld,omitempty"`
}

// CommandNotice carries no stdout or stderr. Command is untrusted display
// text: a renderer still needs to escape it, just like a folder name.
type CommandNotice struct {
	ToolID        uuid.UUID `json:"tool_id"`
	Sequence      uint64    `json:"sequence,omitempty"`
	Agent         string    `json:"agent,omitempty"`
	Workspace     string    `json:"workspace,omitempty"`
	Project       bool      `json:"project,omitempty"`
	Command       string    `json:"command,omitempty"`
	LimitMS       int64     `json:"limit_ms,omitempty"`
	Containment   string    `json:"containment,omitempty"`
	Outcome       string    `json:"outcome,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	ExitCode      *int64    `json:"exit_code,omitempty"`
	Closure       string    `json:"closure,omitempty"`
	Cleanup       string    `json:"cleanup,omitempty"`
	Directory     string    `json:"directory,omitempty"`
	Applied       int       `json:"applied,omitempty"`
	NotReturned   int       `json:"not_returned,omitempty"`
	Unknown       int       `json:"unknown,omitempty"`
	HasResults    bool      `json:"has_results,omitempty"`
	ReturnStopped bool      `json:"return_stopped,omitempty"`
	Withheld      bool      `json:"withheld,omitempty"`
}

// FolderRecovery reports one decision made at startup. The two copy flags
// distinguish a missing copy from a change that never needed one.
type FolderRecovery struct {
	Agent, Folder, Path, NewPath string
	Change, RestoreOf            uint64
	Outcome, Reason              string
	Created, Deleted             bool
	EarlierContent, Kept         bool
}

// FolderNotice is an owner view. FolderPath never goes to the provider.
type FolderNotice struct {
	ToolID     uuid.UUID `json:"tool_id"`
	Operation  string    `json:"operation"`
	Outcome    string    `json:"outcome"`
	FolderID   uuid.UUID `json:"folder_id"`
	Folder     string    `json:"folder"`
	FolderPath string    `json:"folder_path"`
	Path       string    `json:"path"`
	NewPath    string    `json:"new_path,omitempty"`
	Cause      string    `json:"cause,omitempty"`
	Change     uint64    `json:"change,omitempty"`
	Native     string    `json:"native,omitempty"`
	Created    bool      `json:"created,omitempty"`
}

// WebNotice carries a refusal, never a page address, query or response text.
type WebNotice struct {
	ToolID  uuid.UUID `json:"tool_id"`
	Outcome string    `json:"outcome"`
	Cause   WebCause  `json:"cause"`
}

type WebSearched struct {
	ToolID        uuid.UUID `json:"tool_id"`
	Results       int       `json:"results"`
	Withheld      int       `json:"withheld"`
	WithheldSites []string  `json:"withheld_sites,omitempty"`
}

type WebCause struct {
	Refusal      string `json:"refusal,omitempty"`
	NeededMicros *int64 `json:"needed_micros,omitempty"`
	Sent         bool   `json:"sent,omitempty"`
	Code         string `json:"code"`
	Site         string `json:"site,omitempty"`
	HTTPStatus   *int   `json:"http_status,omitempty"`
}

// ChecksCause contains only Core-selected tokens and validated identities;
// diagnostic output and native errors never enter the owner notice channel.
type ChecksCause struct {
	Code       string    `json:"code"`
	Reason     string    `json:"reason"`
	Name       string    `json:"name,omitempty"`
	RunID      uuid.UUID `json:"run_id,omitzero"`
	CheckName  string    `json:"check_name,omitempty"`
	LiveInHost *bool     `json:"live_in_host,omitempty"`
}

// CheckExecution is present only on a disclosed finish. DiagnosticSequence
// selects recorded events or stderr, not permission to read their contents.
type CheckExecution struct {
	Sandbox            string `json:"sandbox"`
	HostBuild          string `json:"host_build"`
	DiagnosticSequence int64  `json:"diagnostic_sequence,omitempty"`
}

type ChecksNotice struct {
	ToolID        uuid.UUID       `json:"tool_id"`
	Outcome       string          `json:"outcome"`
	ResourceState string          `json:"resource_state,omitempty"`
	Cause         ChecksCause     `json:"cause"`
	Execution     *CheckExecution `json:"execution,omitempty"`
}

// ChecksError preserves the ordinary session error class while carrying the
// content-free cause of an unfinalized checks child.
type ChecksError struct {
	Cause ChecksCause
	Err   error
}

func (e *ChecksError) Error() string { return "checks: " + e.Cause.Code }
func (e *ChecksError) Unwrap() error { return e.Err }

// Session is a trusted-host owner view bound to one existing agent/session.
// Closing a view neither cancels its turns nor shuts down Core.
type Session interface {
	Do(context.Context, Command) (CommandResult, error)
	Since(context.Context, uint64, int) (EventPage, error)
	Snapshot(context.Context) (Snapshot, error)
	LiveText(context.Context, uuid.UUID) (TextSnapshot, *TextSubscription, error)
	FinalText(context.Context, uuid.UUID) (string, error)
	Close()
}

// Command has one concrete Arguments value from the closed set below. Core
// validates Schema, UUIDv7 identities and the operation/value pairing.
type Command struct {
	Schema    int             `json:"schema"`
	CommandID uuid.UUID       `json:"command_id"`
	ContextID uuid.UUID       `json:"context_id"`
	Operation string          `json:"operation"`
	Arguments any             `json:"arguments"`
	Expected  *ExpectedEntity `json:"expected,omitempty"`
}

// ExpectedEntity is an optional producer revision, not a transport ordinal.
// Existing in-process callers omit it; launcher mutations supply it unchanged.
type ExpectedEntity struct {
	Kind     string    `json:"kind"`
	ID       uuid.UUID `json:"id"`
	Revision int64     `json:"revision"`
}

type MessageSend struct {
	TurnID    uuid.UUID            `json:"turn_id"`
	Text      string               `json:"text"`
	Artifacts []ledger.ArtifactRef `json:"artifacts"`
}
type TurnCancel struct {
	TurnID uuid.UUID `json:"turn_id"`
}
type TurnStatus struct {
	TurnID uuid.UUID `json:"turn_id"`
}
type ContextStatus struct{}

type ServiceStatus struct {
	AgentID uuid.UUID `json:"agent_id,omitzero"`
}

// ServiceOutages is a passive owner query. After and ThroughSequence identify
// a page at the same current head and OutageID filter.
type ServiceOutages struct {
	OutageID        uuid.UUID            `json:"outage_id,omitzero"`
	After           *ServiceOutageCursor `json:"after,omitempty"`
	Limit           int                  `json:"limit,omitempty"`
	ThroughSequence uint64               `json:"through_sequence,omitempty"`
}

// ServiceCauseView is availability metadata, never an execution permission.
type ServiceCauseView struct {
	CauseID, OutageID                       uuid.UUID
	Cause                                   ledger.ServiceCauseSpec
	CauseVersion, MemberVersion, Generation int64
	Phase, Condition                        string
	FirstSource                             ledger.ServiceSource
	DueUTCNS                                *int64
}

type ServiceRecovery struct {
	UncoveredObservations int
	RetainedSources       int
	LastErrorClass        string
}

type ServiceView struct {
	AgentID                      uuid.UUID
	State                        string // available, lost or unsupported; pending does not imply loss
	Active, Pending, Unsupported []ServiceCauseView
	ThroughSequence              uint64
	SourceThrough                int64
	Recovery                     ServiceRecovery
}

type ServiceOutageRow struct {
	OutageID, CauseID, AgentID uuid.UUID
	Cause                      ledger.ServiceCauseSpec
	Generation                 int64
	Active                     bool
	Unsupported                bool
	BeginNoticeID, EndNoticeID uuid.UUID
	BeginSequence, EndSequence uint64
	Members, ActiveMembers     []uuid.UUID
}

// A cursor belongs to one caller/filter and one immutable current-head page.
type ServiceOutageCursor struct {
	OutageID        uuid.UUID `json:"outage_id"`
	AgentID         uuid.UUID `json:"agent_id"`
	ThroughSequence uint64    `json:"through_sequence"`
	CallerID        uuid.UUID `json:"caller_id"`
	FilterAgentID   uuid.UUID `json:"filter_agent_id,omitzero"`
	FilterCauseID   uuid.UUID `json:"filter_cause_id,omitzero"`
	FilterOutageID  uuid.UUID `json:"filter_outage_id,omitzero"`
}

type ServiceOutageQuery struct {
	CallerID, AgentID, CauseID, OutageID uuid.UUID
	Limit                                int
	Next                                 *ServiceOutageCursor
}

type ServiceOutagePage struct {
	Rows            []ServiceOutageRow
	ThroughSequence uint64
	Next            *ServiceOutageCursor
}

type ServiceSnapshot struct {
	Agents          []ServiceView
	Outages         []ServiceOutageRow
	ThroughSequence uint64
	SourceThrough   int64
	Recovery        ServiceRecovery
}
type PromotionPrepare struct {
	Attempt *PromotionAttempt `json:"attempt,omitempty"`
}
type PromotionAttempt struct {
	RequestID    uuid.UUID `json:"request_id"`
	ConnectionID uuid.UUID `json:"connection_id"`
}
type PromotionPrepareResult struct {
	ContextRevision int64            `json:"context_revision"`
	Working         bool             `json:"working"`
	LandingRunning  bool             `json:"landing_running"`
	ScratchState    string           `json:"scratch_state"`
	Target          *PromotionTarget `json:"target,omitempty"`
	AttemptState    string           `json:"attempt_state,omitempty"`
}
type PromotionTarget struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Head        uuid.UUID `json:"head,omitzero"`
	RestartFrom uuid.UUID `json:"restart_from,omitzero"`
}
type PromotionRequest struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Head        uuid.UUID `json:"head"`
	RestartFrom uuid.UUID `json:"restart_from,omitzero"`
	RequireIdle bool      `json:"require_idle,omitempty"`
}

type PromotionStatus struct {
	RequestID uuid.UUID `json:"request_id,omitzero"`
}
type PromotionCancel struct {
	RequestID uuid.UUID `json:"request_id"`
}

// PromotionResult reports admission or cancellation, not a landing promise.
type PromotionResult struct {
	RequestID       uuid.UUID     `json:"request_id"`
	Outcome         string        `json:"outcome"`
	ReceiptSequence uint64        `json:"receipt_sequence,omitempty"`
	EffectSequence  uint64        `json:"effect_sequence,omitempty"`
	View            PromotionView `json:"view"`
}

// PromotionView discloses check details only from a run released to its origin.
type PromotionView struct {
	RequestID       uuid.UUID             `json:"request_id"`
	State           string                `json:"state"`
	Phase           string                `json:"phase"`
	Reason          string                `json:"reason,omitempty"`
	Visibility      string                `json:"visibility"`
	WorkspaceID     uuid.UUID             `json:"workspace_id,omitzero"`
	ValidationID    uuid.UUID             `json:"validation_id,omitzero"`
	FailedRequestID uuid.UUID             `json:"failed_request_id,omitzero"`
	Checks          []ValidationCheckView `json:"checks,omitempty"`
	CheckStopping   bool                  `json:"check_stopping"`
	ThroughSequence uint64                `json:"through_sequence"`
}

// ValidationRequest selects an exact retained source, never caller-provided Git
// objects, grants or evidence. Core derives the whole required check set.
type ValidationRequest struct {
	WorkspaceID uuid.UUID         `json:"workspace_id"`
	Subject     ValidationSubject `json:"subject"`
}
type ValidationSubject struct {
	Kind          string    `json:"kind"`
	ObservationID uuid.UUID `json:"observation_id,omitzero"`
	RequestID     uuid.UUID `json:"request_id,omitzero"`
	GenerationID  uuid.UUID `json:"generation_id,omitzero"`
}
type ValidationStatus struct {
	ValidationID uuid.UUID `json:"validation_id"`
}
type ValidationCancel struct {
	ValidationID uuid.UUID `json:"validation_id"`
}
type ValidationReproduce struct {
	IncidentID              uuid.UUID `json:"incident_id"`
	ExpectedIncidentVersion int64     `json:"expected_incident_version"`
	Mode                    string    `json:"mode"`
}

// Sealed views contain identity, lifecycle and visibility only. In particular,
// they have no check names, verdicts, subjects, artifacts or diagnostic hashes.
type ValidationView struct {
	ValidationID uuid.UUID               `json:"validation_id"`
	State        string                  `json:"state"`
	Visibility   string                  `json:"visibility"`
	Reason       string                  `json:"reason,omitempty"`
	Gate         string                  `json:"gate,omitempty"`
	Checks       []ValidationCheckView   `json:"checks,omitempty"`
	NotLaunched  []string                `json:"not_launched,omitempty"`
	Incident     *ValidationIncidentView `json:"incident,omitempty"`
}
type ValidationIncidentView struct {
	IncidentID   uuid.UUID `json:"incident_id"`
	Version      int64     `json:"version"`
	FailureGrade string    `json:"failure_grade"`
}
type ValidationCheckView struct {
	CheckID       string                            `json:"check_id"`
	EnvironmentID string                            `json:"environment_id,omitempty"`
	Outcome       string                            `json:"outcome"`
	Reason        string                            `json:"reason,omitempty"`
	Nodes         []ledger.ValidationRequiredResult `json:"nodes,omitempty"`
	MoreNodes     int                               `json:"more_nodes,omitempty"`
	Execution     *CheckExecution                   `json:"execution,omitempty"`
}
type ValidationHookRefusal struct {
	HookID string `json:"hook_id"`
	Reason string `json:"reason"`
}

type CommandResult struct {
	CommandID       uuid.UUID `json:"command_id"`
	Outcome         string    `json:"outcome"`
	ReceiptSequence uint64    `json:"receipt_sequence,omitempty"`
	EffectSequence  uint64    `json:"effect_sequence,omitempty"`
	TurnID          uuid.UUID `json:"turn_id,omitzero"`
	Data            any       `json:"data,omitempty"`
}

// MutationView retains a launcher binding and its native witnesses even when
// the response is refused. Zero native sequences mean no witness was supplied.
type MutationView struct {
	RequestID             uuid.UUID `json:"request_id"`
	BindingSequence       uint64    `json:"binding_sequence"`
	State                 string    `json:"state"`
	Outcome               string    `json:"outcome,omitempty"`
	NativeReceiptSequence uint64    `json:"native_receipt_sequence,omitempty"`
	NativeEffectSequence  uint64    `json:"native_effect_sequence,omitempty"`
	TurnID                uuid.UUID `json:"turn_id,omitzero"`
}

// EligibilityView is the generic gate, separate from a turn's saved owner phase.
// FirstAction is omitted when the viewer cannot inspect its declared context.
type EligibilityView struct {
	State           string                  `json:"state"`
	Reason          string                  `json:"reason"`
	Version         int64                   `json:"version"`
	OperationID     uuid.UUID               `json:"operation_id,omitzero"`
	ThroughSequence uint64                  `json:"through_sequence"`
	FirstAction     *EligibilityFirstAction `json:"first_action,omitempty"`
}

type EligibilityFirstAction struct {
	Declaration           ledger.EligibilityFirstAction `json:"declaration"`
	Disposition           string                        `json:"disposition"`
	FirstAdmittedTurn     *ledger.EligibilityTurn       `json:"first_admitted_turn,omitempty"`
	FirstAdmittedSequence uint64                        `json:"first_admitted_sequence,omitempty"`
	NativeSequence        uint64                        `json:"native_sequence,omitempty"`
	BoundSequence         uint64                        `json:"bound_sequence,omitempty"`
	NativeEndingSequence  uint64                        `json:"native_ending_sequence,omitempty"`
}

type TurnView struct {
	TurnID         uuid.UUID                    `json:"turn_id"`
	State          string                       `json:"state"`
	Reason         string                       `json:"reason,omitempty"`
	ModelCalls     int64                        `json:"model_calls"`
	ToolDispatches int64                        `json:"tool_dispatches"`
	BoundSequence  uint64                       `json:"bound_sequence"`
	Result         *ledger.RuntimeTurnResult    `json:"result,omitempty"`
	OwnerVersion   int64                        `json:"owner_version"`
	OperationID    uuid.UUID                    `json:"operation_id,omitzero"`
	Generation     int64                        `json:"generation"`
	SavedPhase     string                       `json:"saved_phase,omitempty"`
	ResumeState    string                       `json:"resume_state,omitempty"`
	WaitReason     string                       `json:"wait_reason,omitempty"`
	Pending        []ledger.ContinuationPending `json:"pending,omitempty"`
	DeadlineUTCNS  int64                        `json:"deadline_utc_ns"`
	Eligibility    *EligibilityView             `json:"eligibility,omitempty"`
}

type ContextView struct {
	ContextID       uuid.UUID        `json:"context_id"`
	Revision        uint64           `json:"revision"`
	Turns           []TurnView       `json:"turns"`
	ThroughSequence uint64           `json:"through_sequence"`
	Eligibility     *EligibilityView `json:"eligibility,omitempty"`
	Service         *ServiceView     `json:"service,omitempty"`
}

// Snapshot is an authorized current head and latest endings at one ledger height.
type Snapshot struct {
	ThroughSequence uint64            `json:"through_sequence"`
	Contexts        []SnapshotContext `json:"contexts"`
}

type SnapshotContext struct {
	AgentID            uuid.UUID        `json:"agent_id"`
	ExecutionSessionID uuid.UUID        `json:"execution_session_id"`
	ContextID          uuid.UUID        `json:"context_id"`
	Title              string           `json:"title"`
	View               ContextView      `json:"view"`
	LastTurn           *SnapshotTurn    `json:"last_turn,omitempty"`
	Validations        []ValidationView `json:"validations"`
}

type SnapshotTurn struct {
	Sequence uint64                   `json:"sequence"`
	TurnID   uuid.UUID                `json:"turn_id"`
	Result   ledger.RuntimeTurnResult `json:"result"`
}

// TaskListChange joins the General-context record with the contexts of
// the recorded assignments. A replaced run has no current money figure.
type TaskListChange struct {
	Change           ledger.RuntimeTaskListChanged `json:"change"`
	TaskContextID    uuid.UUID                     `json:"task_context_id,omitzero"`
	RelatedContextID uuid.UUID                     `json:"related_context_id,omitzero"`
	RemainingMicros  string                        `json:"remaining_micros,omitempty"`
}

type Event struct {
	Sequence           uint64    `json:"sequence"`
	Type               string    `json:"type"`
	AgentID            uuid.UUID `json:"agent_id"`
	ExecutionSessionID uuid.UUID `json:"execution_session_id"`
	ContextID          uuid.UUID `json:"context_id"`
	TurnID             uuid.UUID `json:"turn_id"`
	OperationID        uuid.UUID `json:"operation_id"`
	WebSite            string    `json:"web_site,omitempty"` // Asked origin only, on web.read starts.
	Data               any       `json:"data"`
}
type EventPage struct {
	Events          []Event         `json:"events"`
	ThroughSequence uint64          `json:"through_sequence"`
	Wake            <-chan struct{} `json:"-"`
}

type TextSnapshot struct {
	Text               string            `json:"text"`
	DeltaHighWater     uint64            `json:"delta_high_water"`
	State              string            `json:"state"`
	FinalMessageObject *ledger.ObjectRef `json:"final_message_object,omitempty"`
}
type TextDelta struct {
	Index uint64 `json:"index"`
	Text  string `json:"text"`
}

// A subscription never drops a chunk silently: Err distinguishes normal
// completion, a closed view, a capture refusal and an overflow requiring attach.
type TextSubscription struct {
	Deltas <-chan TextDelta
	close  func()
	err    func() error
}

func NewTextSubscription(deltas <-chan TextDelta, close func(), terminalError func() error) *TextSubscription {
	return &TextSubscription{Deltas: deltas, close: close, err: terminalError}
}
func (s *TextSubscription) Close() {
	if s != nil && s.close != nil {
		s.close()
	}
}
func (s *TextSubscription) Err() error {
	if s == nil || s.err == nil {
		return ErrClosed
	}
	return s.err()
}

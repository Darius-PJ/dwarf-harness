// Package launcher defines the DRAFT owner-local colony-host wire protocol.
// This package is not frozen. DraftVersion numbers incompatible wire changes;
// additive operations, codes and optional fields do not by themselves bump it.
// The separate F7-30 ledger contract, including its meaning version, is not
// defined by or dependent on this draft. There are no draft golden files.
//
// Draft 6 adds two newest-first inspect.timeline views. An omitted view
// retains the forward technical stream. "details" includes bookkeeping;
// "plain" carries only historical display facts and counts omitted raw rows.
// A completed page may need a fresh forward scan through the original
// acknowledged height even with filters: O(history × pages), bounded retained
// history, no latency guarantee. A pending scan says nothing about omissions
// or the beginning of the selection. Neither view grants diagnostic access.
//
// # Framing and strict decoding
//
// A frame is uint32 big-endian payload length followed by exactly that many
// UTF-8 JSON bytes. ReadFrame refuses zero and lengths above MaxFrameBytes
// (1,048,576) before allocation. Only EOF before any length byte is a clean
// detach; partial headers and missing/partial bodies fail. WriteFrame finishes
// short writes and fails zero progress. There is no delimiter, padding or BOM.
//
// Decode accepts one object, rejects duplicate decoded keys recursively, null
// anywhere, trailing data, invalid UTF-8, unpaired surrogate escapes, depth
// above 32, unknown object members and missing required members. All numbers
// are exact nonnegative integers through MaxInt64; decimal/exponent spellings
// are refused without float coercion. UUIDs are canonical lowercase RFC 9562
// version 7; SHA-256 digests are lowercase 64-digit hex. Optional means absent,
// never null, a zero UUID or an empty identity stand-in. Explicit structs and
// their JSON tags define the field lists and writer order; no Go type name is
// sent. The tagged frozen payload is the sole opaque object exception: its
// consumer must validate it with the corresponding frozen ledger decoder.
//
// Encode and Decode are stateless codecs. A network reader must use Decoder,
// not Decode alone: Decoder checks the handshake, direction, connection ID,
// contiguous positive per-direction sequence, distinct live RPC IDs, response
// correlation and contiguous part ordinals. Protocol failures close its state.
// Unknown operations instead return RequestRefusal with the original RPCID and
// invalid_command; they consume that frame sequence, not the connection. The
// caller sends the refusal and retires it with SentResponse. No codec queues
// work, authenticates an OS peer, retransmits a request or cancels Core work.
//
// # Handshake and lifecycle
//
// Hello is {kind:"hello",versions:[DraftVersion],profile:"base",colony_id,
// connection_id}. The connection UUID is correlation, not authority. A server
// authenticates its native peer, validates the claimed colony against the
// lock-held colony, and only then sends Welcome and calls AcceptWelcome.
// Welcome is {kind:"welcome",version,profile,connection_id,host_id,colony_id,
// principal,state,lifecycle_revision,max_frame_bytes}. Principal is exactly
// {kind:"windows_logon",user_sid,authentication_id} or {kind:"unix_uid",uid}.
// Authentication ID is lowercase hex16; UID is uint32. These are the server's
// observations, never client claims. F7-30 stable retry identity ignores the
// Windows authentication ID; the transport's native checks remain separate.
// Refused is {kind:"refused",code}, with unauthorized, incompatible,
// wrong_colony, busy, protocol_error or unavailable, and ends the handshake.
//
// States/revisions are booting/1, recovering/2, ready/3, quiescing/4, stopped/5.
// host_id identifies one process incarnation. Its revision is not a durable
// colony revision. Host status includes startup from ready onwards, containing
// integrity_issues, pending_paid, unresumable_turns, conditions and
// credentials [{scope_id,provider,version,other_versions}]. Optional validation
// contains disabled? (validation_disabled or unsupported_platform), requests
// [{validation_id,state,reason}] (at most 32) and more?, a count of other rows.
// It is absent when enabled with no reconciled requests. Optional mid_turn
// contains disabled? (only checks_disabled), runs [{run_id,state,reason,
// directory?}] (at most 32), and nonnegative more?, a count of additional reports.
// A newly interrupted run may have two entries: interruption, then retention.
// Later startups repeat only retention while a directory remains.
// State and reason are tokens. Directory is the host-computed owner repair
// location, at most 32,767 bytes and without control characters. It is never
// reconstructed by the client. The condition tokens are process_unconfirmed,
// private_integrity, service_recovery_pending and previous_host_unclean, at
// most eight. No setting value, PID or secret is sent.
//
// # Post-welcome frames
//
// Every frame starts {version,connection_id,seq,kind,...}. Each direction starts
// seq at one, contiguous, without wrap. Request continues with rpc_id,
// operation,binding?,expected?,command_id?,arguments. RPC IDs are positive
// connection-local integers, distinct from durable UUID command IDs. Binding is
// {colony_id,agent_id,session_id,context_id}; expected is {kind,id,revision}.
// Presence and expected kinds are per-operation, not one global mutation gate.
// Response continues with rpc_id,code,part,last,result?,refusal?; part starts at
// zero. Refusal is {class,reason,name?}, only with a non-ok code. Class and reason
// are 1..64 bytes of [a-z0-9_]; name is at most 256 UTF-8 bytes. Only typed
// validation refusals and busy reasons supply this detail, never Error() text.
// host_state continues with host_id,state,lifecycle_revision,code?. text_delta
// continues with subscription_id,turn_id,index,text. text_end continues with
// subscription_id,code,cause?. The optional cause is
// {code,reason,name?,run_id?,check_name?}, with closed checks cause codes, bounded
// reason tokens and setting names, and canonical qualified check identities.
// It preserves the base code and is absent on a normal end; it never contains
// Error() text, output, a digest or a host path. Unknown frame kinds are protocol
// errors; unknown required codes/tags are incompatible.
//
// # Operation table
//
// LookupOperation exposes scope, command/expected requirements, accepted
// expected kinds and idempotency class. The source table also selects the
// concrete argument and result structs. It is extendable in later drafts:
// colony-owner operations may use a native receipt without an F7-30 bind.
// Here "owner" means colony_owner; "F7" means F7-30 bind;
// "RAM" means host-incarnation-only idempotency; "none" means no command
// identity. In particular, folder.forget drops copies and must not be replayed.
// "state" means native durable-state idempotency without a receipt or F7 bind.
//
//	operation          scope    command expected       idempotency
//	host.status        host     no      absent         none
//	host.watch         host     no      absent         none
//	host.shutdown      host     yes     host           RAM
//	session.list       host     no      absent         none
//	tools.list         owner    no      absent         none
//	tools.change       owner    yes     absent         native receipt
//	tools.preview      owner    no      absent         none
//	services.list      owner    no      absent         none
//	services.change    owner    yes     absent         native receipt
//	folder.changes     owner    no      absent         none
//	folder.restore     owner    yes     absent         native receipt
//	folder.forget      owner    no      absent         none
//	task_list.set      owner    yes     absent         native receipt
//	task_list.status   owner    no      absent         none
//	message.send       session  yes     context        F7
//	turn.cancel        session  yes     continuation   F7
//	promotion.prepare  session  no      absent         none
//	promotion.request  session  yes     context        F7
//	promotion.status   session  no      absent         none
//	promotion.cancel   session  yes     absent         state
//	turn.status        session  no      absent         none
//	context.status     session  no      absent         none
//	session.events     session  no      absent         none
//	session.snapshot   session  no      absent         none
//	session.wait       session  no      absent         none
//	text.attach        session  no      absent         none
//	text.close         session  no      absent         none
//	text.final         session  no      absent         none
//	service.status     session  no      absent         none
//	service.outages    session  no      absent         none
//	validation.request session  yes     absent         native receipt
//	validation.status  session  no      absent         none
//	validation.cancel  session  yes     absent         native receipt
//	validation.reproduce session yes     absent         native receipt
//
// Host-scoped calls require the authenticated principal from hello/welcome, not
// a session binding. Every session row requires its binding. session.list is
// computed from the host's current enabled set on each call, returning only
// configured rows the principal is authorized to see. It creates no context.
// Each row requires agent_name, the registered directory basename: 1 to 128
// ASCII letters, digits, underscores or hyphens, starting with a letter or
// digit. CON, PRN, AUX, NUL, COM1 through COM9 and LPT1 through LPT9 are
// excluded without regard to case. Names never replace the ID binding.
//
// unknown_holds and unknown_held_micros count held attempts and sum their
// maximum charges when the attempt has ended or its turn isn't running in
// this host. A normal call awaiting a result is not counted. quarantined_checks
// counts checks quarantined since this host started. Older folders and
// disabled checks are described in the startup report. Required health gives
// the same totals for origins outside the enabled set, pending check recovery
// count and checks_fault (empty, checks_recording_failed or check_state_unknown).
// Counts are nonnegative; micros are canonical decimal strings of at most
// 38 digits, "0" for no holds. Health covers the whole list on every page;
// use it once at the accepted head, never sum pages or retain a stale attempt.
// Row figures and health can both change without a new ledger record.
//
// The following argument/result table uses the explicit structs in types.go.
// With code=ok the listed result is required. Other refusal codes may omit the
// result; if present it has the same listed shape, except code=held on the
// three F7 mutations requires HeldResult {eligibility:EligibilityView,
// binding_sequence?}. A pre-bind held refusal writes no F7 record and omits the
// sequence. A held retry of an existing binding retains its actual sequence.
// Bound mutation results always have a positive, actual binding_sequence.
// A refused session.snapshot never carries a result or a partial success.
//
//	operation          arguments          result
//	host.status        HostStatus         HostStatusResult
//	host.watch         HostWatch          HostStatusResult
//	host.shutdown      HostShutdown       HostStatusResult
//	session.list       SessionList        SessionListResult
//	tools.list         ToolsList          ToolsListResult
//	tools.change       ToolsChange        ToolsChangeResult
//	tools.preview      ToolsPreview       ToolsPreviewResult
//	services.list      ServicesList       ServicesListResult
//	services.change    ServicesChange     ServicesChangeResult
//	folder.changes     FolderChanges      FolderChangesResult
//	folder.restore     FolderRestore      FolderRestoreResult
//	folder.forget      FolderForget       FolderForgetResult
//	task_list.set      TaskListSet        TaskListResult
//	task_list.status   TaskListStatus     TaskListResult
//	message.send       MessageSend        MutationResult or held:HeldResult
//	turn.cancel        TurnCancel         MutationResult or held:HeldResult
//	promotion.prepare  PromotionPrepare   PromotionPrepareResult
//	promotion.request  PromotionRequest   MutationResult or held:HeldResult
//	promotion.status   PromotionStatus    PromotionStatusResult
//	promotion.cancel   PromotionCancel    PromotionResult
//	turn.status        TurnStatus         TurnView
//	context.status     ContextStatus      ContextView
//	session.events     SessionEvents      EventPage
//	session.snapshot   SessionSnapshot    SnapshotPart
//	session.wait       SessionWait        EmptyResult
//	text.attach        TextAttach         TextSnapshotPart, then TextPart
//	text.close         TextClose          EmptyResult
//	text.final         TextFinal          TextPart
//	service.status     ServiceStatus      ServiceView
//	service.outages    ServiceOutages     ServiceOutagePage
//	validation.request ValidationRequest  ValidationView
//	validation.status  ValidationStatus   ValidationView
//	validation.cancel  ValidationCancel   ValidationView
//	validation.reproduce ValidationReproduce ValidationView
//
// tools.list and tools.change use the authenticated owner, never a session
// binding. The list covers registered agents, not just enabled sessions. It
// takes an optional agent name, limit 1..128, and on later pages the last
// agent ID and through_seq. Pages stop at whole-agent frame boundaries.
// A single agent too large to fit refuses too_large with reason agent_too_large
// and the agent name. A changed prefix refuses stale_page. An optional
// attempt names the original command and connection. For a lookup the host
// sends no agent rows or cursor. Only then does the result include
// attempt_state: applied for a recorded change, deciding for
// no receipt while the connection could still submit, not_applied otherwise.
//
// tools.change takes give or take and read, change, checks, tasks, finish,
// web, search, commands, folder_read or folder_change. Only the first three take a project. Folder
// rights take a path selector, omitted to take that right in every folder.
// The recorded identity and name are owner data in tools.list and tools.change.
// For web, Core parses the typed site. A selector of {all:true} means all
// public sites; giving it requires all_websites_confirmed, otherwise the
// outcome is confirmation_required. Omit the selector to take every web
// right. site_invalid may suggest a canonical site, never the page address.
// List rows give either site or all_public. Changes report sites_left and
// all_public_held (on a site take, whether public access still covers it).
// A search give may select a model; Core chooses the route. It returns
// provider, model, hold_micros, fee_micros and web coverage on a new give.
// search_route_missing, search_route_choice (with candidate models) and
// search_route_held change nothing. List rows name the provider and model.
// Only given and taken write receipts.
// A replay identifies the original effect, not current coverage or a new
// report of stopped checks. A lost reply is checked with tools.list.
//
// folder.changes lists up to 20 changes newest first. before_sequence is
// exclusive and through_seq pins the history. An attempt instead checks a
// lost folder.restore reply by original command and connection without
// resubmitting it. folder.restore names the original intent sequence and
// uses the owner command ID for its own intent. folder.forget drops kept
// copies, not history, and is never retried automatically.
// Command changes are grouped under their request sequence; command_sequence
// selects the individual files. Restoring the request reports counts, not one
// group receipt. Each file put back has its own ordinary restore record.
//
// On web.read, tool.started may include web_site, the requested origin only.
// web.refused replaces the generic result with a validated cause, an optional
// site and an optional HTTP status. Timeline and cause rows may carry the
// same notice. No page path, query or response text is projected here.
// On web.search, web.searched gives counts and up to three withheld origins;
// web.refused distinguishes unsent, charged and unresolved searches with
// sent, refusal and needed_micros. Inspection carries the same notices.
// Search groups and individual holds in inspect.spend have purpose search.
//
// folder.finished carries FolderNotice instead of the generic tool result
// when its objects are readable. Timeline and cause rows may carry the same
// facts without the root path. The last session.list page with window=true
// claims any startup folder decisions once; probes leave them for a window.
// The same claim covers command recovery and kept working copies.
// command.started and command.finished carry CommandNotice; inspection
// uses the request sequence for the command, including inspect.output with
// artifact command (the agent's untrusted streams, subject to the source veto).
//
// services.change connects by credential target, refreshes the catalogue
// or disconnects. services.list reads local state and resolves a lost reply
// by command and service identity. tools.preview returns a complete pinned
// give for tools.change, not permission. service.finished replaces a generic
// tool result; inspect.output artifact service takes that result's sequence
// and reads only the stored sanitized answer, subject to the source veto.
// The window startup claim also covers disabled service connections.
//
// task_list.set takes on (positive turns, duration in ns and allowance in
// micros), off, stop or resume. The native command receipt, not a launcher
// binding, fixes a recorded change. Clearing a live hold and cancelling an
// already stopped run's turn have no new list effect sequence. An upgrade
// notice refusal changes nothing; the same command may then carry notice_shown.
// task_list.status reports the current run and at most 32 unfinished tasks;
// it neither looks up a lost command nor arms the list.
// On status, off and stop, turn_running includes unended list work. If
// recovery_needed is also true, recovery must settle it, not a live turn.
//
// promotion.prepare returns a nonnegative context_revision, working and
// landing_running flags, and scratch_state none, one or several. Only one has
// a target: workspace_id and at most one of head or restart_from (neither for
// a first landing). All IDs here are UUIDv7. An optional attempt names the
// original request_id and connection_id; exactly then the result also has
// attempt_state admitted, deciding or not_admitted. A receipt wins; without
// one the result is deciding while the old connection might still submit.
//
// promotion.request's resolved/accepted result means admission, not a landing.
// Only PromotionRequest.head accepts the canonical all-zero ID as well as a
// UUIDv7. promotion.status returns the native ordered views, with checks and
// validation_id only when released; a sealed view can carry a coordinator reason.
// promotion.cancel is idempotent by durable request state and writes no receipt.
// Its accepted/too_late/applied outcomes mean cancelled/too_late/already_terminal;
// the result carries the same request ID as its view, never effect sequences.
//
// host.watch waits only when after_revision is current. host.shutdown requires
// the current host_id and ready revision, rejecting a prior incarnation. Its
// RAM claim acknowledges intent, not completed closure. It writes no F7 record:
// ticket 16's owner.stop(shutdown) records and the closed Store are its durable
// evidence. S2 implements those effects; this contract only states the class.
//
// SessionList has paired optional after_agent_id/after_context_id, limit 1..128
// and through_seq on subsequent pages. Rows are ordered by agent/context IDs;
// a changed through-sequence refuses stale_page rather than mixing snapshots.
// SessionEvents has after_seq and limit 1..128 and preserves whole commit page
// boundaries. Its token names one connection-local, one-use Wake; session.wait
// consumes it, and detach retires it. A new page for a binding replaces its
// previous unconsumed token. Wait only when through_seq equals the after_seq
// sent; a page that advanced means ask again at once. ServiceOutages retains
// the landed passive cursor/through_sequence binding, optional filter and
// 128-row cap. Authorization, page assembly, current-enabled-set lookup and
// token ownership are host duties.
// A future session.events cursor or one inside a commit returns cursor_gap,
// after the limit check; read, close and corruption failures keep their classes.
//
// SessionSnapshot has empty arguments. Every part is SnapshotPart
// {through_seq,contexts}, including an empty snapshot's single part. A context
// row is {agent_id,session_id,context_id,title,view:ContextView,last_turn?,
// validations:[ValidationView]}; last_turn is {sequence,turn_id,result}, with
// result a RecordPayload of runtime.turn_result version 1. The existing context
// and validation layouts are reused, including incident on released validations.
// Rows retain the bound agent and execution session, not a view's selection.
// The snapshot is passive and creates no receipt, token or acknowledgment.
//
// Part ordinals start at zero and are contiguous. All parts have one through_seq;
// every row's view has that height and its row's context_id. A last_turn has a
// positive sequence at or below through_seq and its turn_id matches the frozen
// decoded payload. Both ends refuse inconsistent heights, origins or payloads,
// and released-only members on sealed/obsolete validations. The host packs
// whole rows within MaxPageRows and MaxFrameBytes, checking all parts before
// sending any. An indivisible oversized row is too_large, with no snapshot or
// height returned. Other failures also return no height. A host without this
// operation returns invalid_command; there is no head-only fallback.
//
// MessageSend preserves turn_id, exact UTF-8 text and artifact order; the frozen
// meaning encoder normalizes only omitted artifacts to []. Artifact source
// sequences and byte counts are positive. TurnCancel uses its turn ID and the
// submitted continuation owner version, not a freshly substituted expectation.
// PromotionRequest retains workspace_id, head and optional restart_from.
// Optional require_idle refuses unfinished turn work or a live landing in
// this context. False or absent keeps ordinary admission. This precondition
// is outside both F7 meaning and native submission bytes; a resolved retry
// still returns its original result. F7 MutationResult states are bound,
// in_progress, admitted_unbound, recovery_pending and resolved. Only
// resolved has outcome: applied, accepted, too_late or interrupted. Native
// sequence members name actual committed witnesses; omission does not prove
// that no effect occurred.
//
// # Public projections and event table
//
// TurnView, ContextView, EligibilityView and the service types mirror the landed
// public Session fields explicitly. TurnView has no invented service field;
// ContextView includes the landed service view. Only native ledger payloads
// use RecordPayload {record_type,record_version:1,payload}. Tool output is an
// ObjectRef, not a tagged ledger record. Eligibility and service data are
// explicit structs of the already-authorized projections, never a raw envelope,
// credential, locator, private body or a record handed to a client to redact.
// Producers and consumers validate native payloads with their frozen codecs
// and originating IDs; producers additionally apply current disclosure authority.
//
// Event is {sequence,type,agent_id?,session_id?,context_id?,turn_id?,
// operation_id?,web_site?,data}. Origin presence is kind-specific, not zero-filled:
//
//	event                         data                          origin
//	turn.started                  runtime.turn_bound v1         full
//	tool.started                  runtime.tool_started v1       full
//	tool.finished                 runtime.tool_result v1        full
//	folder.finished               FolderNotice                  full
//	command.started               CommandNotice                 full
//	command.finished              CommandNotice                 full
//	service.finished              OnlineNotice                  full
//	web.refused                   WebNotice                     full
//	web.searched                  WebSearched                   full
//	tool.output                   ObjectRef                     full
//	usage                         runtime.paid_result v1        full
//	turn.finished/cancelled/failed runtime.turn_result v1        full
//	turn.yielded                  runtime.turn_result v1        full
//	task.completed                TaskBinding                   full
//	continue.changed              TaskListNotice                full
//	eligibility.changed           EligibilityView               full
//	service.changed               ServiceChanged                agent only
//	outage.joined                 ServiceChanged                agent only
//	outage.began/ended             OutageNotice                  none
//	validation.request_ended      ValidationView                full
//	validation.hook_refused       ValidationHookRefusal         full
//	checks.check_finished         ChecksNotice                  full
//	checks.ended                  ChecksNotice                  full
//	checks.refused                ChecksNotice                  full
//
// Full requires agent, session and context. Agent-only requires agent and
// forbids session/context; none forbids all three. Service/outage kinds also
// forbid turn_id. Native rows use RecordPayload except tool.output. The other
// rows use the explicit projected data type directly. ServiceChanged mirrors
// the landed service-agent change; OutageNotice mirrors the landed public
// incident notice, not a ServiceView substituted for either event. A member
// forbidden for a kind is refused even when the sender knows a valid UUID.
//
// ChecksNotice is {tool_id,outcome,resource_state?,cause,execution?}; its cause has the
// same content-free shape as TextEnd. The envelope supplies sequence, origin
// and turn. Check finishes and run endings derive only from durable facts;
// a pre-admission refusal supplies only the fixed correction metadata, never
// its result data or authorized-name list.
//
// ServiceCauseView omits outage_id when Core has no outage (including pending
// members) and first_source when Core has no member/source (an unsupported
// cause). A conversion maps that absent Core value to omission, not an empty
// source. Every real source retains the landed fields; present zero identities
// or an empty source are refused. No Core projection is changed by this draft.
//
// CheckExecution is a disclosed finish's {sandbox,host_build,
// diagnostic_sequence?}. The two stages are ran, not_run or unknown.
// An older validation finish has two empty stages, not evidence of a
// sandbox. Mid-turn has no stage fields on disk: passed or failed required
// tests establish sandbox ran, a failed build establishes host_build ran
// and sandbox not_run, otherwise sandbox is unknown. Unrecorded mid-turn
// compilation is empty. The optional sequence identifies recorded events
// or stderr, not authority to read them. ValidationCheckView and TimelineRow
// carry the same projection. Sealed rows never carry it.
//
// ValidationView mirrors the authorized native view field by field. Visibility
// is sealed, obsolete or released. Unless released, reason, gate, checks,
// not_launched and incident are forbidden: only validation_id, state and
// visibility remain. An incident carries incident_id, version and failure_grade.
// ValidationHookRefusal carries only hook_id and reason. Both event kinds carry
// operation_id when present. Validation mutations use their native command
// receipts, never an F7-30 binding or the wire's expected member.
// ValidationReproduce carries incident_id, expected_incident_version and mode
// (same_subject or adjacent). Its version expectation belongs to the incident.
//
// # Text, bounds and ownership
//
// TextSnapshotPart is part zero of an atomic text.attach result, with text,
// delta_high_water,state,final_message_object? and subscription_id iff the
// landed state is provisional (live). Later parts contain only text; Response
// supplies the ordinal. text.final uses TextPart throughout. ChunkText splits
// UTF-8 text at byte boundaries of at most 65,536, includes metadata once,
// checks full encoded frame overhead and completes with last=true. Queue all
// snapshot parts before forwarding later deltas. Native overflow or an index
// hole ends the subscription with reattach_required. Every other text_end code
// keeps its own meaning and does not request reattachment.
// Nontext records are indivisible: host page assembly uses whole records/rows
// and returns too_large when one indivisible result cannot fit.
//
// The host enforces 32 views and 128 combined RPC/wait/subscription/output
// resources per view. Decoder bounds its RPC map but cannot count host-owned
// handles; the host must enforce the combined limit. Transport deadlines,
// peer authentication, enabled-set replacement, five-second handshake and
// incomplete-frame/write guards, draining and native closure belong to the
// host. There is no idle-session shutdown, auto-retry or durable text cursor.
// Detaching a view releases its resources, not the host's work or colony Claim.
package launcher

// Package terminal is the plain standard-library line terminal on Core's
// session seam. It imports only internal/core/session, contract packages and
// the standard library; the executable composes it with Core. It uses
// buffered line input and scrollback output: no raw mode, terminal library,
// alternate screen or color.
//
// DecodeSettings reads the host's external, nonsecret settings: one strict
// UTF-8 JSON object of at most 1 MiB with schema 1, contexts and
// credential_bindings. Unknown members, null, duplicate members, string or
// fractional numbers and out-of-range values refuse with the member path and
// allowed form, never the value. A missing turn_policy member takes
// DefaultPolicy's testing value (16 model calls, 64 tool calls, 600,000 ms,
// 64 KiB arguments and results, 8 discovery entries, 4,096 search entries,
// 100 matches, 8 MiB live text); these are safety settings, not money,
// capability or measured fit. A context without task_binding must be titled
// "General work". Source locators stay with the host: WriteStartup and
// CredentialBinding's formatting print only scope, provider and versions.
// The host selects either these legacy settings or managed Core setup, never
// both. ConfiguredContext and Configuration convert only the view; no settings
// file is generated or imported, and managed starts need no --settings.
//
// Run serves the given Sessions. Config.Format is required. The executable
// defaults to Plain, even through a pipe. Plain names agents and contexts
// and groups live work into reports. Log (--terminal-format=log) keeps the
// technical lines for scripts. The choice belongs to this window, not Core.
// Both formats accept the same commands. In Plain, /help lists enabled
// choices; in Log it retains the inspection help. Text without a command
// sends message.send to the selected context with fresh command and turn
// IDs. /context takes an agent and context UUID pair or AGENT/TITLE.
// Agent names ignore case; the entire title after the first slash matches
// exactly. Duplicate titles get stable (1), (2), ... suffixes in context-ID
// order at the first listing; later duplicates take the next number. Names,
// aliases and IDs have no priority over each other; ambiguous selections
// send nothing.
// /service accepts an optional agent name or UUID.
//
// /tools [Agent] lists rights. /tools give Agent read|change folder PATH
// gives one folder right; /tools take Agent read|change folder [PATH] takes
// it away, in every folder if PATH is omitted. /changes [Agent] [before @N]
// lists folder changes by intent sequence. /restore @N puts back what that
// change replaced. /changes clear drops kept copies without changing files.
//
// /status, /final and /cancel take a turn UUID or AGENT/TITLE, defaulting
// to the selected context. Without a turn ID they bind the observed running
// turn at input, never a later selection or a recovery-pending turn. With no
// running turn /cancel refuses; /status and /final use the latest observed
// ending or, if none, request a snapshot and offer an explicit follow-up.
//
// /land [AGENT/TITLE] captures the context at input. The worker reads
// promotion.prepare once, refusing unfinished turns, live landings and
// anything but one working copy. Otherwise it sends one promotion.request
// with Core's workspace, head, restart_from, expected context revision and
// require_idle. That continuation runs before later commands. Admission
// is not a landing: a targeted promotion.status supplies the actual result.
// /land cancel [AGENT/TITLE] reads promotion.status and cancels only a sole
// pending or finalizing request. Several give numbered choices. /land cancel
// @N uses a landing message's own ID directly, even after selection changes.
// Only the returned cancellation outcome and view say what happened.
// The first check submission in a window explains offline execution and
// host compilation. The colony upgrade warning is separate. A result's
// location comes from its own finish, not this window's policy or a PID.
//
// /outages, /send <command JSON>, /reconnect, /shutdown and /quit also work.
// /send decodes one strict schema-1 command
// (DecodeCommand) whose JSON escapes carry multiline text and artifact
// references; nothing is shell-evaluated. It accepts expected only on
// message.send, turn.cancel and promotion.request, and passes it unchanged.
// The IPC client requires that expectation. Plain text and cancellation
// shorthand first read the current context revision or turn owner version
// once; no refused command is automatically refreshed or retried.
// Commands run one at a time in arrival order. Work is labelled by its
// origin, never the current selection: short [agent/context/turn] in Log,
// agent and title in Plain. Controls, ANSI and OSC sequences, lone carriage
// returns, format characters and invalid UTF-8 are escaped.
//
// /details [@N] shows the last report's or the numbered report's identities,
// including the current context revision when available, and a fresh unsent
// command ID for /send. /details on and /details off toggle automatic details
// without generating IDs or doing reads. The window keeps coordinates, not
// content, for 256 logical messages across reconnects. /context uses the
// report's binding, /timeline its agent (or all if absent), /cause its
// subject. /status, /final and /cancel require that the report
// be about the turn itself, not just one of its tools or calls.
// In Plain, /timeline [details] [@N|JSON] shows recent events newest first.
// Times are local; dates in filters still mean midnight UTC. Parts of one
// event share a window number on a page. A split gets another on /more.
// Adjacent identical check-withholding notices and older rights changes
// show a count. A group points to its newest check with an output selector,
// otherwise its newest landing lookup or its newest record.
// Automatic details never expand a timeline. The details flag includes
// bookkeeping and technical fields, not diagnostic authorization. Each page
// may scan through the original fixed height again, even with dates or an
// agent filter. /more continues the scan or goes back to older events.
// A command or service reference reads its bound output, never a different
// command with the same number. /restore still uses durable change numbers;
// a conflicting plain history number cannot submit a restore. Log retains
// the original ascending timeline and grammar.
// /output @N [diagnostic|events|stdout|stderr] reads the check's finish
// record. A disclosed finish can select its own recorded diagnostic directly.
// For an ambiguous landing, the worker first reads its failed attempts
// with Cause, using the failed request when one is supplied. /more continues
// an unfinished lookup; another inspection command replaces it. A single
// result selects its output only if nothing was withheld. Otherwise the
// view lists separate choices for the readable results. Bare /output uses
// the latest output selector from an inspection row. Neither a selection
// change nor a newer report can retarget the read. Explicit /details and inspection
// reads use the command worker; they do not prepare a later mutation or
// grant access to content. Diagnostic mode is connection-local.
// Plain prefixes each line of stored text with "output:" and treats CRLF
// across pages as a line break without changing source offsets or exports.
// Any other /command is refused locally.
// /final verifies turn.status and reads FinalText in the same worker job,
// using the turn's recorded origin when known, otherwise the selection. A
// wrong origin is refused, never relabelled; unfinished turns have no answer.
// These reads start no model call.
//
// Run owns one Connection at a time: its Sessions, transport, HostID, typed
// host status, list health and error mapping. Only Log reads the preformatted
// startup lines. Native callers can omit the transport
// callbacks and Reconnect. One worker survives connection replacements. Each
// connection's readers and final fetches carry a RAM-only epoch and context;
// old-epoch output is discarded. Leaving cancels that context, closes its
// Sessions and then closes its Client, without waiting for those readers.
// Once the host announces a stop, Plain skips closed or not-ready warnings
// from the event stream and its recovery snapshot. Only the final connection
// result distinguishes a clean stop from a lost connection.
//
// A lost connection is reported once. Queued commands weren't sent; an
// in-flight mutation's outcome is unknown. It retains its original command,
// turn and expected revision. Neither is replayed. Log uses host_connection_lost,
// not_sent and outcome_unknown. While disconnected only /details (local),
// /reconnect, /context, /quit and an interrupt act; other input is refused.
// /reconnect makes one dial-only attempt:
// failure keeps the current connection, success replaces it. The exact selection
// survives only if still enabled; otherwise selection_unavailable asks for an
// explicit /context. Recorded turn origins never follow selection changes.
//
// One /land attempt per context moves from preparing through queued and
// sent to unknown if the reply doesn't settle admission. A native Session
// reports admission directly (admitted); the launcher client reports the
// mutation's resolution (only resolved with accepted proves admission).
// Stale revision, command mismatch, invalid command, not ready, held and
// specific refusals settle non-admission. A bare unavailable reply or the
// reasons integration_unavailable and request_in_flight do not. A queued
// command dropped before sending leaves no attempt.
//
// On reconnect, including a host restart, the worker looks up each unknown
// request by its original command ID and ConnectionID. While unknown, a new
// /land or unnumbered /land cancel only looks; the worker ignores the fresh
// target in that reply. Only admitted or not_admitted clears the attempt.
// The original connection can keep it deciding until its workers end;
// uncertain appends may need a host restart. Connections without a launcher
// ConnectionID cannot do this lookup. Closing the window forgets attempts.
// A lost cancellation reply leaves the landing with the ordinary tracker.
//
// Attach takes one authorized Snapshot per agent. Plain lists the available
// contexts, selection and problems. The startup report describes recovery
// when the host started; the current session list supplies unknown-outcome
// holds, quarantines and check problems, including totals outside the enabled
// set. These are not per-turn charges. In Log each row prints
// its context, eligibility, service, active turns, latest result and validations.
// Last-result lines carry the full turn ID and source sequence, offer /final,
// and never replay old answer text automatically. A snapshot through_seq=H line
// precedes the event pump at H. Snapshot failures start no pump or head
// fallback. Log prints snapshot_failed or recovery_unavailable.
// Code maps wire failures before Describe, including client conversion failures.
// Cursors belong to the output runner, keyed by agent and execution session,
// and advance only after a page's events are applied, including empty pages.
// Only cursor_gap takes one recovery snapshot in the pump; a failed snapshot
// retains the last applied cursor. A failed snapshot, another error or a second
// gap before any page stops that stream; /reconnect attaches it again.
// Reconnect re-lists enabled sessions and resumes retained cursors, even under
// a new HostID; only a new agent/session key needs a snapshot. Log prints
// the host ID, a changed host's startup summary and resumed or snapshot lines.
// A passive status sweep covers tracked unfinished turns after reconnect and
// turns missing from recovery snapshots. A result settles the turn; a
// recovery_pending status removes it from the active set as unresumable without
// a final answer. These reads neither advance event cursors nor start model work.
//
// In Log and explicit /send replies, refused mutations carrying MutationView
// print their request ID, state,
// binding and available native sequences and turn ID under the request's
// origin. They are never described as applied; resolved successes keep the
// ordinary command line.
//
// /send promotion.request takes workspace_id, head and optional restart_from,
// with a context expectation. Only head permits the canonical all-zero UUID.
// Success prints admitted with request, receipt and effect identities, never
// accepted as a landing; an immediate promotion.status reads that request.
// /send promotion.status takes optional request_id; promotion.cancel requires
// it. Both omit expected. Cancel prints cancelled, too_late or already_terminal,
// and the resulting view, without receipt or effect sequences.
//
// Attach, reconnect and gap snapshots queue a no-ID promotion.status for every
// enabled context, showing live requests and the latest ended request. A page
// advance or fired Wake queues at most one pending sweep per context that has
// shown a live landing. In Plain a validation event also queues that read,
// even if another window requested the landing. A matching validation ID
// folds a passive ending into its landing result. A live unreleased landing
// can replace only a withheld notice. A failed read leaves unmatched results
// visible. No new event or timer is needed. A request
// formerly live but absent from a sweep is read by ID. A failed targeted
// read retains the request for the next attach or landing command. In Log
// changes in state, phase, reason, visibility or check_stopping print.
// Plain names failing tests and their checks, reports changes in the
// rendered state, and distinguishes LANDED, NOT LANDED,
// no change and an unconfirmed move of main. When a context has a live
// landing or a request awaiting a reply, another request's ending is marked
// as such. At opening, successful released endings with no checks are
// quiet unless an event names that validation. An unrelated check joining
// an opening read does not change that rule. Plain tracks an admission from
// its reply, even if a disconnect prevents the first status read. A lost
// /send reply has no admission lookup. Reconnect and gap sweeps normally
// repeat a report only if it changed. These reads do not start model work.
// A refused sweep stops that context's tracking until attach or a promotion
// command. Tracking and queue changes occur on the output runner only.
//
// Log promotion views print only fields Session supplies, including a coordinator
// reason when present on a sealed view. Released checks reuse validation's node
// rendering. Reasons use PromotionCauseFor's fixed cause and owner action,
// separate from host refusal codes, with existing validation advice or a fixed
// generic action for pass-through reasons. Without a reason, a live
// recovery_pending or requirements_refresh_required view prints its phase's
// owner action; other views derive no cause. Recovery advice never claims
// acceptance, and requirements_changed asks for cancellation, not unbuilt
// requirements refresh.
//
// Plain explains holds and first-action progress without listing identifiers.
// In Log, held sends show session.ErrEligibilityHeld's fixed class and the copied gate's
// state, reason, version, operation and through-sequence. The same gate appears
// at attachment, on /status <turn>, on context.status sent through /send, and on
// eligibility events. A redacted view shows only the fields Core supplied;
// terminal never reconstructs a missing declaration. An available first action
// shows its initial/permitted input and admission identities. When Disposition
// is supplied, it also shows available first-admitted identity and source sequences;
// Disposition, not retained Refusal metadata, controls admission-refusal display.
// Events have no derived disposition or sequences and print neither; status
// remains the source of those facts.
// Eligibility is separate from the saved phase/wait and recovery availability.
// Only the trusted owner's Core Service transitions set or release the gate;
// there is no terminal eligibility command or automatic resend on release.
//
// In Log, /service, /outages and their passive /send equivalents use the same bounded
// identifier formatting as WriteServiceStatus at startup. Lost service prints
// as service_loss, separately from eligibility and saved turn state. No service
// command sets state or sends work. Retained-source and recovery errors remain
// visible; full source provenance, object digests and cursors are not printed.
// Colony notices from every Session are deduplicated by NoticeID; joined members
// by (OutageID, AgentID, generation). Each refresh lists the full affected set at
// one head, passing Core's Next cursor back unchanged. A stale page restarts the
// listing at most twice; if the third attempt changes, its obtained rows print
// with a partial-list warning and an explicit /outages retry.
// Plain keeps healthy passive service reports quiet. An outage and the
// corresponding service change give one warning per affected agent and
// generation. Explicit reads still answer. A missing snapshot is never
// shown as healthy.
//
// Run takes one live subscription per active turn of every agent, not only the
// selection. Plain marks every physical line of agent text with "says:",
// treats CRLF as a line break and finishes a partial line at each tool start.
// Tool results show the requested path, not a claim about changed files.
// On a finished turn, the recorded answer is printed unless the raw text
// already shown ends with that exact nonempty answer before escaping or
// line splitting. An empty answer is reported. /final never suppresses it.
// The window times the turn from observed start to ending. Late starts
// and gaps make time and cost incomplete or unknown. A complete cost also
// requires a priced usage or no-charge result for every sent model call in
// the recorded count. Unknown results, corrections and bound violations
// prevent a complete total. Amounts still reserved are not charges.
// In Log provisional text prints as "live (provisional):" and is never the
// answer; after the recorded ending and the end of provisional text, a
// finished turn's durable answer prints as "final (durable):" from
// Session.FinalText. Each turnState counts live bytes by host incarnation,
// including a partial line that is flushed on loss or replacement. Reattach and
// same-host reconnect print only the suffix beyond that count. A shorter
// provisional snapshot prints live_reset; an ended turn's empty snapshot does
// not. A new HostID prints live_stream_lost for each tracked turn with live text
// and discards its buffer and count. Lost live text is never reconstructed from
// FinalText. A binding no longer enabled also loses its provisional buffer.
// Other typed ends stop with their cause, except ErrFinished and ErrClosed,
// which stay silent. Earlier-run turns remain unresumable; no resume is offered.
//
// Plain reports each mid-turn check. After a result for the same run it
// omits the generic closing line, not resource warnings or unusual endings.
// There is no second generic tool result. A refused start is not a failed test.
// In Log, checks notices print the bound context and turn, run and check IDs,
// outcome, reason and resource state with a fixed host-cause action. They never
// print the diagnostic body or native paths. A refusal before admission prints
// its fixed code and applicable setting name. A live quarantine asks for host
// restart while retaining the reservation; the startup quarantine and cleanup
// remedies remain distinct. A typed ChecksError on live completion, including
// the draft TextEnd cause from a detached host, prints the same cause before
// its unchanged underlying error class. No raw Error() text becomes a cause.
//
// An interrupt while the selected context has an active turn requests its
// cancellation; at an idle prompt it detaches. /quit, end of input or an idle
// interrupt first finishes the commands already read and the durable answers
// already being fetched (another interrupt skips that), then closes the current
// connection before waiting for readers and the worker. No exit path drains
// Core. Only /shutdown requests host shutdown and reports quiescing and stopped.
// Interactive end of input while a selected turn is active pauses reading until
// that turn ends. While disconnected, EOF and interrupts detach immediately and
// send no cancellation. Ending disconnected returns the connection error;
// successful reconnect clears it. A clean host stop ends the view.
//
// /send also accepts validation.request with arguments.workspace_id and a
// subject: {"kind":"observation","observation_id":...},
// {"kind":"generation","request_id":...,"generation_id":...}, or
// {"kind":"canonical"}. validation.status and validation.cancel take only
// arguments.validation_id. The closed selector forms reject extra members.
// /send validation.reproduce takes arguments.incident_id,
// arguments.expected_incident_version and arguments.mode (same_subject or
// adjacent), never expected. Released validation status lines include incident_id,
// incident_version and failure_grade when an incident exists.
// Request endings print without another status command; failed gates name the
// check, outcome, reason and at most eight failing required nodes. Hook refusals
// name the hook and reason. A released check ending lock_changed,
// runtime_mismatch, unittest_load_error, unittest_fixture_error,
// unittest_runner_error, output_truncated or unsupported_adapter prints its
// fixed next step. Sealed/obsolete views disclose no verdict, hash or test
// detail. Plain can point to the original agent's history for an owner read.
//
// Legacy settings may supply validation_capacity. All of lanes (1..4),
// queued_jobs, jobs_per_pair, materialized_bytes, output_bytes, memory_bytes,
// processes, cpu_units and per_job are required; per_job contains the five
// resource dimensions and may not exceed their aggregate budgets.
// incident_executions is optional. DecodeValidationCapacity adds no defaults,
// and malformed members report their path and allowed form, never their value.
// Missing capacity disables validation. Missing dependency seeds name their
// environment and the owner setup action, never a private filesystem path.
package terminal

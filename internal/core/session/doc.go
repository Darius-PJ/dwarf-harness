// Package session is the in-process value seam between Core and an owning
// host's views: agents implements Session, the terminal consumes it and the
// executable composes both. It is an internal Go interface, not a launcher
// protocol or frozen wire format, and it imports only the standard library and
// contract packages.
//
// The trusted host binds a Session to one registered agent and execution
// session; principal and origin are the host's, and a view's focus is never
// authority. A Command uses schema 1, a UUIDv7 command ID and a context of that
// agent and session, and carries exactly one value from the closed set:
// message.send with MessageSend, turn.cancel with TurnCancel, turn.status with
// TurnStatus, context.status with ContextStatus, promotion.prepare with
// PromotionPrepare, promotion.request with
// PromotionRequest, promotion.status with PromotionStatus, promotion.cancel with
// PromotionCancel, service.status with ServiceStatus or service.outages with
// ServiceOutages. The validation operations carry ValidationRequest,
// ValidationStatus, ValidationCancel or ValidationReproduce respectively.
// Any other pairing is refused before an effect.
//
// CommandResult carries only actual durable sequences: ReceiptSequence and
// EffectSequence name committed records, and queries carry none. Retrying a
// command ID with the same meaning returns its original sequences; a changed
// meaning is refused.
// Command.Expected optionally supplies the context revision for message.send
// and promotion.request or the continuation owner version for turn.cancel.
// PromotionRequest with RequireIdle requires the expected context revision.
// Otherwise omission preserves the in-process entrance. A supplied expectation
// is never replaced by a newly observed revision; native accepted retries win
// before current revision checks, and an ended cancellation is too_late.
// turn.cancel's accepted outcome means its stop was recorded, not that the
// turn has ended. too_late means a native ending already committed and writes
// nothing. TurnView exposes copied saved phase/wait, owner version, operation,
// generation, pending, deadline and effective counters; recovery_pending is
// current availability, not a rewritten saved phase. Current turn.inspect
// authority controls status disclosure.
// Same-ID message.send retrieval also requires current turn.inspect authority.
//
// promotion.prepare returns PromotionPrepareResult, not a reservation. It
// reports Working and LandingRunning separately, and a Target only for one
// open dedicated scratch. With an Attempt, Core reports admitted if it has
// the native receipt, deciding otherwise; the host alone can rule out the
// old connection and replace deciding with not_admitted. No attempt gives
// an empty AttemptState. No preparation takes an expectation.
//
// promotion.request returns PromotionResult: admitted means the immutable
// capture and native receipt committed, not that canonical was accepted.
// promotion.status returns []PromotionView. A zero RequestID selects this
// context's live requests plus its most recently ended request in admission
// order; a nonzero ID selects exactly one owned request. State is workspace's
// durable outcome; Phase describes preparation, validation, finalization or a
// current hold. CheckStopping can remain true after cancellation while the
// validation closes. Checks and diagnostic identities appear only when released;
// sealed and obsolete runs retain coarse lifecycle/visibility information.
// promotion.cancel returns PromotionResult without new receipt/effect sequences;
// cancelled, too_late and already_terminal are not new admissions. Closing a
// Session or cancelling a turn never cancels its admitted promotions.
//
// The launcher client returns MutationView in CommandResult.Data whenever the
// response carries a mutation binding: request ID, binding sequence, state,
// outcome, native receipt/effect sequences and turn ID. Zero native sequences
// mean absent witnesses. A non-ok response retains its error beside this data;
// it never becomes success because the projection looks resolved. An ok but
// unresolved projection retains the in_progress refusal. Held refusals still
// carry EligibilityView instead.
//
// A refused message.send can carry a copied EligibilityView in Data. Only
// ErrEligibilityHeld identifies the held refusal (outcome held); the presence
// of Data alone does not. ContextView and TurnView carry the same optional gate
// separately from the saved owner phase and wait. Display State, Reason,
// Version, OperationID and ThroughSequence as supplied, not an inferred stop
// or capacity wait. Context status can expose this gate without context.inspect;
// included turns still require turn.inspect. FirstAction is omitted unless
// its declared context is the queried context and context.inspect is current.
//
// In status and command results, FirstAction retains the initial/permitted
// bindings and first-admitted identity with their source sequences.
// Disposition is not_admitted, admission_refused, admitted_unbound, bound,
// terminal or unsupported. Only admission_refused uses
// the recorded turn_admission refusal as the current disposition; historical
// refusal metadata can survive a later admission. Post-bind waits and endings
// remain the turn's own state. The exact declared input may run under ordinary
// grants and budgets; completion does not release ordinary work. Eligibility
// changes belong to the trusted owner's Core Service seam, not Session commands.
// Inspection, attachment and reopening never start work; a refused input needs
// a new explicit submission after release.
//
// ServiceStatus defaults to the bound agent; the trusted owner may name another
// registered agent. ContextView includes the same passive service view at its
// through-sequence. ServiceOutages optionally filters by outage ID and returns
// flattened memberships at one current head. Its opaque After cursor binds the
// head, caller and filter; a changed binding or mismatched ThroughSequence
// returns ErrServicePageStale. These query values are not persisted formats.
// Recovery includes uncovered records, retained live sources and their error
// class. Known lost membership takes precedence over unsupported causes.
//
// Session.Snapshot(ctx) returns Snapshot, with SnapshotContext and SnapshotTurn
// as internal values, not ledger payloads. The native snapshot captures
// one fixed ThroughSequence and one row per enabled context of the bound agent
// and execution session, ordered by context ID. Each row has its title,
// ContextView, latest ended turn, every non-ended validation and the ended
// validation with the greatest request sequence. Turns are ordered by bound
// sequence then turn ID, excluding committed results at the captured height.
// Current turn.inspect is required for turn rows and the latest result; denial
// keeps the safe context row. Validation views retain their existing released,
// sealed and obsolete disclosure rules. No private text, tool arguments,
// provider metadata or raw envelopes are returned. The snapshot writes nothing.
// Context status captures revision, turns, eligibility and service in one
// prepared phase at its ThroughSequence. A failed snapshot returns no height;
// a successful snapshot hands off to Since at that unchanged height.
//
// Since pages the committed records of the view's agent and session after a
// cursor, at most 128 events and 1 MiB per page. A future cursor or a cursor
// inside a commit returns ErrCursorGap, distinct from invalid arguments.
// Limit validation comes first; real read, close and corruption failures keep
// their own classes. Wake closes at the next runtime change, so a reader waits
// without polling. Identity fields come from
// the recorded effect, never from the view. Event types are turn.started,
// tool.started, tool.finished, tool.output (a result-object reference, never
// result bytes), usage, and turn.finished, turn.cancelled or turn.failed;
// eligibility.changed carries the recorded gate and declaration under the same
// current disclosure rules as status. It has no derived first-action facts:
// Disposition is empty, the four source sequences are zero and FirstAdmittedTurn
// is nil. Query status for those facts. Sequence is the source record's own
// sequence.
// F3-91 is the exception to the envelope filter: every bound Session surfaces
// outage.began/ended notices and outage.joined for a newly lost member of an
// existing incident. Only the member's bound agent receives service.changed.
// NoticeID and (OutageID, AgentID, generation) identify cross-session duplicates.
//
// LiveText returns a provisional snapshot and a subscription attached at the
// same delta high-water. Deltas are decoded answer text only, never reasoning,
// tool arguments or provider metadata. A subscription that falls behind closes
// with ErrReattachRequired instead of dropping text, a closed view's
// subscriptions end with ErrClosed and a recorded turn ending ends them with
// ErrFinished; an implementation error ends them when the turn's live limit is
// exceeded or its ending cannot be recorded. Once a turn has ended, LiveText
// returns its outcome and durable final-message reference, never the
// provisional text. FinalText returns the durable answer text of a finished
// turn of the view's own agent and session; every other turn, including an
// unended or unfinished one, is refused alike. Closing a Session detaches its
// views; it neither cancels turns nor stops Core.
//
// The seam has been exercised in process, by the terminal and tests against
// loopback providers, and by one owner-authorized live OpenAI drill (one tool
// turn; gpt-6-luna; two calls; one tool); no live Anthropic call has gone
// through it.
package session

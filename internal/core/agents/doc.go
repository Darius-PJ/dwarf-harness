// Package agents owns Core's identities, private state, scoped authority, tasks
// and work projections. The ledger selects state; directory contents
// and mutable Markdown never select a revision or confer authority.
//
// # Host trust and lifecycle
//
// Service methods are trusted owner or host entrances. BindAgent fixes a
// registered agent, its session and context for an Agent entrance; possession
// of either handle is not authentication. Agent operations cannot replace
// their origin or actor, and check current authority rather than inheriting
// owner access. Unknown or mismatched bindings return ErrNotBound. Owner
// commands refuse a supplied authority GrantID before identity or state lookup.
// Admission, dispatch and ending methods record decisions only: this package
// runs no file tool, process, provider, scheduler, promotion or repair command.
//
// The host opens one Service for the colony store and keeps that store alive
// until Service.Close has drained active calls. Close fences new calls with
// ErrClosed and waits for in-flight work, including committed materialization.
// It does not close the shared ledgerstore.Store. After an uncertain store write,
// the incarnation is poisoned: subsequent operations return ErrPoisoned. Close
// it, recover or reopen the store, and open a new Service; do not reuse a Service
// across store recovery. Multiple live Services for the same colony are not a
// supported coordination mechanism.
//
// Open consumes complete committed groups, including intervening workspace
// records, and reconstructs identities, private heads, scratch state, grants,
// tasks, capacity, usage, occupied work and review request slots. F3-10, F3-11,
// F3-12 and F3-15 are decoded as distinct families before applying private
// changes to the same scope head.
// Initial replay uses checked Reader closure: Open and OpenPaid return actual
// replay-close failures, including at EOF or segment transitions, possibly
// joined with a read or reducer error. Normal EOF alone remains success.
// Open verifies ledger-selected objects and inspects materializations. It reads
// no clock, appends no record and dispatches no work. Reconciliation.PendingWork
// reports unreleased admissions as recovery_pending without inferring an
// outcome or releasing their holds; Reconciliation.PendingLoops reports
// unmatched F3-15 turn bindings and tool starts the same way, as metadata only.
// The reserved core/state.json path is neither read nor written, and directory
// contents confer no identity.
//
// The trusted host's SubmitLauncher uses frozen F7-30 meanings and a native
// owner principal, never draft wire types. A conditional three-record binding
// reserves the external request and message admission IDs without storing
// input text or adding another UUID database. Native planners and replay reject
// consumption outside the promised operation, origin and turn. Context CAS is
// repeated at turn admission; cancellation CAS runs under the context gate.
// Same-ID retries compare immutable meaning and stable owner identity first.
// LauncherRequestStatus derives bound, admitted_unbound and resolved states
// from the binding and native witnesses; it never executes or reconciles work.
// Only an explicit identical, authoritatively unadmitted retry can dispatch.
// LauncherSessions exposes the enabled owner views at one accepted head.
//
// # Transitions and receipts
//
// RegisterAgent creates one agent/session and its general context. CreateContext
// creates a colony-unique work context without importing another context's
// private state. Agent directories use the registered basename; context paths
// use full UUIDs. Owned path components must be real directories or regular
// files, not links. These checks protect against unsafe entries, not hostile
// same-user races outside the trusted host boundary.
//
// WritePrivate changes an agent scope (instructions and memory) or a context
// scope (memory, handoff, transcript and continuation). Bytes are opaque and
// exact. Transcript append adds one nonempty occurrence; equal chunks in two
// revisions remain two occurrences. Continuation may be replaced or cleared.
// Each scope has its own revision. ExpectedVersion is checked under the service
// lock immediately before Submit; RevisionError reports expected and current.
// Concurrent preparation is bounded by Limits.MaxConcurrentWrites; BusyError
// is a refusal, not a durable pending state. Default producer bounds are 1 MiB
// per object and 4 MiB per operation. Lower runtime limits do not invalidate
// history. The separate hard object-storage support ceiling is 1 MiB in both
// private families; history above that ceiling remains unsupported.
// Limits' amount ceilings are positive. MaxDelegationDepth and
// MaxTaskDependencies alone may be zero: shape ceilings forbidding delegation
// or dependencies. MaxScopedBytes defaults to 4 MiB and MaxSelectedObjects to
// 64; these guard new scoped operations, not matched historical requests.
//
// Objects are written to an owning-directory temporary file, flushed, closed
// and durably renamed before the single ledger commit. An existing addressed
// object must match its size and digest and is never overwritten. Successfully
// flushed directory identities are remembered only by the Service instance;
// failed flushes are not remembered. Owner registration, context creation and
// private writes submit six-, four- and three-record groups respectively.
// Agent private writes submit a four-record scoped group, with agent command
// and receipt provenance and a core private revision on the same shared head.
// Markdown completion and its whole availability projection precede a
// successful acknowledgement from either entrance.
// After Submit succeeds, caller cancellation cannot undo the commit or abandon
// its completion. Refusals before Submit consume no command ID; published but
// unreferenced objects remain unselected.
//
// Receipt is the immutable applied result, not a claim of current availability.
// The schema-1 canonical submission form and F3-10 records are frozen producer
// rules. Same-ID, same-digest retries return the original receipt, including
// after restart, before CAS, integrity and capacity checks; a different digest
// returns ErrCommandMismatch. CommandStatus requires the receipt's own binding,
// command ID and submission digest. It returns ErrUnavailable for an absent
// private receipt. Cold receipt lookups and historical reads scan ledger history;
// bounded receipt metadata reuse does not change receipt matching or authority.
// A matched private-write retry waits for the same scope's in-flight completion,
// without holding the service lock, reserving bytes, charging, inspecting or
// materializing again. Cancellation ends that wait, not the committed fact;
// receipt-only status remains available. A failed completion does not erase
// its historical receipt.
// New private writes and turn admissions freshly verify selected objects and
// Markdown. One checksummed last-materialized digest per Markdown slot can prove
// historical membership, not health; unmatched regular bytes fall back to a same-slot
// history scan. Exact current-prefix/revision non-transcript selections use
// current heads, retaining each head's own revision and sequence. Historical
// selections and transcript pages still scan occurrence history.
// Open performs ordinary complete-group reduction and one global historical
// object/materialization traversal across scopes, then freshly verifies current
// objects and files for completion. These are two outer streaming passes, not
// exactly two physical ledger reads: cold reducer lookups and changed-file
// membership fallbacks can still read history.
// No constant-latency or product-capacity claim follows from storage-only
// measurements.
//
// # Generic eligibility
//
// F3-90 records an agent-wide gate independently of grants, capacity, task facts
// and F3-16 continuation owners. Registered agents start eligible at version zero.
// Only the trusted owner's Service seam exposes HoldOrdinaryWork,
// RequireFirstAction, DeclareNextFirstAction and ReleaseEligibility; no Agent,
// model tool or terminal command sets this gate. The transitions use the target's
// registered session/general origin and compare version and operation identity.
// Same-command retries return their original receipt before transition guards.
// A release authorizes no grant, reserves no work and replays no refused request.
//
// Ordinary holds fence new native turns, task starts by the assignee, local/paid
// admissions and dispatch intents, tool starts and atomic effects. Existing
// results, endings, settlements, owner transitions and administrative/read
// operations remain available, and preserve exact financial exposure.
// Runtime eligibility is a derived scheduling flag, never a capacity wait,
// stop reason, cancellation or replacement owner phase. Held session sends
// return outcome held and session.ErrEligibilityHeld with a copied,
// disclosure-filtered session.EligibilityView, without consuming a command/turn.
// Starts refused before release must be explicitly submitted again.
//
// RequireFirstAction and DeclareNextFirstAction derive the initial/next input
// digest from the owner's typed Session request, never a caller privilege flag.
// An unused start/admission ID cannot equal the declaring owner command: that
// commit would consume the ID needed by the later Session/native admission.
// The digest is compact UTF-8 JSON, without a newline: ordered schema=1, origin,
// command_id, turn_id, text, artifacts, and optional task_binding. Origin and
// nested references retain ledger field order; nil artifacts alone becomes [].
// Text is unchanged, JSON controls and U+2028/U+2029 are escaped, and HTML is not.
// It is not owner_input or a rendered prompt. Live Session start and bound
// retries use the same helper; replay checks the binding's ledger identity
// without recomputing this digest from private objects. Raw native admission
// permits the declared tuple but cannot dispatch paid/local work before its
// matching loop.bind. ReconcileAdmissions ends an unbound native admission as
// interrupted; the owner continues the action with DeclareNextFirstAction,
// not by re-admitting the consumed identity.
// Scoped execution distinguishes a new native commit from its receipt retry:
// two callers may classify before either commits. A receipt follower is
// unavailable until bound, then compares and returns the original binding
// under current turn.inspect authority, without rendering, initializing or
// ending the other caller's native turn. A later eligibility hold does not
// replace that receipt, but still governs the live turn's next dispatch.
//
// Definite pre-native admission refusals are observations, not release or work;
// a stale observation loses to release, next declaration or native admission.
// A failure to commit the refusal is returned ahead of the original admission
// error; a stale or duplicate observation leaves that original error intact.
// Cold directory selectors are used only for administrative first_next freshness
// against recorded declarations (like receipt lookup), never admission/dispatch.
// Their coverage/generation validation and authoritative fallback are identical
// in owner preflight and replay. First-turn completion still requires release.
// Owner status returns the full declaration. Agent/session inspection discloses
// it only in its declared context with current context.inspect authority;
// eligibility remains separate from saved continuation phase and wait reason.
// Session context.status exposes state, reason, version and operation without
// requiring context.inspect, but omits FirstAction without current inspection
// of its declared context. Each included turn still needs turn.inspect.
// Revision, turns, eligibility, service and ThroughSequence are captured in one
// prepared history phase; a listed turn's status failure still fails the query.
// On status views, FirstAction's Disposition is authoritative for display:
// not_admitted, admission_refused, admitted_unbound, bound, terminal or
// unsupported. A retained historical Refusal does not override a later native
// admission or binding. Since eligibility events carry the recorded gate and
// declaration under the same current disclosure rules, but no derived
// first-action facts: Disposition is empty, the four source sequences are zero
// and FirstAdmittedTurn is nil. Status remains the source of those facts.
// A live idle held turn can retain model_pending/tool_pending and its pending
// entry, not only ready. Inert recovered turns remain recovery_pending, never
// the live eligibility_held overlay; no status or release enqueues them.
//
// # Service availability
//
// F3-91 is an observation projection, not another execution or eligibility gate.
// ServiceStatus aggregates an agent's known lost, pending and unsupported causes;
// ServiceOutages pages incident memberships and stable notice identities at one
// caller/filter/frontier, including an optional outage filter, and
// ServiceStatusSnapshot takes the same-head aggregate. A known lost membership
// wins over unsupported causes. Recovery exposes retained live-source count and
// serviceError as well as uncovered sources. These queries are passive. Service
// records change no grants, authority, native work, task facts, continuation
// owner, scheduler slots, capacity or money. They notify Since readers without
// rescheduling or cancelling native work.
//
// Session exposes service.status/service.outages and ContextView.Service.
// Outage cursors bind the current head, caller and full filter; changing any
// returns ErrServicePageStale. Every bound session receives colony begin/end
// notices and lost-member joins on an existing incident, while service.changed
// reaches only its member agent. Other events retain the agent/session envelope
// filter. Hosts deduplicate colony events by their durable notice or member IDs.
//
// The service family is decoded beside the eight-family decoder, before private
// envelope checks. Its empty envelope belongs to Core, and its command participates
// in the shared schema-1-through-9 directory. Every decode/group error fails Open.
// Live submission and replay use the same pure transition planner. An accepted
// observation E reserves CauseKey -> CauseID before any cause-state K is written,
// so concurrent first observations cannot create competing identities.
//
// A member generation keeps its creating first_source and its checked 120-second
// due time. Repeated refusal of an already pending or lost generation returns its
// original receipt and appends nothing. Semantic retries also append nothing after
// restoration or incident end. An owner cancel is not a withdrawal: a parked turn
// is still live demand. A cleared pending member withdraws through its own
// demand_withdrawn E, naming the clearing K's sequence and repeating that clear's
// reason, timestamp, clock-held flag, money witness and execution proof.
//
// Withdrawal means clearance before expiry is applied, with a timing distinction.
// For provider, integrity and process causes, a clearing sample before due
// withdraws pending members; a sample at or after due expires them first, then
// clears K. This includes a clear carried by another member's restoration.
// Recording a late clear before the timer runs cannot erase that loss. A clear
// never restores a lost member. A success captured before the member's onset may
// clear its cause but cannot restore it.
//
// Money has exactly two budget_available clear sources: the expiry book recheck
// and a succeeding call's admission. Either withdraws a still-pending money
// member even after due; neither restores one whose exhausted-book expiry has
// already committed. Availability means occupied < ceiling for a finite scope,
// or an enabled unlimited scope. An exhausted finite scope has occupied >=
// ceiling. Unknown exposure remains held across UTC period changes.
//
// The admission witness is the cause scope's book immediately before the named
// RuntimePaidReserved group, not the book after that reservation. source_sequence
// names the admission, observed_through includes it, and spend_sequence identifies
// the spend configuration it used. Thus an admission using the last remaining
// amount can clear, whereas a zero quote admitted at the ceiling proves no clear.
// Replay checks the book, period, predicate and sequences from native ledger
// metadata, never from a paid object.
//
// The timer's money recheck instead uses the book at the expiry frontier and that
// expiry's own sample. Its clear source has kind cause_clear, reason
// budget_available, source_sequence = money.spend_sequence, and no origin or turn.
// It carries the sampled observed_utc_ns and clock_held. For a shared money cause,
// the smallest pending agent UUID attributes this E deterministically; attribution
// is not a claim that the cause belongs only to that agent.
//
// The service clock calls reviewClock and respects the accepted event/sample
// floor. A backward sample holds at that floor with clock_held=true without raising
// reviewSample; the paid dispatch clock's refusal rule is unchanged. Pure planning
// and Open never sample. The worker resamples and revalidates condition, membership,
// evidence and the book after each cold read or moved-tail retry. A grace_expiry
// source gets a fresh UUIDv7 distinct from its command and names no E.
//
// Completion requires the member's own successful call, both a frontier including
// its onset and a sample strictly after onset. The selected permit must exactly
// match its immutable service_completion object and the current cause version and
// member generation. Stale permits are covered without retargeting another member
// or generation; blocked permits do nothing. Credential replacement requires the
// owner's native bind to retire the refused version and the successful call to
// use the replacement at the required scope. A parallel binding is insufficient.
// all_work_moved requires the complete captured workset witness and zero remaining
// failed work; it restores the member without clearing the old provider scope.
// Cleared/execution_clear permits name the current clearing K. Permit validation
// is centralized in checkServicePermit.
//
// E is independent of financial recording. ReconcileServiceEvidence drains these
// sources in order, loading service_completion metadata outside Service.mu and
// never reopening a paid object. source_through names the receipt of the newest
// fully applied source group in the covered E prefix, not an arbitrary ledger
// frontier. A multi-cause completion is not covered after just its first member.
// Ignored observations advance the process-local cursor without a no-op append;
// the next real receipt persists that coverage.
// Replay accepts conservative coverage below its computed cursor only at zero or
// an earlier E group's last sequence: metadata repair may have advanced that
// cursor since the writer ran. Above the local cursor, recorded coverage may pass
// only observations that are unverifiable (unreadable metadata or unsupported);
// it cannot pass any verifiable observation with an incomplete applicable action.
//
// Open may read immutable completion metadata to validate recorded selected
// permits, but starts no clock, append or worker. A missing or corrupt object is
// an integrity issue, not a new Open failure. Recorded transitions are retained;
// the affected cause/member is unverifiable and reported unsupported, not healthy,
// lost or restored. Reconcile reloads metadata outside Service.mu and validates
// every recorded selected permit and coverage claim before removing the issue.
// An uncovered E with unavailable metadata remains a recovery condition. Later
// independent sources still drain, while coverage stays before the hole.
//
// Valid unfamiliar tokens likewise remain readable but unsupported, as with
// F3-16 owners. They grant no healthy/lost/restored interpretation, timer, K/M/N
// transition or money release. A new submission targeting such a cause/member
// returns ErrUnavailable without appending, including a successful-call E whose
// captured permit set names an unsupported member. Known commands are matched
// before either drain or dynamic checks: an exact retry returns its original
// receipt without a write or a retained integrity error, while changed content
// returns ErrCommandMismatch.
//
// EnableTurnLoop validates its existing options and context-integrity gates,
// catches up through the unlocked-history protocol, then revalidates before
// installing the loop and its single heap/timer worker. Service-only integrity
// issues and definite service append failures are retained in ServiceStatus and
// reconciliation, retried at the next drain, and do not prevent an otherwise
// valid loop from enabling. Uncertain/poisoning writes still make Service unusable.
// Captured positive evidence holds affected overdue timers until it resolves;
// unaffected causes remain armable. Native context-integrity, invalid-option and
// command-mismatch refusals are unchanged. The worker uses monotonic waits and
// never holds its control channel while entering Service. Close cancels and joins
// it before the existing runtime teardown.
//
// Live evidence. DispatchPaid gives its handle a process-local service token
// only after the capture gate passes: provider_response for a classified
// provider failure or a qualifying completion, transport for a request that
// reached no response headers. Caller cancellation, Service close, the local
// DispatchTimeout, a gate or observer refusal and a substituted capture clear
// it, as does the tokenless recovery publish path. RecordPaidObservation with
// a token records E before the financial group: a failure E diagnosed by
// providers.DiagnoseServiceFailure, or a successful_call E whose completion
// object is published under the context gate from a permit snapshot taken
// under Service.mu. At E time the snapshot is revalidated after the drain; a
// stale snapshot is not submitted. TrustedEvidence never carries a token and
// never writes E. E changes no native result, hold or charge.
//
// A definite E append failure keeps the live source in serviceRetained for
// this incarnation only; ReconcileServiceEvidence retries it before anything
// else and drops a source the ledger can no longer accept. A new incarnation
// has no retained source and never derives one from the financial record.
//
// Money demand is a budget_exposure refusal at admission or dispatch whose
// mandatory colony or agent scope is exhausted, or whose credential scope is
// exhausted under an enabled exhaustive registry. occupied+quote > ceiling
// alone, task and grant ceilings are no cause. One refusal records the first
// qualifying scope in admission order whose cause has no open member for the
// agent. A scope below its ceiling in the current book, or whose member is
// already pending or lost, costs no history read and no clock sample. A
// successful admission records budget_available. A credential-scope clear
// restates its activating refusal's workset (the agent's enabled loop bindings
// and admitted, undispatched attempts), digested as SHA-256 over the sorted
// compact JSON items. At due a disabled or unconfigured money scope is
// unavailable: its member expires.
//
// Integrity demand is an IntegrityIssue refusing the agent's own live work: a
// refused turn admission, a private effect whose command ID is a running loop
// turn's tool effect ID, or a loop boundary stop naming the issue (its
// source_sequence is the bound sequence). Owner and handle-only writes,
// inspection, clock or history failures and issue-free stops are not demand.
// Only a reports reconcile writes integrity_verified, for a named scope this
// incarnation's Open found without issue; a same-incarnation repair does not.
//
// Process demand is a bound turn's live workspace call (finish commit,
// merge-back, the file tool's three workspace calls) whose error
// workspace.ClassifyExecutionFailure reports blocked, recorded only where
// ProcessProofSupported. There the refusal sets serviceProcessBlocked, which
// blocks execution permits for the rest of the incarnation; elsewhere no
// barrier is set, since no process cause can exist. process_closed comes only
// from the first ServiceHostReports.ProcessClosures entry, with its RunID and
// Proof, and never after this incarnation classified a refusal. Neither clear
// restores.
//
// A refusal or cause_clear E that can no longer change membership (a repeat,
// or one older than the generation or cause version it meets) is done
// without an append. The timer arms from a raw reviewClock sample, skips due
// members whose evidence is held, and continues past members whose expiry
// fails at the same wake; those stall until the next wake. A poisoned or
// closing Service expires nothing, so the timer then waits for a wake or
// Close. While the service clock holds at its floor, a completion's sample may
// not be strictly after onset, and such a call restores nothing.
//
// # Scoped authority, tasks and accounting
//
// A scoped mutation uses one selected owner-rooted grant and its complete
// current chain, never a union of grants. Delegation attenuates operations,
// resources, recipients, ceilings, lifetime and task-generation binding.
// Hierarchy gives no implicit authority. Revocation and reassignment fence old
// authority; an unfamiliar lifetime grants nothing.
//
// ChangeToolRights gives an owner root to all current and future contexts
// of one registered agent. It covers the caller's own workspace, currently
// assigned task, a given folder, websites or sandboxed commands. The root
// cannot delegate and adds no ceiling of its own. Taking a right masks
// operations by grant ID through every chain;
// it changes neither the issued definition nor prior usage or reservations.
// It affects subsequent calls, dispatch and disclosure, including in a
// running turn. A completed effect keeps its receipt even if disclosure is
// then denied. The first change writes a version 2 grant effect: a consumer
// that understands only version 1 must stop before doing work. Unsupported
// vocabulary also stops replay, with the effect judged before its receipt.
// ListToolRights reports current holdings and optional command presence
// at a single prefix, not readiness to run.
//
// A web grant covers one exact origin or, after confirmation, all public
// websites. A passive GET uses no local units and holds no Core lock during
// network I/O. Core checks authority before start, at each hop and before
// disclosure. The result marks the website's text as untrusted. A request
// already sent cannot be recalled; an interrupted read is never retried.
// HTML pages yield plain text, including link addresses, without following links.
//
// An ordinary folder is identified by its resolved path, volume and file ID.
// The folder table outlives grants. Takes match recorded paths without opening
// them. Reads and searches are passive: no workspace, scratch or local units.
// Core checks the folder grant before start and disclosure. Native inspection
// and access run outside Core locks, with current repository exclusions.
// A folder change holds the colony's change slot, not Service.mu, during file
// work. It keeps nonempty earlier content for rewrites and deletions, records
// an intent, applies at most once, then records the outcome. The tool receipt
// names that result; command retries consult history before touching a file.
// At startup open intents are decided by observation, never by reapplying.
// Owners can put back one change when the current state still permits it.
// The restore is itself a change; clearing copies leaves the ledger intact.
//
// Commands require both the command grant and a separate read grant. One
// slot covers copying, a Windows AppContainer run without network, and
// return. No Core lock spans these steps. Only a natural exit with positive
// process-tree closure can return changes. Each file needs current change
// authority and a match against the copy-in state. Folder changes use the
// ordinary intent and kept copy; project writes use the scratch writer's
// lease. Neither return nor restore is atomic across files. Provider output
// is untrusted and bounded; disclosure rechecks both original grants.
// RecoverCommands follows RecoverFolderChanges and precedes loop recovery.
// It confirms roots or reports quarantine, observes interrupted returns and
// records missing ends without running a command or applying a file.
//
// Task mutations compare the task version and, after assignment, its assignment
// ID and generation. Reassignment requires a fresh work context and clears the
// previous assignment's transient state. Definitions and dependency IDs are
// immutable. Producers require registered audience agents; frozen historical
// audience lists are not retroactively subjected to that producer guard.
// Subject references must be known artifacts with an exact source body
// reference. Agent subjects additionally require current artifact-read
// authority, or the description's audience and current task-inspect authority,
// before existence-sensitive source checks. No bytes are disclosed or charged
// by that reference check.
//
// TaskStatus and ListTasks disclose only tasks in the caller's audience and
// current task.inspect region. Authorized views include stored subject-reference
// metadata, not body bytes or permission to read them. Invisible and nonexistent
// tasks have the same refusal; invisible dependencies remain opaque. Readiness
// follows dependencies, current task.start and turn.start chains, and capacity
// enrolment. Colony and agent enrolment are required; context enrolment is
// optional. A free-slot shortage yields ready_queued, not permission denial.
// Ready describes the assignee's own start authority. The owner's task-start
// entrance requires only the assignee's current turn-admission chain.
//
// ListTaskFacts selects one agent's current assignment, whether claimed or
// delegated, and only waiting or active tasks. Unassigned, submitted and terminal
// tasks contribute neither rows nor counts. WaitingReady includes ready and
// ready_queued, preserving the readiness and reason; WaitingBlocked carries the
// existing viewer-safe reason. Active means committed task state, not a running
// provider turn. Rows copy the exact task ID, version, assignment and assigning
// provenance, original DescriptionRef and latest task-effect Sequence. No title
// is synthesized, no body is read, and a reference grants no permission to read.
// Agent queries require the selected current inspect chain and task audience
// before readiness, counts, ordering or look-ahead; the owner has a separate
// trusted entrance. Readiness describes the assignee's committed authority,
// dependencies and capacity, including durable occupancy but excluding temporary
// preparation; it grants no later execution authority. ThroughSequence qualifies
// the whole page at one fully accepted commit, even when readiness changes
// without a task-version or task-effect-sequence change.
//
// Task-facts pages contain at most Limit rows across all three non-nil buckets,
// ordered by raw TaskID bytes within each bucket. Counts cover every visible
// eligible task at that head, regardless of Limit or page position: a count-only
// consumer needs one call per agent with Limit 1. Limit ranges from 1 through
// MaxLiveTasks. One page at MaxLiveTasks covers all current eligible tasks unless
// live tasks exceed a subsequently lowered MaxLiveTasks, when paging at an
// unchanged head is required. Next is a copied scope-bound traversal coordinate,
// not authority; continuation re-authorizes at the same current head. Reopening
// at an unchanged head and binding the same principal accepts the same cursor.
// Any later commit, even unrelated, makes an old cursor ErrTaskFactsStale after
// current authorization; revocation can deny first. Discard an incomplete stale
// enumeration and restart with a nil cursor against current state, never by
// reading ledger history or treating completed pages as live permission.
//
// Each task-facts page scans T retained current tasks, including retained terminal
// dependencies, with existing authority and readiness work for every eligible
// waiting task of the target. Bounded sorted insertion costs at most O(T*Limit)
// ID moves; candidate and output metadata are O(Limit), and Counts is fixed-size.
// The query adds no lifetime-history enumeration, per-agent index or readiness
// cache. Existing cold authority/dependency lookups can still scan history, and
// Reader checkpoint validation still reads and hashes its containing prefix.
// These bounds imply neither constant latency nor new workload capacity.
//
// ConfigureCapacity changes ceilings without resetting usage or releasing
// occupied work. One checked book applies charges and holds to colony, agent,
// context and every grant in the chain. A dispatch consumes its reserved unit
// once. Unknown work endings retain holds; proven endings release only their
// applicable occupancy, never consumed units. Lowering capacity below occupancy,
// revocation and restart do not erase it. Capacity fields are nonnegative and
// may be zero; max_operation_bytes is independent of local_slots. Producer
// Limits bound new requests, not historical replay.
// A grant's max_operation_bytes excess is ErrDenied for new local admissions
// and private writes through authority checking, but BusyError for private and
// artifact reads through the preparation book. Retry reads skip that new-work
// ceiling, not the physical reservation.
//
// StartTurn is Agent-only. It requires current private integrity, an exact
// active assignment when task-bound, and current turn.start authority. One
// active turn per context is independent of configurable agent and colony
// ceilings; the agent turn-slot Limits default is three. Busy refusals consume
// neither a command nor a work ID. A turn slot grants no model-call authority.
// AdmitLocal holds a local slot, bytes and one unit for a concrete file effect.
// BeginLocal rechecks current authority, assignment and dedicated scratch at
// dispatch and consumes that held unit once. External classes have no producer.
// The bound turn loop below is the production caller of BeginLocal, EndLocal
// and EndTurn; no other entrance dispatches local work.
//
// Host endings bind the original work, not a replacement origin or target.
// Agent CancelTurn selects its own current turn.cancel chain, which may differ
// from the admission grant; the owner derives that grant and accepts no supplied
// selection. Reassignment fences the old Agent entrance but does not prevent
// owner or host endings. A turn may end once every child has an ending record,
// counting F3-11 local work, F3-13 paid attempts and F3-15 tool starts:
// unknown is an ending, but retains its existing local and unit accounting.
// Unknown may also end undispatched local work; it releases nothing.
// TurnStatus distinguishes dispatched and ended work and exposes no executor.
// The owner's TurnStatus refuses a supplied GrantID before looking up work.
// ReconcileAdmissions explicitly resolves one pending work item: proven-unsent
// local work is released, dispatched work without an ending becomes unknown,
// and an unmatched turn with no unended child becomes interrupted. It never
// starts work or guesses a known outcome for an already unknown-ended child.
//
// Owner capacity views show aggregate accounting. An Agent's own grant and
// capacity views show its fixed-grantee leaf and own originating usage and
// holds, even when that grant is no longer current. Own usage and Agent
// TurnStatus are session-exact: agent, session and context must all match.
// They disclose neither shared free capacity nor another origin's occupancy.
// Denial remains distinct from exhaustion, and no status result authorizes a
// subsequent operation.
//
// Scoped receipts use the frozen schema-2 semantic submission and contain no
// task definition or subject. A same-principal, same-digest retry returns its
// original receipt before CAS, runtime ceilings and durable capacity checks,
// but only after current authorization. Cold command lookup and a second tail
// scan avoid treating a cache or prefix miss as proof of absence. Before
// retaining task-description or private-write bytes, preparation reserves
// finite exposure; the retained copy is rehashed before publication. Commit
// preflight repeats authority and state checks, then validates the whole group
// with the same reducer used by Open. Publication, verified reads and private
// materialization do not hold the service lock.
//
// # Review and failure decisions
//
// RequestReview, RequestFailure, ResolveReview and ResolveFailure record a
// semantic judgment of bound inputs through the F3-12 family. They execute no
// check: CheckSHA256 and ConfigSHA256 identify the checklist and configuration
// judged against and are verified against nothing. An approve completes the
// task and creates no promotion or gate state. Subjects and evidence are
// artifact or private_revision references, verified by exact ledger source
// identity and metadata only; every other kind is ErrDenied, and no body or
// Markdown is read or copied. RequiredEvidence is nonempty and bounded by
// Limits.MaxReviewEvidence (16 by default; ErrTooLarge). The producer orders a
// copy of it by compact encoding, and a duplicate reference is ErrInvalid.
//
// A live task holds at most one request slot. A request names
// ReplacesRequestID exactly when a pending or rejected slot exists, and then
// names that slot; anything else is ErrReviewStale. A request bumps no task
// version. It binds the task's version, assignment, generation, assignee,
// subject and acceptance digest, the reviewer principal, the colony authority
// version, which must be current, and a deadline. A review request needs a
// submitted task; a failure request may name an assigned task in any
// nonterminal state, with a submitted task's own subject. A reject keeps the
// slot; an approve, a fail, a replacement, a cancellation, a reassignment or
// a task version change ends it. While the current version and assignment
// hold a pending or rejected slot, a direct TransitionTask complete or fail
// returns ErrReviewRequired, for the owner too, live and at replay. The
// owner's escapes are a replacement naming himself as reviewer followed by his
// own result, a cancellation or a reassignment. A direct fail citing a
// private_revision subject is still ErrDenied by the task-subject rule, before
// that guard.
//
// A requester proves its current task.complete chain (review) or task.fail
// chain (failure) naming the reviewer's binding as a recipient; a failure
// requester must be the assignee. The reviewer proves its own chain for the
// same operation on the task. Both participants need current read rights on
// the subject and every evidence reference: an artifact through an
// artifact.read chain or, for a task description, the task's audience and
// task.inspect; a private_revision only within the participant's own agent,
// and its own context for context scope, through private.read. The owner
// needs no chain. A result rechecks the reviewer's selected chain, the
// requester's recorded grant, the task's assignment and generation and both
// participants' read rights. It does not require the colony authority version
// unchanged, so an unrelated grant issue stales nothing, while a revocation in
// either chain is ErrDenied. An agent command charges one local unit to the
// colony, agent, context and grant scopes of its own chain; an owner command
// charges nothing.
//
// A new command is judged in two passes, in this order: the caller's current
// chain, under the service lock before any lookup; a same-ID match, which
// answers at once; the reducer's head (the request and its slot, the named
// reviewer, the task's version as RevisionError, its assignment and
// generation as ErrReviewStale, its state, acceptance and submission, both
// chains); trusted time on the first clock sample; the evidence and scope
// bounds; the process slot and an agent's reserved unit (BusyError); the
// source witnesses, prepared without the lock in one batch; every guard again
// under the lock at the refreshed prefix with the second sample; the whole
// reducer, which judges both participants' read rights and the sources, then
// time, then the kernel transition and its charge; and one Submit. A caller
// already past the head that lacks subject rights and is late therefore gets
// ErrReviewExpired; the deadline is a member of its own binding, so that
// discloses nothing. The group carries its sample, so it is written only at
// the prefix of the second pass, as paid admissions are: when another
// writer's commit lands first, the second pass repeats at the new prefix with
// a fresh sample and the same witnesses, and the third refusal answers
// BusyError{ledger_tail} with nothing written.
//
// A result naming a replaced or terminal request is ErrReviewStale for its
// named reviewer. Any other caller gets ErrDenied for replaced, terminal and
// unused request IDs alike. ReviewStatus shows an Agent only a request it made
// or was named to review, with current task.inspect and read rights;
// ReviewCommandStatus shows an Agent only its own receipts, with the decision
// authority. Hidden and nonexistent requests and receipts are the same
// ErrDenied; the owner's ReviewCommandStatus returns ErrUnavailable for an
// absent receipt.
//
// The review clock is the service's own UTC wall clock, never a caller's or a
// record's time. It is sampled after the lookup and again under the lock
// before Submit; the second sample is the record's observed_utc_ns. A request
// needs a sample before its deadline, a result a sample at or before it;
// otherwise ErrReviewExpired. A failed, nonpositive or regressed sample is
// ErrReviewClock. The floor is the highest of the replayed envelope times,
// the prior F3-12 observations and every sample this incarnation has read
// successfully, including one read by a call a later guard refused. Neither
// refusal consumes or poisons anything. Open, ReviewStatus,
// ReviewCommandStatus and a matched retry read no clock. The store holds an
// envelope time when its clock goes back, so a held envelope never extends a
// deadline, and a backwards clock refuses new review decisions until it
// passes the floor. A deadline bounds the final decision sample, not the
// disk flush.
//
// A same-ID, same-digest retry returns the original receipt before the slot
// and request-ID checks, the deadline and the limits, and without a clock,
// but after the caller's current chain and read rights on every reference it
// names; a changed digest is ErrCommandMismatch. ReviewReceipt is the same
// value from the producer, a retry and ReviewCommandStatus: it names the
// receipt's own sequence and its effect's, never a read prefix. A request
// group has three records; an approve or fail has four (command, result, the
// task description's body unpin, receipt) and a reject three. The
// projection, the book and the receipt are installed before the
// acknowledgement. A commit that lands at the preflighted prefix installs the
// reducer's plan after reading its exact complete interval and envelope times;
// a duplicate or non-adjacent commit refreshes and looks up the exact receipt
// interval. No immutable witness is reread solely for live installation. An
// uncertain write poisons the service, and cancellation after Submit cannot
// undo the commit.
//
// Open replays F3-12 groups through the same reducer and refuses an
// inconsistent one, including a receipt whose outcome disagrees with its
// effect. A pending request stays pending with its bound deadline: nothing
// expires, resumes, dispatches or appends at Open. A crash before Submit
// consumes no command ID and leaves no reservation; a committed result whose
// acknowledgement was lost stays one transition, one unpin and one charge,
// and its retry returns the original receipt. The injected-crash tests prove
// this bookkeeping; they are not power-loss or isolation proofs.
//
// Task facts have one shared reading. An approve or fail review_result is a
// task transition that advances the task's version and state exactly as a
// task_changed complete or fail would, without a task_changed record. Task
// loaders, history, TaskStatus and dependent readiness consume both families
// in ledger order; a consumer of F3-11 alone cannot reconstruct the tasks of
// a log holding F3-12. Private transcript, memory or handoff text, artifact
// bodies, Markdown and a core/state.json file never decide a task or request:
// the state file is ignored, and foreign Markdown fences its scope with
// ErrIntegrity.
//
// Limits recorded with the ruling: (1) after a reject, F3-11's frozen task
// table has no submitted to active transition, so the ways on are a
// replacement and then an approve or fail, a cancellation or a reassignment;
// revise and resubmit needs a later type version. (2) A pending failure
// request on an active task goes stale when the assignee submits or waits,
// since its version moves; the requester requests again. (3) A requester must
// hold the decision authority it delegates, so an assignee without
// task.complete cannot request its own review; the completing authority or
// the owner does. (4) The guard binds the owner, whose escapes are those
// above. (5) A backwards system clock refuses new review decisions until it
// passes the floor.
//
// Costs, as built. Live state retains one review slot per live task, identity
// watermarks and context/task associations. A fresh identity above its validated
// namespace watermark needs no history lookup. Historical payloads and copied
// Reader checkpoints have independent per-Service LRUs, each capped at 256
// entries. They share an 8 MiB charged-metadata bound, reserving 256*384 bytes
// for tokens so neither class evicts the other. Container overhead is separate;
// this is not a total-RSS bound. Invalid, missing, disabled or evicted entries
// fall back to authoritative history. Genuine task, grant and budget history
// still requires historical folds. Registration caches neither authority nor
// scratch readiness: current binding, grants and an open matching scratch apply.
//
// Beside that bounded payload class, an incarnation directory retains every F0
// command occurrence, including unconsumed families, and ordered selectors
// for turns, tools, paid calls, private slot changes, workspace registrations,
// task descriptions, folder changes and sandbox commands.
// It charges 96 bytes per selector row and 24 per complete-commit
// boundary; map/slice/container overhead is separate. Rows are never individually
// evicted or persisted. This is explicitly linear history metadata RAM, rebuilt
// from genesis by Open and cleared by Close, not an increased payload-cache cap.
// Both acceptance paths publish the directory before the projection frontier.
// Reused-command and loop-identity membership need no prefix reads while valid.
// Interval lookups preserve complete-commit cursor and duplicate-command errors.
// Absence requires valid exact coverage and matching generation; stale, missing,
// disabled or damaged directory metadata falls back, never poisons or erases
// committed state. Exact positions may serve only fully covered commits.
//
// File lookbacks also keep up to 64 MiB of checked metadata in sequence order,
// separate from the source and checkpoint LRUs. Each intent and finish costs
// 96 bytes plus its type and exact effect payload (two such charges per change);
// each sandbox command step and its tool result costs the same per record.
// Container overhead is separate. No file, program arguments, output, manifest
// or result object is kept. Hits require an intact selector and boundary, the
// metadata digest and the frozen decoder. Evicted or damaged facts take the
// original read path. Today's permissions and all comparison checks still apply.
//
// Fully accepted commits warm interpreted source records using copied metadata,
// not retained reader commits, private object bytes or prior permissions.
// Witnesses reuse exact source identity and complete-commit prefix proofs.
// Remaining misses are read together from the start of the earliest source's
// segment through the latest source's complete commit. With 64 MiB segments,
// that start may still be the log's. A contiguous nonduplicate scoped Submit
// reuses one authoritative interval read for reduction and acknowledgement.
// Every warm page or exact read rehashes its whole containing segment prefix.
// Refresh, Since and exact reads cost O(prefix bytes hashed + suffix decoded),
// never constant. Per-commit acknowledgement readback pays the same prefix
// rehash.
// Tokens are keyed by their exact complete-commit After and survive accepted
// advances. Only successful Open's own replay, successful acknowledgement
// readbacks (including review), a completed numeric refresh, and a Since page
// or its page-end proof pass publish tokens. Every publication requires terminal
// EOF, successful actual Close and a token returned by that Reader. Errors,
// equal bounds, ToEnd and early stops publish nothing. Open needs no extra scan.
// Refresh streams one commit at a time outside Service.mu, installing each under
// the lock; concurrent callers wait for that one Reader rather than decoding its
// suffix again. Close drains a performing refresh. Since reads at its cursor,
// opens no Reader at an equal frontier, and uses one additional numeric proof
// pass only when a whole-commit page cut precedes the captured frontier.
// A future or mid-commit Since cursor is session.ErrCursorGap, after limit
// validation. Pure mid-commit errors still match ledger.ErrCursor; a joined
// read/close failure is not a recoverable gap. Other reader errors are unchanged.
//
// The native session snapshot captures one fixed H in a prepared phase:
// enabled context rows of the bound agent/session, their title and ContextView,
// pending/bound turns without a committed result at H, every non-ended validation
// and the ended validation with the greatest request sequence. Contexts sort by
// ID bytes, turns by bound sequence then ID. Denied turn.inspect keeps the
// context but removes its turns and latest result; validationAuthorizeLocked
// and validationViewLocked preserve sealed/obsolete redaction without refreshing
// visibility or appending records.
// One full verified read of (0,H] outside Service.mu selects each context's
// latest runtime.turn_result, not a history of all endings. This costs a full
// ledger read per call and grows with history. No live text or dispatch path is
// involved. A second prepared phase catches up and rechecks the binding,
// enabled set and current turn.inspect, rebuilding its filtered rows from the
// captured values on every callback rerun. A lost binding fails with no H;
// disabled contexts disappear and lost inspection removes turn facts. H never
// changes. Appends before the final capture run enter both head and H; an append
// during an unlocked history round discards the partial head and reruns capture.
// Appends after capture are above H and appear only in Since(H).
// Both phases use the existing bound of two unlocked history resolutions per
// operation before the locked fallback. Phase 2 is one prepareHistoryLocked
// call, not necessarily one callback execution. Lock order is Service.mu, then
// r.mu only for the existing turnView copy, then historyIndex.mu innermost with
// no I/O. r.mu is released before any cold read; the full scan and return hold
// none of those locks. Each context row repeats the agent's service view.
//
// Post-Submit acknowledgement readbacks retain Service.mu throughout, so the
// installed effects and caller-owned completion remain atomic. A missing token
// there is still a locked cold path. Eviction or segment rotation can make a
// subsequent read cold. Prefix I/O and hashing remain; cold, rotated, invalid
// or evicted tokens still require prefix decoding. Directory positions narrow
// command, turn and paid reads to their containing commits; paid reconstruction
// includes corrections, acknowledgements and the exact admission route version.
// Directory loss uses the original scans while an independent rebuild makes
// one full-prefix pass, re-reading and re-hashing 0..T outside Service.mu.
// A numeric EOF and successful Close are required; the replacement is installed
// only if the frontier and generation still match.
// Its flight is separate from refresh. A successful swap re-enables token
// publication; tokens missed during invalid coverage remain absent. Gaps,
// duplicates and prior installation retain locked acknowledgement catch-up
// plus interval lookup. A payload receipt is never a global command-search proof.
//
// Live cold metadata uses one prepare/resolve/revalidate/rerun protocol. The
// locked pure phase refreshes before capturing its prefix, binding and directory
// generation. A typed need carries only copied selectors and a resolver over
// immutable inputs; its encoded, CRC-protected answer belongs to that operation.
// Resolving releases Service.mu, then checks usability, cancellation, binding,
// session, frontier and generation and reruns the whole phase. A moved prefix
// discards even immutable answers in the read set, negative proofs and partial
// plans: those answers must be re-read. Resolver errors keep their original
// identity in an operation-local slot and are raised again only
// if the unchanged-prefix rerun reaches the same need. A phase suspended for a
// history read publishes no clock sample, and its rerun samples afresh.
// At most two resolutions unlock per operation; the third and later reads stay
// locked, with the existing outcomes and SubmitAt attempt bound. Effects and new
// reservations begin only after a completed phase; previously owned scope gates,
// buffers, paid preparations and exchange tokens survive its suspension.
// Acceptance likewise stages a complete plan before installing it. Its staging
// never waits on its own refresh flight and skips a commit another caller has
// already installed while the stage was suspended.
// An accepted release fills the bounded history index with the installed work's
// final state after invalidation, live and during replay. This copies the
// reducer's result rather than reducing the records again. A missing, damaged,
// evicted or disabled hint still falls back to the authoritative ledger fold.
// Cached hints and read-set answers survive encoding/json in both directions:
// a contract payload crosses as its encoded bytes and returns through its
// frozen Decode function, and cache-private shapes carry digests as hex text
// under ParseDigest's rule. A hint that fails to decode or check is discarded
// as a miss; an answer that fails to decode is read again.
//
// Known locked cold paths are the third-round fallback in readHistory; Open's
// unpublished replay; acknowledgeLocked and its acceptCommitLocked reducer;
// executeScopedResult and executeReview's exact committed-range fast readbacks;
// and the post-Submit duplicate-receipt searches in perform,
// executeScopedResult, executeReview, executeRegistration,
// submitPaidGroupLocked and commitLoop. Acknowledgement and caller completion
// remain one locked interval. In particular, acceptance of an operation's own
// commit can repeat contextTask, credentialVersionExists and
// validatePrivateSelection/scopeHistory reads under that lock. The operation's
// pre-commit read set is never reused across this acknowledgement boundary.
// Lock nesting is Service.mu, then the loop runtime's mu (as in quantum and
// claimPaid), then historyIndex.mu; historyIndex.mu never spans I/O.
// loopBoundary snapshots runtime fields briefly in that order on every rerun.
// Token LRU churn from acknowledgement frontiers may evict dormant Since
// cursors among the 256 tokens; that is a cold-read cost, not a changed bound.
//
// Every preparation, final decision and replayed F3-12 group retains current
// authority, participant read-rights and source-identity checks. A historical
// result or retry can reuse metadata but not permission, bytes or a prior plan.
// Terminal tasks and replaced requests may require cold lookup again after
// eviction. Open includes these reducer lookups as well as historical private
// occurrence inspection; live object and Markdown health is freshly observed.
// Neither a warm cache nor bookkeeping measurements establish constant total
// cost, an SLA, capacity or a population limit.
//
// # Materialization and integrity
//
// A managed Markdown slot is current when it equals its committed head, stale
// when absent or equal to an earlier committed object of that same slot, and
// foreign otherwise (including non-regular entries). Open completes stale
// slots from verified committed bytes and reports each completion in
// Reconciliation.Completed, without appending. It never overwrites foreign
// materializations. Failed completion remains stale and is reported.
//
// A live completion failure returns MaterializationError with the committed
// revision and the underlying cause; Snapshot exposes stale availability. The
// receipt still replays. A later successful write completes its whole selected
// head, or a subsequent Open completes stale files after the cause is removed.
// Neither is a retry loop or a repair command.
//
// Foreign materializations and missing or corrupt selected heads fence the
// affected scope. Agent-wide integrity failure fences that agent's contexts;
// a context failure does not fence a sibling. Open also verifies historical
// objects and reports their failures; a corrupt replaced object is not a reason
// to fence an intact current head, but reading that historical object fails.
// Transcript history remains selected and its corruption fences the scope.
// IntegrityIssue carries binding, slot, revision and expected/observed digests,
// never private content. An authorized Agent Snapshot shows its own scope's
// details; a context view reduces an inherited agent-scope failure to one fixed,
// hash-free agent_integrity fence. Agent private-integrity refusals are plain
// ErrIntegrity, with no hashes. Owner diagnostics are unchanged. No authorized
// foreign-file or missing-object repair path is provided here.
//
// # Reads and scratch projection
//
// Snapshot returns the selected revision, heads and availability/issues, not
// private bytes. Agent Snapshot requires context.inspect on the scope's entire
// declared slot set; it never reports unauthorized slots as absent. Agent
// ReadPrivate and WritePrivate require current exact-scope authority.
// ReadPrivate requires an explicit committed revision and byte budget.
// It reads verified immutable objects, never Markdown. Transcript pages
// contain whole occurrences; NextCursor is the last returned occurrence's ledger
// sequence when more remain, or zero at the end. If the first remaining chunk
// cannot fit, ErrTooLarge is returned rather than an empty advancing page.
//
// Agent read retries re-read and verify the originally selected objects or
// artifact, and recheck authority immediately before disclosure. They consume
// no second unit and ignore new-work Limits and max_operation_bytes, but must
// still acquire the shared preparation slot and transient local/buffer exposure.
// Private reads reserve selected backing allocations, including each object's
// one-byte growth check. Artifact reads reserve ledgerstore.MaxBodyBytes plus
// its growth-check byte, never just the caller's declared maximum. A physical
// capacity refusal is busy and writes nothing. ScopedCommandStatus needs no
// byte reservation or private-object/body I/O.
// Every accounting scope must have that buffer headroom: colony, agent, context
// if configured, and the leaf and each ancestor grant, including their own
// Limits.BufferBytes. Even a tiny artifact is busy when any such ceiling or
// remaining capacity cannot reserve ledgerstore.MaxBodyBytes+1.
//
// ReadArtifact requires an exact recorded source body reference and verifies
// both digest and declared size. An Agent needs an exact owner-rooted
// artifact.read chain, or a task description's audience and current
// task.inspect authority. Authorization precedes existence-sensitive errors.
// Missing, corrupt and collected bodies remain distinct authorized errors;
// no failure returns a partial body. ErrBodyCorrupt also reports a reference
// whose declared size disagrees with the digest-verified body's length; that
// case is an inconsistent reference, not evidence of damaged stored bytes.
// The owner's passive ReadArtifact requires no enrolment, consumes no unit and
// writes no group, but still shares the process preparation bound and uses the
// store's real maximum allocation. Its MaxBytes is bounded by
// Limits.MaxScopedBytes (4 MiB by default), so it cannot read a larger body.
//
// ScratchBinding is a read-only projection of frozen workspace scratch-created
// and scratch-closed records, keyed by workspace and colony-unique context. It
// reports absent, present, closed or mismatch to the owner, and distinguishes
// dedicated from temporary scratches. The Agent entrance requires file.read
// on its own workspace root (empty prefix), not merely a sub-prefix; a foreign
// or mismatched binding is denied. Neither entrance creates a scratch or
// selects another context.
//
// # Paid history and passive views
//
// Open consumes F3-13 without dispatching, sampling a clock, reading credential
// sources, or opening paid inputs, outputs or observations. The shared budget
// book retains exact current-period settlements, full unresolved holds across
// periods, and per-attempt violation fences. Late settlements and corrections
// remain in the admission period and use the admission profile. A cap change
// cannot release a hold or clear a violation. Acknowledgement retires the pinned
// profile for the colony's lifetime without refunding actual cost.
//
// Every paid child, like every F3-15 tool child, needs an ending before its
// turn can end. An unknown result ends that child but keeps its hold.
// Reconciliation lists held attempts and all credential versions still
// authorized without in-memory bytes, including their nonsecret source
// locators. An unfamiliar financial interpretation preserves exposure instead
// of inventing a zero charge or making historical Open fail.
//
// PaidAttemptStatus, PaidCommandStatus and PaidBudgetStatus return owned
// snapshots through a declared ledger sequence, never a permit to send. Agent
// views require current turn.inspect and disclose only the exact originating
// agent, session and context; shared budget terms remain opaque. Historical
// lookups use a cold ledger scan, not an indefinitely retained attempt index.
// VerifyInput explicitly checks the recorded body and request digest with the
// private object read bound; InputIntegrity reports availability independently
// of money. A missing input cannot erase a hold, settlement or fence. This
// integrity-only probe returns no private bytes and deliberately uses the same
// exact-origin turn.inspect authority as the snapshot, not private.read.
//
// # Paid preparation and admission
//
// OpenPaid explicitly enables live paid producers with bounded PaidLimits.
// ConfigurePaidRoute installs a complete, current supported profile using CAS;
// ConfigureSpend changes terms without resetting usage. The first colony terms,
// even disabled terms, fix the period kind. An agent may DelegateSpend only on
// its own issued child, within every ancestor's terms, for one local unit; later
// it may disable that child but never expand or re-enable its spend authority.
//
// BindCredential reads one environment or Windows Credential Manager source
// into bounded private memory and records only provider, scope, version, source
// kind and visible-ASCII locator. No value, digest or size enters the ledger.
// RevokeCredential and rotation revoke the old authorization durably before
// releasing its bytes outside the service lock. Release waits for all concurrent
// in-flight borrows (at most DispatchTimeout for paid exchanges). After every
// Core start the owner must bind a fresh version per scope; replay never
// rehydrates a source. Repeated rotations in one start are allowed.
// CredentialScopeStatus is the owner's read of one scope's binding CAS state:
// provider, the version a bind must name as ExpectedVersion (zero for a scope
// without history) and the sorted active versions, never a source kind or
// locator. The dwarf-harness executable binds a fresh version at that version
// on every launch and refuses a concurrent change without retrying; unless
// revoke_previous_version names one, versions accumulate until
// MaxCredentialVersions (colony-wide, default 64), beyond which a bind is busy.
//
// PrepareAnthropic and PrepareOpenAI take an explicit route, credential version,
// parent turn and task binding. They select only their named provider and share
// the same Service, budget book and exchange pool. Both reserve physical buffers
// before serializing, then seal and quote the owned request once.
// PreparedPaidCall is opaque and belongs to that Service incarnation; Close
// releases unused preparation. AdmitPaid rechecks
// current model authority, task generation, every enabled spend ancestor and
// all finite ceilings. It publishes the raw sealed body as a private object,
// commits one schema-4 command/effect/receipt group and the full atomic hold,
// then returns an owned receipt and immutable BoundCall. Refusal consumes no
// command or financial exposure; the preparation can be retried until closed.
//
// Paid and review decisions share reviewClock and the same effective floor:
// committed envelope/observation times plus the incarnation's highest successful
// sample, including samples from refused calls. Historical replay uses only its
// prefix's committed floor and never consults a later live sample.
//
// The ledger has another writer: workspace.Service commits through the same
// store outside the service lock. A paid admission, a dispatch intent and an
// enabled route configuration carry a clock sample that replay judges against
// the floor at the group's actual position, which such a commit can raise.
// They are written with ledgerstore.SubmitAt, only at the tail their guards
// and the reducer's preflight saw. When another commit lands first, the
// producer re-enters at its refresh and pure preparation phase: it searches
// the new commits for the command, repeats authority and every guard with a
// fresh sample, and builds and preflights the group again. The third refusal
// answers BusyError{ledger_tail}: nothing was written or sent, and the
// preparation and the command ID can be used again. Reconciliation,
// observation, settlement, scoped, private and registration groups tolerate
// such a commit and keep plain Submit.
//
// # Paid caller sequence
//
// The trusted host opens the colony's ledger store and calls OpenPaid, registers
// the agent/general context, configures physical colony/agent capacity, and
// issues the context turn/read grants and an explicit paid-route model.call
// grant. BindAgent returns the originating context's scoped entrance. The host
// then binds a fresh credential version, installs its provider/model profile
// with ConfigurePaidRoute, and configures enabled spend terms for the colony,
// agent, credential scope and every grant ancestor (plus task scopes if used).
// Missing terms refuse admission; neither provider owns a separate wallet.
//
// The bound Agent starts a parent turn. The host constructs AnthropicInput or
// OpenAIInput naming that turn, model-call grant, route/CAS and credential
// version, then calls PrepareAnthropic or PrepareOpenAI respectively. Defer the
// preparation's Close. Pass the handle and the same attempt/grant/turn/task IDs
// to Agent.AdmitPaid with a fresh command ID. BoundCall.Admission returns the
// sealed metadata and full quote, not a send capability.
//
// With another command ID the host calls DispatchPaid at expected version 1.
// If it returns an ObservedPaidCall, pass that handle to RecordPaidObservation
// with a new command ID at expected version 2. Do not treat the intent receipt
// as settlement or repeat a dispatch to obtain a missing response. Query
// PaidAttemptStatus/PaidBudgetStatus, then read the selected input, evidence and
// message objects through ReadPaidObject. Bound Agent reads require the original
// context's private.read grant; status uses its turn.inspect grant. Text and
// opaque provider artifacts share that original-context boundary.
//
// A web.search tool uses its own route and credential but spends against the
// calling model's grant chain. The promised tool command admits one attempt.
// Only the trimmed query and the sorted listed DNS names are supplied to the
// search compiler; all-public omits the filter. Before intent the producer
// checks the same grant and filter again. A search has no delta sink, model
// message or replay object. Its observation is not readable by a bound Agent.
// Only a usage ending can supply rows; each address must match a provider
// source and pass current web authority. An unknown ending retains the hold
// and stops the turn. Reconciliation never calls the provider.
//
// Close the service before the store. Plain Open after reopening the store
// reconstructs status without network, source rebinding or paid-artifact reads.
// Explicit ReconcilePaid releases only never-sent reservations; sent attempts
// remain held. A caller may request a genuinely new attempt, with new IDs and a
// fresh preparation, only when its quote fits beside every unresolved hold.
//
// # Paid dispatch and factual settlement
//
// DispatchPaid is a host-only one-shot entrance. It reserves an active exchange
// and 96 MiB of physical response/capture buffers, in addition to the retained
// preparation, and borrows the pinned credential before its final transition.
// Current authority, task generation, parent cancellation, route/profile,
// credential version, seal, quote and occupied spend are rechecked. The existing
// money hold is counted once. Only the invocation that newly commits the durable
// dispatch intent may send, outside the lock and inside Secret.WithBytes.
// The dedicated providers transport permits HTTP/1.1 only: no proxy, redirects,
// retry, replayable request body, idempotency header or transparent compression.
// Private serviceDeps can supply loopback roots and a raw TCP observer through
// providers.NewTransportWithRoots; PaidOptions cannot select a transport.
//
// DispatchPaid returns the intent receipt and an opaque ObservedPaidCall, not a
// settlement. Matching retries under current dispatch authority return the
// recorded receipt and any result view, never a send permit or fresh observation.
// Passive receipt lookup remains available after revocation or route retirement.
// RecordPaidObservation requires a new caller command ID and the handle, or an
// explicit host-attested TrustedEvidence object reference. That object must
// already be in the attempt context's core/objects: Core's published observation,
// or evidence placed by a later host publisher. There is no public late-evidence
// publisher. The entrance verifies object identity and derives
// usage/no_charge/unknown through the admission profile; callers cannot supply
// a price.
// These host factual reads use MaxConcurrentWrites but take no physical byte
// reservation, unlike the bound ReadPaidObject entrance.
// Anthropic's completed exclusive counters replace cumulative snapshots and
// price once. Missing, inconsistent or overflowing usage keeps the full hold.
// A documented Anthropic no-charge refusal requires the pinned rule, explicit
// permitted category, no output witness and no content block ever begun. Haiku
// refusals stay unknown. OpenAI has no no-charge rule: refused, incomplete and
// failed terminals can settle when their final inclusive usage is complete.
// Settlement proves accounted usage, not a successful visible answer.
//
// CorrectPaidSettlement binds the predecessor result sequence and evidence,
// preserves known provider identities and the monotone output witness, and
// replaces one charge in the original period. Repeated evidence has no financial
// effect and does not consume another command ID. Factual settlement/correction
// use no clock, present-day credential or live authority, including after plain
// Open. AcknowledgePaidOverrun is owner-only, retains actual money, retires that
// profile digest across all matching routes without changing route CAS versions,
// and clears only the named fence. Other fences continue blocking exposure.
//
// ReconcilePaid works even with plain Open. It releases only a reserved,
// never-sent attempt; an intended attempt ends as unknown with its full hold.
// Its deterministic observation uses error_class "unreachable" from the closed
// writer set, with error type "recovery_reconciled": delivery and billing are
// unknown, not an observed dial failure. Same-ID reconciliation reconstructs
// identical bytes. An active exchange cannot be reconciled. Close cancels
// exchanges and waits for their I/O and capture to drain before releasing slots,
// buffers and secrets.
//
// # OpenAI Responses subset and accounting
//
// Supported model IDs are gpt-6-luna, gpt-6-sol and gpt-6-astra, each with its
// own explicitly installed current profile; there is no automatic selection.
//
// The stateless text subset supports user/assistant text ending in a user
// message, optional system instructions, and declared local function schemas
// with auto/none tool choice. It refuses media, hosted tools, function-call
// history/results, cache markers and provider-side continuation. Tool calls are
// artifacts only; Core does not execute them. Requests pin global/default,
// standard speed, store:false, streaming, disabled truncation, background:false,
// implicit 30-minute caching with prewarm:false, and encrypted reasoning capture.
//
// Only a validated terminal supplies final output and billable counters;
// snapshots neither add usage nor fill missing terminal counters. Served tier
// must be default and served model must equal the pinned model ID. Inclusive
// input splits into cached, write and uncached units; output includes reasoning
// once. The eight classes are input.cached.short/long, input.write.short/long,
// input.uncached.short/long and output.generated.short/long. All are recorded,
// with the inactive band's counts zero. Pricing tiers default_short and
// default_long are tariff interpretations, not requested service tiers.
//
// Under openai-responses-text-30m-kguard/v1 and
// openai-responses-text-30m-kguard/v2, inclusive input through 272,000 uses the
// short tariff and from 278,529 uses the long tariff. The interval
// 272,001–278,528 is unknown with error_class tariff_ambiguous, retained final
// counters/served tier and the full hold, without a bound-violation fence.
// This schema has no release path for that interval. The quote maximizes over
// both bands and all eligible cache classes, independently of requested output.
// A model mismatch, unsupported tier, missing/null required counter or unknown
// nonzero billable dimension also retains the hold, never a retry. Unknown
// null/plain-zero usage extensions and zero-only tool-usage objects are tolerated;
// under usage schema v2, object trees of null or zero leaves are tolerated too.
// Holds from unknown event, item or part types, a missing served tier, a served
// model mismatch or a missing, null, inconsistent or overflowing required counter
// likewise have no release path in this version: there is no public late-evidence
// publisher, and re-deriving the same observation stays unknown. Unknown event,
// item or part types, a non-default served tier, nonzero tool usage and an
// inconsistent required counter (overlapping or overflowing inclusive sums) are
// also profile violations that fence every scope of the attempt until the owner
// acknowledges the overrun, which retires the profile digest for the colony's
// lifetime; a missing served tier, a served model mismatch, a missing, null or
// overflowing required counter and the ambiguous tariff interval hold without a
// fence.
//
// # Paid object encodings and disclosure
//
// Input remains the exact raw sealed UTF-8 request body, not a paid_input
// wrapper. The literal pinned secret is rejected in decoded input before its
// hash or publication. Output and observation objects live in the originating
// context's core/objects, published before a result selects their digest/size.
// They use compact encoding/json, decimal integers, lowercase digest strings,
// origin {agent_id,session_id,context_id}, and no trailing newline. These object
// encodings are not frozen ledger payloads.
//
// Output field order is schema:1, kind:"paid_output", attempt_id, origin,
// parent_turn_id, block_index, chunk_index, block. Text blocks are {kind:"text",
// text}; local tools are {kind:"local_tool_call",id,name,input}, or the
// untrusted {kind:"local_tool_request",id,name,arguments_text} the turn loop
// normalizes before any effect; opaque blocks are
// {kind:"opaque_provider",provider,model,artifact_kind,payload}. Thinking joins
// thinking/signature exactly; redacted_thinking retains the complete raw JSON
// block, including extensions. OpenAI reasoning uses responses_reasoning opaque
// JSON; response identity and encrypted reasoning remain context-owned evidence,
// never continuation authority. Anthropic signatures are not verified either.
// Text chunks split only at UTF-8 boundaries; every
// object is at most 1 MiB and the output sequence at most 8 MiB. A malformed tool
// may retain complete billable usage but never canonical output.
//
// Observation order is schema:1, kind:"paid_observation", attempt_id, origin,
// parent_turn_id, request_sha256, provider_request_id?, provider_message_id?,
// model?, http_status, headers, stop_reason?, stop_sequence?, stop_details?,
// served_tier?, tool_usage?, raw_usage_start?, raw_usage_final?, raw_usage_merged?,
// output_started, complete, message_objects, replay_object?, error?,
// unknown_event_types, unknown_event_type_overflow, content_blocks,
// content_error, profile_violation, error_class?. Question marks mark omitted
// empty fields. Raw usage preserves null/absence and merged map keys sort
// lexically. Headers are sorted lowercase {name,values} from the provider
// allowlist only; errors are
// {type,message,details?,request_id?,code?,param?}. OpenAI request identity comes
// from x-request-id, not Anthropic's request-id; published summaries disclose
// only its presence, not account or header values.
// complete describes terminal protocol completion, not certainty about billing
// or a successful answer. Unknown/content-error captures select no outputs.
// Anthropic incomplete/refusal captures select none. A billable, non-refusal
// Anthropic terminal with no output block settles on its usage with no message
// objects, and the result omits message_objects. A priceable OpenAI incomplete,
// failed or refused terminal may retain complete opaque reasoning, but never
// partial/refused text or local-tool calls.
// The bounded capture rejects literal pinned authentication material in decoded
// provider fields, including opaque extensions, before any artifact is hashed.
// Malformed local-tool arguments containing a backslash are refused before
// publication, retaining the attempt's hold even when no literal credential
// can be identified.
// Observation estimates and encoded bytes are capped by the private store's
// 1 MiB object limit. Capture failure produces a fixed, nonsecret unknown
// observation, never successful truncation. No request object, authentication
// header, arbitrary response header, raw SSE or partial/refused text is persisted.
//
// ReadPaidObject selects only the recorded input or result objects of an attempt,
// including prior corrected evidence, and the replay object a verified selected
// observation of that attempt names. That observation must match the attempt's
// origin, parent turn, request digest and model and be complete without a
// content error. Owner reads are passive; Agent reads need the exact
// originating agent/session/context and current private.read covering all
// four context slots (continuation, handoff, memory, transcript) as one target.
// A memory-only grant cannot read a whole exchange. Missing, unrelated and
// other-origin objects have the same denial. MaxBytes is at most 1 MiB; physical
// read reservations bound allocation. Authority is rechecked after I/O, returned
// bytes are owned, and no read samples a clock, charges or appends a record.
//
// The replay object is StreamResult.Replay as the provider reader assembled it.
// Only DispatchPaidStreaming, the bound turn loop's entrance, publishes it at
// capture, after the pinned-secret scan and the 1 MiB object bound and before
// hashing; it is omitted when the reader produced none, and DispatchPaid's
// observations stay unchanged. It is never re-serialized from output or opaque
// display blocks.
//
// # Paid operating and measured-cost limits
//
// Unknown provider errors, timeouts and disconnects have no owner-entered refund
// or release path; only later complete, bound evidence can settle their holds.
// The owner must bind a fresh credential version per scope after every start;
// this is a start-up burden, not a rotation cap. The colony period kind is fixed
// by its first configuration. A route refuses use from expires_utc_ns, normally
// seven days after verification unless installation chooses otherwise. A stale
// keep-alive connection leaves unknown exposure, without retry. The default
// 120-second dispatch deadline is for a small drill, not maximal generation.
// Haiku 4.5 refusals never infer zero charge. Opus/Sonnet structured prior-tool
// history is still refused before admission; only the stored replay form of
// the bound turn loop carries their prior tool calls.
// Core's PaidLimits.MaxRequestBytes has a default and hard maximum of 512 KiB
// for every provider's sealed body, below the providers compiler's 1 MiB guard.
// The shared 1 MiB SSE line/event cap includes the entire OpenAI terminal response
// and encrypted reasoning; larger legitimate terminals remain held, never
// successfully truncated. Entity/output/event/item limits are respectively
// 16 MiB, 8 MiB, 262,144 and 256; observation artifacts are still at most 1 MiB.
// Finite ceilings bound this colony's admitted exposure, not a provider invoice
// or spending by other clients. Local TLS fixtures and injected crashes prove
// local mechanics, not live model facts, delivery, invoices or power-loss safety.
//
// Bookkeeping measurements are not an SLA, throughput/capacity/population limit
// or C3-exit claim. Existing scoped/private replay and authorization costs remain
// inherited limits. Paid cold work is explicit: attempt and credential-version
// IDs at or below their watermarks (including fresh out-of-order IDs), historical
// attempts and receipts, original-period, missing-account and unconfigured-scope
// totals, task enrollment and rare scope reactivation. Unconfigured (version-0)
// accounts cache held and fence exposure only and retain no settled total.
// Owner and Agent budget status for version-0 scopes always use the explicit
// needPaidTotal fold, including while a hold or fence keeps the account present:
// one selected-scope whole-history pass per call with operation-local attempt
// and route memory, outside Service.mu for the first two rounds. Configured
// active-period totals stay hot; correcting an attempt naming an unconfigured
// scope adds no scope-total scan. Agent.PaidBudgetStatus reconstructs
// origin-filtered totals on every call. Validated context/task associations avoid
// the inherited contextTask scan at the exact current prefix; missing, damaged
// or older-prefix proofs retain historical fallback. Old-object selection scans
// from admission; duplicate evidence reads its three-record receipt. Later
// results on a hot attempt use its retained evidence map, not a new whole-history
// scan per result.
// Open's paid reduction does not read artifacts, present or absent.
//
// Physical admission is separate from financial exposure. Each preparation
// reserves 20 times its request bound plus 10 MiB on its scopes; each active
// exchange adds 96 MiB. For three exchanges and retained preparations, every
// shared colony/scope cap must cover the sum, not three copied allowances.
// This reservation arithmetic is not a measurement of resident memory.
//
// # Owner registrations and declarations
//
// SetResourceRegistration, SetWorkDomainRegistration and SetDeclaration are
// trusted owner-only CAS setters. Service access is not authentication of a
// caller-supplied Binding. No Agent mutation or registration query is exposed.
// These records are evidence, never grants, observed use or disclosure authority.
// Existing grants work without registration; registering, narrowing or withdrawing
// evidence cannot issue, widen, revoke or charge a grant.
//
// A resource's UUID is separate from its explicit immutable, unique external
// ledger.Resource address. Keys compare exactly; no alias, normalization or
// resolver exists. The trusted host supplies nonsecret opaque identity, never a
// URL, account identifier or credential. The byte grammar is not a secret
// detector. An opaque paid-route key requires no provider setup or invocation.
// Resource, work-domain and declaration IDs occupy independent namespaces.
//
// Expected zero creates version one; positive expectations advance exactly one.
// Audiences contain registered agents. A declaration pins the source version
// current at commit, with audience contained in that source and each named task.
// Each named context is an exact registered binding whose agent is in the
// declaration audience. Unassigned and terminal tasks are valid consumers.
// Consumer replacement is complete; an empty array withdraws the edges. Later
// source revisions or task reassignment never rewrite an existing declaration.
//
// Global command retries precede CAS, source-currentness and population admission.
// One command/effect/receipt group is preflighted against the original normalized
// request and the same transition planner used by replay. After Submit, completion
// reads the actual receipt and installs through its durable boundary before
// acknowledgement, even if the caller cancels. Uncertain writes or an unprovable
// committed result poison the service. Lost acknowledgement does not roll back;
// Close waits for active completion. Open rebuilds from the ledger without append.
//
// ResourceStatus selects by exact address; WorkDomainStatus and DeclarationStatus
// select by UUID. RegistrationVersion resolves an exact pinned source version,
// and RegistrationCommandStatus returns the original receipt. These passive
// owner queries return isolated typed values: no clock, charge, private-object
// read or external request. Zero is genesis, ToEnd captures one durable boundary,
// and numeric cursors must be complete boundaries no later than that capture.
// Historical selection scans validated complete groups, never today's state.
// Only three latest-state maps are retained; versions and receipts stay in the
// ledger. MaxRegistrations (default 256) counts resources plus domains, and
// MaxDeclarations (default 1024) counts all declarations, including withdrawals.
// Revisions need no new slot; lowered producer limits do not impede replay or
// matching retries. These are admission bounds, not measured heap capacity.
//
// # Bound turn loop
//
// EnableTurnLoop starts this incarnation's single scheduler for the host's
// immutable LoopContextSettings: binding, route and expected version,
// credential scope, output ceiling, display title, task binding, timeout and a
// TurnPolicy template. The host supplies every policy value; none defaults and
// none is model-controlled. Repeating identical options is a no-op; different
// options return ErrCommandMismatch. Bindings recovered by Open stay in
// Reconciliation.PendingLoops and are never scheduled, resumed or executed.
//
// OpenSession returns the session.Session of one registered agent and
// execution session; its commands may name any context of that pair.
// message.send is StartTurn's admitted-or-busy entrance: a busy start retains
// nothing, and a start that fails before loop.bind ends its native turn
// released and binds nothing. Its result names the loop.bind receipt and the
// runtime.turn_bound effect. turn.cancel returns accepted when its durable
// schema-7 owner.stop commits, before the native ending; its command ID names
// that stop, not the distinct native cancel_command_id recorded by the stop.
// Same-ID retries return the original receipt, including historical schema-2
// cancellations. A committed native ending wins with too_late and no new
// record. A scheduler advance between the stop snapshot and commit triggers
// a fresh owner/native-ending decision under the same context gate, at most
// three attempts. Exhaustion returns retryable ledger_tail busy, never the
// internal stale-continuation sentinel. The first durable stop still wins.
// Status queries require current turn.inspect and carry no receipts;
// promotion.request admits the owner's native schema-13 capture for the
// validated sequential coordinator, not a completed landing.
// FinalText reads a finished turn's durable answer through the loop's own
// final-message read, only for a turn result recorded for the Session's agent
// and session and only with its context's current private.read chain;
// another agent's turn, an unknown or unended turn, a turn without a final
// message and a revoked source all return ErrDenied.
// Closing a Session detaches only its views. Service.Close first persists the
// shutdown stop for each live turn, without replacing an earlier stop, then
// drains its native and loop endings; a stop-persistence failure is returned.
//
// One scheduler goroutine visits de-duplicated rings of ready agents, then
// their ready contexts, and runs one model call or one tool call per selection
// outside Service.mu. Workers are bounded by admitted turns; a dormant context
// has no goroutine, timer or channel, and one timer tracks the earliest active
// deadline from the guarded clock. Before each selection and each effect the
// order is: cancellation, shutdown, lost authority (turn, model call, route,
// credential or a selected source) or integrity; then the deadline or an
// exhausted counter; then unresolved required results; then a natural finish.
// A response requesting more tools than remain, or leaving no model call to
// return their results, stops loop_limit before any of them runs.
//
// The scheduler claims a paid-exchange token, shared with ordinary dispatch
// under PaidLimits.MaxActivePaid, in ring order before Prepare and AdmitPaid,
// so a paid hold exists only where a send can proceed. Busy from a local or
// paid entrance parks the turn as waiting_resource, with no tool result,
// model-visible error or counter use, until a release wakes it. Each model call
// is its own prepared, admitted and sealed attempt with a full inclusive hold:
// tool definitions, replayed history and retained thinking count once as
// input, and reasoning stays inside output. A reserved attempt that a stopping
// turn never sent ends released_unsent; a sent one ends only on evidence, an
// unknown ending keeps its hold, and nothing is resent automatically. A sent
// call whose result stays unknown fails its turn unresolved_result and a
// no_charge result fails it provider_error; a usage result with incomplete
// output, a content error or invalid content fails it content_invalid.
//
// A busy at turn end parks the turn the same way. When a writer's observation
// meets workspace capture_budget, scratch_busy or context_busy, or a finish
// step answers BusyError, the paid and tool records stay durable and the open
// writers, live text and reservation are kept; the finish is retried after a
// release, including each workspace release reported through
// workspace.Service's release notifier, and redoes no completed step. A
// parked turn is selected again only when a release follows its park or its
// stop reason changes: cancellation, shutdown or a passing deadline reruns the
// finish once under the new reason and parks it again while the capture stays
// busy, and the ending then follows the order above (cancelled through
// CancelTurn, shutdown interrupted, deadline failed). That order applies only
// until the native ending commits: the turn keeps its committed ending, a
// finish re-entered after it skips that step, and a stop reason that arrives
// later changes neither the ending nor the recorded outcome, so turn.cancel
// then answers too_late. A busy never deletes a turn without its recorded
// ending, and Service.Close waits for a parked finish's release.
// On a runtime failure, shutdown joins turns that can finish under their
// persisted stops. A non-running recovery-pending turn instead releases its
// writers, live stream and preparation without writing an ending; Open leaves
// it pending for ReconcileLoop. Close completes its existing fence and teardown
// before returning the runtime failure.
//
// F3-15 records every bound turn: loop.bind after the native admission,
// tool.begin before any tool effect, tool.result after it and loop.end after
// the native ending. loop.end appends one transcript manifest through
// private.turn_revision on the context's shared private head, so every
// private-head consumer reads all three revision types. finished and failed
// end the native turn released, cancelled ends it through CancelTurn and
// interrupted (shutdown) ends it interrupted. Receipt and effect sequences are
// read back, never predicted, and command IDs are unique across all seven
// submission families. Later turns render earlier manifests only as prior
// owner input and completed answers.
//
// Loop turns are the only consumer of task scratch notices. At an explicit
// natural turn's render, a current task binding with an open dedicated scratch
// selects owner_input schema 2, even when no notice is selected. The predicate
// is evaluated once under the selection's history read set. Other turns keep
// schema 1's bytes. Stored inputs are decoded by their own schema, never
// upgraded; each stored result is checked against its immutable F2 notice.
// Schema 2 keeps the first seven keys and appends required task_results and
// notice_cursors arrays. Results are in notice sequence order, with sequence,
// merge_back_id, scratch_id, parent_scratch_id, authoring_context_id, outcome,
// written_paths and changed_paths; conflict_sha256 appears only for a conflict.
// An unapplied result has an empty changed_paths array. Paths retain F2's byte
// order. Cursors use F3-16's workspace_id, scratch_id and after_sequence shape
// and raw-byte pair order. These are private class-none input objects.
//
// Before any notice existence, path or digest is read, selection checks the
// current task assignment and generation and the origin's root file.read or
// private context-inspection authority. It selects only that task's current
// dedicated scratch after the context's projected cursor. Author identity
// grants no read: an authoring or unrelated sibling receives no notice. Each
// paid send repeats the task, assignment, scratch and read checks under the
// existing boundary read set; loss stops authority_lost, without rebinding.
// Only a conflict report's digest is selected; its body requires a separate
// authorized artifact read.
//
// A nonempty stored task_results array renders exactly a newline followed by
// "Task scratch results:", then one newline-prefixed "- " and the fixed result
// JSON per notice, ending in a newline. The block follows selected artifacts
// and precedes "Owner input:" and the active-work tail. Empty arrays add no
// request bytes. Existing request and object bounds refuse excess, not truncate.
//
// The first owner.advance after the turn's first committed dispatch intent,
// whatever its edge, folds the owed cursor vector by per-pair maximum. There
// is no separate cursor record; owner.stop, owner.reconcile and owner.close do
// not carry the owed fold. The RAM note is read in Service.mu -> runtime.mu
// order and cleared only after commit. owner.initialize still starts empty.
// installContinuation retains each context's maxima across owner eviction and
// rebuilds them on Open. A pre-intent failed or busy start consumes nothing;
// a crash before the carrying advance may repeat the same notice identity.
// Cursors are presentation progress, not deletion or permission. Neither a
// cursor nor a completed merge starts or wakes a turn or makes a provider call.
//
// Each loop group predicts its receipt's effect sequence from the tail, so,
// like a paid admission, it is written only at the tail it was planned at.
// commitLoop re-plans after each refusal at a moved tail, and the third
// refusal answers BusyError{ledger_tail}. That busy, like the same busy from
// AdmitPaid or the dispatch inside a model quantum, never parks: the tail it
// moved past makes the scheduler select the turn again in ring order, and
// the quantum resumes at the pending write. tool.begin publishes its
// content-addressed request again under fresh IDs; a tool whose tool.result
// was refused keeps its executed result until tool.result commits, so it
// never runs twice; loop.end reruns the finish after the committed ending;
// and message.send answers loop.bind's busy after ending its native turn
// released, as for any start that fails before loop.bind.
//
// # Durable continuation owner
//
// F3-16 extends that scheduler, not a second executor. owner.initialize follows
// loop.bind before scheduling. The turn is listed, not runnable, before
// loop.bind is written, so a view that reads turn.started attaches to its live
// text instead of being refused. Ready quanta open an operation/generation;
// actual resource refusals persist waiting_resource and its resume state before
// parking. Successful claims resume that same operation before the first effect.
// Repeated busy wakes write nothing; ledger_tail is never a durable wait.
// Pending identities are bounded to 128, sorted by raw kind/ID/command bytes,
// and source-linked to native admissions or tool starts. Encoding uses the
// existing preparation book and codec payload bound. Counters fold committed
// dispatch intents and tool results, never starts or refusals.
//
// The frozen resume-placement sentence has exactly two ruled exceptions:
// workspace_merge_back (amendment 8) and workspace_capture (clarification 1),
// whose claims occur inside workspace calls. Merge-back parks before its call;
// capture parks only after an actual busy. Both resume after successful return,
// before the next claim. Capture closes/deletes its writer first. A RAM step
// note preserves an owed resume across tail refusals without repeating either
// operation. No agents gate or mutex spans a workspace call. This ticket emits
// no scratch_observation or merge_back pending entries; their frozen kinds
// remain readable, with id = command_id equal to the F2 record's own identity.
//
// A workspace target whose binding is another context of the same agent is
// authorized for file.write and file.edit only, served through this turn's
// temporary of that task, forked from its acknowledged tip on the first write
// (D23); file.read and file.search require the turn's own binding, so a sibling
// never reads a task's dedicated scratch or its temporary through the file tool,
// and another agent's binding is always denied.
//
// A task context's first authorized file call (read, search, write or edit)
// creates its dedicated scratch before local admission. Only absence enters
// this path: an existing scratch retains the ordinary checks and outcomes.
// Safe paths and size bounds precede creation. A pure history-refreshed phase
// checks the selected grant, active task, parent turn, eligibility, live
// continuation and workspace registration before C2 and again after checkout.
// C2 publishes only at that phase's authorized ledger tail; a definite refusal
// removes its unrecorded candidate. Three moved tails requeue the tool.
// No agents mutex or gate spans UseScratch. Selected reads use OpenScratch,
// which cannot create a replacement after closure. A general context, or a
// sibling before the owning task's first file call, gets file_scratch_required.
// ScratchBinding remains read-only; creation grants no file or landing authority.
//
// First-use correction codes are file_scratch_required (denied), and
// file_git_unavailable, file_inputs_unavailable, file_inputs_stale,
// file_workspace_unverified and file_scratch_failed (unavailable). Each is
// fixed advice through owner inspection, never native error or path text.
// A poisoned store retains the ordinary host recovery path.
//
// Initialize/advance/park/resume/close take Service.mu for planned-tail CAS,
// never a scope gate. Atomic tools retain their successful reservation across
// resume and rerun the whole guarded phase before I/O/Submit, without acquiring
// an already-held scope gate. Gate order is agent, context, Service.mu,
// loopRuntime.mu, historyIndex.mu. Stops take the context gate before durable
// acceptance, cancellation or notification; native ending retains that gate
// through loop.end and owner.close. The first persisted stop wins. Callback
// origin, turn, operation, generation, phase, version and result identity must
// still match; stale callbacks cannot advance ready or reopen a terminal owner.
// Native dispatch preflight/replay enforce the same owner fence while old
// ownerless families retain their rules. Unknown owner tokens/outcomes stay
// inert, and terminal owner metadata is read through the history directory.
// F3-91 follows the same open-token rule: retained unsupported causes/members
// are inert, and later operations on them return ErrUnavailable without a write.
// Missing selected completion metadata has the same conservative interpretation
// until explicit reconciliation verifies it; see Service availability above.
//
// Open is inert. ReconcileLoop is explicit bookkeeping, before credential
// binding/EnableTurnLoop at executable startup, never model/tool/workspace
// execution. Hold 1 of the context gate refreshes and refuses live turns, then
// accepts the caller's exact owner-version preimage. Children reconcile with
// the gate released through existing paid/local/tool entrances. Hold 2
// rechecks owner identity, stops, native ending and children, then remains held
// through the native ending, loop.end and owner.close. Unknown paid exposure
// remains held. Recovery writes no owner.stop or same-state progress: a legacy
// unmatched bind uses the caller's owner.initialize; another phase uses its
// owner.reconcile; an already-reconciling owner defers that ID to owner.close.
// Same-ID retries are global receipt lookups only. A no-transition refusal has
// no receipt; typed recovery_pending permits unrelated contexts to start.
// Views copy saved phase/wait, owner identity/version, deadline, pending and
// effective counters without claiming that recovery_pending was a saved phase.
//
// Each new turn's input names the display titles of the agent's other admitted
// active contexts, sorted by context ID, and nothing else about them.
//
// # Model tools and catalogue
//
// At render the model sees whole versioned functions for which the caller
// holds at least one operation, without testing a target. tools_discover_v1
// and tools_invoke_v1 are offered together when any operation in the closed
// catalogue is held. No tools means no tool choice. The offer stays fixed
// for the turn; it neither grants authority nor constrains later grants.
// The web description lists exact sites in byte order and any public access.
// For agent-wide workspace rights, the matching descriptions name the
// registered folders and workspace IDs in ID order. The provider gets no
// parent paths, even for duplicate names. Missing registrations are omitted.
// Each description has a conservative 1,024-byte bound; a count replaces
// entries that do not fit. Checks include instructions for listing names.
//
// Every call is normalized first: a renderable correction is a static result
// using one tool count and no model call, while unrenderable arguments stop
// the turn. The authorizing chain is the byte-smallest qualifying current leaf
// (an exact web grant takes precedence over all public websites);
// it is rechecked after unlocked work and immediately before disclosure, so a
// revoked chain yields the fixed denied result even after its native effect
// committed. Unknown or inaccessible operations and targets, and passive
// requests without a qualifying chain, are journaled as unrecognized with the
// same fixed denied result. Discovery filters, counts and pages with one chain
// and records it as grant_id; an entry only another chain authorizes is not
// listed, although exact invocation checks its own chain.
//
// tool_result names the actual native receipt: local.end for file tools,
// command_ended for a command, or the native receipt for other effects. A definite
// refusal before commit (denied, unavailable, conflict, too_large, workspace
// busy or native invalid_argument) omits it only when a global command lookup
// proves the pre-minted command absent; Core never submits that command later,
// and Open reports one that appears as an integrity issue. Results are closed
// {schema,tool_id,status,data|error} objects within MaxResultBytes, and errors
// carry a code and optional correction fields or a bounded tool-specific cause.
//
// File tools open os.Root on the freshly validated writer or task scratch,
// then a root at the authorized prefix. Path components named .git in any
// case, links, reparse points and irregular entries are refused. Writes use a
// same-directory exclusive temporary file, flush, a rooted rename and a digest
// readback; new files are owner-only and existing modes are kept. A turn's
// writer holds Writer.Lease for each write; at turn end Core commits the
// observed scratch and merges a temporary scratch back, recording
// scratch_pending if that fails. This is a scoped trusted-host tool, not
// containment against a hostile same-user process.
//
// # Live text, secrets and replay
//
// DispatchPaidStreaming shares DispatchPaid's single dispatcher and adds a
// TextObserver for decoded text deltas only. Inside the pinned credential
// borrow an incremental gate holds back up to len(secret)-1 bytes across
// deltas, so a literal split over any number of callbacks never reaches a
// view; on a match it closes presentation, refuses capture with a fixed
// nonsecret reason and keeps the billing evidence. Live text is provisional,
// bounded by MaxLiveBytes per turn, attached atomically at its high-water mark
// and copied to at most eight nonblocking subscriptions of 64 chunks of at most
// 4 KiB; a full subscription closes with reattach_required. It never becomes
// the durable answer: a finished turn selects a final-message manifest of its
// last complete validated answer's text objects.
//
// After credential revocation releases the pinned secret, only closed producer
// metadata (fixed refusals, reference manifests and the final-message manifest)
// is published without a live scan. Content-bearing objects, such as owner
// input and tool requests and results, are refused, and a started turn ends
// failed with authority_lost rather than recovery_pending.
//
// A continuation sends the stored replay bytes once, byte exact, as the
// assistant replay member, followed by one tool_result per call in call order.
// Core first reads the replay object through ReadPaidObject for the same
// attempt and checks its observation's origin, parent turn, request digest,
// provider and model against the source record.
//
// # Turn loop limits
//
// providers.Request has no thinking or effort controls, so the static C3 route
// sends none. Replay of Anthropic signed or redacted thinking and of OpenAI
// encrypted reasoning is proven only against loopback streams carrying those
// artifacts; whether the providers accept the replayed bytes is unproved.
// TurnPolicy values are host safety settings, not performance bounds, and
// loopback runs prove local mechanics only. Restart never resumes a turn or
// re-executes a started tool; only explicit journal reconciliation may end it.
//
// One owner-authorized live OpenAI drill ran one tool turn through the turn
// loop and a Session (gpt-6-luna; two model calls; one tool dispatch). No live
// Anthropic request has been made, and none through the terminal: every other
// turn ran against loopback TLS/SSE with synthetic profiles, credentials and
// fixture usage counters, which are not provider
// tokenization. This is neither C3 exit evidence nor a capacity, latency,
// isolation or usefulness result; turn-loop timings are loopback mechanics
// under the PaidLimits in force (MaxActivePaid 3, MaxPreparedPaid 16 by
// default), with authority rechecked at every selection, effect and disclosure.
// A MergeBack failure at turn end records failed with scratch_pending and no
// final message, although the answer's paid text objects persist. A tool
// result can be unavailable while its native effect committed, when
// revocation refused publication; the model never sees that effect's facts.
//
// # Validated sequential promotion
//
// Owner Sessions expose promotion.prepare, promotion.request, promotion.status
// and promotion.cancel. Preparation authorizes the current origin, reads the
// workspace target without Service.mu, then reauthorizes and copies revision,
// activity and any receipt from the refreshed projection. No context gate is
// taken. Only a native receipt proves admission: an F7 binding alone reserves
// an ID but cannot show whether admission happened. A foreign receipt is
// denied and a read failure never establishes absence.
//
// SubmitLanding adds RequireIdle to the ordinary SubmitLauncher path, outside
// F7 and schema 13. Before binding and in the native tail preflight it refuses
// an unreleased turn, bound turn or continuation owner (land_turn_active), or
// an unfinished native promotion (land_active). A finished turn has advanced
// the expected revision. A changed head, missing scratch or pending merge-back
// gives land_changed only on this path. A stopping check of an ended request
// remains subject to the ordinary capacity rules.
//
// Admission records the native schema-13 command/receipt and immutable scratch
// capture, not acceptance. A matching command ID returns that receipt before
// checking today's runner, capacity or context revision. Launcher resolved /
// accepted likewise means native admission; promotion.status reports the later
// workspace outcome. Changed origin, arguments or expectation are mismatches.
//
// New admission requires the recovered validation runner and complete active
// required-check bodies before capture. In-flight admissions and native requests
// not yet assigned a validation share validation capacity with explicit checks.
// Moving a promotion into its run exchanges, rather than duplicates, its charge.
//
// One coordinator per workspace derives the committed train leader. No successor
// is prepared until the preceding promotion's validation has ended and released
// its lane. A changed generation runs the complete required-check list once, in
// order, as Core with its admission sequence/hash; equal trees end no_change
// without a fabricated validation. Completion passes only the validation ID and
// that request's own record sequence to workspace's evidence verifier. Failed
// sealed runs get a visibility attempt before ending the request/local suffix;
// passing runs need no disclosure to finalize. Busy or unavailable preparation
// and completion remain pending with a cause until an ordinary wake or explicit
// cancellation. There is no timer, speculative lookahead, revalidation loop,
// pass cache, waiver, paid call or scratch rewrite.
//
// Status returns only the originating context's live requests and most recent
// ending, or one requested identity. It retains validation disclosure rules:
// sealed/obsolete checks expose no verdicts or diagnostic identities; released
// history remains readable after its request ends while origin authority holds.
// Pre-intent cancellation durably stops its validation as promotion_cancelled;
// repeated/terminal cancellation writes no receipt. Once intent exists it is
// too_late. Closing a view or cancelling its turn never cancels a promotion.
//
// A natural turn of an origin with a native promotion request writes schema 3:
// schema 2's input members plus promotion_results and
// promotion_through_sequence. Results retain the origin's ending sequence,
// record hash, request ID and coarse state in ledger order, within the input
// bounds. The prompt shows only request IDs and coarse states. Selection verifies
// the native origin and ending against the replayed projection. Its cursor comes
// from the latest turn's input whose first paid dispatch intent committed; a
// pre-dispatch refusal consumes nothing. Replay retains that input reference,
// not a second persistent cursor. Other origins keep schema 1 or 2. A landing
// ending starts no turn or paid call.
//
// Host recovery reconciles validations before each workspace's promotions, then
// StartPromotions opens dispatch with any pending workspace cause retained.
// Startup continues while pending validation recovery also fences promotion
// admission with process_recovery_pending.
// Restart never reruns interrupted checks or reopens interrupted requests.
// StopValidations is the single stop entrance: freeze promotion dispatch, close
// validation Owners, then await already-begun finalizers before workspace closes.
//
// # Mid-turn checks
//
// checks_run_v1 is a fixed model function, not an Owner validation request or
// a landing gate. Its checks argument contains canonical workspace UUIDs and
// declared check names, with no duplicates and only one workspace. The producer
// runs that selection in declaration order. Its result is {run_id,purpose,
// checks}, with purpose mid_turn and a name, outcome, reason, output and
// truncated flag for every selected check, including an unrun suffix. These
// diagnostics are not evidence of landing acceptance. The validation package's
// mid-turn documentation describes the backend's limitations.
//
// Text comes from digest-verified published bodies, not released directories;
// a same-ID retry derives the identical result from those immutable bodies.
// Go failures put failed required-test and package output before the remaining
// output, including stderr; Python retains stderr order. Reserve all facts,
// then divide the remaining encoded JSON bytes equally among checks with text.
// Keep each longest rune-safe prefix, counting escapes, without redistributing
// unused shares. Omitted text sets truncated. If the worst facts alone cannot
// fit the pinned turn_policy.max_result_bytes, refuse checks_result_bound before
// a promise or capture. Only the matching tool_result carries diagnostics;
// neither live text, system instructions nor notices carry them.
//
// The shared pinned-credential guard checks every capture, Prepared and finish
// body, including the native receipt, before any member is published. Rejected
// finish content retains safe process facts but drops its artifact references,
// records incomplete/checks_content_invalid in both finish layers and stops
// the suffix with unavailable/checks_content_invalid. The model receives only
// the existing fixed unavailable refusal. Captures and Prepared inputs are
// guarded before their records; their rejection ends the run without those
// records. Raw audit artifacts remain unavailable through the model tool.
//
// Admission requires the live turn's own root scratch and checks.run, held
// explicitly or derived from a current version 1 full-root file.read grant.
// Taking checks leaves reading; taking read also stops checks derived from
// that read. An agent-wide read alone grants no checks. Prefix grants and
// foreign workspaces fail normal tool authority before a recognized
// checks.run starts. The same grant chain,
// continuation, eligibility and activated definitions are checked at admission,
// capture and each Prepared notification. Disclosure checks current authority
// again; a revoked grant gives the fixed denied result with the actual ending
// receipt, not the run's facts. An authorized undeclared name returns declared
// qualified names in declaration order, as an allowed string cut only between
// names to fit the result bound. Entries of the form <workspace-uuid>: retain
// their normalizer refusal but may supply that same authorized correction;
// an empty array names no workspace. A foreign workspace discloses no names.
//
// ValidationCapacity.mid_turn_checks is optional, without defaults. Its positive
// max_runs_per_turn, total_ms and stop_grace_ms bound admitted runs and their
// aggregate turn time; stop grace is strictly less than the total. Refused calls
// consume no run charge. A live ending charges elapsed milliseconds rounded up;
// an interrupted recovery ending without elapsed time charges its whole budget.
// An accepted tool/effect ID retry joins or returns that run without another
// capture, charge or launch. Unsupported hosts retain the tool but refuse before
// effects. Capacity, declaration and bound refusals carry their fixed reason and
// applicable setting name; a recording failure stops further mid-turn admission.
// The first admission phase holds the queue and pair place under Service.mu,
// releasing it on every exit without admission. A source-zero promise is never
// dropped after a later refusal: reentry reuses it. Busy history or eligibility
// holds remain unchanged, lost read authority stops as authority_lost, and
// shutdown, deadline or recording failure parks for the existing stop path.
//
// Requests, captures, check starts, check finishes and endings use schema-14
// F4-152 command/effect/receipt groups, with the binding and audit bodies pinned
// before their referencing records. A capture is private to its run beneath
// validation/runs/m<full run UUID>. It never observes or promotes the scratch.
// A writer opened only for a check is closed after capture and never added to
// the turn's writers; a check-only turn creates no unchanged observation or
// observation hook. A writer already owned by the turn remains untouched.
// Every launched check finishes before another begins. Assertion failures may
// continue the declared selection; cancellation, infrastructure failure and
// bounds cut the suffix and name all unrun checks.
//
// Landing validations and promotion reservations are the high-priority set.
// Mid-turn requests have their own queued and per-pair counts, but share the
// configured lanes and aggregate resource budgets. Low dispatch needs room
// after every high reservation and live low reservation, and cannot start while
// a recorded high validation request is queued for a lane. A promotion admission
// alone is not a queued request, but its reservation still counts against fit.
// A running check is never preempted for priority; between checks, a queued high
// request cuts the low suffix. Quarantined live roots retain their reservation
// but not a lane. Ended or held recovered runs
// retain neither a queue place nor a reservation.
//
// The scope gate precedes Service.mu for admission, capture rechecks, Prepared,
// finish, ending and disclosure. Cold history preflight may release Service.mu;
// its builder rederives current state, while post-Submit acknowledgement and
// projection installation remain locked. Capture, engine work, body publication,
// process recovery and directory release hold none of the service, turn or
// history locks. Started takes no service lock. The tool waits outside the
// scope gate and Service.mu, so turn cancellation can cancel and join its run.
// StopValidations cancels and drains these runs through the same stop entrance.
// A live interrupted run or a stopping validation runtime enters the loop's
// shutdown stop path before another model call.
//
// Session notices project each own-context check finish and run ending with
// its sequence, identities, outcome, reason and resource state, never bodies.
// A pre-admission refusal projects only its fixed result correction. Direct
// and detached terminals share bounded causes and fixed next actions; a live
// quarantine asks for host restart, not directory reuse. A body or append
// failure ends attached live subscriptions with a typed checks_recording_failed
// cause while preserving the underlying error class. Once the recovery-pending
// turn is evicted, a later attachment sees unavailable until host restart.
//
// After durable finishes and positive process closure, one release step releases
// engine results and the snapshot before checks.end. The ending records released,
// cleanup_pending, quarantined or not_started from that actual result; an
// unconfirmed native tree is never deleted or reused.
//
// ReconcileMidTurnChecks runs after validation attachment and before loop
// recovery even if the setting was removed. It never reruns a check. For an
// unfinished started check it first reconciles every existing host Owner root.
// An unconfirmed host root leaves the run untouched and its turn child_unended,
// reports the colony-relative directory, and holds only that context until a
// later startup confirms the root. It sets no validation recovery fence.
// Otherwise recovery records interrupted finishes without nested attempts.
// A closed native root, including one with cleanup pending, records native_state
// closed; every other reopen result, with or without an error, records
// quarantined, as does an absent native root. Recovery then records the
// interrupted ending. A prior positive finish is never revoked by a native
// reopen failure: its retained directory is cleanup_pending. Safe attempt and
// capture roots are removed; shared seeds and converters are untouched.
// A newly interrupted run reports checks_interrupted before any retained-root
// repair line. A later startup reports only remaining retention; an ended run
// whose directories are gone prints no recovery line. A second reconcile appends
// nothing. Loop recovery then closes ended tools and turns before landing
// validation recovery. Mid-turn dispatch waits for both reconciliations, not for
// held runs.
//
// # Durable validation runner
//
// Owner Sessions expose validation.request, validation.status and
// validation.cancel, not model tools or new grants. Request subjects are the
// context's own acknowledged observation, a cumulative generation or canonical
// tree. Current authority precedes global command-ID retry and mutable setup;
// explicit requests with distinct command IDs run fresh attempts. Every required
// check runs in declared order, including checks after an assertion failure.
// Infrastructure, cancellation or stale-source failures stop the batch and name
// unlaunched checks.
//
// validation.reproduce also uses Owner Sessions, accepting only an incident ID,
// expected incident version and same_subject or adjacent mode. It authorizes the
// origin and reserves the complete retained-source plan against
// incident_executions before any launch.
//
// An activated observation.committed hook runs only after the live turn's
// durable finish, outside turn locks, on its retained acknowledged observation.
// A source/hook pair produces one request or durable hook refusal. Replay never
// fires hooks, and a hook never changes the turn's outcome.
//
// ValidationCapacity is optional, has no default, and bounds lanes to four.
// QueuedJobs includes running batches; JobsPerPair is per workspace/context.
// Aggregate reservations precede materialization and remain until the batch's
// terminal commit and positive process closure. Each attempt publishes its bodies
// and durable finish/evidence, then releases its root before the next check.
// Workspaces rotate fairly; checks within one batch are sequential. Memory and
// CPU are admission budgets, not enforcement.
//
// Run roots are validation/runs/<last 8 hex digits of run_id>, with subject/,
// state/ and processes/ beneath them. Dependency seeds are owner-populated,
// read-only validation/dependencies/<first 16 lowercase hex digits of
// dependency_manifest_sha256>. Go manifest pins are verified once per process,
// root and manifest digest, with metadata rechecks before later attempts, as
// package validation documents; a Python interpreter is verified each time.
// The landing Go route keeps its build-cache seed at validation/runs/g<64 hex>;
// a building attempt temporarily holds seed-* beneath its run root. See package
// validation for the seed recipe, verification and cold fallback. The engine
// never infers an ambient module cache or downloads a missing dependency seed;
// a missing or mismatched dependency seed is environment_unavailable.
//
// Source resolution holds no lease. Completed evidence remains an audit of its
// exact recorded tree after that source is released, but a stale terminal guard
// makes the request unavailable; it does not discard or reuse that evidence.
// Generation results start sealed, including to their original context. Release
// needs the exact durable predecessor, current source and current authority.
// Obsolete withheld results never release; safely released history stays history.
// Status, Since, artifact reads and model artifact projection share
// validationVisibleTo. A read may publish visibility bookkeeping, never execute.
//
// ValidationStartupReason reports the attached capability; startup names the
// disabled reason and next step once if capacity is absent or the host unsupported.
// AttachValidations is inert. ReconcileValidations follows loop recovery and
// precedes credential binding. It reconciles recorded native Owners, records
// interruption/closure and removes safely closed leftover roots, never executing
// checks. Unconfirmed closure or failed root cleanup keeps the batch stopping
// and fences new validation and promotion admission (process_recovery_pending)
// until restart retries recovery, without blocking startup or unrelated turns.
// StopValidations records stopping before cancellation, joins
// live Owners, then permits service closure.
// Recovery cannot infer a proof from a removed native fence. A crash after
// fence removal but before Core's closure commit remains quarantined.
//
// F1 retains a canonical admissible failure and incident without scheduling,
// provider calls or field writes. Its exact rational required-count calculation
// is outside Service.mu and bounded to n <= 100000. Larger policies refuse
// policy_unavailable before any record requiring n; no floating point is used.
//
// SetTaskList and TaskListStatus are trusted colony-owner operations. Only a
// newly committed on or resume arms this host. Replay restores limits, starts
// and paid exposure but leaves a recorded on paused; retrying a recorded
// command does not arm it. A fresh resume retains the deadline, counted turns
// and all settled and still held charges. Only list turns spend that allowance.
//
// At a boundary the turn loop prefers unfinished active work, otherwise it
// scans current assignments in task-ID order. It uses the assignee's context,
// rights and description, and completes a submission with that same subject.
// Completion is the agent's claim, not a check or a landing. An unrepresented
// dependency tip or an older dependent scratch stops work without replacing it.
// No list starts on a new assignment or a landing. The list deadline prevents
// another admission; an admitted turn keeps its own deadline. A busy admission
// retries the recorded turn ID; after admission the start worker waits without
// a scope gate or lock and never repeats an admission or committed bind.
//
// An owner message can use another free context and turn slot. A busy message
// holds the next list start, not an already admitted turn. The next admitted
// owner message takes the floor through its ending. A message in the assigned
// context resumes and starts a task waiting for input or an explicit decision;
// neither review nor dependency waits are cleared. Off lets an admitted turn
// finish. Stop cancels it: after stop returns no dispatch intent is committed
// for that turn. An existing intent counts as sent even if the request never
// left the host; its hold remains until the ordinary paid evidence releases it.
//
// After an agent's first on, a task turn with no answer or owed tool result
// yields when its task leaves active under the same assignment. That and a
// list money refusal release native work with no final message. The boundary
// applies to owner messages too, even with the list stopped.
package agents

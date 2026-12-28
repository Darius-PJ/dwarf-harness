// Package setup implements the owner's reviewed configuration operations and
// the F3-150 configuration fold. It grants no authority, admits no turn, creates
// no implicit capacity or spend terms, and never calls a provider.
//
// Review accepts the strict JSON form of the corresponding Input type, reads
// native facts, allocates immutable command/object identities and expands the
// finite context policy. A context selector on route set, credential bind,
// task create or task start resolves the configured references into the review.
// For a search profile the context selects only the credential scope. Review
// refreshes a unique search route for that scope, provider and model, or
// allocates a new route. The context's own model route is not changed.
// Task start reviews one native owner task.start, comparing the waiting task's
// version and assignment. Apply requires the assignee's current turn.start
// grant, admits no turn, and writes no F3-150 setup record.
// Every apply request is built from that review. Small artifact bytes are
// embedded with their exact size and SHA-256. Large check manifests remain
// external until first publication; their digest and size are revalidated before
// any effect. Once published, retries need neither those files nor the source
// defining tree. Checks permanently pin the complete named body set before
// requesting or replacing native activation, then advance it once without
// bypassing scheduled eligibility or unresolved finalization.
// No input contains a secret. Credential binding delegates source resolution
// to agents; its review explicitly discloses the later-start reread.
//
// WriteReview creates new files with 0o600 and never replaces a file. On POSIX
// the mode is owner-only; Windows ignores the modes, and the ACL the directory
// inherits applies, exactly as for colony files. The review contains no secret.
// Its digest covers its format/schema, colony identity and directory, operation,
// ordered typed steps, and ordered artifact identities. JSON indentation and
// object-member order are not significant. Apply requires the complete digest,
// verifies every embedded byte before effects, and refuses a changed directory.
// Each native and setup step has its own command ID. Partial application is
// resumed with the original review, not a newly reviewed command.
//
// Services are borrowed from a serialized owner host. Apart from colony create,
// setup neither opens nor closes them. Native workspaces retain native-minted
// IDs. Only an exact revision/digest match completes a workspace's interrupted
// native effect. A duplicate setup command returns its original receipt before
// current native revision, repository or body availability checks.
//
// LoadConfiguration runs immediately after ledgerstore.Open, before agents or
// workspace open. Only a first-commit colony.create group selects managed mode.
// Managed contexts come exclusively from context.set, not native registration.
// Historic turn-policy bounds remain readable; current bounds apply only to
// new configuration. Host-settings bytes remain opaque here for the host's
// versioned decoder. Legacy settings are selected, never imported or merged.
//
// Failure exposes stable safe causes and remediation commands while preserving
// native errors.Is/errors.As chains. Errors and receipts contain no instructions,
// profile/source contents, credential locators or secret-derived material.
// The agent_exists cause means an agent with that name already exists; review
// agent create with a distinct name. Names do not grant authority.
//
// Doctor uses only ledgerstore.InspectColony, agents.Inspect and
// workspace.InspectState. It binds/releases each distinct configured credential
// source once, without creating a credential version, admitting work, reserving
// capacity, sampling a persisted clock, repairing a file or calling a provider.
// Independent sections continue after failures (legacy configuration stops with
// one finding); unavailable dependencies become
// not_run. Sound means all seven sections ran, at least one configured context
// exists, every task-bound context's task is active, and there is no error/not_run
// finding: setup readiness, not a promise of future capacity, successful
// checks/model calls or release readiness. A waiting, ready task produces
// task_not_started with fix task start; an active task produces no task finding.
//
// Doctor JSON schema 1 is {schema,colony_id?,through_sequence?,status,findings}.
// A finding contains section, target_kind, target_id?, code, severity, member,
// fix_command, prerequisite?, revision?, record_sha256?, capacity? and spend?. Absent optional
// members are omitted, never null. Status is sound or problems; severity is info,
// error or not_run. Sections order identity/setup, repositories/process fences,
// checks/activation, agents/contexts/tasks, routes/sources, authority/budgets,
// remaining startup prerequisites. Findings sort by section, UUID bytes, code,
// target kind and member. Text output carries the same values.
//
// Capacity contains limits? (ledger.Capacity), held?/used?/available? (native
// agents.Exposure: TurnSlots, LocalSlots, BufferBytes, LocalUnits), band? or
// validation? (workspace.ValidationCapacity: lanes, queued_jobs, jobs_per_pair,
// materialized_bytes, output_bytes, memory_bytes, processes, cpu_units, per_job,
// incident_executions, mid_turn_checks). The validation row carries only
// configured values and its startup revision; per_job contains the same five resource limits.
// Spend contains terms (enabled, mode, ceiling_micros?, period_kind,
// warning_ppm?), period, held_micros, settled_micros, available, warning, fenced
// and observed_utc_ns. Exposure microdollars are decimal integer strings, avoiding
// overflow; configured ceiling_micros is an integer. Revision is the native
// account/route/workspace revision or pending activation sequence. RecordSHA256
// is only the native active activation record hash, for the next checks review's
// expected_active_hash. Only fixed codes/enums, IDs, that ledger record digest and
// configured/native numeric values are emitted, never paths, source locators,
// arbitrary errors, profile bodies or secrets.
package setup

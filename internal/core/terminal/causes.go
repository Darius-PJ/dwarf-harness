package terminal

import (
	"fmt"
	"io"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// WriteCommandRecovery distinguishes an interrupted call from a later
// cleanup attempt. A quarantine is never described as a successful stop.
func WriteCommandRecovery(w io.Writer, r session.CommandRecovery) error {
	_, err := fmt.Fprintln(w, commandRecoveryText(r, false, Plain))
	return err
}

func (r *runner) commandRecovery(reports []launcher.CommandRecovery) {
	for _, v := range reports {
		m := message{}
		m.sequence("command", v.Sequence)
		r.folderMessage(m, "command.recovery="+toolsLogList(v), commandRecoveryText(session.CommandRecovery(v), false, r.cfg.Format))
	}
}

func commandRecoveryText(r session.CommandRecovery, historical bool, format Format) string {
	return recoveredCommand(r, historical, format, " at "+folderQuote(r.Directory), "")
}

func recoveredCommand(r session.CommandRecovery, historical bool, format Format, location, missingFiles string) string {
	line := fmt.Sprintf("Command @%d (%s)", r.Sequence, escape(r.Agent))
	if r.Interrupted {
		line += " was cut off when the host stopped."
	} else {
		line += "."
	}
	switch {
	case historical && r.Closure == "unconfirmed":
		line += " At recovery, the host couldn't confirm that its processes had ended. It kept the working copy" + location + "."
	case r.Closure == "unconfirmed":
		line += " This start couldn't confirm that its processes ended; its working copy is kept" + location + " and checked again at the next start."
	case historical && r.Cleanup == "pending":
		line += " Every process had ended, but the host couldn't remove the working copy" + location + " during recovery."
	case r.Cleanup == "pending":
		line += " Every process has ended, but its working copy" + location + " couldn't be removed yet. The next start tries again."
	case historical:
		line += " Every process had ended and the working copy was removed."
	default:
		line += " Every process has ended and its working copy is removed."
	}
	if missingFiles != "" {
		return line + missingFiles
	}
	if r.Interrupted && (r.Closure != "unconfirmed" || r.Applied+r.Unknown != 0) {
		count := quantity(int64(r.Applied), "file", "files")
		switch {
		case r.Unknown != 0:
			line += fmt.Sprintf(" %s had been returned; %d couldn't be confirmed.", count, r.Unknown)
		case r.Applied == 0:
			line += " No files had been returned."
		case r.Project:
			line += " " + count + " had been returned to the working copy; the others were not."
		case format == Log:
			line += " " + count + " had been returned (/changes " + escape(r.Agent) + "); the others were not."
		default:
			line += fmt.Sprintf(" %s had been returned; the others were not. Type /changes @%d to see which.", count, r.Sequence)
		}
	}
	return line
}

// WriteFolderRecovery reports the on-disk decision, not the stopped tool's
// later unavailable result. No absolute location or tool ID is printed.
func WriteFolderRecovery(w io.Writer, r session.FolderRecovery) error {
	_, err := fmt.Fprintln(w, folderRecoveryText(r))
	return err
}

func (r *runner) folderRecovery(reports []launcher.FolderRecovery) {
	for _, v := range reports {
		m := message{}
		m.sequence("change", uint64(v.Change))
		r.folderMessage(m, "recovery="+toolsLogList(v), folderRecoveryText(session.FolderRecovery{
			Agent: v.Agent, Folder: v.Folder, Path: v.Path, NewPath: v.NewPath,
			Change: uint64(v.Change), RestoreOf: uint64(v.RestoreOf), Outcome: v.Outcome, Reason: v.Reason,
			Created: v.Created, Deleted: v.Deleted, EarlierContent: v.EarlierContent, Kept: v.Kept,
		}))
	}
}

func folderRecoveryText(r session.FolderRecovery) string {
	who := escape(r.Agent) + "'s change"
	if r.RestoreOf != 0 {
		who = fmt.Sprintf("Your restore of @%d", r.RestoreOf)
	}
	line := fmt.Sprintf("%s to %s in %s was cut off when the host stopped. ", who, folderQuote(r.Path), escape(r.Folder))
	switch r.Outcome {
	case "applied":
		state := "The new file is in place"
		if r.Deleted {
			state = "The file is gone"
		} else if r.NewPath != "" {
			state = "The file is now at " + folderQuote(r.NewPath)
		}
		line += fmt.Sprintf("%s (change @%d).", state, r.Change)
	case "not_applied":
		if r.Created {
			line += "The name is still free; nothing was changed."
		} else {
			line += "The old file is in place; nothing was changed."
		}
	default:
		if r.RestoreOf != 0 {
			who = fmt.Sprintf("your restore of @%d", r.RestoreOf)
		}
		line = fmt.Sprintf("It is unknown whether %s to %s in %s went in: the file now holds something else, or couldn't be checked. Look at the file.", who, folderQuote(r.Path), escape(r.Folder))
		if r.Kept {
			condition := "if the file is exactly what " + escape(r.Agent) + " wrote, or after you move the file away"
			if r.Deleted {
				condition = "if the name is free"
			} else if r.RestoreOf != 0 {
				condition = "if the file matches the restore, or after you move the file away"
			}
			line += fmt.Sprintf(" The earlier content is kept: /restore @%d puts it back %s.", r.Change, condition)
		} else if r.EarlierContent {
			line += " The earlier content is no longer kept."
		} else {
			line += fmt.Sprintf(" See change @%d in /changes.", r.Change)
		}
	}
	return line
}

// HostCause is fixed public text. Callers supply codes, never native errors,
// settings values or locators. The table is shared by executable and terminal.
// Task first-use advice covers file_scratch_required, file_git_unavailable,
// file_inputs_unavailable, file_inputs_stale, file_workspace_unverified and
// file_scratch_failed. Failed tool events print their exact /cause selector.
type HostCause struct{ Cause, Next string }

const landingWarning = "Python tests and Go test binaries run in an offline sandbox. Git, Go builds and Go output conversion still run under your account."

const heldCheckNext = "Restart in the same Windows session to retry recovery. Don’t delete the held files."

var heldCheck = HostCause{"The host couldn’t confirm that the check stopped. Its files and capacity are being held.", heldCheckNext}

// Shared by released check reports and both presentation formats. Look up
// only trusted, scoped reasons, never fragments of a test's own output.
var checkRepairs = map[string]HostCause{
	"checks_storage_exposed":             {"The sandbox can’t safely use the colony’s storage permissions.", "Use private colony storage, then try again."},
	"checks_staging_capacity":            {"The project files and programs this check needs are more than DwarfHarness may copy.", "Include fewer files, or review the space allowed for one check."},
	"checks_sandbox_unavailable":         {"The sandbox couldn’t start this check.", "Check the runtime installation and the length of the project’s paths."},
	"checks_execution_incomplete":        {"The sandbox started the check but couldn’t confirm its result.", "Review the check output before trying again."},
	"checks_profile_unbound":             {"An interrupted check may have left a sandbox profile behind. DwarfHarness can't prove that it's its own, so it leaves it alone.", "It blocks nothing, and you don't need to do anything."},
	"checks_integrity":                   {"A protected check file changed or couldn’t be verified.", "Restore the check inputs and try again."},
	"checks_limit_processes":             {"The check reached its process limit.", "Reduce simultaneous child processes or review the check’s limit."},
	"checks_limit_cpu":                   {"The check reached its CPU time limit.", "Reduce its work or review its CPU time limit."},
	"checks_limit_memory":                {"The check reached its memory limit.", "Reduce its memory use or review the check’s memory limit."},
	"timeout":                            {"The check ran out of time.", "Reduce its work or review its time limit."},
	"output_truncated":                   {"The check produced too much output.", "Reduce its output or review its output limit."},
	"checks_cleanup_failed":              {"The check stopped, but its private files still need cleanup.", "Restart the host to retry cleanup."},
	"checks_build_unavailable":           {"The host couldn’t build the Go test binary.", "Check the pinned Go installation and the project’s paths."},
	"checks_converter_unavailable":       {"The host couldn’t prepare the Go output converter.", "Check the pinned Go installation and the project’s paths."},
	"checks_conversion_failed":           {"The host couldn’t convert the Go test output.", "Check the converter and the check output."},
	"checks_seed_recovery_pending":       {"The host couldn’t confirm that the Go seed build stopped.", heldCheckNext},
	"checks_build_recovery_pending":      {"The host couldn’t confirm that the Go test build stopped.", heldCheckNext},
	"checks_converter_recovery_pending":  {"The host couldn’t confirm that the Go converter build stopped.", heldCheckNext},
	"checks_conversion_recovery_pending": {"The host couldn’t confirm that Go output conversion stopped.", heldCheckNext},
	"checks_host_recovery_pending":       heldCheck,
	"checks_recovery_pending":            heldCheck,
	"process_recovery_pending":           heldCheck,
	"validation_recovery_pending":        heldCheck,
}

const hostIncludeAdvice = "This Go check was not built: an assembler include or input is outside the supported private build files. Use a simple header name in the same package or a pinned Go header, then run the check again. No outside include was opened."

var hostCauses = map[string]HostCause{
	"required_authority_missing":        {"the session has no authority for this operation", "inspect its grants before sending new work"},
	"eligibility_held":                  {"the session has no authority for this operation", "inspect its grants before sending new work"},
	"route_missing":                     {"no paid route is configured for this origin", "configure the intended route before explicitly starting new work"},
	"route_revision":                    {"the configured paid route changed", "inspect the current route before explicitly starting new work"},
	"credential_missing":                {"the required credential is not resident in this host", "bind the intended credential before explicitly starting new work"},
	"spend_ceiling_missing":             {"the required scope has no spend ceiling", "review that scope's spend settings before explicitly starting new work"},
	"spend_disabled":                    {"spending is disabled for the required scope", "review that scope's spend settings; no retry is automatic"},
	"paid_violation":                    {"the scope is fenced after a paid bound violation", "reconcile the recorded provider evidence before explicitly changing the fence"},
	"budget_exposure":                   {"the required scope has insufficient remaining exposure", "inspect that scope's ceiling, charges and open holds before new work"},
	"credential_denied":                 {"the recorded provider response refused the credential", "inspect /service and the credential scope before new work"},
	"scoped_denied":                     {"the recorded provider response denied this account route", "inspect /service and its recorded scope before new work"},
	"quota_exhausted":                   {"the recorded provider response reports account quota exhaustion", "inspect /service and provider account funding before new work"},
	"rate_limited":                      {"the recorded provider response reports a rate limit", "inspect /service and the recorded reset condition"},
	"overloaded":                        {"the recorded provider response reports overload", "inspect /service before an explicit later attempt"},
	"unreachable":                       {"a recorded source establishes provider unreachability", "inspect /service and its source; do not infer restoration from silence"},
	"owner_money_exhausted":             {"the recorded service source establishes a money limit", "inspect /service and the named scope's recorded exposure"},
	"service_cause_unsupported":         {"this build does not interpret the recorded service cause", "use a supporting build and inspect /service"},
	"checks_native_quarantined_unknown": {"a check's native containment is unconfirmed; this notice does not establish host liveness", heldCheckNext},
	"cursor_gap":                        {"this position cannot continue the verified event stream", "take a new authorized snapshot; no work was acknowledged"},
	"snapshot_failed":                   {"the snapshot did not complete; its height was not adopted and the event stream stopped", "use /reconnect to reload before new work"},
	"recovery_unavailable":              {"the recovery operation is unavailable in this host or connection", "use matching builds; shut down with the host's build before replacing it"},
	"live_reset":                        {"the live snapshot was shorter than the previous provisional text", "old provisional text was discarded; inspect the replacement or durable answer"},
	"live_stream_lost":                  {"the former host's partial stream no longer exists", "inspect durable status; a restart does not recover that stream"},
	"disconnected":                      {"this view has no authenticated ready connection", "use /reconnect; nothing queued will be replayed"},
	"outcome_unknown":                   {"the connection ended before the command's answer", "inspect its original request or turn, or explicitly resend identical /send; do not replace its ID to retry"},
	"not_sent":                          {"the command was not sent and will not be replayed", "use /reconnect, then send it again only if it is still wanted"},
	"selection_unavailable":             {"the former selected context is not enabled now", "choose an explicit current /context"},
	"unauthorized":                      {"this terminal uses another sign-in session or a restricted token", "use the colony owner's unrestricted sign-in session"},
	"request_unauthorized":              {"the session has no authority for this operation", "inspect its grants before sending new work"},
	"incompatible":                      {"the running host uses a different build of dwarf-harness", "use /shutdown in a window of that build or run dwarf-harness --colony-dir DIR --shutdown with that build and the same colony directory, then start again"},
	"wrong_colony":                      {"the endpoint belongs to another colony", "select the intended colony and start again"},
	"busy":                              {"the host's connection or request capacity is occupied", "close an unused view or wait, then try explicitly"},
	"protocol_error":                    {"the host connection sent an invalid protocol frame", "use matching builds and reconnect"},
	"no_host":                           {"no host is running", "start with --host --no-terminal; add --settings only for a legacy colony"},
	"host_running":                      {"a host is running; offline inspection has not run", "use --shutdown, then doctor"},
	"colony_in_use":                     {"another owner holds the colony; inspection has not run", "use --shutdown or close the direct owner, then doctor"},
	"non_host_holder":                   {"the colony is held by a program that is not an answering host", "close that program before starting a host"},
	"host_timeout":                      {"the host did not answer within the transport guard", "check the host and reconnect"},
	"host_stopping":                     {"the previous host is finishing shutdown", "retry the start after shutdown finishes"},
	"host_connection_lost":              {"host connection lost; this does not cancel work in the host", "use /reconnect to inspect its state"},
	"closure_unconfirmed":               {"the host did not confirm closing", "the next start reports what is held"},
	"stale_revision":                    {"the host, context or turn changed since the command was prepared", "read status and send a new command"},
	"command_mismatch":                  {"the command ID already names different work", "inspect the original request or use a new command ID"},
	"invalid_binding":                   {"the requested session binding is not valid", "select a currently enabled context"},
	"invalid_command":                   {"this operation or its arguments are not supported", "use an available command"},
	"not_ready":                         {"the host is not ready for this operation", "watch its state before sending new work"},
	"in_progress":                       {"the original command is still in progress", "inspect its status without submitting replacement work"},
	"recovery_pending":                  {"Core has not confirmed recovery of the operation", "inspect the retained request and recovery conditions"},
	"held":                              {"the agent is held by its current eligibility", "inspect eligibility before sending new work"},
	"unavailable":                       {"the requested host operation is unavailable", "inspect host status before retrying explicitly"},
	"too_large":                         {"the request or result exceeds the protocol limit", "request a smaller page or send smaller input"},
	"closed":                            {"the connection or operation is closed", "reconnect and inspect the original request"},
	"stale_page":                        {"the state changed between pages", "start a fresh status query"},
	"startup_failed":                    {"host startup did not complete", "correct the reported startup stage before starting again"},
	"no_startup_result":                 {"no startup result was received", "check the executable and start again"},
	"endpoint_failed":                   {"the owner-local endpoint could not be secured", "check owner access without broadening endpoint permissions"},
	"discovery_failed":                  {"the host discovery could not be safely published", "check the colony's private run directory"},
	"spawn_failed":                      {"the detached host could not be started", "check executable access and start again"},
	"validation_disabled":               {"validation disabled: validation_capacity is not configured", "use startup set for a managed colony, or add validation_capacity to the legacy settings file"},
	"unsupported_platform":              {"validation disabled: this platform cannot run validation", "restart Core on a supported platform"},
	"validation_interrupted":            {"validation was interrupted by the previous host exit", "inspect validation.status before requesting new work"},
	"file_scratch_required":             {"this context cannot create the task's scratch", "use the task's own context, or let it make an authorized file call before a sibling writes"},
	"file_git_unavailable":              {"the required Git executable is unavailable", "restore the required Git executable and run doctor before new work"},
	"file_inputs_unavailable":           {"the pinned workspace inputs are unavailable", "restore retained input bodies or review workspace inputs while the host is stopped"},
	"file_inputs_stale":                 {"the workspace's Git or input identity changed", "review and apply workspace inputs while the host is stopped; no reapproval is automatic"},
	"file_workspace_unverified":         {"the repository or its canonical main cannot be verified", "repair workspace registration and inputs, keep main present and not checked out, then run doctor"},
	"file_scratch_failed":               {"the task scratch could not be created", "check repository and storage access and free space, run doctor, and restart the host to reconcile leftovers"},
	"checks_disabled":                   {"mid-turn checks disabled: validation_capacity.mid_turn_checks is not configured", "configure mid_turn_checks.max_runs_per_turn, mid_turn_checks.total_ms and mid_turn_checks.stop_grace_ms explicitly before starting new work"},
	"checks_invalid_names":              {"the check names are invalid", "use exact declared qualified names from one authorized workspace"},
	"checks_undeclared":                 {"a selected check is not declared", "use only the supplied authorized qualified names"},
	"checks_read_scope":                 {"the check lacks current full-root read authority", "have the owner review the existing workspace grant; no grant is automatic"},
	"checks_run_bound":                  {"this turn's check-run count is exhausted", "do not retry in this turn; start new work explicitly if wanted"},
	"checks_time_bound":                 {"this turn's checks time or deadline is exhausted", "do not retry in this turn; start new work explicitly if wanted"},
	"checks_result_bound":               {"the selected checks' result facts exceed the pinned result limit", "select fewer checks or have the owner review turn_policy.max_result_bytes"},
	"checks_input_bound":                {"the check inputs exceed their configured bound", "reduce the declared inputs or have the owner review the named limit"},
	"checks_queue_full":                 {"shared checks queue or pair capacity is occupied", "wait for an explicit later opportunity or review the named configured dimension"},
	"checks_native_capacity":            {"native check capacity is occupied or insufficient", "wait for an explicit later opportunity or review the named validation_capacity dimension"},
	"checks_priority_waiting":           {"higher-priority validation is waiting; the remaining checks did not run", "use only an explicit later natural opportunity; there is no automatic retry or promised refund"},
	"checks_policy_changed":             {"the run's declared policy changed", "resolve the changed policy before explicitly starting new work"},
	"checks_inputs_invalid":             {"the declared check input or environment is unavailable or invalid", "repair the declared input; for environment_unavailable review the pinned environment and validation_capacity.per_job; no automatic refresh or retry"},
	"checks_host_include_denied":        {"the assembler input check refused the build", hostIncludeAdvice},
	"checks_failed":                     {"the check did not pass", "inspect the owner-retained output and repair its source or declared environment"},
	"checks_finished":                   {"the recorded check work finished", "inspect each check's actual outcome; this is not a landing approval"},
	"checks_cancelled":                  {"the checks were cancelled, not passed", "start new work explicitly if wanted"},
	"checks_content_invalid":            {"check content was withheld by the credential/content guard", "remove sensitive or invalid output before explicitly starting new work"},
	"checks_stopping":                   {"validation is shutting down", "wait for shutdown to finish; no new model call or automatic retry follows"},
	"checks_capture_busy":               {"the task scratch cannot be captured while another context owns it", "finish the existing writer before an explicit later opportunity"},
	"checks_native_quarantined_live":    {"native closure and reuse are unproved; the reservation remains held", "preserve the run, stop affected work and restart the host for native recovery; restart does not promise to clear quarantine"},
	"checks_interrupted":                {"mid-turn checks were interrupted by the previous host exit", "inspect the retained run; start new work explicitly if wanted"},
	"checks_native_quarantined":         {"a check's process wasn't confirmed stopped; its directory is retained until recovery", heldCheckNext},
	"checks_recording_failed":           {"a check's journal could not be completed; its live reservation remains held", "stop affected validation and repair storage before restarting the host"},
}

var validationNext = map[string]string{
	"checks_host_include_denied": hostIncludeAdvice,
	"lock_changed":               "adopt an environment that matches the changed file, or take the file off the list",
	"runtime_mismatch":           "correct the declaration or restore the approved interpreter",
	"unittest_load_error":        "repair the import or the inventory; a suite that needs pytest is unsupported in this release",
	"unittest_fixture_error":     "inspect the retained output and repair the fixture",
	"unittest_runner_error":      "inspect the retained output; report a harness defect if the suite is ordinary",
	"unsupported_adapter":        "install support; this build runs go-test-json and python-unittest checks only",
}

var promotionCauses = map[string]HostCause{
	"land_turn_active":           {"the context has an unfinished turn", "wait for the turn to end before landing again"},
	"land_active":                {"the context already has a running landing", "read promotion.status before landing again"},
	"land_changed":               {"the context's landing head changed", "read promotion.status and land again from the current head"},
	"source_permissions":         hostCauses["request_unauthorized"],
	"eligibility_held":           hostCauses["request_unauthorized"],
	"no_validator":               {"no landing validator is attached", "configure validation_capacity and restart Core"},
	"validation_disabled":        hostCauses["validation_disabled"],
	"unsupported_platform":       hostCauses["unsupported_platform"],
	"invalid_capacity":           {"validation capacity is not valid", "correct validation_capacity and restart Core"},
	"queue_full":                 {"the validation queue is full", "inspect pending validation work and cancel unwanted work before submitting again"},
	"pair_limit":                 {"this context has reached its validation limit", "inspect its pending validation work and cancel unwanted work before submitting again"},
	"capacity_reserved":          {"validation capacity is reserved for other work", "inspect pending work and available capacity before submitting again"},
	"ledger_tail":                {"admission could not retain the current ledger tail", "read current status before explicitly submitting again"},
	"no_active_policy":           {"no active checks policy is available", "review and activate a checks policy before submitting again"},
	"definition_unavailable":     {"a required check definition is unavailable", "repair and activate the required check definitions before submitting again"},
	"environment_unavailable":    {"a required validation environment is unavailable", "restore its pinned toolchain and dependency seed before submitting a new request"},
	"checks_host_include_denied": hostCauses["checks_host_include_denied"],
	"policy_unavailable":         {"the checks policy cannot be used", "inspect and repair the active checks policy before submitting again"},
	"required_check_failed":      {"a required landing check failed", "fix the change and submit a new promotion request"},
	"validation_nonpassing":      {"validation did not establish a passing landing", "inspect the validation result, correct its cause and submit a new promotion request"},
	"evidence_unavailable":       {"the landing's required evidence is unavailable", "inspect validation status and restore the retained evidence before requesting new work"},
	"validation_cancelled":       {"the landing validation was cancelled", "inspect the request and submit a new promotion request only if the change is still wanted"},
	"requirements_changed":       {"the active landing requirements changed", "cancel this request; requirements refresh is not available in this build"},
	"predecessor_not_current":    {"the landing predecessor is no longer current", "inspect promotion status and submit a new request from the current head"},
	"generation_not_current":     {"the validation generation is no longer current", "inspect promotion and validation status before submitting replacement work"},
	"integration_unavailable":    {"the landing integration is unavailable", "inspect workspace and validation readiness before submitting again"},
	"dependency_failed":          {"a predecessor landing did not succeed", "inspect the failed predecessor, repair the change and submit a new promotion request"},
	"interrupted":                {"the landing was interrupted", "inspect its durable status before submitting a new promotion request"},
	"closure_unconfirmed":        heldCheck,
	"writer_unfenced":            {"recovery has not fenced the previous writer", "restart Core through normal reconciliation and inspect promotion.status; do not assume acceptance"},
	"finalization_pending":       {"landing finalization remains unresolved", "restart Core through normal reconciliation and inspect promotion.status; do not assume acceptance"},
	"proof_unavailable":          {"landing recovery proof is unavailable", "restart Core through normal reconciliation and inspect promotion.status; do not assume acceptance"},
	"origin_unavailable":         {"the requesting origin is unavailable", "select an enabled context and inspect its grants before submitting again"},
	"promotion_recovery_pending": {"promotion recovery remains pending", "restart Core through normal reconciliation and inspect promotion.status; do not assume acceptance"},
	"request_in_flight":          {"this request is already in flight", "inspect promotion.status for its original ID before explicitly cancelling or retrying"},
	"runner_unavailable":         {"the validation runner is unavailable", "restore the configured validation runner before submitting a new request"},
	"unsupported_adapter":        {"the check adapter is unsupported", validationNext["unsupported_adapter"]},
	"capacity_exceeded":          {"the check exceeds configured validation capacity", "reduce its declared resource limits or configure sufficient capacity before submitting a new request"},
}

// PromotionCauseFor returns fixed text, including a generic owner action for
// lower-layer reasons. The boolean identifies known tokens for refusal callers.
func PromotionCauseFor(reason string) (HostCause, bool) {
	if cause, ok := checkRepairs[reason]; ok {
		return cause, true
	}
	if cause, ok := promotionCauses[reason]; ok {
		return cause, true
	}
	cause := HostCause{"the operation could not establish the required conditions", "inspect the workspace and validation result, correct the reported condition and submit a new request only if still wanted"}
	if next, ok := ValidationNext(reason); ok {
		cause.Next = next
		return cause, true
	}
	switch reason {
	case "scratch_busy", "checkpoint_slots", "capture_budget", "no_capacity_profile", "git_unavailable",
		"inputs_unavailable", "inputs_stale", "workspace_unverified", "scratch_missing", "anchor_missing",
		"scratch_tip_mismatch", "merge_back_interference", "case_collision", "unsupported_kind",
		"file_cap", "byte_cap", "unsupported_conversion", "unsupported_filter", "scratch_changed",
		"unreadable", "lossy_normalization", "special_file", "name_mismatch", "unobservable_path",
		"invalid_path", "manifest_cap", "request_not_leading", "parent_not_accepted", "predecessor_not_accepted",
		"not_no_change", "ref_backend_unavailable", "activation_recovery_pending", "activation_pending",
		"clock_untrusted", "validation_pending", "pathset_cap", "validation_failed", "validation_unavailable",
		"required_skipped", "no_execution", "terminal_missing", "cached_output", "invalid_output",
		"canary_passed", "canary_missing", "canary_ambiguous", "canary_unbound", "exit_mismatch",
		"input_changed", "input_missing", "integrity_unavailable", "build_failed", "launch_failed",
		"timeout", "promotion_cancelled", "superseded", "authority_lost", "shutdown", "recovery_pending",
		"subject_unavailable":
		return cause, true
	}
	return cause, false
}

func promotionPhaseCause(phase string) (HostCause, bool) {
	switch phase {
	case "recovery_pending":
		return promotionCauses["promotion_recovery_pending"], true
	case "requirements_refresh_required":
		return promotionCauses["requirements_changed"], true
	}
	return HostCause{}, false
}

// ValidationNext returns fixed public advice for a validation reason.
func ValidationNext(reason string) (string, bool) {
	if cause, ok := checkRepairs[reason]; ok {
		return cause.Cause + " " + cause.Next, true
	}
	next, ok := validationNext[reason]
	return next, ok
}

func HostCauseFor(code string) HostCause {
	if cause, ok := checkRepairs[code]; ok && code != "timeout" && code != "output_truncated" {
		return cause
	}
	if cause, ok := inspectionCauses[code]; ok {
		return cause
	}
	if cause, ok := hostCauses[code]; ok {
		return cause
	}
	return hostCauses["unavailable"]
}
func WriteHostCause(w io.Writer, code string) error {
	cause, ok := hostCauses[code]
	if !ok && code != "timeout" && code != "output_truncated" {
		cause, ok = checkRepairs[code]
	}
	if !ok {
		code = "unavailable"
		cause = hostCauses[code]
	}
	_, err := fmt.Fprintf(w, "[terminal] %s: %s; next: %s\n", code, cause.Cause, cause.Next)
	return err
}

// WriteValidationRecovery prints only the startup projection's identity and
// lifecycle tokens. Released check detail requires the bound session query.
func WriteValidationRecovery(w io.Writer, id, state, reason string) error {
	code := "validation_interrupted"
	if state == "recovery_pending" {
		code = "validation_recovery_pending"
	} else if reason == "checks_profile_unbound" {
		code = reason
	}
	cause := HostCauseFor(code)
	_, err := fmt.Fprintf(w, "[terminal] %s: validation=%s state=%s reason=%s; %s; next: %s\n", code, id, state, reason, cause.Cause, cause.Next)
	return err
}

// WriteMidTurnRecovery prints host-derived identity and recovery locations only;
// it never reads check output or changes the retained directory.
func WriteMidTurnRecovery(w io.Writer, id, state, reason, directory string) error {
	cause := HostCauseFor(reason)
	if directory == "" {
		_, err := fmt.Fprintf(w, "[terminal] %s: run=%s state=%s; %s; next: %s\n", reason, id, state, cause.Cause, cause.Next)
		return err
	}
	_, err := fmt.Fprintf(w, "[terminal] %s: run=%s state=%s directory=%s; %s; next: %s\n", reason, id, state, directory, cause.Cause, cause.Next)
	return err
}

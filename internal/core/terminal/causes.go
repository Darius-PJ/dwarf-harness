package terminal

import (
	"fmt"
	"io"
)

// HostCause is fixed public text. Callers supply codes, never native errors,
// settings values or locators. The table is shared by executable and terminal.
type HostCause struct{ Cause, Next string }

var hostCauses = map[string]HostCause{
	"cursor_gap":                  {"this position cannot continue the verified event stream", "take a new authorized snapshot; no work was acknowledged"},
	"snapshot_failed":             {"the snapshot did not complete; its height was not adopted and the event stream stopped", "use /reconnect to reload before new work"},
	"recovery_unavailable":        {"the recovery operation is unavailable in this host or connection", "use matching builds; shut down with the host's build before replacing it"},
	"live_reset":                  {"the live snapshot was shorter than the previous provisional text", "old provisional text was discarded; inspect the replacement or durable answer"},
	"live_stream_lost":            {"the former host's partial stream no longer exists", "inspect durable status; a restart does not recover that stream"},
	"disconnected":                {"this view has no authenticated ready connection", "use /reconnect; nothing queued will be replayed"},
	"outcome_unknown":             {"the connection ended before the command's answer", "inspect its original request or turn, or explicitly resend identical /send; do not replace its ID to retry"},
	"not_sent":                    {"the command was not sent and will not be replayed", "use /reconnect, then send it again only if it is still wanted"},
	"selection_unavailable":       {"the former selected context is not enabled now", "choose an explicit current /context"},
	"unauthorized":                {"this terminal uses another sign-in session or a restricted token", "use the colony owner's unrestricted sign-in session"},
	"request_unauthorized":        {"the session has no authority for this operation", "inspect its grants before sending new work"},
	"incompatible":                {"the host was started by a different build", "shut it down with that build or end its process, then start again"},
	"wrong_colony":                {"the endpoint belongs to another colony", "select the intended colony and start again"},
	"busy":                        {"the host's connection or request capacity is occupied", "close an unused view or wait, then try explicitly"},
	"protocol_error":              {"the host connection sent an invalid protocol frame", "use matching builds and reconnect"},
	"no_host":                     {"no host is running", "start with --host --no-terminal; add --settings only for a legacy colony"},
	"host_running":                {"a host is running; offline inspection has not run", "use --shutdown, then doctor"},
	"colony_in_use":               {"another owner holds the colony; inspection has not run", "use --shutdown or close the direct owner, then doctor"},
	"non_host_holder":             {"the colony is held by a program that is not an answering host", "close that program before starting a host"},
	"host_timeout":                {"the host did not answer within the transport guard", "check the host and reconnect"},
	"host_stopping":               {"the previous host is finishing shutdown", "retry the start after shutdown finishes"},
	"host_connection_lost":        {"host connection lost; this does not cancel work in the host", "use /reconnect to inspect its state"},
	"closure_unconfirmed":         {"the host did not confirm closing", "the next start reports what is held"},
	"stale_revision":              {"the host, context or turn changed since the command was prepared", "read status and send a new command"},
	"command_mismatch":            {"the command ID already names different work", "inspect the original request or use a new command ID"},
	"invalid_binding":             {"the requested session binding is not valid", "select a currently enabled context"},
	"invalid_command":             {"this operation or its arguments are not supported", "use an available command"},
	"not_ready":                   {"the host is not ready for this operation", "watch its state before sending new work"},
	"in_progress":                 {"the original command is still in progress", "inspect its status without submitting replacement work"},
	"recovery_pending":            {"Core has not confirmed recovery of the operation", "inspect the retained request and recovery conditions"},
	"held":                        {"the agent is held by its current eligibility", "inspect eligibility before sending new work"},
	"unavailable":                 {"the requested host operation is unavailable", "inspect host status before retrying explicitly"},
	"too_large":                   {"the request or result exceeds the protocol limit", "request a smaller page or send smaller input"},
	"closed":                      {"the connection or operation is closed", "reconnect and inspect the original request"},
	"stale_page":                  {"the state changed between pages", "start a fresh status query"},
	"startup_failed":              {"host startup did not complete", "correct the reported startup stage before starting again"},
	"no_startup_result":           {"no startup result was received", "check the executable and start again"},
	"endpoint_failed":             {"the owner-local endpoint could not be secured", "check owner access without broadening endpoint permissions"},
	"discovery_failed":            {"the host discovery could not be safely published", "check the colony's private run directory"},
	"spawn_failed":                {"the detached host could not be started", "check executable access and start again"},
	"validation_disabled":         {"validation disabled: validation_capacity is not configured", "use startup set for a managed colony, or add validation_capacity to the legacy settings file"},
	"unsupported_platform":        {"validation disabled: this platform cannot run validation", "restart Core on a supported platform"},
	"validation_interrupted":      {"validation was interrupted by the previous host exit", "inspect validation.status before requesting new work"},
	"validation_recovery_pending": {"validation closure remains unconfirmed", "restart Core to retry recovery before requesting new work"},
}

var validationNext = map[string]string{
	"lock_changed":           "adopt an environment that matches the changed file, or take the file off the list",
	"runtime_mismatch":       "correct the declaration or restore the approved interpreter",
	"unittest_load_error":    "repair the import or the inventory; a suite that needs pytest is unsupported in this release",
	"unittest_fixture_error": "inspect the retained output and repair the fixture",
	"unittest_runner_error":  "inspect the retained output; report a harness defect if the suite is ordinary",
	"output_truncated":       "reduce the output or raise the limit within capacity",
	"unsupported_adapter":    "install support; this build runs go-test-json and python-unittest checks only",
}

// ValidationNext returns fixed public advice for a validation reason.
func ValidationNext(reason string) (string, bool) {
	next, ok := validationNext[reason]
	return next, ok
}

func HostCauseFor(code string) HostCause {
	if cause, ok := hostCauses[code]; ok {
		return cause
	}
	return hostCauses["unavailable"]
}
func WriteHostCause(w io.Writer, code string) error {
	cause, ok := hostCauses[code]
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
	}
	cause := HostCauseFor(code)
	_, err := fmt.Fprintf(w, "[terminal] %s: validation=%s state=%s reason=%s; %s; next: %s\n", code, id, state, reason, cause.Cause, cause.Next)
	return err
}

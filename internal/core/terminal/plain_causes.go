package terminal

import (
	"fmt"
	"runtime"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

const (
	holdAdvice   = "This terminal can't release the hold. Run the doctor command with the host stopped to see what holds it."
	folderAdvice = " /diagnostic on, then /storage shows where it is."
)

func commandRefusalText(agent, reason, folder string) string {
	switch reason {
	case "command_busy":
		return "Another command is running, and one runs at a time. Nothing ran; " + agent + " can try again."
	case "command_program":
		return agent + " asked for a program that can't start in the sandbox: it isn't an .exe under Windows or Program Files, or wasn't found. A tool installed only for your account doesn't run; install it for all users. Nothing ran."
	case "command_input_failed":
		return "Nothing ran: the directory " + agent + " chose couldn't be copied. Check that the path names an existing, readable folder."
	case "command_input_bound":
		return "The folder " + agent + " chose holds more than 4,096 files or 64 MiB, so it wasn't copied and nothing ran. " + agent + " can choose a subfolder."
	case "command_storage_exposed":
		return "Nothing ran: " + folder + " can be read by other accounts or app packages, so a command could read it. Remove those permissions, or keep the colony under your profile."
	case "command_storage_location":
		return "Nothing ran: " + folder + " isn't on a local drive or is reached through a link, so its permissions can't be checked."
	case "command_unsupported":
		return "Commands need Windows. Nothing ran."
	case "command_failed":
		return "The sandbox couldn't start the command, or the colony couldn't hold its copy. Nothing ran. Check free disk space."
	default:
		return "The command didn't start. Nothing ran."
	}
}

// A redirecting page can choose the site. Print the validated origin as
// data, never as a command queued for the owner to approve.
func webText(agent string, c launcher.WebCause) string {
	site := escape(c.Site)
	switch c.Code {
	case "search_no_sites":
		return agent + " has no public website to search; nothing was sent. This computer and sites listed by address can't be searched. To list a site: /tools give " + agent + " web SITE"
	case "search_site_limit":
		return agent + " has more than 100 listed sites and a search covers at most 100; nothing was sent. Take some away, or allow all public websites: /tools give " + agent + " web all"
	case "search_route_unavailable":
		return agent + "'s search profile can't be used now: it is switched off or expired, or its key isn't loaded. Nothing was sent. dwarf-harness doctor names the cause; route set refreshes the profile."
	case "search_money":
		reason := plainCause(c.Refusal, "", 0, false)
		if c.Refusal == "limit_used" {
			reason = "the money limit you set with /continue has too little left."
		}
		return agent + "'s search wasn't sent: " + reason + " It needs " + money(fmt.Sprint(*c.NeededMicros)) + " available."
	case "search_answer_invalid":
		return "The search provider's answer wasn't in the agreed form, so no result reached " + agent + ". The search was charged; /spend shows it. It wasn't tried again."
	case "search_unresolved":
		return agent + "'s search was sent, but its outcome and cost are unknown. " + money(fmt.Sprint(*c.NeededMicros)) + " stays held and " + agent + "'s turn has stopped. /spend shows the hold; /cause shows what is known."
	case "search_right_taken":
		text := agent + "'s right to search, or to a site, was taken away during the search, so no result reached " + agent + ". "
		if c.Sent {
			return text + "The search had been sent; /spend shows its charge."
		}
		return text + "Nothing was sent."
	case "search_stopped":
		return agent + "'s search was cut off and won't be restarted. Check /spend for a charge or a hold."
	case "web_site_unlisted":
		return agent + " may not read " + site + "; nothing was sent. To allow it: /tools give " + agent + " web " + site
	case "web_redirect_unlisted":
		return agent + "'s page redirects to " + site + ", which " + agent + " may not read; the redirect wasn't followed. To allow it: /tools give " + agent + " web " + site
	case "web_address_local":
		return site + " points to this computer or the local network. Websites reached by name must be public, so no connection was made. To allow a local machine, list its address: /tools give " + agent + " web http://ADDRESS[:PORT]"
	case "web_unreachable":
		return site + " couldn't be reached, or didn't finish answering within 20 seconds. It wasn't tried again. Check the address and the connection."
	case "web_tls_failed":
		if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
			return site + " wasn't read. This version can't read https pages on macOS or iOS yet."
		}
		return site + "'s certificate couldn't be verified, so nothing was read. This check can't be turned off. Check the address."
	case "web_http_status":
		return fmt.Sprintf("%s answered HTTP %d, so no page was read. Check the address; pages that need a login can't be read.", site, *c.HTTPStatus)
	case "web_redirect_refused":
		return site + " redirected in a way that isn't followed: more than five times, to a bad address, or from https to http. Ask for the page's final address instead."
	case "web_not_text":
		return "The page at " + site + " isn't UTF-8 text this tool reads (its type, compression or character set). Nothing was passed on. Use a page served as HTML or plain text."
	case "web_too_large":
		return "The page at " + site + " is larger than 2 MiB, so nothing was passed on. Use a smaller page."
	case "web_right_taken":
		return "The right to read that site was taken away or the turn ended during the read, so nothing from the page reached " + agent + ". /tools " + agent + " shows what it holds."
	case "web_stopped":
		return agent + "'s read of a web page was cut off before it finished and won't be restarted. The site may already have been contacted."
	}
	return "The page couldn't be read. Check /timeline for the recorded outcome."
}

func (r *runner) advice(m *message, code string) string {
	command := "/service"
	n := r.messages.count + 1
	if m.timeline != "" {
		command, n = "/outages", m.number
	} else {
		switch code {
		case "credential_denied", "scoped_denied", "quota_exhausted", "rate_limited", "overloaded":
			command = r.serviceCommand(m)
		}
	}
	if code == "checks_failed" {
		if m.output.Sequence == 0 {
			return "A check failed. Fix the change or environment before running it again."
		}
		return "A check failed. Fix the change or environment; for output: " + r.outputCommand(n) + "."
	}
	return plainCause(code, command, n, m.subject.Kind == "turn")
}

// Keep native diagnostics, open tokens and provider-supplied strings out of
// reports. The repair is part of each cause, not a generic retry suffix.
func plainCause(code, service string, n uint64, turn bool) string {
	switch code {
	case "task_boundary", "money_limit":
		return yieldText(code)
	case "required_authority_missing", "eligibility_held", "request_unauthorized":
		return "This work isn't permitted. /tools shows what the agent holds."
	case "route_missing":
		return "No model route is set. Configure one before new work."
	case "route_revision":
		return "The model route changed. Review it before new work."
	case "credential_missing":
		return "The needed credential is missing. Bind it before new work."
	case "spend_ceiling_missing":
		return "A spending ceiling is missing. Review money settings before new work."
	case "spend_disabled":
		return "Spending is disabled. Review money settings before new work."
	case "paid_violation":
		return "Paid work is blocked after a money-limit violation. Compare the provider's charges with /spend before changing the block."
	case "budget_exposure":
		return "There's not enough money available for another reservation. See /spend for charges and open holds."
	case "credential_denied":
		return "The provider rejected the credential. Review it, then check " + service + "."
	case "scoped_denied":
		return "The provider denied this account's route. Review the account, then check " + service + "."
	case "quota_exhausted":
		return "The provider account's quota is exhausted. Review funding, then check " + service + "."
	case "rate_limited":
		return "The provider rate-limited this call. See " + service + " before trying again."
	case "overloaded":
		return "The provider is overloaded. Check " + service + " before trying again."
	case "unreachable":
		return "The provider couldn't be reached; the message wasn't resent. Check the connection before sending it again."
	case "owner_money_exhausted":
		return "Your money limit stopped service. Review /spend before new work."
	case "service_cause_unsupported":
		return "This build can't read a service problem. Use a supporting build; don't assume it cleared."
	case "private_integrity":
		return "Private history couldn't be verified; affected work is blocked. Stop new work and run the doctor command with the host stopped."
	case "process_unconfirmed":
		return "A process started by the last host may still be running, so its files may still be in use. Start the host again to retry; if it keeps failing, restart Windows first."
	case "previous_host_unclean":
		return "The last host didn't shut down cleanly. Work that was running then was cut off and won't restart. Check /spend for any money still reserved."
	case "service_recovery_pending":
		return "Service recovery isn't finished. Don't delete anything in the colony folder. Restart the host to try again."
	case "cursor_gap":
		return "Some updates were missed; reading this agent's current state again."
	case "snapshot_failed":
		return "This agent's current work couldn't be read, so its state is unknown and its updates have stopped. Type /reconnect."
	case "recovery_unavailable":
		return "This host can't show recovery state. Stop it with its own build, then use matching builds."
	case "live_reset":
		return "Live text was replaced; earlier words aren't a recorded answer."
	case "live_stream_lost":
		return fmt.Sprintf("The old host's live text was lost and can't be recovered. See /status @%d.", n)
	case "disconnected":
		return "This window is disconnected; queued commands won't be replayed. Type /reconnect."
	case "outcome_unknown":
		check := "/timeline"
		if turn {
			check = "/status"
		}
		return fmt.Sprintf("The connection ended before the reply, so it is unknown whether this command took effect. Type /reconnect, then %s @%d to see. Don't send it again before you know.", check, n)
	case "not_sent":
		return "This command was not sent and won't be sent later. Type /reconnect, then send it again if you still want it."
	case "selection_unavailable":
		return "This context isn't enabled in this window; nothing was sent. Type /help for choices or /reconnect to refresh them."
	case "unauthorized":
		return "This window isn't running in your normal sign-in session for this colony, or it has restricted rights. Open it from your normal session; don't loosen any permission to make it work."
	case "incompatible":
		return "The running host uses a different build of dwarf-harness. Type /shutdown in a window of that build, or use that build to run dwarf-harness --colony-dir DIR --shutdown with the same colony directory. Then start again."
	case "wrong_colony":
		return "This connection belongs to another colony. Start again with the right colony directory."
	case "busy":
		return "The host is busy. Close an unused view or wait before trying again."
	case "protocol_error":
		return "The host sent an invalid message. Use matching builds before reconnecting."
	case "no_host":
		return "No host is running. Start this colony normally, or with --host --no-terminal, then attach."
	case "host_running":
		return "A host is running; offline inspection didn't run. Stop it before the doctor command."
	case "colony_in_use":
		return "Another program holds the colony; offline inspection didn't run. Close that program before the doctor command."
	case "non_host_holder":
		return "Another program holds the colony but isn't an answering host. Close it before starting a host."
	case "host_timeout":
		return "The host didn't answer in time. Check it before reconnecting; no work was resent."
	case "host_stopping":
		return "The previous host is still stopping. Wait for it to stop."
	case "host_connection_lost":
		return "Connection lost; the host's work wasn't cancelled and queued commands won't be resent. Type /reconnect."
	case "closure_unconfirmed":
		return "Work and child processes may not have stopped. Leave their folders alone and check the startup messages when you next open DwarfHarness."
	case "stale_revision":
		check := "/timeline"
		if turn {
			check = "/status"
		}
		return fmt.Sprintf("The target changed after this command was prepared. Read %s @%d before a new command.", check, n)
	case "command_mismatch":
		return fmt.Sprintf("This command ID was used for different work, so the new request was refused. Check /cause @%d for the original request.", n)
	case "invalid_binding":
		return "That agent and context don't go together. Nothing went to another context. See /help for choices."
	case "invalid_command":
		return "This operation or its arguments aren't supported. See /help."
	case "not_ready":
		return "The host isn't ready for this operation. Wait for it to be ready."
	case "in_progress":
		return fmt.Sprintf("The original command is still running. Check /cause @%d; don't submit it again.", n)
	case "recovery_pending":
		return fmt.Sprintf("This result is still unknown during recovery. Keep the original request and check /cause @%d before new work.", n)
	case "held":
		return "You put this work on hold. " + holdAdvice
	case "unavailable":
		return "This host operation isn't available. Check host readiness before trying again."
	case "too_large":
		return "The request or result exceeds its limit. Use a smaller page or input."
	case "closed":
		return "This connection is closed. Type /reconnect before checking the original request."
	case "stale_page":
		return "The list changed while it was being read, so it's incomplete. Ask for it again."
	case "startup_failed":
		return "Host startup failed. Fix the reported problem before starting again."
	case "no_startup_result":
		return "The host gave no startup result. Check executable access before starting again."
	case "endpoint_failed":
		return "The host couldn't secure its private connection. Check your access without loosening permissions."
	case "discovery_failed":
		return "The host couldn't safely tell other windows how to connect. Check your access to its private run folder."
	case "spawn_failed":
		return "The host couldn't start. Check executable access before starting again."
	case "validation_disabled":
		return "Landing checks are disabled. Configure validation_capacity through startup set, or legacy settings, before landing."
	case "unsupported_platform":
		return "This platform can't run the checks; no check passed. Use a supported platform."
	case "validation_interrupted":
		return fmt.Sprintf("The previous host exit interrupted the checks; they didn't pass. Check /timeline @%d before running them again.", n)
	case "validation_recovery_pending":
		return "Check processes may not have stopped. Restart the host for recovery before new work."
	case "file_scratch_required":
		return "This context can't create the task's working copy. Let the task's own context make an allowed file call first."
	case "file_git_unavailable":
		return "Git is missing. Restore it, then run the doctor command with the host stopped."
	case "file_inputs_unavailable":
		return "Pinned workspace inputs are missing. Restore their saved copies or review inputs with the host stopped."
	case "file_inputs_stale":
		return "Git or workspace inputs changed. Review and apply inputs with the host stopped."
	case "file_workspace_unverified":
		return "The repository or main can't be verified. Repair workspace registration or inputs, keep main present and not checked out, then run the doctor command offline."
	case "file_scratch_failed":
		return "The working copy couldn't be created. Check access and free space, then run the doctor command offline and restart for recovery."
	case "checks_disabled":
		return "In-turn checks are disabled. Configure mid_turn_checks.max_runs_per_turn, total_ms and stop_grace_ms before new work."
	case "checks_invalid_names":
		return "The agent asked which checks are declared, or gave a name that isn't valid."
	case "checks_undeclared":
		return "A check isn't declared. Use only declared check names."
	case "checks_read_scope":
		return "To run checks, the agent needs the checks right, or the right to read the whole project. /tools shows what it holds."
	case "checks_run_bound":
		return "This turn used its check-run limit. Don't run more checks in this turn."
	case "checks_time_bound":
		return "This turn used its check time or reached its deadline. Don't run more checks in this turn."
	case "checks_result_bound":
		return "Check results exceed their limit. Choose fewer checks or review turn_policy.max_result_bytes."
	case "checks_input_bound":
		return "Check inputs exceed a limit. Reduce them or review that limit."
	case "checks_queue_full":
		return "The check queue or this context's capacity is full. Wait for space before trying again."
	case "checks_native_capacity":
		return "There's not enough free process capacity for checks. Wait or review validation capacity."
	case "checks_priority_waiting":
		return "Landing checks went first, so the remaining checks didn't run. Try them later if still wanted; don't count on a retry or refund."
	case "checks_policy_changed":
		return "The check policy changed during this run. Review the new settings before new work."
	case "checks_inputs_invalid":
		return "A check input or environment can't be used. Repair it; for the environment, review its toolchain and validation_capacity.per_job."
	case "checks_host_include_denied":
		return hostIncludeAdvice
	case "checks_refused_before_admission":
		return "The checks were refused before they started. Review the check settings."
	case "checks_finished":
		return "Checks ended; their individual results decide whether they passed. This didn't land the change."
	case "checks_cancelled":
		return "Checks were cancelled; they didn't pass. Start new work only if still wanted."
	case "checks_content_invalid":
		return "The guard withheld check content. Remove sensitive or invalid output at its source; don't bypass the guard."
	case "checks_stopping":
		return "Checks are stopping. Wait until they stop; no model call or retry follows."
	case "checks_recovery_pending":
		return "Check recovery isn't finished. Restart the host to finish recovery before new work."
	case "checks_capture_busy":
		return "Another context is writing this working copy. Let it finish before saving the change for checking."
	case "checks_native_quarantined_live":
		return "A check folder is quarantined (set aside because its process may still be running). The host is still holding its reservation. Keep the folder, stop affected work and restart the host." + folderAdvice
	case "checks_native_quarantined_unknown":
		return "A check folder is quarantined (set aside because its process may still be running). This report doesn't say whether the host still holds its reservation. Keep the folder and check before removing it." + folderAdvice
	case "checks_interrupted":
		return "The last host exit interrupted these checks. Check their history before sending that work again."
	case "checks_host_recovery_pending":
		return "A check's host process may still be running. Keep its folder until no check process runs, for example after restarting Windows, then remove it and restart the host." + folderAdvice
	case "checks_native_quarantined":
		return "This check folder is quarantined (set aside because its process may still be running) and won't be reused. Remove it only after no check process runs, for example after restarting Windows." + folderAdvice
	case "checks_cleanup_failed":
		return "Check processes have stopped but cleanup failed. Check the old folder and restart the host to try cleanup." + folderAdvice
	case "checks_recording_failed":
		return "The check result couldn't be saved; its processes and folders are still in use. Stop affected checks and repair storage before restarting."
	default:
		return "This build can't read the cause. Type /reconnect to check the current state."
	}
}

func (r *runner) outputCommand(n uint64) string {
	return r.outputFileCommand(n, "diagnostic")
}

func (r *runner) outputFileCommand(n uint64, artifact string) string {
	// A bare @N could open a command with the same number instead.
	command := fmt.Sprintf("/output @%d %s", n, artifact)
	if !r.diagnosticOn {
		command = "/diagnostic on, then " + command
	}
	return command
}

// These actions apply to an individual check as well as to a landing.
// A validation ID alone isn't an output selector.
func (r *runner) checkAdvice(reason string, n uint64, output bool) string {
	switch reason {
	case "checks_host_include_denied":
		if output {
			return hostIncludeAdvice + " For the source location: " + r.outputCommand(n) + "."
		}
		return hostIncludeAdvice
	case "lock_changed":
		return "A declared lock file changed. Match the environment to it, or remove it from that list before new checks."
	case "runtime_mismatch":
		return "The interpreter doesn't match its declaration. Fix the declaration or restore the approved interpreter."
	case "unittest_load_error":
		return "Tests or an import couldn't load. Repair them; pytest-only suites aren't supported here."
	case "unittest_fixture_error":
		if output {
			return "A test fixture failed. Repair it; for output: " + r.outputCommand(n) + "."
		}
		return fmt.Sprintf("A test fixture failed. Repair it. See /timeline @%d.", n)
	case "unittest_runner_error":
		return "The unittest runner failed. Read its output and report a harness defect if this is a supported suite."
	case "output_truncated":
		return "Check output was cut off at its limit. Reduce output or raise its limit within capacity before another run."
	case "unsupported_adapter":
		return "This check adapter isn't supported; only go-test-json and python-unittest are. Use a supporting build or check."
	case "environment_unavailable":
		return "A required environment is missing. Restore its toolchain and dependency seed."
	case "definition_unavailable":
		return "A required check definition is missing. Repair and activate it before landing."
	case "runner_unavailable":
		return "The check runner is missing. Restore it before another request."
	case "capacity_exceeded":
		return "This check exceeds validation capacity. Reduce its limits or configure enough capacity."
	}
	return ""
}

func (r *runner) landingAdvice(reason string, n uint64, m message) string {
	if text := r.checkAdvice(reason, n, m.canReadOutput()); text != "" {
		return text
	}
	inspect := fmt.Sprintf("/timeline @%d", n)
	if m.subject.Kind == "landing" || m.subject.Kind == "command" {
		inspect = fmt.Sprintf("/cause @%d", n)
	}
	cancel := func() string {
		if m.subject.Kind == "landing" {
			return fmt.Sprintf("/land cancel @%d", n)
		}
		return r.landCommand(m.ids, n, landCancel)
	}
	switch reason {
	case "land_turn_active":
		return "The agent is still working here; no landing was started. When it has finished: " + r.landCommand(m.ids, n, landRequest)
	case "land_active", "land_changed":
		return "This context changed after you typed /land; no landing was started. To ask again: " + r.landCommand(m.ids, n, landRequest)
	case "source_permissions", "eligibility_held":
		return plainCause("request_unauthorized", "", n, false)
	case "validation_disabled", "unsupported_platform":
		return plainCause(reason, "", n, false)
	case "no_validator":
		return "No landing checker is attached. Configure validation_capacity and restart the host."
	case "invalid_capacity":
		return "Validation capacity isn't valid. Correct validation_capacity and restart the host."
	case "queue_full":
		return "The landing-check queue is full. Wait for space, or cancel a landing you don't want: " + cancel()
	case "pair_limit":
		return "This context reached its landing-check limit. Wait for one to end, or cancel one: " + cancel()
	case "capacity_reserved":
		return "Other work is using the available check capacity. Wait for it to finish or increase capacity before trying again."
	case "ledger_tail":
		return fmt.Sprintf("History changed while the host was accepting the request. Check /timeline @%d before sending it again.", n)
	case "no_active_policy":
		return "No check policy is active. Review and activate one before landing."
	case "policy_unavailable":
		return "The check policy can't be used. Repair it before landing."
	case "required_check_failed", "validation_nonpassing":
		text := "Checks didn't pass. Read their results and fix the cause."
		if reason == "required_check_failed" {
			text = "A required check failed. Fix the change."
		}
		if m.canReadOutput() {
			return text + " For output: " + r.outputCommand(n) + "."
		}
		return text + fmt.Sprintf(" See /timeline @%d.", n)
	case "evidence_unavailable":
		return "Required landing records are missing. Restore them before new work."
	case "validation_cancelled":
		return "Landing checks were cancelled. Land it again only if the change is still wanted."
	case "requirements_changed":
		return "Required checks changed; this request can't be refreshed. To cancel it: " + cancel()
	case "predecessor_not_current":
		return fmt.Sprintf("The landing before this one is no longer current. Check /timeline @%d and use the latest one the host accepted.", n)
	case "generation_not_current":
		return fmt.Sprintf("The version that was checked was replaced. Check /timeline @%d before sending that work again.", n)
	case "integration_unavailable":
		return "The change can't be combined with main now. Check the workspace and required checks."
	case "dependency_failed":
		return "The landing before it didn't succeed. Repair the change before another request."
	case "interrupted":
		return "The landing was interrupted. Land it again if still wanted."
	case "closure_unconfirmed":
		return "Landing checks may still be running. Restart the host before another request."
	case "writer_unfenced":
		return "The process that was writing the change may still be running. Restart the host before another request."
	case "finalization_pending":
		return "The final landing decision is unknown. Restart the host before another request."
	case "proof_unavailable":
		return "Landing recovery records are missing. Restart the host before another request."
	case "promotion_recovery_pending":
		return "Landing recovery isn't finished. Restart the host before another request."
	case "origin_unavailable":
		return "The context that requested this landing isn't available. Choose an enabled context and review its permissions."
	case "process_recovery_pending":
		return "Check-process recovery isn't finished. Restart the host before new work."
	case "request_in_flight":
		return "This landing request is already running. Don't send it again. Check " + inspect + " before cancelling it: " + cancel()
	}
	if _, known := PromotionCauseFor(reason); known {
		return "The landing couldn't meet its requirements. Check " + inspect + " and fix the reported condition before another request."
	}
	return "This build can't explain why. Check " + inspect + " before landing it again."
}

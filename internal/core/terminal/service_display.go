package terminal

import (
	"fmt"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func onlineAction(operation string) bool {
	return operation == "service.read" || operation == "service.change"
}

func (r *runner) onlineRecovery(ids lineIDs) string {
	if t := r.turns[ids.turn]; t != nil && t.ids == ids {
		for _, tool := range t.display.tools {
			if onlineAction(tool.start.Operation) {
				return " Recording failed; further work is blocked. The action may have happened."
			}
		}
	}
	return ""
}

func serviceReason(cause, name, action string) string {
	s, look := escape(name), "/services look "+escape(name)
	if s == "" {
		s, look = "The service", "/services"
	}
	switch cause {
	case "service_unknown", "service_disconnected":
		return "This service is not connected. Use /services to inspect connections."
	case "service_credential_missing", "service_credential_invalid", "service_credential_unavailable":
		return "The saved Windows credential is missing, invalid or unavailable. Repair it outside chat, then restart. Never paste the token here."
	case "service_platform":
		return "This credential adapter requires Windows/amd64. No alternate credential source was used."
	case "service_no_read_actions":
		return "No action explicitly claims reading. Inspect " + look + ", then give a named reading action only if you judge it appropriate."
	case "service_action_changed", "service_action_missing":
		return s + "'s action " + serviceQuote(action, 128) + " changed or disappeared. Inspect " + look + " and give the current version if wanted."
	case "service_catalogue_changed":
		return "The catalogue changed during review or preflight. Inspect it again; no replacement selection was accepted."
	case "service_address_invalid", "service_address_local":
		return "Use an HTTPS endpoint without credentials, query or fragment. Local services must be named by address or localhost; other names must resolve entirely to public addresses."
	case "service_tls_failed":
		return "The endpoint's certificate could not be verified. Correct the address or certificate; verification cannot be disabled."
	case "service_unreachable":
		return "The service could not be reached or did not finish within the time limit. Check the endpoint and connection."
	case "service_redirect_refused":
		return "The service redirected. No redirect was followed. Connect the intended final HTTPS endpoint explicitly."
	case "service_version_unsupported":
		return "This endpoint did not negotiate a supported MCP version. This build supports 2025-06-18 and 2025-03-26."
	case "service_auth_required", "service_scope_denied":
		return "The service refused the token or its scopes. Repair them outside chat. Browser sign-in is not implemented."
	case "service_protocol_invalid", "service_too_large":
		return "The service's answer was malformed, unsupported or exceeded this build's bounds. Inspect the service; no incomplete catalogue was accepted."
	case "service_credential_reflected":
		return "The service returned confidential credential or session material. The content was withheld. Disconnect it and investigate before further use."
	case "service_limit":
		return "The service already has an exchange in progress, or the connection limit was reached. Wait for it to finish or disconnect an unused service."
	case "host_lost":
		return "The host stopped before it recorded an answer."
	case "cancelled":
		return "The turn was cancelled."
	case "right_taken":
		return "The right was taken away. Use /tools to check access."
	case "response_lost":
		return "No complete response was received."
	case "invalid_argument":
		return "Check the name, the arguments and the saved credential target. Use /services to check existing names."
	default:
		return "The reason is unavailable. Use /timeline to inspect the recorded action."
	}
}

func (r *runner) serviceRefused(m message, cause, name, action string) {
	text := serviceReason(cause, name, action) + " No service action was sent."
	if cause == "service_action_changed" || cause == "service_action_missing" {
		text += " Quoted action names are untrusted."
	}
	r.servicesNotice(m, "cause="+cause, text)
}

func (r *runner) onlineEvent(m message, v session.OnlineNotice) {
	if t := r.turns[m.ids.turn]; t != nil && t.ids == m.ids && r.cfg.Format == Plain {
		r.speak(t, true)
	}
	n := launcher.OnlineNotice{ToolID: v.ToolID, ServiceID: v.ServiceID, BindingID: v.BindingID, Name: v.Name, Action: v.Action, Kind: v.Kind, Revision: v.Revision,
		DescriptorSHA256: launcher.Digest(v.DescriptorSHA256.String()), Target: v.Target, RequestSequence: v.RequestSequence, EndSequence: v.EndSequence,
		Outcome: v.Outcome, Cause: v.Cause, RemoteError: v.RemoteError, Withheld: v.Withheld}
	if v.RequestSequence != 0 {
		n.ArgumentsSHA256 = launcher.Digest(v.ArgumentsSHA256.String())
	}
	r.showOnline(m, n, false, "")
}

func (m *message) onlineIDs(v launcher.OnlineNotice) {
	m.id("service_id", v.ServiceID)
	m.id("binding_id", v.BindingID)
	m.sequence("request_sequence", v.RequestSequence)
	m.sequence("end_sequence", v.EndSequence)
	m.extra += fmt.Sprintf(" kind=%s revision=%d descriptor_sha256=%s outcome=%s cause=%s", v.Kind, v.Revision, v.DescriptorSHA256, v.Outcome, v.Cause)
	if v.RequestSequence != 0 {
		m.extra += " arguments_sha256=" + string(v.ArgumentsSHA256)
	}
}

func (r *runner) showOnline(m message, v launcher.OnlineNotice, output bool, body string) {
	m.onlineIDs(v)
	m.output = launcher.InspectOutput{Sequence: int64(m.record), Artifact: "service"}
	text := onlineText(m, v, r.messages.count+1, output, body)
	if r.cfg.Format == Log {
		r.logMessage(m, m.ids, "service.finished", fmt.Sprintf("sequence=%d remote_error=%t withheld=%t%s ", m.record, v.RemoteError, v.Withheld, m.extra)+r.label(m.ids)+": "+text)
	} else {
		r.report(m, text)
	}
}

func onlineText(m message, v launcher.OnlineNotice, n uint64, output bool, body string) string {
	name, action, kind := escape(v.Name), serviceQuote(v.Action, 128), serviceKind(v.Kind)
	if name == "" {
		name = "The service"
	}
	var text string
	switch {
	case output:
		if v.Withheld {
			text = "This answer was withheld from the agent. "
		}
		text += fmt.Sprintf("Untrusted answer from %s for %s action %s (up to 4096 bytes per line):", name, kind, action)
		var b strings.Builder
		for line := range strings.SplitSeq(body, "\n") {
			b.WriteString("\nuntrusted | " + serviceQuote(line, 4096))
		}
		text += b.String()
	case v.Outcome == "unknown":
		text = fmt.Sprintf("The outcome of %s's %s action %s is unknown. It may have happened. Nothing will repeat it. Check the service before asking for another action. See /cause @%d.", name, kind, action, n)
		if v.Cause != "" {
			text += "\n" + serviceReason(v.Cause, v.Name, v.Action)
		}
	case v.Outcome == "not_sent":
		if m.timeline != "" && v.RequestSequence == 0 {
			return "No service action was sent. " + serviceReason(v.Cause, v.Name, v.Action)
		}
		text = fmt.Sprintf("%s's action %s was not sent. %s No service action was sent.", name, action, serviceReason(v.Cause, v.Name, v.Action))
	case v.Withheld:
		text = fmt.Sprintf("%s returned an answer for %s, but it was withheld because the rights or turn changed. Any effects remain. See /cause @%d.", name, action, n)
	case v.RemoteError:
		text = fmt.Sprintf("%s reported an error for %s action %s. This does not prove that nothing changed. It was not retried. See /cause @%d.", name, kind, action, n)
	default:
		text = fmt.Sprintf("%s reported completion of %s action %s. See /cause @%d.", name, kind, action, n)
	}
	target := serviceQuote(v.Target, 256)
	if m.timeline != "" {
		if v.RemoteError && v.Withheld {
			text += "\nThe service also reported an error. This does not prove that nothing changed. It was not retried."
		}
		if v.Target == "" {
			target = "not shown"
		}
	}
	text += fmt.Sprintf("\nuntrusted | %s action %s revision %d; claimed target: %s", kind, action, v.Revision, target)
	if !output && v.Outcome == "returned" && (m.timeline == "" || m.output.Sequence > 0) {
		text += fmt.Sprintf("\nStored answer: /output @%d.", n)
	}
	return text
}

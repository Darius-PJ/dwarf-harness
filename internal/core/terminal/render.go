package terminal

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// lineIDs are a displayed line's bound identities, always taken from the
// event, turn or command the line reports, never from the current selection.
type lineIDs struct{ agent, context, turn uuid.UUID }

// short is an identity's last eight hexadecimal digits: the random tail of a
// UUIDv7, unlike its millisecond prefix.
func short(id uuid.UUID) string {
	if id == (uuid.UUID{}) {
		return "--------"
	}
	s := id.String()
	return s[len(s)-8:]
}

func (ids lineIDs) label() string {
	return "[" + short(ids.agent) + "/" + short(ids.context) + "/" + short(ids.turn) + "]"
}

// render labels every line of text and escapes everything a terminal could
// interpret: C0 and C1 controls (ESC starts ANSI and OSC sequences), DEL,
// carriage return, format characters such as bidirectional overrides, and
// invalid UTF-8. Printable Unicode and line breaks are kept.
func render(label, kind, text string) string {
	var out strings.Builder
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		out.WriteString(label)
		out.WriteString(" ")
		out.WriteString(kind)
		if line != "" {
			out.WriteString(" ")
			out.WriteString(escape(line))
		}
		out.WriteString("\n")
	}
	return out.String()
}

func escape(s string) string {
	var out strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&out, `\x%02x`, s[0])
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\r':
			out.WriteString(`\r`)
		case unicode.IsPrint(r):
			out.WriteString(s[:size])
		case r <= 0xffff:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\U%08x`, r)
		}
		s = s[size:]
	}
	return out.String()
}

func renderServiceRecovery(v session.ServiceRecovery) string {
	if v.UncoveredObservations == 0 && v.RetainedSources == 0 && v.LastErrorClass == "" {
		return ""
	}
	return render("[terminal]", "service-recovery", fmt.Sprintf("uncovered=%d retained=%d class=%s", v.UncoveredObservations, v.RetainedSources, v.LastErrorClass))
}

func renderServiceView(v session.ServiceView) string {
	var out strings.Builder
	label := (lineIDs{agent: v.AgentID}).label()
	state := v.State
	if state == "lost" {
		state = "service_loss"
	}
	out.WriteString(render(label, "service", fmt.Sprintf("agent=%s state=%s through=%d", v.AgentID, state, v.ThroughSequence)))
	for _, list := range [][]session.ServiceCauseView{v.Active, v.Pending, v.Unsupported} {
		for _, cause := range list {
			out.WriteString(render(label, "service-cause", fmt.Sprintf("cause=%s outage=%s phase=%s generation=%d condition=%s family=%s code=%s scope=%s observation=%s", cause.CauseID, cause.OutageID, cause.Phase, cause.Generation, cause.Condition, cause.Cause.Family, cause.Cause.Code, cause.Cause.ScopeKind, cause.FirstSource.ObservationID)))
		}
	}
	return out.String()
}

func renderServiceOutages(rows []session.ServiceOutageRow, through uint64) string {
	var out strings.Builder
	for _, row := range rows {
		phase := "open"
		if row.EndNoticeID != (uuid.UUID{}) {
			phase = "ended"
		}
		out.WriteString(render("[terminal]", "outage", fmt.Sprintf("outage=%s cause=%s phase=%s begin=%s end=%s agent=%s generation=%d active=%t unsupported=%t family=%s code=%s scope=%s through=%d", row.OutageID, row.CauseID, phase, row.BeginNoticeID, row.EndNoticeID, row.AgentID, row.Generation, row.Active, row.Unsupported, row.Cause.Family, row.Cause.Code, row.Cause.ScopeKind, through)))
	}
	return out.String()
}

// WriteValidationStatus prints the same redacted view used by live events.
func WriteValidationStatus(output io.Writer, view session.ValidationView) error {
	_, err := io.WriteString(output, renderValidationView(lineIDs{}, view))
	return err
}

func checksCauseCode(cause session.ChecksCause) string {
	if cause.Reason == "interrupted" {
		return "checks_interrupted"
	}
	if cause.Code == "checks_failed" && cause.RunID == (uuid.UUID{}) {
		return "checks_refused_before_admission"
	}
	if cause.Code == "checks_native_quarantined" {
		if cause.LiveInHost == nil {
			return "checks_native_quarantined_unknown"
		}
		if *cause.LiveInHost {
			return "checks_native_quarantined_live"
		}
	}
	return cause.Code
}

func renderChecksCause(ids lineIDs, v session.ChecksNotice) string {
	cause := v.Cause
	code := checksCauseCode(cause)
	fixed := HostCauseFor(code)
	text := fmt.Sprintf("%s reason=%s", cause.Code, cause.Reason)
	if cause.Name != "" {
		text += " name=" + cause.Name
	}
	if cause.RunID != (uuid.UUID{}) {
		text += " run=" + cause.RunID.String()
	}
	if cause.CheckName != "" {
		text += " check=" + cause.CheckName
	}
	if v.Outcome != "" {
		text += " outcome=" + v.Outcome
	}
	if v.ResourceState != "" {
		text += " resources=" + v.ResourceState
	}
	if v.Execution != nil {
		text += "; " + checkLocation(session.ValidationCheckView{Reason: cause.Reason, Execution: v.Execution})
	}
	return render(ids.label(), "checks", text+"; "+fixed.Cause+"; next: "+fixed.Next)
}

func renderValidationView(ids lineIDs, v session.ValidationView) string {
	label := ids.label()
	if v.Visibility == "sealed" || v.Visibility == "obsolete" {
		return render(label, "validation", fmt.Sprintf("id=%s state=%s visibility=%s", v.ValidationID, v.State, v.Visibility))
	}
	var out strings.Builder
	status := fmt.Sprintf("id=%s state=%s reason=%s required_gate=%s", v.ValidationID, v.State, v.Reason, v.Gate)
	if v.Incident != nil {
		status += fmt.Sprintf(" incident_id=%s incident_version=%d failure_grade=%s", v.Incident.IncidentID, v.Incident.Version, v.Incident.FailureGrade)
	}
	out.WriteString(render(label, "validation", status))
	if v.State == "recovery_pending" {
		out.WriteString(render(label, "next", "restart Core to retry recovery"))
	}
	renderValidationChecks(&out, label, v.Checks)
	for _, check := range v.NotLaunched {
		out.WriteString(render(label, "check", "name="+check+" not_launched reason="+v.Reason))
	}
	return out.String()
}

func renderValidationChecks(out *strings.Builder, label string, checks []session.ValidationCheckView) {
	for _, check := range checks {
		text := fmt.Sprintf("name=%s outcome=%s reason=%s", check.CheckID, check.Outcome, check.Reason)
		if location := checkLocation(check); location != "" {
			text += "; " + location
		}
		out.WriteString(render(label, "check", text))
		if check.Reason == "environment_unavailable" {
			out.WriteString(render(label, "next", fmt.Sprintf("place the dependency seed for environment %s and verify its pinned toolchain", check.EnvironmentID)))
		}
		if next, ok := ValidationNext(check.Reason); ok {
			out.WriteString(render(label, "next", next))
		}
		for _, node := range check.Nodes {
			out.WriteString(render(label, "required", fmt.Sprintf("package=%s name=%s outcome=%s", node.Package, node.Name, node.Outcome)))
		}
		if check.MoreNodes != 0 {
			out.WriteString(render(label, "required", fmt.Sprintf("%d more nodes omitted", check.MoreNodes)))
		}
	}
}

// Session owns disclosure. A sealed view may still carry a coordinator cause;
// render only the fields actually supplied, without deriving hidden details.
func renderPromotionView(ids lineIDs, v session.PromotionView) string {
	label := ids.label()
	var out strings.Builder
	status := fmt.Sprintf("request=%s state=%s phase=%s visibility=%s", v.RequestID, v.State, v.Phase, v.Visibility)
	if v.Reason != "" {
		status += " reason=" + v.Reason
	}
	if v.WorkspaceID != (uuid.UUID{}) {
		status += " workspace=" + v.WorkspaceID.String()
	}
	if v.ValidationID != (uuid.UUID{}) {
		status += " validation=" + v.ValidationID.String()
	}
	if v.FailedRequestID != (uuid.UUID{}) {
		status += " failed_request=" + v.FailedRequestID.String()
	}
	if v.CheckStopping {
		status += " check_stopping=true"
	}
	out.WriteString(render(label, "promotion", status))
	if v.Reason != "" {
		cause, _ := PromotionCauseFor(v.Reason)
		out.WriteString(render(label, "cause", cause.Cause+"; next: "+cause.Next))
	} else if promotionLive(v) {
		if cause, ok := promotionPhaseCause(v.Phase); ok {
			out.WriteString(render(label, "next", cause.Next))
		}
	}
	if v.Visibility == "released" {
		renderValidationChecks(&out, label, v.Checks)
	}
	return out.String()
}

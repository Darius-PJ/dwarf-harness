package terminal

import (
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func hookRefusalText(name string) string {
	if name != "" {
		name = " " + name
	}
	return "The automatic check" + name + " couldn't start, so it didn't run. Review its definition and the check settings."
}

func (r *runner) checks(m message, kind string, v session.ChecksNotice) {
	c := v.Cause
	m.subject = launcher.InspectCause{}
	m.validation = c.RunID
	if v.ToolID != (uuid.UUID{}) {
		m.subject = launcher.InspectCause{Kind: "tool", ID: v.ToolID}
		m.id("tool", v.ToolID)
	}
	if v.Execution != nil && v.Execution.DiagnosticSequence > 0 {
		m.output = launcher.InspectOutput{Sequence: v.Execution.DiagnosticSequence, Artifact: "diagnostic"}
	}
	name := c.CheckName
	if prefix, check, ok := strings.Cut(name, ":"); ok {
		if id, valid := parseID(prefix); valid {
			m.id("workspace_id", id)
			name = check
		}
	}
	if r.cfg.Format == Log {
		r.writeService(renderChecksCause(m.ids, v))
		r.remember(m)
		return
	}
	// The aggregate notice precedes the generic tool result. Keep the
	// individual finishes distinct, even when more than one check failed.
	resultShown := false
	if t := r.turns[m.ids.turn]; t != nil && t.ids == m.ids {
		switch kind {
		case "checks.check_finished":
			if c.RunID != (uuid.UUID{}) {
				if t.display.checkResults == nil {
					t.display.checkResults = make(map[uuid.UUID]bool)
				}
				t.display.checkResults[c.RunID] = true
			}
		case "checks.ended", "checks.refused":
			resultShown = t.display.checkResults[c.RunID]
			delete(t.display.checkResults, c.RunID)
			if v.ToolID != (uuid.UUID{}) {
				if t.display.checksReported == nil {
					t.display.checksReported = make(map[uuid.UUID]bool)
				}
				t.display.checksReported[v.ToolID] = true
			}
			delete(t.display.tools, v.ToolID)
		}
	}
	if text := r.checkText(&m, kind, name, v, resultShown, r.messages.count+1); text != "" {
		r.report(m, text)
	}
}

func (r *runner) checkText(m *message, kind, name string, v session.ChecksNotice, resultShown bool, n uint64) string {
	c := v.Cause
	what := "Requested checks"
	if name != "" {
		what = "Check " + quoteValue(name)
	}
	code := checksCauseCode(c)
	var text string
	switch {
	case kind == "checks.refused" || code == "checks_refused_before_admission":
		text = "Requested checks were refused; no check started. "
		if code == "checks_refused_before_admission" {
			text += "Review the check names and read permissions."
		} else {
			text += r.advice(m, code)
		}
	case kind == "checks.check_finished":
		check := session.ValidationCheckView{CheckID: name, Outcome: v.Outcome, Reason: c.Reason, Execution: v.Execution}
		text = what + " " + checkEnd(check) + "."
		if m.timeline == "plain" {
			break // checkEntry groups location and advice with the result
		}
		if location := checkLocation(check); location != "" {
			text += "\n" + location
		}
		if advice := r.resultAdvice(check, n); advice != "" {
			text += "\n" + advice
		} else if v.Execution == nil && v.Outcome != "passed" {
			text += " " + r.advice(m, code)
		}
	case kind == "checks.ended" && resultShown && (code == "checks_finished" || code == "checks_host_include_denied"):
		// The result speaks for itself. Still report any resource problem below.
	default:
		text = r.advice(m, code)
	}
	if m.timeline != "" && kind == "checks.ended" && (v.Outcome == "cancelled" || v.Outcome == "interrupted") && code != "checks_"+v.Outcome {
		text = validationStateText(v.Outcome) + " " + text
	}
	switch v.ResourceState {
	case "quarantined":
		if c.Code != "checks_native_quarantined" || m.timeline != "" && code == "checks_interrupted" {
			text += " " + r.advice(m, checksCauseCode(session.ChecksCause{Code: "checks_native_quarantined", LiveInHost: c.LiveInHost}))
		}
	case "cleanup_pending":
		if code != "checks_cleanup_failed" {
			text += " " + r.advice(m, "checks_cleanup_failed")
		}
	}
	return strings.TrimSpace(text)
}

func checkOutcome(outcome string) string {
	switch outcome {
	case "passed":
		return "passed"
	case "failed":
		return "failed"
	case "missing":
		return "has no recorded result"
	case "skipped":
		return "was skipped"
	case "not_launched":
		return "didn't run"
	case "cancelled":
		return "was cancelled; it didn't pass"
	case "interrupted":
		return "was interrupted"
	case "running":
		return "is running"
	case "timeout":
		return "ran out of time"
	case "unfinished", "incomplete", "infra_failure", "no_status":
		return "has an incomplete result"
	}
	return "has an unknown result"
}

func onlyMissing(c session.ValidationCheckView) bool {
	return len(c.Nodes) != 0 && c.MoreNodes == 0 && !slices.ContainsFunc(c.Nodes, func(node ledger.ValidationRequiredResult) bool {
		return node.Outcome != "missing"
	})
}

func checkResultText(name, outcome string) string {
	return "Check " + quoteValue(name) + " " + checkOutcome(outcome) + "."
}

func testName(node ledger.ValidationRequiredResult) string {
	if node.Package != "." {
		return quoteValue(node.Package) + " " + quoteValue(node.Name)
	}
	if file, test, ok := strings.Cut(node.Name, "::"); ok {
		return quoteValue(file) + " " + quoteValue(test)
	}
	return quoteValue(node.Name)
}

func moreTests(count int, n uint64) string {
	return quantity(int64(count), "more test result isn't listed.", "more test results aren't listed.") + fmt.Sprintf(" See /timeline @%d.", n)
}

type validationUpdate struct {
	origin message
	view   session.ValidationView
}

func validationEnding(v session.ValidationView) bool {
	switch v.State {
	case "finished", "interrupted", "cancelled", "unavailable", "recovery_pending":
		return true
	}
	return false
}

// Hold passive endings only until the matching landing read. A released
// result may arrive before or after that landing's own notification.
func (r *runner) observeValidation(m message, v session.ValidationView, snapshot bool) {
	if r.cfg.Format == Plain && validationEnding(v) && (!snapshot || v.Visibility != "released" || len(v.Checks) != 0) {
		ids := lineIDs{agent: m.ids.agent, context: m.ids.context}
		if j := r.queuePromotionStatus(ids, uuid.UUID{}, true); j != nil {
			j.promotionChanged = true
			j.validations = append(j.validations, validationUpdate{m, v})
			return
		}
	}
	r.validation(m, v, snapshot)
}

func (r *runner) flushLandingChecks() {
	if r.running != nil {
		r.unpairedChecks(r.running.validations, nil)
	}
	for i := range r.pending {
		r.unpairedChecks(r.pending[i].validations, nil)
	}
}

// Only an unreleased live landing can stand in for an unnamed validation.
// Otherwise require an exact match. A failed read has no matches.
func (r *runner) unpairedChecks(checks []validationUpdate, views []session.PromotionView) {
	for _, check := range checks {
		if !slices.ContainsFunc(views, func(v session.PromotionView) bool {
			return check.view.Visibility != "released" && landingPending(v) && v.Visibility != "released" ||
				v.ValidationID != (uuid.UUID{}) && v.ValidationID == check.view.ValidationID
		}) {
			r.validation(check.origin, check.view, false)
		}
	}
}

func validationStateText(state string) string {
	switch state {
	case "recovery_pending":
		return "Check recovery isn't finished. Restart the host before new work."
	case "cancelled":
		return "Checks were cancelled."
	case "interrupted":
		return "Checks were interrupted."
	case "unavailable":
		return "The check result is unavailable."
	case "finished":
		return "Checks ended."
	case "stopping":
		return "Checks are stopping. Wait until they stop before new work."
	}
	return ""
}

func (r *runner) validation(m message, v session.ValidationView, opening bool) {
	m.validation = v.ValidationID
	if v.Visibility == "released" && v.Incident != nil {
		m.id("incident_id", v.Incident.IncidentID)
		m.sequence("incident_version", uint64(v.Incident.Version))
	}
	if r.cfg.Format == Log {
		r.writeService(renderValidationView(m.ids, v))
		r.remember(m)
		return
	}
	n := r.messages.count + 1
	text := validationStateText(v.State)
	if text == "" {
		text = fmt.Sprintf("Checks haven't ended. See /timeline @%d.", n)
	}
	if v.Visibility != "released" {
		if validationEnding(v) {
			text += fmt.Sprintf(" Check details are withheld; this isn't permission to land. See /timeline @%d.", n)
		}
		r.report(m, text)
		return
	}
	if v.State == "interrupted" || v.State == "cancelled" {
		text += " They didn't pass. Run them again only if still wanted."
	}
	if v.State == "finished" {
		if v.Gate == "passed" && len(v.NotLaunched) == 0 {
			if opening && v.Incident == nil && len(v.Checks) == 0 {
				return
			}
			text = "The required checks passed. That alone doesn't land the change."
		} else {
			text = "Required checks didn't pass."
		}
	}
	text += checkLocations(v.Checks, false)
	if (v.State == "finished" && v.Gate != "passed" || v.State == "unavailable") && !slices.ContainsFunc(v.Checks, func(c session.ValidationCheckView) bool {
		return c.Reason == v.Reason && c.Execution != nil
	}) {
		if advice := r.checkAdvice(v.Reason, n, false); advice != "" {
			text += " " + advice
		} else {
			text += fmt.Sprintf(" Check /timeline @%d before running them again.", n)
		}
	}
	if v.Incident != nil {
		text += "\nFailure grade: " + quoteValue(v.Incident.FailureGrade) + ". See /details for the incident."
	}
	var diagnostics int
	for _, c := range v.Checks {
		if c.Outcome != "passed" && c.Execution != nil && c.Execution.DiagnosticSequence > 0 {
			diagnostics++
		}
	}
	for _, c := range v.Checks {
		name := "Check " + quoteValue(c.CheckID)
		if c.Outcome == "not_launched" {
			if v.Gate == "pending" {
				text += "\n" + name + " hasn't started."
				continue
			}
			if slices.Contains(v.NotLaunched, c.CheckID) {
				continue
			}
		}
		if c.Outcome != "passed" && c.Execution != nil && c.Execution.DiagnosticSequence > 0 {
			if diagnostics > 1 {
				r.report(m, text)
				n, text = r.messages.count+1, ""
			}
			m.output = launcher.InspectOutput{Sequence: c.Execution.DiagnosticSequence, Artifact: "diagnostic"}
		}
		if text != "" {
			text += "\n"
		}
		text += name + " " + checkEnd(c) + "."
		if advice := r.resultAdvice(c, n); advice != "" {
			text += " " + advice
		}
		if onlyMissing(c) {
			continue
		}
		for _, node := range c.Nodes {
			text += "\n" + name + ": test " + testName(node) + " " + checkOutcome(node.Outcome) + "."
		}
		if c.MoreNodes != 0 {
			text += "\n" + moreTests(c.MoreNodes, n)
		}
	}
	for _, check := range v.NotLaunched {
		text += "\nCheck " + quoteValue(check) + " didn't run."
	}
	r.report(m, text)
}

func landingMessage(ids lineIDs, v session.PromotionView) message {
	m := message{ids: ids, record: v.ThroughSequence, subject: launcher.InspectCause{Kind: "landing", ID: v.RequestID}}
	m.id("landing", v.RequestID)
	m.id("workspace_id", v.WorkspaceID)
	m.failedRequest = v.FailedRequestID
	if v.Visibility == "released" {
		m.validation = v.ValidationID
		for _, c := range v.Checks {
			if c.Outcome != "passed" && c.Execution != nil && c.Execution.DiagnosticSequence > 0 {
				if m.output.Sequence != 0 {
					m.output = launcher.InspectOutput{} // let the landing lookup offer choices
					break
				}
				m.output = launcher.InspectOutput{Sequence: c.Execution.DiagnosticSequence, Artifact: "diagnostic"}
			}
		}
	}
	return m
}

func (r *runner) landingText(m message, v session.PromotionView, n uint64, historical bool) string {
	var text string
	switch v.State {
	case "accepted":
		text = "LANDED: main now has this change."
		if historical {
			text = "LANDED: this change went into main."
		}
	case "no_change":
		text = "Nothing new to land; main didn't move."
		// A sealed view includes the workspace only when there was no run.
		if v.Visibility == "sealed" && v.WorkspaceID != (uuid.UUID{}) {
			return text
		}
	case "conflict":
		text = "NOT LANDED: the change conflicts with an earlier change."
		if m.timeline == "" {
			text += " After updating it: " + r.landCommand(m.ids, n, landRequest)
		}
	case "cancelled":
		text = "NOT LANDED: cancelled. Request it again only if still wanted."
	case "dependency_failed":
		text = "NOT LANDED: the landing before it didn't succeed. Repair the change before another request."
	case "interrupted":
		text = "NOT LANDED: the landing was interrupted. Land it again if still wanted."
	case "unknown_failure":
		text = fmt.Sprintf("NOT LANDED: the landing failed for a reason this build can't explain. Check /cause @%d before landing it again.", n)
	case "rejected":
		text = r.rejectedLanding(m, v, n)
	case "pending", "finalizing":
		switch {
		case v.Phase == "recovery_pending":
			text = "Landing recovery isn't finished; whether main moved is unknown. Restart the host before another request."
		case v.Phase == "requirements_refresh_required" || v.Reason == "requirements_changed":
			text = r.landingAdvice("requirements_changed", n, m)
		case v.Phase == "finalizing" || v.State == "finalizing":
			text = "finishing the landing; whether main moved isn't confirmed"
		case v.Phase == "ready":
			text = "waiting for the final landing decision"
		default:
			text = "landing the change; running the required checks"
		}
		if v.Reason != "" && v.Reason != "requirements_changed" && v.Reason != "promotion_recovery_pending" && !(v.Phase == "recovery_pending" && v.Reason == "finalization_pending") {
			text += "\n" + r.landingAdvice(v.Reason, n, m)
		}
	default:
		text = fmt.Sprintf("This build can't read the landing state. Check /cause @%d before new work.", n)
	}
	if v.Visibility == "released" && !landingPending(v) && v.State != "rejected" {
		text += checkLocations(v.Checks, false)
		for _, advice := range r.landingRepairs(v.Checks, n, m.subject) {
			text += "\n" + advice
		}
	}
	if v.CheckStopping {
		text += "\nA landing check is still stopping. Wait until it has stopped before landing again."
	}
	if v.Visibility != "released" && (v.Phase == "recovery_pending" || v.State != "pending" && v.State != "finalizing") {
		text += "\nCheck details are withheld. To read what can be shown: " + r.outputCommand(n) + "."
	}
	return text
}

func (r *runner) landingRepairs(checks []session.ValidationCheckView, n uint64, subject launcher.InspectCause) []string {
	var advice []string
	environmentReported := false
	for _, c := range checks {
		// A request can give several checks the same setup failure.
		if c.Reason == "environment_unavailable" && environmentReported {
			continue
		}
		text := r.resultAdvice(c, n)
		if text == "" {
			continue
		}
		if c.Reason == "environment_unavailable" {
			environmentReported = true
			if subject.Kind == "landing" && subject.ID != (uuid.UUID{}) {
				text = environmentAdvice(c.CheckID, n)
			}
		}
		if !slices.Contains(advice, text) {
			advice = append(advice, text)
		}
	}
	return advice
}

func (r *runner) rejectedLanding(m message, v session.PromotionView, n uint64) string {
	if v.Visibility != "released" {
		return "NOT LANDED: the host refused the change."
	}
	var tests, others []string
	for _, c := range v.Checks {
		if c.Outcome == "passed" {
			continue
		}
		name := "Check " + quoteValue(c.CheckID)
		if onlyMissing(c) {
			if c.Execution == nil || c.Execution.Sandbox != "not_run" {
				others = append(others, name+" "+checkEnd(c)+".")
			}
			continue
		}
		if len(c.Nodes) == 0 && (len(v.Checks) > 1 && (c.Execution == nil || c.Execution.Sandbox != "not_run") || c.Outcome == "failed" || c.Reason == "cancelled" || c.Reason == "interrupted") {
			others = append(others, name+" "+checkEnd(c)+".")
		}
		for _, node := range c.Nodes {
			if node.Outcome == "failed" {
				tests = append(tests, testName(node)+" (check "+quoteValue(c.CheckID)+")")
			} else {
				others = append(others, name+": test "+testName(node)+" "+checkOutcome(node.Outcome)+".")
			}
		}
		if c.MoreNodes != 0 {
			others = append(others, moreTests(c.MoreNodes, n))
		}
	}
	if len(v.Checks) == 0 {
		return "NOT LANDED: " + r.landingAdvice(v.Reason, n, m)
	}
	text := rejectionHeadline(tests, v.Checks)
	for _, other := range append(others, r.landingRepairs(v.Checks, n, m.subject)...) {
		text += "\n" + other
	}
	if len(tests) == 0 && !slices.ContainsFunc(v.Checks, func(c session.ValidationCheckView) bool { return c.Execution != nil }) {
		return text + "\n" + r.landingAdvice(v.Reason, n, m)
	}
	return text + "\nAfter fixing the problem: " + r.landCommand(m.ids, n, landRequest)
}

func failedTestsText(tests []string) string {
	switch len(tests) {
	case 0:
		return "required checks didn't pass."
	case 1:
		return "a required test failed: " + tests[0]
	default:
		return "required tests failed:\n" + strings.Join(tests, "\n")
	}
}

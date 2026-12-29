package terminal

import (
	"slices"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func historyCheck(row launcher.TimelineRow) session.ValidationCheckView {
	return session.ValidationCheckView{CheckID: checkLabel(row.CheckName), Outcome: row.Status, Reason: row.Reason, Execution: (*session.CheckExecution)(row.Execution)}
}

// Only a disclosed finish has execution facts. Empty stages on such a
// finish mean a legacy landing; mid-turn finishes never use that encoding.
func checkLocation(c session.ValidationCheckView) string {
	x := c.Execution
	switch {
	case x == nil:
		return ""
	case x.Sandbox == "":
		return "This check is from an older version, which didn't use the sandbox."
	case x.Sandbox == "unknown" && x.HostBuild == "":
		return "The record doesn't say whether the test ran."
	case x.Sandbox == "unknown":
		text := "The program stopped before it recorded whether the tests ran."
		if x.HostBuild == "unknown" {
			text += " It didn't record whether the Go build ran either."
		} else if x.HostBuild == "ran" {
			text = "Go ran the build under your account. " + text
		}
		return text
	case x.Sandbox == "ran" && x.HostBuild == "ran":
		return "Go built the tests under your account; they ran in the offline sandbox."
	case x.Sandbox == "ran" && x.HostBuild == "unknown":
		return "Tests ran in the offline sandbox. The program stopped before it recorded whether the Go build ran."
	case x.Sandbox == "ran":
		return "Tests ran in the offline sandbox."
	case c.Reason == "build_failed" && x.HostBuild == "ran":
		return "The Go build failed. It runs under your account; no test ran."
	case x.HostBuild == "unknown":
		return "The program stopped before it recorded whether the Go build ran. No test started."
	case x.HostBuild == "ran":
		return "Go ran the build under your account, but no test started."
	default:
		return "No test started."
	}
}

func checkLocations(checks []session.ValidationCheckView, buildHeadline bool) string {
	var order []string
	names := make(map[string][]string)
	for _, c := range checks {
		location := checkLocation(c)
		if buildHeadline && c.Reason == "build_failed" && c.Execution != nil && c.Execution.HostBuild == "ran" && c.Execution.Sandbox == "not_run" {
			location = "Go builds run under your account; no test ran."
		}
		if location == "" {
			continue
		}
		if names[location] == nil {
			order = append(order, location)
		}
		names[location] = append(names[location], quoteValue(c.CheckID))
	}
	if len(order) == 1 {
		return "\n" + order[0]
	}
	var b strings.Builder
	for _, location := range order {
		b.WriteString("\n")
		b.WriteString(strings.Join(names[location], ", "))
		b.WriteString(": ")
		b.WriteString(location)
	}
	return b.String()
}

func checkEnd(c session.ValidationCheckView) string {
	// An unlaunched sibling can carry the earlier check's stop reason.
	if c.Outcome == "not_launched" {
		return checkOutcome(c.Outcome)
	}
	switch c.Reason {
	case "cancelled", "checks_cancelled":
		return "was cancelled"
	case "interrupted", "checks_interrupted":
		return "was interrupted"
	case "build_failed":
		return "couldn't finish"
	}
	if c.Execution != nil && c.Execution.Sandbox == "not_run" {
		if c.Execution.HostBuild == "ran" {
			return "couldn't finish"
		}
		return "didn't start"
	}
	if onlyMissing(c) {
		return checkOutcome("missing")
	}
	return checkOutcome(c.Outcome)
}

func rejectionHeadline(tests []string, checks []session.ValidationCheckView) string {
	// A build failure may have stopped other checks before launch.
	if slices.ContainsFunc(checks, func(c session.ValidationCheckView) bool {
		return c.Outcome != "not_launched" && c.Reason == "build_failed"
	}) {
		text := "NOT LANDED: the Go build failed." + checkLocations(checks, true)
		if len(tests) != 0 {
			text += "\n" + failedTestsText(tests)
		}
		return text
	}
	location := checkLocations(checks, false)
	if len(tests) == 0 {
		for _, c := range checks {
			if c.Outcome == "not_launched" || c.Execution != nil && c.Execution.Sandbox == "not_run" && c.Execution.HostBuild == "not_run" {
				return "NOT LANDED: a required check couldn't start." + location
			}
			if c.Outcome != "passed" && c.Outcome != "failed" {
				return "NOT LANDED: a required check couldn't finish." + location
			}
		}
	}
	return "NOT LANDED: " + failedTestsText(tests) + location
}

func (r *runner) resultAdvice(c session.ValidationCheckView, n uint64) string {
	if c.Outcome == "passed" || c.Outcome == "not_launched" || c.Outcome == "running" {
		return ""
	}
	if slices.Contains([]string{"cancelled", "interrupted", "checks_cancelled", "checks_interrupted"}, c.Reason) || c.Outcome == "cancelled" || c.Outcome == "interrupted" {
		return ""
	}
	if c.Reason == "environment_unavailable" {
		return environmentAdvice(c.CheckID, 0)
	}
	output := c.Execution != nil && c.Execution.DiagnosticSequence > 0
	advice := r.checkAdvice(c.Reason, n, output)
	if c.Execution == nil {
		return advice
	}
	if _, known := hostCauses[c.Reason]; known && advice == "" && strings.HasPrefix(c.Reason, "checks_") && c.Reason != "checks_failed" {
		return plainCause(c.Reason, "", n, false)
	}
	if c.Reason == "unittest_fixture_error" {
		advice = "A test fixture failed."
	}
	if advice == "" || c.Reason == "unittest_load_error" || c.Reason == "unittest_runner_error" || c.Reason == "unittest_fixture_error" {
		if c.Execution.Sandbox == "ran" || c.Execution.Sandbox == "unknown" {
			advice = strings.TrimSpace(advice + " The evidence doesn’t show whether the sandbox caused this failure.")
		}
	} else if c.Reason != "build_failed" && c.Reason != "checks_execution_incomplete" && c.Reason != "checks_conversion_failed" {
		return advice
	}
	if output {
		return strings.TrimSpace(advice + " Read the check output with " + r.outputCommand(n) + ".")
	}
	return strings.TrimSpace(advice + " No diagnostic output was recorded for this check.")
}

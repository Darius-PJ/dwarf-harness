package validation

import (
	_ "embed"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

//go:embed unittest_driver.py
var unittestDriver string

//go:embed unittest_canary.py
var unittestCanaryTemplate string

func reconcileUnittest(r *unittestReducer, f *ledger.ValidationAttemptFinished, stopReason string, overflow bool) {
	f.RequiredResults = r.results()
	f.Canary, f.RunnerSuspect = r.canary(f.RootPID)
	f.Outcome, f.Reason = "no_status", "no_execution"
	if r.executed {
		f.Outcome = "incomplete"
	}
	if stopReason != "" {
		f.Outcome, f.Reason = "incomplete", stopReason
		if stopReason == "timeout" {
			f.Outcome = "timeout"
		}
		return
	}
	if !f.RootExited || !f.TreeClosed || !f.IOJoined || f.ClosureProof != "live" {
		f.Reason = "recovery_pending"
		return
	}
	if f.InputIntegrity != "verified" {
		switch f.InputIntegrity {
		case "changed":
			f.Reason = "input_changed"
		case "missing":
			f.Reason = "input_missing"
		default:
			f.Reason = "integrity_unavailable"
		}
		return
	}
	if overflow {
		f.Reason = "output_truncated"
		return
	}
	if r.invalid {
		f.Reason = "invalid_output"
		return
	}
	switch {
	case r.refused || r.start != nil && (r.start.Implementation != "cpython" || r.start.ToolchainVersion != r.version || !r.start.Isolated || !r.start.NoSite || !r.start.NoBytecode):
		f.Reason = "runtime_mismatch"
	case r.loadError:
		f.Reason = "unittest_load_error"
	case r.driverError:
		f.Reason = "unittest_runner_error"
	}
	if f.Reason != "no_execution" {
		f.Outcome = "incomplete"
		if r.counts.Run == 0 {
			f.Outcome = "infra_failure"
			f.Canary = ledger.ValidationCanaryResult{State: "not_run", TemplateSHA256: r.check.Canary.TemplateSHA256}
			f.RunnerSuspect = false
		}
		return
	}
	// A fixture callback is execution even when it prevents every required
	// method from starting. It never masks an unbound or missing canary.
	if !r.executed && !r.fixture {
		return
	}
	if f.Canary.State != "expected_failed" {
		f.Reason = "canary_" + f.Canary.State
		return
	}
	if r.fixture {
		f.Reason = "unittest_fixture_error"
		return
	}
	if r.end == nil {
		f.Reason = "terminal_missing"
		return
	}
	for _, n := range f.RequiredResults {
		if n.Outcome == "missing" || n.Outcome == "unfinished" {
			f.Reason = "terminal_missing"
			return
		}
	}
	if !f.ExitKnown || f.ExitCode == nil || *f.ExitCode != r.end.Code || r.end.Code != 1 {
		f.Reason = "exit_mismatch"
		return
	}
	for _, n := range f.RequiredResults {
		if n.Outcome == "skipped" {
			f.Outcome, f.Reason = "skipped", "required_skipped"
			return
		}
	}
	for _, n := range f.RequiredResults {
		if n.Outcome == "failed" {
			f.Outcome, f.Reason = "failed", "required_failed"
			return
		}
	}
	if r.end.unittestCounts != (unittestCounts{Run: int64(len(r.check.Inventory) + 1), Stopped: int64(len(r.check.Inventory) + 1), Failures: 1}) {
		f.Reason = "invalid_output"
		return
	}
	f.Outcome, f.Reason = "passed", "required_passed"
}

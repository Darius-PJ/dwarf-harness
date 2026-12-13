package validation

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestUnittestReconcile(t *testing.T) {
	t.Parallel()
	type frame = map[string]any
	for _, row := range []struct {
		name, fixture, outcome, reason, canary string
		exit                                   int64
		overflow, suspect                      bool
		mutate                                 func([]frame) []frame
	}{
		{name: "complete", outcome: "passed", reason: "required_passed", canary: "expected_failed", exit: 1},
		{name: "name swapped count unchanged", outcome: "incomplete", reason: "invalid_output", exit: 1, mutate: func(f []frame) []frame {
			for _, v := range f {
				if v["name"] == "test_required.py::Case.test_a" {
					v["name"] = "test_required.py::Case.test_b"
				}
			}
			return f
		}},
		{name: "success removed", outcome: "incomplete", reason: "invalid_output", exit: 1, mutate: func(f []frame) []frame {
			return slices.DeleteFunc(f, func(v frame) bool { return v["name"] == "test_required.py::Case.test_a" && v["event"] == "result" })
		}},
		{name: "outside inventory", outcome: "incomplete", reason: "invalid_output", exit: 1, mutate: func(f []frame) []frame { f[3]["name"] = "test_required.py::Other.test_extra"; return f }},
		{name: "native exit zero", outcome: "incomplete", reason: "exit_mismatch", canary: "expected_failed", exit: 0},
		{name: "canary nonce", outcome: "incomplete", reason: "canary_unbound", canary: "unbound", exit: 1, suspect: true, mutate: func(f []frame) []frame {
			f[12]["message"] = strings.Replace(f[12]["message"].(string), f[0]["nonce"].(string), strings.Repeat("b", 64), 1)
			return f
		}},
		{name: "canary pid", outcome: "incomplete", reason: "canary_unbound", canary: "unbound", exit: 1, suspect: true, mutate: func(f []frame) []frame {
			f[12]["message"] = unittestMarker + f[0]["nonce"].(string) + ":999999"
			return f
		}},
		{name: "no canary", outcome: "incomplete", reason: "canary_missing", canary: "missing", exit: 1, suspect: true, mutate: func(f []frame) []frame {
			f = slices.DeleteFunc(f, func(v frame) bool { return v["name"] == unittestCanaryName })
			end := f[len(f)-1]
			end["tests_run"], end["tests_stopped"], end["failures"] = 2, 2, 0
			return f
		}},
		{name: "cut before end", outcome: "incomplete", reason: "terminal_missing", canary: "expected_failed", exit: 1, mutate: func(f []frame) []frame { return f[:len(f)-1] }},
		{name: "counter disagreement", outcome: "incomplete", reason: "invalid_output", exit: 1, mutate: func(f []frame) []frame { f[len(f)-1]["tests_run"] = 4; return f }},
		{name: "output budget", outcome: "incomplete", reason: "output_truncated", exit: 1, overflow: true},
		{name: "fixture removed", fixture: "fixture", outcome: "no_status", reason: "no_execution", canary: "expected_failed", exit: 1, mutate: func(f []frame) []frame {
			f = slices.DeleteFunc(f, func(v frame) bool { return v["event"] == "fixture" })
			f[len(f)-1]["errors"] = 0
			return f
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			fixture := row.fixture
			if fixture == "" {
				fixture = "pass"
			}
			stream, err := os.ReadFile("testdata/unittest/" + fixture + ".jsonl")
			if err != nil {
				t.Fatal(err)
			}
			var frames []frame
			for _, line := range bytes.Split(bytes.TrimSpace(stream), []byte{'\n'}) {
				var f frame
				if err := json.Unmarshal(line, &f); err != nil {
					t.Fatal(err)
				}
				frames = append(frames, f)
			}
			start, err := decodeUnittestFrame(bytes.SplitN(stream, []byte{'\n'}, 2)[0])
			if err != nil {
				t.Fatal(err)
			}
			template, err := CanaryTemplate("python-unittest", 1)
			if err != nil {
				t.Fatal(err)
			}
			check := ledger.CheckSpec{Canary: ledger.ValidationCanarySpec{TemplateSHA256: sha256.Sum256(template)}}
			for _, name := range frames[1]["names"].([]any) {
				check.Inventory = append(check.Inventory, ledger.ValidationInventoryNode{Package: ".", Name: name.(string), Expected: "passed"})
			}
			binding := canaryBinding{Nonce: start.Nonce}
			if row.mutate != nil {
				frames = row.mutate(frames)
				stream = nil
				for i, f := range frames {
					f["seq"] = i + 1
					b, err := json.Marshal(f)
					if err != nil {
						t.Fatal(err)
					}
					stream = append(append(stream, b...), '\n')
				}
			}
			r := newUnittestReducer(check, binding, start.ToolchainVersion)
			limit := int64(len(stream))
			if row.overflow {
				limit--
			}
			c := &collection{limit: limit, reducer: r, cancel: func() {}}
			writer := collectionWriter{c: c, stdout: true}
			for len(stream) != 0 {
				n := min(17, len(stream))
				if _, err := writer.Write(stream[:n]); err != nil {
					t.Fatal(err)
				}
				stream = stream[n:]
			}
			r.finish()
			f := ledger.ValidationAttemptFinished{ValidationID: uuid.NewV7(), AttemptID: uuid.NewV7(), RunID: uuid.NewV7(), Started: true, ExitKnown: true, ExitCode: &row.exit, RootPID: start.PID, RootExited: true, TreeClosed: true, IOJoined: true, ClosureProof: "live", InputIntegrity: "verified", Artifacts: []ledger.ValidationArtifact{}}
			reconcileUnittest(r, &f, "", c.overflow)
			f.Canary.CanarySHA256, f.Canary.NonceSHA256 = ledger.Digest{1}, ledger.Digest{2}
			if f.Outcome != row.outcome || f.Reason != row.reason || row.canary != "" && f.Canary.State != row.canary || f.RunnerSuspect != row.suspect {
				t.Fatalf("finish=%+v want=%s/%s/%s suspect=%t", f, row.outcome, row.reason, row.canary, row.suspect)
			}
			if _, err := f.Encode(); err != nil {
				t.Fatalf("finish encoding: %v %+v", err, f)
			}
		})
	}
}

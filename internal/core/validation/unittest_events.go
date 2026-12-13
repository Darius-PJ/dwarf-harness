package validation

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

const unittestCanaryName = "dwarf_canary_v1.py::DwarfCanaryV1.test_dwarf_canary_v1"
const unittestMarker = "DWARF_UNITTEST_CANARY_V1:"

type unittestCounts struct {
	Stopped             int64 `json:"tests_stopped"`
	Run                 int64 `json:"tests_run"`
	Failures            int64 `json:"failures"`
	Errors              int64 `json:"errors"`
	Skipped             int64 `json:"skipped"`
	ExpectedFailures    int64 `json:"expected_failures"`
	UnexpectedSuccesses int64 `json:"unexpected_successes"`
}

type unittestFrame struct {
	Version          int64    `json:"version"`
	Seq              int64    `json:"seq"`
	Nonce            string   `json:"nonce"`
	Event            string   `json:"event"`
	PID              int64    `json:"pid"`
	Implementation   string   `json:"implementation"`
	ToolchainVersion string   `json:"toolchain_version"`
	Isolated         bool     `json:"isolated"`
	NoSite           bool     `json:"no_site"`
	NoBytecode       bool     `json:"no_bytecode"`
	Name             string   `json:"name"`
	Names            []string `json:"names"`
	Kind             string   `json:"kind"`
	Exception        string   `json:"exception"`
	Message          string   `json:"message"`
	unittestCounts
	Code int64 `json:"code"`
}

// Each event has an exact shape. In particular, absent counters cannot silently
// become zero, and a repeated JSON key cannot replace an earlier identity.
func decodeUnittestFrame(line []byte) (unittestFrame, error) {
	var f unittestFrame
	d := json.NewDecoder(bytes.NewReader(line))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return f, ledger.ErrInvalid
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return f, err
		}
		key, ok := t.(string)
		if !ok || fields[key] != nil {
			return f, ledger.ErrInvalid
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil || bytes.Equal(raw, []byte("null")) {
			return f, ledger.ErrInvalid
		}
		fields[key] = raw
	}
	if _, err := d.Token(); err != nil {
		return f, err
	}
	if _, err := d.Token(); err != io.EOF {
		return f, ledger.ErrInvalid
	}
	if err := json.Unmarshal(line, &f); err != nil {
		return f, err
	}
	keys := "version seq nonce event"
	switch f.Event {
	case "start":
		keys += " pid implementation toolchain_version isolated no_site no_bytecode"
	case "refused", "driver_error":
	case "load_error", "test_start", "test_stop":
		keys += " name"
	case "loaded":
		keys += " names"
	case "result":
		keys += " name kind exception"
		if f.Name == unittestCanaryName {
			keys += " message"
		}
	case "fixture":
		keys += " kind"
	case "end":
		keys += " tests_stopped tests_run failures errors skipped expected_failures unexpected_successes code"
	default:
		return f, ledger.ErrInvalid
	}
	want := strings.Fields(keys)
	if len(fields) != len(want) {
		return f, ledger.ErrInvalid
	}
	for _, key := range want {
		if fields[key] == nil {
			return f, ledger.ErrInvalid
		}
	}
	return f, nil
}

type unittestNodeState struct {
	starts, stops, results, successes int
	failed, skipped                   bool
}

type unittestReducer struct {
	check                                                               ledger.CheckSpec
	binding                                                             canaryBinding
	version                                                             string
	nodes                                                               map[string]*unittestNodeState
	pending                                                             []byte
	sequence                                                            int64
	start, end                                                          *unittestFrame
	counts                                                              unittestCounts
	current                                                             string
	loaded, refused, loadError, driverError, fixture, executed, invalid bool
	canaryOrder, markerOutside                                          bool
	canaryResult                                                        *unittestFrame
}

func newUnittestReducer(c ledger.CheckSpec, b canaryBinding, version string) *unittestReducer {
	r := &unittestReducer{check: c, binding: b, version: version, nodes: map[string]*unittestNodeState{}}
	for _, n := range c.Inventory {
		r.nodes[n.Name] = &unittestNodeState{}
	}
	r.nodes[unittestCanaryName] = &unittestNodeState{}
	return r
}

func (r *unittestReducer) write(p []byte) {
	for len(p) != 0 {
		at := bytes.IndexByte(p, '\n')
		if at < 0 {
			r.pending = append(r.pending, p...)
			return
		}
		r.pending = append(r.pending, p[:at]...)
		f, err := decodeUnittestFrame(r.pending)
		if err != nil {
			r.invalid = true
		} else {
			r.event(f)
		}
		r.pending = r.pending[:0]
		p = p[at+1:]
	}
}

func (r *unittestReducer) finish() {
	if len(r.pending) != 0 {
		r.invalid = true
	}
	if r.end != nil && r.end.unittestCounts != r.counts {
		r.invalid = true
	}
}

func (r *unittestReducer) event(f unittestFrame) {
	r.sequence++
	if f.Version != 1 || f.Seq != r.sequence || f.Nonce != r.binding.Nonce || r.end != nil {
		r.invalid = true
	}
	if f.Event != "start" && r.start == nil {
		r.invalid = true
	}
	// Names and version text are also frame text; a marker is permitted only
	// as the canary result's message, never elsewhere in the stream.
	for _, text := range append([]string{f.Name, f.Kind, f.Exception, f.ToolchainVersion, f.Implementation}, f.Names...) {
		if strings.Contains(text, unittestMarker) {
			r.markerOutside = true
		}
	}
	if f.Message != "" && (f.Event != "result" || f.Name != unittestCanaryName) {
		r.markerOutside = true
	}
	switch f.Event {
	case "start":
		if r.start != nil || f.Seq != 1 || f.PID <= 0 {
			r.invalid = true
		}
		r.start = &f
	case "refused":
		if r.loaded || r.refused {
			r.invalid = true
		}
		r.refused = true
	case "load_error":
		if r.nodes[f.Name] == nil || f.Name == unittestCanaryName || r.loaded {
			r.invalid = true
		}
		r.loadError = true
	case "driver_error":
		r.driverError = true
	case "loaded":
		var names []string
		for _, n := range r.check.Inventory {
			names = append(names, n.Name)
		}
		if r.loaded || r.loadError || r.refused || !slices.Equal(f.Names, names) {
			r.invalid = true
		}
		r.loaded = true
	case "test_start":
		n := r.nodes[f.Name]
		if n == nil || !r.loaded || r.current != "" {
			r.invalid = true
			return
		}
		if f.Name == unittestCanaryName {
			for name, node := range r.nodes {
				if name != unittestCanaryName && node.starts != node.stops {
					r.canaryOrder = true
				}
			}
		} else {
			r.executed = true
			if n.starts != 0 {
				r.invalid = true
			}
			if r.nodes[unittestCanaryName].starts != 0 {
				r.canaryOrder = true
			}
		}
		n.starts++
		r.counts.Run++
		r.current = f.Name
	case "result", "fixture":
		if !r.loaded {
			r.invalid = true
		}
		if !r.countResult(f.Kind) {
			r.invalid = true
			return
		}
		if f.Event == "fixture" {
			if r.current != "" || f.Kind != "error" && f.Kind != "skip" {
				r.invalid = true
			}
			r.fixture = true
			return
		}
		n := r.nodes[f.Name]
		if n == nil || r.current != f.Name {
			r.invalid = true
			return
		}
		n.results++
		if f.Name == unittestCanaryName {
			r.canaryResult = &f
			return
		}
		switch f.Kind {
		case "success":
			n.successes++
		case "failure", "error", "sub_failure", "sub_error", "unexpected_success":
			n.failed = true
		case "skip", "expected_failure":
			n.skipped = true
		}
		if n.successes > 1 || n.successes != 0 && (n.failed || n.skipped) {
			r.invalid = true
		}
	case "test_stop":
		n := r.nodes[f.Name]
		if n == nil || r.current != f.Name {
			r.invalid = true
			return
		}
		n.stops++
		r.counts.Stopped++
		r.current = ""
		if f.Name != unittestCanaryName && !n.failed && !n.skipped && n.successes != 1 {
			r.invalid = true
		}
	case "end":
		if r.current != "" && !r.driverError {
			r.invalid = true
		}
		r.end = &f
	}
}

func (r *unittestReducer) countResult(kind string) bool {
	switch kind {
	case "success", "sub_success":
	case "failure", "sub_failure":
		r.counts.Failures++
	case "error", "sub_error":
		r.counts.Errors++
	case "skip":
		r.counts.Skipped++
	case "expected_failure":
		r.counts.ExpectedFailures++
	case "unexpected_success":
		r.counts.UnexpectedSuccesses++
	default:
		return false
	}
	return true
}

func (r *unittestReducer) results() []ledger.ValidationRequiredResult {
	results := make([]ledger.ValidationRequiredResult, 0, len(r.check.Inventory))
	for _, node := range r.check.Inventory {
		n := r.nodes[node.Name]
		outcome := "passed"
		switch {
		case n.starts == 0:
			outcome = "missing"
		case n.stops == 0:
			outcome = "unfinished"
		case n.failed:
			outcome = "failed"
		case n.skipped:
			outcome = "skipped"
		}
		results = append(results, ledger.ValidationRequiredResult{Package: node.Package, Name: node.Name, Outcome: outcome})
	}
	return results
}

func (r *unittestReducer) canary(pid int64) (ledger.ValidationCanaryResult, bool) {
	c := ledger.ValidationCanaryResult{State: "not_run", TemplateSHA256: r.check.Canary.TemplateSHA256}
	if !r.loaded {
		return c, false
	}
	n := r.nodes[unittestCanaryName]
	c.State = "ambiguous"
	switch {
	case r.markerOutside || r.canaryOrder || n.starts > 1 || n.results > 1 || n.stops > 1:
	case n.starts == 0:
		c.State = "missing"
	case r.canaryResult == nil || n.stops != 1:
	case r.canaryResult.Kind == "success" || r.canaryResult.Kind == "skip" || r.canaryResult.Kind == "expected_failure":
		c.State = "passed"
	case r.canaryResult.Kind == "failure":
		message := r.canaryResult.Message
		parts := strings.Split(message, ":")
		if len(parts) != 3 || parts[0] != "DWARF_UNITTEST_CANARY_V1" {
			break
		}
		markerPID, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || markerPID <= 0 {
			break
		}
		c.ObservedPID = markerPID
		c.MarkerSHA256 = sha256.Sum256([]byte(message))
		c.State = "unbound"
		if r.start != nil && r.start.PID == pid && markerPID == pid && message == unittestMarker+r.binding.Nonce+":"+strconv.FormatInt(pid, 10) {
			c.State = "expected_failed"
		}
	}
	return c, c.State != "expected_failed"
}

package validation

import (
	"bytes"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// DiagnosticText selects decoded check diagnostics from detached finish bodies.
// For nonpassing Go checks, failed-test and package output precede stderr and
// other test output. Python diagnostics are stderr in stream order. Bodies that
// are not diagnostic streams, and malformed event lines, are never rendered.
func DiagnosticText(finish ledger.ValidationAttemptFinished, bodies map[ledger.Digest][]byte) string {
	var events, stderr []byte
	for _, artifact := range finish.Artifacts {
		switch artifact.Kind {
		case "events":
			events = bodies[artifact.SHA256]
		case "stderr":
			stderr = bodies[artifact.SHA256]
		}
	}
	failed := map[string]bool{}
	for _, result := range finish.RequiredResults {
		if result.Outcome == "failed" {
			failed[result.Package+"\x00"+result.Name] = true
		}
	}
	var priority, rest strings.Builder
	for line := range bytes.SplitSeq(events, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		event, err := decodeGoEvent(line)
		if err != nil || event.Output == "" {
			continue
		}
		if finish.Outcome != "passed" && (event.Test == "" || failed[event.Package+"\x00"+event.Test]) {
			priority.WriteString(event.Output)
		} else {
			rest.WriteString(event.Output)
		}
	}
	if finish.Outcome == "passed" {
		rest.Write(stderr)
		return strings.ToValidUTF8(rest.String(), "\ufffd")
	}
	priority.Write(stderr)
	priority.WriteString(rest.String())
	return strings.ToValidUTF8(priority.String(), "\ufffd")
}

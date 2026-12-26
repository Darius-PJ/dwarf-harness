package validation

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"unicode/utf8"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// DiagnosticCursor belongs to one immutable finish and selector. Offsets address
// the source line and its decoded output, never an unverified client cursor.
type DiagnosticCursor struct {
	Phase, SourceOffset, OutputOffset int
}

type DiagnosticPageResult struct {
	Text      string
	Cursor    DiagnosticCursor
	Next      bool
	Artifact  string
	TailBytes int
}

type diagnosticPhase struct{ artifact, selection string }

func pythonFinish(finish ledger.ValidationAttemptFinished) bool {
	template, err := CanaryTemplate("python-unittest", 1)
	return err == nil && finish.Canary.TemplateSHA256 == sha256.Sum256(template)
}

func diagnosticPhases(finish ledger.ValidationAttemptFinished, selector string) []diagnosticPhase {
	if selector != "diagnostic" {
		return []diagnosticPhase{{selector, "all"}}
	}
	if pythonFinish(finish) {
		return []diagnosticPhase{{"stderr", "all"}}
	}
	if finish.Outcome == "passed" {
		return []diagnosticPhase{{"events", "all"}, {"stderr", "all"}}
	}
	return []diagnosticPhase{{"events", "priority"}, {"stderr", "all"}, {"events", "rest"}}
}

func diagnosticFailures(finish ledger.ValidationAttemptFinished) map[string]bool {
	failed := make(map[string]bool)
	for _, node := range finish.RequiredResults {
		if node.Outcome == "failed" {
			failed[node.Package+"\x00"+node.Name] = true
		}
	}
	return failed
}

func diagnosticEventSelected(selection, pkg, test string, failed map[string]bool) bool {
	priority := test == "" || failed[pkg+"\x00"+test]
	return selection == "all" || selection == "priority" && priority || selection == "rest" && !priority
}

func diagnosticEventSource(body []byte, complete bool) ([]byte, int) {
	if !complete && len(body) != 0 && body[len(body)-1] != '\n' {
		end := bytes.LastIndexByte(body, '\n') + 1
		return body[:end], len(body) - end
	}
	return body, 0
}

// CheckDiagnosticEvents validates the event stream and checks each sequence
// of event text in the pager's release order. Python frames must decode even
// for diagnostic, which releases only stderr. The caller separately checks
// the raw source and the other artifacts. check must not retain text.
func CheckDiagnosticEvents(finish ledger.ValidationAttemptFinished, selector string, body []byte, check func([]byte) error) error {
	if !utf8.Valid(body) {
		return ledger.ErrInvalid
	}
	for _, artifact := range finish.Artifacts {
		if artifact.Kind == "events" {
			body, _ = diagnosticEventSource(body, artifact.Complete)
			break
		}
	}
	if pythonFinish(finish) {
		for line := range bytes.SplitSeq(body, []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			if _, err := decodeUnittestFrame(line); err != nil {
				return ledger.ErrInvalid
			}
		}
		if selector == "events" {
			return check(body)
		}
		return nil
	}
	failed := diagnosticFailures(finish)
	// Decoded Output bytes cannot exceed their JSON source; reuse one buffer
	// across phases rather than retaining both priority and rest.
	text := make([]byte, 0, len(body))
	for _, phase := range diagnosticPhases(finish, selector) {
		if phase.artifact != "events" {
			continue
		}
		text = text[:0]
		for line := range bytes.SplitSeq(body, []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			event, err := decodeGoEvent(line)
			if err != nil {
				return ledger.ErrInvalid
			}
			if diagnosticEventSelected(phase.selection, event.Package, event.Test, failed) {
				text = append(text, event.Output...)
			}
		}
		if err := check(text); err != nil {
			return err
		}
	}
	return nil
}

// DiagnosticPage reads at most one verified artifact at a time and retains at
// most 16 KiB of text. Python events show the recorded driver frames; Go events
// show decoded output. read must verify and veto the whole source before
// returning it. A malformed complete event line rejects the entire fragment.
func DiagnosticPage(finish ledger.ValidationAttemptFinished, selector string, cursor DiagnosticCursor, read func(string) ([]byte, error)) (DiagnosticPageResult, error) {
	phases := diagnosticPhases(finish, selector)
	if cursor.Phase < 0 || cursor.Phase >= len(phases) || cursor.SourceOffset < 0 || cursor.OutputOffset < 0 {
		return DiagnosticPageResult{}, ledger.ErrInvalid
	}
	p := phases[cursor.Phase]
	result := DiagnosticPageResult{Cursor: cursor, Artifact: p.artifact}
	var artifact *ledger.ValidationArtifact
	for i := range finish.Artifacts {
		if finish.Artifacts[i].Kind == p.artifact {
			artifact = &finish.Artifacts[i]
			break
		}
	}
	advance := func() {
		result.Cursor = DiagnosticCursor{Phase: cursor.Phase + 1}
		result.Next = result.Cursor.Phase < len(phases)
	}
	if artifact == nil {
		advance()
		return result, nil
	}
	body, err := read(p.artifact)
	if err != nil {
		return DiagnosticPageResult{}, err
	}
	if !utf8.Valid(body) {
		return DiagnosticPageResult{}, ledger.ErrInvalid
	}
	pythonEvents := p.artifact == "events" && pythonFinish(finish)
	if p.artifact == "events" {
		body, result.TailBytes = diagnosticEventSource(body, artifact.Complete)
		for line := range bytes.SplitSeq(body, []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			if pythonEvents {
				_, err = decodeUnittestFrame(line)
			} else {
				_, err = decodeGoEvent(line)
			}
			if err != nil {
				return DiagnosticPageResult{}, ledger.ErrInvalid
			}
		}
	}
	if cursor.SourceOffset > len(body) {
		return DiagnosticPageResult{}, ledger.ErrInvalid
	}
	if p.artifact != "events" || pythonEvents {
		start := cursor.SourceOffset + cursor.OutputOffset
		if start > len(body) || start < len(body) && !utf8.RuneStart(body[start]) {
			return DiagnosticPageResult{}, ledger.ErrInvalid
		}
		end := min(start+(16<<10), len(body))
		for end > start && end < len(body) && !utf8.RuneStart(body[end]) {
			end--
		}
		result.Text = string(body[start:end])
		if end < len(body) {
			result.Cursor = DiagnosticCursor{Phase: cursor.Phase, SourceOffset: end}
			result.Next = true
		} else {
			advance()
		}
		return result, nil
	}
	failed := diagnosticFailures(finish)
	var text strings.Builder
	for result.Cursor.SourceOffset < len(body) {
		start := result.Cursor.SourceOffset
		end := len(body)
		output := ""
		if p.artifact == "events" {
			if n := bytes.IndexByte(body[start:], '\n'); n >= 0 {
				end = start + n
			}
			line := body[start:end]
			next := min(end+1, len(body))
			if len(line) == 0 {
				result.Cursor.SourceOffset = next
				continue
			}
			event, _ := decodeGoEvent(line) // the entire source was checked above
			if !diagnosticEventSelected(p.selection, event.Package, event.Test, failed) {
				result.Cursor.SourceOffset = next
				continue
			}
			output = event.Output
			end = next
		}
		offset := result.Cursor.OutputOffset
		if offset > len(output) || offset < len(output) && !utf8.RuneStart(output[offset]) {
			return DiagnosticPageResult{}, ledger.ErrInvalid
		}
		n := min(len(output)-offset, (16<<10)-text.Len())
		for n > 0 && offset+n < len(output) && !utf8.RuneStart(output[offset+n]) {
			n--
		}
		text.WriteString(output[offset : offset+n])
		if offset+n < len(output) {
			result.Cursor.OutputOffset += n
			result.Text, result.Next = text.String(), true
			return result, nil
		}
		result.Cursor.SourceOffset, result.Cursor.OutputOffset = end, 0
		if text.Len() == 16<<10 && end < len(body) {
			result.Text, result.Next = text.String(), true
			return result, nil
		}
	}
	result.Text = text.String()
	advance()
	return result, nil
}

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

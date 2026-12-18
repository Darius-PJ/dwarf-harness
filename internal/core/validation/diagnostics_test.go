package validation

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestDiagnosticPages(t *testing.T) {
	t.Parallel()
	line := func(test, output string) string {
		raw, _ := json.Marshal(map[string]string{"Action": "output", "Package": "p", "Test": test, "Output": output})
		return string(raw) + "\n"
	}
	priority := strings.Repeat("界", 6000) + "\x1b[31mfailed\n"
	events := []byte(line("Other", "other\n") + line("Failed", priority) + line("", "package\n"))
	finish := ledger.ValidationAttemptFinished{Outcome: "failed", RequiredResults: []ledger.ValidationRequiredResult{{Package: "p", Name: "Failed", Outcome: "failed"}}, Artifacts: []ledger.ValidationArtifact{{Kind: "events", Complete: true}, {Kind: "stderr", Complete: true}}}
	read := func(kind string) ([]byte, error) {
		if kind == "events" {
			return events, nil
		}
		return []byte("stderr\n"), nil
	}
	var cursor DiagnosticCursor
	var got strings.Builder
	for {
		page, err := DiagnosticPage(finish, "diagnostic", cursor, read)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Text) > 16<<10 || !utf8.ValidString(page.Text) {
			t.Fatal("invalid output boundary")
		}
		got.WriteString(page.Text)
		cursor = page.Cursor
		if !page.Next {
			break
		}
	}
	if got.String() != priority+"package\nstderr\nother\n" {
		t.Fatal("diagnostic priority or page boundary changed")
	}
	// A malformed later line must not leak an earlier fragment as valid output.
	events = append(events, []byte("not-json\n")...)
	page, err := DiagnosticPage(finish, "events", DiagnosticCursor{}, read)
	if !errors.Is(err, ledger.ErrInvalid) || page.Text != "" {
		t.Fatalf("malformed source: %#v %v", page, err)
	}
}

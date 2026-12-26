package validation

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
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

func TestPythonDiagnosticPages(t *testing.T) {
	t.Parallel()
	template, err := CanaryTemplate("python-unittest", 1)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := os.ReadFile("testdata/unittest/pass.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	finish := ledger.ValidationAttemptFinished{
		Outcome: "incomplete",
		Artifacts: []ledger.ValidationArtifact{
			{Kind: "events", Complete: false},
			{Kind: "stderr", Complete: true},
		},
	}
	finish.Canary.TemplateSHA256 = sha256.Sum256(template)
	stderr := strings.Repeat("界", 6000) + "traceback\n"
	frames := string(stream)
	const tail = `{"version":`
	events := frames + tail
	read := func(kind string) ([]byte, error) {
		if kind == "events" {
			return []byte(events), nil
		}
		return []byte(stderr), nil
	}
	pages := func(selector string) string {
		t.Helper()
		var cursor DiagnosticCursor
		var got strings.Builder
		for {
			page, err := DiagnosticPage(finish, selector, cursor, read)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Text) > 16<<10 || !utf8.ValidString(page.Text) {
				t.Fatalf("%s split a rune or exceeded the page limit", selector)
			}
			if selector == "events" && page.TailBytes != len(tail) {
				t.Fatalf("events tail: %d", page.TailBytes)
			}
			got.WriteString(page.Text)
			if !page.Next {
				return got.String()
			}
			cursor = page.Cursor
		}
	}
	if pages("diagnostic") != stderr || pages("events") != frames {
		t.Fatal("Python pages changed stderr or the recorded frames")
	}
	var checked []string
	err = CheckDiagnosticEvents(finish, "events", []byte(events), func(text []byte) error {
		checked = append(checked, string(text))
		return nil
	})
	if err != nil || len(checked) != 1 || checked[0] != frames {
		t.Fatalf("events veto did not receive the released stream: %v", err)
	}

	events = strings.Replace(frames, `"seq":15`, `"seq":"15"`, 1)
	page, err := DiagnosticPage(finish, "events", DiagnosticCursor{}, read)
	if !errors.Is(err, ledger.ErrInvalid) || page.Text != "" {
		t.Fatalf("wrong frame member type: %#v %v", page, err)
	}

	goTemplate, err := CanaryTemplate("go-test-json", 1)
	if err != nil {
		t.Fatal(err)
	}
	finish.Canary.TemplateSHA256 = sha256.Sum256(goTemplate)
	events = frames
	page, err = DiagnosticPage(finish, "events", DiagnosticCursor{}, read)
	if !errors.Is(err, ledger.ErrInvalid) || page.Text != "" {
		t.Fatalf("Python frames under a Go finish: %#v %v", page, err)
	}
}

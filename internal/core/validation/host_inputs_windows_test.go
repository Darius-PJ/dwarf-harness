package validation

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func (f *goFixture) pinAssembly(t *testing.T, header string) {
	t.Helper()
	pin := func(path, text string) ledger.ValidationFile {
		t.Helper()
		h, _, err := f.store.PublishBody(t.Context(), strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		return ledger.ValidationFile{Path: path, Mode: "100644", Bytes: int64(len(text)), SHA256: h}
	}
	const assembly = "#include \"textflag.h\"\n#include \"local.h\"\nTEXT ·assembled(SB),FLAGS,$0-0\n\tRET\n"
	f.attempt.Check.DefiningFiles = []ledger.ValidationFile{
		pin("entry.s", assembly), pin("local.h", header), f.attempt.Check.DefiningFiles[0],
	}
	bindAttempt(t, &f.attempt)
}

func TestGoHostIncludeBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const suite = `package check
import "testing"
func assembled()
func TestRequired(t *testing.T) { assembled() }
`
	f := newGoFixture(t, suite, "")
	marker := "outside-" + uuid.NewV7().String()
	outside := filepath.Join(filepath.Dir(f.runner.runsRoot), "outside.h")
	testWrite(t, outside, []byte(marker+"\n"))
	f.pinAssembly(t, fmt.Sprintf("#include %q\n", outside))
	// Neither private copy may even get as far as provisioning a cold seed.
	f.runner.seedRoot = t.TempDir()
	refused := func(result Result, err error) {
		t.Helper()
		defer func() {
			if err := result.Release(); err != nil {
				t.Error(err)
			}
		}()
		finish := result.Finish()
		if err == nil || finish.Outcome != "infra_failure" || finish.Reason != "checks_host_include_denied" || finish.Started || finish.ClosureProof != "not_started" || finish.Canary.State != "not_run" {
			t.Fatalf("expected a pre-build refusal: %+v, err=%v", finish, err)
		}
		if _, err := finish.Encode(); err != nil {
			t.Fatal(err)
		}
		bodies := result.Bodies()
		for _, body := range bodies {
			if bytes.Contains(body, []byte(marker)) || bytes.Contains(body, []byte("outside.h")) {
				t.Fatal("retained outside content or target")
			}
		}
		diagnostic := DiagnosticText(finish, bodies)
		if !strings.Contains(diagnostic, "local.h:1") || strings.Contains(diagnostic, marker) {
			t.Fatalf("expected only the copied source location: %q", diagnostic)
		}
		t.Logf("%s: %s", finish.Reason, diagnostic)
	}
	refused(f.runner.Run(ctx, f.attempt, Notices{Prepared: func(context.Context, Inputs) error {
		t.Fatal("landing reached launch preparation")
		return nil
	}}))
	mid := captureMidTurnFixture(t, ctx, f, suite)
	mid.Check, mid.CheckSHA256 = f.attempt.Check, f.attempt.Queued.CheckSHA256
	refused(f.runner.RunMidTurn(ctx, mid, MidTurnNotices{Prepared: func(context.Context, MidTurnInputs) error {
		t.Fatal("mid-turn reached launch preparation")
		return nil
	}}))
	if entries, err := os.ReadDir(f.runner.seedRoot); err != nil || len(entries) != 0 {
		t.Fatalf("seed root after refusals: %v, %v", entries, err)
	}
}

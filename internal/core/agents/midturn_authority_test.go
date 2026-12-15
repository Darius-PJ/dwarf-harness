package agents

import (
	"bytes"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestMidTurnChecksAuthority(t *testing.T) {
	t.Parallel()
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprintf("foreign_%t", foreign), func(t *testing.T) {
			t.Parallel()
			var arguments string
			var posts atomic.Int64
			f := newTurnFixture(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
				model, _ := turnRequest(t, r)
				w.Header().Set("Content-Type", "text/event-stream")
				if posts.Add(1) == 1 {
					fmt.Fprint(w, turnAnthropic(model, turnCalls("checks_run_v1", arguments), ""))
				} else {
					fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
				}
			}, nil)
			prefix := "safe"
			if foreign {
				prefix = ""
			}
			scratch, _ := f.files(t, prefix)
			target := scratch.WorkspaceID
			if foreign {
				// A real second workspace is registered, but this context has no
				// grant or scratch binding there.
				if err := f.workspace.Close(); err != nil {
					t.Fatal(err)
				}
				other, registered := privateWorkspace(t, f.serviceFixture)
				f.workspace = other
				target = registered.ID
			}
			arguments = fmt.Sprintf(`{"schema":1,"checks":[%q]}`, target.String()+":first")
			sentinel := filepath.Join(scratch.Dir, "sentinel.txt")
			writeTestFile(t, sentinel, []byte("unchanged private scratch"))
			refs := func() []byte {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), "git", "-C", scratch.Dir, "for-each-ref", "--format=%(refname) %(objectname)")
				raw, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("refs: %v %s", err, raw)
				}
				return raw
			}
			before := refs()
			f.enable(t)
			_, start := f.send(t)
			ended, events := f.finished(t, start.TurnID)
			results := f.toolResults(t, events)
			if ended.Outcome != "finished" || len(results) != 1 || results[0].Status != "error" || results[0].Error == nil || results[0].Error.Code == "checks_read_scope" {
				t.Fatalf("ordinary authority denial missing: ending=%+v results=%+v", ended, results)
			}
			denied := false
			for _, event := range events {
				if begin, ok := event.Data.(ledger.RuntimeToolStarted); ok && begin.Operation == "checks.run" {
					t.Fatal("unauthorized call acquired a recognized checks start")
				}
				if result, ok := event.Data.(ledger.RuntimeToolResult); ok {
					denied = result.Outcome == "denied" && result.EffectReceiptSequence == 0
				}
			}
			if !denied {
				t.Fatal("ordinary denied tool result missing")
			}
			for _, typ := range []string{ledger.TypeValidationMidTurnRequested, ledger.TypeValidationMidTurnCaptured, ledger.TypeValidationMidTurnCheckStarted, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded, ledger.TypeValidationMidTurnReceipt} {
				if serviceCountRecords(t, f.service, typ) != 0 {
					t.Fatalf("unauthorized call wrote F4-152 type %s", typ)
				}
			}
			after, err := f.workspace.Scratch(t.Context(), scratch.ContextID, scratch.WorkspaceID)
			if err != nil || after != scratch || !bytes.Equal(before, refs()) || string(readTestFile(t, sentinel)) != "unchanged private scratch" {
				t.Fatalf("denied call changed scratch or refs: %+v %v", after, err)
			}
			roots, err := filepath.Glob(filepath.Join(f.root, "validation", "runs", "m*"))
			if err != nil || len(roots) != 0 {
				t.Fatalf("denied call made a capture root: %v %v", roots, err)
			}
		})
	}
}

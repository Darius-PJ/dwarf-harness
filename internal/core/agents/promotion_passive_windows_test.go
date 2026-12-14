package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func TestPromotionPassiveResults(t *testing.T) {
	t.Parallel()
	const acceptedSource = "package check\n// accepted model change\n"
	const check = "package check\nimport(\"os\";\"strings\";\"testing\")\nfunc TestRequired(t *testing.T){b,e:=os.ReadFile(\"subject.go\");if e!=nil{t.Fatal(e)};if strings.Contains(string(b),\"rejected\"){t.Fatal(\"required change failed\")}}\n"
	var f *promotionFixture
	var posts atomic.Int32
	requests := make(chan string, 16)
	base := newValidationFixture(t, []string{check}, false, func(w http.ResponseWriter, r *http.Request) {
		model, raw := turnRequest(t, r)
		requests <- passiveRequestText(t, raw)
		w.Header().Set("Content-Type", "text/event-stream")
		if posts.Add(1) == 1 {
			digest := sha256.Sum256([]byte("package check\n"))
			args := fmt.Sprintf(`{"schema":1,"workspace_id":%q,"task_context_id":%q,"path":"subject.go","expected_sha256":%q,"text":%q}`, f.registered.ID, f.origin.ContextID, fmt.Sprintf("%x", digest), acceptedSource)
			_, _ = io.WriteString(w, turnAnthropic(model, turnCalls("file_write_v1", args), ""))
		} else {
			_, _ = io.WriteString(w, turnAnthropic(model, nil, "Natural owner answer."))
		}
	})
	f = startPromotionFixture(t, base)
	binding := bindingOf(f.origin)
	capacity := paidPhysicalCapacity()
	capacity.MaxOperationBytes = 4 << 20
	if _, err := f.service.IssueGrant(t.Context(), binding, GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(f.service.p.authority), Spec: GrantSpec{GrantID: uuid.NewV7(), Grantee: binding, Operations: []string{"file.write"}, Resources: []ledger.Resource{{Kind: "workspace", Binding: ledger.Binding(binding), WorkspaceID: f.registered.ID}}, DataClass: "workspace", Recipients: []Binding{binding}, Limits: capacity, Lifetime: "until_revoked"}}); err != nil {
		t.Fatal(err)
	}
	scratch, err := f.workspace.Scratch(t.Context(), f.origin.ContextID, f.registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, author := f.send(t)
	written, events := f.finished(t, author.TurnID)
	if written.Outcome != "finished" || written.ModelCalls != 2 || written.ToolDispatches != 1 {
		t.Fatalf("model did not author the landing: %+v", written)
	}
	<-requests
	writeResult := <-requests
	if got := string(readTestFile(t, scratch.Dir+"/subject.go")); got != acceptedSource {
		t.Logf("model write events: %+v; subsequent request: %s", events, writeResult)
		t.Fatalf("model did not write its scratch: %q", got)
	}
	legacyRaw, legacy := passiveInput(t, f.turnFixture, f.origin, author.TurnID)
	if legacy.Schema != 1 || !bytes.Equal(legacyRaw, modelJSON(legacy)) {
		t.Fatal("stored schema-1 input changed")
	}
	before, beforePosts := f.store.Durable(), posts.Load()
	a := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	if view := f.wait(t, a.CommandID, true); view.State != "accepted" || f.canonical(t, "subject.go") != acceptedSource {
		t.Fatalf("model-authored landing failed: %+v", view)
	}
	f.edit(t, f.origin, "subject.go", "package check\n// rejected change\n")
	b := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID, Head: a.CommandID})
	if view := f.wait(t, b.CommandID, true); view.State != "rejected" {
		t.Fatalf("failed check did not reject the landing: %+v", view)
	}
	foreign := scopedWorkContext(t, f.service, binding, 235000, 235001)
	other := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: foreign.ContextID}
	if _, err := f.workspace.Scratch(t.Context(), other.ContextID, f.registered.ID); err != nil {
		t.Fatal(err)
	}
	c := f.submit(t, other, session.PromotionRequest{WorkspaceID: f.registered.ID})
	if view := f.waitContext(t, other.ContextID, c.CommandID, true); view.State != "no_change" {
		t.Fatalf("equal-tree sibling unexpectedly needed a check: %+v", view)
	}
	var expected []loopPromotionResult
	if err := f.service.scan(t.Context(), before, f.store.Durable(), func(commit ledger.Commit) error {
		for _, record := range commit.Records {
			if strings.HasPrefix(record.Type, "runtime.turn_") || strings.HasPrefix(record.Type, "runtime.paid_") {
				t.Errorf("landing completion started turn or paid work: %s", record.Type)
			}
			var id uuid.UUID
			var state string
			switch record.Type {
			case ledger.TypePromotionAccepted:
				id, state = scopedDecode(t, ledger.DecodePromotionAccepted, record.Payload).RequestID, "accepted"
			case ledger.TypePromotionFailed:
				id, state = scopedDecode(t, ledger.DecodePromotionFailed, record.Payload).RequestID, "rejected"
			}
			if id == a.CommandID || id == b.CommandID {
				expected = append(expected, loopPromotionResult{record.Seq, validationRecordHash(record), id, state})
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(expected) != 2 || posts.Load() != beforePosts || serviceCountRecords(t, f.service, ledger.TypeValidationAttemptStarted) != 2 {
		t.Fatal("landings lost their endings, launched extra checks, or called the provider")
	}
	// Replay reconstructs the dispatch pointer before any result-consuming turn.
	reopenIntegratedFixture(t, f.turnFixture)
	legacy2 := legacy
	legacy2.Schema, legacy2.TaskResults, legacy2.NoticeCursors = 2, []loopTaskResult{}, []ledger.ContinuationNoticeCursor{}
	raw2 := modelJSON(legacy2)
	ref, err := f.service.publishLoopObject(t.Context(), f.origin, f.credential.CredentialVersion, raw2)
	if err != nil {
		t.Fatal(err)
	}
	decoded2, err := f.service.readLoopInput(t.Context(), f.origin, ref)
	if err != nil || !bytes.Equal(raw2, modelJSON(decoded2)) {
		t.Fatal("stored schema-2 input changed", err)
	}
	assertSelection := func(input loopInputObject) {
		t.Helper()
		if input.Schema != 3 || !slices.Equal(input.PromotionResults, expected) || input.TaskResults == nil || input.NoticeCursors == nil || input.PromotionThroughSequence == nil || *input.PromotionThroughSequence < expected[1].SourceSequence {
			t.Fatalf("wrong immutable landing selection: %+v", input)
		}
	}
	natural := func() (ledger.RuntimeTurnResult, loopInputObject) {
		t.Helper()
		start, err := f.view.Do(t.Context(), turnMessage(f.origin.ContextID, "Read the natural landing results."))
		if err != nil {
			t.Fatal(err)
		}
		result, _ := f.finished(t, start.TurnID)
		_, input := passiveInput(t, f.turnFixture, f.origin, start.TurnID)
		return result, input
	}
	f.service.deps.afterLoopCommit = func(receipt ledger.RuntimeLoopReceipt) {
		if receipt.Submission.Operation == "loop.bind" && receipt.Submission.Origin == f.origin {
			f.revoke(t, f.grant)
		}
	}
	failed, input := natural()
	assertSelection(input)
	if failed.Reason != "authority_lost" || failed.ModelCalls != 0 || posts.Load() != beforePosts {
		t.Fatalf("pre-dispatch refusal did not hold: %+v", failed)
	}
	f.service.deps.afterLoopCommit = nil
	f.contextSetting(t, binding)
	result, input := natural()
	assertSelection(input)
	request := <-requests
	block := "\nLanding results:\n- " + a.CommandID.String() + " accepted\n- " + b.CommandID.String() + " rejected\n\nOwner input:\n"
	if result.Outcome != "finished" || !strings.Contains(request, block) || strings.Count(request, "Landing results:") != 1 || strings.Contains(request, c.CommandID.String()) {
		t.Fatal("natural request omitted, leaked, repeated or detailed its landing results")
	}
	// A dispatched schema-3 input, unlike the refused input, remains consumed
	// after Open replay and after the ended turn leaves the live turn table.
	reopenIntegratedFixture(t, f.turnFixture)
	result, next := natural()
	if result.Outcome != "finished" || next.Schema != 3 || len(next.PromotionResults) != 0 || strings.Contains(<-requests, "Landing results:") {
		t.Fatal("replay repeated a consumed landing result")
	}
	if err := f.service.StopValidations(context.Background()); err != nil {
		t.Fatal(err)
	}
}

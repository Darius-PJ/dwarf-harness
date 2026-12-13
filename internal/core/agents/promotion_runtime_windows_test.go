package agents

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type promotionTestStore struct {
	*promotionCaptureCounter
	changed chan struct{}
	before  func([]ledger.Draft)
	after   func([]ledger.Draft)
}

func (s *promotionTestStore) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *promotionTestStore) Append(ctx context.Context, drafts []ledger.Draft) (appender.Committed, error) {
	if s.before != nil {
		s.before(drafts)
	}
	ack, err := s.Store.Append(ctx, drafts)
	if err == nil {
		if s.after != nil {
			s.after(drafts)
		}
		s.notify()
	}
	return ack, err
}

func (s *promotionTestStore) SubmitAt(ctx context.Context, through uint64, command ledger.Draft, effects []ledger.Draft) (ledgerstore.Receipt, error) {
	ack, err := s.Store.SubmitAt(ctx, through, command, effects)
	if err == nil {
		s.notify()
	}
	return ack, err
}

type promotionFixture struct {
	*validationFixture
	ledger  *promotionTestStore
	barrier *promotionPipeBarrier
}

func newPromotionFixture(t *testing.T, sources []string, configure ...func(*validationFixture)) *promotionFixture {
	t.Helper()
	return startPromotionFixture(t, newValidationFixture(t, sources, false, nil), configure...)
}

func startPromotionFixture(t *testing.T, f *validationFixture, configure ...func(*validationFixture)) *promotionFixture {
	t.Helper()
	c := f.capacity.Validation
	c.QueuedJobs, c.JobsPerPair = 4, 4
	c.MaterializedBytes *= 4
	c.OutputBytes *= 4
	c.MemoryBytes *= 4
	c.Processes *= 4
	c.CPUUnits *= 4
	for _, apply := range configure {
		apply(f)
	}
	f.activate(t)
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	store := &promotionTestStore{promotionCaptureCounter: &promotionCaptureCounter{Store: f.store}, changed: make(chan struct{}, 128)}
	var err error
	f.workspace, _, err = workspace.Open(t.Context(), store, f.root, workspace.Config{Capacity: &f.capacity})
	if err != nil {
		t.Fatal(err)
	}
	// Existing pre-submit seam only signals. The waiter acquires Service.mu
	// before reading; it never blocks the producer or holds a workspace lock.
	f.service.deps.beforeSubmit = func(drafts []ledger.Draft) []ledger.Draft { store.notify(); return drafts }
	f.attach(t, true)
	if _, err := f.workspace.ReconcilePromotions(t.Context(), f.registered.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.service.StartPromotions(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	fixture := &promotionFixture{validationFixture: f, ledger: store}
	t.Cleanup(func() {
		if t.Failed() {
			fixture.dump(t)
		}
		// Freeze dispatch before counting so cleanup cannot hide a late launch.
		_ = f.service.StopValidations(context.Background())
		t.Logf("real check launches=%d", serviceCountRecords(t, f.service, ledger.TypeValidationAttemptStarted))
	})
	return fixture
}

func (f *promotionFixture) edit(t *testing.T, origin ledger.Origin, path, text string) {
	t.Helper()
	scratch, err := f.workspace.Scratch(t.Context(), origin.ContextID, f.registered.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(scratch.Dir, path), []byte(text))
}

func (f *promotionFixture) submit(t *testing.T, origin ledger.Origin, args session.PromotionRequest) session.Command {
	t.Helper()
	command := validationCommand(origin.ContextID, "promotion.request", args)
	result, err := f.view.Do(t.Context(), command)
	if err != nil || result.Outcome != "admitted" || result.EffectSequence == 0 || result.ReceiptSequence != result.EffectSequence+2 {
		t.Fatalf("native admission: %+v %v", result, err)
	}
	return command
}

func (f *promotionFixture) wait(t *testing.T, id uuid.UUID, terminal bool) session.PromotionView {
	t.Helper()
	return f.waitContext(t, f.origin.ContextID, id, terminal)
}

func (f *promotionFixture) waitContext(t *testing.T, contextID, id uuid.UUID, terminal bool) session.PromotionView {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), promotionStateTimeout)
	defer cancel()
	for {
		page, err := f.view.Since(ctx, f.store.Durable(), 128)
		if err != nil {
			t.Fatal(err)
		}
		result, err := f.view.Do(ctx, validationCommand(contextID, "promotion.status", session.PromotionStatus{RequestID: id}))
		if err != nil {
			t.Fatal(err)
		}
		view := result.Data.([]session.PromotionView)[0]
		if terminal && view.Phase == "terminal" || !terminal && view.Phase == "validating" {
			return view
		}
		select {
		case <-page.Wake:
		case <-f.ledger.changed:
		case <-ctx.Done():
			t.Fatalf("promotion state barrier %s: %v; last=%+v", id, ctx.Err(), view)
		}
	}
}

func (f *promotionFixture) dump(t *testing.T) {
	t.Helper()
	if f.barrier != nil {
		t.Logf("promotion pipe barriers: %s", f.barrier.snapshot())
	}
	if !f.service.mu.TryLock() {
		t.Log("promotion train dump: agents mutex is busy")
		return
	}
	var lines []string
	for id, p := range f.service.p.promotions {
		lines = append(lines, fmt.Sprintf("request=%s seq=%d state=%s reason=%s ended=%d generation=%s run=%s", id, p.sequence, p.state, p.reason, p.endedSequence, p.generation.GenerationID, p.validationID))
		if step := f.service.promotion.workspaces[p.admission.WorkspaceID]; step != nil {
			lines = append(lines, fmt.Sprintf("coordinator=%+v", *step))
		}
		if run := f.service.p.validation.requests[p.validationID]; run != nil {
			ids := submissionIDs{p.origin.AgentID, p.origin.SessionID, p.origin.ContextID}
			lines = append(lines, fmt.Sprintf("validation=%+v attempts=%d", f.service.validationViewLocked(ids, run), len(run.attempts)))
			for index, attempt := range run.attempts {
				if attempt.finished == nil {
					lines = append(lines, fmt.Sprintf("attempt=%d unfinished", index))
				} else {
					lines = append(lines, fmt.Sprintf("attempt=%d finished=%+v", index, *attempt.finished))
				}
			}
		}
	}
	f.service.mu.Unlock()
	for _, line := range lines {
		t.Logf("promotion train: %s", line)
	}
}

func (f *promotionFixture) canonical(t *testing.T, path string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "--git-dir", f.registered.CommonDir, "show", "refs/heads/main:"+path)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("canonical %s: %v %s", path, err, raw)
	}
	return string(raw)
}

type promotionCheckCall struct {
	source string
	reply  chan string
	err    error
}

func promotionNextCheck(t *testing.T, f *promotionFixture, barrier *promotionPipeBarrier, requestID uuid.UUID) promotionCheckCall {
	t.Helper()
	f.barrier = barrier
	barrier.start(t)
	ctx, cancel := context.WithTimeout(t.Context(), promotionBarrierTimeout)
	defer cancel()
	for {
		page, err := f.view.Since(ctx, f.store.Durable(), 128)
		if err != nil {
			t.Fatal(err)
		}
		f.service.mu.Lock()
		request := f.service.p.promotions[requestID]
		step := f.service.promotion.workspaces[f.registered.ID]
		var reason string
		if step != nil && step.requestID == requestID && !step.running {
			reason = step.reason
		}
		var ended *validationRequestState
		if run := f.service.p.validation.requests[request.validationID]; run != nil && run.ending != nil {
			ended = run.clone()
		}
		f.service.mu.Unlock()
		if reason != "" {
			t.Fatalf("promotion did not reach its check barrier: hold=%q", reason)
		}
		if ended != nil {
			t.Fatalf("promotion ended before its check barrier: state=%s reason=%s", ended.state, ended.reason)
		}
		select {
		case call := <-barrier.calls:
			if call.err != nil {
				t.Fatalf("promotion named-pipe check barrier: %v", call.err)
			}
			return call
		case <-page.Wake:
		case <-f.ledger.changed:
		case <-ctx.Done():
			t.Fatalf("promotion check barrier %s: %v", requestID, ctx.Err())
		}
	}
}

func TestPromotionSequential(t *testing.T) {
	t.Parallel()
	source, calls := promotionCheckBarrier(t)
	providerEntered := make(chan struct{})
	var once sync.Once
	fixture := newValidationFixture(t, []string{source, validationPassing}, false, func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		once.Do(func() { close(providerEntered) })
		<-r.Context().Done()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, turnAnthropic(model, nil, "cancelled"))
	})
	f := startPromotionFixture(t, fixture)
	foreign := createPrivate(t, f.service, bindingOf(f.origin), 21000)
	other := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: foreign.ContextID}
	const captured = "package check\n// A\n"
	f.edit(t, f.origin, "subject.go", captured)
	f.edit(t, other, "other.go", "package check\n// B\n")
	baseline := strings.TrimSpace(promotionMainRef(t, f.registered.CommonDir))
	a := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	held := promotionNextCheck(t, f, calls, a.CommandID)
	b := f.submit(t, other, session.PromotionRequest{WorkspaceID: f.registered.ID})
	if serviceCountRecords(t, f.service, ledger.TypeGenerationDerived) != 1 || serviceCountRecords(t, f.service, ledger.TypeValidationRequested) != 1 || serviceCountRecords(t, f.service, ledger.TypePromotionAccepted) != 0 {
		t.Fatal("successor prepared or validated before leader ended")
	}
	_, turn := f.send(t)
	promotionWaitSignal(t, providerEntered, "submitting turn provider", promotionBarrierTimeout)
	if _, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "turn.cancel", session.TurnCancel{TurnID: turn.TurnID})); err != nil {
		t.Fatal(err)
	}
	f.finished(t, turn.TurnID)
	f.view.Close()
	var err error
	f.view, err = f.service.OpenSession(t.Context(), bindingOf(f.origin))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.view.Close)
	if view := f.wait(t, a.CommandID, false); view.State != "pending" || view.Phase != "validating" {
		t.Fatalf("view or turn cancellation cancelled a promotion: %+v", view)
	}
	f.edit(t, f.origin, "subject.go", "package check\n// later scratch edit\n")
	held.reply <- ""
	if view := f.wait(t, a.CommandID, true); view.State != "accepted" {
		t.Fatalf("leader ending: %+v", view)
	}
	next := promotionNextCheck(t, f, calls, b.CommandID)
	if !strings.Contains(next.source, "// A") {
		t.Fatalf("successor validated the wrong predecessor: %q", next.source)
	}
	next.reply <- ""
	if view := f.waitContext(t, other.ContextID, b.CommandID, true); view.State != "accepted" {
		t.Fatalf("successor: %+v", view)
	}
	if got := f.canonical(t, "other.go"); !strings.Contains(got, "// B") {
		t.Fatalf("successor missing from canonical: %q", got)
	}
	if got := f.canonical(t, "subject.go"); got != captured {
		t.Fatalf("post-admission scratch edit leaked into validation or landing: %q", got)
	}
	if count := serviceCountRecords(t, f.service, ledger.TypeValidationAttemptFinished); count != 4 {
		t.Fatalf("required checks were not run exactly once per generation: %d", count)
	}
	var accepted []ledger.PromotionAccepted
	if err := f.service.scan(t.Context(), 0, f.store.Durable(), func(commit ledger.Commit) error {
		for _, record := range commit.Records {
			if record.Type == ledger.TypePromotionAccepted {
				value, err := ledger.DecodePromotionAccepted(record.Payload)
				if err != nil {
					return err
				}
				accepted = append(accepted, value)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(accepted) != 2 || accepted[0].RequestID != a.CommandID || accepted[1].RequestID != b.CommandID || accepted[0].PredecessorCommit != baseline || accepted[1].PredecessorCommit != accepted[0].AcceptedCommit {
		t.Fatalf("acceptances lost admission-order ancestry: %+v", accepted)
	}
	if paths := accepted[1].ChangedPaths; len(paths) != 1 || paths[0] != "other.go" {
		t.Fatalf("successor changed paths are not predecessor-to-target: %v", paths)
	}
}

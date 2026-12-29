package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func promotionArtifact(t *testing.T, f *promotionFixture, validationID uuid.UUID, marker string) ledger.ArtifactRef {
	t.Helper()
	var artifact ledger.ArtifactRef
	if err := f.service.scan(t.Context(), 0, f.store.Durable(), func(commit ledger.Commit) error {
		for _, record := range commit.Records {
			if record.Type != ledger.TypeValidationAttemptFinished {
				continue
			}
			finished, err := ledger.DecodeValidationAttemptFinished(record.Payload)
			if err != nil {
				return err
			}
			if finished.ValidationID != validationID {
				continue
			}
			for _, digest := range record.BodyRefs {
				body, err := f.store.ReadBody(t.Context(), digest)
				if err != nil {
					return err
				}
				if strings.Contains(string(body), marker) {
					artifact = ledger.ArtifactRef{SourceSequence: int64(record.Seq), SHA256: digest, Bytes: int64(len(body))}
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if artifact.SourceSequence == 0 {
		t.Fatal("finished check lacks its retained diagnostic artifact")
	}
	return artifact
}

func promotionEvents(t *testing.T, view session.Session, after, through uint64) []byte {
	t.Helper()
	var raw bytes.Buffer
	for after < through {
		page, err := view.Since(t.Context(), after, 128)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(page.Events)
		if err != nil {
			t.Fatal(err)
		}
		raw.Write(data)
		if page.ThroughSequence <= after {
			t.Fatal("event page made no progress through committed evidence")
		}
		after = page.ThroughSequence
	}
	return raw.Bytes()
}

func TestPromotionDisclosure(t *testing.T) {
	t.Parallel()
	const marker = "private_promotion_marker"
	source, calls := promotionCheckBarrier(t)
	f := newPromotionFixture(t, []string{source}, func(f *validationFixture) {
		f.checks.Required[0] = marker
		f.checks.Checks[0].CheckID = marker
	})
	b := createPrivate(t, f.service, bindingOf(f.origin), 24000)
	bOrigin := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: b.ContextID}
	observer := createPrivate(t, f.service, bindingOf(f.origin), 25000)
	observerView, err := f.service.OpenSession(t.Context(), observer)
	if err != nil {
		t.Fatal(err)
	}
	defer observerView.Close()
	bView, err := f.service.OpenSession(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	defer bView.Close()
	f.edit(t, f.origin, "subject.go", "package check\n// A accepted\n")
	f.edit(t, bOrigin, "private.go", "package check\n// private path\n")
	start := f.store.Durable()
	a := f.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	first := promotionNextCheck(t, f, calls, a.CommandID)
	request := f.submit(t, bOrigin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	first.reply <- ""
	accepted := f.wait(t, a.CommandID, true)
	if accepted.State != "accepted" || len(accepted.Checks) != 1 || accepted.Checks[0].Execution == nil ||
		accepted.Checks[0].Execution.Sandbox != "ran" || accepted.Checks[0].Execution.HostBuild != "ran" {
		t.Fatalf("accepted Go landing lost execution evidence: %+v", accepted)
	}
	failed := promotionNextCheck(t, f, calls, request.CommandID)
	failed.reply <- marker
	view := f.waitContext(t, b.ContextID, request.CommandID, true)
	if view.State != "rejected" || view.Visibility != "released" || len(view.Checks) != 1 || view.Checks[0].CheckID != marker || view.Checks[0].Outcome != "failed" {
		t.Fatalf("owned rejection lost released failure: %+v", view)
	}
	validationID := promotionValidationID(t, f, request.CommandID)
	artifact := promotionArtifact(t, f, validationID, marker)
	// The original finishes can still be sealed. The released landing
	// must speak for them, including the successful predecessor.
	history, err := inspection.NewTimeline(f.store, launcher.InspectTimeline{View: "plain"}, false, f.service.InspectionVeto)
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	var sawPass, sawFailure bool
	for {
		page, err := history.Next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Rows {
			if row.Execution == nil || row.Execution.Sandbox != "ran" {
				continue
			}
			sawPass = sawPass || row.Kind == ledger.TypePromotionAccepted && row.RequestID == a.CommandID && row.Status == "passed"
			sawFailure = sawFailure || row.Kind == ledger.TypePromotionFailed && row.RequestID == request.CommandID && row.Execution.DiagnosticSequence == artifact.SourceSequence
		}
		if !page.Next {
			break
		}
	}
	if !sawPass || !sawFailure {
		t.Fatalf("released landing history: pass=%v failure=%v", sawPass, sawFailure)
	}
	readOwn := func() {
		t.Helper()
		result, err := bView.Do(t.Context(), validationCommand(b.ContextID, "promotion.status", session.PromotionStatus{RequestID: request.CommandID}))
		if err != nil || !strings.Contains(string(validationJSON(t, result)), marker) {
			t.Fatalf("owner status lost released check: %+v %v", result, err)
		}
		views := result.Data.([]session.PromotionView)
		if x := views[0].Checks[0].Execution; x == nil || x.Sandbox != "ran" || x.DiagnosticSequence != artifact.SourceSequence {
			t.Fatalf("released check doesn't select its retained failure: %+v", x)
		}
		failedNode := false
		for _, node := range views[0].Checks[0].Nodes {
			failedNode = failedNode || node.Package == "example.test/check" && node.Name == "TestRequired" && node.Outcome == "failed"
		}
		if !failedNode {
			t.Fatalf("owner status lost the failed required node: %+v", views[0].Checks[0])
		}
		body, err := f.service.ReadArtifact(t.Context(), b, ArtifactLookup{Artifact: artifact, MaxBytes: artifact.Bytes})
		if err != nil || !bytes.Contains(body, []byte(marker)) {
			t.Fatalf("owner artifact lost released output: %q %v", body, err)
		}
		if !bytes.Contains(promotionEvents(t, bView, start, f.store.Durable()), []byte(marker)) {
			t.Fatal("owner events lost released check detail")
		}
	}
	readOwn()
	result, err := observerView.Do(t.Context(), validationCommand(observer.ContextID, "promotion.status", session.PromotionStatus{RequestID: request.CommandID}))
	if !errors.Is(err, ErrDenied) || result.Data != nil {
		t.Fatalf("foreign promotion status: %+v %v", result, err)
	}
	if body, err := f.service.ReadArtifact(t.Context(), observer, ArtifactLookup{Artifact: artifact, MaxBytes: artifact.Bytes}); !errors.Is(err, ErrDenied) || len(body) != 0 {
		t.Fatalf("foreign artifact escaped: %q %v", body, err)
	}
	f.service.mu.Lock()
	run := f.service.p.validation.requests[validationID].clone()
	generation := f.service.p.promotions[request.CommandID].generation
	f.service.mu.Unlock()
	foreignEvents := promotionEvents(t, observerView, start, f.store.Durable())
	for _, secret := range []string{marker, artifact.SHA256.String(), "private.go", generation.PredecessorCommit, run.request.Subject.Tree} {
		if bytes.Contains(foreignEvents, []byte(secret)) {
			t.Fatalf("foreign events exposed %q", secret)
		}
	}

	// No product API unbinds an origin. PM answer Q2 requires these same
	// entrances with a non-current origin instead of fabricating a ledger.
	foreignAgent := registerPrivate(t, f.service, 26000)
	bad := &loopSession{service: f.service, ids: submissionIDs{agent: b.AgentID, session: f.origin.SessionID, context: foreignAgent.ContextID}}
	stale := &loopSession{service: f.service, ids: submissionIDs{agent: b.AgentID, session: uuid.NewV7(), context: b.ContextID}}
	for _, v := range []*loopSession{bad, stale} {
		result, err := v.Do(t.Context(), validationCommand(v.ids.context, "promotion.status", session.PromotionStatus{RequestID: request.CommandID}))
		if !errors.Is(err, ErrNotBound) || result.Data != nil {
			t.Fatalf("non-current status binding: %+v %v", result, err)
		}
		page, err := v.Since(t.Context(), start, 128)
		if !errors.Is(err, ErrNotBound) || len(page.Events) != 0 {
			t.Fatalf("non-current event binding: %+v %v", page, err)
		}
	}
	if body, err := f.service.ReadArtifact(t.Context(), Binding{AgentID: b.AgentID, ContextID: foreignAgent.ContextID}, ArtifactLookup{Artifact: artifact, MaxBytes: artifact.Bytes}); !errors.Is(err, ErrNotBound) || len(body) != 0 {
		t.Fatalf("non-current artifact binding: %q %v", body, err)
	}

	lastBinding := createPrivate(t, f.service, bindingOf(f.origin), 28000)
	lastOrigin := ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: lastBinding.ContextID}
	f.edit(t, lastOrigin, "later.go", "package check\n// later acceptance\n")
	last := f.submit(t, lastOrigin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	pass := promotionNextCheck(t, f, calls, last.CommandID)
	pass.reply <- ""
	if view := f.waitContext(t, lastOrigin.ContextID, last.CommandID, true); view.State != "accepted" {
		t.Fatalf("later acceptance: %+v", view)
	}
	readOwn()
}

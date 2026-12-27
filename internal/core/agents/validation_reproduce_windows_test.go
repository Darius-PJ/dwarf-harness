package agents

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func validationCanonicalFailure(t *testing.T, f *validationFixture) session.ValidationView {
	t.Helper()
	result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "canonical"}}))
	if err != nil {
		t.Fatal(err)
	}
	view := validationWait(t, f, result.Data.(session.ValidationView).ValidationID)
	if view.Incident == nil || view.Incident.Version != 1 || view.Incident.FailureGrade != "F1" {
		t.Fatalf("canonical failure did not expose its incident: %+v", view)
	}
	return view
}

func validationReproductionArgs(view session.ValidationView, mode string) session.ValidationReproduce {
	return session.ValidationReproduce{IncidentID: view.Incident.IncidentID, ExpectedIncidentVersion: view.Incident.Version, Mode: mode}
}

func validationReproductionRefused(t *testing.T, f *validationFixture, args session.ValidationReproduce, reason string) {
	t.Helper()
	through := f.store.Durable()
	launched := serviceCountRecords(t, f.service, ledger.TypeValidationAttemptStarted)
	_, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.reproduce", args))
	var refusal *ValidationRefusal
	if !errors.As(err, &refusal) || refusal.Operation != "validation.reproduce" || refusal.Reason != reason {
		t.Fatalf("reproduce refusal: %v, want %s", err, reason)
	}
	if reason == "revision_mismatch" && !errors.Is(err, ErrRevision) {
		t.Fatalf("stale incident did not preserve ErrRevision: %v", err)
	}
	if f.store.Durable() != through || serviceCountRecords(t, f.service, ledger.TypeValidationAttemptStarted) != launched {
		t.Fatal("refused reproduction appended or launched an attempt")
	}
}

func TestValidationReproduction(t *testing.T) {
	t.Parallel()
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed_%t", mixed), func(t *testing.T) {
			t.Parallel()
			source := validationFailing
			if mixed {
				marker := filepath.Join(testRoot(t), "observed")
				source = fmt.Sprintf("package check\nimport(\"os\";\"testing\")\nfunc TestRequired(t *testing.T){f,e:=os.OpenFile(%q,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if e==nil{f.Close();t.Error(\"first observation\")}else if !os.IsExist(e){t.Fatal(e)}}\n", marker)
			}
			f := newValidationFixture(t, []string{source}, false, nil)
			cap := int64(2)
			f.capacity.Validation.IncidentExecutions = &cap
			f.activate(t)
			f.attach(t, true)
			initial := validationCanonicalFailure(t, f)
			if !mixed {
				validationReproductionRefused(t, f, validationReproductionArgs(initial, "adjacent"), "acceptance_unavailable")
			}
			command := validationCommand(f.origin.ContextID, "validation.reproduce", validationReproductionArgs(initial, "same_subject"))
			result, err := f.view.Do(t.Context(), command)
			if err != nil {
				t.Fatal(err)
			}
			id := result.Data.(session.ValidationView).ValidationID
			view := validationWait(t, f, id)
			f.service.mu.Lock()
			request := f.service.p.validation.requests[id].clone()
			evidence := f.service.p.validation.evidence[request.evidence[len(request.evidence)-1]]
			f.service.mu.Unlock()
			if len(request.attempts) != 1 || len(evidence.AttemptIDs) != 2 || evidence.RequiredCount != 2 {
				t.Fatalf("reproduction did not run exactly the remaining observations: attempts=%d evidence=%+v", len(request.attempts), evidence)
			}
			for i, attempt := range request.attempts {
				if attempt.queued.IncidentID != initial.Incident.IncidentID || attempt.queued.IncidentExecutionIndex != int64(i+2) || attempt.finished == nil || !attempt.finished.Started {
					t.Fatalf("fresh execution or incident charge missing: %+v", attempt)
				}
			}
			if mixed {
				if evidence.Summary != "flaky" || evidence.FailureGrade != "F1" || evidence.FailureCount != 1 || evidence.PassCount != 1 {
					t.Fatalf("mixed observations were not flaky: %+v", evidence)
				}
			} else if evidence.Summary != "failed" || evidence.FailureGrade != "F2" || evidence.FailureCount != 2 || evidence.PassCount != 0 || view.Incident == nil || view.Incident.FailureGrade != "F2" {
				t.Fatalf("all-failing reproduction did not reach F2: evidence=%+v view=%+v", evidence, view)
			}
			through := f.store.Durable()
			retry, err := f.view.Do(t.Context(), command)
			if err != nil || retry.Data.(session.ValidationView).ValidationID != id || f.store.Durable() != through {
				t.Fatalf("reproduction retry changed its recorded result: %+v %v", retry, err)
			}
		})
	}
}

func validationReopen(t *testing.T, f *validationFixture, cap *int64) {
	t.Helper()
	f.view.Close()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.service, _, err = OpenPaid(t.Context(), f.store, f.root, DefaultLimits(), PaidOptions{Limits: DefaultPaidLimits()})
	if err != nil {
		t.Fatal(err)
	}
	f.capacity.Validation.IncidentExecutions = cap
	f.attach(t, true)
}

func TestValidationIncidentBudget(t *testing.T) {
	t.Parallel()
	marker := filepath.Join(testRoot(t), "observed")
	source := fmt.Sprintf("package check\nimport(\"os\";\"testing\")\nfunc TestRequired(t *testing.T){f,e:=os.OpenFile(%q,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600);if e==nil{f.Close();t.Error(\"initial failure\")}else if os.IsExist(e){select{}}else{t.Fatal(e)}}\n", marker)
	f := newValidationFixture(t, []string{source}, false, nil)
	// Queue two attempts of one check so cancellation must deduplicate its ID.
	f.activate(t, "../../../contract/law/testdata/validation-policy/v1/policy.json")
	f.attach(t, true)
	beforePaid := serviceCountRecords(t, f.service, ledger.TypeRuntimePaidResult)
	initial := validationCanonicalFailure(t, f)
	if initial.Gate != "failed" {
		t.Fatalf("canonical failure: %+v", initial)
	}
	f.service.mu.Lock()
	requests := len(f.service.p.validation.requests)
	evidence := make([]ledger.ValidationEvidence, 0, len(f.service.p.validation.evidence))
	incidents := make([]validationIncident, 0, len(f.service.p.validation.incidents))
	for _, e := range f.service.p.validation.evidence {
		evidence = append(evidence, e)
	}
	for _, incident := range f.service.p.validation.incidents {
		incidents = append(incidents, incident)
	}
	f.service.mu.Unlock()
	if len(incidents) != 1 || requests != 1 || len(evidence) != 1 {
		t.Fatalf("failure scheduled work: incidents=%d requests=%d evidence=%d", len(incidents), requests, len(evidence))
	}
	for _, e := range evidence {
		if e.FailureGrade != "F1" || e.RequiredCount != 3 || e.FailureCount != 1 || !e.Canonical {
			t.Fatalf("F1 evidence: %+v", e)
		}
	}
	for _, incident := range incidents {
		if incident.version != 1 || incident.charged != 1 {
			t.Fatalf("F1 charged speculative executions: %+v", incident)
		}
	}
	if serviceCountRecords(t, f.service, ledger.TypeRuntimePaidResult) != beforePaid {
		t.Fatal("failure called a provider")
	}
	args := validationReproductionArgs(initial, "same_subject")
	validationReproductionRefused(t, f, args, "incident_executions_unset")
	cap := int64(2)
	validationReopen(t, f, &cap)
	validationReproductionRefused(t, f, args, "budget_exhausted")
	cap = 3
	validationReopen(t, f, &cap)
	stale := args
	stale.ExpectedIncidentVersion++
	validationReproductionRefused(t, f, stale, "revision_mismatch")
	result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.reproduce", args))
	if err != nil {
		t.Fatal(err)
	}
	id := result.Data.(session.ValidationView).ValidationID
	if _, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.cancel", session.ValidationCancel{ValidationID: id})); err != nil {
		t.Fatal(err)
	}
	f.service.mu.Lock()
	live := f.service.validation.live[id]
	f.service.mu.Unlock()
	if live != nil {
		select {
		case <-live.done:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	f.service.mu.Lock()
	failure := f.service.validation.failure
	f.service.mu.Unlock()
	if failure != nil {
		t.Fatalf("reproduction cancellation failed: %v", failure)
	}
	validationWait(t, f, id)
	validationReopen(t, f, &cap)
	args.ExpectedIncidentVersion++
	validationReproductionRefused(t, f, args, "budget_exhausted")
	f.service.mu.Lock()
	incident := f.service.p.validation.incidents[initial.Incident.IncidentID]
	f.service.mu.Unlock()
	if incident.charged != 3 || incident.version != 2 {
		t.Fatalf("cancelled reservation was refunded or changed on reopen: %+v", incident)
	}

	// The earlier request warmed the definition; the promised ID has no native effect.
	promise := launcherMessage(t, f.turnFixture)
	if _, bound, err := f.service.bindLauncher(t.Context(), launcherPrincipal(), promise, false); err != nil || bound.State != "bound" {
		t.Fatalf("promise unapplied launcher command: %+v, %v", bound, err)
	}
	before := f.store.Durable()
	command := validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "canonical"}})
	command.CommandID = promise.CommandID
	if _, err := f.view.Do(t.Context(), command); !errors.Is(err, ErrCommandMismatch) || f.store.Durable() != before {
		t.Fatalf("validation consumed a promised launcher ID: %v, ledger %d -> %d", err, before, f.store.Durable())
	}
}

func TestValidationAdjacentEvidence(t *testing.T) {
	t.Parallel()
	source := "package check\nimport(\"os\";\"testing\")\nfunc TestRequired(t *testing.T){raw,err:=os.ReadFile(\"subject.go\");if err!=nil{t.Fatal(err)};if string(raw)!=\"package check\\n\"{t.Fatal(\"candidate failed the required check\")}}\n"
	// G1 is a genuine passing contract on both predecessor and candidate.
	// Only after its validated acceptance does G2 reject that accepted source.
	promotion := newPromotionFixture(t, []string{validationPassing})
	f := promotion.validationFixture
	promotion.edit(t, f.origin, "subject.go", "package check\n// candidate\n")
	command := promotion.submit(t, f.origin, session.PromotionRequest{WorkspaceID: f.registered.ID})
	if view := promotion.wait(t, command.CommandID, true); view.State != "accepted" {
		t.Fatalf("G1 did not accept: %+v", view)
	}
	var accepted ledger.ValidationAdjacent
	if err := f.service.scan(t.Context(), 0, f.store.Durable(), func(commit ledger.Commit) error {
		for _, record := range commit.Records {
			if record.Type == ledger.TypePromotionAccepted {
				value, err := ledger.DecodePromotionAccepted(record.Payload)
				if err != nil {
					return err
				}
				accepted = ledger.ValidationAdjacent{PromotionRequestID: value.RequestID, AcceptanceSequence: int64(record.Seq), AcceptanceHash: validationRecordHash(record), BeforeCommit: value.PredecessorCommit, BeforeTree: value.PredecessorTree, AfterCommit: value.AcceptedCommit, AfterTree: value.AcceptedTree}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.view.Close()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	hash, _, err := f.store.PublishBody(t.Context(), strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	f.checks.Revision++
	f.checks.Checks[0].DefiningFiles[0].SHA256 = hash
	f.checks.Checks[0].DefiningFiles[0].Bytes = int64(len(source))
	cap := int64(3)
	f.capacity.Validation.IncidentExecutions = &cap
	f.activate(t)
	f.service, _, err = OpenPaid(t.Context(), f.store, f.root, DefaultLimits(), PaidOptions{Limits: DefaultPaidLimits()})
	if err != nil {
		t.Fatal(err)
	}
	f.attach(t, true)
	initial := validationCanonicalFailure(t, f)
	args := validationReproductionArgs(initial, "adjacent")
	validationReproductionRefused(t, f, args, "budget_exhausted")
	cap++
	validationReopen(t, f, &cap)
	result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.reproduce", args))
	if err != nil {
		t.Fatal(err)
	}
	id := result.Data.(session.ValidationView).ValidationID
	view := validationWait(t, f, id)
	f.service.mu.Lock()
	request := f.service.p.validation.requests[id].clone()
	initialEvidence := f.service.p.validation.evidence[f.service.p.validation.requests[initial.ValidationID].evidence[0]]
	var before, after ledger.ValidationEvidence
	for _, id := range request.evidence {
		evidence := f.service.p.validation.evidence[id]
		if evidence.Subject.Commit == accepted.BeforeCommit {
			before = evidence
		} else if evidence.Subject.Commit == accepted.AfterCommit {
			after = evidence
		}
	}
	f.service.mu.Unlock()
	if len(request.request.ReproductionPlan) != 2 || before.RequiredCount < 1 || before.PassCount != before.RequiredCount || before.FailureCount != 0 || before.Summary != "passed" || after.FailureCount != after.RequiredCount || after.PassCount != 0 || after.FailureGrade != "F2" {
		t.Fatalf("adjacent observations: plan=%+v before=%+v after=%+v", request.request.ReproductionPlan, before, after)
	}
	plan := request.request.ReproductionPlan
	if plan[0].Subject.Commit != accepted.BeforeCommit || plan[1].Subject.Commit != accepted.AfterCommit || plan[0].Executions != before.RequiredCount || plan[1].Executions != after.RequiredCount-initialEvidence.FailureCount {
		t.Fatalf("adjacent did not run the exact remaining plan: %+v", plan)
	}
	for _, attempt := range request.attempts {
		outcome := "passed"
		if attempt.queued.Subject.Commit == accepted.AfterCommit {
			outcome = "failed"
		}
		if attempt.finished == nil || !attempt.finished.Started || attempt.finished.Outcome != outcome {
			t.Fatalf("adjacent execution: %+v", attempt)
		}
	}
	packet := after.Adjacent
	if packet == nil || !packet.Complete || packet.PromotionRequestID != accepted.PromotionRequestID || packet.AcceptanceSequence != accepted.AcceptanceSequence || packet.AcceptanceHash != accepted.AcceptanceHash || packet.BeforeCommit != accepted.BeforeCommit || packet.BeforeTree != accepted.BeforeTree || packet.AfterCommit != accepted.AfterCommit || packet.AfterTree != accepted.AfterTree || len(packet.BeforeEvidenceIDs) != 1 || packet.BeforeEvidenceIDs[0] != before.EvidenceID || len(packet.AfterEvidenceIDs) != 1 || packet.AfterEvidenceIDs[0] != after.EvidenceID {
		t.Fatalf("adjacent packet does not name the validated G1 acceptance and G2 observations: %+v", packet)
	}
	if view.Incident == nil || view.Incident.IncidentID != initial.Incident.IncidentID || view.Incident.FailureGrade != "F2" {
		t.Fatalf("adjacent incident: %+v", view.Incident)
	}
}

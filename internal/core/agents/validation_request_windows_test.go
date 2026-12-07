package agents

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

const validationPassing = "package check\nimport \"testing\"\nfunc TestRequired(t *testing.T){}\n"
const validationFailing = "package check\nimport \"testing\"\nfunc TestRequired(t *testing.T){t.Error(\"required assertion\")}\n"

func TestValidationRequest(t *testing.T) {
	t.Parallel()
	f := newValidationFixture(t, []string{validationFailing, validationPassing}, false, nil)
	f.activate(t)
	own := f.observe(t, f.origin)
	foreign := createPrivate(t, f.service, bindingOf(f.origin), 17000)
	other := f.observe(t, ledger.Origin{AgentID: f.origin.AgentID, SessionID: f.origin.SessionID, ContextID: foreign.ContextID})
	f.attach(t, true)
	before := f.store.Durable()
	_, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: other.ID}}))
	if !errors.Is(err, ErrDenied) || f.store.Durable() != before {
		t.Fatalf("foreign source: %v; appended=%t", err, f.store.Durable() != before)
	}
	start := before
	command := validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: own.ID}})
	h := validationTerminal(t, f)
	h.send(t, "/send "+string(validationJSON(t, command)))
	queued := h.wait(t, 0, "validation", "state=queued")
	id := validationTerminalID(t, h.line(queued))
	view := validationWait(t, f, id)
	if view.State != "finished" || view.Gate != "failed" || len(view.Checks) != 2 || view.Checks[0].Outcome != "failed" || view.Checks[1].Outcome != "passed" {
		t.Fatalf("required batch: %+v", view)
	}
	ended := h.wait(t, queued+1, "id="+id.String(), "state=finished", "required_gate=failed")
	h.wait(t, ended, "name=first", "outcome=failed", "reason=")
	h.wait(t, ended, "package=example.test/check", "name=TestRequired", "outcome=failed")
	for _, operation := range []string{"validation.status", "validation.cancel"} {
		var arguments any = session.ValidationStatus{ValidationID: id}
		if operation == "validation.cancel" {
			arguments = session.ValidationCancel{ValidationID: id}
		}
		h.send(t, "/send "+string(validationJSON(t, validationCommand(f.origin.ContextID, operation, arguments))))
		ended = h.wait(t, ended+1, "id="+id.String(), "state=finished", "required_gate=failed")
	}
	h.send(t, "/quit")
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	f.service.mu.Lock()
	incidents := len(f.service.p.validation.incidents)
	f.service.mu.Unlock()
	if incidents != 0 {
		t.Fatal("private failure opened a canonical incident")
	}
	before = f.store.Durable()
	retry, err := f.view.Do(t.Context(), command)
	if err != nil || retry.Data.(session.ValidationView).ValidationID != id || f.store.Durable() != before {
		t.Fatalf("same-ID appended or changed identity: %+v %v", retry, err)
	}
	page, err := f.view.Since(t.Context(), start, 128)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range page.Events {
		if reported, ok := event.Data.(session.ValidationView); ok && reported.ValidationID == id {
			found = reported.Gate == "failed" && len(reported.Checks) == 2
		}
	}
	if !found {
		t.Fatal("durable ending missing from owner events")
	}
}

func TestValidationUnavailable(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"capacity_absent", "definition_absent"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newValidationFixture(t, []string{validationPassing}, false, nil)
			f.activate(t)
			own := f.observe(t, f.origin)
			if kind == "definition_absent" {
				digest := f.checks.Checks[0].DefiningFiles[0].SHA256.String()
				if err := os.Remove(filepath.Join(f.root, "bodies", digest[:2], digest)); err != nil {
					t.Fatal(err)
				}
			}
			f.attach(t, kind != "capacity_absent")
			before := f.store.Durable()
			result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: own.ID}}))
			var refusal *ValidationRefusal
			if !errors.As(err, &refusal) || refusal.Class != "unavailable" || f.store.Durable() != before {
				t.Fatalf("unavailable wrote a job: %+v %v", result, err)
			}
			if view, ok := result.Data.(session.ValidationView); ok && view.ValidationID != (uuid.UUID{}) {
				t.Fatal("unavailable allocated an identity")
			}
			h := validationTerminal(t, f)
			h.send(t, "/send "+string(validationJSON(t, validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "observation", ObservationID: own.ID}}))))
			line := h.wait(t, 0, "unavailable", refusal.Reason)
			if kind == "capacity_absent" {
				h.send(t, "/send "+string(validationJSON(t, validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "unknown"}}))))
				h.wait(t, line+1, "arguments.subject.kind")
			}
			h.send(t, "/quit")
			if err := <-h.done; err != nil {
				t.Fatal(err)
			}
			if f.store.Durable() != before {
				t.Fatal("terminal refusal recorded a job")
			}
		})
	}
}

func TestValidationF1(t *testing.T) {
	t.Parallel()
	f := newValidationFixture(t, []string{validationFailing}, false, nil)
	f.activate(t)
	f.attach(t, true)
	beforePaid := serviceCountRecords(t, f.service, ledger.TypeRuntimePaidResult)
	result, err := f.view.Do(t.Context(), validationCommand(f.origin.ContextID, "validation.request", session.ValidationRequest{WorkspaceID: f.registered.ID, Subject: session.ValidationSubject{Kind: "canonical"}}))
	if err != nil {
		t.Fatal(err)
	}
	view := validationWait(t, f, result.Data.(session.ValidationView).ValidationID)
	if view.Gate != "failed" {
		t.Fatalf("canonical failure: %+v", view)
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
}

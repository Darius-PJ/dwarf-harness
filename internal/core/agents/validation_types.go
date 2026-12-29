package agents

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

// ValidationRefusal contains only owner-facing identifiers and reason tokens.
// Underlying filesystem and child errors never become terminal diagnostics.
type ValidationRefusal struct{ Operation, Class, Reason, Name string }

func (e *ValidationRefusal) Error() string {
	text := fmt.Sprintf("refused: %s %s: %s", e.Operation, e.Class, e.Reason)
	if e.Name != "" {
		text += " (" + e.Name + ")"
	}
	return text
}
func (e *ValidationRefusal) Unwrap() error {
	switch e.Class {
	case "denied":
		return ErrDenied
	case "busy":
		return &BusyError{Reason: e.Reason}
	case "invalid":
		return ErrInvalid
	default:
		return ErrUnavailable
	}
}

// ValidationOptions binds host-owned services, never a caller-supplied verdict.
// A nil Capacity disables new execution but not recovery of durable requests.
type ValidationOptions struct {
	Workspace *workspace.Service
	Capacity  *workspace.CapacityProfile
	SeedRoot  string
}

type validationHookKey struct {
	id     string
	source int64
}
type validationIncident struct {
	version, charged int64
	evidence         uuid.UUID
}
type validationAttempt struct {
	queued         ledger.ValidationAttemptQueued
	started        *ledger.ValidationAttemptStarted
	finished       *ledger.ValidationAttemptFinished
	finishSequence int64 // diagnostic selector for authorized views only
	closed         bool
}
type validationRequestState struct {
	request                   ledger.ValidationRequested
	command, pin              uuid.UUID
	sequence                  uint64
	version                   int64
	state, reason, visibility string
	attempts                  []validationAttempt
	evidence                  []uuid.UUID
	ending                    *ledger.ValidationRequestEnded
}

func (r *validationRequestState) clone() *validationRequestState {
	c := *r
	c.attempts = slices.Clone(r.attempts)
	c.evidence = slices.Clone(r.evidence)
	return &c
}

type validationProjection struct {
	definitions         map[uuid.UUID]ledger.ValidationCheckDefined
	requests            map[uuid.UUID]*validationRequestState
	evidence            map[uuid.UUID]ledger.ValidationEvidence
	incidents           map[uuid.UUID]validationIncident
	hooks               map[validationHookKey]bool
	firstSandboxTrigger string
}

func newValidationProjection() validationProjection {
	return validationProjection{map[uuid.UUID]ledger.ValidationCheckDefined{}, map[uuid.UUID]*validationRequestState{}, map[uuid.UUID]ledger.ValidationEvidence{}, map[uuid.UUID]validationIncident{}, map[validationHookKey]bool{}, ""}
}
func (p validationProjection) clone() validationProjection {
	return validationProjection{maps.Clone(p.definitions), maps.Clone(p.requests), maps.Clone(p.evidence), maps.Clone(p.incidents), maps.Clone(p.hooks), p.firstSandboxTrigger}
}

type validationGroup struct {
	first   uint64
	command ledger.Command
	receipt ledger.ValidationReceipt
	drafts  []ledger.Draft
}

type validationLive struct {
	cancel      context.CancelFunc
	done        chan struct{}
	quarantined bool
}
type validationRuntime struct {
	workspace                      *workspace.Service
	engine                         *validation.Runner
	capacity                       *workspace.ValidationCapacity
	profile                        workspace.CapacityProfile
	runsRoot                       string
	live                           map[uuid.UUID]*validationLive
	pending                        map[uuid.UUID]validationPlan
	lastWorkspace                  uuid.UUID
	stopping, reconciled           bool
	recoveryPending                int
	recovering                     bool
	midTurnPending                 int
	environmentNames               map[ledger.Digest]string
	startupLanding, automaticHooks bool
	failure                        error
	midTurnFailure                 error
	midTurnReconciled              bool
}

type validationPlan struct {
	request      ledger.ValidationRequested
	attempts     []ledger.ValidationAttemptQueued
	checks       []ledger.CheckSpec
	environments []ledger.EnvironmentSpec
	subject      workspace.ValidationSubject
	selector     workspace.ValidationSelector
	resources    workspace.ValidationResources
	subjects     []workspace.ValidationSubject
	adjacent     *ledger.ValidationAdjacent
	midturn      *midTurnPlan
}

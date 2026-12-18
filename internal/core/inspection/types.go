// Package inspection projects bounded owner reads without an appender, body
// reader, agent Session, or mutable colony projection.
package inspection

import (
	"context"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// Store is deliberately limited to the acknowledged ledger prefix.
type Store interface {
	Colony() uuid.UUID
	Durable() uint64
	LogDir() string
}

// contextOrigins is the shared, immutable context-to-agent provenance fold.
// Only a recorded context registration establishes a link; a selection never
// does. Its entries count toward the query's join bound.
type contextOrigins map[uuid.UUID]uuid.UUID

func (o contextOrigins) observe(record ledger.Record) error {
	if record.Type != ledger.TypeRuntimeContextCreated {
		return nil
	}
	if _, err := ledger.DecodeRuntimeContextCreated(record.Payload); err != nil {
		return err
	}
	if record.ContextID == (uuid.UUID{}) || record.AgentID == (uuid.UUID{}) {
		return fail("inspection_inconsistent")
	}
	if previous := o[record.ContextID]; previous != (uuid.UUID{}) && previous != record.AgentID {
		return fail("inspection_inconsistent")
	}
	o[record.ContextID] = record.AgentID
	return nil
}

func (o contextOrigins) attribute(row *launcher.TimelineRow) error {
	if agent := o[row.ContextID]; agent != (uuid.UUID{}) {
		if row.AgentID != (uuid.UUID{}) && row.AgentID != agent {
			return fail("inspection_inconsistent")
		}
		row.AgentID = agent
	}
	return nil
}

type ContentClass string

const (
	Text         ContentClass = "text"
	JSON         ContentClass = "json"
	JSONLines    ContentClass = "json_lines"
	CutJSONLines ContentClass = "cut_json_lines"
)

type VetoResult uint8

const (
	GuardUnavailable VetoResult = iota
	Clean
	Match
	Undecodable
)

// Veto checks the complete source representation before any fragment escapes.
// Its Core adapter owns the resident Secret set; inspection owns no credential.
type Veto func(ContentClass, []byte) VetoResult

// Owner exposes only passive, source-bound owner reads. No Session or write
// entrance is available to an inspection query.
type Owner interface {
	InspectionVeto(ContentClass, []byte) VetoResult
	ReadInspectionObject(context.Context, ledger.Record, string) ([]byte, error)
	InspectionCauses(uuid.UUID) []Cause
	InspectionRunLive(uuid.UUID) bool
	NewInspectionSpend(SpendSelection) SpendFold
	InspectionTasks(context.Context, uuid.UUID, *TaskCursor) (TaskPage, error)
	InspectionStorage(context.Context) (StorageSnapshot, error)
}

// Cause is a closed, content-free owner condition. It is neither an error nor
// permission to infer historical state from the host's current configuration.
type Cause struct {
	Class, Code, Operation, ScopeKind   string
	ScopeID, RouteID, CredentialScopeID uuid.UUID
	AgentID, ContextID, TurnID, RunID   uuid.UUID
	LiveInHost                          bool
}

// TaskCursor keeps only the evaluator's owner-page coordinate. The adapter
// reconstructs the owner/colony binding; callers cannot supply an agent grant.
type TaskCursor struct {
	Through uint64
	After   uuid.UUID
}
type TaskRow struct {
	TaskID, AssignmentID, AgentID, ContextID uuid.UUID
	Version, Generation                      int64
	Sequence                                 uint64
	State, Readiness, Reason                 string
}
type TaskPage struct {
	Through                              uint64
	WaitingReady, WaitingBlocked, Active int
	Rows                                 []TaskRow
	Next                                 *TaskCursor
}

type Failure struct{ Code string }

func (e *Failure) Error() string           { return "inspection: " + e.Code }
func (e *Failure) InspectionCause() string { return e.Code }
func fail(code string) error               { return &Failure{Code: code} }
func sourceFailure(err error) error {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure
	}
	var unsupported *ledger.UnsupportedVersionError
	if errors.As(err, &unsupported) {
		return fail("inspection_unsupported_version")
	}
	return fail("inspection_read_failed")
}

package inspection

import (
	"encoding/json"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// envelope is the only projection for an unconsumed family. Payload, unknown
// member names and MeasurementPath never cross this boundary.
func envelope(record ledger.Record) launcher.TimelineRow {
	return launcher.TimelineRow{Sequence: int64(record.Seq), EventTimeNS: record.EventTimeNS, Kind: "envelope", AgentID: record.AgentID, SessionID: record.ExecutionSessionID, ContextID: record.ContextID, TurnID: record.TurnID, OperationID: record.OperationID}
}

// localDetail is shared by every inspection projection. Diagnostic mode grants
// a recipient, not permission to bypass the complete-string credential veto.
func (q *Query) localDetail(value string) (detail, withheld string) {
	if value == "" {
		return "", ""
	}
	if !q.diagnostic || q.selection.View == "plain" {
		return "", "withheld_local_content"
	}
	if q.veto == nil {
		return "", "credential_guard_unavailable"
	}
	switch q.veto(Text, []byte(value)) {
	case Clean:
		return value, ""
	case Match:
		return "", "content_withheld"
	case Undecodable:
		return "", "unsupported_body"
	default:
		return "", "credential_guard_unavailable"
	}
}

func revisionRows(base launcher.TimelineRow, revision int64, changes []ledger.PrivateChange) []launcher.TimelineRow {
	rows := make([]launcher.TimelineRow, 0, len(changes))
	for i, change := range changes {
		row := base
		row.Subrow, row.Status, row.Slot, row.Revision, row.SHA256 = int64(i), "revised", change.Slot, revision, launcher.Digest(change.SHA256.String())
		rows = append(rows, row)
	}
	return rows
}

func (q *Query) pathRows(base launcher.TimelineRow, paths []string) []launcher.TimelineRow {
	if len(paths) == 0 {
		return nil
	}
	if !q.diagnostic || q.selection.View == "plain" {
		row := base
		row.Withheld = "withheld_local_content"
		return []launcher.TimelineRow{row}
	}
	rows := make([]launcher.TimelineRow, 0, len(paths))
	for _, path := range paths {
		row := base
		row.ChangedPath, row.Withheld = q.localDetail(path)
		rows = append(rows, row)
	}
	return rows
}

// CheckExecution projects a finish, never a launch, PID or closure. The
// older mid-turn format never recorded either stage. Only a required test
// result or the specific host build failure proves what happened there.
func CheckExecution(f *ledger.ValidationAttemptFinished, sequence int64, midTurn bool) *launcher.CheckExecution {
	x := &launcher.CheckExecution{}
	if midTurn {
		x.Sandbox = "unknown"
		if f != nil {
			if f.Reason == "build_failed" {
				x.Sandbox, x.HostBuild = "not_run", "ran"
			} else {
				for _, test := range f.RequiredResults {
					if test.Outcome == "passed" || test.Outcome == "failed" {
						x.Sandbox = "ran"
						break
					}
				}
			}
		}
	} else if f.Execution != nil {
		x.Sandbox, x.HostBuild = f.Execution.Sandbox, f.Execution.HostBuild
	}
	if f != nil {
		for _, a := range f.Artifacts {
			if a.Kind == "events" || a.Kind == "stderr" {
				x.DiagnosticSequence = sequence
				break
			}
		}
	}
	return x
}

func (q *Query) finishRows(base launcher.TimelineRow, finish ledger.ValidationAttemptFinished) []launcher.TimelineRow {
	var rows []launcher.TimelineRow
	for _, result := range finish.RequiredResults {
		if result.Outcome == "passed" {
			continue
		}
		row := base
		row.TestName = result.Name // never the package's import path
		if q.selection.View == "plain" || q.selection.View == "details" {
			row.Status = result.Outcome // a failed check may also have skipped tests
		}
		rows = append(rows, row)
	}
	for _, artifact := range finish.Artifacts {
		if artifact.Kind == "events" {
			row := base
			row.Output = output(uint64(base.Sequence), "diagnostic", artifact.Bytes, ledger.Digest{})
			row.Output.Availability = "recorded"
			row.Withheld = "withheld_local_content"
			rows = append(rows, row)
		}
		switch artifact.Kind {
		case "events", "stderr", "stdout":
			row := base
			row.Output = output(uint64(base.Sequence), artifact.Kind, artifact.Bytes, artifact.SHA256)
			row.Withheld = "withheld_local_content"
			rows = append(rows, row)
		}
	}
	return rows
}

// B5 is applied before a row leaves the projection. A later release is a new
// ledger row, never permission to back-fill an earlier sealed row. Explicit
// owner audit still needs the complete-string veto, including closed names.
func (q *Query) visibility(row launcher.TimelineRow, sealed bool) launcher.TimelineRow {
	if !sealed {
		return row
	}
	reason := "withheld_local_content"
	if q.diagnostic {
		reason = "credential_guard_unavailable"
		if q.veto != nil {
			// The source is a JSON record. Scan the entire allow-listed
			// representation, including every newly disclosed string, never
			// its raw payload or unknown members.
			raw, err := json.Marshal(row)
			if err != nil {
				reason = "unsupported_body"
			} else {
				switch q.veto(JSON, raw) {
				case Clean:
					return row
				case Match:
					reason = "content_withheld"
				case Undecodable:
					reason = "unsupported_body"
				}
			}
		}
	}
	return sealedRow(row, reason)
}

func sealedRow(row launcher.TimelineRow, reason string) launcher.TimelineRow {
	status := "sealed"
	if row.Join != "" {
		status = "record_unavailable"
	}
	return launcher.TimelineRow{Sequence: row.Sequence, Subrow: row.Subrow, EventTimeNS: row.EventTimeNS, Kind: row.Kind, AgentID: row.AgentID, SessionID: row.SessionID, ContextID: row.ContextID, TurnID: row.TurnID, ValidationID: row.ValidationID, RequestID: row.RequestID, Purpose: row.Purpose, Status: status, Visibility: "sealed", Join: row.Join, Withheld: reason}
}

func output(sequence uint64, artifact string, bytes int64, digest ledger.Digest) *launcher.InspectionOutput {
	availability := "recorded"
	if digest == (ledger.Digest{}) {
		availability = "not_recorded"
	}
	hash := launcher.Digest("")
	if digest != (ledger.Digest{}) {
		hash = launcher.Digest(digest.String())
	}
	return &launcher.InspectionOutput{SourceSequence: int64(sequence), Artifact: artifact, Bytes: bytes, SHA256: hash, Availability: availability}
}

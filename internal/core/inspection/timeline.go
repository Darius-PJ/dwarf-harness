package inspection

import (
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// Entries belong to still-open admissions, not to the selected time window.
// Filtering never prevents an earlier source from supplying provenance.
type joinKey struct {
	kind string
	id   uuid.UUID
}
type admission struct {
	row        launcher.TimelineRow
	sequence   int64
	version    int64
	bound      int64
	ending     int64
	operation  string
	effect     uuid.UUID
	digest     ledger.Digest
	visibility string
	checks     map[uuid.UUID]string
	attempts   map[uuid.UUID]*attempt
	details    []launcher.TimelineRow
}

// A landing can report its finished checks only at its own historical
// visibility boundary. A later release never edits the original finish.
func (a *admission) checksReleased() bool {
	if a == nil || a.visibility != "released" {
		return false
	}
	for _, attempt := range a.attempts {
		if attempt.visibility != "released" {
			return false
		}
	}
	return true
}

func (a *admission) landingDetails(row launcher.TimelineRow) []launcher.TimelineRow {
	for i := range a.details {
		d := &a.details[i]
		d.SourceSequence, d.Sequence, d.EventTimeNS, d.Kind = d.Sequence, row.Sequence, row.EventTimeNS, row.Kind
	}
	return a.details
}

type attempt struct {
	sequence   int64
	finished   int64
	check      string
	visibility string
}
type timelineState struct {
	open    map[joinKey]*admission
	origins contextOrigins
}

func (s *timelineState) init() {
	s.open = make(map[joinKey]*admission)
	s.origins = make(contextOrigins)
}
func (s *timelineState) size() int {
	n := len(s.open) + len(s.origins)
	for _, entry := range s.open {
		n += len(entry.checks) + len(entry.attempts) + len(entry.details)
	}
	return n
}
func (s *timelineState) add(kind string, id uuid.UUID, row launcher.TimelineRow) (*admission, error) {
	key := joinKey{kind, id}
	if s.open[key] != nil {
		return nil, fail("inspection_inconsistent")
	}
	a := &admission{row: row, sequence: row.Sequence}
	s.open[key] = a
	return a, nil
}
func inherit(row *launcher.TimelineRow, source launcher.TimelineRow) error {
	for _, pair := range [][2]uuid.UUID{{row.AgentID, source.AgentID}, {row.SessionID, source.SessionID}, {row.ContextID, source.ContextID}, {row.TurnID, source.TurnID}, {row.WorkspaceID, source.WorkspaceID}, {row.RequestID, source.RequestID}} {
		if pair[0] != (uuid.UUID{}) && pair[1] != (uuid.UUID{}) && pair[0] != pair[1] {
			return fail("inspection_inconsistent")
		}
	}
	if row.AgentID == (uuid.UUID{}) {
		row.AgentID = source.AgentID
	}
	if row.SessionID == (uuid.UUID{}) {
		row.SessionID = source.SessionID
	}
	if row.ContextID == (uuid.UUID{}) {
		row.ContextID = source.ContextID
	}
	if row.TurnID == (uuid.UUID{}) {
		row.TurnID = source.TurnID
	}
	if row.WorkspaceID == (uuid.UUID{}) {
		row.WorkspaceID = source.WorkspaceID
	}
	if row.RequestID == (uuid.UUID{}) {
		row.RequestID = source.RequestID
	}
	if row.GenerationID != (uuid.UUID{}) && source.GenerationID != (uuid.UUID{}) && row.GenerationID != source.GenerationID {
		return fail("inspection_inconsistent")
	}
	if row.GenerationID == (uuid.UUID{}) {
		row.GenerationID = source.GenerationID
	}
	if row.Purpose == "" {
		row.Purpose = source.Purpose
	}
	if row.Operation == "" {
		row.Operation = source.Operation
	}
	return nil
}
func (s *timelineState) join(row *launcher.TimelineRow, kind string, id uuid.UUID, sequence int64) (*admission, error) {
	a := s.open[joinKey{kind, id}]
	if a == nil {
		row.Status, row.Join = "record_unavailable", kind
		return nil, nil
	}
	if sequence != 0 && sequence != a.sequence {
		return nil, fail("inspection_inconsistent")
	}
	if err := inherit(row, a.row); err != nil {
		return nil, err
	}
	row.SourceSequence = a.sequence
	return a, nil
}
func (s *timelineState) drop(kind string, id uuid.UUID) {
	delete(s.open, joinKey{kind, id})
	if kind == "promotion" {
		// Completed generation runs stay joinable for the visibility decision
		// written after request_ended, but never beyond their landing.
		for key, entry := range s.open {
			if key.kind == "validation" && entry.row.RequestID == id && entry.ending != 0 {
				delete(s.open, key)
			}
		}
	}
}

func timelineConsumption() ledger.Consumption {
	types := []string{
		ledger.TypeRuntimeContextCreated,
		ledger.TypeRuntimeWorkAdmitted, ledger.TypeRuntimeWorkDispatched, ledger.TypeRuntimeWorkEnded,
		ledger.TypePrivateScopedRevision, ledger.TypePrivateTurnRevision,
		ledger.TypeRuntimeTurnBound, ledger.TypeRuntimeToolStarted, ledger.TypeRuntimeToolResult, ledger.TypeRuntimeTurnResult, ledger.TypeRuntimeContinuationChanged,
		ledger.TypeRuntimeCommandRequested,
		ledger.TypeWorkspaceRegistered, ledger.TypeCaptureInputsPinned, ledger.TypeScratchCreated, ledger.TypeScratchClosed, ledger.TypeScratchChanged, ledger.TypeScratchMergeBack,
		ledger.TypePromotionAdmitted, ledger.TypeGenerationDerived, ledger.TypePromotionFailed, ledger.TypeFinalizationIntended, ledger.TypePromotionAccepted, ledger.TypePromotionNoChange, ledger.TypePromotionReceipt,
		ledger.TypePolicyActivationRequested, ledger.TypePolicyActivationHoldChanged, ledger.TypePolicyActivationEnded, ledger.TypePolicyActivated,
		ledger.TypeValidationCheckDefined, ledger.TypeValidationRequested, ledger.TypeValidationRequestChanged, ledger.TypeValidationAttemptQueued, ledger.TypeValidationAttemptStarted, ledger.TypeValidationAttemptFinished, ledger.TypeValidationEvidence, ledger.TypeValidationRequestEnded, ledger.TypeValidationVisibilityChanged, ledger.TypeValidationHookRefused,
		ledger.TypeValidationMidTurnRequested, ledger.TypeValidationMidTurnCaptured, ledger.TypeValidationMidTurnCheckStarted, ledger.TypeValidationMidTurnCheckFinished, ledger.TypeValidationMidTurnEnded,
	}
	consume := make(ledger.Consumption, len(types))
	for _, kind := range types {
		consume[kind] = []int{1}
	}
	return consume
}

func (q *Query) project(record ledger.Record) ([]launcher.TimelineRow, error) {
	row := envelope(record)
	row.Kind = record.Type
	var extra []launcher.TimelineRow
	var err error
	sealed := false
	switch record.Type {
	case ledger.TypePrivateScopedRevision:
		p, e := ledger.DecodePrivateScopedRevision(record.Payload)
		if e != nil {
			return nil, e
		}
		return revisionRows(row, p.Revision, p.Changes), nil
	case ledger.TypePrivateTurnRevision:
		p, e := ledger.DecodePrivateTurnRevision(record.Payload)
		if e != nil {
			return nil, e
		}
		return revisionRows(row, p.Revision, p.Changes), nil
	case ledger.TypeRuntimeWorkAdmitted:
		p, e := ledger.DecodeRuntimeWorkAdmitted(record.Payload)
		if e != nil {
			return nil, e
		}
		row.Status, row.WorkID, row.Operation = "admitted", p.WorkID, p.Operation
		if p.Kind == "turn" {
			if row.TurnID != (uuid.UUID{}) && row.TurnID != p.WorkID {
				return nil, fail("inspection_inconsistent")
			}
			row.TurnID = p.WorkID
		} else {
			if row.TurnID != (uuid.UUID{}) && row.TurnID != p.ParentTurnID {
				return nil, fail("inspection_inconsistent")
			}
			row.TurnID = p.ParentTurnID
		}
		a, e := q.state.add("work", p.WorkID, row)
		if e != nil {
			return nil, e
		}
		a.version = p.Version
	case ledger.TypeRuntimeWorkDispatched:
		p, e := ledger.DecodeRuntimeWorkDispatched(record.Payload)
		if e != nil {
			return nil, e
		}
		row.Status, row.WorkID = "running", p.WorkID
		a, e := q.state.join(&row, "work", p.WorkID, 0)
		if e != nil {
			return nil, e
		}
		if a != nil {
			if a.version != p.ExpectedVersion {
				return nil, fail("inspection_inconsistent")
			}
			a.version = p.Version
		}
	case ledger.TypeRuntimeWorkEnded:
		p, e := ledger.DecodeRuntimeWorkEnded(record.Payload)
		if e != nil {
			return nil, e
		}
		row.Status, row.WorkID = p.Outcome, p.WorkID
		a, e := q.state.join(&row, "work", p.WorkID, 0)
		if e != nil {
			return nil, e
		}
		if a != nil {
			if a.version != p.ExpectedVersion {
				return nil, fail("inspection_inconsistent")
			}
			a.version = p.Version
			if p.Outcome != "unknown" {
				q.state.drop("work", p.WorkID)
			}
		}
		if turn := q.state.open[joinKey{"turn", p.WorkID}]; turn != nil && p.Outcome != "unknown" {
			turn.ending = row.Sequence
		}
	case ledger.TypeRuntimeTurnBound:
		p, e := ledger.DecodeRuntimeTurnBound(record.Payload)
		if e != nil {
			return nil, e
		}
		if row.TurnID != (uuid.UUID{}) && row.TurnID != p.TurnID {
			return nil, fail("inspection_inconsistent")
		}
		row.TurnID, row.Status = p.TurnID, "bound"
		if _, e = q.state.join(&row, "work", p.TurnID, p.AdmissionSequence); e != nil {
			return nil, e
		}
		a, e := q.state.add("turn", p.TurnID, row)
		if e != nil {
			return nil, e
		}
		a.digest = p.PolicyObject.SHA256
	case ledger.TypeRuntimeToolStarted:
		p, e := ledger.DecodeRuntimeToolStarted(record.Payload)
		if e != nil {
			return nil, e
		}
		if row.TurnID != (uuid.UUID{}) && row.TurnID != p.ParentTurnID {
			return nil, fail("inspection_inconsistent")
		}
		row.TurnID, row.ToolID, row.Status, row.Operation = p.ParentTurnID, p.ToolID, "started", p.Operation
		if _, e = q.state.join(&row, "turn", p.ParentTurnID, 0); e != nil {
			return nil, e
		}
		row.Output = output(record.Seq, "argument", p.RequestObject.Bytes, p.RequestObject.SHA256)
		a, e := q.state.add("tool", p.ToolID, row)
		if e != nil {
			return nil, e
		}
		a.operation, a.effect = p.Operation, p.EffectCommandID
	case ledger.TypeRuntimeCommandRequested:
		p, e := ledger.DecodeRuntimeCommandRequested(record.Payload)
		if e != nil {
			return nil, e
		}
		args := p.Submission.Arguments.(ledger.CommandRunArguments)
		row.ToolID, row.Status, row.Operation = args.ToolID, "started", "command.run"
		if _, e = q.state.join(&row, "tool", args.ToolID, args.StartedSequence); e != nil {
			return nil, e
		}
	case ledger.TypeRuntimeToolResult:
		p, e := ledger.DecodeRuntimeToolResult(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ToolID, row.Status = p.ToolID, p.Outcome
		if _, e = q.state.join(&row, "tool", p.ToolID, p.StartedSequence); e != nil {
			return nil, e
		}
		row.Output = output(record.Seq, "result", p.ResultObject.Bytes, p.ResultObject.SHA256)
		q.state.drop("tool", p.ToolID)
	case ledger.TypeRuntimeTurnResult:
		p, e := ledger.DecodeRuntimeTurnResult(record.Payload)
		if e != nil {
			return nil, e
		}
		if row.TurnID != (uuid.UUID{}) && row.TurnID != p.TurnID {
			return nil, fail("inspection_inconsistent")
		}
		row.TurnID, row.Status, row.Reason = p.TurnID, p.Outcome, p.Reason
		a, e := q.state.join(&row, "turn", p.TurnID, p.BoundSequence)
		if e != nil {
			return nil, e
		}
		if a != nil && a.ending != 0 && a.ending != p.EndingSequence {
			return nil, fail("inspection_inconsistent")
		}
		if a != nil && a.ending == 0 {
			row.Status, row.Join = "record_unavailable", "turn_ending"
		}
		if q.recent != nil && a != nil && a.row.Join != "" {
			row.Status, row.Join = "record_unavailable", a.row.Join
		}
		if p.FinalMessageObject != nil {
			row.Output = output(record.Seq, "final", p.FinalMessageObject.Bytes, p.FinalMessageObject.SHA256)
		}
		// Unowned turns have no terminal continuation to retire their join.
		if q.recent != nil && a != nil && a.version == 0 {
			q.state.drop("turn", p.TurnID)
		}
	case ledger.TypeRuntimeContinuationChanged:
		p, e := ledger.DecodeRuntimeContinuationChanged(record.Payload)
		if e != nil {
			return nil, e
		}
		if row.TurnID != (uuid.UUID{}) && row.TurnID != p.TurnID {
			return nil, fail("inspection_inconsistent")
		}
		row.TurnID, row.OperationID, row.Status, row.Reason = p.TurnID, p.OperationID, p.State, p.WaitReason
		a, e := q.state.join(&row, "turn", p.TurnID, p.BoundSequence)
		if e != nil {
			return nil, e
		}
		if q.recent != nil && a != nil {
			if p.ExpectedVersion != a.version {
				return nil, fail("inspection_inconsistent")
			}
			a.version = p.Version
		}
		if p.StopReason != "" {
			row.Reason = p.StopReason
		}
		if p.State == "terminal" {
			q.state.drop("turn", p.TurnID)
		}
	case ledger.TypeWorkspaceRegistered:
		p, e := ledger.DecodeWorkspaceRegistered(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.Status = p.WorkspaceID, "registered"
		row.WorkspacePath, row.Withheld = q.localDetail(p.CommonDir)
	case ledger.TypeCaptureInputsPinned:
		p, e := ledger.DecodeCaptureInputsPinned(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.Status = p.WorkspaceID, "pinned"
	case ledger.TypeScratchCreated:
		p, e := ledger.DecodeScratchCreated(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.ContextID, row.Status = p.WorkspaceID, p.ContextID, "created"
		_, err = q.state.add("scratch", p.ScratchID, row)
	case ledger.TypeScratchClosed:
		p, e := ledger.DecodeScratchClosed(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ContextID, row.Status, row.Reason = p.ContextID, "closed", p.Reason
		if _, e = q.state.join(&row, "scratch", p.ScratchID, 0); e != nil {
			return nil, e
		}
		q.state.drop("scratch", p.ScratchID)
	case ledger.TypeScratchChanged:
		p, e := ledger.DecodeScratchChanged(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.ScratchID, row.ContextID, row.ObservationID, row.Status = p.WorkspaceID, p.ScratchID, p.ContextID, p.ObservationID, "changed"
		// F2 records no turn here. In particular, an active turn interval is
		// not provenance and the scratch's creation supplies no substitute.
		row.ChangedCount = int64(len(p.ChangedPaths))
		extra = q.pathRows(row, p.ChangedPaths)
	case ledger.TypeScratchMergeBack:
		p, e := ledger.DecodeScratchMergeBack(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.ScratchID, row.ContextID, row.AuthorContextID, row.MergeBackID, row.Status, row.Reason = p.WorkspaceID, p.ScratchID, p.ContextID, p.AuthoringContextID, p.MergeBackID, p.Outcome, p.Failure
		row.ChangedCount = int64(len(p.ChangedPaths))
		extra = q.pathRows(row, p.ChangedPaths)
	case ledger.TypePromotionAdmitted:
		p, e := ledger.DecodePromotionAdmitted(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.ContextID, row.RequestID, row.Status, row.Purpose = p.WorkspaceID, p.ContextID, p.RequestID, "admitted", "landing"
		if err = q.promotionOrigin(&row, record, p); err != nil {
			return nil, err
		}
		_, err = q.state.add("promotion", p.RequestID, row)
	case ledger.TypeGenerationDerived:
		p, e := ledger.DecodeGenerationDerived(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.GenerationID, row.Status = p.RequestID, p.GenerationID, p.Outcome
		a := q.state.open[joinKey{"promotion", p.RequestID}]
		if a != nil {
			if p.Supersedes != (uuid.UUID{}) && p.Supersedes != a.row.GenerationID {
				return nil, fail("inspection_inconsistent")
			}
			a.row.GenerationID = p.GenerationID
			a.row.ValidationID = uuid.UUID{}
			a.details, a.attempts = nil, nil
		}
		if _, e = q.state.join(&row, "promotion", p.RequestID, 0); e != nil {
			return nil, e
		}
		if a != nil {
			a.visibility = "sealed"
		}
		sealed = a == nil || a.visibility != "" && a.visibility != "released"
	case ledger.TypePromotionFailed:
		p, e := ledger.DecodePromotionFailed(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.GenerationID, row.ValidationID, row.Status, row.Reason = p.RequestID, p.GenerationID, p.ValidationID, p.Outcome, p.Reason
		a, e := q.state.join(&row, "promotion", p.RequestID, 0)
		if e != nil {
			return nil, e
		}
		if a != nil {
			sealed = a.visibility != "" && a.visibility != "released"
			if p.ValidationID != (uuid.UUID{}) && a.row.ValidationID != (uuid.UUID{}) && p.ValidationID != a.row.ValidationID {
				return nil, fail("inspection_inconsistent")
			}
			sealed = sealed || len(a.attempts) > 0 && !a.checksReleased()
			extra = a.landingDetails(row)
		}
		q.state.drop("promotion", p.RequestID)
	case ledger.TypeFinalizationIntended:
		p, e := ledger.DecodeFinalizationIntended(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.GenerationID, row.Status = p.RequestID, p.GenerationID, "intended"
		if p.ValidationWitness != nil {
			row.ValidationID = p.ValidationWitness.ValidationID
		}
		a, e := q.state.join(&row, "promotion", p.RequestID, 0)
		if e != nil {
			return nil, e
		}
		sealed = a == nil || a.visibility != "" && a.visibility != "released"
	case ledger.TypePromotionAccepted:
		p, e := ledger.DecodePromotionAccepted(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.GenerationID, row.Status = p.RequestID, p.GenerationID, "accepted"
		a, e := q.state.join(&row, "promotion", p.RequestID, 0)
		if e != nil {
			return nil, e
		}
		row.ChangedCount = int64(len(p.ChangedPaths))
		if q.checkResults && a.checksReleased() {
			extra = a.landingDetails(row)
		}
		extra = append(extra, q.pathRows(row, p.ChangedPaths)...)
		q.state.drop("promotion", p.RequestID)
	case ledger.TypePromotionNoChange:
		p, e := ledger.DecodePromotionNoChange(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.GenerationID, row.Status = p.RequestID, p.GenerationID, "no_change"
		if _, e = q.state.join(&row, "promotion", p.RequestID, 0); e != nil {
			return nil, e
		}
		q.state.drop("promotion", p.RequestID)
	case ledger.TypePromotionReceipt:
		p, e := ledger.DecodePromotionReceipt(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.Status, row.Purpose = p.RequestID, p.Outcome, "landing"
		if _, e = q.state.join(&row, "promotion", p.RequestID, p.EffectSequence); e != nil {
			return nil, e
		}
	case ledger.TypePolicyActivationRequested:
		p, e := ledger.DecodePolicyActivationRequested(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.Status = p.RequestID, p.Schedule
	case ledger.TypePolicyActivationHoldChanged:
		p, e := ledger.DecodePolicyActivationHoldChanged(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.Status = p.RequestID, p.Hold
	case ledger.TypePolicyActivationEnded:
		p, e := ledger.DecodePolicyActivationEnded(record.Payload)
		if e != nil {
			return nil, e
		}
		row.RequestID, row.Status = p.RequestID, p.Outcome
	case ledger.TypePolicyActivated:
		_, e := ledger.DecodePolicyActivated(record.Payload)
		if e != nil {
			return nil, e
		}
		row.Status = "activated"
	case ledger.TypeValidationCheckDefined:
		p, e := ledger.DecodeValidationCheckDefined(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.CheckName, row.Status = p.WorkspaceID, p.CheckID, "defined"
	case ledger.TypeValidationRequested:
		p, e := ledger.DecodeValidationRequested(record.Payload)
		if e != nil {
			return nil, e
		}
		if e = inherit(&row, launcher.TimelineRow{AgentID: p.Origin.AgentID, SessionID: p.Origin.ExecutionSessionID, ContextID: p.Origin.ContextID, TurnID: p.Origin.TurnID}); e != nil {
			return nil, e
		}
		row.ValidationID, row.WorkspaceID, row.RequestID, row.GenerationID, row.Purpose, row.Status = p.ValidationID, p.Subject.WorkspaceID, p.Subject.RequestID, p.Subject.GenerationID, "validation", "requested"
		a, e := q.state.add("validation", p.ValidationID, row)
		if e != nil {
			return nil, e
		}
		a.checks = make(map[uuid.UUID]string)
		a.attempts = make(map[uuid.UUID]*attempt)
		for _, check := range p.RequiredChecks {
			a.checks[check.DefinitionID] = check.CheckID
		}
		if p.Subject.Kind == "generation" {
			a.visibility = "sealed"
			if promotion := q.state.open[joinKey{"promotion", p.Subject.RequestID}]; promotion != nil {
				if promotion.row.GenerationID != p.Subject.GenerationID || promotion.row.ContextID != p.Origin.ContextID || p.Trigger.Kind == "promotion" && promotion.sequence != p.Trigger.SourceSequence {
					return nil, fail("inspection_inconsistent")
				}
				promotion.details, promotion.attempts = nil, nil
				promotion.visibility, promotion.row.ValidationID = "sealed", p.ValidationID
			}
		}
		sealed = a.visibility != "" && a.visibility != "released"
	case ledger.TypeValidationRequestChanged:
		p, e := ledger.DecodeValidationRequestChanged(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.Status, row.Reason = p.ValidationID, p.State, p.Reason
		a, e := q.state.join(&row, "validation", p.ValidationID, 0)
		if e != nil {
			return nil, e
		}
		sealed = a == nil || a.visibility != "" && a.visibility != "released"
	case ledger.TypeValidationAttemptQueued:
		p, e := ledger.DecodeValidationAttemptQueued(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.AttemptID, row.Status = p.ValidationID, p.AttemptID, "queued"
		a, e := q.state.join(&row, "validation", p.ValidationID, 0)
		if e != nil {
			return nil, e
		}
		sealed = q.recent != nil && a == nil
		if a != nil {
			row.CheckName = a.checks[p.DefinitionID]
			if row.CheckName == "" {
				row.Status, row.Join = "record_unavailable", "definition"
			}
			if a.attempts[p.AttemptID] != nil {
				return nil, fail("inspection_inconsistent")
			}
			a.attempts[p.AttemptID] = &attempt{sequence: row.Sequence, check: row.CheckName, visibility: a.visibility}
			sealed = a.visibility != "" && a.visibility != "released"
		}
	case ledger.TypeValidationAttemptStarted:
		p, e := ledger.DecodeValidationAttemptStarted(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.AttemptID, row.Status = p.ValidationID, p.AttemptID, "started"
		_, sealed, err = q.validationAttempt(&row, p.ValidationID, p.AttemptID)
	case ledger.TypeValidationAttemptFinished:
		p, e := ledger.DecodeValidationAttemptFinished(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.AttemptID, row.Status, row.Reason = p.ValidationID, p.AttemptID, p.Outcome, p.Reason
		var a *attempt
		a, sealed, err = q.validationAttempt(&row, p.ValidationID, p.AttemptID)
		if a != nil {
			a.finished = row.Sequence
		}
		extra = q.finishRows(row, p)
		if q.checkResults && row.Join == "" {
			row.Execution = CheckExecution(&p, row.Sequence, false)
		}
		if p.Outcome != "passed" || q.checkResults {
			if promotion := q.state.open[joinKey{"promotion", row.RequestID}]; a != nil && promotion != nil && promotion.row.GenerationID == row.GenerationID && promotion.row.ValidationID == row.ValidationID {
				if promotion.attempts == nil {
					promotion.attempts = make(map[uuid.UUID]*attempt)
				}
				promotion.attempts[row.AttemptID] = a
				promotion.details = append(promotion.details, row)
				if p.Outcome != "passed" {
					promotion.details = append(promotion.details, extra...)
				}
			}
		}
	case ledger.TypeValidationEvidence:
		p, e := ledger.DecodeValidationEvidence(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.Status = p.ValidationID, p.Summary
		a, e := q.state.join(&row, "validation", p.ValidationID, 0)
		if e != nil {
			return nil, e
		}
		sealed = q.recent != nil && a == nil
		if a != nil {
			row.CheckName = a.checks[p.DefinitionID]
			sealed = a.visibility != "" && a.visibility != "released"
		}
	case ledger.TypeValidationVisibilityChanged:
		p, e := ledger.DecodeValidationVisibilityChanged(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.Status, row.Visibility = p.ValidationID, "visibility_changed", p.State
		a := q.state.open[joinKey{"validation", p.ValidationID}]
		if a != nil {
			if _, e = q.state.join(&row, "validation", p.ValidationID, 0); e != nil {
				return nil, e
			}
			if promotion := q.state.open[joinKey{"promotion", a.row.RequestID}]; promotion != nil && promotion.row.GenerationID == a.row.GenerationID && promotion.row.ValidationID == a.row.ValidationID {
				promotion.visibility = p.State
			}
			a.visibility = p.State
		}
		// A late release or obsolete decision can outlive its landing.
		// Its own IDs and state remain facts, not a missing-join claim.
		for _, id := range p.AttemptIDs {
			sub := row
			sub.AttemptID = id
			if a != nil {
				if attempt := a.attempts[id]; attempt != nil {
					attempt.visibility = p.State
					sub.SourceSequence = attempt.sequence
					if attempt.finished != 0 {
						sub.SourceSequence = attempt.finished
					}
				} else {
					sub.Status, sub.Join = "record_unavailable", "attempt"
				}
			}
			extra = append(extra, sub)
		}
	case ledger.TypeValidationRequestEnded:
		p, e := ledger.DecodeValidationRequestEnded(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.Status, row.Reason = p.ValidationID, p.Outcome, p.Reason
		a, e := q.state.join(&row, "validation", p.ValidationID, 0)
		if e != nil {
			return nil, e
		}
		sealed = a == nil || a.visibility != "" && a.visibility != "released"
		promotion := q.state.open[joinKey{"promotion", row.RequestID}]
		if a != nil && row.GenerationID != (uuid.UUID{}) && promotion != nil {
			a.ending = row.Sequence
			// A generation may still be sealed at request end. Keep these
			// names beside its finishes for the landing's own release check.
			if q.checkResults && promotion.row.GenerationID == row.GenerationID && promotion.row.ValidationID == row.ValidationID {
				for _, name := range p.NotLaunchedCheckIDs {
					detail := row
					detail.CheckName, detail.Status, detail.Reason = name, "not_launched", ""
					promotion.details = append(promotion.details, detail)
				}
			}
		} else {
			q.state.drop("validation", p.ValidationID)
		}
	case ledger.TypeValidationHookRefused:
		p, e := ledger.DecodeValidationHookRefused(record.Payload)
		if e != nil {
			return nil, e
		}
		row.WorkspaceID, row.SourceSequence, row.Status, row.Reason = p.WorkspaceID, p.SourceSequence, "refused", p.Reason
	case ledger.TypeValidationMidTurnRequested:
		p, e := ledger.DecodeValidationMidTurnRequested(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.WorkspaceID, row.ToolID, row.Purpose, row.Status = p.RunID, p.WorkspaceID, p.ToolID, "mid_turn", "requested"
		tool, e := q.state.join(&row, "tool", p.ToolID, p.ToolStartedSequence)
		if e != nil {
			return nil, e
		}
		if tool != nil && (tool.operation != "checks.run" || tool.effect != p.RunID) {
			return nil, fail("inspection_inconsistent")
		}
		turn, e := q.state.join(&row, "turn", row.TurnID, p.TurnBoundSequence)
		if e != nil {
			return nil, e
		}
		if turn != nil && turn.digest != p.TurnPolicySHA256 {
			return nil, fail("inspection_inconsistent")
		}
		a, e := q.state.add("mid_turn", p.RunID, row)
		if e != nil {
			return nil, e
		}
		a.bound = p.TurnBoundSequence
	case ledger.TypeValidationMidTurnCaptured:
		p, e := ledger.DecodeValidationMidTurnCaptured(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.Purpose, row.Status = p.RunID, "mid_turn", "captured"
		_, err = q.state.join(&row, "mid_turn", p.RunID, 0)
	case ledger.TypeValidationMidTurnCheckStarted:
		p, e := ledger.DecodeValidationMidTurnCheckStarted(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.AttemptID, row.CheckName, row.Purpose, row.Status = p.RunID, p.AttemptID, p.CheckID, "mid_turn", "started"
		_, err = q.state.join(&row, "mid_turn", p.RunID, 0)
	case ledger.TypeValidationMidTurnCheckFinished:
		p, e := ledger.DecodeValidationMidTurnCheckFinished(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.CheckName, row.Purpose, row.Status, row.Reason = p.RunID, p.CheckID, "mid_turn", p.Outcome, p.Reason
		_, err = q.state.join(&row, "mid_turn", p.RunID, 0)
		if a := q.state.open[joinKey{"mid_turn", p.RunID}]; (q.recent != nil || q.causes != nil) && a != nil {
			row.ToolID = a.row.ToolID
		}
		if p.Attempt != nil {
			row.AttemptID = p.Attempt.AttemptID
			extra = q.finishRows(row, *p.Attempt)
		}
		if q.checkResults && row.Join == "" {
			row.Execution = CheckExecution(p.Attempt, row.Sequence, true)
		}
	case ledger.TypeValidationMidTurnEnded:
		p, e := ledger.DecodeValidationMidTurnEnded(record.Payload)
		if e != nil {
			return nil, e
		}
		row.ValidationID, row.Purpose, row.Status, row.Reason = p.RunID, "mid_turn", p.Outcome, p.Reason
		_, err = q.state.join(&row, "mid_turn", p.RunID, 0)
		if a := q.state.open[joinKey{"mid_turn", p.RunID}]; (q.recent != nil || q.causes != nil) && a != nil {
			row.ToolID = a.row.ToolID
		}
		q.state.drop("mid_turn", p.RunID)
	default:
		// Includes F3-150: only setup owns those decoders. No unknown payload,
		// member name, or body reference is interpreted here.
		row.Kind = record.Type
	}
	if err != nil {
		return nil, err
	}
	if sealed {
		if q.recent != nil {
			q.recent.sealedSequence = row.Sequence
		}
		coarse := q.visibility(row, true)
		if coarse.Visibility == "sealed" {
			return []launcher.TimelineRow{coarse}, nil
		}
	}
	rows := append([]launcher.TimelineRow{row}, extra...)
	for i := range rows {
		rows[i].Subrow = int64(i)
		rows[i] = q.visibility(rows[i], sealed)
		if q.recent != nil && sealed && rows[i].Visibility == "sealed" {
			return []launcher.TimelineRow{sealedRow(row, rows[i].Withheld)}, nil
		}
	}
	return rows, nil
}

func (q *Query) validationAttempt(row *launcher.TimelineRow, validation, id uuid.UUID) (*attempt, bool, error) {
	a, err := q.state.join(row, "validation", validation, 0)
	if err != nil || a == nil {
		return nil, true, err
	}
	p := a.attempts[id]
	if p == nil {
		row.Status, row.Join = "record_unavailable", "attempt"
		return nil, true, nil
	}
	row.CheckName, row.SourceSequence = p.check, p.sequence
	return p, p.visibility != "" && p.visibility != "released", nil
}

// The immutable owner receipt is a companion of admission in this one commit.
// Looking within it neither rescans history nor infers a currently active turn.
func (q *Query) promotionOrigin(row *launcher.TimelineRow, record ledger.Record, admitted ledger.PromotionAdmitted) error {
	for _, companion := range q.commit.Records {
		if companion.Type != ledger.TypePromotionReceipt {
			continue
		}
		if companion.TypeVersion != 1 {
			return fail("inspection_unsupported_version")
		}
		p, err := ledger.DecodePromotionReceipt(companion.Payload)
		if err != nil {
			return err
		}
		if p.RequestID != admitted.RequestID {
			continue
		}
		if p.EffectSequence != int64(record.Seq) || p.Submission.Arguments.WorkspaceID != admitted.WorkspaceID || p.Submission.Origin.ContextID != admitted.ContextID {
			return fail("inspection_inconsistent")
		}
		if row.TurnID != (uuid.UUID{}) {
			return fail("inspection_inconsistent")
		}
		return inherit(row, launcher.TimelineRow{AgentID: p.Submission.Origin.AgentID, SessionID: p.Submission.Origin.SessionID, ContextID: p.Submission.Origin.ContextID})
	}
	return nil // older F2 admissions have only their recorded envelope origin
}

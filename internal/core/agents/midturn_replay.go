package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

const midTurnBackend = "windows-host-build-appcontainer-run-v1"

func isMidTurnType(typ string) bool { return strings.HasPrefix(typ, "validation.midturn_") }

func decodeMidTurnFamily(d []ledger.Draft, first uint64) (*midTurnGroup, error) {
	found := false
	for _, draft := range d {
		found = found || isMidTurnType(draft.Type)
	}
	if !found {
		return nil, nil
	}
	bad := func() (*midTurnGroup, error) { return nil, inconsistent(first, "mid-turn group") }
	if len(d) < 3 || len(d) > 4 || d[0].Type != ledger.TypeCommand || d[len(d)-1].Type != ledger.TypeValidationMidTurnReceipt {
		return bad()
	}
	command, err := ledger.DecodeCommand(d[0].Payload)
	if err != nil {
		return bad()
	}
	r, err := ledger.DecodeValidationMidTurnReceipt(d[len(d)-1].Payload)
	if err != nil || r.CommandID != command.CommandID || r.SubmissionSHA256 != command.SubmissionSHA256 || r.EffectSequence != int64(first+1) {
		return bad()
	}
	sub := r.Submission
	raw, err := sub.Encode()
	if err != nil || ledger.Digest(sha256.Sum256(raw)) != command.SubmissionSHA256 {
		return bad()
	}
	var effect interface {
		Encode() (json.RawMessage, error)
	}
	var typ string
	var pin uuid.UUID
	switch a := sub.Arguments.(type) {
	case ledger.MidTurnRunArguments:
		effect, typ, pin = ledger.ValidationMidTurnRequested(a), ledger.TypeValidationMidTurnRequested, a.PinID
	case ledger.MidTurnCaptureArguments:
		effect, typ, pin = ledger.ValidationMidTurnCaptured(a), ledger.TypeValidationMidTurnCaptured, a.PinID
	case ledger.MidTurnStartArguments:
		effect, typ = ledger.ValidationMidTurnCheckStarted(a), ledger.TypeValidationMidTurnCheckStarted
	case ledger.MidTurnFinishArguments:
		effect, typ, pin = ledger.ValidationMidTurnCheckFinished(a), ledger.TypeValidationMidTurnCheckFinished, a.PinID
	case ledger.MidTurnEndArguments:
		effect, typ = ledger.ValidationMidTurnEnded{RunID: a.RunID, ExpectedVersion: sub.ExpectedVersion, Outcome: a.Outcome, Reason: a.Reason, CapturedSequence: a.CapturedSequence, FinishedSequences: a.FinishedSequences, NotRunCheckIDs: a.NotRunCheckIDs, ResourceState: a.ResourceState, ChargedMS: a.ChargedMS, ElapsedNS: a.ElapsedNS}, ledger.TypeValidationMidTurnEnded
	default:
		return bad()
	}
	encoded, err := effect.Encode()
	if err != nil || d[1].Type != typ || !bytes.Equal(encoded, d[1].Payload) {
		return bad()
	}
	minimum, err := ledger.MidTurnBodyRefs(effect)
	if err != nil || !validationRefsCover(d[1].BodyRefs, minimum) || (pin != (uuid.UUID{})) != (len(d) == 4) {
		return bad()
	}
	if pin == (uuid.UUID{}) {
		if len(d[1].BodyRefs) != 0 {
			return bad()
		}
	} else {
		p, err := ledger.DecodeBodyPin(d[2].Payload)
		if err != nil || d[2].Type != ledger.TypeBodyPin || p.PinID != pin || len(d[1].BodyRefs) == 0 || !slices.Equal(d[1].BodyRefs, d[2].BodyRefs) {
			return bad()
		}
	}
	for i, draft := range d {
		if draft.TypeVersion != 1 || draft.Actor != ledger.ActorCore || draft.AgentID != sub.Origin.AgentID || draft.ExecutionSessionID != sub.Origin.SessionID || draft.ContextID != sub.Origin.ContextID || draft.TurnID != sub.TurnID || draft.OperationID != command.CommandID {
			return bad()
		}
		if (i == 0 || i == len(d)-1) && len(draft.BodyRefs) != 0 {
			return bad()
		}
	}
	return &midTurnGroup{first: first, command: command, receipt: r, effect: effect}, nil
}

func (s *Service) planMidTurn(ctx context.Context, reads *historyReadSet, g *midTurnGroup) (*midTurnRun, error) {
	bad := func() (*midTurnRun, error) { return nil, inconsistent(g.first, "mid-turn transition") }
	sub, through := g.receipt.Submission, g.first-1
	if !s.p.registeredOrigin(sub.Origin) {
		return bad()
	}
	old := s.p.midturn[g.receipt.RunID]
	if sub.Operation == "checks.run" {
		if old != nil {
			return bad()
		}
	} else if old == nil || old.origin != sub.Origin || old.turn != sub.TurnID || old.ending != nil || old.version != sub.ExpectedVersion {
		return bad()
	}
	// Dispatch-class admission, capture and start share the owner and eligibility
	// guards; finishes and endings do not (F4-152's reading (b), D192).
	if sub.Operation == "checks.run" || sub.Operation == "checks.capture" || sub.Operation == "checks.start" {
		if err := s.guardedContinuation(ctx, reads, sub.Origin, sub.TurnID, "midturn_checks", g.receipt.RunID, g.receipt.RunID, through); err != nil {
			return nil, err
		}
		if err := s.guardEligibility(sub.Origin, eligibilityWork{turn: sub.TurnID}, through); err != nil {
			return nil, err
		}
		owner, err := s.loadContinuation(ctx, reads, sub.TurnID, through)
		if err != nil {
			return nil, err
		}
		if owner.Snapshot.Version == 0 {
			return bad()
		}
		matched := false
		for _, pending := range owner.Snapshot.Pending {
			if pending.Kind != "midturn_checks" || pending.ID != g.receipt.RunID || pending.CommandID != g.receipt.RunID || pending.ExpectedVersion != 1 {
				continue
			}
			matched = old == nil && pending.SourceSequence == 0 || old != nil && pending.SourceSequence == int64(old.sequence)
		}
		if !matched {
			return bad()
		}
	}
	var r *midTurnRun
	if old != nil {
		r = old.clone()
	}
	switch a := g.effect.(type) {
	case ledger.ValidationMidTurnRequested:
		ordinal, spent := int64(1), int64(0)
		for _, prior := range s.p.midturn {
			if prior.request.ToolID == a.ToolID {
				return bad()
			}
			if prior.turn != sub.TurnID {
				continue
			}
			if prior.origin != sub.Origin || prior.ending == nil || prior.request.Bounds != a.Bounds || prior.ending.ChargedMS > math.MaxInt64-spent || ordinal == math.MaxInt64 {
				return bad()
			}
			ordinal++
			spent += prior.ending.ChargedMS
		}
		if a.RunOrdinal != ordinal || a.SpentMS != spent {
			return bad()
		}
		if err := s.midTurnRequestSources(ctx, reads, sub, a, through); err != nil {
			return nil, err
		}
		r = &midTurnRun{origin: sub.Origin, turn: sub.TurnID, request: a, sequence: g.first + 1, version: 1, attempts: make([]midTurnAttempt, len(a.Checks))}
	case ledger.ValidationMidTurnCaptured:
		if r.capture != nil || r.finished != 0 || r.stopped {
			return bad()
		}
		for _, attempt := range r.attempts {
			if attempt.start != nil {
				return bad()
			}
		}
		scratch, exists := s.p.scratches[a.ScratchID]
		if !exists || scratch.closed || scratch.ContextID != sub.Origin.ContextID || scratch.WorkspaceID != r.request.WorkspaceID || scratch.ParentScratchID != a.ParentScratchID ||
			(a.ParentScratchID == (uuid.UUID{}) && a.ScratchID != r.request.RootScratchID) || (a.ParentScratchID != (uuid.UUID{}) && a.ParentScratchID != r.request.RootScratchID) {
			return bad()
		}
		witnesses, err := s.validationWitnesses(ctx, reads, r.request.WorkspaceID, sub.TurnID, through)
		if err != nil {
			return nil, err
		}
		workspace, err := ledger.DecodeWorkspaceRegistered(witnesses[ledger.TypeWorkspaceRegistered].Payload)
		if err != nil || workspace.ObjectFormat != a.ObjectFormat {
			return bad()
		}
		inputs, err := ledger.DecodeCaptureInputsPinned(witnesses[ledger.TypeCaptureInputsPinned].Payload)
		if err != nil || inputs.Revision != a.CaptureInputsRevision || inputs.CaptureInputsSHA256 != a.CaptureInputsSHA256 {
			return bad()
		}
		if err := s.midTurnReadAuthority(ctx, reads, sub.Origin, r.request, through); err != nil {
			return nil, err
		}
		for _, prior := range s.p.midturn {
			if prior.capture != nil && prior.capture.CaptureID == a.CaptureID {
				return bad()
			}
		}
		r.capture, r.captureSequence = &a, int64(g.first+1)
	case ledger.ValidationMidTurnCheckStarted:
		if r.capture == nil || r.stopped || r.finished >= len(r.attempts) || a.Ordinal != int64(r.finished+1) || a.CheckID != r.request.Checks[r.finished].CheckID || r.attempts[r.finished].start != nil || a.Backend != midTurnBackend || a.NativeRootID == (uuid.UUID{}) {
			return bad()
		}
		if !s.midTurnAttemptFresh(a.AttemptID, a.ExecutionID, a.NativeRootID) {
			return bad()
		}
		if err := s.midTurnReadAuthority(ctx, reads, sub.Origin, r.request, through); err != nil {
			return nil, err
		}
		b := midTurnBinding(s.store.Colony(), r, a)
		encoded, err := b.Encode()
		if err != nil || ledger.Digest(sha256.Sum256(encoded)) != a.BindingSHA256 {
			return bad()
		}
		r.attempts[r.finished].start = &a
	case ledger.ValidationMidTurnCheckFinished:
		if r.stopped || r.finished >= len(r.attempts) || a.Ordinal != int64(r.finished+1) || a.CheckID != r.request.Checks[r.finished].CheckID {
			return bad()
		}
		attempt := &r.attempts[r.finished]
		if attempt.start == nil {
			if a.Attempt == nil || a.Attempt.Started || a.NativeState != "not_started" || a.NativeRootID != (uuid.UUID{}) || a.NativeRunID != (uuid.UUID{}) || !s.midTurnAttemptFresh(a.Attempt.AttemptID, a.Attempt.RunID, uuid.UUID{}) {
				return bad()
			}
			r.stopped = true
		} else {
			start := attempt.start
			if a.NativeRootID != (uuid.UUID{}) && a.NativeRootID != start.NativeRootID || a.Attempt != nil && (a.Attempt.AttemptID != start.AttemptID || a.Attempt.RunID != start.ExecutionID) {
				return bad()
			}
			if a.Attempt != nil && a.Attempt.Outcome == "passed" {
				proof := false
				for _, artifact := range a.Artifacts {
					proof = proof || artifact.Kind == "native_receipt" && artifact.Complete
				}
				if start.Backend != midTurnBackend || a.NativeState != "closed" || a.NativeRootID != start.NativeRootID || a.NativeRunID == (uuid.UUID{}) || !proof {
					return bad()
				}
			}
		}
		attempt.finish, attempt.sequence = &a, int64(g.first+1)
		r.finished++
	case ledger.ValidationMidTurnEnded:
		if a.CapturedSequence != r.captureSequence {
			return bad()
		}
		finished := make([]int64, 0, r.finished)
		notRun := make([]string, 0, len(r.attempts)-r.finished)
		started, quarantine := false, false
		for i, attempt := range r.attempts {
			started = started || attempt.start != nil
			if attempt.finish == nil {
				if attempt.start != nil {
					return bad()
				}
				notRun = append(notRun, r.request.Checks[i].CheckID)
			} else {
				finished = append(finished, attempt.sequence)
				quarantine = quarantine || attempt.finish.NativeState == "quarantined" || attempt.finish.Attempt != nil && attempt.finish.Attempt.ClosureProof == "unconfirmed"
			}
		}
		if !slices.Equal(finished, a.FinishedSequences) || !slices.Equal(notRun, a.NotRunCheckIDs) ||
			(a.ResourceState == "not_started") != (r.capture == nil && !started) || (a.ResourceState == "quarantined") != quarantine {
			return bad()
		}
		if a.ElapsedNS != nil {
			charge := *a.ElapsedNS / 1_000_000
			if *a.ElapsedNS%1_000_000 != 0 {
				charge++
			}
			if a.ChargedMS != charge {
				return bad()
			}
		} else if a.Outcome == "interrupted" && a.ChargedMS != r.request.BudgetMS {
			return bad()
		}
		r.ending, r.endingReceipt = &a, int64(g.first)+2
	default:
		return bad()
	}
	if old != nil {
		r.version++
	}
	return r, nil
}

func midTurnBinding(colony uuid.UUID, r *midTurnRun, a ledger.ValidationMidTurnCheckStarted) ledger.MidTurnBinding {
	check := r.request.Checks[a.Ordinal-1]
	return ledger.MidTurnBinding{Schema: 1, ColonyID: colony, Origin: r.origin, TurnID: r.turn, ToolID: r.request.ToolID, RunID: r.request.RunID, CaptureID: r.capture.CaptureID, MaterializedManifestSHA256: r.capture.MaterializedManifestSHA256, AttemptID: a.AttemptID, ExecutionID: a.ExecutionID, Ordinal: a.Ordinal, CheckSHA256: check.CheckSHA256, EnvironmentSHA256: check.EnvironmentSHA256, InventorySHA256: check.InventorySHA256, ActivationRecordHash: r.request.ActivationRecordHash, CheckPolicyHash: r.request.CheckPolicyHash, EnvironmentPolicyHash: r.request.EnvironmentPolicyHash, RunnerSHA256: a.RunnerSHA256, AdapterSHA256: a.AdapterSHA256, NativeRootID: a.NativeRootID, WallMS: a.WallMS, StopGraceMS: a.StopGraceMS, Backend: a.Backend}
}

func (s *Service) midTurnAttemptFresh(attempt, execution, root uuid.UUID) bool {
	for _, run := range s.p.midturn {
		for _, old := range run.attempts {
			if old.start != nil && (old.start.AttemptID == attempt || old.start.ExecutionID == execution || root != (uuid.UUID{}) && old.start.NativeRootID == root) {
				return false
			}
			if old.finish != nil && old.finish.Attempt != nil && (old.finish.Attempt.AttemptID == attempt || old.finish.Attempt.RunID == execution) {
				return false
			}
		}
	}
	return true
}

func (s *Service) midTurnReadAuthority(ctx context.Context, reads *historyReadSet, origin ledger.Origin, r ledger.ValidationMidTurnRequested, through uint64) error {
	grant, found, err := s.loadGrant(ctx, reads, r.ReadGrantID, through)
	if err != nil {
		return err
	}
	if !found || int64(grant.sequence) != r.ReadGrantSequence || grant.definition.Grantee != ledger.Binding(bindingOf(origin)) {
		return ErrDenied
	}
	target := ledger.Resource{Kind: "workspace", WorkspaceID: r.WorkspaceID, Binding: ledger.Binding(bindingOf(origin)), PathPrefix: ""}
	_, err = s.authorize(ctx, reads, origin, r.ReadGrantID, "file.read", []ledger.Resource{target}, nil, 0, through)
	return err
}

func (s *Service) midTurnRequestSources(ctx context.Context, reads *historyReadSet, sub ledger.MidTurnSubmission, r ledger.ValidationMidTurnRequested, through uint64) error {
	bad := func() error { return inconsistent(through+1, "mid-turn request sources") }
	tool, found := s.p.loopTools[r.ToolID]
	turn, bound := s.p.loopTurns[sub.TurnID]
	target := ledger.Resource{Kind: "workspace", WorkspaceID: r.WorkspaceID, Binding: ledger.Binding(bindingOf(sub.Origin)), PathPrefix: ""}
	if !found || !bound || tool.origin != sub.Origin || turn.origin != sub.Origin || tool.start.ParentTurnID != sub.TurnID || tool.start.Operation != "checks.run" || tool.start.EffectCommandID != r.RunID || tool.start.GrantID != (uuid.UUID{}) ||
		int64(tool.sequence) != r.ToolStartedSequence || tool.start.RequestSHA256 != r.RequestSHA256 || tool.start.Target == nil || !sameScopedValue(*tool.start.Target, target) ||
		int64(turn.sequence) != r.TurnBoundSequence || turn.bound.PolicyObject.SHA256 != r.TurnPolicySHA256 {
		return bad()
	}
	work, found, err := s.loadWork(ctx, reads, sub.TurnID, through)
	if err != nil {
		return err
	}
	if !found || work.ended || work.origin != sub.Origin {
		return bad()
	}
	scratch, exists := s.p.scratches[r.RootScratchID]
	if !exists || scratch.closed || scratch.ContextID != sub.Origin.ContextID || scratch.WorkspaceID != r.WorkspaceID || scratch.ParentScratchID != (uuid.UUID{}) {
		return bad()
	}
	if err := s.midTurnReadAuthority(ctx, reads, sub.Origin, r, through); err != nil {
		return err
	}
	witnesses, err := s.validationWitnesses(ctx, reads, r.WorkspaceID, sub.TurnID, through)
	if err != nil {
		return err
	}
	activation := witnesses[ledger.TypePolicyActivated]
	active, err := ledger.DecodePolicyActivated(activation.Payload)
	if err != nil || validationRecordHash(activation) != r.ActivationRecordHash {
		return bad()
	}
	policyFound := false
	for _, policy := range active.WorkspacePolicies {
		policyFound = policyFound || policy.WorkspaceID == r.WorkspaceID && policy.CheckPolicyHash == r.CheckPolicyHash && policy.EnvironmentPolicyHash == r.EnvironmentPolicyHash
	}
	if !policyFound {
		return bad()
	}
	policyBody, err := readHistory(ctx, reads, 0, through, directoryHistoryKey{ID: r.WorkspaceID, Selection: directoryReadSelection{Purpose: "midturn-checks-policy:" + r.CheckPolicyHash.String()}}, func(ctx context.Context) ([]byte, error) {
		return s.store.ReadBody(ctx, r.CheckPolicyHash)
	})
	if err != nil {
		return err
	}
	policy, _, err := ledger.LoadWorkspaceChecks(policyBody)
	if err != nil || ledger.Digest(sha256.Sum256(policyBody)) != r.CheckPolicyHash || policy.WorkspaceID != r.WorkspaceID {
		return bad()
	}
	environmentBody, err := readHistory(ctx, reads, 0, through, directoryHistoryKey{ID: r.WorkspaceID, Selection: directoryReadSelection{Purpose: "midturn-environment-policy:" + r.EnvironmentPolicyHash.String()}}, func(ctx context.Context) ([]byte, error) {
		return s.store.ReadBody(ctx, r.EnvironmentPolicyHash)
	})
	if err != nil {
		return err
	}
	environments, _, err := ledger.LoadEnvironmentPolicy(environmentBody)
	if err != nil || ledger.Digest(sha256.Sum256(environmentBody)) != r.EnvironmentPolicyHash || environments.WorkspaceID != r.WorkspaceID {
		return bad()
	}
	position := 0
	for _, check := range r.Checks {
		for position < len(policy.Checks) && policy.Checks[position].CheckID != check.CheckID {
			position++
		}
		if position == len(policy.Checks) {
			return bad()
		}
		declared := policy.Checks[position]
		position++
		var environment ledger.EnvironmentSpec
		for _, candidate := range environments.Environments {
			if candidate.EnvironmentID == declared.EnvironmentID {
				environment = candidate
				break
			}
		}
		checkBytes, checkErr := declared.CheckPreimage()
		environmentBytes, environmentErr := environment.EnvironmentPreimage()
		inventoryBytes, inventoryErr := declared.InventoryPreimage()
		if checkErr != nil || environmentErr != nil || inventoryErr != nil ||
			ledger.Digest(sha256.Sum256(checkBytes)) != check.CheckSHA256 ||
			ledger.Digest(sha256.Sum256(environmentBytes)) != check.EnvironmentSHA256 ||
			ledger.Digest(sha256.Sum256(inventoryBytes)) != check.InventorySHA256 {
			return bad()
		}
	}
	return nil
}

func (s *Service) midTurnArtifactAuthority(ctx context.Context, reads *historyReadSet, artifact ledger.ArtifactRef, through uint64) error {
	if len(s.p.midturn) == 0 {
		return nil
	}
	source, found, err := s.sourceRecord(ctx, reads, artifact.SourceSequence, through)
	if err != nil || !found {
		return err
	}
	if isMidTurnType(source.Type) {
		return ErrDenied
	}
	if !validID(source.OperationID) {
		return nil
	}
	match, err := s.findCommand(ctx, reads, source.OperationID, 0, through)
	if err != nil {
		return err
	}
	if match.midturn != nil {
		return ErrDenied
	}
	return nil
}

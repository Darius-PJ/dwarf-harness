package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func isValidationType(typ string) bool {
	return strings.HasPrefix(typ, "validation.") && !isMidTurnType(typ)
}

func decodeValidationFamily(d []ledger.Draft, first uint64) (*validationGroup, error) {
	found := false
	for _, draft := range d {
		found = found || isValidationType(draft.Type)
	}
	if !found {
		return nil, nil
	}
	bad := func() (*validationGroup, error) { return nil, inconsistent(first, "validation group") }
	if len(d) < 3 || d[0].Type != ledger.TypeCommand || d[len(d)-1].Type != ledger.TypeValidationReceipt {
		return bad()
	}
	command, err := ledger.DecodeCommand(d[0].Payload)
	if err != nil {
		return bad()
	}
	r, err := ledger.DecodeValidationReceipt(d[len(d)-1].Payload)
	if err != nil || r.CommandID != command.CommandID || r.SubmissionSHA256 != command.SubmissionSHA256 {
		return bad()
	}
	raw, err := r.Submission.Encode()
	if err != nil || ledger.Digest(sha256.Sum256(raw)) != command.SubmissionSHA256 {
		return bad()
	}
	pins := validationPins{}
	for _, draft := range d {
		switch draft.Type {
		case ledger.TypeValidationCheckDefined:
			pins.definition = draft.BodyRefs
		case ledger.TypeBodyPin:
			if r.Operation == "validation.finish" {
				pins.failure = draft.BodyRefs
			}
		case ledger.TypeBodyUnpin:
			p, err := ledger.DecodeBodyUnpin(draft.Payload)
			if err != nil || pins.unpin != (uuid.UUID{}) {
				return bad()
			}
			pins.unpin = p.PinID
		}
	}
	want, err := validationDrafts(command.CommandID, r.Submission, first, pins)
	if err != nil || !sameScopedValue(want, d) {
		return bad()
	}
	if a, ok := r.Submission.Arguments.(ledger.ValidationDefineArguments); ok {
		minimum, err := ledger.ValidationBodyRefs(ledger.ValidationCheckDefined(a), nil, nil)
		if err != nil || !validationRefsCover(pins.definition, minimum) {
			return bad()
		}
	}
	return &validationGroup{first: first, command: command, receipt: r, drafts: d}, nil
}

func validationRefsCover(have, want []ledger.Digest) bool {
	for i, digest := range have {
		if digest == (ledger.Digest{}) || i > 0 && bytes.Compare(have[i-1][:], digest[:]) >= 0 {
			return false
		}
	}
	for _, digest := range want {
		if !slices.Contains(have, digest) {
			return false
		}
	}
	return true
}
func validationRefs(payloads ...any) []ledger.Digest {
	var result []ledger.Digest
	for _, payload := range payloads {
		refs, _ := ledger.ValidationBodyRefs(payload, nil, nil)
		result = append(result, refs...)
	}
	slices.SortFunc(result, func(a, b ledger.Digest) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(result)
}
func validationBinding(colony uuid.UUID, r ledger.ValidationRequested, q ledger.ValidationAttemptQueued) ledger.Digest {
	b := ledger.ValidationBinding{Schema: 1, ColonyID: colony, Origin: r.Origin, Trigger: r.Trigger, Subject: q.Subject, ActivationRecordHash: r.ActivationRecordHash, Epoch: r.Epoch, FieldLawSHA256: r.FieldLawSHA256, ValidationPolicyHash: r.ValidationPolicyHash, CheckPolicyHash: r.CheckPolicyHash, EnvironmentPolicyHash: r.EnvironmentPolicyHash, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256}
	raw, _ := b.Encode()
	return ledger.Digest(sha256.Sum256(raw))
}
func validationComparison(r ledger.ValidationRequested, q ledger.ValidationAttemptQueued) ledger.Digest {
	b := ledger.ValidationComparison{Schema: 1, Subject: q.Subject, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, FieldLawSHA256: r.FieldLawSHA256, ValidationPolicyHash: r.ValidationPolicyHash, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256}
	raw, _ := b.Encode()
	return ledger.Digest(sha256.Sum256(raw))
}

func (s *Service) planValidation(ctx context.Context, reads *historyReadSet, g *validationGroup) (validationProjection, error) {
	bad := func() (validationProjection, error) {
		return validationProjection{}, inconsistent(g.first, "validation transition")
	}
	p := s.p.validation.clone()
	sub := g.receipt.Submission
	origin := sub.Origin
	agent, ok := s.p.agents[origin.AgentID]
	if !ok || agent.session != origin.SessionID || s.p.contexts[origin.ContextID] != origin.AgentID {
		return bad()
	}
	var r *validationRequestState
	if g.receipt.ValidationID != (uuid.UUID{}) && sub.Operation != "validation.request" && sub.Operation != "validation.reproduce" {
		old := p.requests[g.receipt.ValidationID]
		if old == nil || old.version != sub.ExpectedVersion || old.request.Origin.AgentID != origin.AgentID || old.request.Origin.ExecutionSessionID != origin.SessionID || old.request.Origin.ContextID != origin.ContextID {
			return bad()
		}
		r = old.clone()
		p.requests[g.receipt.ValidationID] = r
	}
	find := func(id uuid.UUID) *validationAttempt {
		if r == nil {
			return nil
		}
		for i := range r.attempts {
			if r.attempts[i].queued.AttemptID == id {
				return &r.attempts[i]
			}
		}
		return nil
	}
	finish := func(f ledger.ValidationAttemptFinished) bool {
		a := find(f.AttemptID)
		if a == nil || a.finished != nil || a.queued.RunID != f.RunID || r.ending != nil {
			return false
		}
		if a.started == nil {
			if f.Started || f.Canary.CanarySHA256 != (ledger.Digest{}) || f.Canary.NonceSHA256 != (ledger.Digest{}) {
				return false
			}
		} else if f.Canary.CanarySHA256 != a.started.CanarySHA256 || f.Canary.NonceSHA256 != a.started.NonceSHA256 {
			return false
		}
		a.finished = &f
		a.closed = !f.Started || f.RootExited && f.TreeClosed && f.IOJoined && f.ClosureProof != "unconfirmed"
		return true
	}
	end := func(e ledger.ValidationReconcileEnded) bool {
		if r == nil || r.ending != nil {
			return false
		}
		var notLaunched []string
		for _, a := range r.attempts {
			if a.started != nil && (a.finished == nil || !a.closed) {
				return false
			}
			if a.finished == nil {
				definition := p.definitions[a.queued.DefinitionID]
				if !slices.Contains(notLaunched, definition.CheckID) {
					notLaunched = append(notLaunched, definition.CheckID)
				}
			}
		}
		if !slices.Equal(notLaunched, e.NotLaunchedCheckIDs) {
			return false
		}
		ids := slices.Clone(r.evidence)
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		if !slices.Equal(ids, e.EvidenceIDs) {
			return false
		}
		expectedUnpin := r.pin
		for _, id := range ids {
			if p.evidence[id].FailureGrade != "none" {
				expectedUnpin = uuid.UUID{}
			}
		}
		actualUnpin := uuid.UUID{}
		for _, d := range g.drafts {
			if d.Type == ledger.TypeBodyUnpin {
				u, _ := ledger.DecodeBodyUnpin(d.Payload)
				actualUnpin = u.PinID
			}
		}
		if actualUnpin != expectedUnpin {
			return false
		}
		r.ending = &ledger.ValidationRequestEnded{ValidationID: r.request.ValidationID, ExpectedVersion: r.version, Outcome: e.Outcome, Reason: e.Reason, EvidenceIDs: slices.Clone(e.EvidenceIDs), NotLaunchedCheckIDs: slices.Clone(e.NotLaunchedCheckIDs)}
		r.version++
		r.state, r.reason = e.Outcome, e.Reason
		return true
	}
	switch a := sub.Arguments.(type) {
	case ledger.ValidationDefineArguments:
		if _, exists := p.definitions[a.DefinitionID]; exists {
			return bad()
		}
		p.definitions[a.DefinitionID] = ledger.ValidationCheckDefined(a)
	case ledger.ValidationRequestArguments:
		q := a.Requested
		if p.requests[q.ValidationID] != nil || q.Origin.AgentID != origin.AgentID || q.Origin.ExecutionSessionID != origin.SessionID || q.Origin.ContextID != origin.ContextID {
			return bad()
		}
		if err := s.validationRequestSources(ctx, reads, q, g.first); err != nil {
			return validationProjection{}, err
		}
		for _, check := range q.RequiredChecks {
			d, ok := p.definitions[check.DefinitionID]
			if !ok || d.WorkspaceID != q.Subject.WorkspaceID || d.CheckID != check.CheckID || d.CheckSHA256 != check.CheckSHA256 || d.EnvironmentSHA256 != check.EnvironmentSHA256 || d.InventorySHA256 != check.InventorySHA256 || d.CheckPolicyHash != q.CheckPolicyHash || d.EnvironmentPolicyHash != q.EnvironmentPolicyHash {
				return bad()
			}
		}
		if q.Trigger.Kind == "hook" {
			key := validationHookKey{q.Trigger.HookID, q.Trigger.SourceSequence}
			if p.hooks[key] {
				return bad()
			}
			p.hooks[key] = true
		}
		incident := p.incidents[q.IncidentID]
		if q.Trigger.Kind == "reproduction" {
			if incident.version != q.IncidentVersion || incident.version == 0 {
				return bad()
			}
			incident.version++
		}
		r = &validationRequestState{request: q, command: g.command.CommandID, pin: a.PinID, sequence: g.first + 1, version: 1, state: "queued", visibility: "released", evidence: []uuid.UUID{}}
		if q.Subject.Kind == "generation" {
			r.visibility = "sealed"
		}
		seenAttempts, seenRuns := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
		for _, old := range p.requests {
			for _, oldAttempt := range old.attempts {
				seenAttempts[oldAttempt.queued.AttemptID], seenRuns[oldAttempt.queued.RunID] = true, true
			}
		}
		for _, attempt := range a.Attempts {
			if seenAttempts[attempt.AttemptID] || seenRuns[attempt.RunID] || attempt.BindingSHA256 != validationBinding(s.store.Colony(), q, attempt) {
				return bad()
			}
			seenAttempts[attempt.AttemptID], seenRuns[attempt.RunID] = true, true
			if q.Trigger.Kind == "reproduction" {
				incident.charged++
				if attempt.IncidentID != q.IncidentID || attempt.IncidentExecutionIndex != incident.charged {
					return bad()
				}
			}
			if err := s.validationSubjectSource(ctx, reads, attempt.Subject, q.Origin, g.first); err != nil {
				return validationProjection{}, err
			}
			r.attempts = append(r.attempts, validationAttempt{queued: attempt})
		}
		if q.Trigger.Kind == "reproduction" {
			p.incidents[q.IncidentID] = incident
		}
		p.requests[q.ValidationID] = r
	case ledger.ValidationLaunchArguments:
		attempt := find(a.AttemptID)
		if attempt == nil || r.state != "running" || r.ending != nil || attempt.started != nil || attempt.finished != nil || attempt.queued.RunID != a.RunID {
			return bad()
		}
		v := ledger.ValidationAttemptStarted(a)
		attempt.started = &v
	case ledger.ValidationFinishArguments:
		if !finish(a.AttemptFinished) {
			return bad()
		}
		attempt := find(a.AttemptFinished.AttemptID)
		e := a.Evidence
		if _, exists := p.evidence[e.EvidenceID]; exists {
			return bad()
		}
		if !sameScopedValue(e.Subject, attempt.queued.Subject) || e.DefinitionID != attempt.queued.DefinitionID || e.CheckSHA256 != attempt.queued.CheckSHA256 || e.EnvironmentSHA256 != attempt.queued.EnvironmentSHA256 || e.BindingSHA256 != attempt.queued.BindingSHA256 || e.ComparisonSHA256 != validationComparison(r.request, attempt.queued) || e.Canonical != (e.Subject.Kind == "canonical") {
			return bad()
		}
		var failed, passed int64
		for _, id := range e.AttemptIDs {
			var old *validationAttempt
			for _, batch := range p.requests {
				for i := range batch.attempts {
					if batch.attempts[i].queued.AttemptID == id && validationComparison(batch.request, batch.attempts[i].queued) == e.ComparisonSHA256 {
						old = &batch.attempts[i]
					}
				}
			}
			if old == nil || old.finished == nil {
				return bad()
			}
			if old.finished.Outcome == "failed" {
				failed++
			}
			if old.finished.Outcome == "passed" {
				passed++
			}
		}
		if e.FailureCount != failed || e.PassCount != passed {
			return bad()
		}
		if e.Canonical && failed > 0 {
			incident, exists := p.incidents[e.IncidentID]
			if !exists {
				incident = validationIncident{version: 1, charged: 1, evidence: e.EvidenceID}
			}
			p.incidents[e.IncidentID] = incident
		}
		if a.FailurePinID != (uuid.UUID{}) {
			refs := validationRefs(a.AttemptFinished)
			if attempt.started != nil {
				refs = validationRefs(*attempt.started, a.AttemptFinished)
			}
			for _, draft := range g.drafts {
				if draft.Type == ledger.TypeBodyPin && !slices.Equal(draft.BodyRefs, refs) {
					return bad()
				}
			}
		}
		if e.Adjacent != nil {
			if err := s.validationAdjacentSource(ctx, reads, e, g.first); err != nil {
				return validationProjection{}, err
			}
		}
		p.evidence[e.EvidenceID] = e
		r.evidence = append(r.evidence, e.EvidenceID)
	case ledger.ValidationChangeArguments:
		if r.ending != nil {
			return bad()
		}
		if sub.Operation == "validation.advance" {
			if r.state != "queued" {
				return bad()
			}
			r.state = "running"
		} else {
			r.state = "stopping"
		}
		r.reason, r.version = a.Reason, r.version+1
	case ledger.ValidationEndArguments:
		if !end(ledger.ValidationReconcileEnded{Outcome: a.Outcome, Reason: a.Reason, EvidenceIDs: a.EvidenceIDs, NotLaunchedCheckIDs: a.NotLaunchedCheckIDs}) {
			return bad()
		}
	case ledger.ValidationVisibilityArguments:
		if r.request.Subject.Kind != "generation" || a.AuthorizationSHA256 != r.request.Authorization.SourcePermissionsSHA256 || r.visibility == "audit_only_obsolete" && a.State != "audit_only_obsolete" {
			return bad()
		}
		for _, id := range a.AttemptIDs {
			if find(id) == nil {
				return bad()
			}
		}
		if a.State == "released" {
			if err := s.validationAcceptanceSource(ctx, reads, a.PredecessorAcceptanceSequence, a.PredecessorAcceptanceHash, r.request.Subject, g.first); err != nil {
				return validationProjection{}, err
			}
		}
		r.visibility, r.version = a.State, r.version+1
	case ledger.ValidationReconcileArguments:
		if a.AttemptFinished != nil && !finish(*a.AttemptFinished) {
			return bad()
		}
		if a.Changed != nil {
			if r.ending != nil {
				return bad()
			}
			for _, closed := range a.Changed.ClosedAttempts {
				attempt := find(closed.AttemptID)
				if attempt == nil || attempt.finished == nil || attempt.closed || attempt.finished.ProcessRunID != closed.ProcessRunID {
					return bad()
				}
				attempt.closed = true
			}
			r.state, r.reason, r.version = "stopping", a.Changed.Reason, r.version+1
		}
		if a.Ended != nil && !end(*a.Ended) {
			return bad()
		}
	case ledger.ValidationRefuseArguments:
		key := validationHookKey{a.HookID, a.SourceSequence}
		if p.hooks[key] {
			return bad()
		}
		if err := s.validationHookSource(ctx, reads, ledger.ValidationHookRefused(a), origin, g.first); err != nil {
			return validationProjection{}, err
		}
		p.hooks[key] = true
	default:
		return bad()
	}
	if r != nil && r.version != g.receipt.Version {
		return bad()
	}
	return p, nil
}

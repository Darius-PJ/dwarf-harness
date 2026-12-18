package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// PromotionPreparation is a copied leader result. A zero State.RequestID means
// there is no leader; a conflict has a terminal State and no Generation.
type PromotionPreparation struct {
	State      RequestState
	Generation ledger.GenerationDerived
	NoChange   bool
}

// PreparePromotion prepares only the live leader, never its waiting suffix.
func (s *Service) PreparePromotion(ctx context.Context, workspaceID uuid.UUID) (PromotionPreparation, error) {
	return s.prepareTrain(ctx, workspaceID, true)
}

// integrate retains the mechanical generation window for package tests.
func (s *Service) integrate(ctx context.Context, workspaceID uuid.UUID) error {
	_, err := s.prepareTrain(ctx, workspaceID, false)
	return err
}

func (s *Service) prepareTrain(ctx context.Context, workspaceID uuid.UUID, leaderOnly bool) (result PromotionPreparation, err error) {
	if err := s.start(); err != nil {
		return result, err
	}
	defer s.ops.Done()
	if !validID(workspaceID) {
		return result, ErrInvalid
	}
	release, err := s.lockTrain(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	defer release()
	var leader uuid.UUID
	defer func() {
		if leaderOnly && leader != (uuid.UUID{}) {
			s.mu.Lock()
			r := s.requests[leader]
			result.State = r.state
			if r.generation != nil {
				result.Generation = *r.generation
				result.NoChange = r.generation.Outcome == ledger.GenerationClean && r.generation.DerivedTree == r.generation.PredecessorTree
			}
			s.mu.Unlock()
		}
	}()
	for {
		s.mu.Lock()
		w := s.workspaces[workspaceID]
		train := slices.Clone(s.trains[workspaceID])
		if len(train) != 0 {
			leader = train[0]
		}
		err := s.usableLocked()
		if err == nil {
			if _, pending := s.intents[workspaceID]; pending {
				err = &UnavailableError{Reason: "finalization_pending"}
			}
		}
		if err == nil && s.recoveryPending[workspaceID] {
			err = &UnavailableError{Reason: "promotion_recovery_pending"}
		}
		s.mu.Unlock()
		if err != nil {
			return result, err
		}
		if err := s.integrationReady(ctx, w); err != nil {
			return result, err
		}
		if s.pool.profile == nil {
			return result, &UnavailableError{Reason: "no_capacity_profile"}
		}
		commit, tree, err := s.mainTip(ctx, w)
		if err != nil {
			return result, err
		}
		s.mu.Lock()
		witness := s.witnesses[workspaceID]
		matches := s.witnessMatches(workspaceID, int64(witness.sequence), commit, tree)
		s.mu.Unlock()
		if !matches {
			return result, &UnavailableError{Reason: "predecessor_not_current"}
		}
		var previousRequest, previousGeneration uuid.UUID
		restart := false
		window := s.pool.profile.GenerationWindow
		if leaderOnly {
			window = 1
		}
		for position, id := range train[:min(len(train), window)] {
			s.mu.Lock()
			r := s.requests[id]
			scratch := s.scratches[r.admission.ScratchID].Scratch
			s.mu.Unlock()
			g := r.generation
			if g == nil || g.PredecessorCommit != commit {
				derived, err := s.derive(ctx, w, scratch, r, previousRequest, previousGeneration, commit, tree)
				if err != nil {
					return result, err
				}
				if err := s.recordGeneration(ctx, w, r, &derived, position == 0); err != nil {
					return result, err
				}
				if leaderOnly {
					return result, nil
				}
				// Re-read the train and main after every acknowledged derivation.
				restart = true
				break
			}
			if g.Outcome == ledger.GenerationConflict {
				if position != 0 {
					return result, nil
				}
				if err := s.recordGeneration(ctx, w, r, nil, true); err != nil {
					return result, err
				}
				if leaderOnly {
					return result, nil
				}
				restart = true
				break
			}
			previousRequest, previousGeneration = id, g.GenerationID
			commit, tree = g.DerivedCommit, g.DerivedTree
		}
		if !restart {
			return result, nil
		}
	}
}

// lockTrain excludes all train mutations in one workspace, not admissions or
// other workspaces. Callers hold the release through the whole operation.
func (s *Service) lockTrain(ctx context.Context, workspaceID uuid.UUID) (func(), error) {
	for {
		s.mu.Lock()
		if err := s.usableLocked(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if _, ok := s.workspaces[workspaceID]; !ok {
			s.mu.Unlock()
			return nil, ErrUnknownWorkspace
		}
		waiting := s.integrating[workspaceID]
		if waiting == nil {
			s.integrating[workspaceID] = make(chan struct{})
			s.mu.Unlock()
			return func() {
				s.mu.Lock()
				close(s.integrating[workspaceID])
				delete(s.integrating, workspaceID)
				s.mu.Unlock()
			}, nil
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-waiting:
		}
	}
}

func (s *Service) integrationReady(ctx context.Context, w workspaceState) error {
	if s.git.unavailable != nil {
		return &UnavailableError{Reason: "git_unavailable", Detail: s.git.unavailable.Error()}
	}
	if w.inputsError != "" {
		return &UnavailableError{Reason: w.inputsError, Detail: w.inputsDetail}
	}
	if err := s.git.checkInputsVersion(w.inputs.GitVersion); err != nil {
		return err
	}
	return s.workspaceReady(ctx, w)
}

func (s *Service) mainTip(ctx context.Context, w workspaceState) (string, string, error) {
	var ids [2]string
	for i, kind := range []string{"commit", "tree"} {
		out, exit, err := s.git.repository(ctx, s.colony, w.CommonDir, nil, []int{0, 128}, "rev-parse", "--verify", "--end-of-options", "refs/heads/main^{"+kind+"}")
		if err != nil {
			return "", "", err
		}
		if exit != 0 {
			return "", "", ErrNoCanonical
		}
		ids[i] = strings.TrimSuffix(string(out), "\n")
		if !validOID(ids[i], oidLength(w.ObjectFormat)) {
			return "", "", fmt.Errorf("%w: invalid canonical object ID", ErrGit)
		}
	}
	return ids[0], ids[1], nil
}

func (s *Service) derive(ctx context.Context, w workspaceState, scratch Scratch, r requestState, previousRequest, previousGeneration uuid.UUID, commit, tree string) (ledger.GenerationDerived, error) {
	s.mu.Lock()
	id := s.deps.newID()
	s.mu.Unlock()
	g := ledger.GenerationDerived{GenerationID: id, RequestID: r.admission.RequestID, PredecessorRequestID: previousRequest, PredecessorGenerationID: previousGeneration, PredecessorCommit: commit, PredecessorTree: tree, InputsRevision: w.Revision, IntegrationRules: "integration-rules/1"}
	if previousRequest == (uuid.UUID{}) {
		s.mu.Lock()
		g.PredecessorWitnessSeq = int64(s.witnesses[w.ID].sequence)
		s.mu.Unlock()
	}
	if r.generation != nil {
		g.Supersedes = r.generation.GenerationID
	}
	cs := s.captureScratch(w, scratch)
	merged, err := s.engine.mergeTrees(ctx, cs, r.admission.DeltaBaseTree, tree, r.admission.SealedTree)
	if err != nil {
		return g, err
	}
	if merged.Cause == "" {
		g.Outcome, g.DerivedTree = ledger.GenerationClean, merged.Tree
		g.DerivedCommit, err = s.engine.integrationCommit(ctx, cs, merged.Tree, commit, r.admission.RequestID, id)
		if err != nil {
			return g, err
		}
		err = s.git.createGenerationRef(ctx, s.colony, w.inputs, id, g.DerivedCommit)
		return g, err
	}
	body, digest, err := conflictReport(merged.Cause, merged.Paths)
	if err != nil {
		return g, err
	}
	published, _, err := s.store.PublishBody(ctx, bytes.NewReader(body))
	if err != nil {
		return g, err
	}
	if published != ledger.Digest(digest) {
		return g, fmt.Errorf("%w: published conflict digest differs", ErrInvalid)
	}
	g.Outcome, g.ConflictSHA256 = ledger.GenerationConflict, published
	s.mu.Lock()
	g.ReportPinID = s.deps.newID()
	s.mu.Unlock()
	return g, nil
}

func pinDraft(pin uuid.UUID, digest ledger.Digest, contextID uuid.UUID) (ledger.Draft, error) {
	payload, err := (ledger.BodyPin{PinID: pin}).Encode()
	return ledger.Draft{Type: ledger.TypeBodyPin, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: contextID, BodyRefs: []ledger.Digest{digest}, Payload: payload}, err
}

func unpinDraft(pin, contextID uuid.UUID) (ledger.Draft, error) {
	payload, err := (ledger.BodyUnpin{PinID: pin}).Encode()
	return ledger.Draft{Type: ledger.TypeBodyUnpin, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: contextID, Payload: payload}, err
}

func (s *Service) endingDrafts(r requestState, outcome string, actor ledger.Actor, contextID, generation uuid.UUID) ([]ledger.Draft, []uuid.UUID, error) {
	return s.failureDrafts(r, ledger.PromotionFailed{RequestID: r.admission.RequestID, Outcome: outcome, GenerationID: generation}, actor, contextID)
}

func (s *Service) failureDrafts(r requestState, first ledger.PromotionFailed, actor ledger.Actor, contextID uuid.UUID) ([]ledger.Draft, []uuid.UUID, error) {
	ended := []uuid.UUID{r.admission.RequestID}
	for _, id := range s.trains[r.admission.WorkspaceID] {
		a := s.requests[id].admission
		if a.LineageID == r.admission.LineageID && a.Checkpoint > r.admission.Checkpoint {
			ended = append(ended, id)
		}
	}
	var drafts []ledger.Draft
	for i, id := range ended {
		p := first
		endingActor, endingContext := actor, contextID
		if i != 0 {
			p = ledger.PromotionFailed{RequestID: id, Outcome: ledger.FailedDependencyFailed, FailedRequestID: r.admission.RequestID}
			endingActor, endingContext = ledger.ActorCore, s.requests[id].admission.ContextID
		}
		payload, err := p.Encode()
		if err != nil {
			return nil, nil, err
		}
		drafts = append(drafts, ledger.Draft{Type: ledger.TypePromotionFailed, TypeVersion: 1, Actor: endingActor, ContextID: endingContext, Payload: payload})
	}
	for _, id := range ended {
		p := s.requests[id].admission
		d, err := unpinDraft(p.PinID, p.ContextID)
		if err != nil {
			return nil, nil, err
		}
		drafts = append(drafts, d)
	}
	return drafts, ended, nil
}

func (s *Service) recordGeneration(ctx context.Context, w workspaceState, r requestState, derived *ledger.GenerationDerived, leading bool) (err error) {
	defer func() {
		if err != nil && !errors.Is(err, ErrPoisoned) && derived != nil && derived.Outcome == ledger.GenerationClean {
			if cleanupErr := s.git.deleteGenerationRef(context.WithoutCancel(ctx), s.colony, w.inputs, derived.GenerationID, derived.DerivedCommit); cleanupErr != nil {
				err = fmt.Errorf("%w; generation release: %v", err, cleanupErr)
			}
		}
	}()
	var drafts []ledger.Draft
	g := r.generation
	if derived != nil {
		g = derived
		payload, e := g.Encode()
		if e != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, e)
		}
		d := ledger.Draft{Type: ledger.TypeGenerationDerived, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: r.admission.ContextID, Payload: payload}
		if g.Outcome == ledger.GenerationConflict {
			d.BodyRefs = []ledger.Digest{g.ConflictSHA256}
		}
		drafts = append(drafts, d)
		if g.Outcome == ledger.GenerationConflict {
			pin, e := pinDraft(g.ReportPinID, g.ConflictSHA256, r.admission.ContextID)
			if e != nil {
				return e
			}
			drafts = append(drafts, pin)
		}
		if r.generation != nil && r.generation.ReportPinID != (uuid.UUID{}) {
			unpin, e := unpinDraft(r.generation.ReportPinID, r.admission.ContextID)
			if e != nil {
				return e
			}
			drafts = append(drafts, unpin)
		}
	}
	if s.deps.beforeAppend != nil {
		s.deps.beforeAppend()
	}
	s.mu.Lock()
	var ended []uuid.UUID
	if leading && g.Outcome == ledger.GenerationConflict {
		endings, ids, e := s.endingDrafts(r, ledger.FailedConflict, ledger.ActorCore, r.admission.ContextID, g.GenerationID)
		if e != nil {
			s.mu.Unlock()
			return e
		}
		drafts, ended = append(drafts, endings...), ids
	}
	before := s.retainedRefs(w.ID)
	err = s.appendLocked(ctx, drafts, nil)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	for _, id := range ended {
		s.pool.freeSlot(s.scratches[s.requests[id].admission.ScratchID].Dir)
	}
	after := s.retainedRefs(w.ID)
	s.mu.Unlock()
	for ref, retained := range before {
		if _, keep := after[ref]; !keep {
			// Failed post-acknowledgement releases belong to Open, not rollback.
			_, _, _ = s.git.repository(context.WithoutCancel(ctx), s.colony, w.CommonDir, nil, []int{0}, "update-ref", "-d", "--end-of-options", ref, retained.object)
		}
	}
	return nil
}

type retainedRef struct{ object, missing string }

// retainedRefs is a projection query, not a second ownership index. Hold mu.
func (s *Service) retainedRefs(workspaceID uuid.UUID) map[string]retainedRef {
	refs := make(map[string]retainedRef)
	retainAdmission := func(a ledger.PromotionAdmitted) {
		refs["refs/dwarf-harness/captures/"+a.CaptureID.String()] = retainedRef{a.SealedTree, "capture_missing " + a.RequestID.String()}
		if id := a.ScratchObservationID; id != (uuid.UUID{}) {
			observation := s.observations[id]
			refs["refs/dwarf-harness/scratch-commits/"+id.String()] = retainedRef{observation.record.ScratchCommit, "observation_missing " + id.String()}
		}
		for _, id := range a.MergeBackIDs {
			refs["refs/dwarf-harness/scratch-commits/"+id.String()] = retainedRef{s.mergeBacks[id].record.TargetCommit, "merge_back_missing " + id.String()}
		}
	}
	for _, id := range s.trains[workspaceID] {
		r := s.requests[id]
		a := r.admission
		retainAdmission(a)
		if a.ParentRequestID != (uuid.UUID{}) {
			retainAdmission(s.requests[a.ParentRequestID].admission)
		}
		if r.generation != nil && r.generation.Outcome == ledger.GenerationClean {
			g := r.generation
			refs["refs/dwarf-harness/generations/"+g.GenerationID.String()] = retainedRef{g.DerivedCommit, "generation_missing " + g.GenerationID.String()}
		}
	}
	// Open parents retain all their observations, including each open child's
	// fork. A parent cannot close while such a child remains open.
	for id := range s.openScratches {
		scratch := s.scratches[id]
		if scratch.WorkspaceID != workspaceID {
			continue
		}
		if head, ok := s.requests[scratch.head]; ok && head.ending != ledger.TypePromotionFailed {
			retainAdmission(head.admission)
		}
		if represented, ok := s.requests[scratch.representedRequest]; ok {
			retainAdmission(represented.admission)
		}
		for _, observationID := range scratch.observationIDs {
			observation := s.observations[observationID]
			refs["refs/dwarf-harness/scratch-commits/"+observationID.String()] = retainedRef{observation.record.ScratchCommit, "observation_missing " + observationID.String()}
		}
	}
	for id, attempt := range s.mergeBacks {
		p := attempt.record
		if p.WorkspaceID != workspaceID || p.Outcome == ledger.MergeBackConflict {
			continue
		}
		if attempt.pending() || !s.scratches[p.ParentScratchID].closed {
			refs["refs/dwarf-harness/scratch-commits/"+id.String()] = retainedRef{p.TargetCommit, "merge_back_missing " + id.String()}
		}
	}
	return refs
}

// Open lists each namespace once. Never overwrite a retained ref that differs;
// every removal and restoration uses CAS and writes no ledger record.
func (s *Service) sweepRequestRefs(ctx context.Context, w workspaceState, report *Reconciliation) {
	retained := s.retainedRefs(w.ID)
	for _, prefix := range []string{"refs/dwarf-harness/captures/", "refs/dwarf-harness/generations/", "refs/dwarf-harness/scratch-commits/"} {
		refs, err := s.listRefs(ctx, w, prefix)
		if err != nil {
			report.Pending = append(report.Pending, fmt.Sprintf("%s: %v", prefix, err))
			continue
		}
		for ref, object := range refs {
			if _, keep := retained[ref]; keep {
				continue
			}
			if _, _, err := s.git.repository(ctx, s.colony, w.CommonDir, nil, []int{0}, "update-ref", "-d", "--end-of-options", ref, object); err != nil {
				report.Pending = append(report.Pending, fmt.Sprintf("%s: %v", ref, err))
			}
		}
		for ref, want := range retained {
			if !strings.HasPrefix(ref, prefix) || refs[ref] == want.object {
				continue
			}
			if refs[ref] != "" {
				report.Pending = append(report.Pending, want.missing+": ref differs from recorded object")
				continue
			}
			if err := s.git.createRef(ctx, s.colony, w.CommonDir, ref, want.object); err != nil {
				report.Pending = append(report.Pending, fmt.Sprintf("%s: %v", want.missing, err))
			}
		}
	}
}

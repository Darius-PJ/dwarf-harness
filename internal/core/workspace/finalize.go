package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
)

type mainUpdateState uint8

const (
	mainUpdateRefused mainUpdateState = iota
	mainUpdateMoved
	mainUpdateThird
)

// canonicalPreflight is repeated before the intent and inside the guarded CAS.
func (s *Service) canonicalPreflight(ctx context.Context, w workspaceState, old, target, targetTree string) error {
	n := oidLength(w.ObjectFormat)
	if !validOID(old, n) || !validOID(target, n) || !validOID(targetTree, n) {
		return ErrInvalid
	}
	backend, _, err := s.git.repository(ctx, s.colony, w.CommonDir, nil, []int{0}, "rev-parse", "--show-ref-format")
	if err != nil {
		return err
	}
	if string(backend) != "files\n" {
		return &UnavailableError{Reason: "ref_backend_unavailable"}
	}
	_, exit, err := s.git.repository(ctx, s.colony, w.CommonDir, nil, []int{0, 1}, "symbolic-ref", "-q", "--end-of-options", "refs/heads/main")
	if err != nil {
		return err
	}
	if exit != 1 {
		return fmt.Errorf("%w: canonical main is symbolic", ErrGit)
	}
	entries, err := s.git.listWorktrees(ctx, s.colony, w.CommonDir, n)
	if err != nil {
		return err
	}
	if err := canonicalNotCheckedOut(entries); err != nil {
		return err
	}
	for _, check := range []struct{ suffix, want string }{{"^{commit}", target}, {"^{tree}", targetTree}, {"^1", old}, {"^2", ""}} {
		got, err := s.git.readRef(ctx, s.colony, w.CommonDir, target+check.suffix, n)
		if err != nil {
			return err
		}
		if got != check.want {
			return fmt.Errorf("%w: canonical target %s differs", ErrGit, check.suffix)
		}
	}
	return nil
}

// guardedMainUpdate is record-free and has no product caller. Its caller holds
// lockTrain. A moved ref is only an observed effect, never durable acceptance.
func (s *Service) guardedMainUpdate(ctx context.Context, w workspaceState, old, target, targetTree string) (mainUpdateState, error) {
	if err := s.canonicalPreflight(ctx, w, old, target, targetTree); err != nil {
		return mainUpdateRefused, err
	}
	n := oidLength(w.ObjectFormat)
	// Any exit, including cancellation or a lost acknowledgement, must be
	// classified by the ref. Never retry, roll back or delete another lock.
	_, _, _ = s.git.repository(ctx, s.colony, w.CommonDir, nil, []int{0}, "update-ref", "--no-deref", "--end-of-options", "refs/heads/main", target, old)
	actual, err := s.git.readRef(context.WithoutCancel(ctx), s.colony, w.CommonDir, "refs/heads/main", n)
	if err != nil {
		return mainUpdateThird, err
	}
	switch actual {
	case target:
		return mainUpdateMoved, nil
	case old:
		return mainUpdateRefused, nil
	default:
		return mainUpdateThird, nil
	}
}

// hardenCanonicalStorage completes Git's file flushes with directory flushes,
// then checks the effect again. It never repairs or rolls back a moved ref.
func (s *Service) hardenCanonicalStorage(ctx context.Context, w workspaceState, target, targetTree string) error {
	objects := filepath.Join(w.CommonDir, "objects")
	refs := filepath.Join(w.CommonDir, "refs")
	heads := filepath.Join(refs, "heads")
	// Validate ancestors before listing or opening their children. This is not
	// OS containment: C10 fences hostile same-user replacements between calls.
	for _, path := range []string{w.CommonDir, objects, refs, heads} {
		if err := canonicalDirectory(path); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(objects)
	if err != nil {
		return err
	}
	var paths []string
	for _, entry := range entries {
		name := entry.Name()
		if (len(name) == 2 && strings.Trim(name, "0123456789abcdef") == "") || name == "pack" {
			paths = append(paths, filepath.Join(objects, name))
		}
	}
	paths = append(paths, objects, heads, refs, w.CommonDir)
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := canonicalDirectory(path); err != nil {
			return err
		}
		if err := durable.SyncDir(path); err != nil {
			return err
		}
	}
	commit, tree, err := s.mainTip(ctx, w)
	if err != nil {
		return err
	}
	if commit != target || tree != targetTree {
		return fmt.Errorf("%w: canonical effect changed during durability", ErrGit)
	}
	return nil
}

func canonicalDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return fmt.Errorf("%w: canonical storage is not a real directory: %s", ErrGit, path)
	}
	return nil
}

type acceptedWitness struct {
	sequence uint64
	record   ledger.PromotionAccepted
}

// witnessMatches is record-only; absence retains F2-06's observed-main rule.
// Call under s.mu. F2-08 is frozen (D123).
func (s *Service) witnessMatches(workspaceID uuid.UUID, seq int64, commit, tree string) bool {
	w, exists := s.witnesses[workspaceID]
	if !exists {
		return seq == 0
	}
	return seq > 0 && uint64(seq) == w.sequence && commit == w.record.AcceptedCommit && tree == w.record.AcceptedTree
}

func (s *Service) finalizationCandidate(id, generationID uuid.UUID) (requestState, error) {
	r, exists := s.requests[id]
	if !exists {
		return r, ErrInvalid
	}
	a := r.admission
	if _, pending := s.intents[a.WorkspaceID]; pending {
		return r, &UnavailableError{Reason: "finalization_pending"}
	}
	if s.recoveryPending[a.WorkspaceID] {
		return r, &UnavailableError{Reason: "promotion_recovery_pending"}
	}
	if r.ending != "" {
		return r, nil
	}
	scratch := s.scratches[a.ScratchID]
	if scratch.closed || scratch.ParentScratchID != (uuid.UUID{}) {
		return r, ErrNoScratch
	}
	train := s.trains[a.WorkspaceID]
	if len(train) == 0 || train[0] != id {
		return r, &UnavailableError{Reason: "request_not_leading"}
	}
	g := r.generation
	if g == nil || g.Outcome != ledger.GenerationClean || (generationID != (uuid.UUID{}) && generationID != g.GenerationID) {
		return r, &UnavailableError{Reason: "generation_not_current"}
	}
	if parent := a.ParentRequestID; parent != (uuid.UUID{}) && !s.requests[parent].successful() {
		return r, &UnavailableError{Reason: "parent_not_accepted"}
	}
	witness := s.witnesses[a.WorkspaceID]
	if !s.witnessMatches(a.WorkspaceID, int64(witness.sequence), g.PredecessorCommit, g.PredecessorTree) ||
		(g.PredecessorRequestID != (uuid.UUID{}) && (witness.record.RequestID != g.PredecessorRequestID || witness.record.GenerationID != g.PredecessorGenerationID)) {
		return r, &UnavailableError{Reason: "predecessor_not_accepted"}
	}
	return r, nil
}

func (s *Service) finalizeStep(step string) {
	if s.deps.beforeFinalizeStep != nil {
		s.deps.beforeFinalizeStep(step)
	}
}

// finalize and noChange are mechanical, package-test-only entry points until C4.
func (s *Service) finalize(ctx context.Context, requestID, generationID uuid.UUID) (RequestState, error) {
	if !validID(generationID) {
		return RequestState{}, ErrInvalid
	}
	return s.finalizeRequest(ctx, requestID, generationID, false, nil)
}

func (s *Service) noChange(ctx context.Context, requestID uuid.UUID) (RequestState, error) {
	return s.finalizeRequest(ctx, requestID, uuid.UUID{}, true, nil)
}

// CompletePromotion consumes durable validation facts for a native leader. A
// zero validation ID permits only the existing equal-tree no-change path.
func (s *Service) CompletePromotion(ctx context.Context, requestID, generationID, validationID uuid.UUID, requestedSequence uint64) (RequestState, error) {
	if !validID(requestID) || !validID(generationID) || validationID != (uuid.UUID{}) && (!validID(validationID) || requestedSequence == 0) {
		return RequestState{}, ErrInvalid
	}
	return s.finalizeRequest(ctx, requestID, generationID, validationID == (uuid.UUID{}), &promotionCompletion{validationID, requestedSequence})
}

type promotionCompletion struct {
	validationID      uuid.UUID
	requestedSequence uint64
}

func (s *Service) finalizeRequest(ctx context.Context, requestID, generationID uuid.UUID, onlyNoChange bool, completion *promotionCompletion) (state RequestState, err error) {
	if err := s.start(); err != nil {
		return state, err
	}
	defer s.ops.Done()
	s.mu.Lock()
	r, exists := s.requests[requestID]
	commonDir := s.workspaces[r.admission.WorkspaceID].CommonDir
	s.mu.Unlock()
	if !exists || (completion != nil) != r.native {
		return state, ErrInvalid
	}
	unlock, err := s.lockTrain(ctx, r.admission.WorkspaceID)
	if err != nil {
		return r.state, err
	}
	var released map[string]retainedRef
	// The terminal acknowledgement precedes the slot, blocker and train release;
	// recorded-object ref releases happen after the train lock is dropped.
	defer func() {
		unlock()
		for ref, retained := range released {
			_, _, _ = s.git.repository(context.WithoutCancel(ctx), s.colony, commonDir, nil, []int{0}, "update-ref", "-d", "--end-of-options", ref, retained.object)
		}
	}()
	s.mu.Lock()
	r, err = s.finalizationCandidate(requestID, generationID)
	w := s.workspaces[r.admission.WorkspaceID]
	witness := s.witnesses[w.ID]
	s.mu.Unlock()
	if err != nil || r.ending != "" {
		return r.state, err
	}
	defer func() {
		s.mu.Lock()
		state = s.requests[requestID].state
		s.mu.Unlock()
	}()
	s.finalizeStep("preflight")
	if err := s.integrationReady(ctx, w); err != nil {
		return r.state, err
	}
	g := *r.generation
	commit, tree, err := s.mainTip(ctx, w)
	if err != nil {
		return r.state, err
	}
	if commit != g.PredecessorCommit || tree != g.PredecessorTree {
		return r.state, &UnavailableError{Reason: "predecessor_not_current"}
	}
	if g.DerivedTree == tree {
		released, err = s.noChangeLocked(ctx, w, r, witness, completion)
		return r.state, err
	}
	if onlyNoChange {
		return r.state, &UnavailableError{Reason: "not_no_change"}
	}
	if err := s.canonicalPreflight(ctx, w, commit, g.DerivedCommit, g.DerivedTree); err != nil {
		return r.state, err
	}
	paths, err := s.scratchPaths(ctx, w, tree, g.DerivedTree)
	if err != nil {
		return r.state, err
	}
	s.mu.Lock()
	intentID := s.deps.newID()
	s.mu.Unlock()
	intent := ledger.FinalizationIntended{IntentID: intentID, RequestID: requestID, GenerationID: g.GenerationID, PredecessorWitnessSeq: int64(witness.sequence), PredecessorCommit: commit, PredecessorTree: tree, TargetCommit: g.DerivedCommit, TargetTree: g.DerivedTree, FinalizationRules: "finalization-rules/1"}
	accepted := ledger.PromotionAccepted{IntentID: intentID, RequestID: requestID, GenerationID: g.GenerationID, PredecessorWitnessSeq: intent.PredecessorWitnessSeq, PredecessorCommit: commit, PredecessorTree: tree, AcceptedCommit: g.DerivedCommit, AcceptedTree: g.DerivedTree, ChangedPaths: paths}
	payload, err := accepted.Encode()
	if err != nil {
		return r.state, err
	}
	unpin, err := unpinDraft(r.admission.PinID, r.admission.ContextID)
	if err != nil {
		return r.state, err
	}
	drafts := []ledger.Draft{{Type: ledger.TypePromotionAccepted, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: r.admission.ContextID, Payload: payload}, unpin}
	// The same bounded encoder measures record framing and the complete commit.
	if err := preflightObservation(s.store.Colony(), intentID, drafts); err != nil {
		return r.state, err
	}
	s.finalizeStep("intent")
	s.mu.Lock()
	intent.ActivationRecordHash, err = s.guardActivationIntentLocked(w.ID)
	if err == nil && completion != nil {
		var ended bool
		intent.ValidationWitness, released, ended, err = s.promotionGateLocked(ctx, w, r, *completion, intent.ActivationRecordHash)
		if ended || err != nil {
			s.mu.Unlock()
			return r.state, err
		}
	}
	if err == nil {
		payload, err = intent.Encode()
	}
	if err == nil {
		err = s.appendLocked(ctx, []ledger.Draft{{Type: ledger.TypeFinalizationIntended, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: r.admission.ContextID, Payload: payload}}, nil)
	}
	s.mu.Unlock()
	if err != nil {
		return r.state, err
	}
	s.finalizeStep("cas")
	effect, effectErr := s.guardedMainUpdate(ctx, w, commit, g.DerivedCommit, g.DerivedTree)
	if effectErr != nil || effect == mainUpdateThird {
		pending := &UnavailableError{Reason: "finalization_pending"}
		if effectErr != nil {
			pending.Detail = effectErr.Error()
		}
		return r.state, pending
	}
	if effect == mainUpdateRefused {
		// Include any successor admitted during the CAS in the same ending.
		s.mu.Lock()
		drafts, ended, e := s.endingDrafts(s.requests[requestID], ledger.FailedInterrupted, ledger.ActorCore, r.admission.ContextID, uuid.UUID{})
		if e == nil {
			released, e = s.finishFinalizationLocked(ctx, w.ID, drafts, ended)
		}
		s.mu.Unlock()
		if e == nil {
			s.finalizeStep("release")
		}
		return r.state, e
	} else {
		s.finalizeStep("durability")
		if err := s.hardenCanonicalStorage(ctx, w, g.DerivedCommit, g.DerivedTree); err != nil {
			return r.state, &UnavailableError{Reason: "finalization_pending", Detail: err.Error()}
		}
		s.finalizeStep("acceptance")
	}
	released, err = s.finishFinalization(ctx, w.ID, drafts, []uuid.UUID{requestID})
	return r.state, err
}

func (s *Service) noChangeLocked(ctx context.Context, w workspaceState, r requestState, witness acceptedWitness, completion *promotionCompletion) (map[string]retainedRef, error) {
	s.finalizeStep("no_change")
	g := r.generation
	p := ledger.PromotionNoChange{RequestID: r.admission.RequestID, GenerationID: g.GenerationID, PredecessorWitnessSeq: int64(witness.sequence), PredecessorCommit: g.PredecessorCommit, PredecessorTree: g.PredecessorTree}
	payload, err := p.Encode()
	if err != nil {
		return nil, err
	}
	unpin, err := unpinDraft(r.admission.PinID, r.admission.ContextID)
	if err != nil {
		return nil, err
	}
	drafts := []ledger.Draft{{Type: ledger.TypePromotionNoChange, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: r.admission.ContextID, Payload: payload}, unpin}
	if completion == nil || completion.validationID == (uuid.UUID{}) {
		return s.finishFinalization(ctx, r.admission.WorkspaceID, drafts, []uuid.UUID{r.admission.RequestID})
	}
	// Even an equal tree cannot ignore a nonzero run supplied by its caller.
	s.mu.Lock()
	activation, err := s.guardActivationIntentLocked(w.ID)
	var released map[string]retainedRef
	var ended bool
	if err == nil {
		_, released, ended, err = s.promotionGateLocked(ctx, w, r, *completion, activation)
	}
	if err == nil && !ended {
		released, err = s.finishFinalizationLocked(ctx, w.ID, drafts, []uuid.UUID{r.admission.RequestID})
	}
	s.mu.Unlock()
	if err == nil {
		s.finalizeStep("release")
	}
	return released, err
}

func (s *Service) finishFinalization(ctx context.Context, workspaceID uuid.UUID, drafts []ledger.Draft, ended []uuid.UUID) (map[string]retainedRef, error) {
	s.mu.Lock()
	released, err := s.finishFinalizationLocked(ctx, workspaceID, drafts, ended)
	s.mu.Unlock()
	if err == nil {
		s.finalizeStep("release")
	}
	return released, err
}

func (s *Service) finishFinalizationLocked(ctx context.Context, workspaceID uuid.UUID, drafts []ledger.Draft, ended []uuid.UUID) (map[string]retainedRef, error) {
	before := s.retainedRefs(workspaceID)
	if err := s.appendLocked(ctx, drafts, nil); err != nil {
		return nil, err
	}
	for _, id := range ended {
		s.pool.freeSlot(s.scratches[s.requests[id].admission.ScratchID].Dir)
	}
	after := s.retainedRefs(workspaceID)
	for ref := range after {
		delete(before, ref)
	}
	return before, nil
}

// A completed Wait supplies the process state even for a killed/nonzero exit.
// Pid comes from that state, never a separately asserted PID or a liveness poll.
type waitedWriter struct{ State *os.ProcessState }

// Exactly one proof form is supplied by the host that owned all known writers.
// This is cooperative C2 ownership, not C10 fencing of unknown descendants.
type writerQuiescence struct {
	WorkspaceID    uuid.UUID
	DrainedService *Service
	PriorCore      *waitedWriter
	PriorGit       []waitedWriter
}

func (s *Service) writersQuiescent(workspaceID uuid.UUID, writers *writerQuiescence) bool {
	if writers == nil || writers.WorkspaceID != workspaceID {
		return false
	}
	if prior := writers.DrainedService; prior != nil {
		if prior == s || writers.PriorCore != nil || len(writers.PriorGit) != 0 ||
			prior.store.Colony() != s.store.Colony() {
			return false
		}
		select {
		case <-prior.closeDone:
			old, exists := prior.workspaces[workspaceID]
			return exists && old.CommonDir == s.workspaces[workspaceID].CommonDir
		default:
			return false
		}
	}
	if writers.PriorCore == nil || writers.PriorCore.State == nil || writers.PriorCore.State.Pid() <= 0 {
		return false
	}
	for _, writer := range writers.PriorGit {
		if writer.State == nil || writer.State.Pid() <= 0 {
			return false
		}
	}
	return true
}

type promotionRecovery struct {
	Interrupted, Accepted int
	Pending               string
	IntentID              uuid.UUID
}

// PromotionRecoveryResult names every request ended by this recovery call,
// including failed dependents. PendingRequestID identifies retained work.
type PromotionRecoveryResult struct {
	Ended            []RequestState
	PendingRequestID uuid.UUID
	Pending          string
	IntentID         uuid.UUID
}

// ReconcilePromotions uses only Open's private native writer-fence certificate.
// It never executes validation or issues a canonical compare-and-swap.
func (s *Service) ReconcilePromotions(ctx context.Context, workspaceID uuid.UUID) (result PromotionRecoveryResult, err error) {
	_, err = s.reconcilePromotionPhase(ctx, workspaceID, nil, &result)
	return result, err
}

// reconcilePromotions is bookkeeping, never execution restart. Open supplies
// the pre-intent work set; an unresolved intent can be revisited after a missing
// prerequisite is restored. A completed phase without an intent does nothing.
func (s *Service) reconcilePromotions(ctx context.Context, workspaceID uuid.UUID, writers *writerQuiescence) (promotionRecovery, error) {
	return s.reconcilePromotionPhase(ctx, workspaceID, writers, nil)
}

func (s *Service) reconcilePromotionPhase(ctx context.Context, workspaceID uuid.UUID, writers *writerQuiescence, report *PromotionRecoveryResult) (result promotionRecovery, err error) {
	if err := s.start(); err != nil {
		return result, err
	}
	defer s.ops.Done()
	if !validID(workspaceID) {
		return result, ErrInvalid
	}
	unlock, err := s.lockTrain(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	s.mu.Lock()
	w := s.workspaces[workspaceID]
	w.revisions = cloneRevisions(w.revisions)
	phase := s.recoveryPending[workspaceID]
	intent, hasIntent := s.intents[workspaceID]
	before := append([]uuid.UUID(nil), s.trains[workspaceID]...)
	certified := s.promotionFence != nil
	s.mu.Unlock()
	released := make(map[string]retainedRef)
	defer func() {
		if report != nil {
			s.mu.Lock()
			for _, id := range before {
				r := s.requests[id]
				if r.ending != "" {
					report.Ended = append(report.Ended, r.state)
				}
			}
			report.Pending, report.IntentID = result.Pending, result.IntentID
			if result.Pending != "" {
				if hasIntent {
					report.PendingRequestID = intent.RequestID
				} else if len(before) != 0 {
					report.PendingRequestID = before[0]
				}
			}
			s.mu.Unlock()
		}
		unlock()
		for ref, retained := range released {
			_, _, _ = s.git.repository(context.WithoutCancel(ctx), s.colony, w.CommonDir, nil, []int{0}, "update-ref", "-d", "--end-of-options", ref, retained.object)
		}
	}()
	if !phase && !hasIntent {
		return result, nil
	}
	var pending error
	if hasIntent {
		result.IntentID = intent.IntentID
		s.mu.Lock()
		proven := certified
		if report == nil && !s.requests[intent.RequestID].native {
			proven = s.writersQuiescent(workspaceID, writers)
		}
		s.mu.Unlock()
		if !proven {
			pending = &UnavailableError{Reason: "writer_unfenced"}
		} else {
			var refs map[string]retainedRef
			var accepted bool
			refs, accepted, pending = s.reconcileIntent(ctx, w, intent)
			if pending == nil {
				for ref, retained := range refs {
					released[ref] = retained
				}
				if accepted {
					result.Accepted++
				} else {
					result.Interrupted++
				}
				result.IntentID = uuid.UUID{}
			}
		}
		if pending != nil {
			result.Pending = "finalization_pending"
			var unavailable *UnavailableError
			if errors.As(pending, &unavailable) {
				result.Pending = unavailable.Reason
			}
		}
	}
	if phase {
		for {
			s.mu.Lock()
			if err := s.usableLocked(); err != nil {
				s.mu.Unlock()
				return result, err
			}
			var next requestState
			for _, id := range s.trains[workspaceID] {
				if hasIntent && id == intent.RequestID {
					continue
				}
				next = s.requests[id]
				break
			}
			if next.admission.RequestID == (uuid.UUID{}) {
				delete(s.recoveryPending, workspaceID)
				s.mu.Unlock()
				break
			}
			drafts, ended, err := s.endingDrafts(next, ledger.FailedInterrupted, ledger.ActorCore, next.admission.ContextID, uuid.UUID{})
			var refs map[string]retainedRef
			if err == nil {
				refs, err = s.finishFinalizationLocked(ctx, workspaceID, drafts, ended)
			}
			s.mu.Unlock()
			if err != nil {
				return result, err
			}
			for ref, retained := range refs {
				released[ref] = retained
			}
			result.Interrupted++
		}
	}
	return result, pending
}

func (s *Service) reconcileIntent(ctx context.Context, w workspaceState, intent ledger.FinalizationIntended) (map[string]retainedRef, bool, error) {
	s.mu.Lock()
	r := s.requests[intent.RequestID]
	s.mu.Unlock()
	if !r.native {
		if err := s.integrationReady(ctx, w); err != nil {
			return nil, false, err
		}
	}
	if err := s.canonicalPreflight(ctx, w, intent.PredecessorCommit, intent.TargetCommit, intent.TargetTree); err != nil {
		return nil, false, err
	}
	commit, tree, err := s.mainTip(ctx, w)
	if err != nil {
		return nil, false, err
	}
	switch {
	case commit == intent.PredecessorCommit && tree == intent.PredecessorTree:
		s.mu.Lock()
		drafts, ended, err := s.endingDrafts(r, ledger.FailedInterrupted, ledger.ActorCore, r.admission.ContextID, uuid.UUID{})
		var refs map[string]retainedRef
		if err == nil {
			refs, err = s.finishFinalizationLocked(ctx, w.ID, drafts, ended)
		}
		s.mu.Unlock()
		return refs, false, err
	case commit == intent.TargetCommit && tree == intent.TargetTree:
		if r.native {
			if err := s.recoverPromotionProof(ctx, w, r, intent); err != nil {
				return nil, false, err
			}
		}
		s.finalizeStep("durability")
		if err := s.hardenCanonicalStorage(ctx, w, intent.TargetCommit, intent.TargetTree); err != nil {
			return nil, false, err
		}
		paths, err := s.scratchPaths(ctx, w, intent.PredecessorTree, intent.TargetTree)
		if err != nil {
			return nil, false, err
		}
		p := ledger.PromotionAccepted{IntentID: intent.IntentID, RequestID: intent.RequestID, GenerationID: intent.GenerationID, PredecessorWitnessSeq: intent.PredecessorWitnessSeq, PredecessorCommit: intent.PredecessorCommit, PredecessorTree: intent.PredecessorTree, AcceptedCommit: intent.TargetCommit, AcceptedTree: intent.TargetTree, ChangedPaths: paths}
		payload, err := p.Encode()
		if err != nil {
			return nil, false, err
		}
		unpin, err := unpinDraft(r.admission.PinID, r.admission.ContextID)
		if err != nil {
			return nil, false, err
		}
		drafts := []ledger.Draft{{Type: ledger.TypePromotionAccepted, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: r.admission.ContextID, Payload: payload}, unpin}
		s.finalizeStep("acceptance")
		refs, err := s.finishFinalization(ctx, w.ID, drafts, []uuid.UUID{intent.RequestID})
		return refs, true, err
	default:
		return nil, false, &UnavailableError{Reason: "finalization_pending"}
	}
}

// applyFinalizationRecord checks frozen (D123) record facts, never Git or bodies.
func (s *Service) applyFinalizationRecord(drafts []ledger.Draft, at int, seq uint64, rules *requestCommitRules, journal *[]func()) error {
	d := drafts[at]
	var requestID, generationID uuid.UUID
	var witnessSeq int64
	var predecessorCommit, predecessorTree string
	var intent ledger.FinalizationIntended
	var accepted ledger.PromotionAccepted
	switch d.Type {
	case ledger.TypeFinalizationIntended:
		p, err := ledger.DecodeFinalizationIntended(d.Payload)
		if err != nil {
			return err
		}
		intent = p
		requestID, generationID, witnessSeq, predecessorCommit, predecessorTree = p.RequestID, p.GenerationID, p.PredecessorWitnessSeq, p.PredecessorCommit, p.PredecessorTree
	case ledger.TypePromotionAccepted:
		p, err := ledger.DecodePromotionAccepted(d.Payload)
		if err != nil {
			return err
		}
		accepted = p
		requestID, generationID, witnessSeq, predecessorCommit, predecessorTree = p.RequestID, p.GenerationID, p.PredecessorWitnessSeq, p.PredecessorCommit, p.PredecessorTree
	case ledger.TypePromotionNoChange:
		p, err := ledger.DecodePromotionNoChange(d.Payload)
		if err != nil {
			return err
		}
		requestID, generationID, witnessSeq, predecessorCommit, predecessorTree = p.RequestID, p.GenerationID, p.PredecessorWitnessSeq, p.PredecessorCommit, p.PredecessorTree
	default:
		return nil
	}
	old, exists := s.requests[requestID]
	if !exists || old.ending != "" || d.Actor != ledger.ActorCore || d.ContextID != old.admission.ContextID || len(d.BodyRefs) != 0 {
		return errors.New("finalization requires a live request, core, request context and no body refs")
	}
	a, g := old.admission, old.generation
	train := s.trains[a.WorkspaceID]
	if len(train) == 0 || train[0] != requestID || g == nil || g.Outcome != ledger.GenerationClean || g.GenerationID != generationID || g.PredecessorCommit != predecessorCommit || g.PredecessorTree != predecessorTree {
		return errors.New("finalization does not bind the leading current clean generation")
	}
	if parent := a.ParentRequestID; parent != (uuid.UUID{}) && !s.requests[parent].successful() {
		return errors.New("finalization local parent has not succeeded")
	}
	if !s.witnessMatches(a.WorkspaceID, witnessSeq, predecessorCommit, predecessorTree) {
		return errors.New("finalization witness is absent, stale or differs from the predecessor")
	}
	if g.PredecessorRequestID != (uuid.UUID{}) {
		witness := s.witnesses[a.WorkspaceID].record
		if witness.RequestID != g.PredecessorRequestID || witness.GenerationID != g.PredecessorGenerationID {
			return errors.New("speculative predecessor has not become the current accepted witness")
		}
	}
	n := oidLength(s.workspaces[a.WorkspaceID].ObjectFormat)
	if !validOID(predecessorCommit, n) || !validOID(predecessorTree, n) {
		return errors.New("finalization Git ID length")
	}
	pending, unresolved := s.intents[a.WorkspaceID]
	next := old
	switch d.Type {
	case ledger.TypeFinalizationIntended:
		if old.native && intent.ValidationWitness == nil {
			return errors.New("native intent requires a validation witness")
		}
		if unresolved || old.intent != nil || s.usedIntents[intent.IntentID] || intent.TargetCommit != g.DerivedCommit || intent.TargetTree != g.DerivedTree {
			return errors.New("intent repeats, overlaps or differs from generation")
		}
		next.intent = &intent
		next.state.State = RequestFinalizing
		s.requests[requestID] = next
		s.intents[a.WorkspaceID] = intent
		s.usedIntents[intent.IntentID] = true
		*journal = append(*journal, func() {
			s.requests[requestID] = old
			delete(s.intents, a.WorkspaceID)
			delete(s.usedIntents, intent.IntentID)
		})
		return nil
	case ledger.TypePromotionAccepted:
		if !unresolved || pending.IntentID != accepted.IntentID || pending.RequestID != requestID || pending.GenerationID != generationID || pending.PredecessorWitnessSeq != witnessSeq || pending.PredecessorCommit != predecessorCommit || pending.PredecessorTree != predecessorTree || pending.TargetCommit != accepted.AcceptedCommit || pending.TargetTree != accepted.AcceptedTree {
			return errors.New("acceptance differs from unresolved intent")
		}
		oldWitness, hadWitness := s.witnesses[a.WorkspaceID]
		s.witnesses[a.WorkspaceID] = acceptedWitness{seq, accepted}
		delete(s.intents, a.WorkspaceID)
		*journal = append(*journal, func() {
			s.intents[a.WorkspaceID] = pending
			if hadWitness {
				s.witnesses[a.WorkspaceID] = oldWitness
			} else {
				delete(s.witnesses, a.WorkspaceID)
			}
		})
		next.state.State = RequestAccepted
	case ledger.TypePromotionNoChange:
		if unresolved || old.intent != nil || g.DerivedTree != predecessorTree {
			return errors.New("no-change has an intent or unequal trees")
		}
		next.state.State = RequestNoChange
	}
	if err := requireUnpins(drafts, at, []uuid.UUID{a.PinID}); err != nil {
		return err
	}
	next.ending, next.generation = d.Type, nil
	s.requests[requestID] = next
	s.trains[a.WorkspaceID] = append([]uuid.UUID(nil), train[1:]...)
	scratch := s.scratches[a.ScratchID]
	nextScratch := scratch
	nextScratch.live--
	nextScratch.representedRequest, nextScratch.representedTree = requestID, a.SealedTree
	nextScratch.representedSequence = seq
	s.scratches[a.ScratchID] = nextScratch
	delete(s.manifestPins, a.PinID)
	*journal = append(*journal, func() {
		s.requests[requestID] = old
		s.trains[a.WorkspaceID] = train
		s.scratches[a.ScratchID] = scratch
		s.manifestPins[a.PinID] = requestID
	})
	rules.unpins[a.PinID] = at
	return nil
}

package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

// Scratch is a private worktree bound to one context and workspace. Dir is absolute.
type Scratch struct {
	ID, WorkspaceID, ContextID, ParentScratchID uuid.UUID
	Dir, Branch, BaseCommit, AnchorTree         string
	TipCommit, TipTree                          string
	ObservationID                               uuid.UUID
}

type scratchState struct {
	Scratch
	closed              bool
	head                uuid.UUID
	representedRequest  uuid.UUID
	representedTree     string
	representedSequence uint64
	live                int
	reportPins          []uuid.UUID
	previousTip         string
	observationPin      uuid.UUID
	observationSequence uint64
	observationIDs      []uuid.UUID
	creationSequence    uint64
	pendingMergeBack    uuid.UUID
	appliedMergeBack    uuid.UUID
	mergeBackIDs        []uuid.UUID
	notices             []ScratchNotice
	merging             bool          // transient sole-writer ownership, never replayed
	tipRepairFailed     error         // transient projection health, refreshed by repair
	childrenChanged     chan struct{} // transient pending-creation completion
}

type scratchPair struct{ context, workspace uuid.UUID }

// ContextScratch is a copy of the tree facts for one open dedicated scratch.
// A never-landed scratch represents its anchor, at sequence zero.
type ContextScratch struct {
	ScratchID, WorkspaceID                uuid.UUID
	AnchorTree, TipTree                   string
	Landed                                bool
	CreationSequence, RepresentedSequence uint64
}

// ContextScratches reads the projection only. It never opens a worktree.
func (s *Service) ContextScratches(contextID uuid.UUID) ([]ContextScratch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usableLocked(); err != nil {
		return nil, err
	}
	if !validID(contextID) {
		return nil, ErrInvalid
	}
	var result []ContextScratch
	for pair, id := range s.pairs {
		if pair.context != contextID {
			continue
		}
		v := s.scratches[id]
		result = append(result, ContextScratch{
			ScratchID: id, WorkspaceID: pair.workspace, AnchorTree: v.AnchorTree, TipTree: v.TipTree,
			Landed: v.TipTree == v.representedTree, CreationSequence: v.creationSequence, RepresentedSequence: v.representedSequence,
		})
	}
	return result, nil
}

func (s Scratch) worktree() scratchWorktree {
	return scratchWorktree{Dir: s.Dir, Branch: s.Branch, BaseCommit: s.BaseCommit, AnchorTree: s.AnchorTree, AnchorRef: "refs/dwarf-harness/anchors/" + s.ID.String()}
}

// Scratch is the unguarded creator: it returns the pair's open scratch, creating
// it on first use. Concurrent first uses share UseScratch's per-pair flight.
func (s *Service) Scratch(ctx context.Context, contextID, workspaceID uuid.UUID) (Scratch, error) {
	return s.scratch(ctx, contextID, workspaceID, nil)
}

// UseScratch returns the pair's open dedicated scratch without a preflight, or
// creates one and publishes it only at the tail authorized by preflight.
// The trusted closure is required, never stored and called without workspace
// locks, after materialization. Three moved tails give BusyError "ledger_tail".
func (s *Service) UseScratch(ctx context.Context, contextID, workspaceID uuid.UUID, preflight func(context.Context) (uint64, error)) (Scratch, error) {
	if preflight == nil {
		return Scratch{}, ErrInvalid
	}
	return s.scratch(ctx, contextID, workspaceID, preflight)
}

// OpenScratch returns only the named open dedicated scratch. Missing, closed
// and temporary scratches give ErrNoScratch; this lookup never creates.
func (s *Service) OpenScratch(ctx context.Context, scratchID uuid.UUID) (Scratch, error) {
	if err := s.start(); err != nil {
		return Scratch{}, err
	}
	defer s.ops.Done()
	if !validID(scratchID) {
		return Scratch{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Scratch{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usableLocked(); err != nil {
		return Scratch{}, err
	}
	scratch, ok := s.scratches[scratchID]
	if !ok || scratch.closed || scratch.ParentScratchID != (uuid.UUID{}) {
		return Scratch{}, ErrNoScratch
	}
	return scratch.Scratch, nil
}

func (s *Service) scratch(ctx context.Context, contextID, workspaceID uuid.UUID, preflight func(context.Context) (uint64, error)) (Scratch, error) {
	if err := s.start(); err != nil {
		return Scratch{}, err
	}
	defer s.ops.Done()
	if !validID(contextID) || !validID(workspaceID) {
		return Scratch{}, ErrInvalid
	}
	pair := scratchPair{contextID, workspaceID}
	for {
		if err := ctx.Err(); err != nil {
			return Scratch{}, err
		}
		s.mu.Lock()
		if err := s.usableLocked(); err != nil {
			s.mu.Unlock()
			return Scratch{}, err
		}
		w, ok := s.workspaces[workspaceID]
		if !ok {
			s.mu.Unlock()
			return Scratch{}, ErrUnknownWorkspace
		}
		if id, ok := s.pairs[pair]; ok {
			result := s.scratches[id].Scratch
			s.mu.Unlock()
			return result, nil
		}
		if waiting := s.creating[pair]; waiting != nil {
			s.mu.Unlock()
			if s.deps.beforeScratchWait != nil {
				s.deps.beforeScratchWait()
			}
			select {
			case <-ctx.Done():
				return Scratch{}, ctx.Err()
			case <-waiting:
			}
			continue
		}
		s.creating[pair] = make(chan struct{})
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			close(s.creating[pair])
			delete(s.creating, pair)
			s.mu.Unlock()
		}()
		return s.createScratch(ctx, pair, w, uuid.UUID{}, "", preflight)
	}
}

func (s *Service) createScratch(ctx context.Context, pair scratchPair, w workspaceState, parent uuid.UUID, base string, preflight func(context.Context) (uint64, error)) (Scratch, error) {
	if s.git.unavailable != nil {
		return Scratch{}, s.git.unavailable
	}
	if err := s.workspaceReady(ctx, w); err != nil {
		return Scratch{}, err
	}
	if err := s.git.checkInputsVersion(w.inputs.GitVersion); err != nil {
		return Scratch{}, err
	}
	var id uuid.UUID
	var dir string
	for range 3 {
		s.mu.Lock()
		id = s.deps.newID()
		name := shortID(id)
		_, used := s.usedDirs[name]
		_, pending := s.pendingDirs[name]
		if !validID(id) || used || pending {
			s.mu.Unlock()
			continue
		}
		s.pendingDirs[name] = true
		s.mu.Unlock()
		candidate := filepath.Join(s.colony, "scratch", name)
		_, statErr := os.Lstat(candidate)
		branch, err := s.git.readRef(ctx, s.colony, w.CommonDir, "refs/heads/dwarf-harness/"+name, oidLength(w.ObjectFormat))
		if os.IsNotExist(statErr) && err == nil && branch == "" {
			dir = candidate
			break
		}
		s.mu.Lock()
		delete(s.pendingDirs, name)
		s.mu.Unlock()
		if err != nil {
			return Scratch{}, err
		}
		if statErr != nil && !os.IsNotExist(statErr) {
			return Scratch{}, statErr
		}
	}
	if dir == "" {
		return Scratch{}, fmt.Errorf("%w: scratch names exhausted", ErrInvalid)
	}
	defer func() { s.mu.Lock(); delete(s.pendingDirs, filepath.Base(dir)); s.mu.Unlock() }()
	if parent == (uuid.UUID{}) {
		var err error
		base, err = s.git.readRef(ctx, s.colony, w.CommonDir, "refs/heads/main^{commit}", oidLength(w.ObjectFormat))
		if err != nil {
			return Scratch{}, err
		}
		if base == "" {
			return Scratch{}, ErrNoCanonical
		}
	}
	wt, err := s.git.createWorktree(ctx, s.colony, w.inputs, s.inputsDir(w), dir, id.String(), base)
	if err != nil {
		return Scratch{}, err
	}
	result := Scratch{ID: id, WorkspaceID: pair.workspace, ContextID: pair.context, ParentScratchID: parent, Dir: wt.Dir, Branch: wt.Branch, BaseCommit: wt.BaseCommit, AnchorTree: wt.AnchorTree, TipCommit: wt.BaseCommit, TipTree: wt.AnchorTree}
	p := ledger.ScratchCreated{ScratchID: id, WorkspaceID: pair.workspace, ContextID: pair.context, ParentScratchID: parent, Dir: filepath.Base(dir), Branch: wt.Branch, BaseCommit: wt.BaseCommit, AnchorTree: wt.AnchorTree}
	payload, err := p.Encode()
	if err == nil && s.deps.beforeAppend != nil {
		s.deps.beforeAppend()
	}
	if err == nil {
		drafts := []ledger.Draft{{Type: ledger.TypeScratchCreated, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: pair.context, Payload: payload}}
		if preflight == nil {
			err = s.append(ctx, drafts)
		} else {
			for range 3 {
				if err = ctx.Err(); err != nil {
					break
				}
				var tail uint64
				tail, err = preflight(ctx)
				if err != nil {
					break
				}
				s.mu.Lock()
				err = s.usableLocked()
				if err == nil {
					err = s.appendLocked(ctx, drafts, &tail)
				}
				s.mu.Unlock()
				if !errors.Is(err, ledgerstore.ErrTailMoved) {
					break
				}
				err = &BusyError{Reason: "ledger_tail"}
			}
		}
	}
	if err != nil {
		// An uncertain commit may be retained on recovery. Never remove its
		// worktree until replay establishes whether it was handed out.
		if !errors.Is(err, ErrPoisoned) {
			if cleanupErr := s.git.removeWorktree(context.WithoutCancel(ctx), s.colony, w.CommonDir, wt, s.deps.removeAll); cleanupErr != nil {
				return Scratch{}, fmt.Errorf("%w; cleanup: %v", err, cleanupErr)
			}
		}
		return Scratch{}, err
	}
	return result, nil
}

// hasTemporaryChildren and scratchPins are projection queries under s.mu.
func (s *Service) hasTemporaryChildren(id uuid.UUID) bool {
	if s.pendingChildren[id] != 0 {
		return true
	}
	for _, scratch := range s.scratches {
		if !scratch.closed && scratch.ParentScratchID == id {
			return true
		}
	}
	return false
}

func (s *Service) scratchPins(scratch scratchState) []uuid.UUID {
	pins := slices.Clone(scratch.reportPins)
	if scratch.observationPin != (uuid.UUID{}) {
		pins = append(pins, scratch.observationPin)
	}
	slices.SortFunc(pins, func(a, b uuid.UUID) int {
		if s.pinSequences[a] < s.pinSequences[b] {
			return -1
		}
		if s.pinSequences[a] > s.pinSequences[b] {
			return 1
		}
		return 0
	})
	return pins
}

func (s *Service) closureBusy(scratch scratchState) error {
	if scratch.pendingMergeBack != (uuid.UUID{}) {
		return ErrMergeBackPending
	}
	if scratch.ParentScratchID == (uuid.UUID{}) && s.hasTemporaryChildren(scratch.ID) {
		return ErrTemporaryChildren
	}
	for _, writer := range s.writers {
		if writer.scratchID == scratch.ID {
			return &BusyError{Reason: "scratch_busy"}
		}
	}
	return nil
}

// Closure states the caller's authority. C3 authenticates the caller; the
// service checks an agent's context binding. Reason must be abandoned.
type Closure struct {
	ScratchID uuid.UUID
	Actor     ledger.Actor
	ContextID uuid.UUID
	Reason    string
}

// ClosureResult reports ignored entries discarded by this call's observation.
// Entries are those of Git's ignored listing; a wholly ignored directory counts
// once. No path is reported. Removal-only retries have no observation and report 0.
type ClosureResult struct{ IgnoredEntries int }

// CloseScratch records closure before removing a represented scratch. A refusal
// or unrepresented edit leaves it open. ErrRemovalPending means closure stands;
// this call or Open may retry removal without appending a second closure.
func (s *Service) CloseScratch(ctx context.Context, closure Closure) (ClosureResult, error) {
	var result ClosureResult
	if err := s.start(); err != nil {
		return result, err
	}
	defer s.ops.Done()
	if !validID(closure.ScratchID) {
		return result, ErrInvalid
	}
	s.mu.Lock()
	scratch, ok := s.scratches[closure.ScratchID]
	w := s.workspaces[scratch.WorkspaceID]
	live := s.liveCount(scratch.ID)
	busy := s.closureBusy(scratch)
	s.mu.Unlock()
	if !ok {
		return result, ErrNoScratch
	}
	if closure.Actor != ledger.ActorOwner && (closure.Actor != ledger.ActorAgent || closure.ContextID != scratch.ContextID) {
		return result, ErrNotBound
	}
	if closure.Reason != "abandoned" && !(closure.Reason == ledger.ReasonTemporaryMergedBack && scratch.closed && scratch.appliedMergeBack != (uuid.UUID{})) {
		return result, ErrInvalid
	}
	if closure.Reason == "abandoned" && scratch.appliedMergeBack != (uuid.UUID{}) {
		return result, ErrInvalid
	}
	if live != 0 {
		return result, ErrLiveRequests
	}
	if busy != nil {
		return result, busy
	}
	if s.deps.beforeCloseReserve != nil {
		s.deps.beforeCloseReserve()
	}
	r, err := s.pool.reserve(scratch.Dir, closureReservation)
	if err != nil {
		return result, err
	}
	defer r.release()
	unlock, err := s.lockTask(ctx, taskID(scratch.Scratch))
	if err != nil {
		return result, err
	}
	defer unlock()
	// Another closure may have completed between the lookup and reservation.
	s.mu.Lock()
	scratch = s.scratches[closure.ScratchID]
	live = s.liveCount(scratch.ID)
	err = s.usableLocked()
	if err == nil {
		err = s.closureBusy(scratch)
	}
	pins := s.scratchPins(scratch)
	s.mu.Unlock()
	if err != nil {
		return result, err
	}
	if live != 0 {
		return result, ErrLiveRequests
	}
	if !scratch.closed {
		_, statErr := os.Lstat(scratch.Dir)
		if statErr != nil && !os.IsNotExist(statErr) {
			return result, statErr
		}
		if statErr == nil {
			if s.pool.profile == nil {
				return result, &UnavailableError{Reason: "no_capacity_profile"}
			}
			if err := s.repairScratchTip(ctx, w, scratch); err != nil {
				return result, err
			}
			if err := r.reserveCaptureBytes(); err != nil {
				return result, err
			}
			cs, err := s.privateCaptureScratch(ctx, w, scratch.Scratch)
			if err != nil {
				return result, err
			}
			represented := scratch.representedTree
			names, err := s.engine.treeNames(ctx, cs, represented)
			if err != nil {
				return result, err
			}
			cs.TrustedNames = append(cs.TrustedNames, names...)
			slices.Sort(cs.TrustedNames)
			cs.TrustedNames = slices.Compact(cs.TrustedNames)
			if scratch.ParentScratchID != (uuid.UUID{}) {
				represented = scratch.TipTree
			}
			observed, err := s.engine.capture(ctx, cs, represented, r, observeCapture)
			if err != nil {
				return result, err
			}
			if observed.Tree != represented {
				return result, ErrUnrepresentedEdits
			}
			result.IgnoredEntries = observed.IgnoredEntries
		}
		payload, err := (ledger.ScratchClosed{ScratchID: scratch.ID, ContextID: scratch.ContextID, Reason: closure.Reason}).Encode()
		if err != nil {
			return result, err
		}
		drafts := []ledger.Draft{{Type: ledger.TypeScratchClosed, TypeVersion: 1, Actor: closure.Actor, ContextID: scratch.ContextID, Payload: payload}}
		for _, pin := range pins {
			unpin, err := unpinDraft(pin, scratch.ContextID)
			if err != nil {
				return result, err
			}
			drafts = append(drafts, unpin)
		}
		s.mu.Lock()
		before := s.retainedRefs(w.ID)
		err = s.appendLocked(ctx, drafts, nil)
		after := s.retainedRefs(w.ID)
		s.mu.Unlock()
		if err != nil {
			return result, err
		}
		for ref, retained := range before {
			if _, keep := after[ref]; !keep {
				// A failed post-ack release is retried by Open's CAS sweep.
				_, _, _ = s.git.repository(context.WithoutCancel(ctx), s.colony, w.CommonDir, nil, []int{0}, "update-ref", "-d", "--end-of-options", ref, retained.object)
			}
		}
	}
	err = s.git.removeWorktree(ctx, s.colony, w.CommonDir, scratch.worktree(), s.deps.removeAll)
	return result, err
}

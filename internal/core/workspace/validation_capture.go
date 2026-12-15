package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// CapturedScratch is an exact private snapshot, not an observation or a retained
// Git reference. Only CaptureForValidation can create a usable value.
// The caller keeps it until its last check finishes, then calls Release before
// writing the run's ending so that the ending records the cleanup result.
type CapturedScratch struct{ state *capturedScratch }

type capturedScratch struct {
	scratchID, parentScratchID    uuid.UUID
	objectFormat, tree, directory string
	inputsRevision                uint64
	inputsSHA256                  ledger.Digest
	raw, materialized             []byte
	info                          os.FileInfo
	once                          sync.Once
	err                           error
}

func (c *CapturedScratch) ScratchID() uuid.UUID             { return c.state.scratchID }
func (c *CapturedScratch) ParentScratchID() uuid.UUID       { return c.state.parentScratchID }
func (c *CapturedScratch) ObjectFormat() string             { return c.state.objectFormat }
func (c *CapturedScratch) Tree() string                     { return c.state.tree }
func (c *CapturedScratch) InputsRevision() uint64           { return c.state.inputsRevision }
func (c *CapturedScratch) InputsSHA256() ledger.Digest      { return c.state.inputsSHA256 }
func (c *CapturedScratch) RawManifest() []byte              { return bytes.Clone(c.state.raw) }
func (c *CapturedScratch) RawManifestSHA256() ledger.Digest { return sha256.Sum256(c.state.raw) }
func (c *CapturedScratch) MaterializedManifest() []byte     { return bytes.Clone(c.state.materialized) }
func (c *CapturedScratch) MaterializedManifestSHA256() ledger.Digest {
	return sha256.Sum256(c.state.materialized)
}

// Directory returns the snapshot directory, or empty for an invalid handle.
func (c *CapturedScratch) Directory() string {
	if c == nil || c.state == nil {
		return ""
	}
	return c.state.directory
}

func (c *CapturedScratch) Release() error {
	if c == nil || c.state == nil {
		return ErrInvalid
	}
	s := c.state
	s.once.Do(func() {
		info, err := os.Lstat(s.directory)
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !os.SameFile(info, s.info) {
			s.err = ErrInvalid
			return
		}
		s.err = os.RemoveAll(s.directory)
	})
	return s.err
}

// CaptureForValidation holds the writer's observation exclusion through capture
// and exact export. runRoot must be an exclusively owned empty directory outside
// all scratches. No observation, ref, scratch-tip repair or ledger write occurs.
func (w *Writer) CaptureForValidation(ctx context.Context, runRoot string, maxBytes int64) (*CapturedScratch, error) {
	if w == nil || w.service == nil || ctx == nil || !filepath.IsAbs(runRoot) || maxBytes < 1 {
		return nil, ErrInvalid
	}
	s := w.service
	s.mu.Lock()
	if err := w.validLocked(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if w.observing {
		s.mu.Unlock()
		return nil, &BusyError{Reason: "context_busy"}
	}
	w.observing = true
	w.calls++
	defer func() {
		s.mu.Lock()
		w.observing = false
		w.calls--
		w.signalLocked()
		w.retireLocked()
		s.mu.Unlock()
	}()
	for w.leases != 0 {
		changed := w.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		s.mu.Lock()
		err := w.validLocked()
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	scratch := s.scratches[w.scratchID]
	s.mu.Unlock()
	unlock, err := s.lockTask(ctx, taskID(scratch.Scratch))
	if err != nil {
		return nil, err
	}
	defer unlock()
	s.mu.Lock()
	err = w.validLocked()
	scratch = s.scratches[w.scratchID]
	workspace := s.workspaces[scratch.WorkspaceID]
	if err == nil && scratch.ContextID != w.binding.ContextID {
		err = ErrInvalid
	}
	if err == nil && scratch.pendingMergeBack != (uuid.UUID{}) {
		err = ErrMergeBackPending
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	reservation, err := s.pool.reserve(scratch.Dir, observationReservation)
	if err != nil {
		return nil, err
	}
	defer reservation.release()
	cs, err := s.privateCaptureScratch(ctx, workspace, scratch.Scratch)
	if err != nil {
		return nil, err
	}
	captured, err := s.engine.capture(ctx, cs, scratch.TipTree, reservation, observeCapture)
	if err != nil {
		return nil, err
	}
	export, err := s.exportValidationTree(ctx, workspace.inputs, captured.Tree, runRoot, maxBytes)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(export.directory)
	if err != nil {
		_ = os.RemoveAll(export.directory)
		return nil, err
	}
	return &CapturedScratch{state: &capturedScratch{
		scratchID: scratch.ID, parentScratchID: scratch.ParentScratchID,
		objectFormat: workspace.inputs.ObjectFormat, tree: captured.Tree,
		inputsRevision: captured.InputsRevision, inputsSHA256: ledger.Digest(captured.InputsSHA256),
		raw: bytes.Clone(captured.Manifest), materialized: export.Manifest(), directory: export.directory, info: info,
	}}, nil
}

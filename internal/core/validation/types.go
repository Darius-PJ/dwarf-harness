package validation

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

var ErrUnsupported = errors.New("validation: unsupported platform")
var ErrInvalid = errors.New("validation: invalid attempt")

// Config supplies host-owned services and explicit admission maxima. The caller
// reserves aggregate capacity before Run and retains it through terminal commit.
// ColonyRoot is the host's colony, not its work or cache directory.
// New does not create directories. RunsRoot must be an existing real directory.
// SeedRoot holds build-cache seeds and converters. When set, it must be an
// existing real directory like RunsRoot; empty means RunsRoot.
type Config struct {
	ColonyRoot string
	Workspace  *workspace.Service
	Store      *ledgerstore.Store
	RunsRoot   string
	SeedRoot   string
	Capacity   workspace.CapacityProfile
}

type Runner struct {
	colonyRoot string
	workspace  *workspace.Service
	store      *ledgerstore.Store
	runsRoot   string
	seedRoot   string
	maxFiles   int
	bodyLimit  int
	limits     workspace.ValidationResources
}

// Attempt carries already-authorized immutable input. DependencyRoot is the
// host's read-only cache seed; its full contents must match Environment's pin.
// Subject is an opaque workspace-resolved handle, not a caller-selected tree.
type Attempt struct {
	Queued         ledger.ValidationAttemptQueued
	Subject        workspace.ValidationSubject
	Check          ledger.CheckSpec
	Environment    ledger.EnvironmentSpec
	DependencyRoot string
}

// Notices never receive a verdict. Prepared publishes bodies and durably records
// launch intent before any check child. Its error prevents launch. Started
// observes the suspended sandbox PID synchronously; it must return promptly.
type Notices struct {
	Prepared func(context.Context, Inputs) error
	Started  func(int)
}

// Inputs is a detached launch-intent value and the exact manifest body bytes.
type Inputs struct {
	Started              ledger.ValidationAttemptStarted
	MaterializedManifest []byte
	OverlayManifest      []byte
}

// Result cannot be constructed with an outcome by a caller. Finish and Bodies
// return detached facts, never a capability to promote. Release is called only
// after the consumer's durable terminal bookkeeping; it refuses unsafe closure.
type Result struct{ state *resultState }

type resultState struct {
	finish     ledger.ValidationAttemptFinished
	inputs     *Inputs
	bodies     map[ledger.Digest][]byte
	root       string
	rootInfo   os.FileInfo
	safe       bool
	once       sync.Once
	releaseErr error
	midturn    *MidTurnFacts
	cleanup    func() error
}

func (r Result) Finish() ledger.ValidationAttemptFinished {
	if r.state == nil {
		return ledger.ValidationAttemptFinished{}
	}
	f := r.state.finish
	if f.Execution != nil {
		execution := *f.Execution
		f.Execution = &execution
	}
	f.RequiredResults = slices.Clone(f.RequiredResults)
	f.Artifacts = slices.Clone(f.Artifacts)
	if f.ExitCode != nil {
		code := *f.ExitCode
		f.ExitCode = &code
	}
	return f
}

func (r Result) Inputs() (Inputs, bool) {
	if r.state == nil || r.state.inputs == nil {
		return Inputs{}, false
	}
	return cloneInputs(*r.state.inputs), true
}

func (r Result) Bodies() map[ledger.Digest][]byte {
	out := map[ledger.Digest][]byte{}
	if r.state != nil {
		for digest, b := range r.state.bodies {
			out[digest] = bytes.Clone(b)
		}
	}
	return out
}

func (r Result) Release() error {
	if r.state == nil {
		return ErrInvalid
	}
	s := r.state
	// Do not retire the last fence unless the durable finish can close
	// this attempt on replay, even if the executor is already reusable.
	f := &s.finish
	if !s.safe || f.Started && (!f.RootExited || !f.TreeClosed || !f.IOJoined || f.ClosureProof != "live") {
		return errors.New("validation: recovery_pending")
	}
	s.once.Do(func() {
		if s.root != "" {
			now, err := os.Lstat(s.root)
			if err != nil || s.rootInfo == nil || !os.SameFile(now, s.rootInfo) || !now.IsDir() || now.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				s.releaseErr = ErrInvalid
				return
			}
		}
		if s.cleanup != nil {
			if s.releaseErr = s.cleanup(); s.releaseErr != nil {
				return
			}
		}
		if s.root != "" {
			// ReleaseCheck has retired n. Remove only our host area;
			// an unexpected sibling must keep this reservation pending.
			if s.releaseErr = os.RemoveAll(filepath.Join(s.root, "h")); s.releaseErr == nil {
				s.releaseErr = os.Remove(s.root)
			}
		}
	})
	return s.releaseErr
}

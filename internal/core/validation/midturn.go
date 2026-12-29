package validation

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

var ErrAdapterUnsupported = errors.New("validation: checks_adapter_unsupported")
var ErrNativeCapacity = errors.New("validation: checks_native_capacity")

// MidTurnAttempt contains only admitted, host-pinned inputs. Bind computes the
// caller's binding after the native root identity and bounded wall are known.
// Deadline is the run's original monotonic deadline; it is never restarted.
type MidTurnAttempt struct {
	Captured                                        *workspace.CapturedScratch
	ValidationID, AttemptID, RunID                  uuid.UUID
	Check                                           ledger.CheckSpec
	Environment                                     ledger.EnvironmentSpec
	CheckSHA256, EnvironmentSHA256, InventorySHA256 ledger.Digest
	RunnerSHA256, AdapterSHA256                     ledger.Digest
	DependencyRoot                                  string
	Deadline                                        time.Time
	StopGrace                                       time.Duration
	Bind                                            func(context.Context, MidTurnBinding) (ledger.Digest, error)
}

type MidTurnBinding struct {
	NativeRootID                                            uuid.UUID
	RunnerSHA256, AdapterSHA256, MaterializedManifestSHA256 ledger.Digest
	WallMS, StopGraceMS                                     int64
}

// MidTurnInputs is detached from the running attempt. Prepared durably records
// intent before any process; Started observes the suspended sandbox root, either
// the compiled Go suite or the staged Python interpreter.
type MidTurnInputs struct {
	Inputs
	MidTurnBinding
	BindingSHA256   ledger.Digest
	NativeDirectory string
}

type MidTurnNotices struct {
	Prepared func(context.Context, MidTurnInputs) error
	Started  func(int)
}

// MidTurnFacts is host-private evidence, not a frozen receipt codec or a verdict.
// Receipt omits stdio, whose bounded bodies are returned by Result.Bodies.
type MidTurnFacts struct {
	State                                                                          string
	RootID, RunID                                                                  uuid.UUID
	Directory                                                                      string
	Elapsed                                                                        time.Duration
	StagedFiles                                                                    int
	StagedBytes, InputBytes                                                        uint64
	Receipt                                                                        []byte
	ReceiptComplete                                                                bool
	HostBuild, ConverterBuild, ConverterLookup, Setup, Execution, Stop, Conversion time.Duration
	ConverterCacheHit                                                              bool
	SeedStep                                                                       time.Duration
	Seeded                                                                         bool
	LongestStagedPath, WorkingDirectoryLength                                      int
}

// MidTurnPaths names an attempt's private roots. HostOwners is ordered as
// build, seed build, converter build and conversion (h/b, h/g, h/t, h/j).
type MidTurnPaths struct {
	Attempt    string
	HostOwners [4]string
	Native     string
}

// CheckLayout uses the entire queued UUID, under RunsRoot for a landing or
// inside the recorded capture for mid-turn work.
func CheckLayout(parent string, id uuid.UUID) MidTurnPaths {
	return checkPaths(filepath.Join(parent, "v"+id.String()))
}

// MidTurnLayout reads both generations without probing the filesystem.
// Historical executors allocated a separate random root identity.
func MidTurnLayout(captureRoot string, executionID, rootID uuid.UUID) MidTurnPaths {
	if rootID == executionID {
		return CheckLayout(captureRoot, executionID)
	}
	return checkPaths(filepath.Join(captureRoot, "a"+executionID.String()[28:]))
}

func checkPaths(attempt string) MidTurnPaths {
	host := filepath.Join(attempt, "h")
	return MidTurnPaths{
		Attempt: attempt,
		HostOwners: [4]string{
			filepath.Join(host, "b"), filepath.Join(host, "g"),
			filepath.Join(host, "t"), filepath.Join(host, "j"),
		},
		Native: filepath.Join(attempt, "n"),
	}
}

func (r Result) MidTurn() (MidTurnFacts, bool) {
	if r.state == nil || r.state.midturn == nil {
		return MidTurnFacts{}, false
	}
	facts := *r.state.midturn
	facts.Receipt = bytes.Clone(facts.Receipt)
	return facts, true
}

// RunMidTurn runs declared checks under containment. Go builds and converts on
// the host; Python runs wholly in the sandbox with a private interpreter copy.
// It records nothing and grants nothing.
func (r *Runner) RunMidTurn(ctx context.Context, a MidTurnAttempt, n MidTurnNotices) (Result, error) {
	q := ledger.ValidationAttemptQueued{ValidationID: a.ValidationID, AttemptID: a.AttemptID, RunID: a.RunID,
		CheckSHA256: a.CheckSHA256, EnvironmentSHA256: a.EnvironmentSHA256, InventorySHA256: a.InventorySHA256,
		RunnerSHA256: a.RunnerSHA256, AdapterSHA256: a.AdapterSHA256, BindingSHA256: a.RunnerSHA256}
	return r.runCheck(ctx, Attempt{Queued: q, Check: a.Check, Environment: a.Environment, DependencyRoot: a.DependencyRoot}, &a, n)
}

// MidTurnRecovery states containment only. It never invents an adapter outcome.
type MidTurnRecovery struct {
	RootID            uuid.UUID
	State             string // closed, cleanup_pending, or quarantined
	Directory         string
	ResourcesReusable bool
}

func RecoverMidTurn(ctx context.Context, root string, expectedRootID uuid.UUID) (MidTurnRecovery, error) {
	return recoverMidTurn(ctx, root, expectedRootID)
}

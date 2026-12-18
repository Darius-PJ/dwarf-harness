package validation

// SeedFallback is a host-local observation, not durable history. Cause is a
// fixed token; errors, toolchain arguments and file contents are never retained.
type SeedFallback struct {
	Root  string
	Cause string
	Count int64
}

// StorageRoots copies immutable configuration without opening either root.
func (r *Runner) StorageRoots() (runs, seeds string) { return r.runsRoot, r.seedRoot }

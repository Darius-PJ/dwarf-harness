package winexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
	"uuid"

	"golang.org/x/sys/windows"
)

// OpenCheck claims a fresh one-shot v<queued UUID>/n under Core's owned
// attempt. The caller supplies the actual colony for the storage check.
// Like PrepareCommand it returns ErrCommandStorage on unsafe storage.
func OpenCheck(ctx context.Context, colony, root string, id uuid.UUID) (*Executor, error) {
	slot := namedSlot{id: id, check: true}
	if !canonicalID(id.String()) || !slot.matches(root) {
		return nil, ErrInvalidRoot
	}
	if err := checkCommandStorage(colony); err != nil {
		return nil, err
	}
	return openExecutor(ctx, root, nil, &slot)
}

// RecoverCheck never admits a child. Pass the outstanding native process
// run if known; a missing fence can never discharge such an obligation.
// The caller holds exclusive recovery authority for the attempt.
func RecoverCheck(ctx context.Context, root string, id, expectedRun uuid.UUID) (CheckRecovery, error) {
	return recoverCheck(ctx, root, id, expectedRun, false)
}

// ReleaseCheck retires only an already closed check, after the matching
// reconciliation is durable. It can be repeated after interrupted removal.
func ReleaseCheck(ctx context.Context, root string, id uuid.UUID) error {
	_, err := recoverCheck(ctx, root, id, uuid.UUID{}, true)
	return err
}

func recoverCheck(ctx context.Context, root string, id, expectedRun uuid.UUID, release bool) (CheckRecovery, error) {
	result := CheckRecovery{Recovery: Recovery{RootID: id, State: Quarantined}}
	slot := namedSlot{id: id, check: true}
	if ctx == nil || !canonicalID(id.String()) || !slot.matches(root) || expectedRun != (uuid.UUID{}) && !canonicalID(expectedRun.String()) {
		return result, ErrInvalidRoot
	}
	if _, held := heldCheckInputs.Load(id); held {
		return result, ErrQuarantined
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := checkLocalRoot(filepath.Dir(root)); err != nil {
		return result, err
	}
	// The entire owned attempt may already be gone on a repeated
	// release. This is never evidence about a named process.
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		if expectedRun != (uuid.UUID{}) {
			return result, ErrQuarantined
		}
		result.State, result.ResourcesReusable = Closed, true
		return result, nil
	} else if err != nil {
		return result, err
	}
	e, err := openExecutor(ctx, root, &id, &slot)
	if err != nil {
		return result, err
	}
	err = e.recoverCheckRun(ctx, expectedRun, release, &result)
	err = errors.Join(err, e.Close())
	if err == nil && release {
		err = removeCommandRoot(e.root)
	}
	result.ResourcesReusable = err == nil
	return result, err
}

// A check has at most one run. Validate the entire slot before acting on a
// fence: a partial scan or a second run must not look like successful cleanup.
func (e *Executor) recoverCheckRun(ctx context.Context, expected uuid.UUID, release bool, result *CheckRecovery) error {
	noFence := func() error {
		if expected != (uuid.UUID{}) {
			return ErrQuarantined
		}
		result.State = Closed
		return nil
	}
	if e.runsHandle == 0 {
		// openExecutor already checked the narrow root-marker remnants.
		return noFence()
	}
	if err := checkSlotEntries(e.root, "executor.json", "lock", "runs"); err != nil {
		return err
	}
	runs := filepath.Join(e.root, "runs")
	entries, err := os.ReadDir(runs)
	if err != nil || len(entries) > 1 {
		return errors.Join(ErrQuarantined, err)
	}
	if len(entries) == 0 {
		return noFence()
	}
	entry := entries[0]
	if !entry.IsDir() || entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 || !canonicalID(entry.Name()) || expected != (uuid.UUID{}) && expected.String() != entry.Name() {
		return ErrQuarantined
	}
	path := fencePath(e.root, entry.Name())
	dir := filepath.Dir(path)
	data, err := readMarker(path)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		if err := commandRemnants(dir, "fence.json.tmp"); err != nil {
			return err
		}
		if err := noFence(); err != nil {
			return err
		}
		if err := unlink(ctx, path+".tmp"); err != nil {
			return errors.Join(ErrCleanupPending, err)
		}
		return unlink(ctx, dir)
	}
	if err != nil {
		return errors.Join(ErrQuarantined, err)
	}
	f, err := decodeFence(data, e.rootID.String(), entry.Name())
	if err != nil || f.Format != 3 || release && f.State != "closed" {
		return ErrQuarantined
	}
	if !f.ProfileCreated {
		// No work tree can exist before the profile binding is durable.
		if err := commandRemnants(dir, "fence.json", "fence.json.tmp"); err != nil {
			return err
		}
	} else if err := checkSlotEntries(dir, "fence.json", "fence.json.tmp", "input", "work"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.State != "closed" {
		if err := confirmNamedJob(ctx, path, &f); err != nil {
			return errors.Join(ErrQuarantined, err)
		}
	}
	result.RunID, _ = uuid.Parse(f.RunID)
	result.State = Closed
	switch f.Proof {
	case "named_job_absent":
		result.Proof = "name_absent"
	case "named_job_empty", "job_empty":
		result.Proof = "retained_job"
	case "not_created":
		result.Proof = "not_started"
	}
	if !f.ProfileCreated && f.Proof != "not_created" {
		// Creation could have succeeded before the binding was published.
		// No child can precede binding. Never adopt or delete by name.
		result.LeftoverProfile = f.ProfileName
	}
	if err := e.cleanup(ctx, f); err != nil {
		return err
	}
	if release {
		if err := unlink(ctx, path); err != nil {
			return errors.Join(ErrCleanupPending, err)
		}
		if err := unlink(ctx, dir); err != nil {
			return errors.Join(ErrCleanupPending, err)
		}
	}
	return nil
}

func checkSlotEntries(dir string, allowed ...string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.Join(ErrQuarantined, err)
	}
	for _, entry := range entries {
		known := slices.Contains(allowed, entry.Name())
		directory := entry.Name() == "runs" || entry.Name() == "input" || entry.Name() == "work"
		if !known || entry.IsDir() != directory || entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 || !directory && !entry.Type().IsRegular() {
			return ErrQuarantined
		}
	}
	return nil
}

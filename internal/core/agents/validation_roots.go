package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/gitprocess"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
)

// A host Owner consumes its last fence on reconciliation, before the ledger
// transaction. Keep the first observed proof across that crash window. Native
// checks instead retain their closed fence until ReleaseCheck.
type hostClosure struct {
	Attempt, Execution, Process uuid.UUID
	Stage, Proof                string
}

func closureProof(proof string) bool { return proof == "retained_job" || proof == "name_absent" }

func (c *hostClosure) load(root string) error {
	path := filepath.Join(root, "closure-"+c.Attempt.String())
	info, err := regularEntry(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || info.Size() > 512 {
		return ErrIntegrity
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, value := range []string{"retained_job", "name_absent"} {
		candidate := *c
		candidate.Proof = value
		want, err := json.Marshal(candidate)
		if err == nil && bytes.Equal(want, data) {
			if err := durable.SyncDir(root); err != nil {
				return err
			}
			*c = candidate
			return nil
		}
	}
	return ErrIntegrity
}

func (c *hostClosure) save(root string, result gitprocess.Result) error {
	if c.Process != result.RunID || c.Proof != "" {
		return nil
	}
	if !result.RootExited || !result.TreeClosed || !result.IOJoined || !closureProof(result.Proof) {
		return ErrIntegrity
	}
	return c.persist(root, result.Proof)
}

func (c *hostClosure) persist(root, proof string) error {
	candidate := *c
	candidate.Proof = proof
	data, err := json.Marshal(candidate)
	if err != nil {
		return err
	}
	tmp, _, err := writePrivateTemp(root, data)
	if err != nil {
		return err
	}
	defer removePrivateTemp(tmp)
	if err := durable.Rename(tmp, filepath.Join(root, "closure-"+c.Attempt.String())); err != nil {
		return err
	}
	*c = candidate
	return nil
}

func validationDirectory(root string) (os.FileInfo, error) {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, ErrUnavailable
	}
	return info, nil
}

func temporaryName(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	return ok && suffix != "" && strings.Trim(suffix, "0123456789") == ""
}

func closureEntry(entry os.DirEntry, attempt uuid.UUID) bool {
	// persist can be interrupted between writing the temp and renaming it.
	return entry.Type().IsRegular() && (entry.Name() == "closure-"+attempt.String() || temporaryName(entry.Name(), ".private-"))
}

// Only v<UUID> puts Prepared between host export and native open. The old
// mid-turn a<suffix> layout has the same directory names but no phase rule.
func checkAttemptLayout(root string, attempt uuid.UUID, prepared, closed bool) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	modern := strings.HasPrefix(filepath.Base(root), "v")
	host, native := false, false
	for _, entry := range entries {
		if modern && prepared && closureEntry(entry, attempt) {
			continue
		}
		if !entry.IsDir() || entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return ErrUnavailable
		}
		switch entry.Name() {
		case "h":
			host = true
		case "n":
			native = true
		default:
			return ErrUnavailable
		}
	}
	if modern && (native && !prepared || !host && (native || prepared && !closed)) {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) recordedCheck(ctx context.Context, policy, digest ledger.Digest) (ledger.CheckSpec, error) {
	body, err := s.store.ReadBody(ctx, policy)
	if err != nil {
		return ledger.CheckSpec{}, err
	}
	checks, actual, err := ledger.LoadWorkspaceChecks(body)
	if err == nil && actual == policy {
		for _, check := range checks.Checks {
			preimage, err := check.CheckPreimage()
			if err == nil && sha256.Sum256(preimage) == digest && check.Processes <= int64(^uint32(0)) {
				return check, nil
			}
		}
	}
	return ledger.CheckSpec{}, ErrUnavailable
}

// A recorded host process can be discharged only by its own Owner. The
// candidate build, seed build, converter build and conversion have independent
// jobs, even if an earlier one completed successfully in the same attempt.
func pendingHostStage(f *ledger.ValidationAttemptFinished) string {
	if f == nil || f.ClosureProof != "unconfirmed" {
		return ""
	}
	switch f.Reason {
	case "checks_build_recovery_pending":
		return "b"
	case "checks_seed_recovery_pending":
		return "g"
	case "checks_converter_recovery_pending":
		return "t"
	case "checks_conversion_recovery_pending":
		return "j"
	}
	return ""
}

type checkRecovery struct {
	process        uuid.UUID
	proof          string
	unboundProfile bool
}

func (r *checkRecovery) owner(ctx context.Context, root, path string, processes int64, claim *hostClosure) error {
	if claim != nil {
		if claim.Process == (uuid.UUID{}) {
			return ErrIntegrity
		}
		if err := claim.load(root); err != nil {
			return err
		}
	}
	info, err := validationDirectory(path)
	if err != nil {
		return err
	}
	if info != nil {
		owner, _, err := gitprocess.Open(ctx, path, gitprocess.Options{MaxConcurrent: 1, MaxDescendants: int(processes), RequireTree: true})
		if err != nil {
			return err
		}
		var save func(gitprocess.Result) error
		if claim != nil {
			save = func(result gitprocess.Result) error { return claim.save(root, result) }
		}
		report, err := owner.ReconcileWithProof(ctx, save)
		err = errors.Join(err, owner.Close())
		if err != nil || len(report.Pending) != 0 || report.Reservations != 0 {
			return errors.Join(err, gitprocess.ErrUnconfirmed)
		}
		if claim == nil && len(report.Closed) == 1 {
			closed := report.Closed[0]
			if closed.RootExited && closed.TreeClosed && closed.IOJoined && closureProof(closed.Proof) {
				r.process, r.proof = closed.RunID, closed.Proof
			}
		}
	}
	if claim != nil {
		if claim.Proof == "" {
			return gitprocess.ErrUnconfirmed
		}
		r.process, r.proof = claim.Process, claim.Proof
	}
	return nil
}

// Call without Service.mu. If any stage is uncertain, retain the entire
// attempt. An incomplete host walk never permits disposal of the native slot.
func recoverCheckRoots(ctx context.Context, paths validation.MidTurnPaths, attempt, execution uuid.UUID, processes int64, outstanding *ledger.ValidationAttemptFinished, nativeRun uuid.UUID) (checkRecovery, error) {
	var result checkRecovery
	stage := pendingHostStage(outstanding)
	var failures []error
	for _, path := range paths.HostOwners {
		var claim *hostClosure
		if filepath.Base(path) == stage {
			claim = &hostClosure{Attempt: attempt, Execution: execution, Process: outstanding.ProcessRunID, Stage: stage}
		}
		var host checkRecovery
		if err := host.owner(ctx, paths.Attempt, path, processes, claim); err != nil {
			failures = append(failures, err)
		} else if claim != nil || outstanding == nil && host.proof != "" {
			result = host
		}
	}
	if outstanding != nil && stage == "" {
		if outstanding.ProcessRunID == (uuid.UUID{}) || nativeRun != (uuid.UUID{}) && nativeRun != outstanding.ProcessRunID {
			return result, ErrIntegrity
		}
		nativeRun = outstanding.ProcessRunID
	}
	native, err := winexec.RecoverCheck(ctx, paths.Native, execution, nativeRun)
	result.unboundProfile = native.LeftoverProfile != ""
	if err != nil || native.RootID != execution || native.State != winexec.Closed || !native.ResourcesReusable {
		failures = append(failures, errors.Join(ErrUnavailable, err))
	} else if nativeRun != (uuid.UUID{}) && native.RunID != nativeRun {
		failures = append(failures, ErrIntegrity)
	} else if stage == "" && native.RunID != (uuid.UUID{}) && closureProof(native.Proof) {
		result.process, result.proof = native.RunID, native.Proof
	}
	if outstanding != nil && (result.process != outstanding.ProcessRunID || !closureProof(result.proof)) {
		failures = append(failures, ErrUnavailable)
	}
	return result, errors.Join(failures...)
}

func recoverLegacyValidation(ctx context.Context, root string, a validationAttempt, check ledger.CheckSpec) (checkRecovery, error) {
	processes := check.Processes
	var result checkRecovery
	entries, err := os.ReadDir(root)
	if err != nil {
		return result, err
	}
	subject, state := false, false
	for _, entry := range entries {
		name := entry.Name()
		if closureEntry(entry, a.queued.AttemptID) || check.Adapter == "python-unittest" && entry.Type().IsRegular() && (name == "driver.py" || name == "plan.json" || name == check.Canary.File) {
			continue
		}
		if !entry.IsDir() || entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return result, ErrUnavailable
		}
		switch name {
		case "subject":
			subject = true
			continue
		case "state":
			state = true
			continue
		case "export", "processes":
			continue
		}
		if !temporaryName(name, "seed-") {
			return result, ErrUnavailable
		}
		seed := filepath.Join(root, name)
		var scratch checkRecovery
		if err := scratch.owner(ctx, root, filepath.Join(seed, "processes"), processes, nil); err != nil {
			return result, err
		}
	}
	var claim *hostClosure
	if a.started != nil && !a.closed && (!subject || !state) {
		return result, ErrUnavailable
	}
	if !a.closed && a.finished != nil {
		claim = &hostClosure{Attempt: a.queued.AttemptID, Execution: a.queued.RunID, Process: a.finished.ProcessRunID, Stage: "processes"}
	}
	err = result.owner(ctx, root, filepath.Join(root, "processes"), processes, claim)
	return result, err
}

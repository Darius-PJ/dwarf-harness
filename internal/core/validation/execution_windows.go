package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/gitprocess"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
)

// The streams, private launch evidence and conversion share one allowance.
// The plan, overlay and worst-case integrity body were reserved in preparation.
type checkOutput struct {
	remaining                        int64
	stdout, stderr, events, manifest []byte
	complete, manifestComplete       bool
}

func (r *Runner) executeCheck(ctx context.Context, w *checkWork, notices MidTurnNotices) (err error) {
	a, s, p := w.a, w.s, w.prepared
	f := &s.finish
	python := a.Environment.Python != nil
	out := checkOutput{remaining: a.Check.OutputBytes - p.metadata, complete: true, manifest: p.manifest, manifestComplete: true}
	if s.midturn == nil {
		// The gate has no separate native_receipt kind. Reserve the envelope
		// here and charge the actual launch block exactly once after Run.
		out.remaining -= int64(len(`{"planned":,"native":}`))
	}
	if out.remaining <= 0 {
		f.Reason = "output_truncated"
		return ledger.ErrTooLarge
	}
	w.files = mergeOverlayFiles(w.files, p.pins)
	if err := verifyTree(ctx, w.subject, w.files, r.maxFiles); err != nil {
		f.Reason = "checks_integrity"
		return err
	}
	var req winexec.Request
	if python {
		req, err = r.stageRequest(ctx, w, out.remaining, notices.Started)
		if err != nil {
			return err
		}
	}
	if notices.Prepared != nil {
		inputs := MidTurnInputs{Inputs: cloneInputs(*s.inputs), MidTurnBinding: w.binding, BindingSHA256: a.Queued.BindingSHA256, NativeDirectory: w.paths.Native}
		if err := notices.Prepared(ctx, inputs); err != nil {
			return err
		}
	}
	bindCanaryResult(f, a.Check, p)
	if _, integrity := verifyFiles(ctx, w.subject, p.pins, r.limits.MaterializedBytes); integrity != "verified" {
		f.InputIntegrity, f.Reason = integrity, "checks_integrity"
		return ErrInvalid
	}
	work, cancel := context.WithTimeout(ctx, w.wall)
	defer cancel()
	defer func() {
		if stop := hostStopReason(work); stop != "" && s.safe {
			f.Outcome, f.Reason = "incomplete", stop
			if stop == "timeout" && f.Started {
				f.Outcome = "timeout"
			}
		}
		if !s.safe && f.Reason != "checks_cleanup_failed" {
			f.Outcome = "incomplete"
			if !strings.HasSuffix(f.Reason, "recovery_pending") {
				f.Reason = "recovery_pending"
			}
		}
		if !f.Started {
			return
		}
		// The aggregate budget can exceed one publishable body. Bound
		// each stream after combining all contributing stages.
		publish := func(kind string, data []byte, complete bool) {
			if len(data) > r.bodyLimit {
				data, complete = data[:r.bodyLimit], false
				if s.safe {
					f.Outcome, f.Reason = "incomplete", "output_truncated"
				}
			}
			s.artifact(kind, data, complete)
		}
		if !python {
			publish("stdout", out.stdout, out.complete)
		}
		publish("stderr", out.stderr, out.complete)
		publish("events", out.events, out.complete)
		publish("manifest", out.manifest, out.manifestComplete)
		s.artifact("overlay", p.overlay, true)
		slices.SortFunc(f.Artifacts, func(a, b ledger.ValidationArtifact) int { return strings.Compare(a.Kind, b.Kind) })
	}()
	id := a.Queued.RunID
	executor, err := winexec.OpenCheck(work, r.colonyRoot, w.paths.Native, id)
	if err != nil {
		if errors.Is(err, winexec.ErrCommandStorage) {
			f.Reason = "checks_storage_exposed"
		}
		// A failed open can leave a partial slot. Never sweep it as work.
		if _, statErr := os.Lstat(w.paths.Native); !os.IsNotExist(statErr) {
			s.safe = false
		}
		return err
	}
	s.cleanup = func() error { return winexec.ReleaseCheck(context.Background(), w.paths.Native, id) }
	defer func() {
		if executor != nil {
			if closeErr := executor.Close(); closeErr != nil {
				s.safe = false
				err = errors.Join(err, closeErr)
			}
		}
	}()
	var converter string
	var converterHash ledger.Digest
	if !python {
		converter, converterHash, err = r.buildCheck(work, w, &out)
		if err != nil || converter == "" {
			return err
		}
		if err := verifyTree(work, w.subject, w.files, r.maxFiles); err != nil {
			f.Reason = "checks_integrity"
			return err
		}
		req, err = r.stageRequest(work, w, out.remaining, notices.Started)
		if err != nil {
			return err
		}
	}
	deadline, _ := work.Deadline()
	wall := time.Until(deadline).Truncate(time.Millisecond)
	if err := work.Err(); err != nil {
		return err
	}
	if wall <= 0 {
		f.Outcome, f.Reason = "incomplete", "timeout"
		if f.Started {
			f.Outcome = "timeout"
		}
		return context.DeadlineExceeded
	}
	req.Deadline = deadline
	req.Limits.Wall, req.Limits.UserCPU = wall, wall*time.Duration(a.Environment.ValidationCPUUnits())
	if !python {
		req.Args = []string{"-test.v=test2json", "-test.run=" + w.pattern, "-test.timeout=" + wall.String(), "-test.count=1", "-test.paniconexit0"}
		if err := r.chargeRequest(w, &req); err != nil {
			return err
		}
	}
	if err := work.Err(); err != nil {
		return err
	}
	receipt, runErr := executor.Run(work, req)
	closeErr := executor.Close()
	executor = nil
	if receipt.State == winexec.NotAdmitted {
		s.safe = closeErr == nil
		if errors.Is(runErr, winexec.ErrCheckIntegrity) {
			f.Reason = "checks_integrity"
		}
		return errors.Join(runErr, closeErr, ErrInvalid)
	}
	w.recordNative(req, receipt, &out, int64(r.bodyLimit))
	resumed := receipt.RootID == id && validID(receipt.RunID) && receipt.RunID != id && receipt.RootPID > 0 && !receipt.ResumedUTC.IsZero()
	if resumed && f.Execution != nil {
		f.Execution.Sandbox = "ran"
	}
	closed := receipt.State == winexec.Closed && receipt.RootID == id && !receipt.RestartRequired
	s.safe = closed && receipt.ResourcesReusable && closeErr == nil
	if !s.safe {
		f.Outcome, f.Reason = "incomplete", "recovery_pending"
		if closed && !receipt.ResourcesReusable && !errors.Is(closeErr, winexec.ErrCloseFailed) {
			f.Reason = "checks_cleanup_failed"
		}
		return errors.Join(runErr, closeErr, ErrInvalid)
	}
	if !resumed {
		f.Outcome, f.Reason = "incomplete", "checks_sandbox_unavailable"
		if errors.Is(runErr, winexec.ErrCheckIntegrity) {
			f.Reason = "checks_integrity"
		}
		if receipt.Outcome == winexec.TimedOut {
			f.Reason = "timeout"
			if f.Started {
				f.Outcome = "timeout"
			}
			return nil
		}
		if receipt.Outcome == winexec.Canceled {
			f.Reason = "cancelled"
			return nil
		}
		return errors.Join(runErr, ErrInvalid)
	}
	r.checkIntegrity(work, w, req, receipt)
	if err := work.Err(); err != nil {
		return err
	}
	if receipt.CheckLimit != "" {
		f.Outcome, f.Reason = "incomplete", "checks_limit_"+receipt.CheckLimit
		return runErr
	}
	if receipt.Outcome == winexec.TimedOut || receipt.Outcome == winexec.Canceled || receipt.Outcome == winexec.Shutdown {
		f.Outcome, f.Reason = "incomplete", "cancelled"
		if receipt.Outcome == winexec.TimedOut {
			f.Outcome, f.Reason = "timeout", "timeout"
		}
		return nil
	}
	if receipt.Outcome == winexec.OutputExceeded || !w.facts.ReceiptComplete {
		f.Outcome, f.Reason = "incomplete", "output_truncated"
		return runErr
	}
	if f.InputIntegrity != "verified" || errors.Is(runErr, winexec.ErrCheckIntegrity) {
		f.Outcome, f.Reason = "incomplete", "checks_integrity"
		return runErr
	}
	// No conversion of partial streams or output from an unverified run.
	// A joined error containing ErrProcessExit is not the expected exit.
	if receipt.Outcome != winexec.Exited || !receipt.ExitCodeKnown || !receipt.RootExited || !receipt.TreeExited || !receipt.IOJoined || !receipt.UsageKnown || !out.complete || receipt.OutputState != winexec.CompleteSealed ||
		receipt.ExitCode != 0 && runErr != winexec.ErrProcessExit || receipt.ExitCode == 0 && runErr != nil {
		f.Outcome, f.Reason = "incomplete", "checks_execution_incomplete"
		return errors.Join(runErr, ErrInvalid)
	}
	if python {
		reducer := newUnittestReducer(a.Check, p.binding, a.Environment.ToolchainVersion)
		reducer.write(out.events)
		reducer.finish()
		reconcileUnittest(reducer, f, hostStopReason(work), false)
	} else {
		if err := r.convertCheck(work, w, converter, converterHash, receipt.Stdout, &out); err != nil {
			return err
		}
		if err := work.Err(); err != nil {
			return err
		}
		reducer := newGoReducer(a.Check, p.binding)
		reducer.write(out.events)
		reducer.finish()
		reconcileGo(reducer, f, hostStopReason(work), false)
	}
	bindCanaryResult(f, a.Check, p)
	return nil
}

func (r *Runner) buildCheck(ctx context.Context, w *checkWork, out *checkOutput) (string, ledger.Digest, error) {
	a, p, s := w.a, w.prepared, w.s
	f, paths := &s.finish, w.paths.HostOwners
	started := time.Now()
	seed, err := r.seedGoCache(ctx, w.host, paths[1], w.grace, a)
	w.facts.SeedStep, w.facts.Seeded = time.Since(started), seed.seeded
	if !seed.closed {
		w.hostPending("seed", seed.build)
		return "", ledger.Digest{}, errors.Join(err, ErrInvalid)
	}
	if err != nil {
		return "", ledger.Digest{}, err
	}
	build := hostCommand(ctx, paths[0], p.env.program, p.args, filepath.Join(w.subject, filepath.FromSlash(a.Check.WorkingDirectory)), p.env.values, nil, out.remaining, w.grace, a.Check.Processes)
	w.facts.HostBuild = build.elapsed
	out.remaining -= int64(len(build.stdout)) + int64(len(build.stderr))
	out.complete, out.stderr = build.complete, build.stderr
	if build.pid != 0 {
		f.Started = true
		applyHostFinish(f, build)
		f.RequiredResults = newGoReducer(a.Check, p.binding).results()
		if f.Execution != nil {
			f.Execution.HostBuild = "ran"
		}
	}
	if !build.succeeded() {
		// Failed-build JSON is a diagnostic, not a test event source.
		out.events = build.stdout
		f.Outcome, f.Reason = "infra_failure", "checks_build_unavailable"
		if !build.closed {
			w.hostPending("build", build)
		} else if build.overflow {
			f.Outcome, f.Reason = "incomplete", "output_truncated"
		} else if build.complete && build.pid != 0 && errors.Is(build.err, gitprocess.ErrExit) {
			f.Reason = "build_failed"
			return "", ledger.Digest{}, nil
		}
		return "", ledger.Digest{}, errors.Join(build.err, ErrInvalid)
	}
	out.stdout = build.stdout
	started = time.Now()
	path, hash, hit, provision := r.converter(ctx, a, w.grace, p.env, w.host, paths[2], &out.remaining)
	w.facts.ConverterLookup, w.facts.ConverterCacheHit, w.facts.ConverterBuild = time.Since(started), hit, provision.elapsed
	out.stdout, out.stderr = append(out.stdout, provision.stdout...), append(out.stderr, provision.stderr...)
	if provision.err != nil || !provision.closed || !provision.complete {
		out.complete = false
		f.Outcome, f.Reason = "incomplete", "checks_converter_unavailable"
		if !provision.closed {
			w.hostPending("converter", provision)
		} else if provision.overflow {
			f.Reason = "output_truncated"
		}
		return "", ledger.Digest{}, errors.Join(provision.err, ErrInvalid)
	}
	return path, hash, nil
}

func (w *checkWork) hostPending(stage string, h hostRun) {
	w.s.safe = false
	f := &w.s.finish
	f.Outcome, f.Reason = "incomplete", "checks_"+stage+"_recovery_pending"
	if h.pid != 0 {
		f.Started = true
		applyHostFinish(f, h)
		f.RequiredResults = newGoReducer(w.a.Check, w.prepared.binding).results()
	}
}

func (r *Runner) convertCheck(ctx context.Context, w *checkWork, path string, hash ledger.Digest, stdout []byte, out *checkOutput) error {
	f := &w.s.finish
	f.Outcome, f.Reason = "incomplete", "checks_conversion_failed"
	if out.remaining <= 0 {
		f.Reason, out.complete = "output_truncated", false
		return ledger.ErrTooLarge
	}
	relative, err := filepath.Rel(r.seedRoot, path)
	if err == nil {
		_, err = regularPath(r.seedRoot, filepath.ToSlash(relative), false)
	}
	var actual ledger.Digest
	if err == nil {
		actual, _, err = fileDigest(ctx, path, r.limits.MaterializedBytes)
	}
	if err != nil || actual != hash {
		if err == nil || errors.Is(err, ledger.ErrInvalid) || errors.Is(err, ledger.ErrTooLarge) || os.IsNotExist(err) {
			_ = removeConverter(filepath.Dir(path), nil)
		}
		out.complete = false
		return errors.Join(err, ErrInvalid)
	}
	converted := hostCommand(ctx, w.paths.HostOwners[3], path, []string{"-p", w.a.Check.Inventory[0].Package, "-t"}, w.host, w.prepared.env.values, bytes.NewReader(stdout), out.remaining, w.grace, w.a.Check.Processes)
	w.facts.Conversion = converted.elapsed
	out.events, out.stderr = converted.stdout, append(out.stderr, converted.stderr...)
	if !converted.succeeded() {
		out.complete = false
		if !converted.closed {
			w.hostPending("conversion", converted)
		} else if converted.overflow {
			f.Reason = "output_truncated"
		}
		return errors.Join(converted.err, ErrInvalid)
	}
	return nil
}

func (r *Runner) stageRequest(ctx context.Context, w *checkWork, remaining int64, started func(int)) (winexec.Request, error) {
	var req winexec.Request
	if remaining <= 0 {
		w.s.finish.Reason = "output_truncated"
		return req, ledger.ErrTooLarge
	}
	a, p := w.a, w.prepared
	cpu := a.Environment.ValidationCPUUnits()
	req.Started, req.Deadline = started, time.Now().Add(w.wall)
	req.Limits = winexec.Limits{Wall: w.wall, UserCPU: w.wall * time.Duration(cpu), CPUPercent: uint32(max(int64(1), min(int64(100), cpu*100/int64(runtime.NumCPU())))), JobCommitBytes: uint64(a.Environment.MemoryReservationBytes), Processes: uint32(a.Check.Processes), InputBytes: ^uint64(0), OutputBytes: uint64(remaining), StopGrace: w.grace}
	directory := filepath.Join("s", a.Check.WorkingDirectory)
	if a.Environment.Python == nil {
		directory = filepath.Join(directory, a.Check.Package)
	}
	req.Directory = winexec.TreePath{Tree: "work", Path: filepath.ToSlash(directory)}
	pins := make(map[string]bool, len(p.pins))
	for _, pin := range p.pins {
		pins[pin.Path] = true
	}
	for _, file := range w.files {
		path, err := regularPath(w.subject, file.Path, false)
		if err != nil {
			return req, err
		}
		req.WorkSeeds = append(req.WorkSeeds, winexec.InputFile{Path: "s/" + file.Path, Source: nativeSource(path, uint64(file.Bytes), file.SHA256), Protected: pins[file.Path]})
	}
	if a.Environment.Python == nil {
		binary := filepath.Join(w.host, "suite.exe")
		hash, size, err := fileDigest(ctx, binary, r.limits.MaterializedBytes)
		if err != nil {
			if errors.Is(err, ledger.ErrTooLarge) {
				w.s.finish.Reason = "checks_staging_capacity"
				return req, ErrNativeCapacity
			}
			return req, err
		}
		req.Program = "suite.exe"
		req.Files = []winexec.InputFile{{Path: req.Program, Source: nativeSource(binary, uint64(size), hash)}}
		var dirs []winexec.InputFile
		req.Variables, dirs = testVariables(a.Environment)
		req.WorkSeeds = append(req.WorkSeeds, dirs...)
		return req, nil // Charge after the remaining-time argument is known.
	}
	req.Program, req.Args, req.Variables = p.env.program, p.args, pythonVariables(a.Environment)
	toolchain, err := r.manifest(ctx, a.Environment.ToolchainManifestSHA256)
	if err != nil {
		return req, err
	}
	for _, file := range toolchain {
		path, err := regularPath(a.Environment.ToolchainRoot, file.Path, false)
		if err != nil {
			return req, err
		}
		req.Files = append(req.Files, winexec.InputFile{Path: "py/" + file.Path, Source: nativeSource(path, uint64(file.Bytes), file.SHA256)})
	}
	plan, err := json.Marshal(p.plan)
	if err != nil {
		return req, err
	}
	req.WorkSeeds = append(req.WorkSeeds,
		winexec.InputFile{Path: "r/driver.py", Data: []byte(unittestDriver), Protected: true},
		winexec.InputFile{Path: "r/plan.json", Data: plan, Protected: true},
		winexec.InputFile{Path: "r/" + a.Check.Canary.File, Data: p.canary, Protected: true},
		winexec.InputFile{Path: "state/home", Directory: true}, winexec.InputFile{Path: "state/temp", Directory: true}, winexec.InputFile{Path: "state/bytecode", Directory: true})
	err = r.chargeRequest(w, &req)
	return req, err
}

func (r *Runner) chargeRequest(w *checkWork, req *winexec.Request) error {
	charge, err := winexec.ChargedInput(*req)
	if err != nil {
		return err
	}
	if charge > uint64(r.limits.MaterializedBytes) || len(req.Files) > r.maxFiles-len(req.WorkSeeds) {
		w.s.finish.Reason = "checks_staging_capacity"
		return ErrNativeCapacity
	}
	req.Limits.InputBytes, w.facts.InputBytes = charge, charge
	for _, files := range [][]winexec.InputFile{req.Files, req.WorkSeeds} {
		for _, file := range files {
			if !file.Directory {
				w.facts.StagedFiles++
			}
			if file.Source != nil {
				w.facts.StagedBytes += file.Source.Bytes
			} else {
				w.facts.StagedBytes += uint64(len(file.Data))
			}
		}
	}
	return nil
}

func (w *checkWork) recordNative(req winexec.Request, receipt winexec.Receipt, out *checkOutput, bodyLimit int64) {
	facts, f := &w.facts, &w.s.finish
	facts.RunID, facts.Setup, facts.Execution, facts.Stop = receipt.RunID, receipt.Setup, receipt.Execution, receipt.Stop
	facts.State = "quarantined"
	if receipt.State == winexec.Closed {
		facts.State = "closed"
	}
	facts.WorkingDirectoryLength = len(utf16.Encode([]rune(receipt.WorkingDirectory))) + 1
	for i, files := range [][]winexec.InputFile{req.Files, req.WorkSeeds} {
		tree := []string{"input", "work"}[i]
		for _, file := range files {
			path := filepath.Join(w.paths.Native, "runs", receipt.RunID.String(), tree, filepath.FromSlash(file.Path))
			facts.LongestStagedPath = max(facts.LongestStagedPath, len(utf16.Encode([]rune(path)))+1)
		}
	}
	if receipt.RootPID > 0 {
		f.Started, f.RootPID, f.ProcessRunID = true, int64(receipt.RootPID), receipt.RunID
		f.RootExited, f.TreeClosed, f.IOJoined = receipt.RootExited, receipt.TreeExited, receipt.IOJoined
		f.ClosureProof = "unconfirmed"
		if receipt.State == winexec.Closed && f.RootExited && f.TreeClosed && f.IOJoined {
			f.ClosureProof = "live"
		}
		f.ExitKnown, f.ExitCode = receipt.ExitCodeKnown, nil
		if f.ExitKnown {
			code := int64(receipt.ExitCode)
			f.ExitCode = &code
		}
		f.RequiredResults = nil
		for _, n := range w.a.Check.Inventory {
			f.RequiredResults = append(f.RequiredResults, ledger.ValidationRequiredResult{Package: n.Package, Name: n.Name, Outcome: "missing"})
		}
	}
	if receipt.WorkIntegrity == "changed" {
		f.InputIntegrity = "changed"
	}
	out.remaining -= int64(len(receipt.Stdout)) + int64(len(receipt.Stderr))
	if w.a.Environment.Python != nil {
		out.events = receipt.Stdout
	} else {
		out.stdout = append(out.stdout, receipt.Stdout...)
	}
	out.stderr = append(out.stderr, receipt.Stderr...)
	out.complete = out.complete && receipt.OutputComplete
	receipt.Stdout, receipt.Stderr = nil, nil
	data, err := json.Marshal(struct {
		winexec.Receipt
		Limits winexec.Limits
	}{receipt, req.Limits})
	n := min(int64(len(data)), max(out.remaining, 0), bodyLimit)
	facts.ReceiptComplete = err == nil && n == int64(len(data))
	facts.Receipt = data[:n]
	out.remaining -= int64(len(facts.Receipt))
	if w.s.midturn == nil {
		out.manifest = append([]byte(`{"planned":`), out.manifest...)
		out.manifest = append(out.manifest, `,"native":`...)
		out.manifest = append(out.manifest, facts.Receipt...)
		out.manifestComplete = facts.ReceiptComplete
		if out.manifestComplete {
			out.manifest = append(out.manifest, '}')
		}
	}
}

// A native observation must be present exactly once for each protected seed,
// including the three Python controls outside the defining-file manifest.
func (r *Runner) checkIntegrity(ctx context.Context, w *checkWork, req winexec.Request, receipt winexec.Receipt) {
	p, f := w.prepared, &w.s.finish
	actual, hostState := verifyFiles(ctx, w.subject, p.pins, r.limits.MaterializedBytes)
	state := hostState
	template, err := r.store.ReadBody(ctx, w.a.Check.Canary.TemplateSHA256)
	if err != nil && state == "verified" {
		state = "unavailable"
	} else if err == nil && !bytes.Equal(w.template, template) {
		state = "changed"
	}
	observed := make(map[int]winexec.SeedObservation, len(receipt.Observations))
	for _, o := range receipt.Observations {
		observed[o.Ordinal] = o
	}
	want := len(p.pins)
	if w.a.Environment.Python != nil {
		want += 3
	}
	complete := len(observed) == want && len(receipt.Observations) == want
	nativeChanged := false
	var pins []ledger.ValidationFile
	for ordinal, seed := range req.WorkSeeds {
		if !seed.Protected {
			continue
		}
		o, ok := observed[ordinal]
		if !ok || o.Bytes > 1<<63-1 {
			complete = false
			continue
		}
		delete(observed, ordinal)
		if seed.Source == nil {
			if o.Bytes != uint64(len(seed.Data)) || o.SHA256 != sha256.Sum256(seed.Data) {
				nativeChanged = true
			}
			continue
		}
		if o.Bytes != seed.Source.Bytes || o.SHA256 != seed.Source.SHA256 {
			nativeChanged = true
		}
		path := strings.TrimPrefix(seed.Path, "s/")
		i, ok := slices.BinarySearchFunc(p.pins, path, func(pin ledger.ValidationFile, name string) int { return strings.Compare(pin.Path, name) })
		if !ok {
			complete = false
			continue
		}
		pins = append(pins, ledger.ValidationFile{Path: path, Mode: p.pins[i].Mode, Bytes: int64(o.Bytes), SHA256: o.SHA256})
	}
	complete = complete && len(observed) == 0 && len(pins) == len(p.pins) && len(actual) == len(p.pins)
	if nativeChanged || receipt.WorkIntegrity == "changed" {
		state = "changed"
	} else if state == "verified" && (!complete || receipt.WorkIntegrity != "verified") {
		state = "unavailable"
	}
	if !nativeChanged && receipt.WorkIntegrity == "verified" && hostState == "changed" && complete {
		pins = actual
	}
	body, err := manifestBytes(pins)
	if err != nil && state == "verified" {
		state = "unavailable"
	}
	f.InputIntegrity = state
	if err != nil {
		return
	}
	w.s.artifact("integrity", body, complete && state != "missing" && state != "unavailable")
}

package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/gitprocess"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
)

type converterEntry struct {
	done   chan struct{}
	path   string
	digest ledger.Digest
}

var converters = struct {
	sync.Mutex
	entries map[string]*converterEntry
}{entries: map[string]*converterEntry{}}

func (r *Runner) runMidTurn(ctx context.Context, a MidTurnAttempt, n MidTurnNotices) (result Result, resultErr error) {
	if ctx == nil || a.Captured == nil || a.Bind == nil || a.StopGrace <= 0 || a.StopGrace%time.Millisecond != 0 || a.Deadline.IsZero() {
		return result, ErrInvalid
	}
	python := false
	switch {
	case a.Check.Adapter == "go-test-json" && a.Check.AdapterVersion == 1:
	case a.Check.Adapter == "python-unittest" && a.Check.AdapterVersion == 1:
		python = true
	default:
		return result, ErrAdapterUnsupported
	}
	q := ledger.ValidationAttemptQueued{ValidationID: a.ValidationID, AttemptID: a.AttemptID, RunID: a.RunID,
		CheckSHA256: a.CheckSHA256, EnvironmentSHA256: a.EnvironmentSHA256, InventorySHA256: a.InventorySHA256,
		RunnerSHA256: a.RunnerSHA256, AdapterSHA256: a.AdapterSHA256, BindingSHA256: a.RunnerSHA256}
	if err := r.preflightPins(q, a.Check, a.Environment); err != nil {
		return result, err
	}
	var pattern string
	var err error
	if !python {
		pattern, err = goTestPattern(a.Check)
		if err != nil {
			return result, errors.Join(ErrAdapterUnsupported, err)
		}
	}
	if a.Check.WallMS > int64((1<<63-1)/time.Millisecond) {
		return result, ErrInvalid
	}
	wall := min(time.Duration(a.Check.WallMS)*time.Millisecond, time.Until(a.Deadline)-a.StopGrace)
	wall = wall.Truncate(time.Millisecond)
	if wall <= 0 {
		return result, context.DeadlineExceeded
	}
	if int64(wall) > (1<<63-1)/a.Environment.ValidationCPUUnits() {
		return result, ErrInvalid
	}
	s := &resultState{safe: true, bodies: map[ledger.Digest][]byte{}, midturn: &MidTurnFacts{State: "not_started"}}
	s.finish = ledger.ValidationAttemptFinished{ValidationID: a.ValidationID, AttemptID: a.AttemptID, RunID: a.RunID,
		Outcome: "infra_failure", Reason: "environment_unavailable", ClosureProof: "not_started", InputIntegrity: "unavailable",
		Canary: ledger.ValidationCanaryResult{State: "not_run", TemplateSHA256: a.Check.Canary.TemplateSHA256}, RequiredResults: []ledger.ValidationRequiredResult{}, Artifacts: []ledger.ValidationArtifact{}}
	result = Result{state: s}
	began := time.Now()
	defer func() { s.midturn.Elapsed = time.Since(began) }()
	workCtx, cancel := context.WithDeadline(ctx, a.Deadline.Add(-a.StopGrace))
	defer cancel()
	expectedTemplate, err := CanaryTemplate(a.Check.Adapter, a.Check.AdapterVersion)
	if err != nil {
		return result, err
	}
	template, err := r.store.ReadBody(workCtx, a.Check.Canary.TemplateSHA256)
	if err != nil || !bytes.Equal(template, expectedTemplate) || sha256.Sum256(template) != a.Check.Canary.TemplateSHA256 {
		s.finish.Reason = "definition_unavailable"
		return result, errors.Join(ErrInvalid, err)
	}
	dependencies, err := r.verifyEnvironment(workCtx, a.Environment, a.DependencyRoot)
	if err != nil {
		return result, err
	}
	captureRoot := filepath.Dir(a.Captured.Directory())
	rel, err := filepath.Rel(r.runsRoot, captureRoot)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || strings.ContainsAny(rel, `/\`) {
		return result, ErrInvalid
	}
	paths := MidTurnLayout(captureRoot, a.RunID)
	root := paths.Attempt
	if err := os.Mkdir(root, 0700); err != nil {
		return result, err
	}
	s.root, s.rootInfo = root, nil
	s.rootInfo, err = os.Lstat(root)
	if err != nil {
		return result, err
	}
	host := filepath.Dir(paths.HostOwners[0])
	subject := filepath.Join(host, "s")
	if err := os.MkdirAll(subject, 0700); err != nil {
		return result, err
	}
	files, err := r.copyCaptured(workCtx, a, subject)
	if err != nil {
		s.finish.Reason = "subject_unavailable"
		return result, err
	}
	nativeRoot := paths.Native
	executor, err := winexec.Open(workCtx, nativeRoot)
	if err != nil {
		return result, err
	}
	defer func() {
		if err := executor.Close(); err != nil {
			cleanupPending := s.midturn.State == "closed" && errors.Is(err, winexec.ErrCleanupPending) &&
				!errors.Is(err, winexec.ErrQuarantined) && !errors.Is(err, winexec.ErrCloseFailed)
			if !cleanupPending {
				s.safe = false
				if s.finish.Started {
					s.finish.Outcome, s.finish.Reason, s.finish.ClosureProof = "incomplete", "recovery_pending", "unconfirmed"
				}
			}
			resultErr = errors.Join(resultErr, err)
		}
	}()
	rootID, err := executor.Identity()
	if err != nil {
		return result, err
	}
	facts := s.midturn
	facts.RootID, facts.Directory = rootID, nativeRoot
	bindingFacts := MidTurnBinding{NativeRootID: rootID, RunnerSHA256: a.RunnerSHA256, AdapterSHA256: a.AdapterSHA256,
		MaterializedManifestSHA256: a.Captured.MaterializedManifestSHA256(), WallMS: wall.Milliseconds(), StopGraceMS: a.StopGrace.Milliseconds()}
	q.BindingSHA256, err = a.Bind(workCtx, bindingFacts)
	if err != nil || q.BindingSHA256 == (ledger.Digest{}) {
		return result, errors.Join(ErrInvalid, err)
	}
	binary := filepath.Join(host, "suite.exe")
	var buildArgs []string
	if !python {
		buildArgs = []string{"test", "-c", "-vet=off", "-json", "-p=1", "-o", binary, a.Check.Package}
	}
	attempt := Attempt{Queued: q, Check: a.Check, Environment: a.Environment, DependencyRoot: a.DependencyRoot}
	p, err := r.prepareAttempt(workCtx, host, subject, attempt, dependencies, buildArgs, true)
	if err != nil {
		s.finish.Reason, s.finish.InputIntegrity = p.reason, p.integrity
		return result, err
	}
	if p.metadata+int64(len(p.overlay)) >= a.Check.OutputBytes {
		return result, ledger.ErrTooLarge
	}
	remaining := a.Check.OutputBytes - p.metadata - int64(len(p.overlay))
	s.inputs = &Inputs{Started: ledger.ValidationAttemptStarted{ValidationID: a.ValidationID, AttemptID: a.AttemptID, RunID: a.RunID,
		MaterializedManifestSHA256: a.Captured.MaterializedManifestSHA256(), OverlaySHA256: sha256.Sum256(p.overlay),
		CanarySHA256: sha256.Sum256(p.canary), NonceSHA256: p.nonceHash, ConcreteEnvironmentSHA256: p.env.digest},
		MaterializedManifest: a.Captured.MaterializedManifest(), OverlayManifest: bytes.Clone(p.overlay)}
	s.finish.InputIntegrity = p.integrity
	var request winexec.Request
	if python {
		nativeWall := min(wall, time.Until(a.Deadline)-a.StopGrace).Truncate(time.Millisecond)
		if nativeWall <= 0 {
			return result, context.DeadlineExceeded
		}
		request, err = r.pythonMidTurnRequest(workCtx, a, p, subject, files, nativeWall, remaining, n.Started)
		if err != nil {
			return result, err
		}
		for _, file := range append(slices.Clone(request.Files), request.WorkSeeds...) {
			if !file.Directory {
				facts.StagedFiles++
			}
			if file.Source != nil {
				facts.StagedBytes += file.Source.Bytes
			} else {
				facts.StagedBytes += uint64(len(file.Data))
			}
		}
		facts.InputBytes, err = winexec.ChargedInput(request)
		if err != nil {
			return result, err
		}
		if facts.InputBytes > uint64(r.limits.MaterializedBytes) || len(request.Files)+len(request.WorkSeeds) > r.maxFiles {
			return result, ErrNativeCapacity
		}
		request.Limits.InputBytes = facts.InputBytes
	}
	if n.Prepared != nil {
		if err := n.Prepared(workCtx, MidTurnInputs{Inputs: cloneInputs(*s.inputs), MidTurnBinding: bindingFacts, BindingSHA256: q.BindingSHA256, NativeDirectory: nativeRoot}); err != nil {
			return result, err
		}
	}
	_, integrity := verifyFiles(workCtx, subject, p.pins, r.limits.MaterializedBytes)
	if integrity != "verified" {
		s.finish.InputIntegrity = integrity
		return result, ErrInvalid
	}
	s.artifact("overlay", p.overlay, true)
	var stdout, stderr, events []byte
	var reconcile func()
	outputComplete := true
	defer func() {
		if !s.finish.Started {
			return
		}
		s.finish.InputIntegrity = "unavailable"
		if s.safe {
			// Integrity describes the staged host copy, not writable child work.
			actual, integrity := verifyFiles(context.WithoutCancel(ctx), subject, p.pins, r.limits.MaterializedBytes)
			s.finish.InputIntegrity = integrity
			templateNow, templateErr := r.store.ReadBody(context.WithoutCancel(ctx), a.Check.Canary.TemplateSHA256)
			if templateErr != nil || !bytes.Equal(templateNow, template) {
				s.finish.InputIntegrity = "changed"
			}
			integrityBytes, integrityErr := manifestBytes(actual)
			if integrityErr != nil {
				s.finish.InputIntegrity = "unavailable"
			} else {
				s.artifact("integrity", integrityBytes, integrity != "missing" && integrity != "unavailable")
			}
		}
		if reconcile != nil {
			reconcile()
		}
		if !python {
			s.artifact("stdout", stdout, outputComplete)
		}
		s.artifact("stderr", stderr, outputComplete)
		s.artifact("events", events, outputComplete)
		s.artifact("manifest", p.manifest, true)
		slices.SortFunc(s.finish.Artifacts, func(a, b ledger.ValidationArtifact) int { return strings.Compare(a.Kind, b.Kind) })
	}()
	var converter string
	var converterHash ledger.Digest
	if !python {
		seedStarted := time.Now()
		seed, seedErr := r.seedGoCache(workCtx, host, paths.HostOwners[1], a.StopGrace, attempt)
		facts.SeedStep, facts.Seeded = time.Since(seedStarted), seed.seeded
		s.safe = seed.closed
		if !seed.closed && seed.build.Started {
			seed.build.ValidationID, seed.build.AttemptID, seed.build.RunID = a.ValidationID, a.AttemptID, a.RunID
			seed.build.InputIntegrity, seed.build.Artifacts, seed.build.Canary = s.finish.InputIntegrity, s.finish.Artifacts, s.finish.Canary
			s.finish = seed.build
			s.finish.Outcome, s.finish.Reason, s.finish.ClosureProof = "incomplete", "recovery_pending", "unconfirmed"
			s.finish.RequiredResults = newGoReducer(a.Check, p.binding).results()
			bindCanaryResult(&s.finish, a.Check, p)
		}
		if seedErr != nil || !seed.closed {
			return result, seedErr
		}
		build := hostCommand(workCtx, paths.HostOwners[0], p.env.program, buildArgs, filepath.Join(subject, filepath.FromSlash(a.Check.WorkingDirectory)), p.env.values, nil, remaining, a.StopGrace, a.Check.Processes)
		facts.HostBuild = build.elapsed
		remaining -= int64(len(build.stdout) + len(build.stderr))
		stdout, stderr = append(stdout, build.stdout...), append(stderr, build.stderr...)
		s.safe = build.closed
		outputComplete = build.complete
		if build.pid != 0 {
			s.finish.Started = true
			applyHostFinish(&s.finish, build)
			s.finish.RequiredResults = newGoReducer(a.Check, p.binding).results()
			bindCanaryResult(&s.finish, a.Check, p)
		}
		if !build.closed || build.err != nil || build.result.ExitCode != 0 {
			reducer := newGoReducer(a.Check, p.binding)
			reducer.write(build.stdout)
			reducer.finish()
			if build.pid != 0 {
				reconcile = func() {
					reconcileGo(reducer, &s.finish, hostStopReason(ctx, workCtx), build.overflow)
					bindCanaryResult(&s.finish, a.Check, p)
				}
			}
			events = bytes.Clone(build.stdout)
			// Build events already occupy stdout; retain one body, not two charges.
			stdout = nil
			bindCanaryResult(&s.finish, a.Check, p)
			if build.closed && build.pid != 0 {
				return result, nil
			}
			return result, build.err
		}
		converterStarted := time.Now()
		var hit bool
		var provision hostRun
		converter, converterHash, hit, provision = r.converter(workCtx, a, p.env, host, paths.HostOwners[2], &remaining)
		facts.ConverterLookup, facts.ConverterCacheHit, facts.ConverterBuild = time.Since(converterStarted), hit, provision.elapsed
		stdout, stderr = append(stdout, provision.stdout...), append(stderr, provision.stderr...)
		s.safe = s.safe && provision.closed
		outputComplete = outputComplete && provision.complete
		if provision.err != nil {
			s.finish.Outcome, s.finish.Reason = "incomplete", "invalid_output"
			if !s.safe {
				s.finish.Reason, s.finish.ClosureProof = "recovery_pending", "unconfirmed"
			}
			s.finish.RequiredResults = newGoReducer(a.Check, p.binding).results()
			bindCanaryResult(&s.finish, a.Check, p)
			return result, provision.err
		}
		files = mergeOverlayFiles(files, p.pins)
		if err := verifyTree(workCtx, subject, files, r.maxFiles); err != nil {
			return result, err
		}
		binaryHash, binaryBytes, err := fileDigest(workCtx, binary, r.limits.MaterializedBytes)
		if err != nil {
			return result, errors.Join(ErrNativeCapacity, err)
		}
		nativeWall := min(wall, time.Until(a.Deadline)-a.StopGrace).Truncate(time.Millisecond)
		if nativeWall <= 0 {
			return result, context.DeadlineExceeded
		}
		request = winexec.Request{Program: "suite.exe", Files: []winexec.InputFile{{Path: "suite.exe", Source: nativeSource(binary, uint64(binaryBytes), binaryHash)}},
			Args:      []string{"-test.v=test2json", "-test.run=" + pattern, "-test.timeout=" + nativeWall.String(), "-test.count=1", "-test.paniconexit0"},
			Directory: winexec.TreePath{Tree: "work", Path: filepath.ToSlash(filepath.Join("s", a.Check.WorkingDirectory, a.Check.Package))}, Deadline: a.Deadline,
			Limits: winexec.Limits{Wall: nativeWall, UserCPU: nativeWall * time.Duration(a.Environment.ValidationCPUUnits()), CPUPercent: uint32(max(int64(1), min(int64(100), a.Environment.ValidationCPUUnits()*100/int64(runtime.NumCPU())))),
				JobCommitBytes: uint64(a.Environment.MemoryReservationBytes), Processes: uint32(a.Check.Processes), InputBytes: ^uint64(0), OutputBytes: uint64(max(remaining, 1)), StopGrace: a.StopGrace},
			Started: n.Started}
		for _, file := range files {
			path, pathErr := regularPath(subject, file.Path, false)
			if pathErr != nil {
				return result, pathErr
			}
			request.WorkSeeds = append(request.WorkSeeds, winexec.InputFile{Path: "s/" + file.Path, Source: nativeSource(path, uint64(file.Bytes), file.SHA256)})
			facts.StagedBytes += uint64(file.Bytes)
		}
		facts.StagedBytes += uint64(binaryBytes)
		facts.StagedFiles = len(files) + 1
		var directories []winexec.InputFile
		request.Variables, directories = testVariables(a.Environment)
		request.WorkSeeds = append(request.WorkSeeds, directories...)
		facts.InputBytes, err = winexec.ChargedInput(request)
		if err != nil {
			return result, err
		}
		if facts.InputBytes > uint64(r.limits.MaterializedBytes) || facts.StagedFiles+len(directories) > r.maxFiles {
			return result, ErrNativeCapacity
		}
		request.Limits.InputBytes = facts.InputBytes
	} else {
		nativeWall := min(wall, time.Until(a.Deadline)-a.StopGrace).Truncate(time.Millisecond)
		if nativeWall <= 0 {
			return result, context.DeadlineExceeded
		}
		request.Limits.Wall = nativeWall
		request.Limits.UserCPU = nativeWall * time.Duration(a.Environment.ValidationCPUUnits())
	}
	receipt, nativeErr := executor.Run(workCtx, request)
	if python && receipt.RootPID == 0 && hostStopReason(ctx, workCtx) == "" && receipt.Outcome != winexec.Canceled && receipt.Outcome != winexec.TimedOut && receipt.Outcome != winexec.Shutdown {
		s.finish.Reason = "launch_failed"
	}
	if receipt.State == winexec.NotAdmitted {
		return result, nativeErr
	}
	facts.RunID, facts.Setup, facts.Execution, facts.Stop = receipt.RunID, receipt.Setup, receipt.Execution, receipt.Stop
	facts.State = "quarantined"
	if receipt.State == winexec.Closed {
		facts.State = "closed"
	}
	s.safe = receipt.State == winexec.Closed
	if s.safe && !receipt.ResourcesReusable {
		s.cleanup = func() error { _, err := recoverMidTurn(context.Background(), nativeRoot, rootID); return err }
	}
	facts.WorkingDirectoryLength = len(utf16.Encode([]rune(receipt.WorkingDirectory))) + 1
	for i, files := range [][]winexec.InputFile{request.Files, request.WorkSeeds} {
		tree := "input"
		if i == 1 {
			tree = "work"
		}
		for _, file := range files {
			length := len(utf16.Encode([]rune(filepath.Join(nativeRoot, "runs", receipt.RunID.String(), tree, filepath.FromSlash(file.Path))))) + 1
			facts.LongestStagedPath = max(facts.LongestStagedPath, length)
		}
	}
	remaining -= int64(len(receipt.Stdout) + len(receipt.Stderr))
	if python {
		events = receipt.Stdout
	} else {
		stdout = append(stdout, receipt.Stdout...)
	}
	stderr = append(stderr, receipt.Stderr...)
	outputComplete = outputComplete && receipt.OutputComplete
	diagnostic := struct {
		winexec.Receipt
		Limits winexec.Limits
	}{receipt, request.Limits}
	diagnostic.Stdout, diagnostic.Stderr = nil, nil
	facts.Receipt, err = json.Marshal(diagnostic)
	facts.ReceiptComplete = err == nil && int64(len(facts.Receipt)) <= remaining
	facts.Receipt = facts.Receipt[:min(int64(len(facts.Receipt)), max(remaining, 0))]
	remaining -= int64(len(facts.Receipt))
	if receipt.RootPID != 0 {
		s.finish.Started = true
		s.finish.RootPID, s.finish.ProcessRunID = int64(receipt.RootPID), receipt.RunID
		s.finish.RootExited, s.finish.TreeClosed, s.finish.IOJoined = receipt.RootExited, receipt.TreeExited, receipt.IOJoined
		s.finish.ClosureProof = "unconfirmed"
		if receipt.State == winexec.Closed {
			s.finish.ClosureProof = "live"
		}
		s.finish.ExitKnown = receipt.ExitCodeKnown
		s.finish.ExitCode = nil
		if receipt.ExitCodeKnown {
			code := int64(receipt.ExitCode)
			s.finish.ExitCode = &code
		}
	}
	if python && receipt.RootPID == 0 {
		return result, errors.Join(nativeErr, err)
	}
	var reducer eventReducer
	conversionOK := python
	if python {
		reducer = newUnittestReducer(a.Check, p.binding, a.Environment.ToolchainVersion)
		reducer.write(events)
	} else {
		reducer = newGoReducer(a.Check, p.binding)
	}
	if !python && remaining > 0 && workCtx.Err() == nil {
		relative, pathErr := filepath.Rel(r.seedRoot, converter)
		if pathErr == nil {
			_, pathErr = regularPath(r.seedRoot, filepath.ToSlash(relative), false)
		}
		if pathErr == nil {
			hash, _, hashErr := fileDigest(workCtx, converter, r.limits.MaterializedBytes)
			if hashErr == nil && hash == converterHash {
				converted := hostCommand(workCtx, paths.HostOwners[3], converter, []string{"-p", a.Check.Inventory[0].Package, "-t"}, host, p.env.values, bytes.NewReader(receipt.Stdout), remaining, a.StopGrace, a.Check.Processes)
				facts.Conversion = converted.elapsed
				s.safe = s.safe && converted.closed
				outputComplete = outputComplete && converted.complete
				events = converted.stdout
				stderr = append(stderr, converted.stderr...)
				reducer.write(events)
				conversionOK = converted.closed && converted.complete && converted.err == nil && converted.result.ExitCode == 0
			} else if hashErr == nil || errors.Is(hashErr, ledger.ErrTooLarge) || os.IsNotExist(hashErr) {
				_ = removeConverter(filepath.Dir(converter), nil)
			}
		} else if errors.Is(pathErr, ledger.ErrInvalid) || os.IsNotExist(pathErr) {
			_ = removeConverter(filepath.Dir(converter), nil)
		}
	}
	reducer.finish()
	reconcile = func() {
		stop := hostStopReason(ctx, workCtx)
		if receipt.Outcome == winexec.TimedOut {
			stop = "timeout"
		}
		if receipt.Outcome == winexec.Canceled || receipt.Outcome == winexec.Shutdown {
			stop = "cancelled"
		}
		switch reducer := reducer.(type) {
		case *goReducer:
			reconcileGo(reducer, &s.finish, stop, !outputComplete || !conversionOK || !facts.ReceiptComplete)
		case *unittestReducer:
			reconcileUnittest(reducer, &s.finish, stop, !outputComplete || !facts.ReceiptComplete)
		}
		bindCanaryResult(&s.finish, a.Check, p)
		if !s.safe {
			s.finish.Outcome, s.finish.Reason, s.finish.ClosureProof = "incomplete", "recovery_pending", "unconfirmed"
		}
		if s.finish.Outcome != "passed" && receipt.RootPID != 0 && receipt.UsageKnown &&
			(receipt.Usage.User100ns >= uint64(request.Limits.UserCPU/(100*time.Nanosecond)) ||
				receipt.Usage.PeakJobMemoryBytes >= request.Limits.JobCommitBytes ||
				receipt.Usage.TotalProcesses >= request.Limits.Processes) {
			s.finish.Reason = "checks_native_limit"
		}
	}
	if receipt.Outcome == winexec.Exited && errors.Is(nativeErr, winexec.ErrProcessExit) {
		nativeErr = nil
	}
	return result, errors.Join(nativeErr, err)
}

func (r *Runner) pythonMidTurnRequest(ctx context.Context, a MidTurnAttempt, p preparedAttempt, subject string, files []ledger.ValidationFile, wall time.Duration, remaining int64, started func(int)) (winexec.Request, error) {
	request := winexec.Request{Program: p.env.program, Args: p.args,
		Directory: winexec.TreePath{Tree: "work", Path: filepath.ToSlash(filepath.Join("s", filepath.FromSlash(a.Check.WorkingDirectory)))},
		Variables: pythonVariables(a.Environment), Deadline: a.Deadline, Started: started,
		Limits: winexec.Limits{Wall: wall, UserCPU: wall * time.Duration(a.Environment.ValidationCPUUnits()), CPUPercent: uint32(max(int64(1), min(int64(100), a.Environment.ValidationCPUUnits()*100/int64(runtime.NumCPU())))),
			JobCommitBytes: uint64(a.Environment.MemoryReservationBytes), Processes: uint32(a.Check.Processes), InputBytes: ^uint64(0), OutputBytes: uint64(max(remaining, 1)), StopGrace: a.StopGrace}}
	toolchain, err := r.manifest(ctx, a.Environment.ToolchainManifestSHA256)
	if err != nil {
		return request, err
	}
	for _, file := range toolchain {
		path, err := regularPath(a.Environment.ToolchainRoot, file.Path, false)
		if err != nil {
			return request, err
		}
		request.Files = append(request.Files, winexec.InputFile{Path: "py/" + file.Path, Source: nativeSource(path, uint64(file.Bytes), file.SHA256)})
	}
	files = mergeOverlayFiles(files, p.pins)
	if err := verifyTree(ctx, subject, files, r.maxFiles); err != nil {
		return request, err
	}
	for _, file := range files {
		path, err := regularPath(subject, file.Path, false)
		if err != nil {
			return request, err
		}
		request.WorkSeeds = append(request.WorkSeeds, winexec.InputFile{Path: "s/" + file.Path, Source: nativeSource(path, uint64(file.Bytes), file.SHA256)})
	}
	plan, err := json.Marshal(p.plan)
	if err != nil {
		return request, err
	}
	request.WorkSeeds = append(request.WorkSeeds,
		winexec.InputFile{Path: "r/driver.py", Data: []byte(unittestDriver)},
		winexec.InputFile{Path: "r/plan.json", Data: plan},
		winexec.InputFile{Path: "r/" + a.Check.Canary.File, Data: p.canary},
		winexec.InputFile{Path: "state/home", Directory: true},
		winexec.InputFile{Path: "state/temp", Directory: true},
		winexec.InputFile{Path: "state/bytecode", Directory: true})
	return request, nil
}

func pythonVariables(e ledger.EnvironmentSpec) []winexec.Variable {
	variables := []winexec.Variable{{Name: "USERPROFILE", Path: &winexec.TreePath{Tree: "work", Path: "state/home"}}}
	for _, v := range e.Variables {
		variable := winexec.Variable{Name: v.Name, Value: v.Value}
		if v.Value == nil {
			variable.Path = &winexec.TreePath{Tree: "work", Path: "state/" + v.RunPath}
		}
		variables = append(variables, variable)
	}
	slices.SortFunc(variables, func(a, b winexec.Variable) int { return strings.Compare(a.Name, b.Name) })
	return variables
}

func bindCanaryResult(f *ledger.ValidationAttemptFinished, c ledger.CheckSpec, p preparedAttempt) {
	f.Canary.TemplateSHA256, f.Canary.CanarySHA256, f.Canary.NonceSHA256 = c.Canary.TemplateSHA256, sha256.Sum256(p.canary), p.nonceHash
}

func applyHostFinish(f *ledger.ValidationAttemptFinished, h hostRun) {
	f.RootPID, f.ProcessRunID = int64(h.pid), h.result.RunID
	f.RootExited, f.TreeClosed, f.IOJoined = h.result.RootExited, h.result.TreeClosed, h.result.IOJoined
	f.ClosureProof = "unconfirmed"
	if h.closed {
		f.ClosureProof = "live"
	}
	f.ExitKnown = h.result.ExitCode >= 0
	if f.ExitKnown {
		code := int64(h.result.ExitCode)
		f.ExitCode = &code
	}
}

func hostStopReason(ctx, work context.Context) string {
	if ctx.Err() != nil {
		return "cancelled"
	}
	if errors.Is(work.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	return ""
}

type hostRun struct {
	result                     gitprocess.Result
	pid                        int
	stdout, stderr             []byte
	closed, complete, overflow bool
	elapsed                    time.Duration
	err                        error
}

func hostCommand(ctx context.Context, root, program string, args []string, dir string, env []string, in io.Reader, limit int64, grace time.Duration, processes int64) (h hostRun) {
	began := time.Now()
	defer func() { h.elapsed = time.Since(began) }()
	h.closed = true
	if limit <= 0 {
		h.overflow = true
		h.err = ledger.ErrTooLarge
		return
	}
	owner, _, err := gitprocess.Open(ctx, root, gitprocess.Options{RequireTree: true, MaxConcurrent: 1, MaxDescendants: int(processes), StopGrace: grace})
	if err != nil {
		h.err = err
		h.closed = !errors.Is(err, gitprocess.ErrUnconfirmed)
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	capture := &collection{limit: limit, cancel: cancel}
	h.result, err = owner.Run(runCtx, gitprocess.Spec{Program: program, Args: args, Env: env, Dir: dir, Stdin: in, Stdout: collectionWriter{capture, true}, Stderr: collectionWriter{capture, false}, Started: func(pid int) { h.pid = pid }})
	closeErr := owner.Close()
	capture.mu.Lock()
	capture.sealed = true
	h.stdout, h.stderr = bytes.Clone(capture.stdout.Bytes()), bytes.Clone(capture.stderr.Bytes())
	h.overflow = capture.overflow
	capture.mu.Unlock()
	h.closed = closeErr == nil && !errors.Is(err, gitprocess.ErrUnconfirmed) && (h.pid == 0 || h.result.RootExited && h.result.TreeClosed && h.result.IOJoined && h.result.Proof == "live")
	h.complete = h.closed && !h.overflow && h.result.IOJoined
	h.err = errors.Join(err, closeErr)
	return
}

func (r *Runner) copyCaptured(ctx context.Context, a MidTurnAttempt, target string) ([]ledger.ValidationFile, error) {
	manifest := a.Captured.MaterializedManifest()
	if sha256.Sum256(manifest) != a.Captured.MaterializedManifestSHA256() {
		return nil, ErrInvalid
	}
	var files []ledger.ValidationFile
	_, err := ledger.LoadFileManifest(bytes.NewReader(manifest), int64(r.maxFiles), func(f ledger.ValidationFile) error { files = append(files, f); return nil })
	if err != nil {
		return nil, err
	}
	if err = verifyTree(ctx, a.Captured.Directory(), files, r.maxFiles); err != nil {
		return nil, err
	}
	for _, file := range files {
		source, err := regularPath(a.Captured.Directory(), file.Path, false)
		if err != nil {
			return nil, err
		}
		destination, err := regularPath(target, file.Path, true)
		if err != nil {
			return nil, err
		}
		if err = copyDependency(ctx, source, destination, file); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func mergeOverlayFiles(files, pins []ledger.ValidationFile) []ledger.ValidationFile {
	byPath := make(map[string]ledger.ValidationFile, len(files)+len(pins))
	for _, f := range files {
		byPath[f.Path] = f
	}
	for _, f := range pins {
		byPath[f.Path] = f
	}
	merged := make([]ledger.ValidationFile, 0, len(byPath))
	for _, f := range byPath {
		merged = append(merged, f)
	}
	slices.SortFunc(merged, func(a, b ledger.ValidationFile) int { return strings.Compare(a.Path, b.Path) })
	return merged
}

func nativeSource(path string, size uint64, hash ledger.Digest) *winexec.FileSource {
	return &winexec.FileSource{Bytes: size, SHA256: hash, Open: func() (io.ReadCloser, error) { return os.Open(path) }}
}

func testVariables(e ledger.EnvironmentSpec) ([]winexec.Variable, []winexec.InputFile) {
	values := map[string]string{"CGO_ENABLED": "0", "GOTOOLCHAIN": "local", "GOENV": "off", "GOFLAGS": "", "GOWORK": "off", "GOPROXY": "off", "GOSUMDB": "off", "GOVCS": "*:off", "GOMAXPROCS": fmt.Sprint(e.GOMAXPROCS)}
	var variables []winexec.Variable
	paths := map[string]bool{}
	for _, v := range e.Variables {
		if v.Value != nil {
			values[v.Name] = *v.Value
			continue
		}
		paths[v.RunPath] = true
		variables = append(variables, winexec.Variable{Name: v.Name, Path: &winexec.TreePath{Tree: "work", Path: "state/" + v.RunPath}})
	}
	profile := "."
	if paths["home"] {
		profile = "state/home"
	}
	variables = append(variables, winexec.Variable{Name: "USERPROFILE", Path: &winexec.TreePath{Tree: "work", Path: profile}})
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		value := values[key]
		variables = append(variables, winexec.Variable{Name: key, Value: &value})
	}
	keys = keys[:0]
	for name := range paths {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	var directories []winexec.InputFile
	for _, name := range keys {
		directories = append(directories, winexec.InputFile{Path: "state/" + name, Directory: true})
	}
	return variables, directories
}

func recoverMidTurn(ctx context.Context, root string, id uuid.UUID) (MidTurnRecovery, error) {
	result := MidTurnRecovery{RootID: id, State: "quarantined", Directory: root}
	recovery, err := winexec.OpenExisting(ctx, root, id)
	if recovery.State == winexec.Closed {
		result.State = "cleanup_pending"
		if recovery.ResourcesReusable {
			result.State = "closed"
		}
	}
	result.ResourcesReusable = recovery.ResourcesReusable
	return result, err
}

func (r *Runner) readConverter(ctx context.Context, root string) (ledger.Digest, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return ledger.Digest{}, err
	}
	if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return ledger.Digest{}, ledger.ErrInvalid
	}
	sidecar, err := regularPath(root, "sha256", false)
	if err != nil {
		return ledger.Digest{}, err
	}
	path, err := regularPath(root, "test2json.exe", false)
	if err != nil {
		return ledger.Digest{}, err
	}
	record, err := os.ReadFile(sidecar)
	if err != nil {
		return ledger.Digest{}, err
	}
	hash, _, err := fileDigest(ctx, path, r.limits.MaterializedBytes)
	if err != nil {
		return ledger.Digest{}, err
	}
	if string(record) != hash.String() {
		return ledger.Digest{}, ledger.ErrInvalid
	}
	return hash, nil
}

func removeConverter(root string, entry *converterEntry) error {
	converters.Lock()
	defer converters.Unlock()
	if entry != nil && converters.entries[root] != entry {
		return nil
	}
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	delete(converters.entries, root)
	return nil
}

func (r *Runner) converter(ctx context.Context, a MidTurnAttempt, env environment, host, ownerRoot string, remaining *int64) (string, ledger.Digest, bool, hostRun) {
	key := a.Environment.ToolchainManifestSHA256
	root := filepath.Join(r.seedRoot, "t"+key.String())
	provision := hostRun{closed: true, complete: true}
	repaired := false
	var entry *converterEntry
	for {
		if err := ctx.Err(); err != nil {
			provision.err = err
			return "", ledger.Digest{}, false, provision
		}
		converters.Lock()
		var hit bool
		entry, hit = converters.entries[root]
		if !hit {
			entry = &converterEntry{done: make(chan struct{})}
			converters.entries[root] = entry
		}
		converters.Unlock()
		if !hit {
			break
		}
		select {
		case <-ctx.Done():
			provision.err = ctx.Err()
			return "", ledger.Digest{}, true, provision
		case <-entry.done:
		}
		if entry.path != "" {
			hash, err := r.readConverter(ctx, root)
			if err == nil && hash != entry.digest {
				err = ledger.ErrInvalid
			}
			if err == nil {
				return entry.path, entry.digest, true, provision
			}
			if repaired || !(errors.Is(err, ledger.ErrInvalid) || errors.Is(err, ledger.ErrTooLarge) || os.IsNotExist(err)) {
				provision.err = err
				return "", ledger.Digest{}, false, provision
			}
			if err := removeConverter(root, entry); err != nil {
				provision.err = err
				return "", ledger.Digest{}, false, provision
			}
			repaired = true
		}
		// A failed provision belongs only to its attempt. A live waiter takes
		// its own turn with its own context, Owner, output budget and host area.
	}
	defer func() {
		converters.Lock()
		if entry.path == "" && converters.entries[root] == entry {
			delete(converters.entries, root)
		}
		close(entry.done)
		converters.Unlock()
	}()
	path := filepath.Join(root, "test2json.exe")
	hash, err := r.readConverter(ctx, root)
	if err == nil {
		entry.path, entry.digest = path, hash
		return path, hash, true, provision
	}
	if !(errors.Is(err, ledger.ErrInvalid) || errors.Is(err, ledger.ErrTooLarge) || os.IsNotExist(err)) {
		provision.err = err
		return "", ledger.Digest{}, false, provision
	}
	// The entry remains single-flight while its damaged disk copy is removed.
	// This attempt provisions at most once.
	if err := os.RemoveAll(root); err != nil {
		provision.err = err
		return "", ledger.Digest{}, false, provision
	}
	// An interrupted build leaves only attempt-private files. The shared cache
	// name does not exist until both the binary and its hash are complete.
	staged, err := os.MkdirTemp(host, "tc")
	if err != nil {
		provision.err = err
		return "", ledger.Digest{}, false, provision
	}
	defer func() {
		if provision.closed {
			_ = os.RemoveAll(staged)
		}
	}()
	stagedBinary := filepath.Join(staged, "test2json.exe")
	provision = hostCommand(ctx, ownerRoot, env.program, []string{"build", "-trimpath", "-o", stagedBinary, "cmd/test2json"}, a.Environment.ToolchainRoot, env.values, nil, *remaining, a.StopGrace, a.Check.Processes)
	*remaining -= int64(len(provision.stdout) + len(provision.stderr))
	if provision.err != nil || provision.pid == 0 || provision.result.ExitCode != 0 || !provision.closed {
		if provision.err == nil {
			provision.err = ErrInvalid
		}
		return "", ledger.Digest{}, false, provision
	}
	hash, _, err = fileDigest(ctx, stagedBinary, r.limits.MaterializedBytes)
	if err == nil {
		err = os.WriteFile(filepath.Join(staged, "sha256"), []byte(hash.String()), 0600)
	}
	if err == nil {
		if err = os.Rename(staged, root); err != nil {
			if _, statErr := os.Lstat(root); statErr == nil {
				hash, err = r.readConverter(ctx, root)
			}
		}
	}
	if err != nil {
		provision.err = err
		return "", ledger.Digest{}, false, provision
	}
	entry.path, entry.digest = path, hash
	return path, hash, false, provision
}

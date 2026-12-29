package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func New(c Config) (*Runner, error) {
	if !supported() {
		return nil, ErrUnsupported
	}
	if c.Workspace == nil || c.Store == nil || c.Capacity.MaxFiles < 1 || c.Capacity.Validation == nil || c.Capacity.Validation.Validate() != nil || !filepath.IsAbs(c.RunsRoot) || !filepath.IsAbs(c.ColonyRoot) {
		return nil, ErrInvalid
	}
	info, err := os.Lstat(c.RunsRoot)
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, ErrInvalid
	}
	root, err := filepath.EvalSymlinks(c.RunsRoot)
	if err != nil {
		return nil, err
	}
	seedRoot := root
	if c.SeedRoot != "" {
		if !filepath.IsAbs(c.SeedRoot) {
			return nil, ErrInvalid
		}
		info, err := os.Lstat(c.SeedRoot)
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil, ErrInvalid
		}
		seedRoot, err = filepath.EvalSymlinks(c.SeedRoot)
		if err != nil {
			return nil, err
		}
	}
	return &Runner{colonyRoot: c.ColonyRoot, workspace: c.Workspace, store: c.Store, runsRoot: root, seedRoot: seedRoot, maxFiles: c.Capacity.MaxFiles, bodyLimit: ledgerstore.MaxBodyBytes, limits: c.Capacity.Validation.PerJob}, nil
}

func validID(id uuid.UUID) bool { return id[6]>>4 == 7 && id[8]&0xc0 == 0x80 }

func hostStopReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return "timeout"
	}
	if ctx.Err() != nil {
		return "cancelled"
	}
	return ""
}

func (r *Runner) preflightPins(ctx context.Context, q ledger.ValidationAttemptQueued, c ledger.CheckSpec, e ledger.EnvironmentSpec) error {
	adapter, err := AdapterDigest(q.RunnerSHA256, c.Adapter, c.AdapterVersion)
	if err != nil {
		return err
	}
	if (c.Adapter == "python-unittest") != (e.Python != nil) {
		return ErrInvalid
	}
	if r == nil || !validID(q.ValidationID) || !validID(q.AttemptID) || !validID(q.RunID) || q.BindingSHA256 == (ledger.Digest{}) || c.ExecutableID != e.ExecutableID || c.EnvironmentID != e.EnvironmentID {
		return ErrInvalid
	}
	check, err := c.CheckPreimage()
	if err != nil {
		return err
	}
	env, err := e.EnvironmentPreimage()
	if err != nil {
		return err
	}
	inventory, err := c.InventoryPreimage()
	if err != nil {
		return err
	}
	if sha256.Sum256(check) != q.CheckSHA256 || sha256.Sum256(env) != q.EnvironmentSHA256 || sha256.Sum256(inventory) != q.InventorySHA256 || q.AdapterSHA256 != adapter {
		return ErrInvalid
	}
	if c.OutputBytes > r.limits.OutputBytes || c.Processes > r.limits.Processes || c.Processes > int64(^uint32(0)) || e.ValidationCPUUnits() > r.limits.CPUUnits || e.MemoryReservationBytes > r.limits.MemoryBytes || len(c.DefiningFiles)+1 > r.maxFiles {
		return ErrInvalid
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	sum, _, err := fileDigest(ctx, program, 1<<63-1)
	if err != nil || sum != q.RunnerSHA256 {
		return ErrInvalid
	}
	return nil
}

// Run exports the bound workspace subject. It never executes a test on the host.
func (r *Runner) Run(ctx context.Context, a Attempt, n Notices) (Result, error) {
	notices := MidTurnNotices{Started: n.Started}
	if n.Prepared != nil {
		notices.Prepared = func(ctx context.Context, in MidTurnInputs) error {
			return n.Prepared(ctx, in.Inputs)
		}
	}
	return r.runCheck(ctx, a, nil, notices)
}

// checkWork owns the private copy. Neither caller can supply a launch path.
type checkWork struct {
	a                      Attempt
	paths                  MidTurnPaths
	host, subject, pattern string
	files                  []ledger.ValidationFile
	template               []byte
	prepared               preparedAttempt
	wall, grace            time.Duration
	binding                MidTurnBinding
	facts                  MidTurnFacts
	s                      *resultState
}

func (r *Runner) runCheck(ctx context.Context, a Attempt, mid *MidTurnAttempt, notices MidTurnNotices) (Result, error) {
	if !supported() {
		return Result{}, ErrUnsupported
	}
	q := a.Queued
	s := &resultState{safe: true, bodies: map[ledger.Digest][]byte{}}
	s.finish = ledger.ValidationAttemptFinished{ValidationID: q.ValidationID, AttemptID: q.AttemptID, RunID: q.RunID,
		Outcome: "infra_failure", Reason: "environment_unavailable", ClosureProof: "not_started", InputIntegrity: "unavailable",
		Canary: ledger.ValidationCanaryResult{State: "not_run", TemplateSHA256: a.Check.Canary.TemplateSHA256}, RequiredResults: []ledger.ValidationRequiredResult{}, Artifacts: []ledger.ValidationArtifact{}}
	result := Result{state: s}
	w := checkWork{a: a, s: s, grace: 5 * time.Second, facts: MidTurnFacts{State: "not_started"}}
	if mid == nil {
		s.finish.Execution = &ledger.ValidationExecution{Sandbox: "not_run", HostBuild: "not_run"}
	} else {
		s.midturn = &w.facts
		began := time.Now()
		defer func() { w.facts.Elapsed = time.Since(began) }()
	}
	if ctx == nil || r == nil || a.Check.WallMS <= 0 || a.Check.WallMS > int64((1<<63-1)/time.Millisecond) {
		return result, ErrInvalid
	}
	parent := r.runsRoot
	w.wall = time.Duration(a.Check.WallMS) * time.Millisecond
	if mid != nil {
		if mid.Captured == nil || mid.Bind == nil || mid.StopGrace <= 0 || mid.StopGrace%time.Millisecond != 0 || mid.Deadline.IsZero() {
			return result, ErrInvalid
		}
		parent = filepath.Dir(mid.Captured.Directory())
		rel, err := filepath.Rel(r.runsRoot, parent)
		if err != nil || rel == "." || !filepath.IsLocal(rel) || strings.ContainsAny(rel, `/\`) {
			return result, ErrInvalid
		}
		w.grace = mid.StopGrace
		deadline := mid.Deadline.Add(-w.grace)
		w.wall = min(w.wall, time.Until(deadline).Truncate(time.Millisecond))
		if w.wall <= 0 {
			s.finish.Outcome, s.finish.Reason = "incomplete", "timeout"
			return result, context.DeadlineExceeded
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	} else if q.Subject != a.Subject.Descriptor() {
		return result, ErrInvalid
	}
	if err := r.preflightPins(ctx, q, a.Check, a.Environment); err != nil {
		return result, err
	}
	units := a.Environment.ValidationCPUUnits()
	if units <= 0 || int64(w.wall) > (1<<63-1)/units || units > (1<<63-1)/100 {
		return result, ErrInvalid
	}
	var err error
	if a.Check.Adapter == "go-test-json" {
		w.pattern, err = goTestPattern(a.Check)
		if err != nil {
			return result, errors.Join(ErrAdapterUnsupported, err)
		}
	}
	expected, err := CanaryTemplate(a.Check.Adapter, a.Check.AdapterVersion)
	if err != nil {
		return result, err
	}
	w.template, err = r.store.ReadBody(ctx, a.Check.Canary.TemplateSHA256)
	if err != nil || !bytes.Equal(w.template, expected) || sha256.Sum256(w.template) != a.Check.Canary.TemplateSHA256 {
		s.finish.Reason = "definition_unavailable"
		return result, errors.Join(ErrInvalid, err)
	}
	verified, err := r.verifyEnvironment(ctx, a.Environment, a.DependencyRoot)
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		s.finish.Outcome, s.finish.Reason = "incomplete", hostStopReason(ctx)
		return result, err
	}
	w.paths = CheckLayout(parent, q.RunID)
	if err := os.Mkdir(w.paths.Attempt, 0700); err != nil {
		return result, err
	}
	s.root = w.paths.Attempt
	s.rootInfo, err = os.Lstat(s.root)
	if err != nil {
		s.safe = false
		return result, err
	}
	w.host = filepath.Dir(w.paths.HostOwners[0])
	if err := os.Mkdir(w.host, 0700); err != nil {
		return result, err
	}
	s.finish.Reason = "subject_unavailable"
	var manifest []byte
	if mid == nil {
		export, err := r.workspace.ExportValidationSubject(ctx, a.Subject, w.host, r.limits.MaterializedBytes)
		if err != nil {
			return result, err
		}
		w.subject, manifest = export.Directory(), export.Manifest()
	} else {
		w.subject = filepath.Join(w.host, "s")
		if err := os.Mkdir(w.subject, 0700); err != nil {
			return result, err
		}
		manifest = mid.Captured.MaterializedManifest()
		if sha256.Sum256(manifest) != mid.Captured.MaterializedManifestSHA256() {
			return result, ErrInvalid
		}
	}
	digest, err := ledger.LoadFileManifest(bytes.NewReader(manifest), int64(r.maxFiles), func(file ledger.ValidationFile) error {
		w.files = append(w.files, file)
		return nil
	})
	if err != nil || digest != sha256.Sum256(manifest) {
		return result, errors.Join(err, ErrInvalid)
	}
	if mid != nil {
		if err := r.copyCaptured(ctx, *mid, w.subject, w.files); err != nil {
			return result, err
		}
	}
	if err := verifyTree(ctx, w.subject, w.files, r.maxFiles); err != nil {
		return result, err
	}
	w.facts.RootID, w.facts.Directory = q.RunID, w.paths.Native
	w.binding = MidTurnBinding{NativeRootID: q.RunID, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256,
		MaterializedManifestSHA256: digest, WallMS: w.wall.Milliseconds(), StopGraceMS: w.grace.Milliseconds()}
	if mid != nil {
		w.a.Queued.BindingSHA256, err = mid.Bind(ctx, w.binding)
		if err != nil || w.a.Queued.BindingSHA256 == (ledger.Digest{}) {
			return result, errors.Join(ErrInvalid, err)
		}
	}
	var args []string
	if a.Environment.Python == nil {
		args = []string{"test", "-c", "-vet=off", "-json", "-p=1", "-o", filepath.Join(w.host, "suite.exe"), a.Check.Package}
	}
	p, err := r.prepareAttempt(ctx, w.host, w.subject, w.a, verified, args)
	if err != nil {
		s.preparationFailed(p, err, a.Check.OutputBytes)
		return result, err
	}
	w.prepared = p
	s.finish.Reason = "checks_sandbox_unavailable"
	s.inputs = &Inputs{Started: ledger.ValidationAttemptStarted{ValidationID: q.ValidationID, AttemptID: q.AttemptID, RunID: q.RunID,
		MaterializedManifestSHA256: digest, OverlaySHA256: sha256.Sum256(p.overlay), CanarySHA256: sha256.Sum256(p.canary),
		NonceSHA256: p.nonceHash, ConcreteEnvironmentSHA256: p.env.digest}, MaterializedManifest: manifest, OverlayManifest: p.overlay}
	err = r.executeCheck(ctx, &w, notices)
	return result, err
}

func (r *Runner) copyCaptured(ctx context.Context, a MidTurnAttempt, target string, files []ledger.ValidationFile) error {
	if err := verifyTree(ctx, a.Captured.Directory(), files, r.maxFiles); err != nil {
		return err
	}
	for _, file := range files {
		source, err := regularPath(a.Captured.Directory(), file.Path, false)
		if err != nil {
			return err
		}
		destination, err := regularPath(target, file.Path, true)
		if err != nil {
			return err
		}
		if err = copyDependency(ctx, source, destination, file); err != nil {
			return err
		}
	}
	return nil
}

func cloneInputs(in Inputs) Inputs {
	in.MaterializedManifest = bytes.Clone(in.MaterializedManifest)
	in.OverlayManifest = bytes.Clone(in.OverlayManifest)
	return in
}

type preparedAttempt struct {
	canary, overlay, manifest []byte
	binding                   canaryBinding
	nonceHash                 ledger.Digest
	pins                      []ledger.ValidationFile
	env                       environment
	integrity, reason         string
	metadata                  int64
	args                      []string
	plan                      *unittestPlan
}

func (s *resultState) preparationFailed(p preparedAttempt, err error, outputBytes int64) {
	s.finish.Reason, s.finish.InputIntegrity = p.reason, p.integrity
	if denied, ok := err.(*hostIncludeError); ok {
		s.finish.Reason = "checks_host_include_denied"
		// This is a runner diagnostic, not compiler output. Never retain the
		// rejected name, scanner text, or a native error with an absolute path.
		text := []byte(denied.Error())
		n := min(int64(len(text)), outputBytes)
		for n > 0 && n < int64(len(text)) && !utf8.RuneStart(text[n]) {
			n--
		}
		s.artifact("stderr", text[:n], n == int64(len(text)))
	}
}

func (r *Runner) prepareAttempt(ctx context.Context, root, subject string, a Attempt, verified *verifiedEnvironment, args []string) (p preparedAttempt, err error) {
	p.reason, p.integrity, p.args = "environment_unavailable", "unavailable", args
	if a.Check.Adapter == "python-unittest" {
		cwd := filepath.Join(subject, filepath.FromSlash(a.Check.WorkingDirectory))
		if _, state := verifyFiles(ctx, cwd, a.Environment.LockFiles, r.limits.MaterializedBytes); state != "verified" {
			p.reason = "lock_changed"
			return p, fmt.Errorf("validation: lock files %s", state)
		}
	}
	p.canary, p.binding, p.nonceHash, err = makeCanary(a.Queued, a.Check)
	if err != nil {
		return p, err
	}
	p.pins, p.overlay, err = r.overlay(ctx, subject, a.Check, p.canary)
	if err != nil {
		p.reason = "definition_unavailable"
		return p, err
	}
	cwd := filepath.Join(subject, filepath.FromSlash(a.Check.WorkingDirectory))
	switch a.Check.Adapter {
	case "go-test-json":
		p.env, err = r.prepareEnvironment(ctx, root, subject, a, verified.dependencies)
	case "python-unittest":
		p.env, p.plan, err = preparePythonEnvironment(a, p.binding)
		directory := filepath.ToSlash(filepath.Join("s", filepath.FromSlash(a.Check.WorkingDirectory)))
		prefix := strings.Repeat("../", len(strings.Split(directory, "/")))
		p.args = []string{"-I", "-S", "-B", "-u", prefix + "r/driver.py", prefix + "r/plan.json"}
		cwd = "work:" + directory
	}
	if err != nil {
		return p, err
	}
	if err = r.checkMaterialization(ctx, root, subject, verified.goHeaders); err != nil {
		if errors.Is(err, ledger.ErrTooLarge) {
			p.reason = "checks_staging_capacity"
		}
		return p, err
	}
	if _, state := verifyFiles(ctx, subject, p.pins, r.limits.MaterializedBytes); state != "verified" {
		p.integrity, p.reason = state, "checks_integrity"
		return p, fmt.Errorf("validation: integrity_unavailable")
	}
	p.manifest, err = json.Marshal(struct {
		Schema           int                `json:"schema"`
		Argv             []string           `json:"argv"`
		WorkingDirectory string             `json:"working_directory"`
		Environment      []concreteVariable `json:"environment"`
		Plan             *unittestPlan      `json:"plan,omitempty"`
	}{1, append([]string{p.env.program}, p.args...), cwd, p.env.variables, p.plan})
	if err != nil {
		return p, err
	}
	// Integrity has the overlay's bounded path set and at most 19 size digits.
	p.metadata = int64(len(p.manifest)) + 2*int64(len(p.overlay)) + 19*int64(len(p.pins))
	if p.metadata >= a.Check.OutputBytes {
		p.reason = "output_truncated"
		return p, ledger.ErrTooLarge
	}
	return p, nil
}

func (s *resultState) artifact(kind string, b []byte, complete bool) {
	h := sha256.Sum256(b)
	s.bodies[h] = bytes.Clone(b)
	s.finish.Artifacts = append(s.finish.Artifacts, ledger.ValidationArtifact{Kind: kind, SHA256: h, Bytes: int64(len(b)), Complete: complete})
}

func (r *Runner) checkMaterialization(ctx context.Context, root, subject string, goHeaders map[string]bool) error {
	var total int64
	files := 0
	inputs := hostInputs{root: subject, headers: goHeaders, queued: make(map[string]bool)}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return ErrInvalid
		}
		if info.IsDir() {
			return nil
		}
		files++
		if !info.Mode().IsRegular() || files > r.maxFiles || info.Size() > r.limits.MaterializedBytes-total {
			return ledger.ErrTooLarge
		}
		total += info.Size()
		if goHeaders != nil {
			if name, ok := strings.CutPrefix(path, subject+string(filepath.Separator)); ok {
				inputs.add(name)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return inputs.check(ctx)
}

type eventReducer interface {
	write([]byte)
	finish()
}

type collection struct {
	mu               sync.Mutex
	stdout, stderr   bytes.Buffer
	limit, used      int64
	overflow, sealed bool
	cancel           context.CancelFunc
	reducer          eventReducer
}

type collectionWriter struct {
	c      *collection
	stdout bool
}

func (w collectionWriter) Write(p []byte) (int, error) {
	c := w.c
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	if c.sealed {
		return n, nil
	}
	keep := min(int64(n), c.limit-c.used)
	if keep < int64(n) {
		c.overflow = true
		c.cancel()
	}
	if w.stdout {
		_, _ = c.stdout.Write(p[:keep])
		if c.reducer != nil {
			c.reducer.write(p[:keep])
		}
	} else {
		_, _ = c.stderr.Write(p[:keep])
	}
	c.used += keep
	return n, nil
}

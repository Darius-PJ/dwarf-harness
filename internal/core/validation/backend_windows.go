package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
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
	f.ExitCode = nil
	f.ExitKnown = h.result.RootExited && h.result.ExitCode >= 0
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

func (h hostRun) succeeded() bool {
	return h.pid > 0 && h.closed && h.complete && h.err == nil && h.result.ExitCode == 0
}

func hostCommand(ctx context.Context, root, program string, args []string, dir string, env []string, in io.Reader, limit int64, grace time.Duration, processes int64) (h hostRun) {
	began := time.Now()
	defer func() { h.elapsed = time.Since(began) }()
	h.closed = true
	if h.err = ctx.Err(); h.err != nil {
		return
	}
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

func (r *Runner) converter(ctx context.Context, a Attempt, grace time.Duration, env environment, host, ownerRoot string, remaining *int64) (string, ledger.Digest, bool, hostRun) {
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
	provision = hostCommand(ctx, ownerRoot, env.program, []string{"build", "-trimpath", "-o", stagedBinary, "cmd/test2json"}, a.Environment.ToolchainRoot, env.values, nil, *remaining, grace, a.Check.Processes)
	*remaining -= int64(len(provision.stdout) + len(provision.stderr))
	if !provision.succeeded() {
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

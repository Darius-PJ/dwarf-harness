package agents

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type commandRunner func(context.Context, winexec.Command) (winexec.Receipt, error)

type activeCommand struct {
	origin    ledger.Origin
	access    ledger.CommandRunArguments
	cancel    context.CancelCauseFunc
	returning bool
}

var errCommandTaken = errors.New("agents: running command lost authority")

// The slot spans preparation through the end receipt, but the mutex only
// protects its installation and removal and the handoff to file return.
func (s *Service) stopUnauthorizedCommandLocked(agent uuid.UUID) bool {
	a := s.commandSlot
	if a == nil || a.origin.AgentID != agent || a.returning {
		return false
	}
	if s.authorizeCommand(context.Background(), nil, a.origin, a.access, s.p.through) == nil {
		return false
	}
	a.cancel(errCommandTaken)
	return true
}

func commandCause(err error) string {
	switch {
	case errors.Is(err, winexec.ErrCommandStorage) && errors.Is(err, winexec.ErrInvalidRoot):
		return "command_storage_location"
	case errors.Is(err, winexec.ErrCommandStorage):
		return "command_storage_exposed"
	case errors.Is(err, winexec.ErrCommandProgram):
		return "command_program"
	case errors.Is(err, winexec.ErrCommandInput):
		return "command_input_bound"
	case errors.Is(err, winexec.ErrUnsupported):
		return "command_unsupported"
	default:
		return "command_failed"
	}
}

func (r *loopRuntime) runCommand(t *loopTurn, inv *loopInvocation) (any, uint64, *modelToolCorrection, error) {
	s := r.service
	var args commandArgs
	if decodeLoopJSON(inv.normalized.Arguments, &args) != nil {
		return nil, 0, nil, ErrInvalid
	}
	ctx, cancel := context.WithCancelCause(t.ctx)
	defer cancel(nil)
	slot := &activeCommand{origin: t.origin, access: inv.command, cancel: cancel}
	s.mu.Lock()
	if s.commandSlot != nil {
		s.mu.Unlock()
		return nil, 0, commandRefusal("command_busy"), ErrUnavailable
	}
	s.commandSlot = slot
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.commandSlot = nil; s.mu.Unlock() }()
	id := inv.started.start.EffectCommandID
	program := args.Program
	if args.Command != "" {
		program = "cmd.exe"
	}
	cmd, err := winexec.PrepareCommand(s.colony, id, program)
	if err != nil {
		return nil, 0, commandRefusal(commandCause(err)), ErrUnavailable
	}
	cmd.Args = args.Args
	if args.Command != "" {
		cmd.CmdLine = winexec.CmdLine(commandLine(args.Command))
	}
	cmd.Deadline = time.Unix(0, t.policy.DeadlineUTCNS)
	cmd.Timeout = time.Duration(args.TimeoutMS) * time.Millisecond
	limits := cmd.Limits()
	a := inv.command
	a.ToolID, a.StartedSequence, a.RequestSHA256 = inv.id, int64(inv.started.first+1), inv.started.start.RequestSHA256
	a.Image = strings.TrimPrefix(cmd.Image(), `\\?\`)
	if len(a.Image) > 1 {
		a.Image = strings.ToUpper(a.Image[:1]) + a.Image[1:]
	}
	a.Limits = ledger.CommandLimits{WallMS: limits.Wall.Milliseconds(), UserCPUMS: limits.UserCPU.Milliseconds(), CPUPercent: int64(limits.CPUPercent), CommitBytes: int64(limits.JobCommitBytes), Processes: int64(limits.Processes), OutputBytes: int64(limits.OutputBytes)}
	sub := ledger.CommandSubmission{Schema: 18, Actor: "agent", Origin: t.origin, TurnID: t.id, Operation: "command.run", Arguments: a}
	if _, err := sub.Encode(); err != nil {
		return nil, 0, commandRefusal("command_program"), ErrUnavailable
	}
	if err := s.commandBoundary(ctx, t, inv); err != nil {
		return nil, 0, nil, err
	}
	input := commandInput{before: make(map[string]ledger.FolderFileState)}
	if err := r.copyCommandInput(ctx, t, inv, &input); err != nil {
		if errors.Is(err, ErrDenied) || loopBusy(err) || ctx.Err() != nil {
			return nil, 0, nil, err
		}
		cause := commandCause(err)
		if cause == "command_failed" {
			cause = "command_input_failed"
		}
		return nil, 0, commandRefusal(cause), ErrUnavailable
	}
	cmd.Files = input.files
	var candidates []winexec.CommandChange
	collected := false
	cmd.Collect = func(changes []winexec.CommandChange) { candidates, collected = changes, true }
	if err := s.commandBoundary(ctx, t, inv); err != nil {
		return nil, 0, nil, err
	}
	request, prior, err := s.commitCommand(ctx, id, sub)
	if err != nil {
		return nil, 0, nil, err
	}
	if prior {
		return nil, 0, nil, ErrRecoveryPending
	}
	// No retryable error escapes after dispatch. Even a cancelled turn owes
	// one end; only the native operation observes the cancellation context.
	r.notify()
	start := time.Now()
	run := s.deps.runCommand
	if run == nil {
		run = func(ctx context.Context, c winexec.Command) (winexec.Receipt, error) { return c.Run(ctx) }
	}
	receipt, runErr := run(ctx, cmd)
	input.files, cmd.Files = nil, nil
	s.mu.Lock()
	slot.returning = true
	s.mu.Unlock()
	end := r.commandEnding(ctx, t, request, receipt, runErr, collected)
	var files []commandFile
	if end.Outcome == "exited" && end.Reason == "" {
		files, err = r.returnCommandFiles(t, inv, request, &end, input, candidates)
		if err != nil {
			return nil, 0, nil, ErrRecoveryPending
		}
	}
	end.ElapsedMS = time.Since(start).Milliseconds()
	seq, err := s.recordCommandStep(request, "command.end", end)
	if err != nil {
		return nil, 0, nil, ErrRecoveryPending
	}
	switch end.Outcome {
	case "unknown":
		return nil, seq, nil, errLoopUnknownEffect
	case "not_started":
		return nil, seq, commandRefusal(end.Reason), ErrUnavailable
	}
	return commandAnswer(inv.id, int(t.policy.MaxResultBytes), end, input.skipped, files, receipt), seq, nil, nil
}

func (r *loopRuntime) commandEnding(ctx context.Context, t *loopTurn, request *commandGroup, rc winexec.Receipt, runErr error, collected bool) ledger.CommandEndArguments {
	end := ledger.CommandEndArguments{RequestSequence: int64(request.sequence), Closure: "closed", Cleanup: "removed"}
	if !rc.ResourcesReusable {
		end.Cleanup = "pending"
	}
	switch {
	case rc.State == winexec.NotAdmitted:
		cleanup, _ := winexec.RecoverCommand(context.Background(), r.service.colony, request.command.CommandID)
		if cleanup.ResourcesReusable {
			end.Cleanup = "removed"
		}
		end.Outcome, end.Closure, end.Reason = "not_started", "not_started", commandCause(runErr)
	case rc.State != winexec.Closed || rc.RootPID != 0 && (!rc.RootExited || !rc.TreeExited):
		end.Outcome, end.Closure, end.Cleanup, end.Reason = "unknown", "unconfirmed", "retained", "command_unconfirmed"
	case rc.RootPID == 0:
		end.Outcome, end.Closure, end.Reason = "not_started", "not_started", commandCause(runErr)
	case rc.Outcome == winexec.Exited && rc.ExitCodeKnown && ctx.Err() == nil:
		code := int64(rc.ExitCode)
		end.Outcome, end.ExitCode = "exited", &code
		if !collected || !rc.OutputComplete {
			end.Reason = "command_collect_failed"
			if errors.Is(runErr, winexec.ErrCommandReturn) {
				end.Reason = "command_return_bound"
			}
		}
	default:
		end.Outcome = "stopped"
		switch {
		case errors.Is(context.Cause(ctx), errCommandTaken):
			end.Reason = "right_taken"
		case rc.Outcome == winexec.TimedOut:
			end.Reason = "timeout"
		case rc.Outcome == winexec.OutputExceeded:
			end.Reason = "output_limit"
		case rc.Outcome == winexec.NativeFailure && rc.Usage.User100ns >= uint64(request.request().Limits.UserCPUMS)*10000:
			end.Reason = "cpu_limit"
		case rc.Outcome == winexec.Shutdown || r.service.loopBoundary(t) == "shutdown":
			end.Reason = "shutdown"
		case rc.Outcome == winexec.Canceled || ctx.Err() != nil:
			end.Reason = "cancelled"
		default:
			end.Reason = "command_failed"
		}
	}
	return end
}

type commandInput struct {
	files   []winexec.InputFile
	before  map[string]ledger.FolderFileState
	bytes   int
	skipped int64
	scratch uuid.UUID
}

func commandPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "/" + name
}

// Do not clean an untrusted name. In particular a backslash, a device name,
// or a trailing dot must not acquire a different meaning at a Windows call.
func commandPathAllowed(name string) bool {
	if name == "" || !ledger.ValidResourcePath(name) || !loopSafePath(name) {
		return false
	}
	if _, err := filepath.Localize(name); err != nil {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

func (in *commandInput) add(path string, body []byte) error {
	if len(in.before) >= winexec.CommandInputFiles || in.bytes+len(body) > winexec.CommandInputBytes {
		return winexec.ErrCommandInput
	}
	in.bytes += len(body)
	in.files = append(in.files, winexec.InputFile{Path: path, Data: body})
	in.before[path] = folderFile(body)
	return nil
}

func (r *loopRuntime) copyCommandInput(ctx context.Context, t *loopTurn, inv *loopInvocation, in *commandInput) error {
	a := inv.command
	if a.Path != "" && !commandPathAllowed(a.Path) {
		return ErrDenied
	}
	if a.Kind == "folder" {
		f, err := r.service.openFolder(inv.folder)
		if err != nil {
			return err
		}
		defer f.Close()
		return in.walkFolder(ctx, f, a.Path, "")
	}
	if r.workspace == nil {
		return ErrUnavailable
	}
	// Use the file tools' first-use scratch preflight, including task and
	// pending-tool checks, but do not admit metered local work.
	read := *inv
	target := commandTarget(t.origin, a.WorkspaceID, a.Path)
	read.normalized.Operation, read.normalized.Target, read.grant = "file.read", &target, a.ReadGrantID
	prefix, id, err := r.fileSelection(t, &read)
	if errors.Is(err, errLoopScratchAbsent) {
		if err := r.createTaskScratch(t, &read, 0); err != nil {
			return err
		}
		prefix, id, err = r.fileAuthority(t, &read)
	}
	if err != nil {
		return err
	}
	in.scratch = id
	var scratch workspace.Scratch
	if w := t.writers[id]; w != nil {
		release, err := w.Lease(ctx)
		if err != nil {
			return err
		}
		defer release()
		scratch = w.Scratch()
	} else {
		scratch, err = r.workspace.OpenScratch(ctx, id)
		if err != nil {
			return err
		}
	}
	if scratch.ID != id || scratch.ContextID != t.origin.ContextID || scratch.WorkspaceID != a.WorkspaceID {
		return ErrDenied
	}
	root, err := loopRootAt(scratch, prefix, a.Path)
	if err != nil {
		return err
	}
	defer root.root.Close()
	if err := loopCheckEntries(root.root, root.name, false); err != nil {
		return err
	}
	limit, err := queryHistory(ctx, r.service, nil, func(reads *historyReadSet) (int64, error) {
		chain, err := r.service.authorize(ctx, reads, t.origin, a.ReadGrantID, "file.read", []ledger.Resource{target}, nil, 0, r.service.p.through)
		if err != nil {
			return 0, err
		}
		return min(int64(winexec.CommandFileBytes), chain[0].limits.MaxOperationBytes), nil
	})
	if err != nil {
		return err
	}
	return in.walkScratch(ctx, root.root, root.name, a.Path, "", limit)
}

func (in *commandInput) walkFolder(ctx context.Context, f *durable.Folder, base, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	list, err := f.ListCommandFiles(base)
	if err != nil {
		return err
	}
	if list.Incomplete {
		return winexec.ErrCommandInput
	}
	in.skipped += list.Skipped
	for _, e := range list.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		p, name := commandPath(base, e.Name), commandPath(rel, e.Name)
		if !commandPathAllowed(p) || e.Bytes > winexec.CommandFileBytes {
			in.skipped++
			continue
		}
		if e.IsDir {
			in.files = append(in.files, winexec.InputFile{Path: name, Directory: true})
			if err := in.walkFolder(ctx, f, p, name); err != nil {
				return err
			}
			continue
		}
		body, err := f.ReadCommandFile(p, winexec.CommandFileBytes)
		if err != nil {
			in.skipped++
			continue
		}
		if err := in.add(name, body); err != nil {
			return err
		}
	}
	return nil
}

func (in *commandInput) walkScratch(ctx context.Context, root *os.Root, dir, base, rel string, limit int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := root.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return ErrDenied
	}
	f, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return ErrDenied
	}
	for {
		entries, readErr := f.ReadDir(128)
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := commandPath(rel, e.Name())
			if !commandPathAllowed(commandPath(base, name)) || e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				in.skipped++
				continue
			}
			p := commandPath(dir, e.Name())
			if e.IsDir() {
				in.files = append(in.files, winexec.InputFile{Path: name, Directory: true})
				if err := in.walkScratch(ctx, root, p, base, name, limit); err != nil {
					return err
				}
				continue
			}
			body, _, err := loopReadFile(root, p, limit)
			if err != nil {
				in.skipped++
				continue
			}
			if err := in.add(name, body); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

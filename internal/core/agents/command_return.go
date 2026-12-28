package agents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func commandFolderOperation(e ledger.FolderChangeEntry) string {
	if e.After.State == "absent" {
		return "folder.delete"
	}
	return "folder.write"
}

func refusedCommandPath(p string) string {
	var b strings.Builder
	for _, r := range p {
		s := string(r)
		if unicode.IsControl(r) {
			s = fmt.Sprintf(`\u%04x`, r)
		}
		if b.Len()+len(s) > 256 {
			break
		}
		b.WriteString(s)
	}
	return b.String()
}

type returnedFile struct {
	entry ledger.FolderChangeEntry
	body  []byte
	grant uuid.UUID
}

// Names are relative to the private copy. A refusal may appear in the tool
// result but must never acquire a path in a replayable manifest.
func commandCandidates(base string, input commandInput, candidates []winexec.CommandChange) ([]returnedFile, []commandFile, bool) {
	if len(candidates) > 512 {
		return nil, nil, false
	}
	names := make(map[string]int)
	var size int64
	for _, c := range candidates {
		names[strings.ToUpper(c.Path)]++
		size += int64(len(c.Data))
		if before, ok := input.before[c.Path]; ok {
			size += before.Bytes
		}
	}
	if size > 16<<20 {
		return nil, nil, false
	}
	var accepted []returnedFile
	var refused []commandFile
	for _, c := range candidates {
		p := commandPath(base, c.Path)
		before, copied := input.before[c.Path]
		if !copied {
			before = ledger.FolderFileState{State: "absent"}
		}
		action, cause := "write", c.Cause
		if c.Delete {
			action = "delete"
		}
		switch {
		case !commandPathAllowed(p) || names[strings.ToUpper(c.Path)] != 1 || c.Delete && !copied:
			cause = "path_refused"
		case len(c.Data) > winexec.CommandFileBytes:
			cause = "too_large"
		case !utf8.Valid(c.Data) || bytes.IndexByte(c.Data, 0) >= 0:
			cause = "not_text"
		}
		if cause != "" {
			if cause != "too_large" && cause != "not_text" {
				cause, p = "path_refused", refusedCommandPath(p)
			}
			refused = append(refused, commandFile{p, action, "not_applied", cause})
			continue
		}
		after := ledger.FolderFileState{State: "absent"}
		if !c.Delete {
			after = folderFile(c.Data)
		}
		accepted = append(accepted, returnedFile{entry: ledger.FolderChangeEntry{Path: p, Before: before, After: after}, body: c.Data})
	}
	slices.SortFunc(accepted, func(a, b returnedFile) int { return strings.Compare(a.entry.Path, b.entry.Path) })
	return accepted, refused, true
}

func (s *Service) publishCommandObject(origin ledger.Origin, raw []byte) (ledger.ObjectRef, error) {
	scope, err := s.scopePath(submissionIDs{origin.AgentID, origin.SessionID, origin.ContextID}, "context")
	if err != nil {
		return ledger.ObjectRef{}, err
	}
	digest, err := scope.publishObject(raw)
	return ledger.ObjectRef{SHA256: digest, Bytes: int64(len(raw))}, err
}

func (s *Service) saveCommandResults(origin ledger.Origin, results ledger.CommandResults, end *ledger.CommandEndArguments) error {
	raw, err := results.Encode()
	if err != nil {
		return err
	}
	ref, err := s.publishCommandObject(origin, raw)
	if err != nil {
		return err
	}
	end.Results = &ref
	return nil
}

// Pin each applicable change grant before the first file. Missing permission
// is ordinary for a read-only command. Losing a selected grant cuts return short.
func (s *Service) selectChangeGrants(t *loopTurn, a ledger.CommandRunArguments, files []returnedFile) error {
	ctx := context.Background()
	_, err := queryHistory(ctx, s, nil, func(reads *historyReadSet) (struct{}, error) {
		for i, f := range files {
			var err error
			if a.Kind == "folder" {
				files[i].grant, err = s.folderGrantLocked(ctx, reads, t.origin, a.WorkspaceID, commandFolderOperation(f.entry))
			} else {
				target := commandTarget(t.origin, a.WorkspaceID, f.entry.Path)
				files[i].grant, err = s.loopGrantLocked(ctx, reads, t.origin, "file.write", []ledger.Resource{target}, int64(len(f.body)))
			}
			if err != nil && !errors.Is(err, ErrDenied) {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	return err
}

func (r *loopRuntime) returnCommandFiles(t *loopTurn, inv *loopInvocation, request *commandGroup, end *ledger.CommandEndArguments, input commandInput, candidates []winexec.CommandChange) ([]commandFile, error) {
	s, a := r.service, request.request()
	files, answer, ok := commandCandidates(a.Path, input, candidates)
	if !ok {
		end.Reason = "command_return_bound"
		return nil, nil
	}
	if len(files) == 0 {
		return answer, nil
	}
	manifest := ledger.CommandManifest{Schema: 1}
	for _, f := range files {
		manifest.Entries = append(manifest.Entries, f.entry)
	}
	raw, err := manifest.Encode()
	if err != nil {
		end.Reason = "command_return_bound"
		return nil, nil
	}
	if err := s.selectChangeGrants(t, a, files); err != nil {
		return nil, err
	}
	ref, err := s.publishCommandObject(t.origin, raw)
	if err != nil {
		return nil, err
	}
	_, err = s.recordCommandStep(request, "command.return", ledger.CommandReturnArguments{RequestSequence: int64(request.sequence), ExitCode: *end.ExitCode, Manifest: ref})
	if err != nil {
		return nil, err
	}
	results := ledger.CommandResults{Schema: 1}
	stopped := false
	for i, f := range files {
		e := f.entry
		result := ledger.CommandResultEntry{Path: e.Path, State: "not_applied"}
		switch {
		case stopped:
			result.Cause = "not_reached"
		case s.loopBoundary(t) != "" || s.commandBoundary(context.Background(), t, inv) != nil:
			result.Cause = "right_taken"
		case f.grant == (uuid.UUID{}):
			result.Cause = "no_change_right"
		case a.Kind == "folder":
			if err := r.returnFolderFile(t, inv, f, &result); err != nil {
				return nil, err
			}
		default:
			r.returnProjectFile(t, inv, input.scratch, f, i, &result)
		}
		if result.Cause == "right_taken" {
			stopped = true
		}
		results.Entries = append(results.Entries, result)
		action := strings.TrimPrefix(commandFolderOperation(e), "folder.")
		answer = append(answer, commandFile{e.Path, action, result.State, result.Cause})
	}
	return answer, s.saveCommandResults(t.origin, results, end)
}

func commandFolderCause(reason string) string {
	switch reason {
	case "authority_lost":
		return "right_taken"
	case "folder_conflict", "changed_since":
		return "conflict"
	case "folder_in_use":
		return "in_use"
	case "folder_not_text":
		return "not_text"
	case "folder_path_refused":
		return "path_refused"
	default:
		return "failed"
	}
}

func commandFolderResult(path string, d folderDecision) ledger.CommandResultEntry {
	e := ledger.CommandResultEntry{Path: path, State: d.Outcome, Receipt: int64(d.Sequence)}
	if d.Outcome != "applied" {
		e.Cause = commandFolderCause(d.Reason)
	}
	return e
}

func (r *loopRuntime) returnFolderFile(t *loopTurn, inv *loopInvocation, file returnedFile, out *ledger.CommandResultEntry) error {
	s, ctx := r.service, context.Background()
	e := file.entry
	m := folderMutation{op: commandFolderOperation(e), path: e.Path, text: string(file.body), expected: "absent"}
	if e.Before.State == "file" {
		m.expected = e.Before.SHA256.String()
	}
	authorized := func() bool {
		if s.loopBoundary(t) != "" || s.commandBoundary(ctx, t, inv) != nil {
			return false
		}
		_, err := queryHistory(ctx, s, nil, func(reads *historyReadSet) (struct{}, error) {
			return struct{}{}, s.authorizeFolder(ctx, reads, t.origin, file.grant, m.op, inv.folder.FolderID, s.p.through)
		})
		return err == nil
	}
	release, err := s.acquireFolder(ctx)
	if err != nil {
		out.Cause = "right_taken"
		return nil
	}
	defer release()
	if !authorized() {
		out.Cause = "right_taken"
		return nil
	}
	folder, err := s.openFolder(inv.folder)
	if err == nil {
		defer folder.Close()
		sub := ledger.FolderChangeSubmission{Schema: 17, Actor: "agent", Origin: t.origin, TurnID: t.id, Operation: "folder.command_change", Arguments: ledger.FolderIntentArguments{FolderID: inv.folder.FolderID, GrantID: file.grant, ToolID: inv.id, StartedSequence: int64(inv.started.first + 1), RequestSHA256: inv.started.start.RequestSHA256}}
		var status folderStatus
		status, err = s.applyFolder(ctx, folder, m, uuid.NewV7(), sub, authorized)
		if err == nil {
			*out = commandFolderResult(e.Path, status.decision)
			return nil
		}
	}
	var refusal *durable.FolderError
	switch {
	case errors.As(err, &refusal):
		out.Cause = commandFolderCause(refusal.Cause)
	case errors.Is(err, ErrDenied), errors.Is(err, ErrContinuationStale):
		out.Cause = "right_taken"
	case loopBusy(err):
		out.Cause = "in_use"
	default:
		return err // an uncertain intent or finish belongs to recovery
	}
	return nil
}

func commandTemporary(name string, id uuid.UUID, index int) string {
	return path.Join(path.Dir(name), fmt.Sprintf(".dwarf-tool-%s-%d", id, index))
}

func observeProjectFile(root loopFileRoot, e ledger.FolderChangeEntry) (string, os.FileMode) {
	if loopCheckEntries(root.root, root.name, true) != nil {
		return "unknown", 0
	}
	body, info, err := loopReadFile(root.root, root.name, winexec.CommandFileBytes)
	if err != nil {
		if _, err := root.root.Lstat(root.name); !errors.Is(err, os.ErrNotExist) {
			return "unknown", 0
		}
		if e.Before.State == "absent" {
			return "not_applied", 0600
		}
		if e.After.State == "absent" {
			return "applied", 0
		}
	} else {
		actual := folderFile(body)
		if e.Before.State == "file" && *e.Before.ObjectRef == *actual.ObjectRef {
			return "not_applied", info.Mode().Perm()
		}
		if e.After.State == "file" && *e.After.ObjectRef == *actual.ObjectRef {
			return "applied", 0
		}
	}
	return "unknown", 0
}

func (r *loopRuntime) returnProjectFile(t *loopTurn, inv *loopInvocation, id uuid.UUID, file returnedFile, index int, out *ledger.CommandResultEntry) {
	s, a, e := r.service, inv.command, file.entry
	ctx := context.Background()
	target := commandTarget(t.origin, a.WorkspaceID, e.Path)
	write := *inv
	write.normalized.Operation, write.normalized.Target, write.grant = "file.write", &target, file.grant
	prefix, scratchID, err := r.fileAuthority(t, &write)
	if err != nil || scratchID != id {
		out.Cause = "right_taken"
		return
	}
	w := t.writers[id]
	if w == nil {
		w, err = r.workspace.BeginWrite(ctx, workspace.WriteBinding{WriterID: uuid.NewV7(), ContextID: t.origin.ContextID, AgentID: t.origin.AgentID, TaskAgentID: t.origin.AgentID, TaskScratchID: id})
		if err != nil {
			out.Cause = "in_use"
			return
		}
		t.writers[id] = w
	}
	release, err := w.Lease(ctx)
	if err != nil {
		out.Cause = "in_use"
		return
	}
	defer release()
	scratch := w.Scratch()
	if scratch.ID != id || scratch.ContextID != t.origin.ContextID || scratch.WorkspaceID != a.WorkspaceID {
		out.Cause = "right_taken"
		return
	}
	root, err := loopRootAt(scratch, prefix, e.Path)
	if err != nil {
		out.Cause = "path_refused"
		return
	}
	defer root.root.Close()
	state, mode := observeProjectFile(root, e)
	if state != "not_applied" {
		out.Cause = "conflict"
		if e.Before.State == "absent" && loopCheckEntries(root.root, root.name, true) != nil {
			out.Cause = "path_refused"
		}
		return
	}
	tmp := commandTemporary(root.name, inv.effectID, index)
	if e.After.State == "file" {
		f, err := root.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			out.Cause = "failed"
			return
		}
		defer root.root.Remove(tmp)
		_, err = f.Write(file.body)
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err != nil || closeErr != nil {
			out.Cause = "failed"
			return
		}
	}
	if s.loopBoundary(t) != "" || s.commandBoundary(ctx, t, inv) != nil {
		out.Cause = "right_taken"
		return
	}
	if _, current, err := r.fileAuthority(t, &write); err != nil || current != id {
		out.Cause = "right_taken"
		return
	}
	if state, _ := observeProjectFile(root, e); state != "not_applied" {
		out.Cause = "conflict"
		return
	}
	if e.After.State == "absent" {
		err = root.root.Remove(root.name)
	} else {
		err = root.root.Rename(tmp, root.name)
	}
	out.State, _ = observeProjectFile(root, e)
	if err != nil || out.State != "applied" {
		out.Cause = "failed"
	}
}

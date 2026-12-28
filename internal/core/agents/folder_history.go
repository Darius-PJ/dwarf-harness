package agents

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

const (
	folderCopyBytes  = 64 << 20
	folderCopyCount  = 4096
	folderPageSize   = 20
	folderHistoryDir = "folder-history"
)

type folderCopies struct {
	limit, bytes int64
	sizes        map[string]int64
}

// Account once per open, including orphaned copies. Neither this inventory
// nor an earlier page is evidence of the continued presence of any content.
func (s *Service) loadFolderCopies(create bool) (string, error) {
	dir := filepath.Join(s.colony, folderHistoryDir)
	copies := &s.folderCopies
	err := s.dirs.checkDirectories([]string{s.colony, folderHistoryDir}, create)
	if errors.Is(err, os.ErrNotExist) && !create {
		copies.sizes, copies.bytes = map[string]int64{}, 0
		return dir, nil
	}
	if err != nil || copies.sizes != nil {
		return dir, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	sizes := make(map[string]int64)
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		id, err := uuid.Parse(name)
		if err != nil || !validID(id) || id.String() != name {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		sizes[name] = info.Size()
		total += info.Size()
	}
	copies.sizes, copies.bytes = sizes, total
	return dir, nil
}

func (c *folderCopies) drop(dir, name string) error {
	path := filepath.Join(dir, name)
	_, err := regularEntry(path)
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	c.bytes -= c.sizes[name]
	delete(c.sizes, name)
	return nil
}

func (s *Service) keepFolderCopy(id uuid.UUID, body []byte) error {
	dir, err := s.loadFolderCopies(true)
	if err != nil {
		return err
	}
	copies := &s.folderCopies
	name, n := id.String(), int64(len(body))
	if n > copies.limit {
		return ErrTooLarge
	}
	// Lookup already proved no intent: a same-name file is a prior orphan.
	if _, ok := copies.sizes[name]; ok {
		if err := copies.drop(dir, name); err != nil {
			return err
		}
	}
	for copies.bytes+n > copies.limit || len(copies.sizes) >= folderCopyCount {
		oldest := ""
		for candidate := range copies.sizes {
			if oldest == "" || candidate < oldest {
				oldest = candidate
			}
		}
		if err := copies.drop(dir, oldest); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	written, err := file.Write(body)
	copies.sizes[name] = int64(written)
	copies.bytes += int64(written)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return durable.SyncDir(dir)
}

// The digest and length are always checked, including for a zero-byte file
// (which needs no disk copy). Never follow an unexpected entry or read past
// the per-change bound, even when the store has been modified externally.
func (s *Service) folderCopy(g *folderGroup) ([]byte, bool) {
	before := g.intent().Entries[0].Before
	if before.Bytes == 0 {
		return nil, before.SHA256 == sha256.Sum256(nil)
	}
	if before.Bytes > durable.FolderChangeBytes || s.dirs.checkDirectories([]string{s.colony, folderHistoryDir}, false) != nil {
		return nil, false
	}
	path := filepath.Join(s.colony, folderHistoryDir, g.command.CommandID.String())
	info, err := regularEntry(path)
	if err != nil || info.Size() != before.Bytes {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(f, before.Bytes+1))
	if errors.Join(err, f.Close()) != nil || int64(len(body)) != before.Bytes || sha256.Sum256(body) != before.SHA256 {
		return nil, false
	}
	return body, true
}

// ClearFolderCopies removes kept content, not the change log or user files.
func (s *Service) ClearFolderCopies(ctx context.Context) (count int, bytes int64, err error) {
	release, err := s.acquireFolder(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer release()
	dir, err := s.loadFolderCopies(false)
	if err != nil {
		return 0, 0, err
	}
	copies := &s.folderCopies
	for name, n := range copies.sizes {
		if err := copies.drop(dir, name); err != nil {
			return count, bytes, err
		}
		count++
		bytes += n
	}
	if count != 0 {
		err = durable.SyncDir(dir)
	}
	return count, bytes, err
}

type FolderChangesQuery struct {
	Agent           string
	CommandSequence uint64
	BeforeSequence  uint64
	ThroughSequence *uint64
	Limit           int
	Attempt         uuid.UUID
}

type FolderChangeRow struct {
	Sequence, RestoreOf           uint64
	Agent, Folder, FolderPath     string
	FolderID                      uuid.UUID
	Operation, Path, NewPath      string
	Created, Deleted              bool
	Outcome, Reason               string
	EarlierContent, Kept          bool
	Applied, NotReturned, Unknown int // command.run only
}

type FolderChangesPage struct {
	Rows                        []FolderChangeRow
	ThroughSequence, NextBefore uint64
	KeptBytes, LimitBytes       int64
	AttemptOutcome              string
	AttemptSequence             uint64
}

func folderPaths(g *folderGroup) (from, to string) {
	entries := g.intent().Entries
	if len(entries) == 1 {
		return entries[0].Path, ""
	}
	if entries[0].Before.State == "file" {
		return entries[0].Path, entries[1].Path
	}
	return entries[1].Path, entries[0].Path
}

func (s *Service) folderRow(status folderStatus) FolderChangeRow {
	intent := status.intent
	a := intent.intent()
	s.mu.Lock()
	agent := s.p.agents[intent.sub.Origin.AgentID].directory
	folder := s.p.folders[a.FolderID]
	s.mu.Unlock()
	path, newPath := folderPaths(intent)
	row := FolderChangeRow{Sequence: intent.sequence, RestoreOf: uint64(a.RestoreOf), Agent: agent, Folder: folderBase(folder.Path), FolderID: a.FolderID, FolderPath: folder.Path, Operation: intent.sub.Operation, Path: path, NewPath: newPath, Outcome: status.decision.Outcome, Reason: status.decision.Reason}
	if row.Outcome == "" {
		row.Outcome = "deciding"
	}
	if len(a.Entries) == 1 {
		row.Created = a.Entries[0].Before.State == "absent"
		row.Deleted = a.Entries[0].After.State == "absent"
		row.EarlierContent = !row.Created
		if row.EarlierContent {
			_, row.Kept = s.folderCopy(intent)
		}
	}
	return row
}

func (s *Service) visitFolderIntents(ctx context.Context, through uint64, visit func(*folderGroup) error) error {
	return s.scanFileDirectory(ctx, directoryKey{kind: directoryFolderIntent}, 0, through, func(m commandMatch) (bool, error) {
		if m.folder == nil || m.folder.sub.Operation == "folder.finish" {
			return false, nil
		}
		return true, visit(m.folder)
	}, func(c ledger.Commit) error {
		g, err := decodeFolderFamily(draftsOf(c), c.First)
		if err != nil || g == nil || g.sub.Operation == "folder.finish" {
			return err
		}
		return visit(g)
	})
}

// ListFolderChanges returns newest first, with an exclusive intent cursor.
// Attempt lookups do not wait behind an in-progress namespace operation.
func (s *Service) ListFolderChanges(ctx context.Context, q FolderChangesQuery) (FolderChangesPage, error) {
	if q.Limit == 0 {
		q.Limit = folderPageSize
	}
	if q.Limit < 1 || q.Limit > folderPageSize || int64(q.CommandSequence) < 0 || q.Attempt != (uuid.UUID{}) && (!validID(q.Attempt) || q.CommandSequence != 0) {
		return FolderChangesPage{}, ErrInvalid
	}
	if q.Attempt == (uuid.UUID{}) {
		release, err := s.acquireFolder(ctx)
		if err != nil {
			return FolderChangesPage{}, err
		}
		defer release()
	}
	var agent uuid.UUID
	page, err := queryHistory(ctx, s, nil, func(reads *historyReadSet) (FolderChangesPage, error) {
		p := FolderChangesPage{ThroughSequence: s.p.through}
		if q.ThroughSequence != nil && *q.ThroughSequence != s.p.through {
			return p, &RevisionError{Expected: *q.ThroughSequence, Current: s.p.through}
		}
		if q.Agent != "" {
			origin, ok := s.p.toolAgent(q.Agent)
			if !ok {
				return p, ErrNotBound
			}
			agent = origin.AgentID
		}
		if q.Attempt != (uuid.UUID{}) {
			p.AttemptOutcome = "not_found"
			m, err := s.findCommand(ctx, reads, q.Attempt, 0, s.p.through)
			if err != nil {
				return p, err
			}
			if m.folder != nil && m.folder.sub.Operation != "folder.finish" && (agent == (uuid.UUID{}) || agent == m.folder.sub.Origin.AgentID) {
				decision, err := s.folderResult(ctx, reads, m.folder, s.p.through)
				if err != nil {
					return p, err
				}
				p.AttemptSequence, p.AttemptOutcome = m.folder.sequence, decision.Outcome
				if decision.Sequence == 0 {
					p.AttemptOutcome = "deciding"
				}
			}
		}
		return p, nil
	})
	if err != nil || q.Attempt != (uuid.UUID{}) {
		return page, err
	}
	if _, err := s.loadFolderCopies(false); err != nil {
		return FolderChangesPage{}, err
	}
	page.KeptBytes, page.LimitBytes = s.folderCopies.bytes, s.folderCopies.limit
	type selection struct {
		sequence uint64
		intent   *folderGroup
		request  *commandGroup
	}
	var selected []selection
	more := false
	add := func(row selection, origin ledger.Origin) {
		if q.BeforeSequence != 0 && row.sequence >= q.BeforeSequence || agent != (uuid.UUID{}) && origin.AgentID != agent {
			return
		}
		i, _ := slices.BinarySearchFunc(selected, row.sequence, func(a selection, b uint64) int {
			return cmp.Compare(a.sequence, b)
		})
		selected = slices.Insert(selected, i, row)
		if len(selected) > q.Limit {
			more = true
			selected = selected[1:]
		}
	}
	intent := func(g *folderGroup) error {
		if q.CommandSequence != 0 || g.sub.Operation != "folder.command_change" {
			add(selection{sequence: g.sequence, intent: g}, g.sub.Origin)
		}
		return nil
	}
	if q.CommandSequence != 0 {
		request, e := s.commandAt(ctx, nil, int64(q.CommandSequence), page.ThroughSequence)
		if e != nil {
			return FolderChangesPage{}, e
		}
		if request == nil || request.request().Kind != "folder" {
			return FolderChangesPage{}, ErrNotBound
		}
		err = s.visitCommandIntents(ctx, request, page.ThroughSequence, intent)
	} else {
		err = s.visitFolderIntents(ctx, page.ThroughSequence, intent)
		if err == nil {
			err = s.visitCommands(ctx, page.ThroughSequence, func(g *commandGroup) error {
				if g.request().Kind != "folder" {
					return nil
				}
				p, err := s.commandProgress(ctx, nil, g.sequence, page.ThroughSequence)
				if err == nil && p.Return != nil {
					add(selection{sequence: g.sequence, request: g}, g.sub.Origin)
				}
				return err
			})
		}
	}
	if err != nil {
		return FolderChangesPage{}, err
	}
	if more {
		page.NextBefore = selected[0].sequence
	}
	for _, item := range slices.Backward(selected) {
		if item.request != nil {
			row, err := s.commandRow(ctx, item.request, page.ThroughSequence)
			if err != nil {
				return FolderChangesPage{}, err
			}
			page.Rows = append(page.Rows, row)
			continue
		}
		g := item.intent
		decision, err := s.folderResult(ctx, nil, g, page.ThroughSequence)
		if err != nil {
			return FolderChangesPage{}, err
		}
		page.Rows = append(page.Rows, s.folderRow(folderStatus{intent: g, decision: decision}))
	}
	return page, nil
}

func (s *Service) commandRow(ctx context.Context, g *commandGroup, through uint64) (FolderChangeRow, error) {
	s.mu.Lock()
	folder := s.p.folders[g.request().WorkspaceID]
	agent := s.p.agents[g.sub.Origin.AgentID].directory
	s.mu.Unlock()
	row := FolderChangeRow{Sequence: g.sequence, Operation: "command.run", Agent: agent, Folder: folderBase(folder.Path), FolderID: folder.FolderID, FolderPath: folder.Path, Outcome: "deciding"}
	p, err := s.commandProgress(ctx, nil, g.sequence, through)
	if err != nil || p.End == nil {
		return row, err
	}
	row.Outcome, row.Reason = p.End.Outcome, p.End.Reason
	result, err := s.commandToolResult(ctx, g, through)
	if err != nil {
		return row, err
	}
	var output commandEnvelope
	if result.Outcome == "ok" {
		output, err = s.commandEnvelope(ctx, g.sub.Origin, result)
		if err != nil {
			return row, err
		}
	}
	var counts session.CommandNotice
	err = s.commandCounts(ctx, g.sub.Origin, p.End.Results, p.EndSequence, output.Data, &counts)
	row.Applied, row.NotReturned, row.Unknown = counts.Applied, counts.NotReturned, counts.Unknown
	return row, err
}

type FolderRestoreResult struct {
	Original                         FolderChangeRow
	Sequence                         uint64
	Outcome, Reason                  string
	Replayed, FoldersMayRemain       bool
	Restored, Unchanged, NotRestored int // command.run only
}

// RestoreFolderChange compares current content, never the earlier verdict.
// A later outside edit is protected by the same held-file comparison as a tool.
func (s *Service) RestoreFolderChange(ctx context.Context, command uuid.UUID, sequence uint64) (FolderRestoreResult, error) {
	if !validID(command) || int64(sequence) <= 0 {
		return FolderRestoreResult{}, ErrInvalid
	}
	through, err := queryHistory(ctx, s, nil, func(*historyReadSet) (uint64, error) { return s.p.through, nil })
	if err != nil {
		return FolderRestoreResult{}, err
	}
	request, err := s.commandAt(ctx, nil, int64(sequence), through)
	if err != nil {
		return FolderRestoreResult{}, err
	}
	if request == nil {
		return s.restoreOneFile(ctx, command, sequence)
	}
	if request.request().Kind != "folder" {
		return FolderRestoreResult{Outcome: "not_found"}, nil
	}
	match, err := queryHistory(ctx, s, nil, func(reads *historyReadSet) (commandMatch, error) {
		return s.findCommand(ctx, reads, command, 0, s.p.through)
	})
	if err != nil || match.found {
		if err == nil {
			err = ErrCommandMismatch
		}
		return FolderRestoreResult{}, err
	}
	row, err := s.commandRow(ctx, request, through)
	if err != nil {
		return FolderRestoreResult{}, err
	}
	if row.Outcome == "deciding" {
		return FolderRestoreResult{}, ErrRecoveryPending
	}
	// There is no aggregate write. Each restore takes its own gate and
	// compares the live file; repeating the group is safe after a lost reply.
	result := FolderRestoreResult{Original: row, Outcome: "applied"}
	err = s.visitCommandIntents(ctx, request, through, func(intent *folderGroup) error {
		d, err := s.folderResult(ctx, nil, intent, through)
		if err != nil || d.Outcome == "not_applied" {
			return err
		}
		one, err := s.restoreOneFile(ctx, uuid.NewV7(), intent.sequence)
		if err != nil {
			return err
		}
		switch one.Outcome {
		case "applied":
			result.Restored++
		case "unchanged":
			result.Unchanged++
		default:
			result.NotRestored++
		}
		result.FoldersMayRemain = result.FoldersMayRemain || one.FoldersMayRemain
		return nil
	})
	return result, err
}

func (s *Service) restoreOneFile(ctx context.Context, command uuid.UUID, sequence uint64) (FolderRestoreResult, error) {
	var result FolderRestoreResult
	release, err := s.acquireFolder(ctx)
	if err != nil {
		return result, err
	}
	defer release()
	prior, err := s.lookupFolder(ctx, command)
	if err != nil {
		return result, err
	}
	if prior.intent != nil && (prior.intent.sub.Operation != "folder.restore" || prior.intent.intent().RestoreOf != int64(sequence)) {
		return result, ErrCommandMismatch
	}
	original, err := queryHistory(ctx, s, nil, func(reads *historyReadSet) (folderStatus, error) {
		g, err := s.folderIntentAt(ctx, reads, int64(sequence), s.p.through)
		if err != nil || g == nil {
			return folderStatus{}, err
		}
		d, err := s.folderResult(ctx, reads, g, s.p.through)
		return folderStatus{intent: g, decision: d}, err
	})
	if err != nil {
		return result, err
	}
	if original.intent == nil {
		result.Outcome = "not_found"
		return result, nil
	}
	result.Original = s.folderRow(original)
	row := result.Original
	result.FoldersMayRemain = row.Created && strings.Contains(row.Path, "/") || strings.Contains(row.NewPath, "/")
	if prior.intent != nil {
		if prior.decision.Sequence == 0 {
			prior, err = s.recoverFolderIntent(prior.intent)
			if err != nil {
				return result, err
			}
		}
		result.Replayed, result.Sequence, result.Outcome, result.Reason = true, prior.intent.sequence, prior.decision.Outcome, prior.decision.Reason
		return result, nil
	}
	s.mu.Lock()
	folder := s.p.folders[row.FolderID]
	origin := original.intent.sub.Origin
	origin.ContextID = s.p.agents[origin.AgentID].general
	s.mu.Unlock()
	refuse := func(err error) (FolderRestoreResult, error) {
		var failure *durable.FolderError
		if !errors.As(err, &failure) {
			return result, err
		}
		result.Outcome, result.Reason = "refused", failure.Cause
		return result, nil
	}
	f, err := s.openFolder(folder)
	if err != nil {
		return refuse(err)
	}
	defer f.Close()
	m, err := s.reverseFolder(f, original.intent)
	if err != nil {
		return refuse(err)
	}
	if m.op == "" {
		result.Outcome = "unchanged"
		return result, nil
	}
	sub := ledger.FolderChangeSubmission{Schema: 17, Actor: "owner", Origin: origin, Operation: "folder.restore", Arguments: ledger.FolderIntentArguments{FolderID: row.FolderID, RestoreOf: int64(sequence)}}
	status, err := s.applyFolder(ctx, f, m, command, sub, func() bool { return true })
	if err != nil {
		return refuse(err)
	}
	result.Sequence, result.Outcome, result.Reason = status.intent.sequence, status.decision.Outcome, status.decision.Reason
	return result, nil
}

func (s *Service) reverseFolder(f *durable.Folder, g *folderGroup) (folderMutation, error) {
	entries := g.intent().Entries
	conflict := &durable.FolderError{Cause: "folder_conflict"}
	if len(entries) == 2 {
		before, after, ok := observeFolder(f, entries)
		if !ok || !before && !after {
			return folderMutation{}, conflict
		}
		if before {
			return folderMutation{}, nil
		}
		from, to := folderPaths(g)
		source := entries[0].Before
		if source.State == "absent" {
			source = entries[1].Before
		}
		return folderMutation{op: "folder.rename", path: to, newPath: from, expected: source.SHA256.String()}, nil
	}
	e := entries[0]
	current, err := f.Observe(e.Path)
	if err != nil {
		return folderMutation{}, err
	}
	if folderMatches(current, e.Before) {
		return folderMutation{}, nil
	}
	if !folderMatches(current, e.After) && current.Present {
		return folderMutation{}, conflict
	}
	if e.Before.State == "absent" {
		return folderMutation{op: "folder.delete", path: e.Path, expected: e.After.SHA256.String()}, nil
	}
	body, kept := s.folderCopy(g)
	if !kept {
		return folderMutation{}, &durable.FolderError{Cause: "folder_copy_gone"}
	}
	m := folderMutation{op: "folder.write", path: e.Path, text: string(body), expected: "absent"}
	if current.Present {
		m.expected = e.After.SHA256.String()
	}
	return m, nil
}

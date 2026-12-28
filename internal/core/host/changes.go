package host

import (
	"context"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

func wireFolderNotice(v session.FolderNotice) launcher.FolderNotice {
	return launcher.FolderNotice{
		ToolID: v.ToolID, Operation: v.Operation, Outcome: v.Outcome, FolderID: v.FolderID,
		Folder: v.Folder, FolderPath: v.FolderPath, Path: v.Path, NewPath: v.NewPath,
		Cause: v.Cause, Change: int64(v.Change), Native: v.Native, Created: v.Created,
	}
}

func wireFolderChange(v agents.FolderChangeRow) launcher.FolderChange {
	return launcher.FolderChange{
		Sequence: int64(v.Sequence), RestoreOf: int64(v.RestoreOf), Agent: v.Agent,
		Folder: v.Folder, FolderPath: v.FolderPath, FolderID: v.FolderID,
		Operation: v.Operation, Path: v.Path, NewPath: v.NewPath, Created: v.Created, Deleted: v.Deleted,
		Outcome: v.Outcome, Reason: v.Reason, EarlierContent: v.EarlierContent, Kept: v.Kept,
		Applied: v.Applied, NotReturned: v.NotReturned, Unknown: v.Unknown,
	}
}

func (c *connection) folderChanges(a launcher.FolderChanges) (launcher.FolderChangesResult, error) {
	q := agents.FolderChangesQuery{Agent: a.Agent, CommandSequence: uint64(a.CommandSequence), BeforeSequence: uint64(a.BeforeSequence), Limit: a.Limit}
	if a.ThroughSeq != nil {
		through := uint64(*a.ThroughSeq)
		q.ThroughSequence = &through
	}
	// Sample before the read: a command can still be admitted on a live connection.
	var deciding bool
	if a.Attempt != nil {
		q.Attempt = a.Attempt.CommandID
		deciding = c.host.welcomed(a.Attempt.ConnectionID)
	}
	page, err := c.host.composition.Service.ListFolderChanges(c.ctx, q)
	out := launcher.FolderChangesResult{Rows: []launcher.FolderChange{}}
	if errors.Is(err, agents.ErrNotBound) {
		out.CommandUnknown = a.CommandSequence != 0
		out.AgentUnknown = !out.CommandUnknown
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.ThroughSeq, out.NextBefore = int64(page.ThroughSequence), int64(page.NextBefore)
	out.KeptBytes, out.LimitBytes = page.KeptBytes, page.LimitBytes
	out.AttemptOutcome, out.AttemptSequence = page.AttemptOutcome, int64(page.AttemptSequence)
	if deciding && out.AttemptOutcome == "not_found" {
		out.AttemptOutcome = "deciding"
	}
	for _, row := range page.Rows {
		out.Rows = append(out.Rows, wireFolderChange(row))
	}
	return out, nil
}

func (c *connection) folderRestore(id uuid.UUID, a launcher.FolderRestore) (launcher.FolderRestoreResult, error) {
	v, err := c.host.composition.Service.RestoreFolderChange(context.Background(), id, uint64(a.IntentSequence))
	if err != nil {
		return launcher.FolderRestoreResult{}, err
	}
	out := launcher.FolderRestoreResult{
		Sequence: int64(v.Sequence), Outcome: v.Outcome, Reason: v.Reason, Replayed: v.Replayed, FoldersMayRemain: v.FoldersMayRemain,
		Restored: v.Restored, Unchanged: v.Unchanged, NotRestored: v.NotRestored,
	}
	if v.Original.Sequence != 0 {
		row := wireFolderChange(v.Original)
		out.Original = &row
	}
	return out, nil
}

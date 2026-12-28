package agents

import (
	"context"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// Exported members allow a suspended directory fold to retain its answer.
type folderDecision struct {
	Sequence        uint64
	Outcome, Reason string
}

type folderStatus struct {
	intent   *folderGroup
	decision folderDecision
}

func (s *Service) folderIntentAt(ctx context.Context, reads *historyReadSet, seq int64, through uint64) (*folderGroup, error) {
	if m, hit := s.history.fileCommand(uint64(seq), through); hit && ctx.Err() == nil {
		if m.folder != nil && m.folder.sub.Operation != "folder.finish" {
			return m.folder, nil
		}
		return nil, nil
	}
	r, found, err := s.sourceRecord(ctx, reads, seq, through)
	if err != nil || !found || r.Type != ledger.TypeRuntimeFolderChangeIntended {
		return nil, err
	}
	effect, err := ledger.DecodeRuntimeFolderChangeIntended(r.Payload)
	if errors.Is(err, ledger.ErrUnsupportedFolderChange) {
		return nil, &UnsupportedFolderChangeError{Sequence: r.Seq}
	}
	if err != nil {
		return nil, err
	}
	return &folderGroup{sequence: r.Seq, command: ledger.Command{CommandID: effect.CommandID, SubmissionSHA256: effect.SubmissionSHA256}, sub: effect.Submission}, nil
}

func (s *Service) folderResult(ctx context.Context, reads *historyReadSet, intent *folderGroup, through uint64) (folderDecision, error) {
	k := directoryKey{kind: directoryFolderResult, id: intent.command.CommandID}
	apply := func(out *folderDecision, g *folderGroup) error {
		result, ok := g.sub.Arguments.(ledger.FolderResultArguments)
		if !ok || result.IntentSequence != int64(intent.sequence) {
			return nil
		}
		if out.Sequence != 0 || g.sub.Origin != intent.sub.Origin || g.sub.TurnID != intent.sub.TurnID {
			return ErrIntegrity
		}
		*out = folderDecision{Sequence: g.sequence, Outcome: result.Outcome, Reason: result.Reason}
		return nil
	}
	if matches, ok := s.history.fileProgress(ctx, k, intent.sequence, through); ok {
		var out folderDecision
		for _, m := range matches {
			if err := apply(&out, m.folder); err != nil {
				return out, err
			}
		}
		return out, nil
	}
	return foldDirectory(ctx, s, reads, k, intent.sequence, through, directoryReadSelection{Purpose: "folder_result"}, func(out *folderDecision, c ledger.Commit) error {
		g, err := decodeFolderFamily(draftsOf(c), c.First)
		if err != nil || g == nil {
			return err
		}
		return apply(out, g)
	})
}

// The command, not a new comparison with today's file, identifies a retry.
func (s *Service) lookupFolder(ctx context.Context, id uuid.UUID) (folderStatus, error) {
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (folderStatus, error) {
		m, err := s.findCommand(ctx, reads, id, 0, s.p.through)
		if err != nil {
			return folderStatus{}, err
		}
		if !m.found {
			return folderStatus{}, s.loopEffectAvailable(ctx, reads, id, s.p.through)
		}
		if m.folder == nil || m.folder.sub.Operation == "folder.finish" {
			return folderStatus{}, ErrCommandMismatch
		}
		decision, err := s.folderResult(ctx, reads, m.folder, s.p.through)
		return folderStatus{intent: m.folder, decision: decision}, err
	})
}

func (s *Service) finishFolder(intent *folderGroup, outcome, reason string) (folderStatus, error) {
	sub := ledger.FolderChangeSubmission{Schema: 17, Actor: "core", Origin: intent.sub.Origin, TurnID: intent.sub.TurnID, Operation: "folder.finish", Arguments: ledger.FolderResultArguments{IntentSequence: int64(intent.sequence), Outcome: outcome, Reason: reason}}
	g, _, err := s.commitFolder(context.Background(), uuid.NewV7(), sub)
	if err != nil {
		return folderStatus{intent: intent}, errors.Join(ErrRecoveryPending, err)
	}
	return folderStatus{intent: intent, decision: folderDecision{Sequence: g.sequence, Outcome: outcome, Reason: reason}}, nil
}

func folderMatches(state durable.FolderState, want ledger.FolderFileState) bool {
	if !state.Present {
		return want.State == "absent"
	}
	return want.State == "file" && state.SHA256 == want.SHA256 && state.Bytes == want.Bytes
}

func observeFolder(f *durable.Folder, entries []ledger.FolderChangeEntry) (before, after, observed bool) {
	before, after = true, true
	for _, e := range entries {
		state, err := f.Observe(e.Path)
		if err != nil {
			return false, false, false
		}
		before = before && folderMatches(state, e.Before)
		after = after && folderMatches(state, e.After)
	}
	return before, after, true
}

// Only recovery removes an intent's exact temporary leaf. It never prepares,
// repeats or undoes a target change. Equal contents need the extra witness.
func (s *Service) recoverFolderIntent(intent *folderGroup) (folderStatus, error) {
	a := intent.intent()
	s.mu.Lock()
	folder := s.p.folders[a.FolderID]
	s.mu.Unlock()
	f, err := s.openFolder(folder)
	if err != nil {
		reason := "folder_missing"
		var failure *durable.FolderError
		if errors.As(err, &failure) {
			reason = failure.Cause
		}
		return s.finishFolder(intent, "unknown", reason)
	}
	defer f.Close()
	var found bool
	if temp := intent.temporary(); temp != "" {
		found, err = f.RemoveTemporary(a.Entries[0].Path, temp)
	}
	before, after, observed := observeFolder(f, a.Entries)
	switch {
	case !observed || !before && !after || before && after && err != nil:
		return s.finishFolder(intent, "unknown", "changed_since")
	case after && (!before || !found):
		return s.finishFolder(intent, "applied", "recovered")
	default:
		return s.finishFolder(intent, "not_applied", "recovered")
	}
}

func (s *Service) resolveFolderIntent(intent *folderGroup) (folderStatus, error) {
	status, err := s.lookupFolder(context.Background(), intent.command.CommandID)
	if err != nil || status.decision.Sequence != 0 {
		return status, err
	}
	return s.recoverFolderIntent(intent)
}

// RecoverFolderChanges runs after AttachFolders and before loop reconciliation.
// The latter ends interrupted tools, using only the resulting durable receipts.
func (s *Service) RecoverFolderChanges(ctx context.Context) ([]session.FolderRecovery, error) {
	release, err := s.acquireFolder(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	through, err := queryHistory(ctx, s, nil, func(*historyReadSet) (uint64, error) { return s.p.through, nil })
	if err != nil {
		return nil, err
	}
	var pending []*folderGroup
	err = s.visitFolderIntents(ctx, through, func(intent *folderGroup) error {
		decision, err := s.folderResult(ctx, nil, intent, through)
		if err == nil && decision.Sequence == 0 {
			pending = append(pending, intent)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var reports []session.FolderRecovery
	for _, intent := range pending {
		status, err := s.recoverFolderIntent(intent)
		if err != nil {
			return reports, err
		}
		row := s.folderRow(status)
		reports = append(reports, session.FolderRecovery{
			Agent: row.Agent, Folder: row.Folder, Path: row.Path, NewPath: row.NewPath,
			Change: row.Sequence, RestoreOf: row.RestoreOf, Outcome: row.Outcome, Reason: row.Reason,
			Created: row.Created, Deleted: row.Deleted, EarlierContent: row.EarlierContent, Kept: row.Kept,
		})
	}
	return reports, nil
}

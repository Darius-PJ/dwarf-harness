package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

// UnsupportedFolderChangeError identifies the first record requiring a newer reader.
type UnsupportedFolderChangeError struct{ Sequence uint64 }

func (e *UnsupportedFolderChangeError) Error() string {
	return fmt.Sprintf("agents: unsupported folder change at sequence %d", e.Sequence)
}
func (e *UnsupportedFolderChangeError) Unwrap() error { return ledger.ErrUnsupportedFolderChange }

type folderGroup struct {
	sequence uint64 // The effect/receipt, not ledger.command.
	command  ledger.Command
	sub      ledger.FolderChangeSubmission
}

func (g *folderGroup) intent() ledger.FolderIntentArguments {
	return g.sub.Arguments.(ledger.FolderIntentArguments)
}

func decodeFolderFamily(d []ledger.Draft, first uint64) (*folderGroup, error) {
	if !slices.ContainsFunc(d, func(r ledger.Draft) bool {
		return r.Type == ledger.TypeRuntimeFolderChangeIntended || r.Type == ledger.TypeRuntimeFolderChangeResult
	}) {
		return nil, nil
	}
	if len(d) != 2 || d[0].Type != ledger.TypeCommand {
		return nil, inconsistent(first, "folder change group")
	}
	command, err := ledger.DecodeCommand(d[0].Payload)
	if err != nil {
		return nil, inconsistent(first, "folder command")
	}
	var effect ledger.RuntimeFolderChangeIntended
	if d[1].Type == ledger.TypeRuntimeFolderChangeResult {
		v, e := ledger.DecodeRuntimeFolderChangeResult(d[1].Payload)
		effect, err = ledger.RuntimeFolderChangeIntended(v), e
	} else {
		effect, err = ledger.DecodeRuntimeFolderChangeIntended(d[1].Payload)
	}
	if errors.Is(err, ledger.ErrUnsupportedFolderChange) {
		return nil, &UnsupportedFolderChangeError{Sequence: first + 1}
	}
	if err != nil || command.CommandID != effect.CommandID || command.SubmissionSHA256 != effect.SubmissionSHA256 {
		return nil, inconsistent(first, "folder receipt binding")
	}
	sub := effect.Submission
	for _, r := range d {
		if r.TypeVersion != 1 || r.Actor != ledger.Actor(sub.Actor) || r.OperationID != command.CommandID || r.AgentID != sub.Origin.AgentID || r.ExecutionSessionID != sub.Origin.SessionID || r.ContextID != sub.Origin.ContextID || r.TurnID != sub.TurnID || r.MeasurementPath != "" || len(r.BodyRefs) != 0 {
			return nil, inconsistent(first, "folder change envelope")
		}
	}
	return &folderGroup{sequence: first + 1, command: command, sub: sub}, nil
}

// Only the agent intent dispatches work. A hold or a take must not prevent
// recording a result or the owner's independent restore.
func (s *Service) planFolder(ctx context.Context, reads *historyReadSet, g *folderGroup) error {
	sub, through := g.sub, g.sequence-2
	if !s.p.registeredOrigin(sub.Origin) {
		return ErrNotBound
	}
	if sub.Actor != "agent" {
		turn, err := s.promisedContinuation(ctx, reads, g.command.CommandID, through)
		if err != nil {
			return err
		}
		if turn != (uuid.UUID{}) {
			return ErrCommandMismatch
		}
	}
	if result, ok := sub.Arguments.(ledger.FolderResultArguments); ok {
		intent, err := s.folderIntentAt(ctx, reads, result.IntentSequence, through)
		if err != nil {
			return err
		}
		if intent == nil || intent.sub.Origin != sub.Origin || intent.sub.TurnID != sub.TurnID {
			return ErrInvalid
		}
		previous, err := s.folderResult(ctx, reads, intent, through)
		if err != nil {
			return err
		}
		if previous.Sequence != 0 {
			return ErrInvalid
		}
		return nil
	}
	a := g.intent()
	if sub.Actor == "owner" {
		prior, err := s.folderIntentAt(ctx, reads, a.RestoreOf, through)
		if err != nil {
			return err
		}
		if prior == nil || prior.sub.Origin.AgentID != sub.Origin.AgentID || s.p.agents[sub.Origin.AgentID].general != sub.Origin.ContextID || prior.intent().FolderID != a.FolderID || !slices.EqualFunc(prior.intent().Entries, a.Entries, func(x, y ledger.FolderChangeEntry) bool { return x.Path == y.Path }) {
			return ErrInvalid
		}
		return nil
	}
	tool, ok := s.p.loopTools[a.ToolID]
	op := sub.Operation
	if op == "folder.command_change" {
		if !ok || !matchesCommandTool(tool, sub.Origin, sub.TurnID, a.ToolID, a.StartedSequence, a.RequestSHA256) {
			return ErrInvalid
		}
		op = commandFolderOperation(a.Entries[0])
	} else if !ok || !g.matchesTool(tool) {
		return ErrInvalid
	}
	if err := s.guardedContinuation(ctx, reads, sub.Origin, sub.TurnID, "tool", a.ToolID, tool.start.EffectCommandID, through); err != nil {
		return err
	}
	if err := s.guardPromisedCommand(ctx, reads, sub.Origin, g.command.CommandID, through); err != nil {
		return err
	}
	if err := s.guardEligibility(sub.Origin, eligibilityWork{turn: sub.TurnID}, through); err != nil {
		return err
	}
	return s.authorizeFolder(ctx, reads, sub.Origin, a.GrantID, op, a.FolderID, through)
}

func (g *folderGroup) matchesTool(tool loopToolState) bool {
	if g == nil || g.sub.Actor != "agent" {
		return false
	}
	a := g.intent()
	return g.command.CommandID == tool.start.EffectCommandID && g.sub.Origin == tool.origin && g.sub.TurnID == tool.start.ParentTurnID && g.sub.Operation == tool.start.Operation && a.ToolID == tool.start.ToolID && a.StartedSequence == int64(tool.sequence) && a.RequestSHA256 == tool.start.RequestSHA256
}

func folderDrafts(id uuid.UUID, sub ledger.FolderChangeSubmission) ([]ledger.Draft, error) {
	digest, err := sub.Digest()
	if err != nil {
		return nil, err
	}
	v := ledger.RuntimeFolderChangeIntended{CommandID: id, SubmissionSHA256: digest, Submission: sub}
	var effect paidEncoding = v
	typ := ledger.TypeRuntimeFolderChangeIntended
	if sub.Operation == "folder.finish" {
		typ, effect = ledger.TypeRuntimeFolderChangeResult, ledger.RuntimeFolderChangeResult(v)
	}
	var drafts []ledger.Draft
	for i, p := range []paidEncoding{ledger.Command{CommandID: id, SubmissionSHA256: digest}, effect} {
		raw, err := p.Encode()
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, ledger.Draft{Type: []string{ledger.TypeCommand, typ}[i], TypeVersion: 1, Actor: ledger.Actor(sub.Actor), AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID, ContextID: sub.Origin.ContextID, TurnID: sub.TurnID, OperationID: id, Payload: raw})
	}
	return drafts, nil
}

// The gate serializes changes, not ledger writers. A moved tail repeats the
// whole pure phase, starting with lookup, never the namespace operation.
func (s *Service) commitFolder(ctx context.Context, id uuid.UUID, sub ledger.FolderChangeSubmission) (*folderGroup, bool, error) {
	drafts, err := folderDrafts(id, sub)
	if err != nil {
		return nil, false, err
	}
	m, prior, err := s.commitFileEffect(ctx, drafts, sub.Operation == "folder.finish")
	return m.folder, prior, err
}

// F3-163, F3-164 and F3-165 use a single effect as the receipt. Only a
// pre-dispatch commit can give up on contention and ask the loop to retry.
func (s *Service) commitFileEffect(ctx context.Context, drafts []ledger.Draft, final bool) (commandMatch, bool, error) {
	want, err := ledger.DecodeCommand(drafts[0].Payload)
	if err != nil {
		return commandMatch{}, false, err
	}
	id, typ := want.CommandID, drafts[1].Type
	matches := func(m commandMatch) bool {
		return m.command == want && (m.folder != nil && (typ == ledger.TypeRuntimeFolderChangeIntended || typ == ledger.TypeRuntimeFolderChangeResult) ||
			m.sandbox != nil && typ == m.sandbox.typ || m.online != nil && typ == m.online.typ)
	}
	if s.deps.beforeSubmit != nil {
		drafts = s.deps.beforeSubmit(drafts)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	reads := &historyReadSet{}
	for attempt := 1; ; attempt++ {
		var prior commandMatch
		err := s.prepareHistoryLocked(ctx, reads, nil, true, func(reads *historyReadSet) error {
			prior = commandMatch{}
			m, err := s.findCommand(ctx, reads, id, 0, s.p.through)
			if err != nil {
				return err
			}
			if m.found {
				if !matches(m) {
					return ErrCommandMismatch
				}
				prior = m
				return nil
			}
			if len(drafts) != 2 || drafts[1].Type != typ {
				return ErrInvalid
			}
			m = commandMatch{command: want}
			if typ == ledger.TypeRuntimeFolderChangeIntended || typ == ledger.TypeRuntimeFolderChangeResult {
				m.folder, err = decodeFolderFamily(drafts, s.p.through+1)
			} else if onlineType(typ) {
				m.online, err = decodeOnlineFamily(drafts, s.p.through+1)
			} else {
				m.sandbox, err = decodeCommandFamily(drafts, s.p.through+1)
			}
			if err != nil {
				return err
			}
			if !matches(m) || m.folder != nil && m.folder.command != want || m.sandbox != nil && m.sandbox.command != want || m.online != nil && m.online.command != want {
				return ErrInvalid
			}
			if err := s.guardLauncherMatch(ctx, reads, m, s.p.through); err != nil {
				return err
			}
			if err := s.loopEffectAvailable(ctx, reads, id, s.p.through); err != nil {
				return err
			}
			if m.online != nil {
				_, err := s.planOnline(ctx, reads, m.online)
				return err
			}
			if m.sandbox != nil {
				return s.planCommand(ctx, reads, m.sandbox)
			}
			return s.planFolder(ctx, reads, m.folder)
		})
		if err != nil || prior.found {
			return prior, prior.found, err
		}
		ack, err := s.store.SubmitAt(ctx, s.p.through, drafts[0], drafts[1:])
		if errors.Is(err, ledgerstore.ErrTailMoved) {
			if !final && attempt == tailAttempts {
				return commandMatch{}, false, &BusyError{Reason: "ledger_tail"}
			}
			continue
		}
		if err != nil {
			if errors.Is(err, appender.ErrUncertain) || errors.Is(err, appender.ErrPoisoned) {
				s.poisoned = true
			}
			if errors.Is(err, ledgerstore.ErrCommandMismatch) {
				err = ErrCommandMismatch
			}
			return commandMatch{}, false, err
		}
		if err := s.acknowledgeLocked(max(s.p.through, ack.Last)); err != nil {
			s.poisoned = true
			return commandMatch{}, false, err
		}
		m, err := s.findCommand(context.Background(), nil, id, ack.First-1, ack.Last)
		if err != nil || !matches(m) {
			s.poisoned = true
			return commandMatch{}, false, errors.Join(ErrIntegrity, err)
		}
		return m, ack.Duplicate, nil
	}
}

func (s *Service) acquireFolder(ctx context.Context) (func(), error) {
	select {
	case s.folderGate <- struct{}{}:
		if err := s.enter(ctx); err != nil {
			<-s.folderGate
			return nil, err
		}
		return func() { s.active.Done(); <-s.folderGate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closeSignal:
		return nil, ErrClosed
	}
}

// A restore uses the same compare-and-swap primitives as a tool. The operation
// here describes the actual file work; the owner submission says folder.restore.
type folderMutation struct {
	op, path, newPath                string
	expected, text, oldText, newText string
}

func (m *folderMutation) prepare(f *durable.Folder) (*durable.FolderChange, error) {
	if m.op == "folder.write" && m.expected == "absent" {
		return f.PrepareCreate(m.path, m.text)
	}
	digest, err := ledger.ParseDigest(m.expected)
	if err != nil {
		return nil, ErrInvalid
	}
	switch m.op {
	case "folder.delete":
		return f.PrepareDelete(m.path, digest)
	case "folder.rename":
		return f.PrepareRename(m.path, m.newPath, digest)
	case "folder.edit":
		body, err := f.Read(m.path, durable.FolderChangeBytes)
		if err != nil {
			return nil, changeFailure(err)
		}
		text := string(body)
		if sha256.Sum256(body) != digest || m.oldText == "" || strings.Count(text, m.oldText) != 1 {
			return nil, &durable.FolderError{Cause: "folder_conflict"}
		}
		m.text = strings.Replace(text, m.oldText, m.newText, 1)
	case "folder.write":
	default:
		return nil, ErrInvalid
	}
	// Compare again under the held handle, even after an edit's initial read.
	return f.PrepareReplace(m.path, digest, m.text)
}

func changeFailure(err error) error {
	var failure *durable.FolderError
	if errors.As(err, &failure) && failure.Cause == "folder_file_absent" {
		return &durable.FolderError{Cause: "folder_conflict"}
	}
	return err
}

func folderFile(body []byte) ledger.FolderFileState {
	return ledger.FolderFileState{State: "file", ObjectRef: &ledger.ObjectRef{SHA256: sha256.Sum256(body), Bytes: int64(len(body))}}
}

func (m folderMutation) entries(before []byte) []ledger.FolderChangeEntry {
	absent := ledger.FolderFileState{State: "absent"}
	e := ledger.FolderChangeEntry{Path: m.path, Before: absent, After: absent}
	if m.expected != "absent" {
		e.Before = folderFile(before)
	}
	if m.op == "folder.rename" {
		to := ledger.FolderChangeEntry{Path: m.newPath, Before: absent, After: e.Before}
		if to.Path < e.Path {
			return []ledger.FolderChangeEntry{to, e}
		}
		return []ledger.FolderChangeEntry{e, to}
	}
	if m.op != "folder.delete" {
		e.After = folderFile([]byte(m.text))
	}
	return []ledger.FolderChangeEntry{e}
}

func (g *folderGroup) temporary() string {
	entries := g.intent().Entries
	if len(entries) != 1 || entries[0].After.State != "file" {
		return ""
	}
	return ".dwarf-" + g.command.CommandID.String() + ".tmp"
}

// Called with the colony slot, no Core lock. Nothing below a durable intent
// uses the caller's cancellation to abandon the result or to retry Apply.
func (s *Service) applyFolder(ctx context.Context, f *durable.Folder, m folderMutation, id uuid.UUID, sub ledger.FolderChangeSubmission, authorize func() bool) (folderStatus, error) {
	change, err := m.prepare(f)
	if err != nil {
		return folderStatus{}, changeFailure(err)
	}
	defer change.Close()
	a := sub.Arguments.(ledger.FolderIntentArguments)
	a.Entries = m.entries(change.Before)
	sub.Arguments = a
	if len(a.Entries) == 1 && len(change.Before) > 0 {
		if err := s.keepFolderCopy(id, change.Before); err != nil {
			return folderStatus{}, &durable.FolderError{Cause: "folder_failed"}
		}
	}
	change.Before = nil
	intent, prior, err := s.commitFolder(ctx, id, sub)
	if err != nil {
		return folderStatus{}, err
	}
	if prior {
		return s.resolveFolderIntent(intent)
	}
	if s.deps.afterFolderIntent != nil {
		s.deps.afterFolderIntent()
	}
	// Apply owns cleanup of its held temporary file. A second removal by
	// name could delete an unrelated replacement after it closed the handle.
	changed, applyErr := change.Apply(intent.temporary(), authorize)
	if s.deps.afterFolderApply != nil {
		s.deps.afterFolderApply()
	}
	_, after, observed := observeFolder(f, a.Entries)
	outcome, reason := "not_applied", "authority_lost"
	if changed {
		outcome, reason = "applied", ""
		if !observed || !after {
			outcome, reason = "unknown", "changed_since"
		}
	} else if applyErr != nil {
		var failure *durable.FolderError
		reason = "folder_failed"
		if errors.As(changeFailure(applyErr), &failure) {
			reason = failure.Cause
		}
	}
	return s.finishFolder(intent, outcome, reason)
}

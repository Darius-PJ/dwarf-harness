package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
)

func (s *Service) lookupCommand(ctx context.Context, id uuid.UUID) (commandProgress, error) {
	return queryHistory(ctx, s, nil, func(reads *historyReadSet) (commandProgress, error) {
		m, err := s.findCommand(ctx, reads, id, 0, s.p.through)
		if err != nil || !m.found {
			return commandProgress{}, err
		}
		if m.sandbox == nil || m.sandbox.typ != ledger.TypeRuntimeCommandRequested {
			return commandProgress{}, ErrCommandMismatch
		}
		p, err := s.commandProgress(ctx, reads, m.sandbox.sequence, s.p.through)
		if err == nil && p.End == nil {
			return p, ErrRecoveryPending
		}
		return p, err
	})
}

func (s *Service) visitCommands(ctx context.Context, through uint64, visit func(*commandGroup) error) error {
	return s.scanFileDirectory(ctx, directoryKey{kind: directoryCommandRequest}, 0, through, func(m commandMatch) (bool, error) {
		if m.sandbox == nil || m.sandbox.typ != ledger.TypeRuntimeCommandRequested {
			return false, nil
		}
		return true, visit(m.sandbox)
	}, func(c ledger.Commit) error {
		g, err := decodeCommandFamily(draftsOf(c), c.First)
		if err != nil || g == nil || g.typ != ledger.TypeRuntimeCommandRequested {
			return err
		}
		return visit(g)
	})
}

func (s *Service) commandRoot(request *commandGroup) string {
	return filepath.Join(s.colony, "commands", request.command.CommandID.String())
}

// RecoverCommands runs after RecoverFolderChanges and before loop recovery.
// Only an unfinished request can acquire a new end. Retained roots are
// retried on every startup without amending that historical observation.
func (s *Service) RecoverCommands(ctx context.Context) ([]session.CommandRecovery, error) {
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.active.Done()
	s.mu.Lock()
	if s.commandSlot != nil {
		s.mu.Unlock()
		return nil, ErrRecoveryPending
	}
	s.commandSlot = &activeCommand{returning: true}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.commandSlot = nil; s.mu.Unlock() }()
	through, err := queryHistory(ctx, s, nil, func(*historyReadSet) (uint64, error) { return s.p.through, nil })
	if err != nil {
		return nil, err
	}
	var reports []session.CommandRecovery
	err = s.visitCommands(ctx, through, func(request *commandGroup) error {
		p, err := s.commandProgress(ctx, nil, request.sequence, through)
		if err != nil || p.End != nil && p.End.Closure != "unconfirmed" && p.End.Cleanup != "pending" {
			return err
		}
		root := s.commandRoot(request)
		if p.End != nil {
			if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
				return nil
			}
		}
		s.mu.Lock()
		agent := s.p.agents[request.sub.Origin.AgentID].directory
		s.mu.Unlock()
		report := session.CommandRecovery{Sequence: request.sequence, Agent: agent, Directory: root, Project: request.request().Kind == "workspace", Interrupted: p.End == nil, Closure: "closed", Cleanup: "removed"}
		recovery, _ := winexec.RecoverCommand(ctx, s.colony, request.command.CommandID)
		if err := ctx.Err(); err != nil {
			return err
		}
		if recovery.State != winexec.Closed {
			// A crash immediately after the request may predate even the
			// commands directory. No process can precede its root.
			if _, err := os.Lstat(filepath.Dir(root)); !errors.Is(err, os.ErrNotExist) {
				report.Closure, report.Cleanup = "unconfirmed", "retained"
			}
		} else if !recovery.ResourcesReusable {
			report.Cleanup = "pending"
		}
		if p.End == nil {
			end := ledger.CommandEndArguments{RequestSequence: int64(request.sequence), Outcome: "unknown", Reason: "host_lost", Closure: report.Closure, Cleanup: report.Cleanup}
			if p.Return != nil {
				end.Outcome, end.ExitCode = "exited", &p.Return.ExitCode
				if err := s.recoverCommandFiles(ctx, request, p, through, &end, &report); err != nil {
					return err
				}
			}
			if _, err := s.recordCommandStep(request, "command.end", end); err != nil {
				return err
			}
		}
		if report.Interrupted || report.Cleanup != "removed" {
			reports = append(reports, report)
		}
		return nil
	})
	return reports, err
}

func (s *Service) recoverCommandFiles(ctx context.Context, request *commandGroup, p commandProgress, through uint64, end *ledger.CommandEndArguments, report *session.CommandRecovery) error {
	raw, err := s.readLoopObject(ctx, request.sub.Origin, p.Return.Manifest)
	if err != nil {
		return err
	}
	manifest, err := ledger.DecodeCommandManifest(raw)
	if err != nil {
		return commandDecodeError(err, p.ReturnSequence)
	}
	decisions := make(map[string]folderDecision)
	if !report.Project {
		err := s.visitCommandIntents(ctx, request, through, func(g *folderGroup) error {
			d, err := s.folderResult(ctx, nil, g, through)
			if err != nil {
				return err
			}
			if d.Sequence == 0 {
				return ErrRecoveryPending
			}
			decisions[g.intent().Entries[0].Path] = d
			return nil
		})
		if err != nil {
			return err
		}
	}
	results := ledger.CommandResults{Schema: 1}
	for i, e := range manifest.Entries {
		result := ledger.CommandResultEntry{Path: e.Path, State: "not_applied", Cause: "not_reached"}
		if report.Project {
			result.State, result.Cause = s.recoverProjectFile(ctx, request, e, i), ""
			if result.State == "unknown" {
				result.Cause = "failed"
			} else if result.State == "not_applied" {
				result.Cause = "not_reached"
			}
		} else if d, ok := decisions[e.Path]; ok {
			result = commandFolderResult(e.Path, d)
		}
		switch result.State {
		case "applied":
			report.Applied++
		case "unknown":
			report.Unknown++
		}
		results.Entries = append(results.Entries, result)
	}
	return s.saveCommandResults(request.sub.Origin, results, end)
}

func (s *Service) visitCommandIntents(ctx context.Context, request *commandGroup, through uint64, visit func(*folderGroup) error) error {
	a := request.request()
	return s.visitFolderIntents(ctx, through, func(g *folderGroup) error {
		if g.sub.Operation != "folder.command_change" || g.sub.Origin != request.sub.Origin || g.sub.TurnID != request.sub.TurnID || g.intent().ToolID != a.ToolID || g.intent().StartedSequence != a.StartedSequence {
			return nil
		}
		return visit(g)
	})
}

func (s *Service) recoverProjectFile(ctx context.Context, request *commandGroup, e ledger.FolderChangeEntry, index int) string {
	a, origin := request.request(), request.sub.Origin
	s.mu.Lock()
	ws := s.folderHost.workspace
	var id uuid.UUID
	for scratch, v := range s.p.scratches {
		if v.WorkspaceID == a.WorkspaceID && v.ContextID == origin.ContextID && v.ParentScratchID == (uuid.UUID{}) && !v.closed && v.sequence < request.sequence {
			id = scratch
			break
		}
	}
	s.mu.Unlock()
	if ws == nil || id == (uuid.UUID{}) {
		return "unknown"
	}
	scratch, err := ws.OpenScratch(ctx, id)
	if err != nil || scratch.ContextID != origin.ContextID || scratch.WorkspaceID != a.WorkspaceID || scratch.ID != id {
		return "unknown"
	}
	root, err := loopRootAt(scratch, a.Path, e.Path)
	if err != nil {
		return "unknown"
	}
	defer root.root.Close()
	if err := loopCheckEntries(root.root, root.name, true); err != nil {
		return "unknown"
	}
	if e.After.State == "file" {
		tmp := commandTemporary(root.name, request.command.CommandID, index)
		if err := root.root.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "unknown"
		}
	}
	state, _ := observeProjectFile(root, e)
	return state
}

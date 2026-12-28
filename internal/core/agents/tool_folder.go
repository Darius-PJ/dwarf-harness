package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/durable"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

type folderHost struct {
	workspace *workspace.Service
	program   string
	appData   []string
}

// AttachFolders supplies the host's protected locations. Incomplete protection
// closes the folder entrances without affecting other Core operations.
func (s *Service) AttachFolders(ws *workspace.Service, program string, appData []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folderHost = folderHost{workspace: ws, program: program, appData: slices.Clone(appData)}
}

// List registrations afresh, outside Service.mu, for every inspect and open.
// Only durable can decide whether a registered directory is actually gone.
func (s *Service) folderProtection() durable.FolderProtection {
	s.mu.Lock()
	host := s.folderHost
	s.mu.Unlock()
	if host.workspace == nil {
		return durable.FolderProtection{}
	}
	projects, err := host.workspace.ListWorkspaces()
	if err != nil {
		return durable.FolderProtection{}
	}
	p := durable.FolderProtection{Colony: s.colony, Program: host.program, AppData: host.appData}
	for _, project := range projects {
		p.Repositories = append(p.Repositories, filepath.FromSlash(project.CommonDir))
	}
	return p
}

type folderInspection struct {
	folder  ledger.ToolRightsFolder
	outcome ToolRightsOutcome
	reason  string
}

func (s *Service) inspectFolder(path string) *folderInspection {
	location, err := durable.InspectFolder(path, s.folderProtection())
	if err != nil {
		var failure *durable.FolderError
		if errors.As(err, &failure) {
			if failure.Cause == "folder_path_invalid" {
				return &folderInspection{outcome: ToolsFolderPathInvalid}
			}
			if failure.Unsupported {
				return &folderInspection{outcome: ToolsFolderNotAllowed, reason: "unsupported"}
			}
		}
		return &folderInspection{outcome: ToolsFolderNotAllowed, reason: "protected"}
	}
	// Native identity encoding is durable's: 16 hex digits for the volume
	// serial, then the 16 file-ID bytes in native order (32 hex digits).
	return &folderInspection{folder: ledger.ToolRightsFolder{FolderID: uuid.NewV7(), Platform: "windows", Path: location.Path, Volume: location.Volume, File: location.File}}
}

func sameFolderPath(typed, recorded string) bool {
	if typed == "" || recorded == "" {
		return typed == recorded
	}
	return strings.EqualFold(strings.TrimSuffix(strings.ReplaceAll(typed, "/", `\`), `\`), recorded)
}

func sameToolRequest(prior, requested ledger.ToolRightsSubmission, path string) bool {
	// A lost reply must not make a retry depend on today's disk or grants.
	requested.Folder = prior.Folder
	return prior == requested && sameFolderPath(path, prior.Folder.Path)
}

func (s *Service) selectFolder(ctx context.Context, reads *historyReadSet, origin ledger.Origin, sub *ledger.ToolRightsSubmission, path string, inspected *folderInspection, result *ToolRightsResult) error {
	if sub.Action == "take" {
		if path == "" {
			return nil
		}
		// The selector is one recorded object. The effect selects by path,
		// including other identities that were given under the same name.
		_, bundle, _ := ledger.ToolRightsBundle(sub.Right)
		for _, grant := range s.p.grants {
			if grant.agentGrant == nil || grant.grantee().AgentID != sub.AgentID || grant.revoked {
				continue
			}
			folder := grant.agentGrant.Region.Folder
			if sameFolderPath(path, folder.Path) && slices.ContainsFunc(bundle, grant.rules().holds) {
				if sub.Folder.Path == "" || slices.Compare(folder.FolderID[:], sub.Folder.FolderID[:]) < 0 {
					sub.Folder = folder
				}
			}
		}
		if sub.Folder.Path == "" {
			result.Outcome = ToolsNotHeld
			return nil
		}
	} else {
		if inspected.outcome != "" {
			result.Outcome, result.FolderReason = inspected.outcome, inspected.reason
			return nil
		}
		candidate := inspected.folder
		// Reuse is a producer rule, not a replay constraint. Pick the
		// lowest ID if multiple recorded objects name this same identity.
		for _, f := range s.p.folders {
			if f.Path == candidate.Path && f.Volume == candidate.Volume && f.File == candidate.File &&
				(sub.Folder.Path == "" || slices.Compare(f.FolderID[:], sub.Folder.FolderID[:]) < 0) {
				sub.Folder = f
			}
		}
		if sub.Folder.Path == "" {
			registered, err := s.registeredResource(ctx, reads, toolWorkspace(origin, candidate.FolderID), s.p.through)
			if err != nil {
				return err
			}
			if registered || s.p.folders[candidate.FolderID].Path != "" {
				return ErrInvalid
			}
			sub.Folder = candidate
		}
	}
	result.Folder = sub.Folder
	result.FolderName = s.p.folderLabels(sub.AgentID)[sub.Folder.FolderID]
	return nil
}

// Recorded Windows paths must also display correctly on a non-Windows reader.
func folderBase(path string) string { return path[strings.LastIndexByte(path, '\\')+1:] }

func sortedFolderIDs(labels map[uuid.UUID]string) []uuid.UUID {
	return slices.SortedFunc(maps.Keys(labels), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
}

// Both rights share one label. Neither another agent's grants nor old,
// taken grants affect what this agent sees.
func (p *projection) folderLabels(agent uuid.UUID) map[uuid.UUID]string {
	labels := make(map[uuid.UUID]string)
	for _, grant := range p.grants {
		if g := grant.agentGrant; g != nil && !grant.revoked && g.Grantee.AgentID == agent && g.Region.Kind == "folder" {
			labels[g.Region.Folder.FolderID] = folderBase(g.Region.Folder.Path)
		}
	}
	counts := make(map[string]int)
	for _, id := range sortedFolderIDs(labels) {
		name := labels[id]
		counts[name]++
		if counts[name] > 1 {
			labels[id] = name + " (" + strconv.Itoa(counts[name]) + ")"
		}
	}
	return labels
}

type folderFailure struct {
	Cause string `json:"cause"`
	Path  string `json:"path,omitempty"`
}

func folderCorrection(err error, path string) *modelToolCorrection {
	var failure *durable.FolderError
	if !errors.As(err, &failure) {
		return nil
	}
	code := "unavailable"
	switch failure.Cause {
	case "folder_conflict":
		code = "conflict"
	case "folder_path_refused":
		code = "denied"
	case "folder_not_text":
		if failure.TooLarge {
			code = "too_large"
		}
	}
	return &modelToolCorrection{Code: code, Folder: &folderFailure{Cause: failure.Cause, Path: path}}
}

func (s *Service) openFolder(folder ledger.ToolRightsFolder) (*durable.Folder, error) {
	location := durable.FolderLocation{Path: folder.Path, Volume: folder.Volume, File: folder.File}
	return durable.OpenFolder(location, s.folderProtection())
}

type folderFileArgs struct {
	loopFileArgs
	NewPath string `json:"new_path"`
}

func (r *loopRuntime) changeFolder(t *loopTurn, inv *loopInvocation) (any, uint64, *modelToolCorrection, error) {
	s, start := r.service, inv.started.start
	release, err := s.acquireFolder(t.ctx)
	if err != nil {
		return nil, 0, nil, err
	}
	defer release()
	status, err := s.lookupFolder(t.ctx, start.EffectCommandID)
	if err != nil {
		return nil, 0, nil, err
	}
	sequence := inv.started.first + 1
	if g := status.intent; g != nil {
		if !g.matchesTool(loopToolState{origin: t.origin, start: *start, sequence: sequence}) ||
			g.intent().FolderID != inv.folder.FolderID || g.intent().GrantID != inv.grant {
			return nil, 0, nil, ErrCommandMismatch
		}
		if status.decision.Sequence == 0 {
			status, err = s.recoverFolderIntent(g)
			if err != nil {
				return nil, 0, nil, err
			}
		}
		return status.toolAnswer()
	}
	if err := r.recheckTool(t, inv); err != nil {
		return nil, 0, nil, err
	}
	var args folderFileArgs
	if decodeLoopJSON(inv.normalized.Arguments, &args) != nil || args.WorkspaceID != inv.folder.FolderID ||
		args.TaskContextID != (uuid.UUID{}) && args.TaskContextID != t.origin.ContextID {
		return nil, 0, nil, ErrInvalid
	}
	f, err := s.openFolder(inv.folder)
	if err != nil {
		return nil, 0, folderCorrection(err, args.Path), err
	}
	defer f.Close()
	m := folderMutation{op: start.Operation, path: args.Path, newPath: args.NewPath,
		expected: args.ExpectedSHA256, text: args.Text, oldText: args.OldText, newText: args.NewText}
	sub := ledger.FolderChangeSubmission{Schema: 17, Actor: "agent", Origin: t.origin,
		TurnID: t.id, Operation: start.Operation, Arguments: ledger.FolderIntentArguments{
			FolderID: args.WorkspaceID, GrantID: inv.grant, ToolID: start.ToolID,
			StartedSequence: int64(sequence), RequestSHA256: start.RequestSHA256}}
	status, err = s.applyFolder(t.ctx, f, m, start.EffectCommandID, sub, func() bool {
		return s.loopBoundary(t) == "" && r.toolResultAuthority(context.Background(), t, inv) == nil
	})
	if err != nil {
		return nil, 0, folderCorrection(err, args.Path), err
	}
	return status.toolAnswer()
}

// Reconstruct the same answer even after a lost acknowledgement. No file is
// opened and no earlier content is needed for a model result.
func (status folderStatus) toolAnswer() (any, uint64, *modelToolCorrection, error) {
	g, end := status.intent, status.decision
	path, newPath := folderPaths(g)
	switch end.Outcome {
	case "unknown":
		return nil, end.Sequence, nil, errLoopUnknownEffect
	case "not_applied":
		if end.Reason == "authority_lost" {
			return nil, end.Sequence, nil, ErrDenied
		}
		if !strings.HasPrefix(end.Reason, "folder_") {
			return nil, end.Sequence, nil, ErrUnavailable
		}
		err := &durable.FolderError{Cause: end.Reason}
		return nil, end.Sequence, folderCorrection(err, path), err
	case "applied":
	default:
		return nil, 0, nil, ErrRecoveryPending
	}
	entries := g.intent().Entries
	e := entries[0]
	if newPath != "" {
		if e.Before.State == "absent" {
			e = entries[1]
		}
		return struct {
			Path    string        `json:"path"`
			NewPath string        `json:"new_path"`
			SHA256  ledger.Digest `json:"sha256"`
			Bytes   int64         `json:"bytes"`
		}{path, newPath, e.Before.SHA256, e.Before.Bytes}, end.Sequence, nil, nil
	}
	if e.After.State == "absent" {
		return struct {
			Path           string        `json:"path"`
			PreviousSHA256 ledger.Digest `json:"previous_sha256"`
			Deleted        bool          `json:"deleted"`
		}{path, e.Before.SHA256, true}, end.Sequence, nil, nil
	}
	result := loopFileResult{Path: path, SHA256: e.After.SHA256, Bytes: e.After.Bytes}
	if e.Before.State == "file" {
		result.PreviousSHA256 = e.Before.SHA256
	}
	return result, end.Sequence, nil, nil
}

func (r *loopRuntime) readFolder(t *loopTurn, inv *loopInvocation) (any, *modelToolCorrection, error) {
	var args loopFileArgs
	if decodeLoopJSON(inv.normalized.Arguments, &args) != nil || args.WorkspaceID != inv.folder.FolderID || args.TaskContextID != t.origin.ContextID {
		return nil, nil, ErrInvalid
	}
	if err := r.toolResultAuthority(t.ctx, t, inv); err != nil {
		return nil, nil, err
	}
	f, err := r.service.openFolder(inv.folder)
	if err != nil {
		return nil, folderCorrection(err, ""), err
	}
	defer f.Close()
	if inv.normalized.Operation == "folder.search" {
		data, err := searchFolder(t.ctx, f, args, t.policy)
		return data, folderCorrection(err, args.Path), err
	}
	body, err := f.Read(args.Path, min(args.MaxBytes, t.policy.MaxResultBytes))
	if err != nil {
		return nil, folderCorrection(err, args.Path), err
	}
	text := string(body)
	return loopFileResult{Path: args.Path, SHA256: sha256.Sum256(body), Bytes: int64(len(body)), Text: &text}, nil, nil
}

func searchFolder(ctx context.Context, f *durable.Folder, args loopFileArgs, policy TurnPolicy) (loopSearchResult, error) {
	result := loopSearchResult{Matches: []loopSearchMatch{}}
	limit := min(args.MaxBytes, policy.MaxResultBytes)
	remaining := int64(durable.FolderSearchBytes)
	entries := min(policy.MaxSearchEntries, durable.FolderSearchEntries)
	stopped := false
	// Same JSON array and envelope allowance as project search. Count
	// only the new match, not the entire prefix on every addition.
	size := int64(2 + 256)
	add := func(match loopSearchMatch) {
		if len(result.Matches) != 0 {
			size++
		}
		size += int64(len(modelJSON(match)))
		if int64(len(result.Matches)) >= policy.MaxSearchMatches || size > limit {
			result.Incomplete, stopped = true, true
			return
		}
		result.Matches = append(result.Matches, match)
	}
	var walk func(string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.Examined >= entries {
			result.Incomplete = true
			return nil
		}
		list, err := f.List(dir, entries-result.Examined)
		if err != nil {
			return err
		}
		// The native listing has already examined the whole window. Charge
		// it before descending, including every name withheld by durable.
		result.Examined += list.Skipped + int64(len(list.Entries))
		result.Skipped += list.Skipped
		result.Incomplete = result.Incomplete || list.Incomplete
		slices.SortFunc(list.Entries, func(a, b durable.FolderEntry) int { return strings.Compare(a.Name, b.Name) })
		for _, entry := range list.Entries {
			if stopped {
				break
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			path := entry.Name
			if dir != "" {
				path = dir + "/" + path
			}
			if !ledger.ValidResourcePath(path) {
				result.Skipped++
				continue
			}
			if args.Mode == "path" && strings.Contains(path, args.Query) {
				add(loopSearchMatch{Path: path})
			}
			if entry.IsDir {
				if !stopped {
					if err := walk(path); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						result.Skipped++
					}
				}
				continue
			}
			if args.Mode != "text" {
				continue
			}
			// Charge even a failed text read. A growing file cannot borrow
			// bytes from a later entry: the fresh handle enforces this cap.
			if entry.Bytes < 0 || entry.Bytes > min(limit, remaining) {
				result.Incomplete = true
				continue
			}
			remaining -= entry.Bytes
			body, err := f.Read(path, entry.Bytes)
			if err != nil {
				var failure *durable.FolderError
				if errors.As(err, &failure) && failure.TooLarge {
					result.Incomplete = true
				} else {
					result.Skipped++
				}
				continue
			}
			line := 0
			for text := range strings.SplitSeq(string(body), "\n") {
				line++
				if strings.Contains(text, args.Query) {
					add(loopSearchMatch{Path: path, Line: line, Text: &text})
					if stopped {
						break
					}
				}
			}
		}
		return nil
	}
	err := walk(args.Path)
	slices.SortStableFunc(result.Matches, func(a, b loopSearchMatch) int { return strings.Compare(a.Path, b.Path) })
	return result, err
}

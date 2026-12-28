package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
)

type commandArgs struct {
	Schema      int       `json:"schema"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Path        string    `json:"path"`
	Program     string    `json:"program"`
	Args        []string  `json:"args"`
	Command     string    `json:"command"`
	TimeoutMS   int64     `json:"timeout_ms"`
}

func commandLine(text string) string { return `cmd.exe /d /s /c "` + text + `"` }

type commandFailure struct {
	Cause string `json:"cause"`
}

func commandRefusal(cause string) *modelToolCorrection {
	code := "unavailable"
	switch cause {
	case "command_busy":
		code = "busy"
	case "command_input_bound":
		code = "too_large"
	case "command_program":
		code = "invalid_argument"
	}
	return &modelToolCorrection{Code: code, Command: &commandFailure{cause}}
}

func commandTarget(origin ledger.Origin, workspace uuid.UUID, path string) ledger.Resource {
	target := toolWorkspace(origin, workspace)
	target.PathPrefix = path
	return target
}

func (s *Service) commandGrant(ctx context.Context, reads *historyReadSet, origin ledger.Origin, id uuid.UUID, through uint64) error {
	chain, err := s.currentChain(ctx, reads, origin, id, through)
	if err != nil {
		return err
	}
	if chain[0].region.Kind != "command" || !chainHolds(chain, "command.run") {
		return ErrDenied
	}
	return s.checkBoundTask(ctx, reads, origin, through)
}

func (s *Service) authorizeCommand(ctx context.Context, reads *historyReadSet, origin ledger.Origin, a ledger.CommandRunArguments, through uint64) error {
	if a.Containment != "appcontainer" || a.NetworkGrantID != (uuid.UUID{}) || a.WebGrantID != (uuid.UUID{}) {
		return ErrDenied
	}
	if err := s.commandGrant(ctx, reads, origin, a.CommandGrantID, through); err != nil {
		return err
	}
	if a.Kind == "folder" {
		return s.authorizeFolder(ctx, reads, origin, a.ReadGrantID, "folder.read", a.WorkspaceID, through)
	}
	target := commandTarget(origin, a.WorkspaceID, a.Path)
	_, err := s.authorize(ctx, reads, origin, a.ReadGrantID, "file.read", []ledger.Resource{target}, nil, 0, through)
	return err
}

func (s *Service) folderGrantLocked(ctx context.Context, reads *historyReadSet, origin ledger.Origin, id uuid.UUID, op string) (uuid.UUID, error) {
	for _, grant := range s.ownGrantIDs(origin) {
		err := s.authorizeFolder(ctx, reads, origin, grant, op, id, s.p.through)
		if err == nil {
			return grant, nil
		}
		if !errors.Is(err, ErrDenied) {
			return uuid.UUID{}, err
		}
	}
	return uuid.UUID{}, ErrDenied
}

// Neither the command permission nor a registration implies file access.
// Select both grants in the same snapshot and pin them for the entire call.
func (s *Service) selectCommand(t *loopTurn, inv *loopInvocation) error {
	var args commandArgs
	if decodeLoopJSON(inv.normalized.Arguments, &args) != nil {
		return ErrInvalid
	}
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	a, err := queryHistory(t.ctx, s, &ids, func(reads *historyReadSet) (ledger.CommandRunArguments, error) {
		a := ledger.CommandRunArguments{WorkspaceID: args.WorkspaceID, Path: args.Path, Kind: "workspace", Containment: "appcontainer"}
		for _, id := range s.ownGrantIDs(t.origin) {
			err := s.commandGrant(t.ctx, reads, t.origin, id, s.p.through)
			if err == nil {
				a.CommandGrantID = id
				break
			}
			if !errors.Is(err, ErrDenied) {
				return a, err
			}
		}
		if a.CommandGrantID == (uuid.UUID{}) {
			return a, ErrDenied
		}
		var err error
		if folder, known := s.p.folders[a.WorkspaceID]; known {
			inv.folder, a.Kind = folder, "folder"
			a.ReadGrantID, err = s.folderGrantLocked(t.ctx, reads, t.origin, a.WorkspaceID, "folder.read")
		} else {
			target := commandTarget(t.origin, a.WorkspaceID, a.Path)
			a.ReadGrantID, err = s.loopGrantLocked(t.ctx, reads, t.origin, "file.read", []ledger.Resource{target}, 0)
			if err == nil {
				ok, e := s.registeredResource(t.ctx, reads, target, s.p.through)
				if e != nil {
					return a, e
				}
				if !ok {
					return a, ErrDenied
				}
			}
		}
		return a, err
	})
	if err == nil {
		inv.command = a
	}
	return err
}

func (s *Service) commandBoundary(ctx context.Context, t *loopTurn, inv *loopInvocation) error {
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	_, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (struct{}, error) {
		if _, err := s.continuationCallback(ctx, reads, inv.token); err != nil {
			return struct{}{}, err
		}
		if err := s.guardedContinuation(ctx, reads, t.origin, t.id, "tool", inv.id, inv.effectID, s.p.through); err != nil {
			return struct{}{}, err
		}
		if err := s.guardEligibility(t.origin, eligibilityWork{turn: t.id}, s.p.through); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, s.authorizeCommand(ctx, reads, t.origin, inv.command, s.p.through)
	})
	return err
}

type commandFile struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	State  string `json:"state"`
	Cause  string `json:"cause,omitempty"`
}

type commandResult struct {
	Trust           string        `json:"trust"`
	Containment     string        `json:"containment"`
	Outcome         string        `json:"outcome"`
	Reason          string        `json:"reason,omitempty"`
	ExitCode        *int64        `json:"exit_code,omitempty"`
	InputSkipped    int64         `json:"input_skipped"`
	Files           []commandFile `json:"files"`
	FilesTotal      int           `json:"files_total"`
	FilesTruncated  bool          `json:"files_truncated"`
	OutputTruncated bool          `json:"output_truncated"`
	Stdout          string        `json:"stdout"`
	Stderr          string        `json:"stderr"`
}

// Budget the actual escaped JSON, not the size of an untrusted stream.
// Both cuts are on rune boundaries and the marker counts omitted bytes.
func commandStream(raw []byte, budget int) (string, bool) {
	text := strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, string(raw))
	if len(modelJSON(text))-2 <= budget {
		return text, false
	}
	lo, hi, best := 0, min(len(text)-1, budget), ""
	for lo <= hi {
		n := (lo + hi) / 2
		i, j := (n+1)/2, len(text)-n/2
		for i > 0 && !utf8.RuneStart(text[i]) {
			i--
		}
		for j < len(text) && !utf8.RuneStart(text[j]) {
			j++
		}
		part := text[:i] + fmt.Sprintf("…[%d bytes omitted]…", j-i) + text[j:]
		if len(modelJSON(part))-2 <= budget {
			best, lo = part, n+1
		} else {
			hi = n - 1
		}
	}
	return best, true
}

func commandAnswer(id uuid.UUID, limit int, end ledger.CommandEndArguments, skipped int64, files []commandFile, r winexec.Receipt) commandResult {
	result := commandResult{Trust: "untrusted_command", Containment: "offline", Outcome: end.Outcome, Reason: end.Reason, ExitCode: end.ExitCode, InputSkipped: skipped, Files: []commandFile{}, FilesTotal: len(files)}
	remaining := limit - len(modelJSON(loopToolEnvelope{Schema: 1, ToolID: id, Status: "ok", Data: result}))
	streams := 0
	if len(r.Stdout) > 0 {
		streams++
	}
	if len(r.Stderr) > 0 {
		streams++
	}
	fileBudget := min(limit/2-2, remaining-streams*40)
	slices.SortStableFunc(files, func(a, b commandFile) int { return strings.Compare(a.Path, b.Path) })
	for i, file := range files {
		n := len(modelJSON(file))
		if i != 0 {
			n++
		}
		if n > fileBudget {
			result.FilesTruncated = true
			break
		}
		fileBudget -= n
		remaining -= n
		result.Files = append(result.Files, file)
	}
	out, cut := commandStream(r.Stdout, remaining/max(1, streams))
	errout, cutErr := commandStream(r.Stderr, remaining-(len(modelJSON(out))-2))
	if cut && !cutErr {
		out, cut = commandStream(r.Stdout, remaining-(len(modelJSON(errout))-2))
	}
	result.Stdout, result.Stderr = out, errout
	result.OutputTruncated = cut || cutErr || r.Outcome == winexec.OutputExceeded
	return result
}

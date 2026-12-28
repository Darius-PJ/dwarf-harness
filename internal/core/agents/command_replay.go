package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// UnsupportedCommandError identifies the record (or object reference) that
// first requires a newer reader.
type UnsupportedCommandError struct{ Sequence uint64 }

func (e *UnsupportedCommandError) Error() string {
	return fmt.Sprintf("agents: unsupported sandbox command at sequence %d", e.Sequence)
}
func (e *UnsupportedCommandError) Unwrap() error { return ledger.ErrUnsupportedCommand }

func commandDecodeError(err error, sequence uint64) error {
	if errors.Is(err, ledger.ErrUnsupportedCommand) {
		return &UnsupportedCommandError{Sequence: sequence}
	}
	return err
}

type commandGroup struct {
	sequence uint64
	typ      string
	command  ledger.Command
	sub      ledger.CommandSubmission
}

func (g *commandGroup) request() ledger.CommandRunArguments {
	return g.sub.Arguments.(ledger.CommandRunArguments)
}

func decodeCommandFamily(d []ledger.Draft, first uint64) (*commandGroup, error) {
	if !slices.ContainsFunc(d, func(r ledger.Draft) bool {
		return r.Type == ledger.TypeRuntimeCommandRequested || r.Type == ledger.TypeRuntimeCommandReturning || r.Type == ledger.TypeRuntimeCommandEnded
	}) {
		return nil, nil
	}
	if len(d) != 2 || d[0].Type != ledger.TypeCommand {
		return nil, inconsistent(first, "sandbox command group")
	}
	var effect ledger.RuntimeCommandRequested
	var err error
	switch d[1].Type {
	case ledger.TypeRuntimeCommandReturning:
		v, e := ledger.DecodeRuntimeCommandReturning(d[1].Payload)
		effect, err = ledger.RuntimeCommandRequested(v), e
	case ledger.TypeRuntimeCommandEnded:
		v, e := ledger.DecodeRuntimeCommandEnded(d[1].Payload)
		effect, err = ledger.RuntimeCommandRequested(v), e
	default:
		effect, err = ledger.DecodeRuntimeCommandRequested(d[1].Payload)
	}
	if errors.Is(err, ledger.ErrUnsupportedCommand) {
		return nil, commandDecodeError(err, first+1)
	}
	cmd, cmdErr := ledger.DecodeCommand(d[0].Payload)
	if err != nil || cmdErr != nil || cmd.CommandID != effect.CommandID || cmd.SubmissionSHA256 != effect.SubmissionSHA256 {
		return nil, inconsistent(first, "sandbox receipt binding")
	}
	sub := effect.Submission
	for _, r := range d {
		if r.TypeVersion != 1 || r.Actor != ledger.Actor(sub.Actor) || r.OperationID != cmd.CommandID || r.AgentID != sub.Origin.AgentID || r.ExecutionSessionID != sub.Origin.SessionID || r.ContextID != sub.Origin.ContextID || r.TurnID != sub.TurnID || r.MeasurementPath != "" || len(r.BodyRefs) != 0 {
			return nil, inconsistent(first, "sandbox command envelope")
		}
	}
	return &commandGroup{first + 1, d[1].Type, cmd, sub}, nil
}

func matchesCommandTool(tool loopToolState, origin ledger.Origin, turn, id uuid.UUID, seq int64, digest ledger.Digest) bool {
	return tool.start.Operation == "command.run" && tool.origin == origin && tool.start.ParentTurnID == turn && tool.start.ToolID == id && int64(tool.sequence) == seq && tool.start.RequestSHA256 == digest
}

func (s *Service) planCommand(ctx context.Context, reads *historyReadSet, g *commandGroup) error {
	sub, through := g.sub, g.sequence-2
	var seq int64
	switch a := sub.Arguments.(type) {
	case ledger.CommandRunArguments:
		tool, ok := s.p.loopTools[a.ToolID]
		if !ok || tool.start.EffectCommandID != g.command.CommandID || !matchesCommandTool(tool, sub.Origin, sub.TurnID, a.ToolID, a.StartedSequence, a.RequestSHA256) {
			return ErrInvalid
		}
		if err := s.guardedContinuation(ctx, reads, sub.Origin, sub.TurnID, "tool", a.ToolID, g.command.CommandID, through); err != nil {
			return err
		}
		if err := s.guardPromisedCommand(ctx, reads, sub.Origin, g.command.CommandID, through); err != nil {
			return err
		}
		if err := s.guardEligibility(sub.Origin, eligibilityWork{turn: sub.TurnID}, through); err != nil {
			return err
		}
		return s.authorizeCommand(ctx, reads, sub.Origin, a, through)
	case ledger.CommandReturnArguments:
		seq = a.RequestSequence
	case ledger.CommandEndArguments:
		seq = a.RequestSequence
	default:
		return ErrInvalid
	}
	if turn, err := s.promisedContinuation(ctx, reads, g.command.CommandID, through); err != nil {
		return err
	} else if turn != (uuid.UUID{}) {
		return ErrCommandMismatch
	}
	request, err := s.commandAt(ctx, reads, seq, through)
	if err != nil {
		return err
	}
	if request == nil || request.sub.Origin != sub.Origin || request.sub.TurnID != sub.TurnID {
		return ErrInvalid
	}
	p, err := s.commandProgress(ctx, reads, request.sequence, through)
	if err != nil {
		return err
	}
	if p.End != nil || p.Return != nil && sub.Operation == "command.return" {
		return ErrInvalid
	}
	return nil
}

func (s *Service) commandAt(ctx context.Context, reads *historyReadSet, seq int64, through uint64) (*commandGroup, error) {
	if m, hit := s.history.fileCommand(uint64(seq), through); hit && ctx.Err() == nil {
		if m.sandbox != nil && m.sandbox.typ == ledger.TypeRuntimeCommandRequested {
			return m.sandbox, nil
		}
		return nil, nil
	}
	r, ok, err := s.sourceRecord(ctx, reads, seq, through)
	if err != nil || !ok || r.Type != ledger.TypeRuntimeCommandRequested {
		return nil, err
	}
	v, err := ledger.DecodeRuntimeCommandRequested(r.Payload)
	if err != nil {
		return nil, commandDecodeError(err, r.Seq)
	}
	return &commandGroup{r.Seq, r.Type, ledger.Command{CommandID: v.CommandID, SubmissionSHA256: v.SubmissionSHA256}, v.Submission}, nil
}

// Keep a suspended directory read bounded to two receipts, not all commands.
type commandProgress struct {
	ReturnSequence, EndSequence uint64
	Return                      *ledger.CommandReturnArguments
	End                         *ledger.CommandEndArguments
}

func (s *Service) commandProgress(ctx context.Context, reads *historyReadSet, seq, through uint64) (commandProgress, error) {
	k := directoryKey{kind: directoryCommandProgress, version: int64(seq)}
	apply := func(out *commandProgress, g *commandGroup) {
		switch a := g.sub.Arguments.(type) {
		case ledger.CommandReturnArguments:
			if a.RequestSequence == int64(seq) {
				out.Return, out.ReturnSequence = &a, g.sequence
			}
		case ledger.CommandEndArguments:
			if a.RequestSequence == int64(seq) {
				out.End, out.EndSequence = &a, g.sequence
			}
		}
	}
	if matches, ok := s.history.fileProgress(ctx, k, seq, through); ok {
		var out commandProgress
		for _, m := range matches {
			apply(&out, m.sandbox)
		}
		return out, nil
	}
	return foldDirectory(ctx, s, reads, k, seq, through, directoryReadSelection{Purpose: "command_progress"}, func(out *commandProgress, c ledger.Commit) error {
		g, err := decodeCommandFamily(draftsOf(c), c.First)
		if err != nil || g == nil {
			return err
		}
		apply(out, g)
		return nil
	})
}

func (s *Service) commitCommand(ctx context.Context, id uuid.UUID, sub ledger.CommandSubmission) (*commandGroup, bool, error) {
	digest, err := sub.Digest()
	if err != nil {
		return nil, false, err
	}
	v := ledger.RuntimeCommandRequested{CommandID: id, SubmissionSHA256: digest, Submission: sub}
	var effect paidEncoding = v
	typ := ledger.TypeRuntimeCommandRequested
	switch sub.Operation {
	case "command.return":
		typ, effect = ledger.TypeRuntimeCommandReturning, ledger.RuntimeCommandReturning(v)
	case "command.end":
		typ, effect = ledger.TypeRuntimeCommandEnded, ledger.RuntimeCommandEnded(v)
	}
	var drafts []ledger.Draft
	for i, p := range []paidEncoding{ledger.Command{CommandID: id, SubmissionSHA256: digest}, effect} {
		raw, err := p.Encode()
		if err != nil {
			return nil, false, err
		}
		drafts = append(drafts, ledger.Draft{Type: []string{ledger.TypeCommand, typ}[i], TypeVersion: 1, Actor: ledger.Actor(sub.Actor), AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID, ContextID: sub.Origin.ContextID, TurnID: sub.TurnID, OperationID: id, Payload: raw})
	}
	m, prior, err := s.commitFileEffect(ctx, drafts, sub.Operation != "command.run")
	return m.sandbox, prior, err
}

func (s *Service) recordCommandStep(request *commandGroup, operation string, args any) (uint64, error) {
	sub := request.sub
	sub.Actor, sub.Operation, sub.Arguments = "core", operation, args
	g, _, err := s.commitCommand(context.Background(), uuid.NewV7(), sub)
	if err != nil {
		return 0, err
	}
	return g.sequence, nil
}

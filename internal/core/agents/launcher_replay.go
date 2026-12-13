package agents

import (
	"context"
	"crypto/sha256"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type launcherGroup struct {
	first   uint64
	command ledger.Command
	bound   ledger.LauncherCommandBound
	receipt ledger.LauncherCommandReceipt
}

func isLauncherType(typ string) bool {
	return typ == ledger.TypeLauncherCommandBound || typ == ledger.TypeLauncherCommandReceipt
}

func decodeLauncherFamily(d []ledger.Draft, first uint64) (*launcherGroup, error) {
	present := false
	for _, r := range d {
		present = present || isLauncherType(r.Type)
	}
	if !present {
		return nil, nil
	}
	bad := func() (*launcherGroup, error) { return nil, inconsistent(first, "launcher binding group") }
	if len(d) != 3 || d[0].Type != ledger.TypeCommand || d[1].Type != ledger.TypeLauncherCommandBound || d[2].Type != ledger.TypeLauncherCommandReceipt {
		return bad()
	}
	command, err := ledger.DecodeCommand(d[0].Payload)
	if err != nil {
		return bad()
	}
	bound, err := ledger.DecodeLauncherCommandBound(d[1].Payload)
	if err != nil {
		return bad()
	}
	receipt, err := ledger.DecodeLauncherCommandReceipt(d[2].Payload)
	if err != nil || receipt.CommandID != command.CommandID || receipt.SubmissionSHA256 != command.SubmissionSHA256 || receipt.EffectSequence != int64(first+1) || receipt.Outcome != "recorded" {
		return bad()
	}
	sub := launcherSubmission(bound)
	raw, err := sub.Encode()
	if err != nil || ledger.Digest(sha256.Sum256(raw)) != command.SubmissionSHA256 || !sameScopedValue(sub, receipt.Submission) || command.CommandID == bound.RequestID || command.CommandID == bound.NativeAdmissionID {
		return bad()
	}
	for _, r := range d {
		if r.TypeVersion != 1 || r.Actor != ledger.ActorOwner || r.AgentID != bound.Origin.AgentID || r.ExecutionSessionID != bound.Origin.SessionID || r.ContextID != bound.Origin.ContextID || r.TurnID != (uuid.UUID{}) || r.OperationID != command.CommandID || r.MeasurementPath != "" || len(r.BodyRefs) != 0 {
			return bad()
		}
	}
	return &launcherGroup{first, command, bound, receipt}, nil
}

func launcherSubmission(b ledger.LauncherCommandBound) ledger.LauncherSubmission {
	return ledger.LauncherSubmission{Schema: ledger.LauncherSubmissionSchema, Actor: "owner", Origin: b.Origin, Operation: "launcher.bind", RequestID: b.RequestID, RequestSHA256: b.RequestSHA256, Arguments: ledger.LauncherBindArguments{Principal: b.Principal, Origin: b.Origin, Operation: b.Operation, TurnID: b.TurnID, TaskBinding: b.TaskBinding, Target: b.Target, RequestSHA256: b.RequestSHA256, NativeAdmissionID: b.NativeAdmissionID}}
}

func (s *Service) launcherBinding(ctx context.Context, reads *historyReadSet, id uuid.UUID, through uint64) (*launcherGroup, error) {
	if !s.p.launcherSeen {
		return nil, nil
	}
	value, err := foldDirectory(ctx, s, reads, directoryKey{kind: directoryPromisedCommand, id: id}, 0, through, directoryReadSelection{Purpose: "launcher_binding"}, func(found *historyCommitValue, c ledger.Commit) error {
		for _, r := range c.Records {
			if r.Type != ledger.TypeLauncherCommandBound {
				continue
			}
			b, err := ledger.DecodeLauncherCommandBound(r.Payload)
			if err != nil {
				return err
			}
			if b.RequestID != id && b.NativeAdmissionID != id {
				continue
			}
			if found.First != 0 {
				return ErrIntegrity
			}
			if _, err := decodeLauncherFamily(draftsOf(c), c.First); err != nil {
				return err
			}
			*found = encodeHistoryCommit(c)
		}
		return nil
	})
	if err != nil || value.First == 0 {
		return nil, err
	}
	c, err := decodeHistoryCommit(value)
	if err != nil {
		return nil, err
	}
	return decodeLauncherFamily(draftsOf(c), c.First)
}

func (s *Service) planLauncher(ctx context.Context, reads *historyReadSet, g *launcherGroup, through uint64) error {
	b := g.bound
	if !s.p.registeredOrigin(b.Origin) {
		return ErrNotBound
	}
	for _, id := range []uuid.UUID{g.command.CommandID, b.RequestID, b.NativeAdmissionID} {
		if id == (uuid.UUID{}) {
			continue
		}
		used, err := s.commandUsed(ctx, reads, id, through)
		if err != nil {
			return err
		}
		if used {
			return ErrCommandMismatch
		}
		prior, err := s.launcherBinding(ctx, reads, id, through)
		if err != nil {
			return err
		}
		if prior != nil {
			return ErrCommandMismatch
		}
		turn, err := s.promisedContinuation(ctx, reads, id, through)
		if err != nil {
			return err
		}
		if turn != (uuid.UUID{}) {
			return ErrCommandMismatch
		}
	}
	if b.Operation == "message.send" {
		_, err := s.activeWorkTask(ctx, reads, b.Origin, b.TaskBinding, through)
		return err
	}
	return nil
}

// A reservation is not a native receipt. Every producer checks its actual
// operation, and replay repeats that check before installing any effect.
func (s *Service) guardLauncherMatch(ctx context.Context, reads *historyReadSet, m commandMatch, through uint64) error {
	if !s.p.launcherSeen {
		return nil
	}
	binding, err := s.launcherBinding(ctx, reads, m.command.CommandID, through)
	if err != nil || binding == nil {
		return err
	}
	if m.promotion != nil {
		sub, b := m.promotion.receipt.Submission, binding.bound
		if b.Operation != "promotion.request" || b.RequestID != m.command.CommandID || sub.Origin != b.Origin || sub.Expected == nil || *sub.Expected != b.Target {
			return ErrCommandMismatch
		}
		meaning := ledger.LauncherMeaning{Version: ledger.LauncherMeaningVersion, Origin: sub.Origin, CommandID: m.command.CommandID, Operation: sub.Operation, Expected: b.Target, Arguments: sub.Arguments}
		digest, err := meaning.Digest()
		if err != nil || digest != b.RequestSHA256 {
			return ErrCommandMismatch
		}
		return nil
	}
	var origin ledger.Origin
	var operation string
	var turn, admission uuid.UUID
	switch {
	case m.scoped != nil:
		if m.scoped.admission == nil || !sameScopedValue(m.scoped.admission.TaskBinding, binding.bound.TaskBinding) {
			return ErrCommandMismatch
		}
		origin, operation, turn = m.scoped.receipt.Submission.Origin, m.scoped.receipt.Submission.Operation, m.scoped.turn
	case m.loop != nil:
		sub := m.loop.receipt.Submission
		origin, operation, turn = sub.Origin, sub.Operation, sub.TurnID
		if a, ok := sub.Arguments.(ledger.LoopBindArguments); ok {
			admission = a.AdmissionCommandID
		}
	case m.continuation != nil:
		sub := m.continuation.receipt.Submission
		if sub.Actor != "owner" || sub.ExpectedVersion != binding.bound.Target.Revision || m.continuation.change.StopReason != "cancelled" {
			return ErrCommandMismatch
		}
		origin, operation, turn = sub.Origin, sub.Operation, sub.TurnID
	}
	id, b := m.command.CommandID, binding.bound
	if origin != b.Origin || turn != b.TurnID {
		return ErrCommandMismatch
	}
	switch {
	case id == b.NativeAdmissionID && b.Operation == "message.send" && operation == "turn.start":
		return s.checkLauncherContext(b.Origin, b.Target)
	case id == b.RequestID && b.Operation == "message.send" && operation == "loop.bind" && admission == b.NativeAdmissionID:
		return nil
	case id == b.RequestID && b.Operation == "turn.cancel" && operation == "owner.stop":
		return nil
	default:
		return ErrCommandMismatch
	}
}

func (s *Service) checkLauncherContext(origin ledger.Origin, expected ledger.LauncherTarget) error {
	state := s.p.scopes[scopeKey{origin.AgentID, origin.ContextID}]
	if state == nil {
		return ErrNotBound
	}
	if expected.Kind != "context" || expected.ID != origin.ContextID || expected.Revision < 0 {
		return ErrInvalid
	}
	if uint64(expected.Revision) != state.revision {
		return &RevisionError{Expected: uint64(expected.Revision), Current: state.revision}
	}
	return nil
}

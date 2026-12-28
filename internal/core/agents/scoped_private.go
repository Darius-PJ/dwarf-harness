package agents

import (
	"context"
	"math"
	"slices"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func (s *Service) planScopedPrivate(ctx context.Context, reads *historyReadSet, g *scopedGroup, first uint64) (scopedPlan, []grantRules, int64, error) {
	plan := scopedPlan{authority: s.p.authority}
	sub, through := g.receipt.Submission, first-1
	var size int64
	var chain []grantRules
	var err error
	switch args := sub.Arguments.(type) {
	case ledger.PrivateWriteArguments:
		p := *g.revision
		if p.Scope != sub.Target.Scope || p.ExpectedVersion != sub.Expected.Version || g.receipt.Version != p.Revision {
			return plan, nil, 0, ErrInvalid
		}
		changes := slices.Clone(p.Changes)
		slots := make([]string, len(changes))
		for i := range changes {
			if changes[i].Bytes > math.MaxInt64-size {
				return plan, nil, 0, ErrInvalid
			}
			size += changes[i].Bytes
			changes[i].PreviousSHA256 = ledger.Digest{}
			slots[i] = changes[i].Slot
		}
		if !sameScopedValue(changes, args.Changes) || !slices.Equal(slots, sub.Target.Slots) {
			return plan, nil, 0, ErrInvalid
		}
		chain, err = s.authorize(ctx, reads, sub.Origin, sub.GrantID, "private.write", []ledger.Resource{sub.Target}, nil, size, through)
		if err != nil {
			return plan, nil, 0, err
		}
		plan.private, err = s.p.planPrivateRevisions(g.ids, []ledger.PrivateRevision{{Scope: p.Scope, ExpectedVersion: p.ExpectedVersion, Revision: p.Revision, Changes: p.Changes}}, []int{g.effectIndex}, first)
		if err != nil {
			return plan, nil, 0, err
		}
	case ledger.PrivateReadArguments:
		if g.usage.Read == nil || *g.usage.Read != args.Read || sub.Target.Scope != args.Read.Scope || !slices.Equal(sub.Target.Slots, []string{args.Read.Slot}) || g.receipt.Version != 0 {
			return plan, nil, 0, ErrInvalid
		}
		size = g.usage.Bytes
		chain, err = s.authorize(ctx, reads, sub.Origin, sub.GrantID, "private.read", []ledger.Resource{sub.Target}, nil, size, through)
		if err != nil {
			return plan, nil, 0, err
		}
		if err := s.validatePrivateSelection(ctx, reads, g.ids, *g.usage, through); err != nil {
			return plan, nil, 0, err
		}
	case ledger.ArtifactReadArguments:
		if g.usage.Artifact == nil || *g.usage.Artifact != args.Artifact || sub.Target.Artifact != args.Artifact || g.receipt.Version != 0 {
			return plan, nil, 0, ErrInvalid
		}
		size = args.Artifact.Bytes
		chain, err = s.artifactAuthority(ctx, reads, sub.Origin, args.Artifact, sub.GrantID, through, nil)
		if err != nil {
			return plan, nil, 0, err
		}
		if err := s.verifyArtifactSource(ctx, reads, args.Artifact, through); err != nil {
			return plan, nil, 0, err
		}
	default:
		return plan, nil, 0, ErrInvalid
	}
	return plan, chain, size, nil
}

// Under Service.mu (or exclusive Open), the projection proves every revision
// from one through its head exists, including ones that left this slot alone.
// The directory supplies only that slot's changes, not the existence proof.
func (s *Service) privateChanges(ids submissionIDs, read ledger.PrivateReadRef, through uint64) ([]directoryRow, bool) {
	st := s.p.scopes[keyFor(ids, read.Scope)]
	if through != s.p.through || st == nil || read.Revision < 1 || uint64(read.Revision) > st.revision ||
		st.ids.agent != ids.agent || st.ids.session != ids.session || read.Scope == "context" && st.ids.context != ids.context {
		return nil, false
	}
	key := privateChangeKey(ids.agent, ids.context, read.Scope, read.Slot)
	if key.kind == 0 {
		return nil, false
	}
	rows, hit, err := s.history.occurrences(key, 0, through)
	if !hit || err != nil {
		return nil, false
	}
	var previous uint64
	n := 0
	for _, row := range rows {
		if row.link != ids.session || row.linkSequence <= previous || row.linkSequence > st.revision {
			return nil, false
		}
		previous = row.linkSequence
		if row.linkSequence <= uint64(read.Revision) {
			n++
		}
	}
	return rows[:n], true
}

// Selection is historical metadata, not a body read. A transcript result is an
// exact prefix after a real cursor. Its historical producer's chunk ceiling is
// not replaced by today's Limits, so a bounded early stop is proved by cursor.
func (s *Service) validatePrivateSelection(ctx context.Context, reads *historyReadSet, ids submissionIDs, usage ledger.RuntimeLocalUsed, through uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	read := *usage.Read
	if head, exact := s.p.currentPrivateHead(ids, read.Scope, read.Slot, through, uint64(read.Revision)); exact {
		if usage.NextCursor != nil {
			return ErrInvalid
		}
		if head.SHA256 == (ledger.Digest{}) {
			if len(usage.Selected) != 0 || usage.Bytes != 0 {
				return ErrInvalid
			}
			return nil
		}
		want := ledger.SelectedObject{SHA256: head.SHA256, Bytes: head.Bytes, Revision: int64(head.Revision), Sequence: int64(head.Sequence)}
		if len(usage.Selected) != 1 || usage.Selected[0] != want || usage.Bytes != head.Bytes || head.Bytes > read.MaxBytes {
			return ErrInvalid
		}
		return nil
	}
	changes, hit := s.privateChanges(ids, read, through)
	validate := func(ctx context.Context) (bool, error) {
		var head Head
		index, used := 0, int64(0)
		cursorFound, more := read.Cursor == 0, false
		visit := func(next Head) error {
			if read.Slot != "transcript" {
				head = next
				return nil
			}
			if !cursorFound {
				if next.Sequence == uint64(read.Cursor) {
					cursorFound = true
				}
				return nil
			}
			if index == len(usage.Selected) {
				more = true
				return nil
			}
			want := ledger.SelectedObject{SHA256: next.SHA256, Bytes: next.Bytes, Revision: int64(next.Revision), Sequence: int64(next.Sequence)}
			if usage.Selected[index] != want || next.Bytes > read.MaxBytes-used {
				return ErrInvalid
			}
			used += next.Bytes
			index++
			return nil
		}
		if hit {
			for _, row := range changes {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				// Only clear has a zero digest, the absent-head sentinel.
				if err := visit(Head{row.digest, int64(row.size), row.linkSequence, row.sequence}); err != nil {
					return false, err
				}
			}
		} else {
			revision, err := s.scopeHistory(ctx, ids, read.Scope, through, uint64(read.Revision), func(slot string, next Head, mode string) error {
				if slot != read.Slot {
					return nil
				}
				if mode == "clear" {
					next = Head{}
				}
				return visit(next)
			})
			if err != nil {
				return false, err
			}
			if revision != uint64(read.Revision) {
				return false, ErrInvalid
			}
		}
		if !cursorFound {
			return false, ErrInvalid
		}
		if read.Slot != "transcript" {
			if head.SHA256 != (ledger.Digest{}) {
				want := ledger.SelectedObject{SHA256: head.SHA256, Bytes: head.Bytes, Revision: int64(head.Revision), Sequence: int64(head.Sequence)}
				if len(usage.Selected) != 1 || usage.Selected[0] != want || head.Bytes > read.MaxBytes {
					return false, ErrInvalid
				}
				used, index = head.Bytes, 1
			}
		}
		if index != len(usage.Selected) || used != usage.Bytes {
			return false, ErrInvalid
		}
		if more {
			if index == 0 || usage.NextCursor == nil || *usage.NextCursor != usage.Selected[index-1].Sequence {
				return false, ErrInvalid
			}
		} else if usage.NextCursor != nil {
			return false, ErrInvalid
		}
		return true, nil
	}
	if hit {
		_, err := validate(ctx)
		return err
	}
	usage = ledger.RuntimeLocalUsed{Read: &read, Selected: slices.Clone(usage.Selected), Bytes: usage.Bytes, NextCursor: usage.NextCursor}
	if usage.NextCursor != nil {
		usage.NextCursor = new(*usage.NextCursor)
	}
	key := scopeHistoryKey{ids.agent.String(), ids.session.String(), ids.context.String(), usage}
	_, err := readHistory(ctx, reads, 0, through, key, validate)
	return err
}

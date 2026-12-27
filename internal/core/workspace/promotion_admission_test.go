package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func nativeRequest(f *serviceFixture, scratch Scratch) Request {
	r := rootRequest(scratch)
	r.Actor = ledger.ActorOwner
	r.Native = &PromotionAuthorization{
		Submission: ledger.PromotionSubmission{Schema: ledger.PromotionSubmissionSchema, Actor: "owner", Operation: "promotion.request", Origin: ledger.Origin{AgentID: uuid.NewV7(), SessionID: uuid.NewV7(), ContextID: r.ContextID}, Arguments: ledger.LauncherPromotionRequest{WorkspaceID: r.WorkspaceID}},
		Preflight:  func(context.Context) (uint64, error) { return f.store.Durable(), nil },
	}
	return r
}

func mustNativeAdmit(t *testing.T, f *serviceFixture, r Request) RequestState {
	t.Helper()
	state, err := f.svc.RequestPromotion(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestLandingTarget(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	id := uuid.NewV7()
	check := func(want LandingTarget) {
		t.Helper()
		if got, err := f.svc.LandingTarget(id); err != nil || got != want {
			t.Fatalf("landing target: got %+v, want %+v: %v", got, want, err)
		}
	}
	check(LandingTarget{})
	scratch := mustScratch(t, f, id)
	check(LandingTarget{ScratchCount: 1, WorkspaceID: scratch.WorkspaceID})
	r := nativeRequest(f, scratch)
	mustNativeAdmit(t, f, r)
	check(LandingTarget{ScratchCount: 1, WorkspaceID: scratch.WorkspaceID, Head: r.RequestID})
	if _, err := f.svc.CancelPromotion(t.Context(), Cancellation{RequestID: r.RequestID, Actor: ledger.ActorOwner}); err != nil {
		t.Fatal(err)
	}
	check(LandingTarget{ScratchCount: 1, WorkspaceID: scratch.WorkspaceID, RestartFrom: r.RequestID})

	other := newGitFixture(t, "sha1")
	proposal, err := f.svc.git.inspect(t.Context(), other.root)
	if err != nil {
		t.Fatal(err)
	}
	w, err := f.svc.Register(t.Context(), proposal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Scratch(t.Context(), id, w.ID); err != nil {
		t.Fatal(err)
	}
	check(LandingTarget{ScratchCount: 2})
}

func TestPromotionNativeAdmission(t *testing.T) {
	t.Parallel()
	t.Run("group_and_identity", func(t *testing.T) {
		t.Parallel()
		f := newServiceFixture(t)
		scratch := mustScratch(t, f, uuid.NewV7())
		writeTestFile(t, filepath.Join(scratch.Dir, "native.txt"), []byte("native submission\n"))
		r := nativeRequest(f, scratch)
		before := f.store.Durable()
		state := mustNativeAdmit(t, f, r)
		commits := serviceCommits(t, f.store)
		group := commits[len(commits)-1]
		if state.State != RequestPending || group.First != before+1 || len(group.Records) != 4 {
			t.Fatalf("admission: %+v %+v", state, group)
		}
		for i, typ := range []string{ledger.TypeCommand, ledger.TypePromotionAdmitted, ledger.TypeBodyPin, ledger.TypePromotionReceipt} {
			if group.Records[i].Type != typ {
				t.Fatalf("record %d: %s", i, group.Records[i].Type)
			}
		}
		command, err := ledger.DecodeCommand(group.Records[0].Payload)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := ledger.DecodePromotionReceipt(group.Records[3].Payload)
		if err != nil || receipt.CommandID != r.RequestID || receipt.RequestID != r.RequestID || receipt.EffectSequence != int64(group.Records[1].Seq) || receipt.SubmissionSHA256 != command.SubmissionSHA256 {
			t.Fatalf("receipt: %+v %v", receipt, err)
		}
		for _, i := range []int{0, 3} {
			d := group.Records[i]
			o := r.Native.Submission.Origin
			if d.Actor != ledger.ActorOwner || d.AgentID != o.AgentID || d.ExecutionSessionID != o.SessionID || d.ContextID != o.ContextID || d.OperationID != r.RequestID || d.TurnID != (uuid.UUID{}) || len(d.BodyRefs) != 0 || d.MeasurementPath != "" {
				t.Fatalf("native envelope %d: %+v", i, d)
			}
		}
		view, err := f.svc.PromotionState(r.RequestID)
		if err != nil || !view.Native || view.State != state {
			t.Fatalf("native state: %+v %v", view, err)
		}
		writeTestFile(t, filepath.Join(scratch.Dir, "later.txt"), []byte("not captured\n"))
		effects := snapshotRequestEffects(t, f)
		if retry := mustNativeAdmit(t, f, r); retry != state {
			t.Fatalf("same ID: %+v", retry)
		}
		assertRequestEffects(t, f, effects)
		changed := r
		changed.Head = uuid.NewV7()
		if _, err := f.svc.RequestPromotion(t.Context(), changed); !errors.Is(err, ErrRequestMismatch) {
			t.Fatalf("changed head: %v", err)
		}
		assertRequestEffects(t, f, effects)
	})
	t.Run("three_moved_tails", func(t *testing.T) {
		t.Parallel()
		f := newServiceFixture(t)
		scratch := mustScratch(t, f, uuid.NewV7())
		r := nativeRequest(f, scratch)
		calls := 0
		r.Native.Preflight = func(context.Context) (uint64, error) {
			calls++
			return f.store.Durable() - 1, nil
		}
		before := f.store.Durable()
		refs := retainedGitRefs(t, f.gitFixture)
		_, err := f.svc.RequestPromotion(t.Context(), r)
		assertBusy(t, err, "ledger_tail")
		if calls != 3 || f.store.Durable() != before {
			t.Fatalf("plans=%d tail=%d want=%d", calls, f.store.Durable(), before)
		}
		if _, err := f.svc.PromotionState(r.RequestID); !errors.Is(err, ErrUnknownRequest) {
			t.Fatalf("refused admission: %v", err)
		}
		if got := retainedGitRefs(t, f.gitFixture); got != refs {
			t.Fatalf("capture retained: %s", got)
		}
		r.Native.Preflight = func(context.Context) (uint64, error) { return f.store.Durable(), nil }
		f.svc.pool.profile.CheckpointsPerPair = 1
		if state := mustNativeAdmit(t, f, r); state.State != RequestPending {
			t.Fatalf("reservation not released: %+v", state)
		}
	})
}

func retainedGitRefs(t *testing.T, f gitFixture) string {
	t.Helper()
	return string(gitCommand(t, f.env, f.root, nil, "for-each-ref", "--format=%(refname) %(objectname)", "refs/dwarf-harness/captures/"))
}

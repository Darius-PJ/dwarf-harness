package workspace

import (
	"context"
	"path/filepath"
	"testing"
	"uuid"
)

func TestPromotionRecoveryWitness(t *testing.T) {
	t.Parallel()
	history := newGitFixture(t, "sha1")
	for _, tip := range []string{"old", "target", "third"} {
		t.Run(tip, func(t *testing.T) {
			t.Parallel()
			f := newPromotionGateFixture(t, history)
			run := appendPromotionRun(t, f, "pass")
			scratch := mustScratch(t, f.serviceFixture, uuid.NewV7())
			writeTestFile(t, filepath.Join(scratch.Dir, "queued.txt"), []byte("queued\n"))
			queued := nativeRequest(f.serviceFixture, scratch)
			mustNativeAdmit(t, f.serviceFixture, queued)
			ctx, cancel := context.WithCancel(context.Background())
			step := "acceptance"
			if tip == "old" {
				step = "cas"
			}
			f.svc.deps.beforeFinalizeStep = func(at string) {
				if at == step {
					cancel()
				}
			}
			state, err := f.svc.CompletePromotion(ctx, f.request.RequestID, f.generation.GenerationID, run.id, run.requested)
			cancel()
			f.svc.deps.beforeFinalizeStep = nil
			if err == nil || state.State != RequestFinalizing {
				t.Fatalf("crash window %s: %+v %v", step, state, err)
			}
			beforeClose := f.store.Durable()
			_, _ = reopenRecovery(t, f.serviceFixture)
			if f.store.Durable() != beforeClose {
				t.Fatal("Close or Open appended a pre-intent ending")
			}
			if tip == "third" {
				advanceMain(t, f.serviceFixture, nil)
			}
			updates := countMainUpdates(f.svc.git)
			result, err := f.svc.ReconcilePromotions(context.Background(), f.w.ID)
			want := RequestAccepted
			pending := ""
			if tip == "old" {
				want = RequestInterrupted
			}
			if tip == "third" {
				pending = "finalization_pending"
			}
			if pending == "" {
				if err != nil || len(result.Ended) != 2 || result.Ended[0].RequestID != f.request.RequestID || result.Ended[0].State != want || result.Ended[1].RequestID != queued.RequestID || result.Ended[1].State != RequestInterrupted || result.PendingRequestID != (uuid.UUID{}) {
					t.Fatalf("recovery outcomes: %+v %v", result, err)
				}
			} else {
				assertUnavailable(t, err, pending)
				if result.PendingRequestID != f.request.RequestID || result.Pending != pending || result.IntentID == (uuid.UUID{}) || len(result.Ended) != 1 || result.Ended[0].RequestID != queued.RequestID || result.Ended[0].State != RequestInterrupted {
					t.Fatalf("pending outcomes: %+v", result)
				}
				_, err = f.svc.PreparePromotion(context.Background(), f.w.ID)
				assertUnavailable(t, err, "finalization_pending")
				_, err = f.svc.CompletePromotion(context.Background(), f.request.RequestID, f.generation.GenerationID, run.id, run.requested)
				assertUnavailable(t, err, "finalization_pending")
			}
			before := f.store.Durable()
			again, err := f.svc.ReconcilePromotions(context.Background(), f.w.ID)
			if pending == "" && err != nil {
				t.Fatal(err)
			}
			if pending != "" {
				assertUnavailable(t, err, pending)
			}
			if len(again.Ended) != 0 || again.Pending != pending || f.store.Durable() != before || *updates != 0 {
				t.Fatalf("recovery repeated effects: %+v %v updates=%d", again, err, *updates)
			}
			t.Logf("tip=%s ended=%v pending=%s main_updates=%d", tip, result.Ended, result.Pending, *updates)
		})
	}
}

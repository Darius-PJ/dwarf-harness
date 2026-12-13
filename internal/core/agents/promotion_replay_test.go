package agents

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestPromotionFrozenReplay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := filepath.Join("..", "..", "..", "contract", "ledger", "testdata", "f2", "20")
	root := testRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "log"), 0700); err != nil {
		t.Fatal(err)
	}
	colony := uuid.MustParse("019a1700-0000-7000-8000-000000000001")
	writeTestFile(t, filepath.Join(root, "colony.json"), fmt.Appendf(nil, "{\"format\":1,\"colony_id\":\"%s\"}\n", colony))
	writeTestFile(t, filepath.Join(root, "log", ledger.SegmentName(1)), readTestFile(t, filepath.Join(fixture, "log", ledger.SegmentName(1))))
	if err := os.MkdirAll(filepath.Join(root, "bodies"), 0700); err != nil {
		t.Fatal(err)
	}
	store, _, err := ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bodies, err := os.ReadDir(filepath.Join(fixture, "bodies"))
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range bodies {
		if _, _, err := store.PublishBody(ctx, bytes.NewReader(readTestFile(t, filepath.Join(fixture, "bodies", body.Name())))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(root, "agents"), os.DirFS(filepath.Join(fixture, "objects", "agents"))); err != nil {
		t.Fatal(err)
	}
	s, report, err := Open(ctx, store, root, DefaultLimits())
	if err != nil || len(report.Issues) != 0 {
		t.Fatalf("Core Open: report=%+v err=%v", report, err)
	}
	defer s.Close()
	ws, _, err := workspace.Open(ctx, store, root, workspace.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	var bindings []ledger.LauncherCommandBound
	if err := s.scan(ctx, 0, store.Durable(), func(c ledger.Commit) error {
		for _, record := range c.Records {
			if record.Type == ledger.TypeLauncherCommandBound {
				bound, err := ledger.DecodeLauncherCommandBound(record.Payload)
				if err != nil {
					return err
				}
				bindings = append(bindings, bound)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(bindings) != 2 {
		t.Fatalf("bindings = %d", len(bindings))
	}
	for i, bound := range bindings {
		got, err := s.LauncherRequestStatus(ctx, bound.Principal, bound.Origin, bound.RequestID)
		want := [][3]uint64{{24, 29, 27}, {86, 91, 89}}[i]
		if err != nil || got.State != "resolved" || got.Outcome != "accepted" || got.BindingSequence != want[0] || got.ReceiptSequence != want[1] || got.EffectSequence != want[2] {
			t.Fatalf("binding %d: %+v %v", i, got, err)
		}
		state, err := ws.PromotionState(bound.RequestID)
		if err != nil || !state.Native || (state.State.State != workspace.RequestAccepted && state.State.State != workspace.RequestRejected) {
			t.Fatalf("workspace binding %d: %+v %v", i, state, err)
		}
		if bound.Target.Revision != 1 {
			t.Fatalf("fixture expected revision = %d", bound.Target.Revision)
		}
	}
	if len(s.p.validation.requests) != 2 {
		t.Fatalf("validation requests = %d", len(s.p.validation.requests))
	}
	for _, run := range s.p.validation.requests {
		if run.request.Trigger.Kind != "promotion" || run.ending == nil || run.visibility != "sealed" || run.request.Trigger.SourceSequence != run.request.Subject.SourceSequence || run.request.Trigger.SourceRecordHash != run.request.Subject.SourceRecordHash {
			t.Fatalf("promotion run did not replay: %+v", run)
		}
	}
	if store.Durable() != 106 {
		t.Fatalf("replay changed durable mark: %d", store.Durable())
	}
}

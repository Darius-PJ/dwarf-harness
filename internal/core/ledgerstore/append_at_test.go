package ledgerstore

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger/appender"
)

func TestAppendAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newColony(t, testDeps(nil))
	first, err := s.AppendAt(ctx, 0, []ledger.Draft{sample("first")})
	if err != nil || first != (appender.Committed{First: 1, Last: 1}) {
		t.Fatalf("matching tail: %+v %v", first, err)
	}
	planned := s.Durable()
	mustAppend(t, s, sample("another writer"))
	before := snapshot(t, s.LogDir())
	for _, draft := range []ledger.Draft{sample("refused"), {Type: "unknown.type", TypeVersion: 1}} {
		if _, err := s.AppendAt(ctx, planned, []ledger.Draft{draft}); !errors.Is(err, ErrTailMoved) || errors.Is(err, appender.ErrRefused) {
			t.Fatalf("moved tail: %v", err)
		}
	}
	assertSnapshot(t, s.LogDir(), before)
	if s.Durable() != 2 {
		t.Fatalf("refusal moved durable tail: %d", s.Durable())
	}
	next, err := s.AppendAt(ctx, s.Durable(), []ledger.Draft{sample("next")})
	if err != nil || next != (appender.Committed{First: 3, Last: 3}) {
		t.Fatalf("refusal used a sequence: %+v %v", next, err)
	}
	if got := tags(t, readCommits(t, s.LogDir(), s.Colony(), s.Durable())); !slices.Equal(got, []string{"first", "another writer", "next"}) {
		t.Fatalf("persisted records: %v", got)
	}
}

package agents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func validationGoldenFixture(t testing.TB) (*serviceFixture, []ledger.Commit) {
	t.Helper()
	ctx := context.Background()
	dir := filepath.Join("../../../contract/ledger/testdata/f4/17")
	colony := uuid.MustParse("019a1700-0000-7000-8000-000000000001")
	reader, err := ledger.OpenReader(filepath.Join(dir, "log"), ledger.ReadOptions{Colony: colony, Through: ledger.ToEnd, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	var commits []ledger.Commit
	for {
		c, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		commits = append(commits, c)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	root := testRoot(t)
	writeTestFile(t, filepath.Join(root, "colony.json"), []byte(fmt.Sprintf("{\"format\":1,\"colony_id\":\"%s\"}\n", colony)))
	if err := os.MkdirAll(filepath.Join(root, "log"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "bodies"), 0700); err != nil {
		t.Fatal(err)
	}
	store, _, err := ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "bodies"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data := readTestFile(t, filepath.Join(dir, "bodies", entry.Name()))
		if _, _, err := store.PublishBody(ctx, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(root, "agents"), os.DirFS(filepath.Join(dir, "objects", "agents"))); err != nil {
		t.Fatal(err)
	}
	var durability directoryDurability
	directories := map[uuid.UUID]string{}
	for _, c := range commits {
		for _, record := range c.Records {
			if record.Type == ledger.TypeRuntimeAgentRegistered {
				v, err := ledger.DecodeRuntimeAgentRegistered(record.Payload)
				if err != nil {
					t.Fatal(err)
				}
				directories[record.AgentID] = v.Directory
			}
			if record.Type != ledger.TypePrivateRevision {
				continue
			}
			v, err := ledger.DecodePrivateRevision(record.Payload)
			if err != nil {
				t.Fatal(err)
			}
			contextID := ""
			if v.Scope == "context" {
				contextID = record.ContextID.String()
			}
			p, err := newPrivateScope(root, directories[record.AgentID], contextID, &durability)
			if err != nil {
				t.Fatal(err)
			}
			for _, change := range v.Changes {
				if change.Mode == "clear" {
					continue
				}
				data := readTestFile(t, filepath.Join(dir, "objects", change.SHA256.String()))
				if _, err := p.publishObject(data); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "log", ledger.SegmentName(1)), readTestFile(t, filepath.Join(dir, "log", ledger.SegmentName(1))))
	store, _, err = ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	f := &serviceFixture{root: root, store: store}
	t.Cleanup(func() { _ = closeSeedFixture(f) })
	return f, commits
}

func TestValidationFrozenReplay(t *testing.T) {
	t.Parallel()
	f, commits := validationGoldenFixture(t)
	var err error
	f.service, _, err = Open(context.Background(), f.store, f.root, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	p := f.service.p.validation
	if len(p.requests) != 13 || len(p.definitions) != 1 || len(p.incidents) != 1 || len(p.hooks) != 2 {
		t.Fatalf("incomplete frozen projection: requests=%d definitions=%d incidents=%d hooks=%d", len(p.requests), len(p.definitions), len(p.incidents), len(p.hooks))
	}
	for _, r := range p.requests {
		if r.ending == nil {
			t.Fatalf("request %s did not end", r.request.ValidationID)
		}
	}
	for _, incident := range p.incidents {
		if incident.version != 3 || incident.charged != 6 {
			t.Fatalf("incident reservation lost: %+v", incident)
		}
	}
	// Reorder one complete group, preserving all its otherwise valid payloads.
	// The failed stage must not provide an installer or advance the projection.
	s := &Service{store: f.store, p: newProjection(), history: newHistoryIndex()}
	defer s.history.close()
	for _, c := range commits {
		g, err := decodeValidationFamily(draftsOf(c), c.First)
		if err != nil {
			t.Fatal(err)
		}
		if g != nil && g.receipt.Operation == "validation.request" {
			d := draftsOf(c)
			d[1], d[2] = d[2], d[1]
			before := s.p.through
			_, install, err := s.stageCommitLocked(context.Background(), nil, replayDraftCommit(d, c.First), nil)
			if !errors.Is(err, ErrInconsistent) || install != nil || s.p.through != before || len(s.p.validation.requests) != 0 {
				t.Fatalf("bad group installed: %v", err)
			}
			return
		}
		if _, err := s.acceptCommitLocked(context.Background(), c, nil); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("golden has no request")
}

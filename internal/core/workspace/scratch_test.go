package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// assertScratchMaterializations checks the complete scratch namespace, not only
// the returned identity: a refused candidate must leave no unrecorded sibling.
func assertScratchMaterializations(t *testing.T, f *serviceFixture, want ...Scratch) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.colony, "scratch"))
	if err != nil {
		t.Fatal(err)
	}
	dirs := map[string]bool{}
	branches, err := f.svc.listRefs(context.Background(), f.svc.workspaces[f.w.ID], "refs/heads/dwarf-harness/")
	if err != nil {
		t.Fatal(err)
	}
	anchors, err := f.svc.anchorRefs(context.Background(), f.svc.workspaces[f.w.ID])
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		dirs[entry.Name()] = entry.IsDir()
	}
	if len(dirs) != len(want) || len(branches) != len(want) || len(anchors) != len(want) {
		t.Fatalf("scratch inventory: directories=%v branches=%v anchors=%v; want %d scratches", dirs, branches, anchors, len(want))
	}
	for _, scratch := range want {
		if !dirs[filepath.Base(scratch.Dir)] || branches[scratch.Branch] != scratch.BaseCommit || anchors[scratch.worktree().AnchorRef] != scratch.BaseCommit {
			t.Fatalf("missing scratch materialization: %+v", scratch)
		}
	}
}

func scratchCreations(t *testing.T, f *serviceFixture, contextID uuid.UUID) []ledger.ScratchCreated {
	t.Helper()
	var result []ledger.ScratchCreated
	for _, commit := range serviceCommits(t, f.store) {
		for _, record := range commit.Records {
			if record.Type != ledger.TypeScratchCreated {
				continue
			}
			created, err := ledger.DecodeScratchCreated(record.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if created.ContextID == contextID && created.WorkspaceID == f.w.ID {
				result = append(result, created)
			}
		}
	}
	return result
}

func TestScratchUseGuarded(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name   string
		move   bool
		refuse bool
	}{
		{name: "create_and_reuse"},
		{name: "refused_after_materialization", refuse: true},
		{name: "tail_moved_then_refused", move: true, refuse: true},
		{name: "tail_moved_then_authorized", move: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			f := newServiceFixture(t)
			ctx := context.Background()
			contextID := uuid.NewV7()
			refusal := &os.PathError{Op: "preflight", Err: os.ErrPermission}
			calls := 0
			var retained []Scratch
			preflight := func(context.Context) (uint64, error) {
				calls++
				if calls == 1 {
					entries, err := os.ReadDir(filepath.Join(f.colony, "scratch"))
					if err != nil || len(entries) != 1 {
						t.Fatalf("preflight preceded materialization: %v %v", entries, err)
					}
					if got := string(readTestFile(t, filepath.Join(f.colony, "scratch", entries[0].Name(), "base.txt"))); got != "one\ntwo\n" {
						t.Fatalf("candidate bytes: %q", got)
					}
					if row.move {
						tail := f.store.Durable()
						retained = append(retained, mustScratch(t, f, uuid.NewV7()))
						return tail, nil
					}
				}
				if row.refuse {
					return 0, refusal
				}
				return f.store.Durable(), nil
			}
			got, err := f.svc.UseScratch(ctx, contextID, f.w.ID, preflight)
			wantCalls := 1
			if row.move {
				wantCalls++
			}
			if calls != wantCalls {
				t.Fatalf("preflight calls=%d, want %d", calls, wantCalls)
			}
			if row.refuse {
				var pathError *os.PathError
				if !errors.Is(err, os.ErrPermission) || !errors.As(err, &pathError) || pathError != refusal {
					t.Fatalf("preflight error identity lost: %v", err)
				}
				if got != (Scratch{}) || len(scratchCreations(t, f, contextID)) != 0 {
					t.Fatal("refused creation returned or recorded a scratch")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				retained = append(retained, got)
				again, err := f.svc.UseScratch(ctx, contextID, f.w.ID, func(context.Context) (uint64, error) {
					t.Error("reused scratch called preflight")
					return 0, refusal
				})
				if err != nil || again != got {
					t.Fatalf("reuse: %+v %v; want %+v", again, err, got)
				}
				records := scratchCreations(t, f, contextID)
				if len(records) != 1 || records[0].ScratchID != got.ID {
					t.Fatalf("creation records: %+v", records)
				}
			}
			assertScratchMaterializations(t, f, retained...)
		})
	}
}

func TestScratchUseConcurrentFirstUse(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	ctx := context.Background()
	contextID := uuid.NewV7()
	materialized, release, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.svc.deps.beforeAppend = func() {
		close(materialized)
		<-release
	}
	f.svc.deps.beforeScratchWait = func() { close(joined) }
	type result struct {
		scratch Scratch
		err     error
	}
	first, second := make(chan result, 1), make(chan result, 1)
	go func() {
		scratch, err := f.svc.UseScratch(ctx, contextID, f.w.ID, func(context.Context) (uint64, error) { return f.store.Durable(), nil })
		first <- result{scratch, err}
	}()
	select {
	case <-materialized:
	case got := <-first:
		t.Fatalf("creator did not reach materialization: %v", got.err)
	}
	go func() {
		scratch, err := f.svc.UseScratch(ctx, contextID, f.w.ID, func(context.Context) (uint64, error) {
			return 0, errors.New("waiter must reuse the winner")
		})
		second <- result{scratch, err}
	}()
	select {
	case <-joined:
	case got := <-second:
		t.Fatalf("waiter did not join the flight: %+v", got)
	}
	unblock()
	a, b := <-first, <-second
	if a.err != nil || b.err != nil || a.scratch != b.scratch {
		t.Fatalf("first uses differ: %+v %+v", a, b)
	}
	records := scratchCreations(t, f, contextID)
	if len(records) != 1 || records[0].ScratchID != a.scratch.ID {
		t.Fatalf("creation records: %+v", records)
	}
	assertScratchMaterializations(t, f, a.scratch)
}

func TestOpenScratch(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	ctx := context.Background()
	open := mustScratch(t, f, uuid.NewV7())
	closed := mustScratch(t, f, uuid.NewV7())
	if _, err := f.svc.CloseScratch(ctx, ownerClosure(closed)); err != nil {
		t.Fatal(err)
	}
	binding := testWriteBinding(open)
	binding.ContextID = uuid.NewV7()
	writer := mustWriter(t, f, binding)
	temporary := writer.Scratch()
	before := f.store.Durable()
	got, err := f.svc.OpenScratch(ctx, open.ID)
	if err != nil || got != open {
		t.Fatalf("open lookup: %+v %v", got, err)
	}
	for _, id := range []uuid.UUID{closed.ID, temporary.ID, uuid.NewV7()} {
		if got, err := f.svc.OpenScratch(ctx, id); !errors.Is(err, ErrNoScratch) || got != (Scratch{}) {
			t.Fatalf("non-open dedicated lookup: %+v %v", got, err)
		}
	}
	if f.store.Durable() != before {
		t.Fatal("lookup appended a record")
	}
	assertScratchMaterializations(t, f, open, temporary)
}

func TestScratchOnePerPair(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	ctx := context.Background()
	c1 := uuid.NewV7()
	first := mustScratch(t, f, c1)
	second := mustScratch(t, f, c1)
	if first != second {
		t.Fatalf("same pair changed scratch: %#v %#v", first, second)
	}
	other := mustScratch(t, f, uuid.NewV7())
	if first.Dir == other.Dir || first.Branch == other.Branch {
		t.Fatal("different contexts shared a scratch")
	}
	before := f.store.Durable()
	c3 := uuid.NewV7()
	start := make(chan struct{})
	results := make(chan Scratch, 16)
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			<-start
			s, err := f.svc.Scratch(ctx, c3, f.w.ID)
			results <- s
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var want Scratch
	for got := range results {
		if want.ID == (uuid.UUID{}) {
			want = got
		}
		if got != want {
			t.Fatalf("concurrent first uses differed: %#v %#v", want, got)
		}
	}
	if f.store.Durable() != before+1 {
		t.Fatal("concurrent first uses wrote more than one record")
	}
	entries, err := f.git.listWorktrees(ctx, f.colony, f.p.CommonDir, oidLength(f.p.ObjectFormat))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Branch, "refs/heads/dwarf-harness/") {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("private worktrees = %d, want 3", count)
	}
}

func TestScratchNamesNeverReused(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	old := mustScratch(t, f, uuid.NewV7())
	if _, err := f.svc.CloseScratch(context.Background(), ownerClosure(old)); err != nil {
		t.Fatal(err)
	}
	fresh := uuid.NewV7()
	calls := 0
	f.svc.deps.newID = func() uuid.UUID {
		calls++
		if calls == 1 {
			return old.ID
		}
		return fresh
	}
	got := mustScratch(t, f, old.ContextID)
	if got.ID != fresh || got.Dir == old.Dir || got.Branch == old.Branch || calls != 2 {
		t.Fatalf("closed name reused: %#v (mint calls %d)", got, calls)
	}
	f.svc.deps.newID = func() uuid.UUID { return old.ID }
	before := f.store.Durable()
	if _, err := f.svc.Scratch(context.Background(), uuid.NewV7(), f.w.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("exhausted names: %v", err)
	}
	if f.store.Durable() != before {
		t.Fatal("name exhaustion wrote a record")
	}
}

func TestCloseScratchRefusesUnrepresentedEdits(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"edit", "new", "deletion", "unsupported_filter"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newServiceFixture(t)
			s := mustScratch(t, f, uuid.NewV7())
			path := filepath.Join(s.Dir, "base.txt")
			switch kind {
			case "edit":
				writeTestFile(t, path, []byte("edited\n"))
			case "new":
				path = filepath.Join(s.Dir, "new.txt")
				writeTestFile(t, path, []byte("new\n"))
			case "deletion":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "unsupported_filter":
				writeTestFile(t, filepath.Join(s.Dir, ".gitattributes"), []byte("base.txt filter=missing\n"))
			}
			before := f.store.Durable()
			_, err := f.svc.CloseScratch(context.Background(), ownerClosure(s))
			if kind == "unsupported_filter" {
				assertRefusal(t, err, kind)
			} else if !errors.Is(err, ErrUnrepresentedEdits) {
				t.Fatalf("closure discarded %s: %v", kind, err)
			}
			if f.store.Durable() != before {
				t.Fatal("refused closure wrote a record")
			}
			if _, err := os.Stat(s.Dir); err != nil {
				t.Fatalf("refusal removed scratch: %v", err)
			}
			if kind == "edit" && string(readTestFile(t, path)) != "edited\n" {
				t.Fatal("refusal changed edited bytes")
			}
			if kind == "new" && string(readTestFile(t, path)) != "new\n" {
				t.Fatal("refusal changed new bytes")
			}
			if kind == "deletion" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("refusal reversed deletion: %v", err)
				}
			}
		})
	}
	for _, moved := range []bool{false, true} {
		name := "branch_at_base"
		if moved {
			name = "moved_branch_equal_tree"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newServiceFixture(t)
			s := mustScratch(t, f, uuid.NewV7())
			writeTestFile(t, filepath.Join(s.Dir, "base.txt"), []byte("edited\n"))
			writeTestFile(t, filepath.Join(s.Dir, "base.txt"), []byte("one\ntwo\n"))
			var commit string
			if moved {
				gitCommand(t, f.env, s.Dir, nil, "commit", "--allow-empty", "-m", "same represented tree")
				commit = strings.TrimSpace(string(gitCommand(t, f.env, s.Dir, nil, "rev-parse", "HEAD")))
			}
			before := f.store.Durable()
			_, err := f.svc.CloseScratch(context.Background(), ownerClosure(s))
			if moved {
				assertUnavailable(t, err, "scratch_tip_mismatch")
				branch, readErr := f.git.readRef(context.Background(), f.colony, f.p.CommonDir, s.Branch, 40)
				if readErr != nil || branch != commit || f.store.Durable() != before {
					t.Fatalf("mismatched branch was changed or closed: %q %v", branch, readErr)
				}
				if _, err := os.Stat(s.Dir); err != nil {
					t.Fatalf("mismatched scratch removed: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
				t.Fatalf("closed scratch remains: %v", err)
			}
			branch, err := f.git.readRef(context.Background(), f.colony, f.p.CommonDir, s.Branch, 40)
			if err != nil || branch != commit {
				t.Fatalf("branch = %q, want %q: %v", branch, commit, err)
			}
			anchor, err := f.git.readRef(context.Background(), f.colony, f.p.CommonDir, "refs/dwarf-harness/anchors/"+s.ID.String(), 40)
			if err != nil || anchor != "" {
				t.Fatalf("anchor retained: %q %v", anchor, err)
			}
		})
	}
	t.Run("ignored_entries_unit", func(t *testing.T) {
		t.Parallel()
		f := newServiceFixture(t)
		p := f.p
		p.LocalExcludes = HostFile{Present: true, Bytes: []byte("build/\n*.tmp\n")}
		if _, err := f.svc.UpdateInputs(context.Background(), f.w.ID, 1, p); err != nil {
			t.Fatal(err)
		}
		s := mustScratch(t, f, uuid.NewV7())
		writeTestFile(t, filepath.Join(s.Dir, "build", "one"), []byte("ignored"))
		writeTestFile(t, filepath.Join(s.Dir, "build", "two"), []byte("ignored"))
		writeTestFile(t, filepath.Join(s.Dir, "one.tmp"), []byte("ignored"))
		result, err := f.svc.CloseScratch(context.Background(), ownerClosure(s))
		if err != nil || result.IgnoredEntries != 2 {
			t.Fatalf("ignored listing count = %d, want 2: %v", result.IgnoredEntries, err)
		}
		if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
			t.Fatalf("ignored-only scratch remains: %v", err)
		}
	})
}

func TestCloseScratchAuthority(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	s := mustScratch(t, f, uuid.NewV7())
	before := f.store.Durable()
	for _, actor := range []ledger.Actor{ledger.ActorAgent, ledger.ActorCore} {
		_, err := f.svc.CloseScratch(context.Background(), Closure{ScratchID: s.ID, Actor: actor, ContextID: uuid.NewV7(), Reason: "abandoned"})
		if !errors.Is(err, ErrNotBound) || f.store.Durable() != before {
			t.Fatalf("unbound closure: %v", err)
		}
	}
	if _, err := f.svc.CloseScratch(context.Background(), Closure{ScratchID: s.ID, Actor: ledger.ActorAgent, ContextID: s.ContextID, Reason: "future_reason"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("producer wrote unknown reason: %v", err)
	}
	if _, err := f.svc.CloseScratch(context.Background(), Closure{ScratchID: s.ID, Actor: ledger.ActorAgent, ContextID: s.ContextID, Reason: "abandoned"}); err != nil {
		t.Fatal(err)
	}
	s = mustScratch(t, f, uuid.NewV7())
	if _, err := f.svc.CloseScratch(context.Background(), ownerClosure(s)); err != nil {
		t.Fatal(err)
	}
}

func TestCloseScratchBusy(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	s := mustScratch(t, f, uuid.NewV7())
	release, err := leaseTestWriter(context.Background(), f.svc, s)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	before := f.store.Durable()
	effects := snapshotCaptureSideEffects(t, f.gitFixture, f.p)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err = f.svc.CloseScratch(ctx, ownerClosure(s))
	assertBusy(t, err, "scratch_busy")
	if f.store.Durable() != before {
		t.Fatal("busy closure wrote a record")
	}
	assertCaptureSideEffects(t, f.gitFixture, f.p, effects)
	writeTestFile(t, filepath.Join(s.Dir, "base.txt"), []byte("writer continues\n"))
}

func TestScratchWaitsOnlyForItsPair(t *testing.T) {
	f := newServiceFixture(t)
	c := uuid.NewV7()
	entered, resume := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	f.svc.deps.beforeAppend = func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-resume
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Scratch(context.Background(), c, f.w.ID)
		done <- err
	}()
	<-entered
	var release sync.Once
	defer release.Do(func() { close(resume) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := f.svc.Scratch(ctx, c, f.w.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("same pair did not wait within context: %v", err)
	}
	// Allow loaded worktree creation while still bounding an unrelated-pair hang.
	otherCtx, otherCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer otherCancel()
	if _, err := f.svc.Scratch(otherCtx, uuid.NewV7(), f.w.ID); err != nil {
		t.Fatalf("unrelated pair waited for first append: %v", err)
	}
	release.Do(func() { close(resume) })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAnchorRemovalPreservesMovedRef(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	s := mustScratch(t, f, uuid.NewV7())
	ref := s.worktree().AnchorRef
	f.svc.git.beforeAnchorDelete = func() {
		gitCommand(t, f.env, f.root, nil, "update-ref", ref, s.AnchorTree)
	}
	_, err := f.svc.CloseScratch(context.Background(), ownerClosure(s))
	if !errors.Is(err, ErrRemovalPending) {
		t.Fatalf("anchor race was not pending: %v", err)
	}
	got, err := f.git.readRef(context.Background(), f.colony, f.p.CommonDir, ref, 40)
	if err != nil || got != s.AnchorTree {
		t.Fatalf("racing anchor was deleted: %q %v", got, err)
	}
	f.svc.git.beforeAnchorDelete = nil
	if _, err := f.svc.CloseScratch(context.Background(), ownerClosure(s)); err != nil {
		t.Fatal(err)
	}
	got, err = f.git.readRef(context.Background(), f.colony, f.p.CommonDir, ref, 40)
	if err != nil || got != "" {
		t.Fatalf("anchor retry failed: %q %v", got, err)
	}
}

func TestCloseScratchWhileRequestsLive(t *testing.T) {
	t.Parallel()
	for _, racing := range []bool{false, true} {
		t.Run(fmt.Sprintf("admitted_during_reservation_%t", racing), func(t *testing.T) {
			t.Parallel()
			f := newServiceFixture(t)
			scratch := mustScratch(t, f, uuid.NewV7())
			r := rootRequest(scratch)
			if racing {
				var once sync.Once
				f.svc.deps.beforeCloseReserve = func() { once.Do(func() { mustAdmit(t, f, r) }) }
			} else {
				mustAdmit(t, f, r)
			}
			_, err := f.svc.CloseScratch(context.Background(), ownerClosure(scratch))
			if !errors.Is(err, ErrLiveRequests) {
				t.Fatalf("closure passed a live request: %v", err)
			}
			before := snapshotRequestEffects(t, f)
			_, err = f.svc.CloseScratch(context.Background(), ownerClosure(scratch))
			if !errors.Is(err, ErrLiveRequests) {
				t.Fatal(err)
			}
			assertRequestEffects(t, f, before)
			if _, err := os.Stat(scratch.Dir); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTemporaryClosureRepresentation(t *testing.T) {
	t.Parallel()
	history := newGitFixture(t, "sha1")
	for _, mode := range []string{"observed", "dirty", "foreign", "pending_child", "report_order", "conflicted", "prepared"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := serviceFromHistory(t, history)
			ctx := context.Background()
			task := mustScratch(t, f, uuid.NewV7())
			if mode == "report_order" {
				writeTestFile(t, filepath.Join(task.Dir, "base.txt"), []byte("task\ntwo\n"))
				mustAdmit(t, f, rootRequest(task))
				advanceMain(t, f, map[string]string{"base.txt": "other\ntwo\n"})
				mustIntegrate(t, f)
				writeTestFile(t, filepath.Join(task.Dir, "base.txt"), []byte("one\ntwo\n"))
				mustObserve(t, mustWriter(t, f, testWriteBinding(task)))
				before := serviceCommits(t, f.store)
				var want []uuid.UUID
				for _, commit := range before {
					for _, record := range commit.Records {
						if record.Type == ledger.TypeBodyPin && record.ContextID == task.ContextID {
							p, _ := ledger.DecodeBodyPin(record.Payload)
							want = append(want, p.PinID)
						}
						if record.Type == ledger.TypeBodyUnpin {
							p, _ := ledger.DecodeBodyUnpin(record.Payload)
							want = slices.DeleteFunc(want, func(id uuid.UUID) bool { return id == p.PinID })
						}
					}
				}
				if len(want) != 2 {
					t.Fatalf("expected active conflict and observation pins, got %v", want)
				}
				if _, err := f.svc.CloseScratch(ctx, ownerClosure(task)); err != nil {
					t.Fatal(err)
				}
				commits := serviceCommits(t, f.store)
				last := commits[len(commits)-1]
				var got []uuid.UUID
				for _, record := range last.Records[1:] {
					p, err := ledger.DecodeBodyUnpin(record.Payload)
					if err != nil {
						t.Fatal(err)
					}
					got = append(got, p.PinID)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("closure unpins not in original pin order: %v want %v", got, want)
				}
				f.reopen(t, serviceConfig())
				return
			}
			b := testWriteBinding(task)
			b.ContextID = uuid.NewV7()
			if mode == "pending_child" {
				entered, resume := make(chan struct{}), make(chan struct{})
				f.svc.deps.beforeAppend = func() { close(entered); <-resume }
				done := make(chan error, 1)
				go func() {
					writer, err := f.svc.BeginWrite(ctx, b)
					if writer != nil {
						writer.Close()
					}
					done <- err
				}()
				<-entered
				_, err := f.svc.CloseScratch(ctx, ownerClosure(task))
				close(resume)
				if !errors.Is(err, ErrTemporaryChildren) {
					t.Fatalf("parent closed while child creation was in flight: %v", err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				return
			}
			writer := mustWriter(t, f, b)
			temporary := writer.Scratch()
			writeTestFile(t, filepath.Join(temporary.Dir, "work.txt"), []byte("private work\n"))
			observation := mustObserve(t, writer)
			if mode == "conflicted" {
				parentWriter := mustWriter(t, f, testWriteBinding(task))
				writeTestFile(t, filepath.Join(task.Dir, "work.txt"), []byte("parent work\n"))
				mustObserve(t, parentWriter)
				result, err := f.svc.MergeBack(ctx, temporary.ID)
				if err != nil || result.Outcome != ledger.MergeBackConflict {
					t.Fatalf("conflicted temporary setup: %+v %v", result, err)
				}
			}
			if mode == "prepared" {
				callCtx, cancel := context.WithCancel(ctx)
				f.svc.deps.afterMergeBackPrepared = cancel
				result, err := f.svc.MergeBack(callCtx, temporary.ID)
				cancel()
				if !errors.Is(err, context.Canceled) || result.Outcome != ledger.MergeBackWriteFailed {
					t.Fatalf("prepared temporary setup: %+v %v", result, err)
				}
				before := f.store.Durable()
				for _, scratch := range []Scratch{temporary, task} {
					if _, err := f.svc.CloseScratch(ctx, ownerClosure(scratch)); !errors.Is(err, ErrMergeBackPending) || f.store.Durable() != before {
						t.Fatalf("prepared scratch closed: %v", err)
					}
				}
				return
			}
			closure := Closure{ScratchID: temporary.ID, Actor: ledger.ActorAgent, ContextID: b.ContextID, Reason: "abandoned"}
			if mode == "dirty" {
				writeTestFile(t, filepath.Join(temporary.Dir, "work.txt"), []byte("unobserved\n"))
				_, err := f.svc.CloseScratch(ctx, closure)
				if !errors.Is(err, ErrUnrepresentedEdits) {
					t.Fatalf("dirty temporary discarded: %v", err)
				}
				return
			}
			if mode == "foreign" {
				closure.ContextID = uuid.NewV7()
				_, err := f.svc.CloseScratch(ctx, closure)
				if !errors.Is(err, ErrNotBound) {
					t.Fatalf("foreign author discarded temporary: %v", err)
				}
				return
			}
			before := f.store.Durable()
			if _, err := f.svc.CloseScratch(ctx, closure); err != nil {
				t.Fatal(err)
			}
			if f.store.Durable() != before+2 {
				t.Fatal("temporary closure omitted its observation unpin")
			}
			if _, err := os.Stat(temporary.Dir); !os.IsNotExist(err) {
				t.Fatalf("temporary directory remains: %v", err)
			}
			if got, err := f.git.readRef(ctx, f.colony, f.p.CommonDir, temporary.Branch, 40); err != nil || got != observation.Commit {
				t.Fatalf("abandonment lost the moved private branch: %s %v", got, err)
			}
			if _, err := f.svc.CloseScratch(ctx, closure); err != nil || f.store.Durable() != before+2 {
				t.Fatalf("removal retry recorded twice: %v", err)
			}
			if mode == "conflicted" {
				if err := os.Remove(filepath.Join(task.Dir, "work.txt")); err != nil {
					t.Fatal(err)
				}
				mustObserve(t, mustWriter(t, f, testWriteBinding(task)))
			}
			if _, err := f.svc.CloseScratch(ctx, ownerClosure(task)); err != nil {
				t.Fatalf("parent remained blocked: %v", err)
			}
		})
	}
}

package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func midTurnGoldenFixture(t testing.TB) (*serviceFixture, []ledger.Commit) {
	t.Helper()
	ctx := context.Background()
	dir := filepath.Join("../../../contract/ledger/testdata/f4/152")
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
	for _, name := range []string{"log", "bodies"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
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
		for _, r := range c.Records {
			if r.Type == ledger.TypeRuntimeAgentRegistered {
				p, err := ledger.DecodeRuntimeAgentRegistered(r.Payload)
				if err != nil {
					t.Fatal(err)
				}
				directories[r.AgentID] = p.Directory
			}
			if r.Type != ledger.TypePrivateRevision {
				continue
			}
			p, err := ledger.DecodePrivateRevision(r.Payload)
			if err != nil {
				t.Fatal(err)
			}
			contextID := ""
			if p.Scope == "context" {
				contextID = r.ContextID.String()
			}
			scope, err := newPrivateScope(root, directories[r.AgentID], contextID, &durability)
			if err != nil {
				t.Fatal(err)
			}
			for _, change := range p.Changes {
				if change.Mode == "clear" {
					continue
				}
				data := readTestFile(t, filepath.Join(dir, "objects", change.SHA256.String()))
				if _, err := scope.publishObject(data); err != nil {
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

func midTurnRestage(t testing.TB, original ledger.Commit, first uint64, mutate func(*ledger.ValidationMidTurnReceipt)) ledger.Commit {
	t.Helper()
	d := draftsOf(original)
	r, err := ledger.DecodeValidationMidTurnReceipt(d[len(d)-1].Payload)
	if err != nil {
		t.Fatal(err)
	}
	mutate(&r)
	r.EffectSequence = int64(first + 1)
	var effect interface {
		Encode() (json.RawMessage, error)
	}
	switch a := r.Submission.Arguments.(type) {
	case ledger.MidTurnRunArguments:
		effect = ledger.ValidationMidTurnRequested(a)
	case ledger.MidTurnCaptureArguments:
		effect = ledger.ValidationMidTurnCaptured(a)
	case ledger.MidTurnStartArguments:
		effect = ledger.ValidationMidTurnCheckStarted(a)
	case ledger.MidTurnFinishArguments:
		effect = ledger.ValidationMidTurnCheckFinished(a)
	case ledger.MidTurnEndArguments:
		effect = ledger.ValidationMidTurnEnded{RunID: a.RunID, ExpectedVersion: r.Submission.ExpectedVersion, Outcome: a.Outcome, Reason: a.Reason, CapturedSequence: a.CapturedSequence, FinishedSequences: a.FinishedSequences, NotRunCheckIDs: a.NotRunCheckIDs, ResourceState: a.ResourceState, ChargedMS: a.ChargedMS, ElapsedNS: a.ElapsedNS}
	}
	if effect == nil {
		t.Fatal("missing effect")
	}
	d[1].Payload, err = effect.Encode()
	if err != nil {
		t.Fatal(err)
	}
	d[1].BodyRefs, err = ledger.MidTurnBodyRefs(effect)
	if err != nil {
		t.Fatal(err)
	}
	if len(d) == 4 {
		d[2].BodyRefs = slices.Clone(d[1].BodyRefs)
	}
	raw, err := r.Submission.Encode()
	if err != nil {
		t.Fatal(err)
	}
	r.SubmissionSHA256 = ledger.Digest(sha256.Sum256(raw))
	d[0].Payload, err = (ledger.Command{CommandID: r.CommandID, SubmissionSHA256: r.SubmissionSHA256}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	d[len(d)-1].Payload, err = r.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for i := range d {
		d[i].OperationID = r.CommandID
	}
	return replayDraftCommit(d, first)
}

func midTurnReplaySnapshot(p projection) map[uuid.UUID]midTurnRun {
	out := map[uuid.UUID]midTurnRun{}
	for id, run := range p.midturn {
		r := run.clone()
		r.request.Checks = slices.Clone(r.request.Checks)
		if r.capture != nil {
			v := *r.capture
			r.capture = &v
		}
		if r.ending != nil {
			v := *r.ending
			v.FinishedSequences = slices.Clone(v.FinishedSequences)
			v.NotRunCheckIDs = slices.Clone(v.NotRunCheckIDs)
			r.ending = &v
		}
		for i, a := range r.attempts {
			if a.start != nil {
				v := *a.start
				r.attempts[i].start = &v
			}
			if a.finish != nil {
				v := *a.finish
				v.Artifacts = slices.Clone(v.Artifacts)
				if v.Attempt != nil {
					nested := *v.Attempt
					nested.RequiredResults = slices.Clone(nested.RequiredResults)
					nested.Artifacts = slices.Clone(nested.Artifacts)
					v.Attempt = &nested
				}
				r.attempts[i].finish = &v
			}
		}
		out[id] = *r
	}
	return out
}

func TestMidTurnLegacyCaptureRecovery(t *testing.T) {
	t.Parallel()
	f, commits := midTurnGoldenFixture(t)
	// Stop the copied ledger at the first capture, before any Prepared record.
	cut := slices.IndexFunc(commits, func(c ledger.Commit) bool {
		return len(c.Records) > 1 && c.Records[1].Type == ledger.TypeValidationMidTurnCaptured
	})
	if cut < 0 {
		t.Fatal("missing captured prefix")
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	segment := filepath.Join(f.root, "log", ledger.SegmentName(1))
	lines := bytes.SplitAfter(readTestFile(t, segment), []byte("\n"))
	writeTestFile(t, segment, bytes.Join(lines[:commits[cut].Last], nil))
	var err error
	f.store, _, err = ledgerstore.Open(f.root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	f.service, _, err = Open(t.Context(), f.store, f.root, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	s := f.service
	s.validation = &validationRuntime{runsRoot: filepath.Join(f.root, "validation", "runs")}
	for id, run := range s.p.midturn {
		if run.capture == nil || run.ending != nil {
			continue
		}
		root := midTurnRoot(s.validation, id)
		// Only the old runner could have opened n before recording a start.
		for _, sub := range []string{"subject", "a12345678/h", "a12345678/n"} {
			if err := os.MkdirAll(filepath.Join(root, sub), 0700); err != nil {
				t.Fatal(err)
			}
		}
		reports, err := s.ReconcileMidTurnChecks(t.Context())
		end := s.p.midturn[id].ending
		if err != nil || end == nil || end.Outcome != "interrupted" || end.ResourceState != "released" || len(end.NotRunCheckIDs) != len(run.request.Checks) || s.validation.midTurnPending != 0 {
			t.Fatalf("legacy pre-start recovery: ending=%+v reports=%+v err=%v", end, reports, err)
		}
		if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("legacy capture retained: %v", err)
		}
		return
	}
	t.Fatal("no unfinished capture")
}

func TestMidTurnFrozenReplay(t *testing.T) {
	t.Parallel()
	f, commits := midTurnGoldenFixture(t)
	var err error
	f.service, _, err = Open(context.Background(), f.store, f.root, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.service.p.midturn) != 6 || len(f.service.p.validation.definitions) != 2 || len(f.service.p.loopTools) != 0 || f.service.p.through != commits[len(commits)-1].Last {
		t.Fatalf("incomplete projection: runs=%d definitions=%d tools=%d through=%d", len(f.service.p.midturn), len(f.service.p.validation.definitions), len(f.service.p.loopTools), f.service.p.through)
	}
	for _, run := range f.service.p.midturn {
		if run.ending == nil {
			t.Fatalf("run %s did not end", run.request.RunID)
		}
	}
	t.Logf("runs=6 ended=6 definitions=2 live_tools=0 through=%d", f.service.p.through)
	firstRequest, firstCapture, firstEnd, secondRequest, firstPass := -1, -1, -1, -1, -1
	for i, c := range commits {
		g, err := decodeMidTurnFamily(draftsOf(c), c.First)
		if err != nil {
			t.Fatal(err)
		}
		if g == nil {
			continue
		}
		switch p := g.effect.(type) {
		case ledger.ValidationMidTurnRequested:
			if firstRequest < 0 {
				firstRequest = i
			}
			if p.RunOrdinal == 2 && secondRequest < 0 {
				secondRequest = i
			}
		case ledger.ValidationMidTurnCaptured:
			if firstCapture < 0 {
				firstCapture = i
			}
		case ledger.ValidationMidTurnEnded:
			if firstEnd < 0 {
				firstEnd = i
			}
		case ledger.ValidationMidTurnCheckFinished:
			if p.Attempt != nil && p.Attempt.Outcome == "passed" && firstPass < 0 {
				firstPass = i
			}
		}
	}
	if firstRequest < 0 || firstCapture < 0 || firstEnd < 0 || secondRequest < 0 || firstPass < 0 {
		t.Fatal("missing rejection prefixes")
	}
	for _, row := range []struct {
		name          string
		prefix, group int
		mutate        func(*ledger.ValidationMidTurnReceipt)
	}{
		{"request digest differs from tool", firstRequest, firstRequest, func(r *ledger.ValidationMidTurnReceipt) {
			a := r.Submission.Arguments.(ledger.MidTurnRunArguments)
			a.RequestSHA256 = ledger.Digest(sha256.Sum256([]byte("different normalized request")))
			r.Submission.Arguments = a
		}},
		{"second request", firstRequest + 1, firstRequest, func(*ledger.ValidationMidTurnReceipt) {}},
		{"second ending", firstEnd + 1, firstEnd, func(r *ledger.ValidationMidTurnReceipt) {
			r.CommandID = uuid.MustParse("019a1520-0000-7000-8000-00000000ff01")
			r.Submission.ExpectedVersion++
		}},
		{"spent omits earlier charge", secondRequest, secondRequest, func(r *ledger.ValidationMidTurnReceipt) {
			a := r.Submission.Arguments.(ledger.MidTurnRunArguments)
			a.SpentMS = 0
			r.Submission.Arguments = a
		}},
		{"passed without native proof", firstPass, firstPass, func(r *ledger.ValidationMidTurnReceipt) {
			a := r.Submission.Arguments.(ledger.MidTurnFinishArguments)
			a.NativeState, a.NativeRootID, a.NativeRunID, a.Artifacts = "not_started", uuid.UUID{}, uuid.UUID{}, []ledger.ValidationArtifact{}
			r.Submission.Arguments = a
		}},
		{"capture under source zero promise", firstRequest + 1, firstCapture, func(*ledger.ValidationMidTurnReceipt) {}},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s := &Service{store: f.store, p: newProjection(), history: newHistoryIndex()}
			defer s.history.close()
			for _, c := range commits[:row.prefix] {
				if _, err := s.acceptCommitLocked(context.Background(), c, nil); err != nil {
					t.Fatal(err)
				}
			}
			before, through := midTurnReplaySnapshot(s.p), s.p.through
			bad := midTurnRestage(t, commits[row.group], through+1, row.mutate)
			if _, err := decodeMidTurnFamily(draftsOf(bad), bad.First); err != nil {
				t.Fatalf("row is not a valid isolated group: %v", err)
			}
			_, install, err := s.stageCommitLocked(context.Background(), nil, bad, nil)
			if !errors.Is(err, ErrInconsistent) || install != nil || s.p.through != through || !reflect.DeepEqual(before, midTurnReplaySnapshot(s.p)) {
				t.Fatalf("invalid transition installed or changed projection: %v", err)
			}
		})
	}
}

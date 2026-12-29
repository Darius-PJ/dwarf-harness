package inspection

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type savedStore struct {
	colony  uuid.UUID
	dir     string
	through uint64
}

func (s savedStore) Colony() uuid.UUID { return s.colony }
func (s savedStore) Durable() uint64   { return s.through }
func (s savedStore) LogDir() string    { return s.dir }
func savedChapter(t *testing.T, name string, through uint64) savedStore {
	t.Helper()
	return savedStore{uuid.MustParse("019a1700-0000-7000-8000-000000000001"), filepath.Join("..", "..", "..", "contract", "ledger", "testdata", filepath.FromSlash(name), "log"), through}
}
func timeline(t *testing.T, store Store, selection launcher.InspectTimeline, diagnostic bool, veto Veto, rows int) []launcher.TimelineRow {
	t.Helper()
	query, err := NewTimeline(store, selection, diagnostic, veto)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := query.Close(); err != nil {
			t.Error(err)
		}
	})
	query.limits.rows = rows
	var all []launcher.TimelineRow
	for {
		page, err := query.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Rows) > rows || page.ThroughSequence != int64(store.Durable()) {
			t.Fatalf("page bounds: %+v", page)
		}
		all = append(all, page.Rows...)
		if !page.Next {
			return all
		}
	}
}
func firstRows(rows []launcher.TimelineRow) map[int64]launcher.TimelineRow {
	out := make(map[int64]launcher.TimelineRow)
	for _, row := range rows {
		if row.Subrow == 0 {
			out[row.Sequence] = row
		}
	}
	return out
}
func testID(suffix string) uuid.UUID            { return uuid.MustParse("0199c000-0000-7000-8000-" + suffix) }
func cleanVeto(ContentClass, []byte) VetoResult { return Clean }

func TestTimelineSavedChapters(t *testing.T) {
	t.Parallel()
	// No single frozen chapter has the owner landings and turn/tool runs.
	// Exercise both unchanged chapters through real Readers, with two-row
	// pages cutting the 128-131 and 81-84 multi-record commits.
	for _, chapter := range []struct {
		name   string
		height uint64
	}{{"f4/152", 378}, {"f2/20", 106}} {
		t.Run(chapter.name, func(t *testing.T) {
			store := savedChapter(t, chapter.name, chapter.height)
			rows := timeline(t, store, launcher.InspectTimeline{}, false, nil, 2)
			var sequences []int64
			for _, row := range rows {
				if row.Subrow == 0 {
					sequences = append(sequences, row.Sequence)
				}
			}
			want := make([]int64, chapter.height)
			for i := range want {
				want[i] = int64(i + 1)
			}
			if !reflect.DeepEqual(sequences, want) {
				t.Fatalf("source order/siblings: %v", sequences)
			}
			bySequence := firstRows(rows)
			if chapter.name == "f4/152" {
				for _, seq := range []int64{71, 77, 123, 129, 136, 140, 143, 150, 154, 157, 247, 286, 298, 302} {
					row := bySequence[seq]
					if row.ContextID != testID("0000000000d2") || row.TurnID != uuid.MustParse("019a1300-0000-7000-8000-000000000421") {
						t.Fatalf("first turn provenance at %d: %+v", seq, row)
					}
				}
				for _, seq := range []int64{308, 311, 338, 344, 358, 361, 364, 370, 374} {
					if row := bySequence[seq]; row.ContextID != testID("0000000000d2") || row.TurnID != uuid.MustParse("019a1520-0000-7000-8000-00000000c001") {
						t.Fatalf("second turn provenance at %d: %+v", seq, row)
					}
				}
				for _, seq := range []int64{305, 377} {
					if row := bySequence[seq]; row.Status != "terminal" || row.Join != "" {
						t.Fatalf("terminal continuation lost its recorded turn at %d: %+v", seq, row)
					}
				}
				for _, seq := range []int64{129, 143, 150, 154, 247, 286, 358} {
					if bySequence[seq].Purpose != "mid_turn" {
						t.Fatalf("mid-turn mistaken for landing: %+v", bySequence[seq])
					}
				}
			} else {
				for _, seq := range []int64{27, 30, 51, 54, 57, 81, 82, 92, 98, 105} {
					if row := bySequence[seq]; row.TurnID != (uuid.UUID{}) {
						t.Fatalf("invented owner turn at %d: %+v", seq, row)
					}
				}
				if row := bySequence[54]; row.AgentID != testID("0000000000a1") || row.ContextID != testID("0000000000d2") {
					t.Fatalf("owner receipt provenance: %+v", row)
				}
				if row := bySequence[74]; row.Status != "sealed" || row.CheckName != "" || row.Output != nil {
					t.Fatalf("unreleased generation disclosed: %+v", row)
				}
			}
		})
	}
}

func TestTimelineCheckMetadataAndVisibility(t *testing.T) {
	t.Parallel()
	ordinary := timeline(t, savedChapter(t, "f4/152", 378), launcher.InspectTimeline{}, false, nil, 32)
	var tests []string
	var artifacts []string
	for _, row := range ordinary {
		if row.Sequence != 143 {
			continue
		}
		if row.CheckName != "unit" {
			t.Fatalf("failing mid-turn check: %+v", row)
		}
		if row.TestName != "" {
			tests = append(tests, row.TestName)
		}
		if row.Output != nil {
			artifacts = append(artifacts, fmt.Sprintf("%s:%d:%s", row.Output.Artifact, row.Output.Bytes, row.Output.Availability))
		}
	}
	if !reflect.DeepEqual(tests, []string{"TestUnit"}) || !reflect.DeepEqual(artifacts, []string{"diagnostic:44:recorded", "events:44:recorded", "stderr:44:recorded", "stdout:44:recorded"}) {
		t.Fatalf("failed check metadata: tests=%v artifacts=%v", tests, artifacts)
	}
	landing := timeline(t, savedChapter(t, "f2/20", 106), launcher.InspectTimeline{}, true, cleanVeto, 32)
	var failures []string
	for _, row := range landing {
		if row.Sequence == 81 && row.TestName != "" {
			failures = append(failures, row.CheckName+":"+row.TestName)
			if row.Output != nil && row.Output.SourceSequence != 74 {
				t.Fatal("invented output source", row)
			}
		}
	}
	if !reflect.DeepEqual(failures, []string{"unit:TestUnit"}) {
		t.Fatalf("failed landing lost linked check: %v", failures)
	}
	canonical := timeline(t, savedChapter(t, "f4/17", 394), launcher.InspectTimeline{}, false, nil, 32)
	var released []launcher.TimelineRow
	for _, row := range canonical {
		if row.Sequence == 345 {
			released = append(released, row)
		}
		if row.Sequence == 331 && (row.Status != "sealed" || row.TestName != "" || row.Output != nil) {
			t.Fatalf("obsolete result disclosed: %+v", row)
		}
	}
	if len(released) < 2 || released[1].AttemptID == (uuid.UUID{}) || released[1].SourceSequence == 0 || released[1].Visibility != "released" {
		t.Fatalf("release lost prior source references: %+v", released)
	}
}

func TestTimelineTimeWindowAndScanContinuation(t *testing.T) {
	t.Parallel()
	store := savedChapter(t, "f2/20", 106)
	from, until := int64(1793000826000000000), int64(1793000827000000000)
	query, err := NewTimeline(store, launcher.InspectTimeline{From: &from, Until: &until}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer query.Close()
	query.limits.commits, query.limits.bytes = 1, 1
	var seqs []int64
	pending := 0
	for {
		page, err := query.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if page.ScanPending {
			pending++
		}
		for _, row := range page.Rows {
			if row.Subrow == 0 {
				seqs = append(seqs, row.Sequence)
			}
		}
		if !page.Next {
			break
		}
	}
	if pending == 0 || !reflect.DeepEqual(seqs, []int64{81, 82, 83, 84}) {
		t.Fatalf("window/commit continuation: pending=%d sequences=%v", pending, seqs)
	}

	// One displayed registration has two semantic parts. Cross that split
	// and the counted gaps above, between and below displayed sources.
	var registration, bookkeeping ledger.Draft
	for _, record := range chapterRecords(t, store) {
		switch record.Type {
		case ledger.TypeWorkspaceRegistered:
			registration = record.Draft
		case ledger.TypeCommand:
			bookkeeping = record.Draft
		}
	}
	agent := uuid.NewV7()
	registration.AgentID, bookkeeping.AgentID = agent, agent
	opaque := ledger.Draft{Actor: ledger.ActorCore, Type: "future.notice", TypeVersion: 7, AgentID: agent, Payload: json.RawMessage(`{"private":"not a notice"}`)}
	other := opaque
	other.AgentID = uuid.NewV7()
	s := savedStore{colony: uuid.NewV7(), dir: t.TempDir()}
	chain := ledger.Genesis()
	appendHistory := func(at int64, drafts ...ledger.Draft) {
		t.Helper()
		raw, next, err := ledger.EncodeCommit(chain, ledger.CommitHeader{ColonyID: s.colony, CommitID: uuid.NewV7(), EventTimeNS: at}, drafts)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(filepath.Join(s.dir, ledger.SegmentName(1)), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := f.Write(raw)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			t.Fatal(err)
		}
		s.through, chain = next.Seq, next
	}
	// Commit times cannot regress. Equal timestamps must not reorder or
	// collapse the distinct keys on the two sides of the gap.
	appendHistory(100, bookkeeping, registration, bookkeeping)
	appendHistory(100, bookkeeping, opaque, other)
	appendHistory(200, bookkeeping)
	recent, err := NewTimeline(&s, launcher.InspectTimeline{View: "plain", AgentID: agent}, true, cleanVeto)
	if err != nil {
		t.Fatal(err)
	}
	defer recent.Close()
	recent.limits.rows, recent.limits.commits = 1, 1
	var got []string
	for {
		page, err := recent.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if page.ThroughSequence != 7 || page.QueryID != recent.ID() || page.View != "plain" || page.Mode != "diagnostic" {
			t.Fatalf("changed query: %+v", page)
		}
		if page.ScanPending {
			if !page.Next || page.Counted != 0 || len(page.Rows) != 0 {
				t.Fatalf("premature disclosure: %+v", page)
			}
			continue
		}
		if len(page.Rows) != 1 {
			t.Fatalf("missing candidate: %+v", page)
		}
		r := page.Rows[0]
		if r.WorkspacePath != "" || r.AgentID != agent {
			t.Fatalf("unexpected disclosure: %+v", r)
		}
		var notice string
		if r.Facts != nil {
			notice = r.Facts.Notice
		}
		got = append(got, fmt.Sprintf("%d:%s:%d", r.Sequence, notice, page.Counted))
		if len(got) == 1 {
			appendHistory(300, opaque)
		}
		if !page.Next {
			break
		}
	}
	if !reflect.DeepEqual(got, []string{"5:unsupported:1", "2:withheld:2", "2::1"}) {
		t.Fatalf("semantic cursor or gaps: %v", got)
	}
	from, until = 200, 300
	only, err := NewTimeline(s, launcher.InspectTimeline{View: "plain", From: &from, Until: &until}, false, cleanVeto)
	if err != nil {
		t.Fatal(err)
	}
	defer only.Close()
	page, err := only.Next(context.Background())
	if err != nil || page.Next || page.Counted != 1 || len(page.Rows) != 0 {
		t.Fatalf("bookkeeping-only range: %+v %v", page, err)
	}
	all := timeline(t, s, launcher.InspectTimeline{View: "details"}, false, nil, 3)
	var order []int64
	for _, r := range all {
		order = append(order, r.Sequence)
	}
	if !reflect.DeepEqual(order, []int64{8, 7, 6, 5, 4, 3, 2, 1}) {
		t.Fatalf("technical order: %v", order)
	}
}

func TestTimelineResultsAndOpenHolds(t *testing.T) {
	t.Parallel()
	// Compare the page made from two owner-bound command pairs. Both
	// tools succeeded, but one exit left a file's fate unknown.
	q, err := NewTimeline(savedChapter(t, "f2/20", 106), launcher.InspectTimeline{View: "plain"}, false, cleanVeto)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	for _, seq := range []int64{10, 20} {
		tool := uuid.NewV7()
		n := launcher.CommandNotice{Sequence: uint64(seq - 1), ToolID: tool, Outcome: "exited", ExitCode: new(int64), HasResults: true, Closure: "closed", Cleanup: "removed"}
		if seq == 20 {
			n.Unknown = 1
		}
		end := launcher.TimelineRow{Sequence: seq, SourceSequence: seq - 1, Kind: ledger.TypeRuntimeCommandEnded, Status: "exited", ToolID: tool, Command: &n}
		report := launcher.TimelineRow{Sequence: seq + 1, Kind: ledger.TypeRuntimeToolResult, Operation: "command.run", Status: "ok", ToolID: tool, Command: &n}
		call := openCall{ordinaryEnd: q.ordinaryCommandEnd(end)}
		q.retainPlain(end, false)
		q.retainPlain(report, call.repeatsEnd(report))
	}
	p, err := q.finishRecent(launcher.InspectionPage{View: "plain"})
	if err != nil || p.Counted != 1 || len(p.Rows) != 3 || p.Rows[0].Sequence != 21 || p.Rows[1].Sequence != 20 || p.Rows[2].Sequence != 10 {
		t.Fatalf("lost an unknown effect or repeated a normal end: %+v %v", p, err)
	}

	// End the read first after dispatch, then after the unknown result.
	// A one-row cursor must not lose the preceding charge or report the
	// same hold again after the result has taken over.
	store := savedChapter(t, "f3/14", 174)
	store.colony = uuid.MustParse("019a1300-0000-7000-8000-000000000001")
	from := int64(1792972744000000000)
	view := launcher.InspectTimeline{View: "plain", From: &from}
	before := timeline(t, store, view, false, cleanVeto, 1)
	store.through = 177
	after := timeline(t, store, view, false, cleanVeto, 1)
	// The unknown receipt is also a safety row, not a successful receipt.
	if len(before) != 2 || len(after) != 3 || before[1].Sequence != 167 || after[2].Sequence != 167 ||
		before[0].Sequence != 170 || before[0].Status != "reserved" || after[1].Sequence != 176 || after[1].Status != "unknown" ||
		after[0].Sequence != 177 || after[0].Status != "unknown" || before[0].AttemptID != after[1].AttemptID {
		t.Fatalf("hold not preserved across restart: before=%+v after=%+v", before, after)
	}
}

func TestTimelineServiceCause(t *testing.T) {
	t.Parallel()
	// One turn, two observations: a provider failure and a refused
	// command. Looking up either writer or just the turn is wrong.
	store := savedChapter(t, "f3/91", 145)
	store.colony = uuid.MustParse("019a9100-0000-7000-8000-000000000100")
	from := int64(1792886379000000000)
	rows := firstRows(timeline(t, store, launcher.InspectTimeline{View: "plain", From: &from}, false, cleanVeto, 2))
	paid, refused := rows[134], rows[144]
	for _, event := range []struct {
		row     launcher.TimelineRow
		subject launcher.InspectCause
		code    string
	}{
		{paid, launcher.InspectCause{Kind: "paid", ID: paid.AttemptID}, "overloaded"},
		{refused, launcher.InspectCause{Kind: "command", ID: refused.OperationID}, "process_unconfirmed"},
	} {
		if event.row.ObservationID == (uuid.UUID{}) || event.row.ObservationID == event.subject.ID {
			t.Fatalf("lost observation identity: %+v", event.row)
		}
		found := false
		for _, cause := range causeRows(t, store, event.subject, nil) {
			if cause.Sequence == event.row.Sequence && cause.Cause != nil && cause.Cause.Code == event.code {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing recorded service cause %s for %+v", event.code, event.row)
		}
	}
}

func TestTimelineGuardAndNoEffects(t *testing.T) {
	t.Parallel()
	source := savedChapter(t, "f4/152", 378)
	root := t.TempDir()
	log := filepath.Join(root, "log")
	if err := os.Mkdir(log, 0700); err != nil {
		t.Fatal(err)
	}
	name := ledger.SegmentName(1)
	data, err := os.ReadFile(filepath.Join(source.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(log, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	// Deliberately absent body/object trees: metadata must not touch either.
	store := savedStore{source.colony, log, source.through}
	before := sha256.Sum256(data)
	query, err := NewTimeline(store, launcher.InspectTimeline{}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := query.Close(); err != nil {
			t.Error(err)
		}
	})
	query.limits.joins = 1
	for {
		page, e := query.Next(context.Background())
		if e != nil {
			err = e
			break
		}
		if !page.Next {
			t.Fatal("join bound did not refuse")
		}
	}
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "inspection_range_too_large" {
		t.Fatalf("bounded joins: %v", err)
	}
	if err = query.Close(); err != nil {
		t.Fatal(err)
	}
	_ = timeline(t, store, launcher.InspectTimeline{}, false, nil, 32)
	after, err := os.ReadFile(filepath.Join(log, name))
	if err != nil || sha256.Sum256(after) != before || store.Durable() != 378 {
		t.Fatal("inspection changed saved colony", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "log" {
		t.Fatal("inspection created private/body state", err)
	}
	// A source error is not a successful empty page or the end of history.
	store.through++
	query, err = NewTimeline(store, launcher.InspectTimeline{}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for {
		page, e := query.Next(context.Background())
		if e != nil {
			var f *Failure
			if !errors.As(e, &f) || f.Code != "inspection_read_failed" {
				t.Fatal(e)
			}
			break
		}
		if !page.Next {
			t.Fatal("source truncation reported as end")
		}
	}
	if err = query.Close(); err != nil {
		t.Fatal(err)
	}
	after, err = os.ReadFile(filepath.Join(log, name))
	if err != nil || sha256.Sum256(after) != before {
		t.Fatal("source error changed evidence", err)
	}
}

func TestTimelineDiagnosticVeto(t *testing.T) {
	t.Parallel()
	// The guard is lost after a sealed attempt passed the initial veto,
	// but before the scan can release its pending page.
	from := int64(1793000824000000000)
	q, err := NewTimeline(savedChapter(t, "f2/20", 106), launcher.InspectTimeline{View: "details", From: &from, Until: new(from + 1)}, true, cleanVeto)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	q.limits.commits = 1
	var guarded []launcher.TimelineRow
	for {
		page, err := q.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if page.ScanPending && q.reader.Cursor() >= 74 {
			q.veto = nil
		}
		for _, r := range page.Rows {
			if r.Sequence == 74 {
				guarded = append(guarded, r)
			}
		}
		if !page.Next {
			break
		}
	}
	if len(guarded) != 1 || guarded[0].Status != "sealed" || guarded[0].Withheld != "credential_guard_unavailable" ||
		guarded[0].AttemptID != (uuid.UUID{}) || guarded[0].SourceSequence != 0 || guarded[0].Output != nil {
		t.Fatalf("guard lost during scan: %+v", guarded)
	}

	source := savedChapter(t, "f4/17", 394)
	clean := timeline(t, source, launcher.InspectTimeline{}, true, cleanVeto, 32)
	for _, row := range []struct {
		name       string
		diagnostic bool
		veto       Veto
		withheld   string
		reveal     bool
	}{
		{"ordinary", false, cleanVeto, "withheld_local_content", false},
		{"clean", true, cleanVeto, "", true},
		{"match", true, func(ContentClass, []byte) VetoResult { return Match }, "content_withheld", false},
		{"unavailable", true, nil, "credential_guard_unavailable", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			all := timeline(t, source, launcher.InspectTimeline{}, row.diagnostic, row.veto, 32)
			var paths []launcher.TimelineRow
			for _, r := range all {
				if r.Kind == ledger.TypeWorkspaceRegistered && ((r.WorkspacePath != "") != row.reveal || r.Withheld != row.withheld) {
					t.Fatalf("workspace directory bypassed veto: %+v", r)
				}
				if r.Sequence == 93 && r.Subrow != 0 {
					paths = append(paths, r)
				}
			}
			if len(paths) == 0 {
				t.Fatal("missing changed-path result")
			}
			for _, r := range paths {
				if (r.ChangedPath != "") != row.reveal || r.Withheld != row.withheld {
					t.Fatalf("veto result: %+v", r)
				}
			}
			if !row.reveal {
				raw, _ := json.Marshal(all)
				for _, r := range clean {
					for _, path := range []string{r.ChangedPath, r.WorkspacePath} {
						if path != "" && strings.Contains(string(raw), path) {
							t.Fatal("veto leaked a path")
						}
					}
				}
			}
		})
	}
}

func TestTimelineFixedHeightAndSourceFailures(t *testing.T) {
	t.Parallel()
	colony := uuid.NewV7()
	root := t.TempDir()
	path := filepath.Join(root, ledger.SegmentName(1))
	chain := ledger.Genesis()
	appendCommit := func(drafts ...ledger.Draft) {
		t.Helper()
		raw, next, err := ledger.EncodeCommit(chain, ledger.CommitHeader{ColonyID: colony, CommitID: uuid.NewV7(), EventTimeNS: int64(chain.Seq) + 1}, drafts)
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := file.Write(raw)
		if err = errors.Join(writeErr, file.Close()); err != nil {
			t.Fatal(err)
		}
		chain = next
	}
	opaque := ledger.Draft{Type: "runtime.setup_applied", TypeVersion: 999, Actor: ledger.ActorCore, Payload: json.RawMessage(`{"unknown":"opaque-local-sentinel"}`)}
	appendCommit(opaque, opaque)
	store := savedStore{colony, root, 2}
	query, err := NewTimeline(store, launcher.InspectTimeline{}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer query.Close()
	query.limits.rows = 1
	page, err := query.Next(context.Background())
	if err != nil || len(page.Rows) != 1 || page.Rows[0].Sequence != 1 {
		t.Fatalf("first page: %+v %v", page, err)
	}
	appendCommit(opaque)
	page, err = query.Next(context.Background())
	if err != nil || page.Next || page.ThroughSequence != 2 || len(page.Rows) != 1 || page.Rows[0].Sequence != 2 || page.Rows[0].Kind != opaque.Type {
		t.Fatalf("fixed height/mid-commit resume: %+v %v", page, err)
	}
	store.through = 3
	if rows := timeline(t, store, launcher.InspectTimeline{}, false, nil, 32); len(rows) != 3 {
		t.Fatal("fresh query missed later commit", rows)
	}
	// An unknown consumed version fails, while the setup version above is
	// deliberately opaque and does not acquire a second decoder.
	unsupported := opaque
	unsupported.Type = ledger.TypeRuntimeToolResult
	appendCommit(unsupported)
	store.through = 4
	query, err = NewTimeline(store, launcher.InspectTimeline{}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer query.Close()
	_, err = query.Next(context.Background())
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "inspection_unsupported_version" {
		t.Fatalf("consumed version: %v", err)
	}
}

func TestTimelineExactAndMissingJoins(t *testing.T) {
	t.Parallel()
	records := chapterRecords(t, savedChapter(t, "f4/152", 378))
	start, result := records[122].Draft, records[156].Draft
	for _, row := range []struct {
		name   string
		drafts []ledger.Draft
		cause  string
	}{
		{"missing", []ledger.Draft{result}, ""},
		{"contradictory", []ledger.Draft{start, result}, "inspection_inconsistent"},
	} {
		t.Run(row.name, func(t *testing.T) {
			colony := uuid.NewV7()
			dir := t.TempDir()
			raw, chain, err := ledger.EncodeCommit(ledger.Genesis(), ledger.CommitHeader{ColonyID: colony, CommitID: uuid.NewV7(), EventTimeNS: 1}, row.drafts)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, ledger.SegmentName(1)), raw, 0600); err != nil {
				t.Fatal(err)
			}
			query, err := NewTimeline(savedStore{colony, dir, chain.Seq}, launcher.InspectTimeline{}, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer query.Close()
			page, err := query.Next(context.Background())
			if row.cause != "" {
				var f *Failure
				if !errors.As(err, &f) || f.Code != row.cause {
					t.Fatalf("contradictory named start: %v", err)
				}
				return
			}
			if err != nil || len(page.Rows) != 1 || page.Rows[0].Status != "record_unavailable" || page.Rows[0].Join != "tool" {
				t.Fatalf("missing named start: %+v %v", page, err)
			}
		})
	}
}

func TestTimelineReleasedLandingAndMixedAttempt(t *testing.T) {
	t.Parallel()
	records := chapterRecords(t, savedChapter(t, "f2/20", 106))
	// A predecessor can fail outside the selection. The selected failure
	// must still identify this landing separately from the blocking one.
	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		p, err := ledger.DecodePromotionAdmitted(records[53].Payload)
		if err != nil {
			t.Fatal(err)
		}
		blocking := uuid.NewV7()
		failure := records[80].Draft
		failure.Payload, err = (ledger.PromotionFailed{RequestID: p.RequestID, Outcome: ledger.FailedDependencyFailed, FailedRequestID: blocking}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		s := savedStore{colony: uuid.NewV7(), dir: t.TempDir()}
		var drafts []ledger.Draft
		for _, r := range records[:56] {
			drafts = append(drafts, r.Draft)
		}
		prefix, chain, err := ledger.EncodeCommit(ledger.Genesis(), ledger.CommitHeader{ColonyID: s.colony, CommitID: uuid.NewV7(), EventTimeNS: 1}, drafts)
		if err != nil {
			t.Fatal(err)
		}
		end, chain, err := ledger.EncodeCommit(chain, ledger.CommitHeader{ColonyID: s.colony, CommitID: uuid.NewV7(), EventTimeNS: 2}, []ledger.Draft{failure})
		if err != nil {
			t.Fatal(err)
		}
		s.through = chain.Seq
		if err := os.WriteFile(filepath.Join(s.dir, ledger.SegmentName(1)), append(prefix, end...), 0600); err != nil {
			t.Fatal(err)
		}
		from := int64(2)
		rows := timeline(t, s, launcher.InspectTimeline{From: &from, View: "plain"}, false, cleanVeto, 1)
		if len(rows) != 1 || rows[0].RequestID != p.RequestID || rows[0].Facts == nil || rows[0].Facts.FailedRequestID != blocking {
			t.Fatalf("wrong blocked landing: %+v", rows)
		}
	})
	finished, err := ledger.DecodeValidationAttemptFinished(records[73].Payload)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := ledger.DecodeValidationAttemptQueued(records[63].Payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, mixed := range []bool{false, true} {
		name := "released"
		if mixed {
			name = "unreleased_sibling"
		}
		t.Run(name, func(t *testing.T) {
			var drafts []ledger.Draft
			for _, record := range records[:77] {
				drafts = append(drafts, record.Draft)
			}
			if mixed {
				second := uuid.NewV7()
				q, f := queued, finished
				q.AttemptID, f.AttemptID = second, second
				qraw, e := q.Encode()
				if e != nil {
					t.Fatal(e)
				}
				fraw, e := f.Encode()
				if e != nil {
					t.Fatal(e)
				}
				qdraft, fdraft := records[63].Draft, records[73].Draft
				qdraft.Payload, fdraft.Payload = qraw, fraw
				drafts = append(drafts, qdraft, fdraft)
			}
			// Core records request_ended and its pin releases before deciding
			// visibility; the landing remains open for that decision.
			for _, record := range records[77:80] {
				drafts = append(drafts, record.Draft)
			}
			// A required sibling never launched. Its sole result is the
			// request ending, still sealed when written.
			var endedAt int64
			for i := range drafts {
				d := &drafts[i]
				switch d.Type {
				case ledger.TypeValidationRequested:
					p, err := ledger.DecodeValidationRequested(d.Payload)
					if err != nil {
						t.Fatal(err)
					}
					if p.ValidationID == finished.ValidationID {
						sibling := p.RequiredChecks[0]
						sibling.CheckID, sibling.DefinitionID = "integration", uuid.NewV7()
						p.RequiredChecks = append(p.RequiredChecks, sibling)
						d.Payload, err = p.Encode()
						if err != nil {
							t.Fatal(err)
						}
					}
				case ledger.TypeValidationRequestEnded:
					p, err := ledger.DecodeValidationRequestEnded(d.Payload)
					if err != nil {
						t.Fatal(err)
					}
					if p.ValidationID == finished.ValidationID {
						p.NotLaunchedCheckIDs = []string{"integration"}
						endedAt = int64(i + 1)
						d.Payload, err = p.Encode()
						if err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			release := ledger.ValidationVisibilityChanged{ValidationID: finished.ValidationID, AttemptIDs: []uuid.UUID{finished.AttemptID}, ExpectedVersion: 1, State: "released", AuthorizationSHA256: ledger.Digest(sha256.Sum256([]byte("recorded owner release")))}
			payload, e := release.Encode()
			if e != nil {
				t.Fatal(e)
			}
			releaseDraft := records[73].Draft
			releaseDraft.Type, releaseDraft.Payload = ledger.TypeValidationVisibilityChanged, payload
			drafts = append(drafts, releaseDraft)
			offset := int64(len(drafts) - 80)
			for _, record := range records[80:84] {
				drafts = append(drafts, record.Draft)
			}
			landingEnd := int64(len(drafts))
			if !mixed {
				for _, state := range []string{"released", "audit_only_obsolete"} {
					release.State = state
					late := releaseDraft
					late.Payload, e = release.Encode()
					if e != nil {
						t.Fatal(e)
					}
					drafts = append(drafts, late)
				}
			}
			colony := uuid.NewV7()
			dir := t.TempDir()
			raw, chain, e := ledger.EncodeCommit(ledger.Genesis(), ledger.CommitHeader{ColonyID: colony, CommitID: uuid.NewV7(), EventTimeNS: 1}, drafts)
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(filepath.Join(dir, ledger.SegmentName(1)), raw, 0600); e != nil {
				t.Fatal(e)
			}
			for _, view := range []string{"", "plain", "details"} {
				rows := timeline(t, savedStore{colony, dir, chain.Seq}, launcher.InspectTimeline{View: view}, false, cleanVeto, 32)
				failingTest, coarse, releaseReference, legacy := false, false, false, false
				unlaunched := 0
				for _, row := range rows {
					if row.Sequence > landingEnd && (row.Status != "visibility_changed" || row.Join != "" || row.SourceSequence != 0) {
						t.Fatalf("late visibility made a false missing-history claim: %+v", row)
					}
					if row.Visibility == "sealed" && (row.Facts != nil || row.AttemptID != (uuid.UUID{}) || row.Output != nil || row.TestName != "" || row.SourceSequence != 0 || row.Execution != nil) {
						t.Fatalf("sealed detail escaped in %q: %+v", view, row)
					}
					if row.CheckName == "integration" {
						if row.Sequence != 81+offset || row.SourceSequence != endedAt || row.Status != "not_launched" || row.Execution != nil || row.AttemptID != (uuid.UUID{}) {
							t.Fatalf("unlaunched sibling misattributed in %q: %+v", view, row)
						}
						unlaunched++
					}
					if row.Sequence == 74 && row.Status != "sealed" {
						t.Fatalf("release back-filled earlier attempt: %+v", row)
					}
					if row.Sequence == 80+offset && row.SourceSequence == 74 {
						releaseReference = true
					}
					if row.Sequence == 81+offset {
						failingTest = failingTest || row.CheckName == "unit" && row.TestName == "TestUnit"
						legacy = legacy || row.Execution != nil && row.Execution.Sandbox == "" && row.Execution.HostBuild == "" && row.SourceSequence == 74
						coarse = coarse || row.Status == "sealed"
					}
				}
				if mixed && unlaunched != 0 || !mixed && unlaunched != 1 {
					t.Fatalf("mixed=%t view=%q unlaunched siblings=%d", mixed, view, unlaunched)
				}
				if !releaseReference || failingTest == mixed || coarse != mixed || legacy == mixed {
					t.Fatalf("mixed=%v failing_test=%v coarse=%v release_reference=%v", mixed, failingTest, coarse, releaseReference)
				}
			}
			end, err := ledger.DecodePromotionFailed(records[80].Payload)
			if err != nil {
				t.Fatal(err)
			}
			causes := causeRows(t, savedStore{colony, dir, chain.Seq}, launcher.InspectCause{Kind: "landing", ID: end.RequestID}, nil)
			found := false
			for _, row := range causes {
				if row.Execution != nil {
					found = true
					if row.Sequence != 74 || row.AttemptID != finished.AttemptID || row.Execution.DiagnosticSequence != 74 {
						t.Fatalf("cause targeted something other than the failing check: %+v", row)
					}
				}
			}
			if found == mixed {
				t.Fatalf("cause disclosure disagrees with timeline: %+v", causes)
			}
		})
	}
}

func TestTimelineContextAgentSelection(t *testing.T) {
	t.Parallel()
	records := chapterRecords(t, savedChapter(t, "f4/17", 394))
	var registration ledger.Draft
	for _, record := range records {
		if record.Type == ledger.TypeRuntimeContextCreated {
			registration = record.Draft
			break
		}
	}
	if registration.Type == "" {
		t.Fatal("fixture has no context registration")
	}
	agentA, contextA := registration.AgentID, registration.ContextID
	agentB, contextB, unknownContext := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	other := registration
	other.AgentID, other.ExecutionSessionID, other.ContextID = agentB, uuid.NewV7(), contextB
	change := records[92].Draft
	observation, err := ledger.DecodeScratchChanged(change.Payload)
	if err != nil {
		t.Fatal(err)
	}
	changed := func(contextID uuid.UUID) ledger.Draft {
		t.Helper()
		p := observation
		p.ContextID, p.ObservationID = contextID, uuid.NewV7()
		draft := change
		draft.AgentID, draft.ExecutionSessionID, draft.ContextID = uuid.UUID{}, uuid.UUID{}, contextID
		var err error
		draft.Payload, err = p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return draft
	}
	colony, dir := uuid.NewV7(), t.TempDir()
	chain := ledger.Genesis()
	var log []byte
	appendCommit := func(at int64, drafts ...ledger.Draft) {
		t.Helper()
		raw, next, err := ledger.EncodeCommit(chain, ledger.CommitHeader{ColonyID: colony, CommitID: uuid.NewV7(), EventTimeNS: at}, drafts)
		if err != nil {
			t.Fatal(err)
		}
		log, chain = append(log, raw...), next
	}
	appendCommit(1, registration, other)
	appendCommit(2, changed(contextA), changed(contextB), changed(unknownContext), changed(contextA))
	conflict := changed(contextA)
	conflict.AgentID = agentB
	appendCommit(3, conflict)
	if err = os.WriteFile(filepath.Join(dir, ledger.SegmentName(1)), log, 0600); err != nil {
		t.Fatal(err)
	}
	source := savedStore{colony, dir, 6}
	from := int64(2)
	rows := timeline(t, source, launcher.InspectTimeline{AgentID: agentA, From: &from}, false, nil, 2)
	var sequences []int64
	for _, row := range rows {
		if row.AgentID != agentA || row.ContextID != contextA || row.TurnID != (uuid.UUID{}) {
			t.Fatalf("invented or mixed origin: %+v", row)
		}
		if row.Subrow == 0 {
			sequences = append(sequences, row.Sequence)
		}
	}
	if !reflect.DeepEqual(sequences, []int64{3, 6}) {
		t.Fatalf("selection lost own scratch changes or included another agent: %v", sequences)
	}
	all := firstRows(timeline(t, source, launcher.InspectTimeline{}, false, nil, 32))
	if all[5].AgentID != (uuid.UUID{}) {
		t.Fatalf("unknown context borrowed a selected origin: %+v", all[5])
	}
	for _, row := range []struct {
		name    string
		through uint64
		limit   int
		cause   string
	}{
		{"contradiction", 7, 4096, "inspection_inconsistent"},
		{"bounded_contexts", 6, 1, "inspection_range_too_large"},
	} {
		t.Run(row.name, func(t *testing.T) {
			source.through = row.through
			query, err := NewTimeline(source, launcher.InspectTimeline{AgentID: agentA}, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer query.Close()
			query.limits.joins = row.limit
			_, err = query.Next(context.Background())
			var failure *Failure
			if !errors.As(err, &failure) || failure.Code != row.cause {
				t.Fatalf("origin failure: %v", err)
			}
		})
	}
}

// Read fixture records for narrow, independently encoded edge cases; never
// change or regenerate the frozen chapter itself.
func chapterRecords(t *testing.T, store savedStore) []ledger.Record {
	t.Helper()
	reader, err := ledger.OpenReaderWithCheckpoint(store.dir, ledger.ReadOptions{Colony: store.colony, Through: store.through, AllTypes: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var records []ledger.Record
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return records
		}
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, commit.Records...)
	}
}

package inspection

import (
	"context"
	"encoding/json"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// TimelineOwner binds passive owner interpretation to the verified commit
// and position. It cannot open a session, issue work or fetch arbitrary bodies.
type TimelineOwner interface {
	TimelineSetup(ledger.Commit, int) (ledger.SetupTarget, string, int64, error)
	TimelineRight(ledger.Commit, int) (launcher.TimelineRight, uuid.UUID, error)
	TimelineEffect(ledger.Commit, int) error
	TimelineNotice(context.Context, ledger.Commit, int, TimelineEvidence, *launcher.TimelineRow) error
	TimelineSearch(ledger.Profile) bool
}

// TimelineEvidence comes only from unmatched starts in this scan. Never
// consult the current grants, directory list or live effect state.
type TimelineEvidence struct {
	Start            ledger.RuntimeToolStarted
	Command          *ledger.CommandRunArguments
	End              *ledger.CommandEndArguments
	Intent           *ledger.FolderIntentArguments
	Native           *ledger.FolderResultArguments
	Online           *ledger.OnlineCallArguments
	Reply            *ledger.OnlineEndArguments
	Agent, Label     string
	Request, Receipt uint64
	SearchOutcome    string
	SearchMaximum    int64
}

type position struct {
	sequence, subrow int64
	part             int
}

func (p position) before(other position) bool {
	if p.sequence != other.sequence {
		return p.sequence < other.sequence
	}
	if p.subrow != other.subrow {
		return p.subrow < other.subrow
	}
	return p.part < other.part
}

type candidate struct {
	position
	row     launcher.TimelineRow
	counted int64 // suppressed raw rows strictly older than this candidate
	sealed  bool  // diagnostic access did not change the source's visibility
}

type recentScan struct {
	owner          TimelineOwner
	upper          position
	matched        bool
	tail           []candidate
	excluded       bool
	counted        int64
	sealedSequence int64
	history
}

func (s *recentScan) reset() {
	*s = recentScan{owner: s.owner, upper: s.upper, history: newHistory()}
}

func (q *Query) selectedRecent(row launcher.TimelineRow) bool {
	return (q.selection.AgentID == (uuid.UUID{}) || row.AgentID == q.selection.AgentID) &&
		(q.selection.From == nil || row.EventTimeNS >= *q.selection.From) && (q.selection.Until == nil || row.EventTimeNS < *q.selection.Until)
}

func (q *Query) observeRecent(ctx context.Context, record ledger.Record, rows []launcher.TimelineRow) error {
	s := q.recent
	if len(rows) == 0 {
		return nil
	}
	// The fold, including owner-verified joins, precedes both filters. No
	// selection changes the source used for an event or its time.
	parts, count, err := q.historicalRows(ctx, record, rows)
	if err != nil {
		return err
	}
	if q.state.size()+s.size() > q.limits.joins {
		return fail("inspection_range_too_large")
	}
	for i := range rows {
		row := &rows[i]
		if err := q.state.origins.attribute(row); err != nil {
			return err
		}
		if err := s.checkOrigin(*row); err != nil {
			return err
		}
		if !q.selectedRecent(*row) {
			continue
		}
		if q.selection.View == "details" {
			row.Facts = nil
			q.retain(*row, 0)
			continue
		}
		q.retainPlain(*row, count)
		if i == 0 {
			for j, part := range parts {
				part.AgentID = row.AgentID
				q.retain(q.plainRow(part), j+1)
			}
		}
	}
	return nil
}

func (q *Query) retainPlain(row launcher.TimelineRow, count bool) {
	s := q.recent
	key := position{row.Sequence, row.Subrow, 0}
	if s.upper.sequence != 0 && !key.before(s.upper) {
		q.retain(row, 0) // match the previous boundary, without counting it
		return
	}
	var open *openEffect
	switch row.Kind {
	case ledger.TypeRuntimePaidReserved:
		open = &s.paid[row.AttemptID].openEffect
	case ledger.TypeRuntimeFolderChangeIntended:
		open = s.effects[row.Sequence]
	}
	if open == nil && (!count || row.Facts != nil) || row.Withheld != "" || row.Join != "" || row.Visibility == "sealed" {
		q.retain(q.plainRow(row), 0)
		return
	}
	if open != nil || row.Kind == ledger.TypeRuntimeToolResult {
		// A veto is news even when the notice would otherwise be routine.
		plain := q.disclose(q.plainRow(row), false)
		if plain.Withheld != "" {
			q.retain(plain, 0)
			return
		}
		if open != nil {
			open.row, open.pending, open.counted = plain, true, s.counted
		}
	}
	s.counted++
}

// A reservation or folder intent counts as bookkeeping unless it is still
// open at H. Merge those bounded joins into the same tail, removing each
// from the counts of all newer candidates.
func (q *Query) includeHolds() {
	s := q.recent
	var holds []*openEffect
	for _, a := range s.paid {
		if a.pending {
			holds = append(holds, &a.openEffect)
		}
	}
	for _, e := range s.effects {
		if e.pending {
			holds = append(holds, e)
		}
	}
	slices.SortFunc(holds, func(a, b *openEffect) int {
		if a.row.Sequence < b.row.Sequence {
			return -1
		}
		if a.row.Sequence > b.row.Sequence {
			return 1
		}
		return 0
	})
	for i, a := range holds {
		s.counted--
		hold := candidate{position: position{sequence: a.row.Sequence}, row: a.row, counted: a.counted - int64(i)}
		j := len(s.tail)
		for j > 0 && s.tail[j-1].sequence > hold.sequence {
			j--
			s.tail[j].counted--
		}
		if len(s.tail) == q.limits.rows {
			s.excluded = true
			if j == 0 {
				continue
			}
			s.tail = s.tail[1:]
			j--
		}
		s.tail = slices.Insert(s.tail, j, hold)
	}
}

func (q *Query) retain(row launcher.TimelineRow, part int) {
	s := q.recent
	key := position{row.Sequence, row.Subrow, part}
	if s.upper.sequence != 0 && !key.before(s.upper) {
		if key == s.upper {
			s.matched = true
		}
		return
	}
	if len(s.tail) == q.limits.rows {
		s.excluded = true
		s.tail = s.tail[1:]
	}
	s.tail = append(s.tail, candidate{key, row, s.counted, row.Sequence == s.sealedSequence})
}

// One sealed source can expand into many diagnostic rows. Decide disclosure
// for the whole group before packing even its newest member. A split source
// has no safe replacement if any of its detail has already left the cursor.
func (q *Query) discloseRecent() error {
	s := q.recent
	out := s.tail[:0]
	for i := 0; i < len(s.tail); {
		first := s.tail[i]
		start := len(out)
		for i < len(s.tail) && s.tail[i].sequence == first.sequence {
			c := s.tail[i]
			i++
			c.row = q.disclose(c.row, c.sealed)
			if c.sealed && c.row.Visibility == "sealed" {
				if first.subrow != 0 || first.part != 0 || first.sequence == s.upper.sequence {
					return fail("inspection_cursor_lost")
				}
				first.row = sealedRow(first.row, c.row.Withheld)
				out = append(out[:start], first)
				for i < len(s.tail) && s.tail[i].sequence == first.sequence {
					i++
				}
				break
			}
			out = append(out, c)
		}
	}
	s.tail = out
	return nil
}

// Finish a page only at the verified H. The count above its oldest key
// belongs to this page; the remaining prefix belongs to the next scan.
func (q *Query) finishRecent(page launcher.InspectionPage) (launcher.InspectionPage, error) {
	s := q.recent
	if err := q.closeReader(); err != nil {
		return page, err
	}
	if s.upper.sequence != 0 && !s.matched {
		// A formerly split source is no longer visible in the same shape.
		return page, fail("inspection_cursor_lost")
	}
	q.includeHolds()
	if err := q.discloseRecent(); err != nil {
		return page, err
	}
	page.Counted, page.Next = s.counted, false
	var oldest position
	for i := len(s.tail) - 1; i >= 0; i-- {
		candidate := s.tail[i]
		trial := page
		trial.Rows = append(trial.Rows, candidate.row)
		trial.Next = i > 0 || s.excluded
		trial.Counted = s.counted
		if trial.Next {
			trial.Counted -= candidate.counted
		}
		raw, err := json.Marshal(trial)
		if err != nil {
			return page, fail("inspection_inconsistent")
		}
		if len(raw)+512 > launcher.MaxInspectionBytes {
			if len(page.Rows) == 0 {
				return page, fail("inspection_row_too_large")
			}
			break
		}
		page, oldest = trial, candidate.position
	}
	if !page.Next {
		return page, q.close()
	}
	s.upper = oldest
	s.reset()
	return page, nil
}

func (q *Query) guard(raw []byte) string {
	if q.veto != nil {
		switch q.veto(JSON, raw) {
		case Clean:
			return ""
		case Match:
			return "content_withheld"
		case Undecodable:
			return "unsupported_body"
		}
	}
	return "credential_guard_unavailable"
}

func (q *Query) plainRow(row launcher.TimelineRow) launcher.TimelineRow {
	if row.Visibility == "sealed" && row.Kind != ledger.TypeValidationVisibilityChanged {
		row.Facts = nil
		return row
	}
	if row.Join != "" && row.Facts == nil && row.Command == nil {
		row.Facts = &launcher.TimelineFacts{Notice: "unavailable"}
	}
	if row.Withheld == "" {
		if id := q.recent.identity(row); id != nil {
			if row.Facts == nil {
				row.Facts = &launcher.TimelineFacts{}
			}
			row.Facts.Identity = id
		}
	}
	return row
}

func (q *Query) disclose(row launcher.TimelineRow, sealed bool) launcher.TimelineRow {
	if row.Visibility == "sealed" && row.Kind != ledger.TypeValidationVisibilityChanged {
		return row
	}
	f := row.Facts
	if sealed {
		// Even a row with no display strings may identify an attempt.
		row = q.visibility(row, true)
		if row.Visibility == "sealed" {
			return row
		}
	} else if row.Command != nil || row.Folder != nil || row.Web != nil || row.Searched != nil || row.Online != nil ||
		row.CheckName != "" || row.TestName != "" || row.WorkspacePath != "" || row.ChangedPath != "" ||
		f != nil && (f.Identity != nil || f.Right != nil || f.Tool != nil || f.Service != nil || f.Checks != nil) {
		raw, err := json.Marshal(row)
		if err != nil {
			row.Withheld = "unsupported_body"
		} else if reason := q.guard(raw); reason != "" {
			row.Withheld = reason
		}
	}
	if row.Withheld != "" {
		if q.selection.View == "plain" {
			row.Facts = &launcher.TimelineFacts{Notice: "withheld"}
		}
		row.Command, row.Folder, row.Web, row.Searched, row.Online = nil, nil, nil, nil, nil
		row.WorkspacePath, row.ChangedPath = "", ""
		if row.Withheld != "withheld_local_content" {
			row.CheckName, row.TestName, row.Output = "", "", nil
			// The closed recovery decision is independent of the files'
			// names. Do not pass through any free-form failure reason.
			if row.Kind != ledger.TypeRuntimeFolderChangeResult || row.Reason != "recovered" {
				row.Reason = ""
			}
		}
	}
	return row
}

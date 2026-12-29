package inspection

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type scanLimits struct{ rows, commits, bytes, joins int }

var defaultLimits = scanLimits{launcher.MaxInspectionRows, 4096, 16 << 20, 4096}

// Query keeps one forward reader at its sampled H. Recent pages retain
// a bounded tail and restart at genesis; no cursor is a mid-commit After.
type Query struct {
	mu           sync.Mutex
	id           uuid.UUID
	through      uint64
	selection    launcher.InspectTimeline
	diagnostic   bool
	veto         Veto
	reader       *ledger.Reader
	logDir       string
	options      ledger.ReadOptions
	recent       *recentScan
	commit       ledger.Commit
	index        int
	pending      []launcher.TimelineRow
	limits       scanLimits
	state        timelineState
	closed       bool
	output       *outputState
	checkResults bool // owner views only, not the frozen export projection
	causes       *causeState
	spend        *spendState
}

func NewTimeline(store Store, selection launcher.InspectTimeline, diagnostic bool, veto Veto) (*Query, error) {
	return NewTimelineWithOwner(store, selection, diagnostic, veto, nil)
}

func NewTimelineWithOwner(store Store, selection launcher.InspectTimeline, diagnostic bool, veto Veto, owner TimelineOwner) (*Query, error) {
	if selection.View == "" {
		return newQuery(store, selection, diagnostic, veto, timelineConsumption())
	}
	if selection.View != "plain" && selection.View != "details" {
		return nil, fail("inspection_invalid_selection")
	}
	q, err := newQuery(store, selection, diagnostic, veto, recentConsumption())
	if err != nil {
		return nil, err
	}
	q.recent = &recentScan{owner: owner}
	q.recent.reset()
	return q, nil
}

func newQuery(store Store, selection launcher.InspectTimeline, diagnostic bool, veto Veto, consume ledger.Consumption) (*Query, error) {
	if selection.From != nil && selection.Until != nil && *selection.From >= *selection.Until {
		return nil, fail("inspection_invalid_selection")
	}
	q := &Query{id: uuid.NewV7(), through: store.Durable(), selection: selection, diagnostic: diagnostic, veto: veto, limits: defaultLimits, checkResults: true}
	if q.through > math.MaxInt64 {
		return nil, fail("inspection_range_too_large")
	}
	if selection.From != nil {
		value := *selection.From
		q.selection.From = &value
	}
	if selection.Until != nil {
		value := *selection.Until
		q.selection.Until = &value
	}
	q.logDir = store.LogDir()
	q.options = ledger.ReadOptions{Colony: store.Colony(), Through: q.through, Consume: consume, AllTypes: true}
	if err := q.openReader(); err != nil {
		return nil, err
	}
	return q, nil
}

func (q *Query) openReader() error {
	reader, err := ledger.OpenReaderWithCheckpoint(q.logDir, q.options, nil)
	if err != nil {
		return sourceFailure(err)
	}
	q.reader = reader
	q.state.init()
	return nil
}
func (q *Query) ID() uuid.UUID { return q.id }
func (q *Query) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.close()
}
func (q *Query) close() error {
	q.closed = true
	q.pending = nil
	q.spend = nil
	q.recent = nil
	return q.closeReader()
}

func (q *Query) closeReader() error {
	q.commit, q.index = ledger.Commit{}, 0
	q.state = timelineState{}
	if q.reader == nil {
		return nil
	}
	reader := q.reader
	q.reader = nil
	if err := reader.Close(); err != nil {
		return sourceFailure(err)
	}
	return nil
}

func (q *Query) Next(ctx context.Context) (page launcher.InspectionPage, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return page, fail("inspection_cursor_lost")
	}
	defer func() {
		if err != nil {
			err = sourceFailure(errors.Join(err, q.close()))
			page = launcher.InspectionPage{}
		}
	}()
	mode := "ordinary"
	if q.diagnostic {
		mode = "diagnostic"
	}
	page = launcher.InspectionPage{QueryID: q.id, ThroughSequence: int64(q.through), Mode: mode, Rows: []launcher.TimelineRow{}, Next: true}
	if q.spend != nil {
		return q.spendPage(ctx, page)
	}
	if q.recent != nil {
		page.Kind, page.View = "timeline", q.selection.View
		if q.reader == nil {
			if err := q.openReader(); err != nil {
				return page, err
			}
		}
	}
	commits, decoded, size := 0, 0, 512 // leave room for the response envelope
	for {
		if ctx.Err() != nil {
			return page, fail("inspection_read_failed")
		}
		if len(q.pending) != 0 {
			row := q.pending[0]
			raw, marshalErr := json.Marshal(row)
			if marshalErr != nil {
				return page, fail("inspection_inconsistent")
			}
			if len(raw)+513 > launcher.MaxInspectionBytes {
				return page, fail("inspection_row_too_large")
			}
			if len(page.Rows) == q.limits.rows || size+len(raw)+1 > launcher.MaxInspectionBytes {
				return page, nil
			}
			page.Rows = append(page.Rows, row)
			size += len(raw) + 1
			q.pending = q.pending[1:]
			continue
		}
		if q.index == len(q.commit.Records) {
			if q.reader.Cursor() == q.through {
				if q.recent != nil {
					return q.finishRecent(page)
				}
				if q.output != nil {
					return q.outputPage(ctx, page)
				}
				if q.causes != nil && !q.causes.ended {
					q.pending = q.endCauses()
					continue
				}
				if err := q.close(); err != nil {
					return page, err
				}
				page.Next = false
				return page, nil
			}
			// Reader.Next decodes a whole commit. The byte guard may overshoot
			// by one commit (at most ledger.MaxCommitBytes); never split it.
			if len(page.Rows) == q.limits.rows || commits >= q.limits.commits || decoded >= q.limits.bytes {
				page.ScanPending = len(page.Rows) == 0
				return page, nil
			}
			commit, readErr := q.reader.Next()
			if readErr != nil {
				if readErr == io.EOF {
					return page, fail("inspection_inconsistent")
				}
				return page, readErr
			}
			q.commit, q.index = commit, 0
			commits++
			for _, record := range commit.Records {
				decoded += len(record.JSON)
			}
		}
		record := q.commit.Records[q.index]
		if err := q.state.origins.observe(record); err != nil {
			return page, err
		}
		rows, projectErr := q.project(record)
		if projectErr != nil {
			return page, projectErr
		}
		q.index++
		if q.recent != nil {
			if err := q.observeRecent(ctx, record, rows); err != nil {
				return page, err
			}
			continue
		}
		if q.output != nil {
			if err := q.observeOutput(record, rows); err != nil {
				return page, err
			}
			rows = nil
		} else if q.causes != nil {
			rows, projectErr = q.projectCauses(ctx, record, rows)
			if projectErr != nil {
				return page, projectErr
			}
		}
		if q.state.size() > q.limits.joins {
			return page, fail("inspection_range_too_large")
		}
		for _, row := range rows {
			if err := q.state.origins.attribute(&row); err != nil {
				return page, err
			}
			if q.selection.AgentID != (uuid.UUID{}) && row.AgentID != q.selection.AgentID {
				continue
			}
			if q.selection.From != nil && record.EventTimeNS < *q.selection.From || q.selection.Until != nil && record.EventTimeNS >= *q.selection.Until {
				continue
			}
			q.pending = append(q.pending, row)
		}
	}
}

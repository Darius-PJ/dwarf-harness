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

// Query keeps one forward Reader at its sampled H and at most one commit's
// unreturned rows. The commit/index cursor never becomes a mid-commit After.
type Query struct {
	mu         sync.Mutex
	id         uuid.UUID
	through    uint64
	selection  launcher.InspectTimeline
	diagnostic bool
	veto       Veto
	reader     *ledger.Reader
	commit     ledger.Commit
	index      int
	pending    []launcher.TimelineRow
	limits     scanLimits
	state      timelineState
	closed     bool
	output     *outputState
	causes     *causeState
	spend      *spendState
}

func NewTimeline(store Store, selection launcher.InspectTimeline, diagnostic bool, veto Veto) (*Query, error) {
	return newQuery(store, selection, diagnostic, veto, timelineConsumption())
}

func newQuery(store Store, selection launcher.InspectTimeline, diagnostic bool, veto Veto, consume ledger.Consumption) (*Query, error) {
	if selection.From != nil && selection.Until != nil && *selection.From >= *selection.Until {
		return nil, fail("inspection_invalid_selection")
	}
	q := &Query{id: uuid.NewV7(), through: store.Durable(), selection: selection, diagnostic: diagnostic, veto: veto, limits: defaultLimits}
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
	reader, err := ledger.OpenReaderWithCheckpoint(store.LogDir(), ledger.ReadOptions{Colony: store.Colony(), Through: q.through, Consume: consume, AllTypes: true}, nil)
	if err != nil {
		return nil, sourceFailure(err)
	}
	q.reader = reader
	q.state.init()
	return q, nil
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
	q.commit = ledger.Commit{}
	q.state = timelineState{}
	q.spend = nil
	if q.reader == nil {
		return nil
	}
	if err := q.reader.Close(); err != nil {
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

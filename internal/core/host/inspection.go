package host

import (
	"errors"
	"sync"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
)

type inspectionConnection struct {
	// Leaf lock, private to this connection. Never acquire host, output or
	// Core locks while held; enqueue the completed result after unlocking.
	mu         sync.Mutex
	query      *inspection.Query
	diagnostic bool
	stopped    bool
	veto       inspection.Veto // nil until Core can establish the resident credential set
}

func (c *connection) stopInspection() {
	s := &c.inspection
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	if s.query != nil {
		_ = s.query.Close()
		s.query = nil
	}
}

func (c *connection) inspectionRefused(r launcher.Request, cause string) {
	c.enqueue(outbound{operation: r.Operation, response: &launcher.Response{RPCID: r.RPCID, Code: launcher.Unavailable, Last: true, Refusal: &launcher.RefusalDetail{Class: "inspection", Reason: cause}}})
}
func (c *connection) inspectionError(r launcher.Request, err error) {
	code := "inspection_read_failed"
	var failure *inspection.Failure
	if errors.As(err, &failure) {
		code = failure.Code
	}
	c.inspectionRefused(r, code)
}

func (c *connection) dispatchInspection(r launcher.Request) {
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		h := c.host
		h.mu.Lock()
		state := h.status.State
		if state != "ready" || h.composition == nil || h.composition.Store == nil {
			h.mu.Unlock()
			code := "inspection_not_ready"
			if state == "quiescing" || state == "stopped" {
				code = "inspection_stopping"
			}
			c.inspectionRefused(r, code)
			return
		}
		// The existing lifecycle gate also drains these finite reads before
		// closing Store. Nothing is submitted to the ledger.
		h.submissions.Add(1)
		store := h.composition.Store
		h.mu.Unlock()
		defer h.submissions.Done()
		result, err := c.inspect(r, store)
		if err != nil {
			c.inspectionError(r, err)
			return
		}
		c.respond(r, launcher.OK, result)
	}()
}

func (c *connection) inspect(r launcher.Request, store inspection.Store) (any, error) {
	s := &c.inspection
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil, &inspection.Failure{Code: "inspection_stopping"}
	}
	closeQuery := func() error {
		if s.query == nil {
			return nil
		}
		q := s.query
		s.query = nil
		return q.Close()
	}
	switch args := r.Arguments.(type) {
	case launcher.InspectDiagnostic:
		if args.Enabled != nil && *args.Enabled != s.diagnostic {
			s.diagnostic = *args.Enabled
			if err := closeQuery(); err != nil {
				return nil, err
			}
		}
		return launcher.DiagnosticStatus{Enabled: s.diagnostic}, nil
	case launcher.InspectTimeline:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		q, err := inspection.NewTimeline(store, args, s.diagnostic, s.veto)
		if err != nil {
			return nil, err
		}
		s.query = q
	case launcher.InspectQuery:
		if s.query == nil {
			return nil, &inspection.Failure{Code: "inspection_no_query"}
		}
		if args.QueryID != s.query.ID() {
			return nil, &inspection.Failure{Code: "inspection_cursor_lost"}
		}
		if r.Operation == "inspect.close" {
			if err := closeQuery(); err != nil {
				return nil, err
			}
			return launcher.EmptyResult{}, nil
		}
	}
	page, err := s.query.Next(c.ctx)
	if err != nil {
		s.query = nil
		return nil, err
	}
	if !page.Next {
		s.query = nil
	}
	return page, nil
}

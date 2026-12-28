package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
)

type inspectionQuery interface {
	ID() uuid.UUID
	Next(context.Context) (launcher.InspectionPage, error)
	Close() error
}

type inspectionConnection struct {
	// Private to this connection; never acquire host or output locks under it.
	// The owner adapter may briefly copy Core state, then borrow Secrets outside
	// shared locks. Enqueue only after releasing this connection's lock.
	mu         sync.Mutex
	query      inspectionQuery
	diagnostic bool
	stopped    bool
	veto       inspection.Veto
	owner      inspection.Owner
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
	var selected interface {
		ExportBodySelector() launcher.ExportBodySelector
	}
	if errors.As(err, &selected) {
		body := selected.ExportBodySelector()
		detail := &launcher.RefusalDetail{Class: "inspection", Reason: code, Name: fmt.Sprintf("source_sequence=%d artifact=%s", body.SourceSequence, body.Artifact)}
		c.enqueue(outbound{operation: r.Operation, response: &launcher.Response{RPCID: r.RPCID, Code: launcher.Unavailable, Last: true, Refusal: detail}})
		return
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
		owner := h.composition.Service
		h.mu.Unlock()
		defer h.submissions.Done()
		c.inspection.mu.Lock()
		c.inspection.owner = owner
		if owner != nil {
			c.inspection.veto = owner.InspectionVeto
		}
		c.inspection.mu.Unlock()
		result, err := c.inspect(r, store)
		if err != nil {
			c.inspectionError(r, err)
			return
		}
		if page, ok := result.(launcher.InspectionPage); ok && owner != nil && (page.Kind == "" || page.Kind == "timeline" || page.Kind == "cause") {
			for i := range page.Rows {
				row := &page.Rows[i]
				if row.Kind != ledger.TypeRuntimeToolResult && row.Kind != "cause" || row.ToolID == (uuid.UUID{}) || row.Withheld != "" || row.Visibility == "sealed" {
					continue
				}
				switch row.Operation {
				case "folder.read", "folder.search", "folder.write", "folder.edit", "folder.rename", "folder.delete":
				case "web.read", "unrecognized":
					if row.Status == "ok" {
						continue
					}
				default:
					continue
				}
				switch v := owner.InspectionToolNotice(c.ctx, row.Sequence, page.ThroughSequence).(type) {
				case session.FolderNotice:
					if v.ToolID != row.ToolID {
						continue
					}
					wire := wireFolderNotice(v)
					row.Folder = &wire
				case session.WebNotice:
					if v.ToolID != row.ToolID {
						continue
					}
					wire := wireWebNotice(v)
					row.Web = &wire
				default:
					continue
				}
				// Keep the original page and cursor even if this optional detail cannot fit.
				if raw, err := json.Marshal(page); err != nil || len(raw) > launcher.MaxInspectionBytes {
					row.Folder, row.Web = nil, nil
				}
			}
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
			if err := closeQuery(); err != nil {
				return nil, err
			}
			s.diagnostic = *args.Enabled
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
	case launcher.InspectOutput:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		bodies, ok := store.(inspection.BodyStore)
		if !ok {
			return nil, &inspection.Failure{Code: "inspection_read_failed"}
		}
		q, err := inspection.NewOutput(bodies, args, s.diagnostic, s.veto)
		if err != nil {
			return nil, err
		}
		s.query = q
	case launcher.InspectExport:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		bodies, ok := store.(inspection.BodyStore)
		if !ok {
			return nil, &inspection.Failure{Code: "inspection_read_failed"}
		}
		q, err := inspection.NewExport(bodies, args, s.diagnostic, s.veto, setup.ProjectInspectionRecord)
		if err != nil {
			return nil, err
		}
		s.query = q
	case launcher.InspectCause:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		q, err := inspection.NewCause(store, args, s.diagnostic, s.owner)
		if err != nil {
			return nil, err
		}
		s.query = q
	case launcher.InspectSpend:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		if s.owner == nil {
			return nil, &inspection.Failure{Code: "inspection_not_ready"}
		}
		fold := s.owner.NewInspectionSpend(inspection.SpendSelection{AgentID: args.AgentID, From: args.From, Until: args.Until})
		q, err := inspection.NewSpend(store, args, s.diagnostic, fold)
		if err != nil {
			return nil, err
		}
		s.query = q
	case launcher.InspectTasks:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		if s.owner == nil {
			return nil, &inspection.Failure{Code: "inspection_not_ready"}
		}
		s.query = &taskInspection{id: uuid.NewV7(), owner: s.owner, agent: args.AgentID, diagnostic: s.diagnostic}
	case launcher.InspectStorage:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		q, err := inspection.NewStorage(c.ctx, s.owner, s.diagnostic, s.veto)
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

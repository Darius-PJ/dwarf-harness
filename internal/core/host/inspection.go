package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
)

// historyOwner is a passive adapter, not a session subscription. Enrichment
// precedes packing; an unavailable notice never becomes a generic success.
type historyOwner struct {
	service *agents.Service
}

func (historyOwner) TimelineSetup(c ledger.Commit, i int) (ledger.SetupTarget, string, int64, error) {
	return setup.TimelineSetup(c, i)
}

func (historyOwner) TimelineRight(c ledger.Commit, i int) (launcher.TimelineRight, uuid.UUID, error) {
	v, err := agents.TimelineRight(c, i)
	return launcher.TimelineRight{Action: v.Action, Right: v.Right, Label: v.Label, Site: v.Site, Method: v.Method}, v.Scope, err
}

func (historyOwner) TimelineEffect(c ledger.Commit, i int) error {
	return agents.TimelineEffect(c, i)
}

func (historyOwner) TimelineSearch(p ledger.Profile) bool {
	return agents.TimelineSearch(p)
}

func (o historyOwner) TimelineNotice(ctx context.Context, c ledger.Commit, i int, e inspection.TimelineEvidence, r *launcher.TimelineRow) error {
	value, reason := o.service.TimelineNotice(ctx, c, i, e, r.ToolID)
	if command, ok := value.(session.CommandNotice); ok {
		n := launcher.CommandNotice(command)
		r.Command, r.Join = &n, reason
		return nil
	}
	switch reason {
	case "content_withheld", "credential_guard_unavailable":
		r.Withheld = reason
		return nil
	case "unavailable", "unsupported":
		r.Join = reason
		r.Facts = &launcher.TimelineFacts{Notice: reason}
		return nil
	}
	switch v := value.(type) {
	case session.OnlineNotice:
		n := wireOnlineNotice(v)
		r.Online = &n
	case session.FolderNotice:
		n := wireFolderNotice(v)
		r.Folder = &n
	case session.WebNotice:
		n := wireWebNotice(v)
		r.Web = &n
	case session.WebSearched:
		n := launcher.WebSearched(v)
		r.Searched = &n
	case session.ChecksNotice:
		n := launcher.ChecksNotice{ToolID: v.ToolID, Outcome: v.Outcome, ResourceState: v.ResourceState, Cause: launcher.ChecksCause(v.Cause)}
		r.Facts = &launcher.TimelineFacts{Checks: &n}
	case string:
		r.Facts = &launcher.TimelineFacts{Tool: &launcher.TimelineTool{Site: v}}
	default:
		return &inspection.Failure{Code: "inspection_inconsistent"}
	}
	return nil
}

type inspectionQuery interface {
	ID() uuid.UUID
	Next(context.Context) (launcher.InspectionPage, error)
	Close() error
}

// Recheck complete content before every fragment, including on /more.
// Service output keeps both the sanitized JSON and its line rendering.
type ownerOutput struct {
	online            *launcher.TimelineRow
	source            []byte
	id                uuid.UUID
	sequence, through int64
	diagnostic        bool
	veto              inspection.Veto
	text              string
	offset            int
}

func (q *ownerOutput) ID() uuid.UUID { return q.id }
func (q *ownerOutput) Close() error {
	q.text = ""
	q.source, q.online = nil, nil
	return nil
}

func (q *ownerOutput) Next(ctx context.Context) (launcher.InspectionPage, error) {
	mode := "ordinary"
	if q.diagnostic {
		mode = "diagnostic"
	}
	row := launcher.TimelineRow{Kind: "output", Sequence: q.sequence, Subrow: int64(q.offset),
		Output: &launcher.InspectionOutput{SourceSequence: q.sequence, Artifact: "command", Availability: "available", Bytes: int64(len(q.text))}}
	if q.online != nil {
		row.Output.Artifact = "service"
	}
	if q.veto == nil {
		row.Withheld = "credential_guard_unavailable"
	} else if q.online != nil && (q.veto(inspection.JSON, q.source) != inspection.Clean || !q.noticeClean()) {
		row.Withheld = "content_withheld"
	} else {
		switch q.veto(inspection.Text, []byte(q.text)) {
		case inspection.Clean:
			end := min(q.offset+16<<10, len(q.text))
			for end < len(q.text) && q.text[end]&0xc0 == 0x80 {
				end--
			}
			row.Text, q.offset = q.text[q.offset:end], end
		case inspection.Match:
			row.Withheld = "content_withheld"
		case inspection.Undecodable:
			row.Withheld = "unsupported_body"
		default:
			row.Withheld = "credential_guard_unavailable"
		}
	}
	if row.Withheld != "" {
		row.Output.Availability = row.Withheld
	} else if v := q.online; v != nil {
		row.Online, row.Operation, row.ToolID = v.Online, v.Operation, v.ToolID
		row.AgentID, row.SessionID, row.ContextID, row.TurnID = v.AgentID, v.SessionID, v.ContextID, v.TurnID
	}
	return launcher.InspectionPage{QueryID: q.id, ThroughSequence: q.through, Kind: "output", Mode: mode,
		Rows: []launcher.TimelineRow{row}, Next: row.Withheld == "" && q.offset < len(q.text)}, ctx.Err()
}

func (q *ownerOutput) noticeClean() bool {
	raw, err := json.Marshal(q.online.Online)
	return err == nil && q.veto(inspection.JSON, raw) == inspection.Clean
}

func serviceAnswer(raw []byte) (string, error) {
	var answer struct {
		Content    []struct{ Type, Text string }
		Structured json.RawMessage `json:"structuredContent"`
		Code       json.RawMessage
		Message    string
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return "", err
	}
	var lines []string
	if answer.Code != nil {
		lines = append(lines, string(answer.Code)+": "+answer.Message)
	}
	for _, block := range answer.Content {
		if block.Type == "text" {
			lines = append(lines, block.Text)
		} else {
			lines = append(lines, "[non-text content omitted]")
		}
	}
	if answer.Structured != nil {
		lines = append(lines, string(answer.Structured))
	}
	return strings.Join(lines, "\n"), nil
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
		if page, ok := result.(launcher.InspectionPage); ok && owner != nil && page.View == "" && (page.Kind == "" || page.Kind == "timeline" || page.Kind == "cause") {
			for i := range page.Rows {
				row := &page.Rows[i]
				if row.Kind != ledger.TypeRuntimeToolResult && row.Kind != ledger.TypeRuntimeCommandRequested && row.Kind != "cause" || row.ToolID == (uuid.UUID{}) || row.Withheld != "" || row.Visibility == "sealed" {
					continue
				}
				switch row.Operation {
				case "folder.read", "folder.search", "folder.write", "folder.edit", "folder.rename", "folder.delete", "command.run", "web.search", "service.read", "service.change":
				case "web.read", "unrecognized":
					if row.Status == "ok" {
						continue
					}
				default:
					continue
				}
				cause := row.Cause
				switch v := owner.InspectionToolNotice(c.ctx, row.Sequence, page.ThroughSequence).(type) {
				case session.OnlineNotice:
					if v.ToolID != row.ToolID || row.Operation != "service."+v.Kind {
						continue
					}
					wire := wireOnlineNotice(v)
					row.Online = &wire
				case session.CommandNotice:
					if v.ToolID != row.ToolID {
						continue
					}
					wire := launcher.CommandNotice(v)
					row.Command = &wire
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
					if cause != nil && row.Operation == "web.search" {
						detail := *cause
						detail.Code, detail.Evidence = wire.Cause.Code, "recorded"
						row.Cause = &detail
					}
				case session.WebSearched:
					if v.ToolID != row.ToolID {
						continue
					}
					wire := launcher.WebSearched(v)
					row.Searched = &wire
				default:
					continue
				}
				// Keep the original page and cursor even if this optional detail cannot fit.
				if raw, err := json.Marshal(page); err != nil || len(raw) > launcher.MaxInspectionBytes {
					row.Folder, row.Web, row.Searched, row.Command, row.Online = nil, nil, nil, nil, nil
					row.Cause = cause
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
		service, _ := s.owner.(*agents.Service)
		q, err := inspection.NewTimelineWithOwner(store, args, s.diagnostic, s.veto, historyOwner{service})
		if err != nil {
			return nil, err
		}
		s.query = q
	case launcher.InspectOutput:
		if err := closeQuery(); err != nil {
			return nil, err
		}
		if args.Artifact == "service" {
			service := c.host.composition.Service
			if service == nil {
				return nil, &inspection.Failure{Code: "inspection_not_ready"}
			}
			through := int64(store.Durable())
			v, end, raw, err := service.OnlineOutput(c.ctx, args.Sequence, through)
			if errors.Is(err, agents.ErrUnavailable) || errors.Is(err, agents.ErrDenied) {
				return nil, &inspection.Failure{Code: "inspection_output_not_recorded"}
			}
			if err != nil {
				return nil, err
			}
			text, err := serviceAnswer(raw)
			if err != nil {
				return nil, &inspection.Failure{Code: "inspection_read_failed"}
			}
			wire := wireOnlineNotice(v)
			row := &launcher.TimelineRow{AgentID: end.AgentID, SessionID: end.ExecutionSessionID, ContextID: end.ContextID,
				TurnID: end.TurnID, Operation: "service." + v.Kind, Online: &wire, ToolID: v.ToolID}
			s.query = &ownerOutput{id: uuid.NewV7(), sequence: args.Sequence, through: through, diagnostic: s.diagnostic,
				veto: s.veto, online: row, source: raw, text: text}
			break
		}
		if args.Artifact == "command" {
			service := c.host.composition.Service
			if service == nil {
				return nil, &inspection.Failure{Code: "inspection_not_ready"}
			}
			stdout, stderr, err := service.CommandOutput(c.ctx, uint64(args.Sequence))
			switch {
			case errors.Is(err, agents.ErrNotBound):
				return nil, &inspection.Failure{Code: "inspection_output_unsupported"}
			case errors.Is(err, agents.ErrUnavailable):
				return nil, &inspection.Failure{Code: "inspection_command_output_not_kept"}
			case err != nil:
				return nil, err
			}
			if len(stdout) == 0 || stdout[len(stdout)-1] != '\n' {
				stdout += "\n"
			}
			s.query = &ownerOutput{id: uuid.NewV7(), sequence: args.Sequence, through: int64(store.Durable()),
				diagnostic: s.diagnostic, veto: s.veto, text: "stdout: " + stdout + "stderr: " + stderr}
			break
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

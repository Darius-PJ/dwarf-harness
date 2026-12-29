package inspection

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type openCall struct {
	TimelineEvidence
	row         launcher.TimelineRow
	work        uuid.UUID
	receipt     int64
	outcome     string
	guard       string
	ordinaryEnd bool
}

func (c *openCall) sameOrigin(r launcher.TimelineRow) bool {
	return c.row.AgentID == r.AgentID && c.row.SessionID == r.SessionID && c.row.ContextID == r.ContextID && c.row.TurnID == r.TurnID
}

func (h *history) byEffect(id uuid.UUID) *openCall {
	if id != (uuid.UUID{}) {
		for _, c := range h.calls {
			if c.Start.EffectCommandID == id {
				return c
			}
		}
	}
	return nil
}

func (q *Query) cutoff(row launcher.TimelineRow) []launcher.TimelineRow {
	var parts []launcher.TimelineRow
	for id, c := range q.recent.calls {
		if c.row.TurnID != row.TurnID {
			continue
		}
		if c.receipt == 0 {
			part := row
			part.ToolID, part.Operation, part.SourceSequence, part.Status = id, c.Start.Operation, c.row.Sequence, "unknown_effect"
			part.Output, part.Facts = nil, &launcher.TimelineFacts{Notice: "unknown_effect"}
			parts = append(parts, part)
		}
		delete(q.recent.calls, id)
		q.state.drop("tool", id)
	}
	slices.SortFunc(parts, func(a, b launcher.TimelineRow) int {
		if a.SourceSequence < b.SourceSequence {
			return -1
		}
		if a.SourceSequence > b.SourceSequence {
			return 1
		}
		return 0
	})
	return parts
}

// Scoped effects have two forms: an immediate task receipt, or a separate
// local.end for exactly the work admitted by the tool's command.
func (q *Query) scopedEffect(rec ledger.Record, p ledger.RuntimeScopedReceipt) error {
	c := q.recent.byEffect(p.CommandID)
	if p.Submission.Operation == "local.end" {
		for _, call := range q.recent.calls {
			if call.work == p.WorkID && p.WorkID != (uuid.UUID{}) {
				c = call
				break
			}
		}
	}
	if c == nil {
		return nil
	}
	if c.receipt != 0 || rec.OperationID != p.CommandID || p.Submission.Origin != (ledger.Origin{AgentID: c.row.AgentID, SessionID: c.row.SessionID, ContextID: c.row.ContextID}) {
		return fail("inspection_inconsistent")
	}
	if q.recent.owner != nil {
		if err := q.recent.owner.TimelineEffect(q.commit, q.index-1); err != nil {
			return err
		}
	}
	if p.Submission.Operation == "local.end" {
		if !c.sameOrigin(envelope(rec)) || c.work != p.WorkID {
			return fail("inspection_inconsistent")
		}
		for _, v := range q.commit.Records[:q.index-1] {
			if v.Type == ledger.TypeRuntimeWorkEnded {
				end, err := ledger.DecodeRuntimeWorkEnded(v.Payload)
				if err != nil || end.WorkID != c.work {
					return fail("inspection_inconsistent")
				}
				c.outcome, c.receipt = end.Outcome, int64(rec.Seq)
				return nil
			}
		}
		return fail("inspection_inconsistent")
	}
	if c.Start.Target == nil {
		return fail("inspection_inconsistent")
	}
	target, err := json.Marshal(c.Start.Target)
	actual, e := json.Marshal(p.Submission.Target)
	if err != nil || e != nil || !bytes.Equal(target, actual) {
		return fail("inspection_inconsistent")
	}
	if !strings.HasPrefix(c.Start.Operation, "file.") {
		if p.Submission.Operation != c.Start.Operation {
			return fail("inspection_inconsistent")
		}
		c.receipt = int64(rec.Seq)
		return nil
	}
	for _, v := range q.commit.Records[:q.index-1] {
		if v.Type == ledger.TypeRuntimeWorkAdmitted {
			a, err := ledger.DecodeRuntimeWorkAdmitted(v.Payload)
			if err != nil || a.Kind != "local" || a.WorkID != p.WorkID || a.ParentTurnID != c.Start.ParentTurnID || a.Operation != c.Start.Operation || a.ArgumentsSHA256 != c.Start.RequestSHA256 || a.ToolSchema == nil || *a.ToolSchema != c.Start.ToolSchema {
				return fail("inspection_inconsistent")
			}
			c.work = a.WorkID
			return nil
		}
	}
	return fail("inspection_inconsistent")
}

func (q *Query) toolRows(ctx context.Context, rec ledger.Record, r *launcher.TimelineRow) (bool, error) {
	s := q.recent
	switch rec.Type {
	case ledger.TypeRuntimeToolStarted:
		start, err := ledger.DecodeRuntimeToolStarted(rec.Payload)
		if err != nil {
			return false, err
		}
		if s.byEffect(start.EffectCommandID) != nil {
			return false, fail("inspection_inconsistent")
		}
		c := &openCall{row: *r}
		c.Start, c.Agent = start, s.agents[r.AgentID].name
		if start.Target != nil && strings.HasPrefix(start.Operation, "file.") {
			c.guard = q.guard(rec.Payload)
		}
		s.calls[start.ToolID] = c
		return true, nil
	case ledger.TypeRuntimeToolResult:
		v, err := ledger.DecodeRuntimeToolResult(rec.Payload)
		if err != nil {
			return false, err
		}
		c := s.calls[v.ToolID]
		if c == nil {
			r.Join = "tool"
			return false, nil
		}
		delete(s.calls, v.ToolID)
		if c.row.Sequence != v.StartedSequence || !c.sameOrigin(envelope(rec)) || c.receipt != v.EffectReceiptSequence || !c.accepts(v.Outcome) {
			return false, fail("inspection_inconsistent")
		}
		if c.row.Join != "" {
			r.Join = c.row.Join
			return false, nil
		}
		if v.Outcome == "ok" && strings.HasPrefix(r.Operation, "file.") && c.Start.Target == nil {
			r.Join = "target"
			return false, nil
		}
		if strings.HasPrefix(r.Operation, "file.") && c.Start.Target != nil && q.selection.View == "plain" {
			r.Withheld = c.guard
			t := c.Start.Target
			r.WorkspaceID = t.WorkspaceID
			if t.PathPrefix != "" || r.Operation == "file.search" || c.receipt != 0 {
				r.Facts = &launcher.TimelineFacts{Tool: &launcher.TimelineTool{Scope: t.PathPrefix, Receipt: c.receipt != 0}}
			}
			return false, nil
		}
		switch r.Operation {
		case "command.run", "folder.read", "folder.search", "folder.write", "folder.edit", "folder.rename", "folder.delete", "web.search", "service.read", "service.change":
		case "web.read":
			if r.Status == "ok" && q.selection.View == "details" {
				return false, nil
			}
		case "unrecognized":
			if r.Status == "ok" {
				r.Facts = &launcher.TimelineFacts{Notice: "unsupported"}
				return false, nil
			}
		case "checks.run":
			if c.receipt != 0 || r.Status == "ok" || q.selection.View == "details" {
				return c.receipt != 0 && c.ordinaryEnd && r.Status == "ok", nil
			}
		default:
			if c.receipt != 0 {
				r.Facts = &launcher.TimelineFacts{Tool: &launcher.TimelineTool{Receipt: true}}
			}
			return false, nil
		}
		err = q.notice(ctx, r, c)
		if r.Operation == "unrecognized" && r.Status == "denied" && r.Join == "unsupported" {
			r.Join = ""
			r.Facts = &launcher.TimelineFacts{Notice: "refused"}
		}
		return c.repeatsEnd(*r), err
	}
	if s.owner != nil {
		if err := s.owner.TimelineEffect(q.commit, q.index-1); err != nil {
			return false, err
		}
	} else {
		r.Join = "owner"
	}
	switch rec.Type {
	case ledger.TypeRuntimeOnlineServiceChanged:
		p, err := ledger.DecodeRuntimeOnlineServiceChanged(rec.Payload)
		if err != nil {
			return false, err
		}
		r.Operation = p.Submission.Operation
		if a, ok := p.Submission.Arguments.(ledger.OnlineConnectArguments); ok && q.guard(rec.Payload) == "" {
			s.labels[a.ServiceID] = a.Name
		}
		return false, nil
	case ledger.TypeRuntimeCommandRequested, ledger.TypeRuntimeFolderChangeIntended, ledger.TypeRuntimeOnlineActionRequested:
		err := q.request(ctx, rec, r)
		return r.Operation == "folder.command_change", err
	default:
		err := q.endEffect(ctx, rec, r)
		ordinaryChild := r.Operation == "folder.command_change" && r.Status == "applied" && r.Reason == ""
		return rec.Type == ledger.TypeRuntimeCommandReturning || ordinaryChild, err
	}
}

// Only the tool result can own a stored service answer. A folder change
// or command, in contrast, already has a durable change or command number.
func (c *openCall) repeatsEnd(r launcher.TimelineRow) bool {
	if !c.ordinaryEnd || r.Status != "ok" {
		return false
	}
	if n := r.Command; n != nil {
		return n.HasResults && !n.Withheld && n.NotReturned == 0 && n.Unknown == 0 && !n.ReturnStopped
	}
	return r.Folder != nil && r.Folder.Native == "applied" && r.Folder.Cause == ""
}

func (c *openCall) accepts(outcome string) bool {
	if c.Start.EffectCommandID == (uuid.UUID{}) {
		return c.receipt == 0
	}
	if c.receipt == 0 {
		return c.Request == 0 && outcome != "ok" && outcome != "unknown_effect"
	}
	ok, unknown := outcome == "ok", outcome == "unknown_effect"
	switch {
	case c.Reply != nil:
		return unknown == (c.Reply.Outcome == "unknown") && (!ok || c.Reply.Outcome == "returned" && !c.Reply.RemoteError)
	case c.Native != nil:
		return (!ok || c.Native.Outcome == "applied") && (!unknown || c.Native.Outcome == "unknown")
	case c.End != nil:
		return (!ok || c.End.Outcome == "exited" || c.End.Outcome == "stopped") && (!unknown || c.End.Outcome == "unknown")
	case c.SearchOutcome != "":
		return (!ok || c.SearchOutcome == "usage") && (!unknown || c.SearchOutcome == "unknown")
	case c.work != (uuid.UUID{}):
		return (!ok || c.outcome == "succeeded") && (!unknown || c.outcome == "unknown")
	}
	return true
}

func (q *Query) request(ctx context.Context, rec ledger.Record, r *launcher.TimelineRow) error {
	var started int64
	var digest ledger.Digest
	var command *ledger.CommandRunArguments
	var online *ledger.OnlineCallArguments
	var intent *ledger.FolderIntentArguments
	s := q.recent
	switch rec.Type {
	case ledger.TypeRuntimeCommandRequested:
		p, err := ledger.DecodeRuntimeCommandRequested(rec.Payload)
		if err != nil {
			return err
		}
		a := p.Submission.Arguments.(ledger.CommandRunArguments)
		command, started, digest, r.WorkspaceID = &a, a.StartedSequence, a.RequestSHA256, a.WorkspaceID
	case ledger.TypeRuntimeOnlineActionRequested:
		p, err := ledger.DecodeRuntimeOnlineActionRequested(rec.Payload)
		if err != nil {
			return err
		}
		a := p.Submission.Arguments.(ledger.OnlineCallArguments)
		online, r.ToolID, started, digest, r.Operation = &a, a.ToolID, a.StartedSequence, a.RequestSHA256, "service."+a.Kind
	case ledger.TypeRuntimeFolderChangeIntended:
		p, err := ledger.DecodeRuntimeFolderChangeIntended(rec.Payload)
		if err != nil {
			return err
		}
		a := p.Submission.Arguments.(ledger.FolderIntentArguments)
		intent = &a
		r.Operation, r.ToolID, started, digest, r.ChangedCount = p.Submission.Operation, a.ToolID, a.StartedSequence, a.RequestSHA256, int64(len(a.Entries))
		if a.RestoreOf > 0 {
			r.SourceSequence = a.RestoreOf
		}
	}
	r.Status = "requested"
	if started > 0 {
		r.SourceSequence = started
	}
	guard := q.guard(rec.Payload)
	c := s.calls[r.ToolID]
	if r.Operation != "folder.restore" {
		if c == nil {
			r.Join = "tool"
		} else {
			child := r.Operation == "folder.command_change"
			if !c.sameOrigin(envelope(rec)) || started != c.row.Sequence || digest != c.Start.RequestSHA256 || child && c.Start.Operation != "command.run" || !child && (c.Request != 0 || c.Start.Operation != r.Operation || c.Start.EffectCommandID != rec.OperationID) {
				return fail("inspection_inconsistent")
			}
			if !child {
				c.Command, c.Online, c.Intent, c.Request, c.guard = command, online, intent, rec.Seq, guard
				if online != nil {
					c.Label = s.labels[online.ServiceID]
				}
				if command != nil {
					c.Label = s.labels[command.WorkspaceID]
				}
			}
		}
	}
	s.effects[r.Sequence] = *r
	// Only the tool's own intent has a request object. A restore or a
	// command's file return must not borrow the command's arguments.
	if c != nil && c.Request == rec.Seq && (command != nil || intent != nil && q.selection.View == "plain") {
		return q.notice(ctx, r, c)
	}
	return nil
}

func (q *Query) endEffect(ctx context.Context, rec ledger.Record, r *launcher.TimelineRow) error {
	var command *ledger.CommandEndArguments
	var folder *ledger.FolderResultArguments
	var online *ledger.OnlineEndArguments
	var kind string
	switch rec.Type {
	case ledger.TypeRuntimeCommandReturning:
		p, err := ledger.DecodeRuntimeCommandReturning(rec.Payload)
		if err != nil {
			return err
		}
		kind, r.Status, r.SourceSequence = ledger.TypeRuntimeCommandRequested, "returning", p.Submission.Arguments.(ledger.CommandReturnArguments).RequestSequence
	case ledger.TypeRuntimeCommandEnded:
		p, err := ledger.DecodeRuntimeCommandEnded(rec.Payload)
		if err != nil {
			return err
		}
		a := p.Submission.Arguments.(ledger.CommandEndArguments)
		command, kind, r.SourceSequence, r.Status, r.Reason = &a, ledger.TypeRuntimeCommandRequested, a.RequestSequence, a.Outcome, a.Reason
	case ledger.TypeRuntimeFolderChangeResult:
		p, err := ledger.DecodeRuntimeFolderChangeResult(rec.Payload)
		if err != nil {
			return err
		}
		a := p.Submission.Arguments.(ledger.FolderResultArguments)
		folder, kind, r.SourceSequence, r.Status, r.Reason = &a, ledger.TypeRuntimeFolderChangeIntended, a.IntentSequence, a.Outcome, a.Reason
	case ledger.TypeRuntimeOnlineActionEnded:
		p, err := ledger.DecodeRuntimeOnlineActionEnded(rec.Payload)
		if err != nil {
			return err
		}
		a := p.Submission.Arguments.(ledger.OnlineEndArguments)
		online, kind, r.SourceSequence, r.Status, r.Reason = &a, ledger.TypeRuntimeOnlineActionRequested, a.RequestSequence, a.Outcome, a.Cause
	}
	e, ok := q.recent.effects[r.SourceSequence]
	if !ok {
		r.Join = "effect"
		return nil
	}
	if e.Kind != kind || r.AgentID != e.AgentID || r.SessionID != e.SessionID || r.ContextID != e.ContextID || r.TurnID != e.TurnID {
		return fail("inspection_inconsistent")
	}
	r.ToolID, r.WorkspaceID, r.Operation, r.ChangedCount = e.ToolID, e.WorkspaceID, e.Operation, e.ChangedCount
	if rec.Type == ledger.TypeRuntimeCommandReturning {
		return nil
	}
	delete(q.recent.effects, r.SourceSequence)
	if r.Operation == "folder.command_change" || r.Operation == "folder.restore" {
		return nil
	}
	c := q.recent.calls[r.ToolID]
	if c == nil {
		r.Join = "tool"
		return nil
	}
	if c.Request != uint64(r.SourceSequence) || c.receipt != 0 {
		return fail("inspection_inconsistent")
	}
	c.End, c.Native, c.Reply, c.receipt = command, folder, online, r.Sequence
	if c.guard == "" {
		c.guard = q.guard(rec.Payload)
	}
	if folder != nil {
		if q.selection.View == "plain" {
			if err := q.notice(ctx, r, c); err != nil {
				return err
			}
			// A bare outcome cannot replace the tool's description. The
			// names must survive both the source and outgoing guards.
			c.ordinaryEnd = r.Folder != nil && folder.Outcome == "applied" && folder.Reason == "" &&
				q.disclose(q.plainRow(*r), false).Withheld == ""
		}
		return nil
	}
	if err := q.notice(ctx, r, c); err != nil {
		return err
	}
	c.ordinaryEnd = q.ordinaryCommandEnd(*r)
	return nil
}

// The owner can add a missing-file count to the later tool result.
// Only an ordinary, fully reported exit can be repeated bookkeeping.
func (q *Query) ordinaryCommandEnd(r launcher.TimelineRow) bool {
	n := r.Command
	return n != nil && q.selection.View == "plain" && r.Join == "" && n.Outcome == "exited" && n.HasResults &&
		n.Closure == "closed" && n.Cleanup == "removed" && !n.ReturnStopped && n.Unknown == 0 && n.NotReturned == 0 &&
		q.disclose(q.plainRow(r), false).Withheld == ""
}

func (q *Query) notice(ctx context.Context, r *launcher.TimelineRow, c *openCall) error {
	// Join all effects, but never read a private object for a different
	// agent, an excluded time or an already delivered source.
	if !q.selectedRecent(*r) || q.recent.upper.sequence != 0 && r.Sequence > q.recent.upper.sequence {
		return nil
	}
	if r.Join != "" || q.recent.owner == nil {
		r.Join = "notice"
		return nil
	}
	if c.guard != "" {
		r.Withheld = c.guard
		return nil
	}
	c.Receipt = uint64(c.receipt)
	return q.recent.owner.TimelineNotice(ctx, q.commit, q.index-1, c.TimelineEvidence, r)
}

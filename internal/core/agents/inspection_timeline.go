package agents

import (
	"context"
	"encoding/json"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

// InspectionRight contains no region, path, credential or current coverage.
type InspectionRight struct {
	Action, Right, Label, Site, Method string
	Scope                              uuid.UUID
}

func TimelineRight(c ledger.Commit, i int) (InspectionRight, error) {
	if i != 1 && i != 2 {
		return InspectionRight{}, ErrIntegrity
	}
	g, err := decodeToolRightsFamily(draftsOf(c), c.First)
	if err != nil {
		return InspectionRight{}, err
	}
	if g == nil {
		return InspectionRight{}, ErrIntegrity
	}
	sub := g.receipt.Submission
	r := InspectionRight{Action: sub.Action, Right: sub.Right, Scope: sub.WorkspaceID}
	if sub.Web.Access == "site" {
		r.Site = webread.SiteText(sub.Web.Origin)
	}
	if sub.Folder.FolderID != (uuid.UUID{}) {
		path := strings.ReplaceAll(sub.Folder.Path, "\\", "/")
		r.Scope, r.Label = sub.Folder.FolderID, path[strings.LastIndexByte(path, '/')+1:]
	}
	if sub.Service.ServiceID != (uuid.UUID{}) {
		r.Scope, r.Method = sub.Service.ServiceID, sub.Service.Action
	}
	return r, nil
}

func TimelineSearch(p ledger.Profile) bool { return searchProfile(p) }

// TimelineEffect checks command and submission digests, record order and
// every envelope in the group, not just the one surviving selection.
func TimelineEffect(c ledger.Commit, i int) error {
	if i < 0 || i >= len(c.Records) {
		return ErrIntegrity
	}
	d := draftsOf(c)
	var err error
	switch c.Records[i].Type {
	case ledger.TypeRuntimeCommandRequested, ledger.TypeRuntimeCommandReturning, ledger.TypeRuntimeCommandEnded:
		_, err = decodeCommandFamily(d, c.First)
	case ledger.TypeRuntimeFolderChangeIntended, ledger.TypeRuntimeFolderChangeResult:
		_, err = decodeFolderFamily(d, c.First)
	case ledger.TypeRuntimeOnlineServiceChanged, ledger.TypeRuntimeOnlineActionRequested, ledger.TypeRuntimeOnlineActionEnded:
		_, err = decodeOnlineFamily(d, c.First)
	case ledger.TypeRuntimeScopedReceipt:
		_, err = decodeScopedGroup(d, c.First)
	case ledger.TypeRuntimeToolStarted, ledger.TypeRuntimeToolResult, ledger.TypeRuntimeTurnResult, ledger.TypeRuntimeTurnBound:
		_, err = decodeLoopGroup(d, c.First)
	case ledger.TypeRuntimePaidReceipt:
		_, err = decodePaidGroup(d, c.First)
	case ledger.TypeRuntimeServiceReceipt:
		_, err = decodeServiceFamily(d, c.First)
	case ledger.TypeValidationMidTurnReceipt:
		_, err = decodeMidTurnFamily(d, c.First)
	default:
		return ErrIntegrity
	}
	return err
}

// TimelineNotice never consults the live projection or walks the log. Only
// objects owned by the source-bound notice below may supply display fields.
// The second result distinguishes a missing object, unsupported content and
// a credential veto. A command ending can still supply its independent
// closure and cleanup facts alongside a problem with private evidence.
func (s *Service) TimelineNotice(ctx context.Context, c ledger.Commit, i int, e inspection.TimelineEvidence, tool uuid.UUID) (any, string) {
	if i < 0 || i >= len(c.Records) {
		return nil, "unavailable"
	}
	r := c.Records[i]
	if r.Type == ledger.TypeValidationMidTurnCheckFinished || r.Type == ledger.TypeValidationMidTurnEnded {
		return timelineCheck(r, tool)
	}
	if s == nil || s.enter(ctx) != nil {
		return nil, "unavailable"
	}
	defer s.active.Done()
	origin := ledger.Origin{AgentID: r.AgentID, SessionID: r.ExecutionSessionID, ContextID: r.ContextID}
	read := func(ref ledger.ObjectRef) ([]byte, string) {
		body, err := s.readLoopObject(ctx, origin, ref)
		if err != nil {
			return nil, "unavailable"
		}
		switch s.InspectionVeto(inspection.JSON, body) {
		case inspection.Clean:
			return body, ""
		case inspection.Match:
			return nil, "content_withheld"
		case inspection.Undecodable:
			return nil, "unsupported"
		default:
			return nil, "credential_guard_unavailable"
		}
	}
	start := e.Start
	if start.ToolID != tool || start.ParentTurnID != r.TurnID {
		return nil, "unavailable"
	}
	var result ledger.RuntimeToolResult
	if r.Type == ledger.TypeRuntimeToolResult {
		v, err := ledger.DecodeRuntimeToolResult(r.Payload)
		if err != nil || v.ToolID != tool || v.EffectReceiptSequence != int64(e.Receipt) {
			return nil, "unavailable"
		}
		result = v
	}
	switch start.Operation {
	case "command.run":
		if e.Agent == "" {
			return nil, "unavailable"
		}
		n := session.CommandNotice{Agent: e.Agent, ToolID: tool, Sequence: e.Request, Workspace: e.Label}
		var missing string
		if a := e.Command; a != nil {
			if a.Containment != "appcontainer" {
				return nil, "unsupported"
			}
			raw, reason := read(start.RequestObject)
			if reason == "" {
				var inv modelToolInvocation
				if decodeLoopJSON(raw, &inv) == nil && inv.Operation == start.Operation {
					n.Command = commandSummary(raw)
				}
				if n.Command == "" {
					reason = "unsupported"
				}
			}
			if reason != "" && e.End == nil {
				return nil, reason
			}
			missing = reason
			n.LimitMS, n.Containment, n.Project = a.Limits.WallMS, a.Containment, a.Kind == "workspace"
		} else {
			n.Outcome = "not_started"
		}
		if end := e.End; end != nil {
			n.Outcome, n.Reason, n.ExitCode, n.Closure, n.Cleanup = end.Outcome, end.Reason, end.ExitCode, end.Closure, end.Cleanup
			n.Withheld = result.Outcome == "denied" || result.Outcome == "unavailable" && (end.Outcome == "exited" || end.Outcome == "stopped")
			if end.Results != nil {
				raw, reason := read(*end.Results)
				if reason == "" && countCommandResults(raw, &n) != nil {
					reason = "unsupported"
				}
				n.HasResults = reason == ""
				// A veto takes precedence over a missing object. The empty
				// summary and HasResults say which facts are absent.
				if missing == "" || reason == "content_withheld" || reason == "credential_guard_unavailable" {
					missing = reason
				}
			}
			if missing != "" {
				return n, missing
			}
		}
		if r.Type == ledger.TypeRuntimeToolResult {
			raw, reason := read(result.ResultObject)
			out, err := decodeCommandEnvelope(raw, result)
			if reason != "" || err != nil {
				if reason == "" {
					reason = "unsupported"
				}
				if e.End != nil {
					return n, reason
				}
				return nil, reason
			}
			if out.Data != nil {
				n.NotReturned = max(n.NotReturned, out.Data.FilesTotal-n.Applied-n.Unknown)
			}
			if e.Command == nil && out.Error != nil && out.Error.Command != nil {
				n.Reason = out.Error.Command.Cause
			}
		}
		return n, ""
	case "service.read", "service.change":
		n := session.OnlineNotice{ToolID: tool, Kind: strings.TrimPrefix(start.Operation, "service."), Name: e.Label, Outcome: "not_sent"}
		if a, end := e.Online, e.Reply; a != nil && end != nil {
			if end.Cause == "service_credential_reflected" {
				return nil, "content_withheld"
			}
			n.ServiceID, n.BindingID, n.Action, n.Revision, n.DescriptorSHA256, n.Target = a.ServiceID, a.BindingID, a.Action, a.Revision, a.DescriptorSHA256, a.Target
			n.RequestSequence, n.EndSequence, n.ArgumentsSHA256 = e.Request, e.Receipt, a.ArgumentsSHA256
			n.Outcome, n.Cause, n.RemoteError = end.Outcome, end.Cause, end.RemoteError
			n.Withheld = end.Outcome == "returned" && result.Outcome == "denied"
		} else {
			raw, reason := read(start.RequestObject)
			if reason != "" {
				return nil, reason
			}
			var input modelToolInvocation
			if decodeLoopJSON(raw, &input) != nil || input.Operation != start.Operation {
				return nil, "unsupported"
			}
			a, correction := normalizeOnline(input.Arguments, true)
			if correction != nil {
				return nil, "unsupported"
			}
			n.ServiceID, n.Action, n.Revision, n.DescriptorSHA256, n.Target = a.ServiceID, a.Action, a.Revision, a.DescriptorSHA256, a.Target
			raw, reason = read(result.ResultObject)
			if reason != "" {
				return nil, reason
			}
			var out loopToolEnvelope
			if json.Unmarshal(raw, &out) != nil || out.ToolID != tool || out.Error == nil || out.Error.Code != result.Outcome {
				return nil, "unsupported"
			}
			n.Cause = out.Error.OnlineCause
			if n.Cause == "" && result.Outcome == "denied" {
				n.Cause = "right_taken"
			}
		}
		if strings.ContainsAny(n.Target, "/\\?") {
			n.Target = ""
		}
		return n, ""
	case "web.read", "unrecognized":
		if result.Outcome == "ok" {
			raw, reason := read(start.RequestObject)
			if reason != "" {
				return nil, reason
			}
			if site := requestSite(raw, start.Operation); site != "" {
				return site, ""
			}
		} else {
			raw, reason := read(result.ResultObject)
			if reason != "" {
				return nil, reason
			}
			if n := projectWebNotice(raw, start, result); n != nil {
				return *n, ""
			}
		}
	case "web.search":
		raw, reason := read(result.ResultObject)
		if reason != "" {
			return nil, reason
		}
		cause := session.WebCause{Sent: e.SearchOutcome != "" && e.SearchOutcome != "released_unsent"}
		if e.SearchOutcome == "unknown" {
			cause.NeededMicros = &e.SearchMaximum
		}
		var event session.Event
		projectSearchNotice(raw, &event, result, cause)
		if event.Data != nil {
			return event.Data, ""
		}
	case "checks.run":
		raw, reason := read(result.ResultObject)
		if reason != "" {
			return nil, reason
		}
		var v loopToolEnvelope
		if json.Unmarshal(raw, &v) != nil || v.ToolID != tool || v.Error == nil || v.Error.Code != result.Outcome {
			return nil, "unsupported"
		}
		return session.ChecksNotice{ToolID: tool, Outcome: result.Outcome, Cause: refusedCheckCause(result.Outcome, v.Error)}, ""
	case "folder.read", "folder.search", "folder.write", "folder.edit", "folder.rename", "folder.delete":
		raw, reason := read(start.RequestObject)
		if reason != "" {
			return nil, reason
		}
		var request modelToolInvocation
		var a folderFileArgs
		if decodeLoopJSON(raw, &request) != nil || request.Operation != start.Operation || decodeLoopJSON(request.Arguments, &a) != nil {
			return nil, "unsupported"
		}
		n := session.FolderNotice{ToolID: tool, Operation: start.Operation, Outcome: result.Outcome, FolderID: a.WorkspaceID, Folder: request.Folder, Path: a.Path, NewPath: a.NewPath, Created: start.Operation == "folder.write" && a.ExpectedSHA256 == "absent"}
		if r.Type == ledger.TypeRuntimeFolderChangeIntended || e.Native != nil {
			intent := e.Intent
			if intent == nil || intent.ToolID != tool || intent.FolderID != a.WorkspaceID ||
				request.Folder == "" || !matchesFolderPaths(intent.Entries, n) {
				return nil, "unsupported"
			}
			if r.Type == ledger.TypeRuntimeFolderChangeIntended {
				if r.Seq != e.Request {
					return nil, "unsupported"
				}
				return n, ""
			}
			end := e.Native
			if uint64(end.IntentSequence) != e.Request {
				return nil, "unsupported"
			}
			n.Change, n.Native, n.Cause = e.Request, end.Outcome, end.Reason
			if r.Type == ledger.TypeRuntimeFolderChangeResult {
				// There may be no tool result yet. Never synthesize one.
				return n, ""
			}
		}
		raw, reason = read(result.ResultObject)
		if reason != "" {
			return nil, reason
		}
		var out loopToolEnvelope
		if json.Unmarshal(raw, &out) != nil || out.ToolID != tool || result.Outcome == "ok" && out.Error != nil ||
			result.Outcome != "ok" && (out.Error == nil || out.Error.Code != result.Outcome) {
			return nil, "unsupported"
		}
		if out.Error != nil && out.Error.Folder != nil && out.Error.Folder.Cause != "" && n.Cause != "recovered" {
			n.Cause = out.Error.Folder.Cause
		}
		return n, ""
	}
	return nil, "unsupported"
}

// The ledger sorts entries by name, not by the direction of a rename.
func matchesFolderPaths(entries []ledger.FolderChangeEntry, n session.FolderNotice) bool {
	if n.Operation != "folder.rename" {
		return len(entries) == 1 && entries[0].Path == n.Path && n.NewPath == "" && n.Created == (entries[0].Before.State == "absent")
	}
	if len(entries) != 2 {
		return false
	}
	from, to := entries[0], entries[1]
	if from.Before.State == "absent" {
		from, to = to, from
	}
	return from.Path == n.Path && to.Path == n.NewPath
}

func timelineCheck(r ledger.Record, tool uuid.UUID) (any, string) {
	n := session.ChecksNotice{ToolID: tool}
	if r.Type == ledger.TypeValidationMidTurnCheckFinished {
		p, err := ledger.DecodeValidationMidTurnCheckFinished(r.Payload)
		if err != nil {
			return nil, "unsupported"
		}
		n.Outcome, n.ResourceState, n.Cause = p.Outcome, p.NativeState, midTurnCause(p.Reason, "")
		n.Cause.RunID = p.RunID
		if p.Outcome == "passed" {
			n.Cause.Code = "checks_finished"
		}
	} else {
		p, err := ledger.DecodeValidationMidTurnEnded(r.Payload)
		if err != nil {
			return nil, "unsupported"
		}
		n.Outcome, n.ResourceState, n.Cause = p.Outcome, p.ResourceState, midTurnCause(p.Reason, "")
		n.Cause.RunID = p.RunID
		if p.Outcome == "finished" {
			n.Cause.Code = "checks_finished"
		}
	}
	if n.ResourceState == "quarantined" {
		n.Cause.Code = "checks_native_quarantined"
	}
	if n.ResourceState == "cleanup_pending" {
		n.Cause.Code = "checks_cleanup_failed"
	}
	return n, ""
}

package launcher

import (
	"slices"
	"strconv"
	"strings"
	"uuid"
)

// TimelineFacts supplements the source row; it is never an event payload.
// An empty Notice selects the source kind's ordinary historical sentence.
type TimelineFacts struct {
	Identity        *TimelineIdentity `json:"identity,omitempty"`
	Notice          string            `json:"notice,omitempty"`
	Tool            *TimelineTool     `json:"tool,omitempty"`
	Money           *TimelineMoney    `json:"money,omitempty"`
	Right           *TimelineRight    `json:"right,omitempty"`
	Service         *TimelineService  `json:"service,omitempty"`
	Checks          *ChecksNotice     `json:"checks,omitempty"`
	FailedRequestID uuid.UUID         `json:"failed_request_id,omitzero"`
	ModelCalls      *int64            `json:"model_calls,omitempty"`
}

type TimelineIdentity struct {
	AgentName    string `json:"agent_name,omitempty"`
	ContextTitle string `json:"context_title,omitempty"`
	Ordinal      int    `json:"ordinal,omitempty"` // zero unless duplicate at this source
}

type TimelineTool struct {
	Scope   string `json:"scope,omitempty"`
	Site    string `json:"site,omitempty"`
	Receipt bool   `json:"receipt,omitempty"`
}

// Purpose distinguishes model and search; Status distinguishes a reservation,
// a release, a settlement, an unknown outcome and a replacement correction.
type TimelineMoney struct {
	Micros         string `json:"micros,omitempty"`
	BoundViolation bool   `json:"bound_violation,omitempty"`
}

type TimelineRight struct {
	Action string `json:"action"`
	Right  string `json:"right"`
	Label  string `json:"label,omitempty"`
	Site   string `json:"site,omitempty"`
	Method string `json:"method,omitempty"`
}

type TimelineService struct {
	Provider string `json:"provider,omitempty"`
	Cause    string `json:"cause,omitempty"` // observations keep their own reason on the row
}

func timelineSite(s string) bool {
	scheme, host, ok := strings.Cut(s, "://")
	return ok && (scheme == "http" || scheme == "https") && host != "" && len(host) <= 261 && !strings.ContainsAny(host, "/\\?#@ \t\r\n%")
}

func timelinePath(s string) bool {
	if len(s) > 4096 || strings.ContainsAny(s, "\\:\x00") {
		return false
	}
	for part := range strings.SplitSeq(s, "/") {
		if part == "" || part == ".." || part == "." {
			return false
		}
	}
	return true
}

func timelineLabel(s string) bool {
	return len(s) <= 512 && !strings.ContainsAny(s, "/\\\x00\r\n")
}

// Visibility decisions identify the validation and its attempts, but do
// not themselves publish any evidence or results from those attempts.
func visibilityDecision(r TimelineRow) bool {
	decision := TimelineRow{
		Sequence: r.Sequence, Subrow: r.Subrow, EventTimeNS: r.EventTimeNS, Kind: r.Kind,
		AgentID: r.AgentID, SessionID: r.SessionID, ContextID: r.ContextID, TurnID: r.TurnID, OperationID: r.OperationID,
		WorkspaceID: r.WorkspaceID, RequestID: r.RequestID, ValidationID: r.ValidationID, GenerationID: r.GenerationID,
		AttemptID: r.AttemptID, SourceSequence: r.SourceSequence, Purpose: r.Purpose, Status: r.Status,
		Visibility: r.Visibility, Join: r.Join, Withheld: r.Withheld, Facts: r.Facts,
	}
	if r != decision || r.ValidationID == (uuid.UUID{}) || (r.Subrow == 0) != (r.AttemptID == (uuid.UUID{})) ||
		!slices.Contains([]string{"sealed", "released", "audit_only_obsolete"}, r.Visibility) ||
		r.SourceSequence >= r.Sequence || r.Purpose != "" && r.Purpose != "validation" {
		return false
	}
	if r.Facts != nil && r.Facts.Notice != "" && r.Facts.Notice != "withheld" && !(r.Join != "" && r.Facts.Notice == "unavailable") {
		return false
	}
	return r.Status == "visibility_changed" && r.Join == "" || r.Subrow > 0 && r.Status == "record_unavailable" && r.Join == "attempt"
}

func validRecentCommand(r TimelineRow, c *CommandNotice) bool {
	if r.Operation != "command.run" || c.Directory != "" || !timelineLabel(c.Workspace) ||
		r.Join != "" && (c.Sequence == 0 || c.Outcome == "" || !slices.Contains([]string{"unavailable", "unsupported", "content_withheld", "credential_guard_unavailable"}, r.Join)) ||
		c.Sequence != 0 && c.Command == "" && r.Join == "" ||
		!c.HasResults && (c.Applied != 0 || c.Unknown != 0 || c.ReturnStopped || r.Kind != "runtime.tool_result" && c.NotReturned != 0) {
		return false
	}
	switch r.Kind {
	case "runtime.command_requested":
		return c.Sequence == uint64(r.Sequence) && r.Status == "requested" && c.Outcome == "" && r.Reason == "" && c.Reason == "" && !c.HasResults && !c.Withheld
	case "runtime.command_ended":
		return c.Sequence == uint64(r.SourceSequence) && c.Outcome == r.Status && c.Reason == r.Reason && !c.Withheld
	case "runtime.tool_result":
		// A tool denial can follow a real exit. The native outcome is
		// independent, but it must be compatible with that tool result.
		return c.Outcome != "" && (r.Reason == "" || r.Reason == c.Reason) &&
			(c.Sequence == 0 || c.Sequence > uint64(r.SourceSequence) && c.Sequence < uint64(r.Sequence)) &&
			(r.Status != "ok" || c.Outcome == "exited" || c.Outcome == "stopped") &&
			(r.Status != "unknown_effect" || c.Outcome == "unknown") &&
			c.Withheld == (c.Sequence != 0 && (r.Status == "denied" || r.Status == "unavailable" && (c.Outcome == "exited" || c.Outcome == "stopped")))
	}
	return false
}

func validRecentOnline(r TimelineRow, o *OnlineNotice) bool {
	if !timelineLabel(o.Name) || len(o.Action) > 256 || len(o.Target) > 256 || !timelineLabel(o.Target) || strings.Contains(o.Target, "?") ||
		o.RequestSequence != 0 && (o.Outcome == "returned") != (o.Cause == "") {
		return false
	}
	switch r.Kind {
	case "runtime.online_action_ended":
		return o.EndSequence == uint64(r.Sequence) && o.RequestSequence == uint64(r.SourceSequence) && o.Outcome == r.Status && o.Cause == r.Reason && !o.Withheld
	case "runtime.tool_result":
		return (r.Reason == "" || r.Reason == o.Cause) &&
			(o.RequestSequence == 0 || o.RequestSequence > uint64(r.SourceSequence) && o.EndSequence < uint64(r.Sequence)) &&
			(r.Status == "unknown_effect") == (o.Outcome == "unknown") && (r.Status != "ok" || o.Outcome == "returned" && !o.RemoteError) &&
			o.Withheld == (o.Outcome == "returned" && r.Status == "denied")
	}
	return false
}

func validRecentFolder(r TimelineRow, f *FolderNotice, view string) bool {
	if r.Operation != f.Operation || !timelineLabel(f.Folder) || f.Path != "" && !timelinePath(f.Path) || f.NewPath != "" && !timelinePath(f.NewPath) {
		return false
	}
	switch r.Kind {
	case "runtime.folder_change_intended", "runtime.folder_change_result":
		// Both records know the request. Neither knows the tool outcome.
		if view != "plain" || f.Outcome != "" || f.FolderID == (uuid.UUID{}) || f.Folder == "" || f.Path == "" ||
			!slices.Contains([]string{"folder.write", "folder.edit", "folder.rename", "folder.delete"}, f.Operation) ||
			(f.NewPath != "") != (f.Operation == "folder.rename") || f.Created && f.Operation != "folder.write" {
			return false
		}
		if r.Kind == "runtime.folder_change_intended" {
			return r.Status == "requested" && r.Reason == "" && f.Change == 0 && f.Native == "" && f.Cause == ""
		}
		return f.Change == r.SourceSequence && f.Native == r.Status && f.Cause == r.Reason
	case "runtime.tool_result":
		return r.Status == f.Outcome && f.Change < r.Sequence && (f.Change == 0 || f.Change > r.SourceSequence) &&
			(r.Reason == "" || r.Reason == f.Cause) && (r.Status != "ok" || f.Native == "" || f.Native == "applied") &&
			(r.Status != "unknown_effect" || f.Native == "unknown")
	}
	return false
}

func validRecentRow(r TimelineRow, view string) bool {
	if r.Sequence < 1 || r.Text != "" || r.Cause != nil || r.Task != nil || r.Spend != nil || r.Storage != nil || r.SourceSequence > r.Sequence ||
		r.Output != nil && r.Output.SourceSequence > r.Sequence || view == "plain" && (r.WorkspacePath != "" || r.ChangedPath != "") {
		return false
	}
	notices := 0
	for _, present := range []bool{r.Command != nil, r.Online != nil, r.Folder != nil, r.Web != nil, r.Searched != nil} {
		if present {
			notices++
		}
	}
	if notices > 1 || r.Withheld != "" && (r.WorkspacePath != "" || r.ChangedPath != "" ||
		r.Withheld != "withheld_local_content" && (r.TestName != "" || r.CheckName != "" || r.Output != nil)) {
		return false
	}
	special := notices != 0
	if r.Kind == "validation.visibility_changed" {
		if !visibilityDecision(r) {
			return false
		}
	} else if r.Visibility == "sealed" {
		// Exactly the coarse projection. In particular an embedded notice or
		// an output coordinate cannot reintroduce an attempt's identity.
		coarse := TimelineRow{Sequence: r.Sequence, Subrow: r.Subrow, EventTimeNS: r.EventTimeNS, Kind: r.Kind,
			AgentID: r.AgentID, SessionID: r.SessionID, ContextID: r.ContextID, TurnID: r.TurnID, ValidationID: r.ValidationID,
			RequestID: r.RequestID, Purpose: r.Purpose, Status: r.Status, Visibility: r.Visibility, Join: r.Join, Withheld: r.Withheld}
		return r == coarse && r.Withheld != "" && (r.Status == "sealed" || r.Status == "record_unavailable")
	}
	origin := r.AgentID != (uuid.UUID{}) && r.SessionID != (uuid.UUID{}) && r.ContextID != (uuid.UUID{}) && r.TurnID != (uuid.UUID{})
	boundTool := origin && r.ToolID != (uuid.UUID{}) && r.SourceSequence > 0 && r.SourceSequence < r.Sequence && r.Status != ""
	if special && (!boundTool || r.Withheld != "" || r.Join != "" && r.Command == nil) {
		return false
	}
	if r.Command != nil && !validRecentCommand(r, r.Command) || r.Online != nil && !validRecentOnline(r, r.Online) {
		return false
	}
	if r.Folder != nil && !validRecentFolder(r, r.Folder, view) {
		return false
	}
	if w := r.Web; w != nil && (r.Kind != "runtime.tool_result" || w.Outcome != r.Status || r.Reason != "" && w.Cause.Code != r.Reason ||
		w.Cause.Site != "" && !timelineSite(w.Cause.Site) || !slices.Contains([]string{"web.read", "web.search", "unrecognized"}, r.Operation) ||
		(r.Operation == "unrecognized") != (w.Cause.Code == "web_site_unlisted")) {
		return false
	}
	if s := r.Searched; s != nil {
		if r.Kind != "runtime.tool_result" || r.Reason != "" {
			return false
		}
		for _, site := range s.WithheldSites {
			if !timelineSite(site) {
				return false
			}
		}
	}
	f := r.Facts
	if f == nil {
		return true
	}
	if view != "plain" || *f == (TimelineFacts{}) || special && *f != (TimelineFacts{Identity: f.Identity}) ||
		f.Notice != "" && *f != (TimelineFacts{Identity: f.Identity, Notice: f.Notice}) {
		return false
	}
	if id := f.Identity; id != nil && (r.AgentID == (uuid.UUID{}) || id.AgentName == "" && id.ContextTitle == "" || id.AgentName != "" && (!agentName(id.AgentName) || r.Command != nil && id.AgentName != r.Command.Agent) ||
		id.ContextTitle != "" && r.ContextID == (uuid.UUID{}) || len(id.ContextTitle) > 128 || id.Ordinal < 0 || id.Ordinal > 4096 || id.Ordinal != 0 && id.ContextTitle == "") {
		return false
	}
	if r.Withheld != "" {
		return *f == (TimelineFacts{Notice: "withheld"})
	}
	if f.ModelCalls != nil && (r.Kind != "runtime.turn_result" || *f.ModelCalls < 0 || !origin) ||
		f.FailedRequestID != (uuid.UUID{}) && (r.Kind != "workspace.promotion_failed" || r.Status != "dependency_failed" || r.RequestID == (uuid.UUID{}) || f.FailedRequestID == r.RequestID) {
		return false
	}
	if t := f.Tool; t != nil {
		if !boundTool || f.Checks != nil || r.Kind != "runtime.tool_result" || r.Operation == "" || r.Join != "" ||
			t.Site != "" && (r.Operation != "web.read" || r.Status != "ok" || r.Reason != "" || t.Receipt || !timelineSite(t.Site)) ||
			t.Scope != "" && (!strings.HasPrefix(r.Operation, "file.") || !timelinePath(t.Scope)) || *t == (TimelineTool{}) && r.Operation != "file.search" {
			return false
		}
	}
	if m := f.Money; m != nil {
		if !origin || r.AttemptID == (uuid.UUID{}) || !slices.Contains([]string{"", "model", "search"}, r.Purpose) || special ||
			r.Kind != "runtime.paid_reserved" && r.Kind != "runtime.paid_result" || (r.Kind == "runtime.paid_reserved") != (r.Status == "reserved") ||
			!slices.Contains([]string{"reserved", "usage", "no_charge", "released_unsent", "unknown", "correction"}, r.Status) ||
			m.BoundViolation && (r.Status == "reserved" || r.Status == "no_charge" || r.Status == "released_unsent") ||
			m.Micros == "" && r.Status != "unknown" && r.Status != "released_unsent" || r.Status == "no_charge" && m.Micros != "0" {
			return false
		}
		if m.Micros != "" {
			if n, err := strconv.ParseUint(m.Micros, 10, 63); err != nil || strconv.FormatUint(n, 10) != m.Micros {
				return false
			}
		}
	}
	if v := f.Right; v != nil && (r.Kind != "runtime.grant_issued" && r.Kind != "runtime.grant_revoked" || r.AgentID == (uuid.UUID{}) ||
		v.Action != r.Status || !slices.Contains([]string{"give", "take"}, v.Action) || (v.Action == "give") != (r.Kind == "runtime.grant_issued") || !toolRight(v.Right) ||
		!timelineLabel(v.Label) || v.Site != "" && (v.Right != "web" || !timelineSite(v.Site)) || v.Method != "" && (!serviceRight(v.Right) || len(v.Method) > 256)) {
		return false
	}
	if v := f.Service; v != nil {
		if r.Kind == "runtime.service_observed" {
			if r.AgentID == (uuid.UUID{}) || !refusalToken(r.Status) || !refusalToken(r.Reason) || !refusalToken(v.Cause) || v.Provider != "" && !refusalToken(v.Provider) ||
				!origin && slices.Contains([]string{"paid_call", "money_refusal", "integrity_refusal", "process_refusal"}, r.Status) {
				return false
			}
		} else if !slices.Contains([]string{"runtime.service_cause_changed", "runtime.service_agent_changed", "runtime.service_outage_notice"}, r.Kind) || v.Cause != "" || !refusalToken(v.Provider) {
			return false
		}
	}
	if c := f.Checks; c != nil {
		if !boundTool || c.ToolID != r.ToolID || c.Outcome != r.Status || c.Cause.LiveInHost != nil || c.Cause.RunID != r.ValidationID {
			return false
		}
		switch r.Kind {
		case "runtime.tool_result":
			if r.Operation != "checks.run" || r.Status == "ok" || c.ResourceState != "" || r.ValidationID != (uuid.UUID{}) || r.Reason != "" && r.Reason != c.Cause.Reason ||
				r.Status == "denied" && c.Cause.Code != "checks_read_scope" || c.Cause.Code == "checks_finished" {
				return false
			}
		case "validation.midturn_ended", "validation.midturn_check_finished":
			if r.Purpose != "mid_turn" || r.ValidationID == (uuid.UUID{}) || r.Reason != c.Cause.Reason {
				return false
			}
			switch c.ResourceState {
			case "quarantined":
				return c.Cause.Code == "checks_native_quarantined"
			case "cleanup_pending":
				return c.Cause.Code == "checks_cleanup_failed"
			}
			if (c.Cause.Code == "checks_finished") != (r.Status == "passed" || r.Status == "finished") {
				return false
			}
		default:
			return false
		}
	}
	switch f.Notice {
	case "":
		return true
	case "unsupported", "unavailable":
		return !special && *f == (TimelineFacts{Identity: f.Identity, Notice: f.Notice})
	case "answer":
		return r.Kind == "runtime.turn_result" && origin && r.Join == "" && r.Status == "finished" && r.Output != nil && r.Output.Artifact == "final" && r.Output.Availability == "recorded" && r.Output.SourceSequence == r.Sequence
	case "unknown_effect":
		return (r.Kind == "runtime.work_ended" || r.Kind == "runtime.turn_result" || r.Kind == "runtime.continuation_changed") && boundTool && r.Status == "unknown_effect" && f.ModelCalls == nil
	case "not_run":
		return (r.Kind == "validation.midturn_ended" || r.Kind == "validation.request_ended") && r.CheckName != "" && f.Checks == nil
	case "refused":
		return strings.HasSuffix(r.Kind, "_receipt") || r.Kind == "validation.receipt" || r.Kind == "runtime.eligibility_changed" ||
			r.Kind == "runtime.tool_result" && boundTool && r.Operation == "unrecognized" && r.Status == "denied"
	}
	return false
}

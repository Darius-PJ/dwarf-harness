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
	Provider string `json:"provider"`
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
	if r.Visibility == "sealed" && r.Kind != "validation.visibility_changed" {
		// Exactly the coarse projection. In particular an embedded notice or
		// an output coordinate cannot reintroduce an attempt's identity.
		coarse := TimelineRow{Sequence: r.Sequence, Subrow: r.Subrow, EventTimeNS: r.EventTimeNS, Kind: r.Kind,
			AgentID: r.AgentID, SessionID: r.SessionID, ContextID: r.ContextID, TurnID: r.TurnID, ValidationID: r.ValidationID,
			RequestID: r.RequestID, Purpose: r.Purpose, Status: r.Status, Visibility: r.Visibility, Join: r.Join, Withheld: r.Withheld}
		return r == coarse && r.Withheld != "" && (r.Status == "sealed" || r.Status == "record_unavailable")
	}
	if special && (r.Withheld != "" || r.ToolID == (uuid.UUID{}) || r.Kind != "runtime.tool_result" && r.Kind != "runtime.command_requested" && r.Kind != "runtime.command_ended" && r.Kind != "runtime.online_action_ended" && r.Kind != "runtime.folder_change_result") {
		return false
	}
	if c := r.Command; c != nil && (r.Operation != "command.run" || c.Directory != "" || !timelineLabel(c.Workspace) || c.Sequence > uint64(r.Sequence) ||
		r.Kind != "runtime.tool_result" && r.Kind != "runtime.command_requested" && r.Kind != "runtime.command_ended" ||
		r.Kind == "runtime.command_ended" && (c.Sequence == 0 || c.Sequence != uint64(r.SourceSequence) || c.Outcome != r.Status) ||
		(r.Kind == "runtime.command_requested") != (c.Outcome == "") || c.Outcome == "" && c.Sequence != uint64(r.Sequence)) {
		return false
	}
	if f := r.Folder; f != nil && (r.Kind != "runtime.tool_result" || r.Status != f.Outcome || r.Operation != f.Operation || !timelineLabel(f.Folder) || f.Path != "" && !timelinePath(f.Path) || f.NewPath != "" && !timelinePath(f.NewPath) || f.Change >= r.Sequence) {
		return false
	}
	if o := r.Online; o != nil && (r.Kind != "runtime.tool_result" && r.Kind != "runtime.online_action_ended" || !timelineLabel(o.Name) || len(o.Action) > 256 || len(o.Target) > 256 ||
		o.EndSequence > uint64(r.Sequence) || r.Kind == "runtime.online_action_ended" && (o.EndSequence != uint64(r.Sequence) || o.RequestSequence != uint64(r.SourceSequence) || o.Outcome != r.Status)) {
		return false
	}
	if w := r.Web; w != nil && (r.Kind != "runtime.tool_result" || w.Cause.Site != "" && !timelineSite(w.Cause.Site) || !slices.Contains([]string{"web.read", "web.search", "unrecognized"}, r.Operation)) {
		return false
	}
	if s := r.Searched; s != nil {
		if r.Kind != "runtime.tool_result" {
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
	if id := f.Identity; id != nil && (r.AgentID == (uuid.UUID{}) || id.AgentName == "" && id.ContextTitle == "" || id.AgentName != "" && !agentName(id.AgentName) ||
		id.ContextTitle != "" && r.ContextID == (uuid.UUID{}) || len(id.ContextTitle) > 128 || id.Ordinal < 0 || id.Ordinal > 4096 || id.Ordinal != 0 && id.ContextTitle == "") {
		return false
	}
	if r.Withheld != "" {
		return *f == (TimelineFacts{Notice: "withheld"})
	}
	if f.ModelCalls != nil && (r.Kind != "runtime.turn_result" || *f.ModelCalls < 0 || r.TurnID == (uuid.UUID{})) ||
		f.FailedRequestID != (uuid.UUID{}) && (r.Kind != "workspace.promotion_failed" || r.Status != "dependency_failed" || r.RequestID == (uuid.UUID{}) || f.FailedRequestID == r.RequestID) {
		return false
	}
	if t := f.Tool; t != nil {
		if r.ToolID == (uuid.UUID{}) || f.Checks != nil || r.Kind != "runtime.tool_result" || r.SourceSequence <= 0 || r.SourceSequence >= r.Sequence ||
			t.Site != "" && (r.Operation != "web.read" || r.Status != "ok" || t.Receipt || !timelineSite(t.Site)) ||
			t.Scope != "" && (!strings.HasPrefix(r.Operation, "file.") || !timelinePath(t.Scope)) || *t == (TimelineTool{}) && r.Operation != "file.search" {
			return false
		}
	}
	if m := f.Money; m != nil {
		if r.AttemptID == (uuid.UUID{}) || !slices.Contains([]string{"", "model", "search"}, r.Purpose) || special ||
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
		!slices.Contains([]string{"give", "take"}, v.Action) || (v.Action == "give") != (r.Kind == "runtime.grant_issued") || !toolRight(v.Right) ||
		!timelineLabel(v.Label) || v.Site != "" && (v.Right != "web" || !timelineSite(v.Site)) || v.Method != "" && (!serviceRight(v.Right) || len(v.Method) > 256)) {
		return false
	}
	if v := f.Service; v != nil && (!slices.Contains([]string{"runtime.service_observed", "runtime.service_cause_changed", "runtime.service_agent_changed", "runtime.service_outage_notice"}, r.Kind) || !refusalToken(v.Provider)) {
		return false
	}
	if c := f.Checks; c != nil && (special || r.Kind != "runtime.tool_result" && r.Kind != "validation.midturn_ended" && r.Kind != "validation.midturn_check_finished" ||
		r.Operation != "checks.run" && r.Purpose != "mid_turn" || c.ToolID != r.ToolID || c.Cause.LiveInHost != nil || c.Cause.RunID != r.ValidationID) {
		return false
	}
	switch f.Notice {
	case "":
		return true
	case "unsupported", "unavailable":
		return !special && *f == (TimelineFacts{Identity: f.Identity, Notice: f.Notice})
	case "answer":
		return r.Kind == "runtime.turn_result" && r.TurnID != (uuid.UUID{}) && r.Join == "" && r.Status == "finished" && r.Output != nil && r.Output.Artifact == "final" && r.Output.Availability == "recorded" && r.Output.SourceSequence == r.Sequence
	case "unknown_effect":
		return (r.Kind == "runtime.work_ended" || r.Kind == "runtime.turn_result" || r.Kind == "runtime.continuation_changed") && r.ToolID != (uuid.UUID{}) && r.SourceSequence > 0 && r.SourceSequence < r.Sequence && r.Status == "unknown_effect" && f.ModelCalls == nil
	case "not_run":
		return (r.Kind == "validation.midturn_ended" || r.Kind == "validation.request_ended") && r.CheckName != "" && f.Checks == nil
	case "refused":
		return strings.HasSuffix(r.Kind, "_receipt") || r.Kind == "validation.receipt" || r.Kind == "runtime.eligibility_changed"
	}
	return false
}

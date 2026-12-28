package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// ToolOwner is the authenticated colony connection, not an agent Session.
type ToolOwner interface {
	ListTools(context.Context, string, *launcher.ToolsAttempt) (launcher.ToolsListResult, error)
	ChangeTools(context.Context, uuid.UUID, launcher.ToolsChange) (launcher.ToolsChangeResult, error)
}

var toolsRightsLine = "Rights: " + strings.Join(launcher.ToolRights(), ", ") + "."
var toolsUsage = "Use /tools, /tools Agent, /tools give Agent RIGHT [in PROJECT] or /tools take Agent RIGHT [in PROJECT]. " + toolsRightsLine + " Nothing was sent."

func parseToolsChange(rest string, fields []string) (launcher.ToolsChange, bool) {
	var a launcher.ToolsChange
	if len(fields) < 3 || fields[0] != "give" && fields[0] != "take" {
		return a, false
	}
	a.Action, a.Agent, a.Right = fields[0], fields[1], fields[2]
	if !slices.Contains(launcher.ToolRights(), a.Right) {
		return a, false
	}
	if len(fields) == 3 {
		return a, true
	}
	region, _, _ := ledger.ToolRightsBundle(a.Right)
	if region != "workspace" || len(fields) < 5 || fields[3] != "in" {
		return a, false
	}
	// Only the first four words are tokens. Spaces inside a name or a
	// path, including repeated spaces, are part of the registered name.
	for _, word := range fields[:4] {
		rest = strings.TrimPrefix(strings.TrimSpace(rest), word)
	}
	a.Project = strings.TrimSpace(rest)
	if len(a.Project) >= 2 && a.Project[0] == '"' && a.Project[len(a.Project)-1] == '"' {
		a.Project = a.Project[1 : len(a.Project)-1]
	}
	return a, a.Project != "" && !strings.Contains(a.Project, `"`)
}

func toolsListJob(q launcher.ToolsList) job {
	return job{command: session.Command{Operation: "tools.list", Arguments: q}}
}

func (r *runner) toolsLine(rest string, fields []string) {
	if !utf8.ValidString(rest) {
		r.toolsNotice(message{}, "outcome=invalid", toolsUsage)
		return
	}
	if len(fields) <= 1 {
		r.pending = append(r.pending, toolsListJob(launcher.ToolsList{Agent: strings.TrimSpace(rest)}))
		return
	}
	a, ok := parseToolsChange(rest, fields)
	if !ok {
		r.toolsNotice(message{}, "outcome=invalid", toolsUsage)
		return
	}
	changing := func(j job) bool { return j.command.Operation == "tools.change" }
	if r.unknownTools != nil {
		r.toolsNotice(message{}, "outcome=unknown", "The earlier /tools command is still unanswered; nothing new was sent. Type /reconnect to find out.")
		return
	}
	if r.running != nil && changing(*r.running) || slices.ContainsFunc(r.pending, changing) {
		r.toolsNotice(message{}, "outcome=busy", "This window is already changing tool rights. Wait for the reply; nothing new was sent.")
		return
	}
	r.pending = append(r.pending, job{command: session.Command{Operation: "tools.change", CommandID: uuid.NewV7(), Arguments: a}})
}

func (j job) tools() bool {
	switch j.command.Arguments.(type) {
	case launcher.ToolsChange, launcher.ToolsList:
		return true
	}
	return false
}

func (j job) runTools(ctx context.Context) (any, error) {
	owner := j.connection.Tools
	if owner == nil {
		return nil, ErrConfig
	}
	if a, ok := j.command.Arguments.(launcher.ToolsChange); ok {
		return owner.ChangeTools(ctx, j.command.CommandID, a)
	}
	a := j.command.Arguments.(launcher.ToolsList)
	return owner.ListTools(ctx, a.Agent, a.Attempt)
}

func (r *runner) toolsNotice(m message, log, plain string) {
	if r.cfg.Format == Log {
		r.logMessage(m, lineIDs{}, "tools", log)
	} else {
		r.report(m, plain)
	}
}

// Save only the original lookup coordinates. No stored command can be
// reissued when a reply or the connection itself is lost.
func (r *runner) lostTools(j job) {
	attempt := &launcher.ToolsAttempt{CommandID: j.command.CommandID, ConnectionID: j.connection.ConnectionID}
	agent := j.command.Arguments.(launcher.ToolsChange).Agent
	r.unknownTools = &launcher.ToolsList{Agent: agent, Attempt: attempt}
	r.toolsNotice(j.metadata(session.CommandResult{}), fmt.Sprintf("command_id=%s connection_id=%s agent=%q outcome=unknown", attempt.CommandID, attempt.ConnectionID, agent),
		"No reply was received, so it is unknown whether "+escape(agent)+"'s rights changed. Type /reconnect to find out; this window won't send the command again.")
}

func (r *runner) toolsLookupFailed(a *launcher.ToolsAttempt, code launcher.Code, advice string) {
	if advice != "" {
		advice += " "
	}
	r.toolsNotice(message{}, fmt.Sprintf("command_id=%s connection_id=%s attempt_state=unknown code=%s", a.CommandID, a.ConnectionID, code),
		"The earlier /tools command couldn't be checked, so its result is still unknown. "+advice+"Type /reconnect to look again.")
}

func (r *runner) toolsResult(j job, result session.CommandResult, err error) {
	m := j.metadata(result)
	q, listing := j.command.Arguments.(launcher.ToolsList)
	if err != nil {
		code := launcher.Code(r.code(err))
		var typed interface {
			OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string)
		}
		var detail launcher.RefusalDetail
		if errors.As(err, &typed) {
			code, detail, _ = typed.OwnerRefusal()
		}
		advice := r.advice(&m, string(code))
		if code == launcher.TooLarge && detail.Reason == "agent_too_large" {
			advice = escape(detail.Name) + " holds more rights than one page can show. Take away rights that are no longer needed, or look at the setup records with /timeline."
		}
		switch {
		case q.Attempt != nil:
			r.toolsLookupFailed(q.Attempt, code, advice)
		case errors.Is(err, ErrConfig):
			r.toolsNotice(m, "outcome=unavailable", "This command isn't available here; nothing was sent. Open a new terminal window.")
		case !listing && code != launcher.NotReady:
			r.lostTools(j)
		default:
			r.toolsNotice(m, fmt.Sprintf("operation=%s outcome=refused code=%s reason=%q agent=%q%s", j.command.Operation, code, detail.Reason, detail.Name, m.extra), advice)
		}
		return
	}
	if !listing {
		r.toolsChanged(m, j.command.Arguments.(launcher.ToolsChange), result.Data.(launcher.ToolsChangeResult))
		return
	}
	page := result.Data.(launcher.ToolsListResult)
	if q.Attempt != nil {
		var text string
		switch page.AttemptState {
		case "applied":
			text = "The earlier /tools command was applied."
			r.unknownTools = nil
		case "not_applied":
			text = "The earlier /tools command wasn't applied; nothing changed. Repeat it if you still want it."
			r.unknownTools = nil
		default:
			text = "The earlier /tools command is still being decided; nothing new was sent. Type /reconnect to look again."
		}
		m.id("command", q.Attempt.CommandID)
		r.toolsNotice(m, fmt.Sprintf("command_id=%s connection_id=%s attempt_state=%s", q.Attempt.CommandID, q.Attempt.ConnectionID, page.AttemptState), text)
		return
	}
	switch {
	case page.AgentUnknown:
		r.toolsNotice(m, fmt.Sprintf("agent=%q outcome=agent_unknown", q.Agent), unknownToolAgent(q.Agent))
	case len(page.Agents) == 0:
		r.toolsNotice(m, "agents=0", "No agents are registered.")
	default:
		for _, a := range page.Agents {
			r.showTools(a)
		}
	}
}

func unknownToolAgent(input string) string {
	return fmt.Sprintf("No agent is called %q; nothing changed. /tools lists the agents.", input)
}

func (r *runner) toolContexts(agent uuid.UUID, coverage launcher.ToolsCoverage) string {
	var names []string
	for _, c := range coverage.Contexts {
		name := escape(c.Title)
		if r.owners[c.ContextID] == agent && r.titles[c.ContextID] == c.Title {
			name = r.title(lineIDs{agent: agent, context: c.ContextID})
		}
		names = append(names, name)
	}
	if n := coverage.MoreContexts; n != 0 {
		label := "other contexts"
		if n == 1 {
			label = "other context"
		}
		names = append(names, fmt.Sprintf("%d %s", n, label))
	}
	return strings.Join(names, ", ")
}

func toolRegion(right, project string) string {
	if project != "" {
		return right + " in " + quoteValue(project)
	}
	return right
}

// Keep each list in a single log field, including escaped titles and IDs.
func toolsLogList(rows any) string {
	raw, _ := json.Marshal(rows)
	return string(raw)
}

func (r *runner) showTools(a launcher.ToolsAgent) {
	m := message{}
	m.id("agent_id", a.AgentID)
	var block strings.Builder
	fmt.Fprintf(&block, "%s:", escape(a.AgentName))
	for _, row := range a.Rights {
		if r.cfg.Format == Log {
			r.logMessage(m, lineIDs{}, "tools", fmt.Sprintf("agent=%q agent_id=%s right=%s project=%q workspace_id=%s grant_id=%s context_id=%s target_context_id=%s task_id=%s prefix=%q operations=%q agent_wide=%t derived=%t contexts=%q more_contexts=%d",
				a.AgentName, a.AgentID, row.Right, row.Project, row.WorkspaceID, row.GrantID, row.ContextID, row.TargetContextID, row.TaskID, row.PathPrefix, strings.Join(row.Operations, ","), row.AgentWide, row.Derived, toolsLogList(row.Contexts), row.MoreContexts))
			continue
		}
		label := toolRegion(row.Right, row.Project)
		if row.PathPrefix != "" {
			label += " [" + quoteValue(row.PathPrefix) + "]"
		}
		if _, bundle, _ := ledger.ToolRightsBundle(row.Right); !slices.Equal(row.Operations, bundle) {
			label += " [" + escape(strings.Join(row.Operations, ", ")) + "]"
		}
		if row.Derived {
			label += " (comes with reading)"
		}
		coverage := "all contexts, also later ones"
		if !row.AgentWide {
			coverage = r.toolContexts(a.AgentID, row.ToolsCoverage)
		}
		fmt.Fprintf(&block, "\n%s: %s", label, coverage)
	}
	other := strings.Join(a.OtherOperations, ", ")
	if r.cfg.Format == Log {
		r.logMessage(m, lineIDs{}, "tools", fmt.Sprintf("agent=%q agent_id=%s contexts=%q more_contexts=%d other_operations=%q", a.AgentName, a.AgentID, toolsLogList(a.Contexts), a.MoreContexts, other))
		return
	}
	if len(a.Rights) == 0 {
		block.WriteString(" no tool rights")
	}
	if other == "" {
		other = "none"
	}
	r.report(m, block.String()+"\nset up separately: "+escape(other))
}

func (r *runner) toolsChanged(m message, request launcher.ToolsChange, v launcher.ToolsChangeResult) {
	m.id("agent_id", v.AgentID)
	m.id("workspace_id", v.WorkspaceID)
	if r.cfg.Format == Log {
		r.logMessage(m, lineIDs{}, "tools", fmt.Sprintf("command_id=%s agent=%q agent_id=%s action=%s right=%s project=%q workspace_id=%s outcome=%s contexts=%q more_contexts=%d checks_stopped=%q colony_upgraded=%t projects=%q replayed=%t",
			m.subject.ID, v.AgentName, v.AgentID, request.Action, v.Right, v.Project, v.WorkspaceID, v.Outcome, toolsLogList(v.Contexts), v.MoreContexts, toolsLogList(v.ChecksStopped), v.ColonyUpgraded, toolsLogList(v.Projects), v.Replayed))
		return
	}
	if v.Replayed {
		r.report(m, "The earlier /tools command was applied. /tools lists the current rights.")
		return
	}
	a := escape(v.AgentName)
	right := toolRegion(v.Right, v.Project)
	contexts := r.toolContexts(v.AgentID, v.ToolsCoverage)
	var names []string
	for _, name := range v.Projects {
		names = append(names, quoteValue(name))
	}
	projects := strings.Join(names, ", ")
	var text string
	switch v.Outcome {
	case "given":
		text = fmt.Sprintf("Given %s. It covers %s, and contexts created later. It is offered from the agent's next turn. Capacity and spending limits are unchanged.", right, contexts)
	case "taken":
		text = fmt.Sprintf("Taken away %s from %s; contexts created later don't get it. The next call is refused, also in a running turn. What was already done stays done.", right, contexts)
		if len(v.ChecksStopped) != 0 {
			var stopped launcher.ToolsCoverage
			seen := make(map[uuid.UUID]bool)
			for _, c := range v.ChecksStopped {
				if seen[c.ContextID] {
					continue
				}
				seen[c.ContextID] = true
				if c.Title == "" {
					stopped.MoreContexts++
				} else {
					stopped.Contexts = append(stopped.Contexts, launcher.ToolsContext{ContextID: c.ContextID, Title: c.Title})
				}
			}
			text += fmt.Sprintf(" Checks came with reading files in %s and stopped there too. /tools give %s checks gives them back on their own.", r.toolContexts(v.AgentID, stopped), a)
		}
	case "already_held":
		text = fmt.Sprintf("Already holds %s in all its contexts, also later ones. Nothing changed.", right)
	case "not_held":
		text = fmt.Sprintf("Doesn't hold %s. Nothing changed.", right)
	case "agent_unknown":
		r.report(m, unknownToolAgent(request.Agent))
		return
	case "project_required":
		if len(v.Projects) == 0 {
			text = "No project is registered. Register one with workspace register while the host is stopped. Nothing changed."
		} else {
			text = fmt.Sprintf("Name the project: /tools give %s %s in PROJECT. Projects: %s. Nothing changed.", a, v.Right, projects)
		}
	case "project_unknown":
		text = fmt.Sprintf("No registered project is called %q. Projects: %s. Nothing changed.", request.Project, projects)
	case "grant_spans_projects":
		text = fmt.Sprintf("%s is set up as one grant across several projects, so it can't be taken for %s alone. Nothing changed. Take %s without a project.", v.Right, quoteValue(v.Project), v.Right)
	case "grant_limit":
		text = "The host holds as many grants as it can record; nothing changed. Take away rights that are no longer needed, then repeat."
	case "too_many_grants":
		text = fmt.Sprintf("%s is held through too many grants to take away at once; nothing changed. Take it one project at a time.", v.Right)
	}
	if v.ColonyUpgraded {
		text += " This change upgraded the colony: older versions of dwarf-harness will no longer open it, but nothing in the colony is lost."
	}
	r.report(m, a+": "+text)
}

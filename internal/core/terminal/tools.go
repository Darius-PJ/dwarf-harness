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
var toolsUsage = "Use /tools, /tools Agent, /tools give Agent RIGHT [in PROJECT] or /tools take Agent RIGHT [in PROJECT]. " + toolsRightsLine + " Nothing was sent. For a folder: /tools give Agent read folder PATH, or change folder PATH. For web: /tools give Agent web SITE, or web all. For search: /tools give Agent search [using MODEL] or /tools take Agent search. For a service: /tools give|take Agent read|change service NAME [ACTION]. Name one action to give change."

func parseToolsChange(rest string, fields []string) (launcher.ToolsChange, bool) {
	var a launcher.ToolsChange
	if len(fields) < 3 || fields[0] != "give" && fields[0] != "take" {
		return a, false
	}
	a.Action, a.Agent, a.Right = fields[0], fields[1], fields[2]
	if !slices.Contains(launcher.ToolRights(), a.Right) {
		return a, false
	}
	if a.Right == "web" {
		if len(fields) != 4 {
			return a, len(fields) == 3 && a.Action == "take"
		}
		if fields[3] == "all" {
			a.Web = &launcher.WebSelector{All: true}
		} else {
			a.Web = &launcher.WebSelector{Site: fields[3]}
		}
		return a, true
	}
	if len(fields) == 3 {
		return a, true
	}
	if a.Right == "search" {
		if a.Action != "give" || len(fields) != 5 || fields[3] != "using" {
			return a, false
		}
		a.Search = &launcher.SearchSelector{Model: fields[4]}
		return a, true
	}
	if fields[3] == "service" && (a.Right == "read" || a.Right == "change") {
		return serviceRightChange(rest, a)
	}
	if fields[3] == "folder" && (a.Right == "read" || a.Right == "change") {
		a.Right = "folder_" + a.Right
		if len(fields) == 4 {
			return a, a.Action == "take"
		}
	} else if region, _, _ := ledger.ToolRightsBundle(a.Right); region != "workspace" || len(fields) < 5 || fields[3] != "in" {
		return a, false
	}
	// Only the first four words are tokens. Spaces inside a name or a
	// path, including repeated spaces, are part of the registered name.
	for _, word := range fields[:4] {
		rest = strings.TrimPrefix(strings.TrimSpace(rest), word)
	}
	path := strings.TrimSpace(rest)
	if len(path) >= 2 && path[0] == '"' && path[len(path)-1] == '"' {
		path = path[1 : len(path)-1]
	}
	if path == "" || strings.Contains(path, `"`) {
		return a, false
	}
	if fields[3] == "folder" {
		a.Folder = &launcher.FolderSelector{Path: path}
	} else {
		a.Project = path
	}
	return a, true
}

func toolsListJob(q launcher.ToolsList) job {
	return job{command: session.Command{Operation: "tools.list", Arguments: q}}
}

func (r *runner) webWarning(m message, agent string) {
	a := escape(agent)
	text := "Allow " + a + " to read all public websites? Nothing has changed yet.\n" +
		"- A page can carry hostile instructions. Its text is marked as untrusted, which lowers this risk and does not remove it.\n" +
		"- " + a + " could send anything it can read to any public site, for example inside an address.\n" +
		"- Until landing checks run in the sandbox, code a misled agent writes in a Git project runs under your own account when you land that change, with your files, stored keys and network in reach.\n\n" +
		"This computer and the local network stay closed unless you list them.\n" +
		"Type /tools confirm to allow it, or /tools cancel to leave things as they are."
	r.toolsNotice(m, "outcome=confirmation_required "+text, text)
	if r.written == nil {
		r.pendingGive = &launcher.ToolsChange{Action: "give", Agent: agent, Right: "web", Web: &launcher.WebSelector{All: true}, AllWebsitesConfirmed: true}
	}
}

func (r *runner) dropGive() {
	r.giveEpoch++
	if p := r.pendingGive; p != nil {
		r.pendingGive = nil
		if p.Service != nil {
			r.toolsNotice(message{}, "outcome=dropped", "The service selection was dropped; no right was given.")
		} else {
			r.toolsNotice(message{}, "outcome=dropped", "The all-websites request was dropped; nothing was sent.")
		}
	}
}

func (r *runner) toolsLine(rest string, fields []string) {
	if !utf8.ValidString(rest) {
		r.toolsNotice(message{}, "outcome=invalid", toolsUsage)
		return
	}
	var a launcher.ToolsChange
	switch strings.TrimSpace(rest) {
	case "cancel":
		r.pendingGive = nil
		r.toolsNotice(message{}, "outcome=cancelled", "Nothing changed; nothing was sent.")
		return
	case "confirm":
		if r.pendingGive == nil {
			r.toolsNotice(message{}, "outcome=no_confirmation", "Nothing is waiting for confirmation, and nothing was given. Run the /tools give command again first.")
			return
		}
		a, r.pendingGive = *r.pendingGive, nil
	default:
		if len(fields) <= 1 {
			r.pending = append(r.pending, toolsListJob(launcher.ToolsList{Agent: strings.TrimSpace(rest)}))
			return
		}
		var ok bool
		a, ok = parseToolsChange(rest, fields)
		if !ok {
			r.toolsNotice(message{}, "outcome=invalid", toolsUsage)
			return
		}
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
	if a.Action == "give" && a.Service != nil && a.Service.ServiceID == (uuid.UUID{}) {
		q := launcher.ToolsPreview{Agent: a.Agent, Right: a.Right, Name: a.Service.Name, Action: a.Service.Action}
		r.pending = append(r.pending, job{giveEpoch: r.giveEpoch, command: session.Command{Operation: "tools.preview", Arguments: q}})
		return
	}
	if a.Action == "give" && a.Web != nil && a.Web.All && !a.AllWebsitesConfirmed {
		if r.running != nil && r.running.reconnect || slices.ContainsFunc(r.pending, func(j job) bool { return j.reconnect }) {
			r.toolsNotice(message{}, "outcome=busy", "This window is reconnecting. Wait for the reply; nothing was sent.")
			return
		}
		r.webWarning(message{}, a.Agent)
		return
	}
	r.pending = append(r.pending, job{command: session.Command{Operation: "tools.change", CommandID: uuid.NewV7(), Arguments: a}})
}

func (j job) tools() bool {
	switch j.command.Arguments.(type) {
	case launcher.ToolsChange, launcher.ToolsList, launcher.ToolsPreview, launcher.ServicesList, launcher.ServicesChange:
		return true
	}
	return false
}

func (j job) runTools(ctx context.Context) (any, error) {
	if j.serviceJob() {
		return j.runService(ctx)
	}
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

func toolsApplied(agent string) string {
	return "The earlier /tools command was applied. /tools " + quoteValue(agent) + " shows what is left."
}

func (r *runner) toolsLookupFailed(a *launcher.ToolsAttempt, code launcher.Code, advice string) {
	if advice != "" {
		advice += " "
	}
	r.toolsNotice(message{}, fmt.Sprintf("command_id=%s connection_id=%s attempt_state=unknown code=%s", a.CommandID, a.ConnectionID, code),
		"The earlier /tools command couldn't be checked, so its result is still unknown. "+advice+"Type /reconnect to look again.")
}

func (r *runner) toolsResult(j job, result session.CommandResult, err error) {
	if j.serviceJob() {
		r.serviceResult(j, result, err)
		return
	}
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
			text = toolsApplied(q.Agent)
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

func toolsFolderLog(f *launcher.ToolsFolder) string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf(" folder=%q path=%q folder_id=%s volume=%s file_id=%s", f.Name, f.Path, f.FolderID, f.Volume, f.File)
}

func folderRight(right, path string) string {
	word := strings.TrimPrefix(right, "folder_")
	if path == "" {
		return word + " in every folder"
	}
	return word + " folder " + folderQuote(path)
}

func (r *runner) showTools(a launcher.ToolsAgent) {
	m := message{}
	m.id("agent_id", a.AgentID)
	var block strings.Builder
	fmt.Fprintf(&block, "%s:", escape(a.AgentName))
	for _, row := range a.Rights {
		if s := row.Service; s != nil {
			m.id("service_id", s.ServiceID)
			label := serviceKind(row.Right) + " at " + escape(s.Name) + " (untrusted action names): " + serviceSelection(s.Actions)
			if r.cfg.Format == Log {
				r.logMessage(m, lineIDs{}, "tools", fmt.Sprintf("agent=%q agent_id=%s grant_id=%s service_id=%s right=%s %s", a.AgentName, a.AgentID, row.GrantID, s.ServiceID, row.Right, label))
			} else {
				block.WriteString("\n" + label)
			}
			continue
		}
		if r.cfg.Format == Log {
			extra := toolsFolderLog(row.Folder)
			if row.Right == "commands" {
				extra = " sandboxed, no network"
			}
			if row.Right == "web" {
				extra = fmt.Sprintf(" site=%q all_public=%t", row.Site, row.AllPublic)
			}
			if row.Right == "search" {
				extra = fmt.Sprintf(" provider=%q model=%q", row.Provider, row.Model)
			}
			r.logMessage(m, lineIDs{}, "tools", fmt.Sprintf("agent=%q agent_id=%s right=%s project=%q workspace_id=%s grant_id=%s context_id=%s target_context_id=%s task_id=%s prefix=%q operations=%q agent_wide=%t derived=%t contexts=%q more_contexts=%d",
				a.AgentName, a.AgentID, row.Right, row.Project, row.WorkspaceID, row.GrantID, row.ContextID, row.TargetContextID, row.TaskID, row.PathPrefix, strings.Join(row.Operations, ","), row.AgentWide, row.Derived, toolsLogList(row.Contexts), row.MoreContexts)+extra)
			continue
		}
		label := toolRegion(row.Right, row.Project)
		if f := row.Folder; f != nil {
			label = folderRight(row.Right, f.Path) + " (agents see " + folderQuote(f.Name) + ")"
		}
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
		if row.Right == "web" {
			site := escape(row.Site)
			if row.AllPublic {
				site = "all public websites"
			}
			fmt.Fprintf(&block, "\nweb   %s   %s", site, coverage)
		} else if row.Right == "search" {
			fmt.Fprintf(&block, "\nsearch   %s / %s   %s", escape(row.Provider), escape(row.Model), coverage)
		} else if row.Right == "commands" {
			fmt.Fprintf(&block, "\ncommands   sandboxed, no network   %s", coverage)
		} else {
			fmt.Fprintf(&block, "\n%s: %s", label, coverage)
		}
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

func searchWarning(a string, v launcher.ToolsChangeResult) string {
	text := fmt.Sprintf("Each search sends the provider the query %[1]s writes and the names of %[1]s's listed public sites; a query can carry anything %[1]s can read. Result addresses are kept to %[1]s's sites. Summaries are written by the provider's model, and Core cannot check which pages they draw on. A search holds up to %[2]s while it runs and costs %[3]s plus the model's tokens, inside the limits already set.",
		a, money(fmt.Sprint(v.HoldMicros)), money(fmt.Sprint(v.FeeMicros)))
	if v.SitesLeft == 0 && !v.AllPublicHeld {
		text += "\n" + a + " has no listed website yet, so a search finds nothing: /tools give " + a + " web SITE"
	}
	return text
}

func commandGrant(a string) string {
	return "Given commands. " + a + " can run programs in a sandbox, on a private copy of a project or folder it may read. Text files a command changed or deleted come back when it ends, only where " + a + " may change files. In a given folder each is recorded and /restore puts them back.\n" +
		"- No network. One command at a time: at most 120 s, a quarter of the processor, 512 MiB, 16 processes.\n" +
		"- A command can't read files that only your account can read. It can read Windows, installed programs and files whose permissions include all app packages. What it prints goes to " + a + "'s model provider and can show your Windows user name.\n" +
		"- Only programs under Windows and Program Files start. Git, Go builds and bash don't work without network.\n" +
		"- The sandbox is not yet qualified against hostile programs. Until landing checks run in the sandbox, code an agent writes in a Git project also runs under your account when you land it."
}

func rightChangeText(action, right string) string {
	if action == "give" {
		return "Given " + right
	}
	return "Taken away " + right
}

func (r *runner) toolsChanged(m message, request launcher.ToolsChange, v launcher.ToolsChangeResult) {
	m.id("agent_id", v.AgentID)
	m.id("workspace_id", v.WorkspaceID)
	if v.Folder != nil {
		m.id("folder_id", v.Folder.FolderID)
	}
	if request.Service != nil && r.serviceRightsChanged(m, request, v) {
		return
	}
	if v.Outcome == "confirmation_required" {
		r.webWarning(m, v.AgentName)
		return
	}
	if r.cfg.Format == Log {
		extra := toolsFolderLog(v.Folder)
		if v.Right == "commands" && v.Outcome == "given" && !v.Replayed {
			extra += " " + commandGrant(escape(v.AgentName))
		}
		if v.CommandStopped {
			extra += " command_stopped=true"
		}
		if v.Right == "web" {
			extra = fmt.Sprintf(" site=%q all=%t suggested_site=%q all_public_held=%t sites_left=%d", v.Site, request.Web != nil && request.Web.All, v.SuggestedSite, v.AllPublicHeld, v.SitesLeft)
		}
		if v.Right == "search" {
			extra = fmt.Sprintf(" provider=%q model=%q candidates=%q hold_micros=%d fee_micros=%d", v.Provider, v.Model, toolsLogList(v.Candidates), v.HoldMicros, v.FeeMicros)
			if v.Outcome == "given" && !v.Replayed {
				extra += " " + searchWarning(escape(v.AgentName), v)
			}
		}
		if v.FolderReason != "" {
			extra += " reason=" + v.FolderReason
		}
		r.logMessage(m, lineIDs{}, "tools", fmt.Sprintf("command_id=%s agent=%q agent_id=%s action=%s right=%s project=%q workspace_id=%s outcome=%s contexts=%q more_contexts=%d checks_stopped=%q colony_upgraded=%t projects=%q replayed=%t",
			m.subject.ID, v.AgentName, v.AgentID, request.Action, v.Right, v.Project, v.WorkspaceID, v.Outcome, toolsLogList(v.Contexts), v.MoreContexts, toolsLogList(v.ChecksStopped), v.ColonyUpgraded, toolsLogList(v.Projects), v.Replayed)+extra)
		return
	}
	if v.Replayed {
		r.report(m, toolsApplied(request.Agent))
		return
	}
	a := escape(v.AgentName)
	right := toolRegion(v.Right, v.Project)
	if request.Service != nil {
		right = serviceKind(v.Right) + " access to " + escape(request.Service.Name)
		if x := request.Service.Action; x != "" && x != "*" {
			right += " for untrusted action " + serviceQuote(x, 128)
		}
	}
	if v.Right == "web" && request.Web != nil {
		if request.Web.All {
			right = "web all"
		} else {
			right = "web " + escape(v.Site)
		}
	}
	if strings.HasPrefix(v.Right, "folder_") {
		var path string
		if request.Folder != nil {
			path = request.Folder.Path
			if v.Folder != nil {
				path = v.Folder.Path
			}
		}
		right = folderRight(v.Right, path)
	}
	contexts := r.toolContexts(v.AgentID, v.ToolsCoverage)
	var names []string
	for _, name := range v.Projects {
		names = append(names, quoteValue(name))
	}
	projects := strings.Join(names, ", ")
	var text string
	switch v.Outcome {
	case "given":
		text = rightChangeText("give", right) + "."
		if v.Right == "search" {
			text = "Given search through " + escape(v.Provider) + " / " + escape(v.Model) + "."
		}
		if v.Right == "commands" {
			text = commandGrant(a)
		}
		if request.Web != nil && request.Web.All {
			text = "Given web all: " + a + " may read all public websites. This computer and the local network still need their own listing."
		}
		if f := v.Folder; f != nil {
			if v.Right == "folder_read" {
				text += " " + a + " can list, search and read text files in it. "
			} else {
				text += " " + a + " can create, change, rename and delete text files in it. Changes go straight into the folder, without checks or your approval. Change does not include read."
				text += "\n- What a file held before a change is kept in the colony, up to 64 MiB in all, so /restore can put it back. That includes files an agent deleted. /changes lists the changes; /changes clear drops the copies."
				text += "\n- A file that another program runs by itself, such as a PowerShell profile or a startup script, is a risk: an agent that can change it can run code under your account."
				text += "\n- Until landing checks run in the sandbox, code an agent writes in a Git project also runs under your account when you land it.\n"
			}
			text += "Agents see it as " + folderQuote(f.Name) + ", not where it is."
		}
		if v.Right == "commands" {
			text += "\n"
		} else {
			text += " "
		}
		text += fmt.Sprintf("It covers %s, and contexts created later. It is offered from the agent's next turn. Capacity and spending limits are unchanged.", contexts)
		if v.Right == "search" {
			text += "\n" + searchWarning(a, v)
		}
		if v.Site != "" && v.AllPublicHeld {
			text += " " + a + " may already read all public websites; this site stays listed if that is taken away."
		}
	case "taken":
		text = rightChangeText("take", right) + " from " + contexts + "; contexts created later don't get it. The next call is refused, also in a running turn. What was already done stays done."
		if v.Site != "" && v.AllPublicHeld {
			text += " All public websites are still allowed, so " + a + " can still read it, as a public website. To restrict " + a + " to listed sites: /tools take " + a + " web all"
		}
		if request.Web != nil && request.Web.All && v.SitesLeft > 0 {
			if v.SitesLeft == 1 {
				text += " 1 listed site stays. /tools take " + a + " web takes that too."
			} else {
				text += fmt.Sprintf(" %d listed sites stay. /tools take %s web takes those too.", v.SitesLeft, a)
			}
		}
		if v.Right == "folder_change" {
			text += " What was changed stays changed; /changes and /restore still work."
		}
		if v.CommandStopped {
			text += " " + a + "'s command was cancelled; none of its files were returned."
		}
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
		if request.Folder != nil {
			text += " /tools " + a + " shows each folder's path as recorded; use that spelling."
		}
	case "search_route_missing":
		r.report(m, "No search profile is installed, so nothing changed. Search runs on your OpenAI account through a route of its own. Stop the host, then: dwarf-harness --colony-dir C route set --context AGENT/CONTEXT --input search-route.json --review-out search-route.review.json, with a context that uses that account. The README's search section describes the file.")
		return
	case "search_route_choice":
		r.report(m, "Several search profiles are installed: "+escape(strings.Join(v.Candidates, ", "))+". Choose one: /tools give "+a+" search using MODEL. Nothing changed.")
		return
	case "search_route_held":
		r.report(m, a+" already searches through "+escape(v.Provider)+" / "+escape(v.Model)+". To change it: /tools take "+a+" search, then give again. Nothing changed.")
		return
	case "site_invalid":
		text = "That isn't a site. A site is http:// or https://, a host name or address, and an optional port, for example https://example.org. Nothing changed."
		if v.SuggestedSite != "" {
			text = "A site is listed without a page address. Use: /tools give " + a + " web " + escape(v.SuggestedSite) + ". Nothing changed."
		}
	case "folder_path_invalid":
		text = `That isn't the full path of an existing folder, for example C:\Work\Notes. Nothing changed.`
	case "folder_not_allowed":
		text = "Folders can be given only on a local NTFS drive on Windows. Nothing changed."
		if v.FolderReason == "protected" {
			text = "That folder can't be given. It may be online only, reached through a link, or a drive's top folder. It may hold or lie inside dwarf-harness's storage or program, your Windows account's AppData, or a repository's Git data. Give an ordinary folder, such as one in Documents. Nothing changed."
		}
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
		if strings.HasPrefix(v.Right, "folder_") {
			text = "Too many grants to take away at once; nothing changed. Take one folder at a time."
		}
		if v.Right == "web" {
			text = "Too many grants to take away at once; nothing changed. Take one site at a time."
		}
	}
	if v.ColonyUpgraded {
		if v.Right == "search" {
			text += "\n"
		} else {
			text += " "
		}
		text += colonyUpgrade
	}
	r.report(m, a+": "+text)
}

package host

import (
	"context"
	"errors"
	"path/filepath"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func (c *connection) dispatchTools(r launcher.Request) {
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		h := c.host
		h.mu.Lock()
		if h.status.State != "ready" {
			h.mu.Unlock()
			c.respond(r, launcher.NotReady, nil)
			return
		}
		h.submissions.Add(1)
		h.mu.Unlock()
		defer h.submissions.Done()

		projects := projectNames{names: []string{}}
		list, listing := r.Arguments.(launcher.ToolsList)
		change, changing := r.Arguments.(launcher.ToolsChange)
		if listing && list.Attempt == nil || changing && change.Service == nil && change.Right != "folder_read" && change.Right != "folder_change" && change.Right != "web" && change.Right != "search" && change.Right != "commands" {
			registered, err := h.composition.Workspace.ListWorkspaces()
			if err != nil {
				c.respondError(r, refusalCode(err), nil, err)
				return
			}
			projects = toolProjects(registered)
		}
		var result any
		var err error
		switch a := r.Arguments.(type) {
		case launcher.ServicesList:
			result, err = c.listServices(a)
		case launcher.ServicesChange:
			result, err = c.changeServices(r.CommandID, a)
		case launcher.ToolsPreview:
			result, err = c.previewTools(a)
		case launcher.ToolsList:
			result, err = c.listTools(a, projects)
		case launcher.ToolsChange:
			result, err = c.changeTools(r.CommandID, a, projects)
		case launcher.FolderChanges:
			result, err = c.folderChanges(a)
		case launcher.FolderRestore:
			result, err = c.folderRestore(r.CommandID, a)
		case launcher.FolderForget:
			var out launcher.FolderForgetResult
			out.Count, out.Bytes, err = h.composition.Service.ClearFolderCopies(context.Background())
			result = out
		}
		if errors.Is(err, agents.ErrRevision) {
			c.respond(r, launcher.StalePage, nil)
			return
		}
		if err != nil {
			c.respondError(r, refusalCode(err), nil, err)
			return
		}
		if page, ok := result.(launcher.ToolsListResult); ok {
			c.respondToolsList(r, page)
			return
		}
		c.respond(r, launcher.OK, result)
	}()
}

// Reserve the writer's full sequence width. Try the requested page first,
// then find the largest whole-agent prefix that fits, including its cursor.
func (c *connection) respondToolsList(r launcher.Request, page launcher.ToolsListResult) {
	response := &launcher.Response{
		Envelope: launcher.Envelope{Version: launcher.DraftVersion, ConnectionID: c.id, Seq: 1<<63 - 1, Kind: "response"},
		RPCID:    r.RPCID, Code: launcher.OK, Last: true,
	}
	agents := page.Agents
	lo, hi := 0, len(agents)
	for n := hi; ; n = (lo + hi + 1) / 2 {
		if n < len(agents) {
			page.Agents = agents[:n]
			page.NextAgentID = agents[n-1].AgentID
		}
		response.Result = page
		_, err := launcher.Encode(*response, r.Operation)
		switch {
		case err == nil:
			lo = n
			if lo == hi {
				c.enqueue(outbound{response: response, operation: r.Operation})
				return
			}
		case !errors.Is(err, launcher.ErrTooLarge) || n == 0:
			c.respond(r, refusalCode(err), nil)
			return
		case n == 1:
			response.Code, response.Result = launcher.TooLarge, nil
			response.Refusal = &launcher.RefusalDetail{Class: "tools", Reason: "agent_too_large", Name: agents[0].AgentName, Operation: r.Operation}
			c.enqueue(outbound{response: response, operation: r.Operation})
			return
		default:
			hi = n - 1
		}
	}
}

type projectNames struct {
	labels map[uuid.UUID]string
	ids    map[string]uuid.UUID
	names  []string
}

// The registered Git common directory is the repository itself for a
// bare repository, and usually its .git directory for a working tree.
// Resolve only strings. Never probe or follow a path from the request.
func toolProjects(registered []workspace.Workspace) projectNames {
	p := projectNames{labels: make(map[uuid.UUID]string), ids: make(map[string]uuid.UUID), names: []string{}}
	counts := make(map[string]int)
	for _, w := range registered {
		path := filepath.FromSlash(w.CommonDir)
		if filepath.Base(path) == ".git" {
			path = filepath.Dir(path)
		}
		p.labels[w.ID] = path
		counts[filepath.Base(path)]++
	}
	for _, w := range registered {
		path := p.labels[w.ID]
		name := filepath.Base(path)
		if counts[name] > 1 {
			name = path
		}
		p.labels[w.ID] = name
		p.ids[path], p.ids[name] = w.ID, w.ID
		p.names = append(p.names, name)
	}
	return p
}

func toolsFolder(f ledger.ToolRightsFolder, name string) *launcher.ToolsFolder {
	if f.FolderID == (uuid.UUID{}) {
		return nil
	}
	return &launcher.ToolsFolder{FolderID: f.FolderID, Name: name, Platform: f.Platform, Path: f.Path, Volume: f.Volume, File: f.File}
}

func toolCoverage(src agents.ToolRightsCoverage) launcher.ToolsCoverage {
	out := launcher.ToolsCoverage{Contexts: make([]launcher.ToolsContext, len(src.Contexts)), MoreContexts: src.MoreContexts}
	for i, ctx := range src.Contexts {
		out.Contexts[i] = launcher.ToolsContext(ctx)
	}
	return out
}

func (c *connection) listTools(a launcher.ToolsList, projects projectNames) (launcher.ToolsListResult, error) {
	q := agents.ToolRightsList{Agent: a.Agent, AfterAgentID: a.AfterAgentID, Limit: int(a.Limit)}
	if a.ThroughSeq != nil {
		through := uint64(*a.ThroughSeq)
		q.ThroughSequence = &through
	}
	var deciding bool
	if a.Attempt != nil {
		q.Attempt = a.Attempt.CommandID
		deciding = c.host.welcomed(a.Attempt.ConnectionID)
	}
	page, err := c.host.composition.Service.ListToolRights(c.ctx, q)
	if err != nil {
		return launcher.ToolsListResult{}, err
	}
	out := launcher.ToolsListResult{Agents: []launcher.ToolsAgent{}, AgentUnknown: page.AgentUnknown, ThroughSeq: int64(page.ThroughSequence)}
	if a.Attempt != nil {
		switch {
		case page.Applied:
			out.AttemptState = "applied"
		case deciding:
			out.AttemptState = "deciding"
		default:
			out.AttemptState = "not_applied"
		}
		// A lost reply must be resolvable even if one agent's rights
		// alone would exceed the frame limit.
		return out, nil
	}
	out.NextAgentID = page.NextAgentID
	for _, agent := range page.Agents {
		view := launcher.ToolsAgent{
			AgentID: agent.AgentID, AgentName: agent.AgentName, ToolsCoverage: toolCoverage(agent.ToolRightsCoverage),
			Rights: []launcher.ToolsRight{}, OtherOperations: append([]string{}, agent.OtherOperations...),
		}
		for _, row := range agent.Rights {
			view.Rights = append(view.Rights, launcher.ToolsRight{
				GrantID: row.GrantID, WorkspaceID: row.WorkspaceID, Project: projects.labels[row.WorkspaceID],
				Folder: toolsFolder(row.Folder, row.FolderName), Site: row.Site, AllPublic: row.AllPublic,
				Service:  wireSelection(row.Service, row.ServiceStatus),
				Provider: row.Provider, Model: row.Model,
				ContextID: row.ContextID, TargetContextID: row.TargetContextID, TaskID: row.TaskID,
				Right: row.Right, PathPrefix: row.PathPrefix, Operations: row.Operations,
				AgentWide: row.AgentWide, Derived: row.Derived, ToolsCoverage: toolCoverage(row.ToolRightsCoverage),
			})
		}
		out.Agents = append(out.Agents, view)
	}
	return out, nil
}

func (c *connection) changeTools(id uuid.UUID, a launcher.ToolsChange, projects projectNames) (launcher.ToolsChangeResult, error) {
	out := launcher.ToolsChangeResult{
		AgentName: a.Agent, Right: a.Right, Project: a.Project, Projects: projects.names,
		ToolsCoverage: launcher.ToolsCoverage{Contexts: []launcher.ToolsContext{}}, ChecksStopped: []launcher.ToolsChecksStopped{},
	}
	region, _, _ := ledger.ToolRightsBundle(a.Right)
	needsProject := a.Action == "give" && region == "workspace"
	if len(projects.names) == 0 && (a.Project != "" || needsProject) {
		out.Outcome = "project_required"
		return out, nil
	}
	if a.Project != "" {
		out.WorkspaceID = projects.ids[filepath.FromSlash(a.Project)]
		if out.WorkspaceID == (uuid.UUID{}) {
			out.Outcome = "project_unknown"
			return out, nil
		}
	} else if needsProject {
		if len(projects.names) != 1 {
			out.Outcome = "project_required"
			return out, nil
		}
		out.WorkspaceID = projects.ids[projects.names[0]]
	}
	out.Project = projects.labels[out.WorkspaceID]
	change := agents.ToolRightsChange{
		CommandID: id, Agent: a.Agent, Action: a.Action, Right: a.Right, WorkspaceID: out.WorkspaceID,
	}
	if a.Folder != nil {
		change.FolderPath = a.Folder.Path
	}
	if a.Web != nil {
		change.Web = &agents.ToolWebSelector{Site: a.Web.Site, All: a.Web.All}
		change.AllWebsitesConfirmed = a.AllWebsitesConfirmed
	}
	if a.Search != nil {
		change.Search = &agents.ToolSearchSelector{Model: a.Search.Model}
	}
	if a.Service != nil {
		if err := c.serviceSelector(&change, a.Service); err != nil {
			out.Outcome = "service_refused"
			out.ServiceCause, err = serviceCause(err)
			return out, err
		}
	}
	result, err := c.host.composition.Service.ChangeToolRights(context.Background(), change)
	if a.Service != nil {
		if result.Outcome == agents.ToolsConfirmationRequired && err == nil {
			err = agents.OnlineFailure("service_catalogue_changed")
		}
		if err != nil {
			out.Outcome = "service_refused"
			out.ServiceCause, err = serviceCause(err)
			return out, err
		}
		out.Service = wireSelection(result.Service, nil)
		out.MoreServiceActions = result.MoreServiceActions
		for _, pin := range result.Collateral {
			out.Collateral = append(out.Collateral, wirePin(pin))
		}
	}
	if err != nil {
		return launcher.ToolsChangeResult{}, err
	}
	out.Outcome, out.AgentID = string(result.Outcome), result.AgentID
	out.Site, out.SuggestedSite = result.Site, result.SuggestedSite
	out.Provider, out.Model, out.Candidates = result.Provider, result.Model, result.Candidates
	out.HoldMicros, out.FeeMicros = result.HoldMicros, result.FeeMicros
	out.AllPublicHeld, out.SitesLeft = result.PublicAccessRemains(), result.SitesLeft
	out.Folder, out.FolderReason = toolsFolder(result.Folder, result.FolderName), result.FolderReason
	if result.AgentName != "" {
		out.AgentName = result.AgentName
	}
	out.ColonyUpgraded, out.Replayed = result.ColonyUpgraded, result.Replayed
	out.CommandStopped = result.CommandStopped
	out.ToolsCoverage = toolCoverage(result.ToolRightsCoverage)
	for _, stopped := range result.ChecksStopped {
		out.ChecksStopped = append(out.ChecksStopped, launcher.ToolsChecksStopped{
			WorkspaceID: stopped.WorkspaceID, Project: projects.labels[stopped.WorkspaceID], ContextID: stopped.ContextID, Title: stopped.Title,
		})
	}
	return out, nil
}

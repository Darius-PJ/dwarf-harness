package agents

import (
	"context"
	"math"
	"slices"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func (s *Service) currentChain(ctx context.Context, reads *historyReadSet, origin ledger.Origin, id uuid.UUID, through uint64) ([]grantRules, error) {
	if !s.p.registeredOrigin(origin) {
		return nil, ErrNotBound
	}
	var chain []grantRules
	seen := map[uuid.UUID]bool{}
	for id != (uuid.UUID{}) {
		if seen[id] {
			return nil, ErrDenied
		}
		seen[id] = true
		grant, found, err := s.loadGrant(ctx, reads, id, through)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, ErrDenied
		}
		rule := grant.rules()
		if !validGrant(rule) || rule.revoked {
			return nil, ErrDenied
		}
		if len(chain) == 0 && !grant.heldBy(bindingOf(origin)) {
			return nil, ErrDenied
		}
		// Resolve an agent region for this caller, never the issuer's
		// General context. A missing assignment covers no concrete task.
		if grant.agentGrant != nil {
			rule.grantee = bindingOf(origin)
			switch rule.region.Kind {
			case "workspace":
				rule.resources = []ledger.Resource{{Kind: "workspace", WorkspaceID: rule.region.WorkspaceID, Binding: ledger.Binding(rule.grantee)}}
			case "assigned_task":
				task, bound, err := s.contextTask(ctx, reads, origin, through)
				if err != nil {
					return nil, err
				}
				if bound && task.record.Assignment != nil && task.record.Assignment.Assignee == ledger.Binding(rule.grantee) {
					rule.resources = []ledger.Resource{{Kind: "task", TaskID: task.record.TaskID}}
				}
			}
		}
		if rule.task != (ledger.TaskBinding{}) {
			task, found, err := s.loadTask(ctx, reads, rule.task.TaskID, through)
			if err != nil {
				return nil, err
			}
			if !found || task.record.Assignment == nil || task.record.Assignment.AssignmentID != rule.task.AssignmentID || task.record.Assignment.Generation != rule.task.Generation {
				return nil, ErrDenied
			}
		}
		if len(chain) > 0 && !grantAttenuates(rule, chain[len(chain)-1]) {
			return nil, ErrDenied
		}
		chain = append(chain, rule)
		id = rule.parent
	}
	if len(chain) == 0 {
		return nil, ErrDenied
	}
	return chain, nil
}

func (s *Service) authorize(ctx context.Context, reads *historyReadSet, origin ledger.Origin, grant uuid.UUID, operation string, targets []ledger.Resource, recipients []Binding, size int64, through uint64) ([]grantRules, error) {
	chain, err := s.currentChain(ctx, reads, origin, grant, through)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 || chain[0].region.Kind == "folder" || chain[0].region.Kind == "web" || chain[0].region.Kind == "search" || chain[0].region.Kind == "command" || chain[0].region.Kind == "service" {
		return nil, ErrDenied
	}
	request := authorityRequest{grant: grant, origin: bindingOf(origin), operation: operation, dataClass: resourceClass(targets[0].Kind), targets: targets, recipients: recipients, bytes: size, task: chain[0].task}
	if !chainAuthorizes(chain, request) {
		return nil, ErrDenied
	}
	if operation != "private.read" && operation != "context.inspect" && operation != "turn.inspect" {
		if err := s.checkBoundTask(ctx, reads, origin, through); err != nil {
			return nil, err
		}
	}
	return chain, nil
}

func (s *Service) checkBoundTask(ctx context.Context, reads *historyReadSet, origin ledger.Origin, through uint64) error {
	task, bound, err := s.contextTask(ctx, reads, origin, through)
	if err != nil {
		return err
	}
	if bound && (task.record.Assignment == nil || task.record.Assignment.Assignee.ContextID != origin.ContextID) {
		return ErrDenied
	}
	return nil
}

// A folder is never a workspace resource. One live chain must name this
// folder and still hold this operation for the calling context.
func (s *Service) authorizeFolder(ctx context.Context, reads *historyReadSet, origin ledger.Origin, grant uuid.UUID, operation string, folder uuid.UUID, through uint64) error {
	chain, err := s.currentChain(ctx, reads, origin, grant, through)
	if err != nil {
		return err
	}
	region := chain[0].region
	if region.Kind != "folder" || region.Folder.FolderID != folder || !chainHolds(chain, operation) {
		return ErrDenied
	}
	return s.checkBoundTask(ctx, reads, origin, through)
}

// Replay checks the recorded grant only. Producers additionally check the
// parsed origin, with locality established outside every Core lock.
func (s *Service) authorizeWeb(ctx context.Context, reads *historyReadSet, origin ledger.Origin, grant uuid.UUID, site *webSiteCheck, through uint64) error {
	chain, err := s.currentChain(ctx, reads, origin, grant, through)
	if err != nil {
		return err
	}
	region := chain[0].region
	if region.Kind != "web" || !chainHolds(chain, "web.read") {
		return ErrDenied
	}
	if err := s.checkBoundTask(ctx, reads, origin, through); err != nil {
		return err
	}
	if site == nil || region.Access == "site" && region.Origin == site.origin || region.Access == "all_public" && !site.local {
		return nil
	}
	return errWebUnlisted
}

func chainScopes(origin ledger.Origin, chain []grantRules) ([]ledger.ScopeKey, error) {
	ids := make([]uuid.UUID, len(chain))
	for i, grant := range chain {
		ids[i] = grant.id
	}
	return budgetScopes(bindingOf(origin), ids)
}

func (s *Service) canInspectTask(ctx context.Context, reads *historyReadSet, origin ledger.Origin, id uuid.UUID, through uint64) (bool, error) {
	for grantID, grant := range s.p.grants {
		if !grant.heldBy(bindingOf(origin)) || grant.rules().dataClass != "task" {
			continue
		}
		_, err := s.authorize(ctx, reads, origin, grantID, "task.inspect", []ledger.Resource{{Kind: "task", TaskID: id}}, nil, 0, through)
		if err == ErrDenied {
			continue
		}
		if err != nil {
			return false, err
		}
		task, found, err := s.loadTask(ctx, reads, id, through)
		return found && slices.Contains(task.record.Audience, origin.AgentID), err
	}
	return false, nil
}

// A subject check is an intersection with mutation authority, never a union of
// partial grants. Each candidate independently authorizes the complete read.
// The artifact's source names its task: the source is resolved once, at the
// first task resource the caller may inspect, and only a resource naming that
// task loads the task.
func (s *Service) artifactAuthority(ctx context.Context, reads *historyReadSet, origin ledger.Origin, artifact ledger.ArtifactRef, selected uuid.UUID, through uint64, sources map[int64]ledger.Record) ([]grantRules, error) {
	description := sources == nil && s.replayTaskDescription(ctx, reads, artifact, through)
	if !description {
		if err := s.midTurnArtifactAuthority(ctx, reads, artifact, through); err != nil {
			return nil, err
		}
		if err := s.validationArtifactAuthority(ctx, reads, origin, artifact, through); err != nil {
			return nil, err
		}
	}
	var definition ledger.RuntimeTaskChanged // zero TaskID: the source names no task
	resolved := false
	for grantID, grant := range s.p.grants {
		if selected != (uuid.UUID{}) && grantID != selected || !grant.heldBy(bindingOf(origin)) {
			continue
		}
		class := grant.rules().dataClass
		if class == "artifact" {
			chain, err := s.authorize(ctx, reads, origin, grantID, "artifact.read", []ledger.Resource{{Kind: "artifact", Artifact: artifact}}, nil, artifact.Bytes, through)
			if err == nil {
				return chain, nil
			}
			if err != ErrDenied {
				return nil, err
			}
		}
		if class != "task" {
			continue
		}
		current, err := s.currentChain(ctx, reads, origin, grantID, through)
		if err == ErrDenied {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, resource := range current[0].resources {
			if resource.Kind != "task" || resource.TaskID == (uuid.UUID{}) {
				continue
			}
			chain, err := s.authorize(ctx, reads, origin, grantID, "task.inspect", []ledger.Resource{resource}, nil, artifact.Bytes, through)
			if err == ErrDenied {
				continue
			}
			if err != nil {
				return nil, err
			}
			// Only the creating sequence ties the authorized task to this
			// source. Two tasks can have identical description bytes.
			if !resolved && description {
				if task, ok := s.p.tasks[resource.TaskID]; ok && listDescription(task) == artifact {
					definition, resolved = task.record, true
				}
			}
			if !resolved {
				resolved = true
				source, found := sources[artifact.SourceSequence]
				if sources == nil {
					if source, found, err = s.sourceRecord(ctx, reads, artifact.SourceSequence, through); err != nil {
						return nil, err
					}
				}
				if found && source.Type == ledger.TypeRuntimeTaskChanged {
					if definition, err = ledger.DecodeRuntimeTaskChanged(source.Payload); err != nil {
						return nil, err
					}
				}
			}
			if definition.TaskID != resource.TaskID {
				continue
			}
			task, found, err := s.loadTask(ctx, reads, resource.TaskID, through)
			if err != nil {
				return nil, err
			}
			if !found || !slices.Contains(task.record.Audience, origin.AgentID) || task.record.Description.SHA256 != artifact.SHA256 || task.record.Description.Bytes != artifact.Bytes {
				continue
			}
			if definition.Description == task.record.Description {
				return chain, nil
			}
		}
	}
	return nil, ErrDenied
}

func (s *Service) subjectAuthorized(ctx context.Context, reads *historyReadSet, actor string, origin ledger.Origin, subject *ledger.SubjectRef, through uint64) error {
	if subject == nil {
		return nil
	}
	if !validTaskSubject(*subject) {
		return ErrDenied
	}
	if actor != "owner" {
		if _, err := s.artifactAuthority(ctx, reads, origin, subject.Artifact, uuid.UUID{}, through, nil); err != nil {
			return err
		}
	}
	return s.verifyArtifactSource(ctx, reads, subject.Artifact, through)
}

func grantArguments(p ledger.RuntimeGrantIssued) ledger.GrantIssueArguments {
	return ledger.GrantIssueArguments{GrantID: p.GrantID, Grantee: p.Grantee, ParentGrantID: p.ParentGrantID, Operations: p.Operations, Resources: p.Resources, DataClass: p.DataClass, Recipients: p.Recipients, Limits: p.Limits, DelegationDepth: p.DelegationDepth, Lifetime: p.Lifetime, TaskBinding: p.TaskBinding}
}

func (s *Service) planGrant(ctx context.Context, reads *historyReadSet, g *scopedGroup, first uint64) (scopedPlan, []grantRules, error) {
	sub := g.receipt.Submission
	plan := scopedPlan{authority: s.p.authority}
	if sub.Expected.AuthorityVersion == nil {
		return plan, nil, ErrInvalid
	}
	if *sub.Expected.AuthorityVersion != s.p.authority || s.p.authority == math.MaxInt64 {
		return plan, nil, &RevisionError{Expected: uint64(*sub.Expected.AuthorityVersion), Current: uint64(s.p.authority)}
	}
	through := first - 1
	var chain []grantRules
	var err error
	if g.issue != nil {
		p := *g.issue
		if p.ExpectedAuthorityVersion != s.p.authority || p.AuthorityVersion != s.p.authority+1 || !sameScopedValue(grantArguments(p), sub.Arguments) || !sameScopedValue(sub.Target, p.Resources[0]) {
			return plan, nil, ErrInvalid
		}
		if _, found, err := s.loadGrant(ctx, reads, p.GrantID, through); err != nil {
			return plan, nil, err
		} else if found {
			return plan, nil, ErrInvalid
		}
		if s.p.contexts[p.Grantee.ContextID] != p.Grantee.AgentID {
			return plan, nil, ErrNotBound
		}
		for _, recipient := range p.Recipients {
			if s.p.contexts[recipient.ContextID] != recipient.AgentID {
				return plan, nil, ErrNotBound
			}
		}
		for _, resource := range p.Resources {
			registered, err := s.registeredResource(ctx, reads, resource, through)
			if err != nil {
				return plan, nil, err
			}
			if !registered {
				return plan, nil, ErrUnavailable
			}
		}
		if p.TaskBinding != nil {
			task, found, err := s.loadTask(ctx, reads, p.TaskBinding.TaskID, through)
			if err != nil {
				return plan, nil, err
			}
			if !found || task.record.Assignment == nil || task.record.Assignment.AssignmentID != p.TaskBinding.AssignmentID || task.record.Assignment.Generation != p.TaskBinding.Generation {
				return plan, nil, ErrDenied
			}
			plan.dependencies = append(plan.dependencies, task)
		}
		grant := grantState{definition: p, issuer: sub.Actor, origin: sub.Origin, sequence: first + uint64(g.effectIndex)}
		if sub.Actor == "owner" {
			if p.ParentGrantID != (uuid.UUID{}) || sub.GrantID != (uuid.UUID{}) {
				return plan, nil, ErrInvalid
			}
		} else {
			if p.ParentGrantID != sub.GrantID {
				return plan, nil, ErrDenied
			}
			chain, err = s.authorize(ctx, reads, sub.Origin, sub.GrantID, "grant.issue", p.Resources, grant.rules().recipients, 0, through)
			if err != nil {
				return plan, nil, err
			}
			if !grantAttenuates(chain[0], grant.rules()) {
				return plan, nil, ErrDenied
			}
			for _, operation := range p.Operations {
				if !chainHolds(chain, operation) {
					return plan, nil, ErrDenied
				}
			}
		}
		plan.grant = &grant
		plan.budget = map[ledger.ScopeKey]budgetAccount{{Kind: "grant", ID: p.GrantID}: {version: 1, configured: true, limits: p.Limits}}
	} else {
		p := *g.revoke
		if p.ExpectedAuthorityVersion != s.p.authority || p.AuthorityVersion != s.p.authority+1 || !sameScopedValue(sub.Arguments, ledger.GrantRevokeArguments{GrantID: p.GrantID}) {
			return plan, nil, ErrInvalid
		}
		grant, found, err := s.loadGrant(ctx, reads, p.GrantID, through)
		if err != nil {
			return plan, nil, err
		}
		if !found {
			return plan, nil, ErrUnavailable
		}
		if grant.agentGrant != nil {
			return plan, nil, ErrDenied
		}
		if grant.revoked {
			return plan, nil, ErrAlreadyRevoked
		}
		if !sameScopedValue(sub.Target, grant.definition.Resources[0]) {
			return plan, nil, ErrInvalid
		}
		if sub.Actor == "agent" {
			if grant.issuer != "agent" || grant.origin != sub.Origin {
				return plan, nil, ErrDenied
			}
			chain, err = s.authorize(ctx, reads, sub.Origin, sub.GrantID, "grant.revoke", grant.definition.Resources, grant.rules().recipients, 0, through)
			if err != nil {
				return plan, nil, err
			}
		} else if sub.GrantID != (uuid.UUID{}) {
			return plan, nil, ErrInvalid
		}
		grant.revoked = true
		plan.grant = &grant
	}
	plan.authority++
	if g.receipt.Version != plan.authority {
		return plan, nil, ErrInvalid
	}
	return plan, chain, nil
}

func (s *Service) planConfiguration(g *scopedGroup) (scopedPlan, error) {
	plan := scopedPlan{authority: s.p.authority}
	p, sub := *g.config, g.receipt.Submission
	account := s.p.book.accounts[p.Scope]
	if account.version != p.ExpectedVersion {
		return plan, &RevisionError{Expected: uint64(p.ExpectedVersion), Current: uint64(account.version)}
	}
	context := sub.Origin.ContextID
	if p.Scope.Kind == "agent" {
		if _, ok := s.p.agents[p.Scope.ID]; !ok {
			return plan, ErrNotBound
		}
	} else if p.Scope.Kind == "context" {
		if _, ok := s.p.contexts[p.Scope.ID]; !ok {
			return plan, ErrNotBound
		}
		context = p.Scope.ID
	}
	owner := s.p.contexts[context]
	target := ledger.Resource{Kind: "context", Binding: ledger.Binding{AgentID: owner, ContextID: context}, Scope: "context", Slots: []string{}}
	if sub.GrantID != (uuid.UUID{}) || !sameScopedValue(sub.Target, target) || sub.Expected.Version != account.version || !sameScopedValue(sub.Arguments, ledger.CapacityArguments{Scope: p.Scope, Limits: p.Limits}) || g.receipt.Version != p.Version {
		return plan, ErrInvalid
	}
	account.configured, account.version, account.limits = true, p.Version, p.Limits
	plan.budget = map[ledger.ScopeKey]budgetAccount{p.Scope: account}
	return plan, nil
}

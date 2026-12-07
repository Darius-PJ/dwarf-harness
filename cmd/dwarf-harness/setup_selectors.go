package main

import (
	"context"
	"encoding/json"
	"strings"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
)

func resolveSetupAgent(ctx context.Context, services setup.Services, selector string) (agents.SetupIdentity, error) {
	failure := commandFailure("review_invalid", "agent", "agent create --input --review-out", setup.Target{Kind: "agent"})
	snapshot, err := services.Agents.OwnerSetupSnapshot(ctx)
	if err != nil {
		return agents.SetupIdentity{}, err
	}
	var result agents.SetupIdentity
	for _, identity := range snapshot.Contexts {
		if !identity.General || identity.Directory != selector && identity.AgentID.String() != selector {
			continue
		}
		if result.AgentID != (uuid.UUID{}) {
			return agents.SetupIdentity{}, failure
		}
		result = identity
	}
	if result.AgentID == (uuid.UUID{}) {
		return result, failure
	}
	return result, nil
}

func prepareNamedSetupInput(ctx context.Context, services setup.Services, operation string, members map[string]json.RawMessage, selector, agentSelector string) (bool, error) {
	invalid := func(member string) error {
		return commandFailure("review_invalid", member, operation+" --input --review-out", setup.Target{})
	}
	binding := func(raw json.RawMessage) (json.RawMessage, error) {
		if services.Agents == nil {
			return nil, invalid("origin")
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			var b agents.Binding
			if strings.Contains(text, "/") {
				var err error
				b, err = resolveSetupContext(ctx, services, text)
				if err != nil {
					return nil, err
				}
			} else {
				id, err := resolveSetupAgent(ctx, services, text)
				if err != nil {
					return nil, err
				}
				b = id.Binding
			}
			return json.Marshal(ledger.Binding{AgentID: b.AgentID, ContextID: b.ContextID})
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil || object == nil {
			return nil, invalid("binding")
		}
		var agent, contextName string
		if json.Unmarshal(object["agent_id"], &agent) != nil {
			return nil, invalid("agent_id")
		}
		identity, err := resolveSetupAgent(ctx, services, agent)
		if err != nil {
			return nil, err
		}
		selected := identity.Binding
		if value, exists := object["context_id"]; exists {
			if json.Unmarshal(value, &contextName) != nil {
				return nil, invalid("context_id")
			}
			selected, err = resolveSetupContext(ctx, services, identity.AgentID.String()+"/"+contextName)
			if err != nil {
				return nil, err
			}
		}
		object["agent_id"], _ = json.Marshal(selected.AgentID)
		object["context_id"], _ = json.Marshal(selected.ContextID)
		return json.Marshal(object)
	}
	originSelector := operation == "grant issue" || operation == "capacity configure" || operation == "spend set" || operation == "credential revoke"
	if originSelector && (selector != "" || agentSelector != "") {
		var selected agents.Binding
		if selector != "" {
			var err error
			selected, err = resolveSetupContext(ctx, services, selector)
			if err != nil {
				return true, err
			}
		}
		if agentSelector != "" {
			identity, err := resolveSetupAgent(ctx, services, agentSelector)
			if err != nil {
				return true, err
			}
			if selector != "" && selected.AgentID != identity.AgentID {
				return true, invalid("origin")
			}
			if selector == "" {
				selected = identity.Binding
			}
		}
		origin := ledger.Binding{AgentID: selected.AgentID, ContextID: selected.ContextID}
		if supplied, ok := members["origin"]; ok {
			resolved, err := binding(supplied)
			if err != nil {
				return true, err
			}
			var previous ledger.Binding
			if json.Unmarshal(resolved, &previous) != nil || previous != origin {
				return true, invalid("origin")
			}
		}
		members["origin"], _ = json.Marshal(origin)
	}
	if value, ok := members["origin"]; ok {
		resolved, err := binding(value)
		if err != nil {
			return originSelector, err
		}
		members["origin"] = resolved
	}
	if operation == "task create" {
		if value, ok := members["audience"]; ok {
			var names []string
			if json.Unmarshal(value, &names) != nil {
				return false, invalid("audience")
			}
			ids := make([]uuid.UUID, len(names))
			for n, name := range names {
				identity, err := resolveSetupAgent(ctx, services, name)
				if err != nil {
					return false, err
				}
				ids[n] = identity.AgentID
			}
			members["audience"], _ = json.Marshal(ids)
		}
		if value, ok := members["assignment"]; ok {
			var assignment map[string]json.RawMessage
			if json.Unmarshal(value, &assignment) != nil {
				return false, invalid("assignment")
			}
			resolved, err := binding(assignment["assignee"])
			if err != nil {
				return false, err
			}
			assignment["assignee"] = resolved
			members["assignment"], _ = json.Marshal(assignment)
		}
	}
	if operation == "capacity configure" || operation == "spend set" {
		var scope map[string]json.RawMessage
		if json.Unmarshal(members["scope"], &scope) != nil {
			return originSelector, invalid("scope")
		}
		var kind string
		_ = json.Unmarshal(scope["kind"], &kind)
		if kind == "agent" {
			var name string
			if json.Unmarshal(scope["id"], &name) != nil {
				return originSelector, invalid("scope.id")
			}
			identity, err := resolveSetupAgent(ctx, services, name)
			if err != nil {
				return originSelector, err
			}
			scope["id"], _ = json.Marshal(identity.AgentID)
			members["scope"], _ = json.Marshal(scope)
		}
	}
	if operation == "grant issue" {
		var spec map[string]json.RawMessage
		if json.Unmarshal(members["spec"], &spec) != nil || spec == nil {
			return true, invalid("spec")
		}
		if _, ok := spec["grant_id"]; !ok {
			spec["grant_id"], _ = json.Marshal(uuid.NewV7())
		}
		resolved, err := binding(spec["grantee"])
		if err != nil {
			return true, err
		}
		spec["grantee"] = resolved
		var recipients []json.RawMessage
		if json.Unmarshal(spec["recipients"], &recipients) != nil {
			return true, invalid("spec.recipients")
		}
		for n, recipient := range recipients {
			recipients[n], err = binding(recipient)
			if err != nil {
				return true, err
			}
		}
		spec["recipients"], _ = json.Marshal(recipients)
		var resources []map[string]json.RawMessage
		if json.Unmarshal(spec["resources"], &resources) != nil {
			return true, invalid("spec.resources")
		}
		for _, resource := range resources {
			if value, ok := resource["binding"]; ok {
				resource["binding"], err = binding(value)
				if err != nil {
					return true, err
				}
			}
		}
		spec["resources"], _ = json.Marshal(resources)
		members["spec"], _ = json.Marshal(spec)
	}
	return originSelector, nil
}

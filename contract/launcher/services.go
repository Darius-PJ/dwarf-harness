package launcher

import "uuid"

// ServicesList is local, including a lookup after a lost mutation reply.
type ServicesList struct {
	Attempt   *ToolsAttempt `json:"attempt,omitempty"`
	ServiceID uuid.UUID     `json:"service_id,omitzero"`
}

type ServiceConnection struct {
	ServiceID uuid.UUID `json:"service_id"`
	Name      string    `json:"name"`
	Disabled  string    `json:"disabled,omitempty"`
}

type ServicesListResult struct {
	Rows         []ServiceConnection `json:"rows"`
	AttemptState string              `json:"attempt_state,omitempty"`
}

// ServicesChange never carries credential bytes. The target is the name
// of an existing Generic Credential and is never returned in a reply.
type ServicesChange struct {
	Action           string    `json:"action"`
	ServiceID        uuid.UUID `json:"service_id"`
	Name             string    `json:"name"`
	Endpoint         string    `json:"endpoint,omitempty"`
	CredentialTarget string    `json:"credential_target,omitempty"`
	Tool             string    `json:"tool,omitempty"`
}

type ServicesChangeResult struct {
	Sequence   uint64          `json:"sequence,omitempty"`
	Cause      string          `json:"cause,omitempty"`
	Catalogue  Digest          `json:"catalogue_sha256,omitempty"`
	Entries    []ServiceAction `json:"entries,omitempty"`
	Descriptor string          `json:"descriptor,omitempty"` // only for a named look
}

type ServiceAction struct {
	Name             string `json:"name"`
	Revision         int64  `json:"revision"`
	DescriptorSHA256 Digest `json:"descriptor_sha256"`
	ReadOnlyHint     bool   `json:"read_only_hint"`
	Status           string `json:"status,omitempty"` // list only
}

type ToolsPreview struct {
	Agent  string `json:"agent"`
	Right  string `json:"right"`
	Name   string `json:"name"`
	Action string `json:"action,omitempty"`
}

type ToolsPreviewResult struct {
	Cause string       `json:"cause,omitempty"`
	Give  *ToolsChange `json:"give,omitempty"`
}

// A take names a service and optionally one action. A give returns all
// preview pins and the exact identities of both parties to Core.
type ToolsService struct {
	Name      string          `json:"name"`
	Action    string          `json:"action,omitempty"`
	ServiceID uuid.UUID       `json:"service_id,omitzero"`
	AgentID   uuid.UUID       `json:"agent_id,omitzero"`
	Catalogue Digest          `json:"catalogue_sha256,omitempty"`
	Actions   []ServiceAction `json:"actions,omitempty"`
}

type OnlineNotice struct {
	ToolID           uuid.UUID `json:"tool_id"`
	ServiceID        uuid.UUID `json:"service_id,omitzero"`
	BindingID        uuid.UUID `json:"binding_id,omitzero"`
	Name             string    `json:"name"`
	Action           string    `json:"action"`
	Kind             string    `json:"kind"`
	Revision         int64     `json:"revision"`
	DescriptorSHA256 Digest    `json:"descriptor_sha256"`
	ArgumentsSHA256  Digest    `json:"arguments_sha256,omitempty"`
	Target           string    `json:"target"`
	RequestSequence  uint64    `json:"request_sequence,omitempty"`
	EndSequence      uint64    `json:"end_sequence,omitempty"`
	Outcome          string    `json:"outcome"`
	Cause            string    `json:"cause,omitempty"`
	RemoteError      bool      `json:"remote_error,omitempty"`
	Withheld         bool      `json:"withheld,omitempty"`
}

func serviceRight(right string) bool { return right == "service_read" || right == "service_change" }

func validServiceChange(p ToolsChange) bool {
	s := p.Service
	if s == nil {
		return !serviceRight(p.Right)
	}
	if !serviceRight(p.Right) || p.Project != "" || s.Name == "" {
		return false
	}
	if p.Action == "take" {
		return s.Action != "*" && s.AgentID == (uuid.UUID{}) && s.ServiceID == (uuid.UUID{}) && s.Catalogue == "" && len(s.Actions) == 0
	}
	if s.AgentID == (uuid.UUID{}) || s.ServiceID == (uuid.UUID{}) || s.Catalogue == "" || len(s.Actions) == 0 || len(s.Actions) > 512 {
		return false
	}
	for i, pin := range s.Actions {
		if pin.Status != "" || i > 0 && s.Actions[i-1].Name >= pin.Name {
			return false
		}
		if s.Action == "*" {
			if p.Right != "service_read" || !pin.ReadOnlyHint {
				return false
			}
		} else if len(s.Actions) != 1 || s.Action != pin.Name {
			return false
		}
	}
	return true
}

package terminal

import (
	"math"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// MaxLineBytes bounds one input line, including a /send command.
const MaxLineBytes = 2 << 20

// DecodeCommand strictly decodes /send's command JSON into one schema-1
// session.Command. JSON string escapes carry multiline text; nothing is
// evaluated by a shell. Core still validates every identity and value.
func DecodeCommand(raw []byte) (session.Command, error) {
	r := &reader{kind: ErrCommand}
	if len(raw) > MaxLineBytes {
		return session.Command{}, &RefusalError{Kind: ErrCommand, Path: "$", Allowed: "at most 2 MiB"}
	}
	root, err := parseStrict(raw)
	if err != nil {
		return session.Command{}, &RefusalError{Kind: ErrCommand, Path: "$", Allowed: "one UTF-8 JSON object without duplicate members, null, deep nesting or trailing data"}
	}
	if operation := root.members["operation"]; operation != nil && operation.kind == 's' && operation.text == "validation.reproduce" {
		for member := range root.members {
			switch member {
			case "schema", "command_id", "context_id", "operation", "arguments":
			default:
				r.fail(member, "absent for validation.reproduce")
			}
		}
	}
	if !r.object(root, "$", []string{"schema", "command_id", "context_id", "operation", "arguments"}, []string{"expected"}) {
		return session.Command{}, r.err
	}
	m := root.members
	c := session.Command{
		Schema:    int(r.integer(m["schema"], "schema", 1, 1)),
		CommandID: r.id(m["command_id"], "command_id"),
		ContextID: r.id(m["context_id"], "context_id"),
		Operation: r.choice(m["operation"], "operation", "message.send", "turn.cancel", "turn.status", "context.status", "promotion.request", "promotion.status", "promotion.cancel", "service.status", "service.outages", "validation.request", "validation.status", "validation.cancel", "validation.reproduce"),
	}
	if expected := m["expected"]; expected != nil {
		kind := "context"
		switch c.Operation {
		case "message.send", "promotion.request":
		case "turn.cancel":
			kind = "continuation"
		default:
			r.fail("expected", "absent on this operation")
		}
		if r.object(expected, "expected", []string{"kind", "id", "revision"}, nil) {
			c.Expected = &session.ExpectedEntity{
				Kind:     r.choice(expected.members["kind"], "expected.kind", kind),
				ID:       r.id(expected.members["id"], "expected.id"),
				Revision: r.integer(expected.members["revision"], "expected.revision", 0, math.MaxInt64),
			}
		}
	}
	args := m["arguments"]
	switch c.Operation {
	case "message.send":
		if r.object(args, "arguments", []string{"turn_id", "text"}, []string{"artifacts"}) {
			send := session.MessageSend{TurnID: r.id(args.members["turn_id"], "arguments.turn_id"), Artifacts: []ledger.ArtifactRef{}}
			if text := args.members["text"]; text.kind == 's' {
				send.Text = text.text
			} else {
				r.fail("arguments.text", "a JSON string")
			}
			if list := args.members["artifacts"]; list != nil {
				for i, item := range r.array(list, "arguments.artifacts", 0) {
					path := index("arguments.artifacts", i)
					if !r.object(item, path, []string{"source_sequence", "sha256", "bytes"}, nil) {
						break
					}
					send.Artifacts = append(send.Artifacts, ledger.ArtifactRef{
						SourceSequence: r.integer(item.members["source_sequence"], join(path, "source_sequence"), 1, math.MaxInt64),
						SHA256:         r.digest(item.members["sha256"], join(path, "sha256")),
						Bytes:          r.integer(item.members["bytes"], join(path, "bytes"), 1, math.MaxInt64),
					})
				}
			}
			c.Arguments = send
		}
	case "turn.cancel", "turn.status":
		if r.object(args, "arguments", []string{"turn_id"}, nil) {
			turn := r.id(args.members["turn_id"], "arguments.turn_id")
			if c.Operation == "turn.cancel" {
				c.Arguments = session.TurnCancel{TurnID: turn}
			} else {
				c.Arguments = session.TurnStatus{TurnID: turn}
			}
		}
	case "context.status":
		if r.object(args, "arguments", nil, nil) {
			c.Arguments = session.ContextStatus{}
		}
	case "service.status":
		if r.object(args, "arguments", nil, []string{"agent_id"}) {
			q := session.ServiceStatus{}
			if v := args.members["agent_id"]; v != nil {
				q.AgentID = r.id(v, "arguments.agent_id")
			}
			c.Arguments = q
		}
	case "service.outages":
		if r.object(args, "arguments", nil, []string{"outage_id", "after", "limit", "through_sequence"}) {
			q := session.ServiceOutages{}
			if v := args.members["outage_id"]; v != nil {
				q.OutageID = r.id(v, "arguments.outage_id")
			}
			if v := args.members["limit"]; v != nil {
				q.Limit = int(r.integer(v, "arguments.limit", 1, 128))
			}
			if v := args.members["through_sequence"]; v != nil {
				q.ThroughSequence = uint64(r.integer(v, "arguments.through_sequence", 1, math.MaxInt64))
			}
			if v := args.members["after"]; v != nil && r.object(v, "arguments.after", []string{"outage_id", "agent_id", "through_sequence", "caller_id"}, []string{"filter_agent_id", "filter_cause_id", "filter_outage_id"}) {
				q.After = &session.ServiceOutageCursor{
					OutageID:        r.id(v.members["outage_id"], "arguments.after.outage_id"),
					AgentID:         r.id(v.members["agent_id"], "arguments.after.agent_id"),
					ThroughSequence: uint64(r.integer(v.members["through_sequence"], "arguments.after.through_sequence", 1, math.MaxInt64)),
					CallerID:        r.id(v.members["caller_id"], "arguments.after.caller_id"),
				}
				for name, target := range map[string]*uuid.UUID{"filter_agent_id": &q.After.FilterAgentID, "filter_cause_id": &q.After.FilterCauseID, "filter_outage_id": &q.After.FilterOutageID} {
					if value := v.members[name]; value != nil {
						*target = r.id(value, "arguments.after."+name)
					}
				}
			}
			c.Arguments = q
		}
	case "validation.request":
		if r.object(args, "arguments", []string{"workspace_id", "subject"}, nil) {
			request := session.ValidationRequest{WorkspaceID: r.id(args.members["workspace_id"], "arguments.workspace_id")}
			subject := args.members["subject"]
			if r.object(subject, "arguments.subject", []string{"kind"}, []string{"observation_id", "request_id", "generation_id"}) {
				request.Subject.Kind = r.choice(subject.members["kind"], "arguments.subject.kind", "canonical", "observation", "generation")
				keys := []string{"kind"}
				switch request.Subject.Kind {
				case "observation":
					keys = append(keys, "observation_id")
					request.Subject.ObservationID = r.id(subject.members["observation_id"], "arguments.subject.observation_id")
				case "generation":
					keys = append(keys, "request_id", "generation_id")
					request.Subject.RequestID = r.id(subject.members["request_id"], "arguments.subject.request_id")
					request.Subject.GenerationID = r.id(subject.members["generation_id"], "arguments.subject.generation_id")
				}
				r.object(subject, "arguments.subject", keys, nil)
			}
			c.Arguments = request
		}
	case "validation.status", "validation.cancel":
		if r.object(args, "arguments", []string{"validation_id"}, nil) {
			id := r.id(args.members["validation_id"], "arguments.validation_id")
			if c.Operation == "validation.status" {
				c.Arguments = session.ValidationStatus{ValidationID: id}
			} else {
				c.Arguments = session.ValidationCancel{ValidationID: id}
			}
		}
	case "validation.reproduce":
		if args != nil {
			for member := range args.members {
				switch member {
				case "incident_id", "expected_incident_version", "mode":
				default:
					r.fail(join("arguments", member), "absent for validation.reproduce")
				}
			}
		}
		if r.object(args, "arguments", []string{"incident_id", "expected_incident_version", "mode"}, nil) {
			c.Arguments = session.ValidationReproduce{
				IncidentID:              r.id(args.members["incident_id"], "arguments.incident_id"),
				ExpectedIncidentVersion: r.integer(args.members["expected_incident_version"], "arguments.expected_incident_version", 1, math.MaxInt64-1),
				Mode:                    r.choice(args.members["mode"], "arguments.mode", "same_subject", "adjacent"),
			}
		}
	case "promotion.request":
		if r.object(args, "arguments", []string{"workspace_id", "head"}, []string{"restart_from"}) {
			p := session.PromotionRequest{WorkspaceID: r.id(args.members["workspace_id"], "arguments.workspace_id"), Head: r.promotionHead(args.members["head"], "arguments.head")}
			if v := args.members["restart_from"]; v != nil {
				p.RestartFrom = r.id(v, "arguments.restart_from")
			}
			c.Arguments = p
		}
	case "promotion.status":
		if r.object(args, "arguments", nil, []string{"request_id"}) {
			p := session.PromotionStatus{}
			if v := args.members["request_id"]; v != nil {
				p.RequestID = r.id(v, "arguments.request_id")
			}
			c.Arguments = p
		}
	case "promotion.cancel":
		if r.object(args, "arguments", []string{"request_id"}, nil) {
			c.Arguments = session.PromotionCancel{RequestID: r.id(args.members["request_id"], "arguments.request_id")}
		}
	}
	if r.err != nil {
		return session.Command{}, r.err
	}
	return c, nil
}

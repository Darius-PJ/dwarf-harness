package launcherclient

import (
	"context"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
)

// ListTools assembles one prefix, discarding stale pages as Sessions does.
// A receipt lookup needs only the first page, never another change.
func (c *Client) ListTools(ctx context.Context, agent string, lookup *launcher.ToolsAttempt) (launcher.ToolsListResult, error) {
	for attempt := 0; ; attempt++ {
		args := launcher.ToolsList{Agent: agent, Limit: launcher.MaxPageRows, Attempt: lookup}
		if lookup != nil {
			args.Limit = 1
		}
		var rows []launcher.ToolsAgent
		for {
			call, err := c.call(ctx, launcher.Request{Operation: "tools.list", Arguments: args}, nil)
			if errors.Is(err, session.ErrServicePageStale) && attempt < 2 {
				break
			}
			if err != nil {
				return launcher.ToolsListResult{}, err
			}
			page := call.parts[0].Result.(launcher.ToolsListResult)
			if (page.AttemptState != "") != (lookup != nil) {
				return launcher.ToolsListResult{}, &Refusal{Code: launcher.ProtocolError}
			}
			rows = append(rows, page.Agents...)
			if lookup != nil || page.NextAgentID == (uuid.UUID{}) {
				page.Agents = rows
				return page, nil
			}
			args.AfterAgentID, args.ThroughSeq = page.NextAgentID, &page.ThroughSeq
		}
	}
}

func (c *Client) ChangeTools(ctx context.Context, id uuid.UUID, change launcher.ToolsChange) (launcher.ToolsChangeResult, error) {
	call, err := c.call(ctx, launcher.Request{Operation: "tools.change", CommandID: id, Arguments: change}, nil)
	if err != nil {
		return launcher.ToolsChangeResult{}, err
	}
	return call.parts[0].Result.(launcher.ToolsChangeResult), nil
}

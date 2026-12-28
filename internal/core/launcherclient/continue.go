package launcherclient

import (
	"context"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

func (c *Client) SetTaskList(ctx context.Context, id uuid.UUID, change launcher.TaskListSet) (launcher.TaskListResult, error) {
	call, err := c.call(ctx, launcher.Request{Operation: "task_list.set", CommandID: id, Arguments: change}, nil)
	if err != nil {
		return launcher.TaskListResult{}, err
	}
	return call.parts[0].Result.(launcher.TaskListResult), nil
}

func (c *Client) TaskListStatus(ctx context.Context, agent uuid.UUID) (launcher.TaskListResult, error) {
	call, err := c.call(ctx, launcher.Request{Operation: "task_list.status", Arguments: launcher.TaskListStatus{AgentID: agent}}, nil)
	if err != nil {
		return launcher.TaskListResult{}, err
	}
	return call.parts[0].Result.(launcher.TaskListResult), nil
}

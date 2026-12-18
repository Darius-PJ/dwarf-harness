package launcherclient

import (
	"context"
	"errors"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

// InspectionCause exposes only the host's typed reason, never error text.
func (e *Refusal) InspectionCause() string { return e.Reason }

func (c *Client) inspect(ctx context.Context, operation string, args any) (any, error) {
	call, err := c.call(ctx, launcher.Request{Operation: operation, Arguments: args}, nil)
	var refused *Refusal
	if errors.As(err, &refused) && refused.Code == launcher.InvalidCommand {
		return nil, &Refusal{Code: launcher.Unavailable, Reason: "inspection_unsupported_host"}
	}
	if err != nil {
		return nil, err
	}
	return call.parts[0].Result, nil
}

// Scan-only continuations are automatic; actual row pages always wait for the
// owner. At the guard the query remains live so /more can continue explicitly.
func (c *Client) inspectionPage(ctx context.Context, operation string, args any, progress func(), continuationLimit int) (launcher.InspectionPage, error) {
	for continuation := 0; ; continuation++ {
		result, err := c.inspect(ctx, operation, args)
		if err != nil {
			return launcher.InspectionPage{}, err
		}
		page := result.(launcher.InspectionPage)
		if !page.ScanPending || continuation == continuationLimit {
			return page, nil
		}
		if continuation == 0 && progress != nil {
			progress()
		}
		operation, args = "inspect.next", launcher.InspectQuery{QueryID: page.QueryID}
	}
}

func (c *Client) Timeline(ctx context.Context, selection launcher.InspectTimeline, progress func()) (launcher.InspectionPage, error) {
	return c.inspectionPage(ctx, "inspect.timeline", selection, progress, 256)
}
func (c *Client) InspectionNext(ctx context.Context, id uuid.UUID, progress func()) (launcher.InspectionPage, error) {
	return c.inspectionPage(ctx, "inspect.next", launcher.InspectQuery{QueryID: id}, progress, 256)
}
func (c *Client) InspectionClose(ctx context.Context, id uuid.UUID) error {
	_, err := c.inspect(ctx, "inspect.close", launcher.InspectQuery{QueryID: id})
	return err
}
func (c *Client) Diagnostic(ctx context.Context, enabled *bool) (launcher.DiagnosticStatus, error) {
	result, err := c.inspect(ctx, "inspect.diagnostic", launcher.InspectDiagnostic{Enabled: enabled})
	if err != nil {
		return launcher.DiagnosticStatus{}, err
	}
	return result.(launcher.DiagnosticStatus), nil
}

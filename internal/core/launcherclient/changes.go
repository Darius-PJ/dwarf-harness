package launcherclient

import (
	"context"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

func (c *Client) FolderChanges(ctx context.Context, args launcher.FolderChanges) (launcher.FolderChangesResult, error) {
	call, err := c.call(ctx, launcher.Request{Operation: "folder.changes", Arguments: args}, nil)
	if err != nil {
		return launcher.FolderChangesResult{}, err
	}
	page := call.parts[0].Result.(launcher.FolderChangesResult)
	if (page.AttemptOutcome != "") != (args.Attempt != nil) {
		return launcher.FolderChangesResult{}, &Refusal{Code: launcher.ProtocolError}
	}
	return page, nil
}

func (c *Client) RestoreFolder(ctx context.Context, id uuid.UUID, args launcher.FolderRestore) (launcher.FolderRestoreResult, error) {
	call, err := c.call(ctx, launcher.Request{Operation: "folder.restore", CommandID: id, Arguments: args}, nil)
	if err != nil {
		return launcher.FolderRestoreResult{}, err
	}
	return call.parts[0].Result.(launcher.FolderRestoreResult), nil
}

func (c *Client) ForgetFolders(ctx context.Context) (launcher.FolderForgetResult, error) {
	call, err := c.call(ctx, launcher.Request{Operation: "folder.forget", Arguments: launcher.FolderForget{}}, nil)
	if err != nil {
		return launcher.FolderForgetResult{}, err
	}
	return call.parts[0].Result.(launcher.FolderForgetResult), nil
}

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

type viewTransport struct{ conn *localipc.Conn }

func (t viewTransport) ReadFrame(handshake bool) ([]byte, error) {
	return localipc.ReadFrame(t.conn, handshake)
}
func (t viewTransport) WriteFrame(raw []byte) error { return localipc.WriteFrame(t.conn, raw) }
func (t viewTransport) Close() error                { return t.conn.Close() }

func connectView(dir string) (*launcherclient.Client, error) {
	colony, err := ledgerstore.ReadColony(dir)
	if err != nil {
		return nil, &host.ConnectionFailure{Code: "no_host"}
	}
	owner, err := localipc.CurrentOwner()
	if err != nil {
		return nil, &host.ConnectionFailure{Code: "unauthorized"}
	}
	discovery, err := owner.ReadDiscovery(dir, colony)
	if err != nil {
		return nil, &host.ConnectionFailure{Code: "no_host"}
	}
	conn, err := owner.Dial(discovery)
	if err != nil {
		code := "no_host"
		if errors.Is(err, localipc.ErrUnauthorized) || errors.Is(err, localipc.ErrPrivate) {
			code = "unauthorized"
		}
		if errors.Is(err, localipc.ErrUnavailable) {
			code = "host_timeout"
		}
		return nil, &host.ConnectionFailure{Code: code}
	}
	client, err := launcherclient.New(viewTransport{conn}, colony)
	if err != nil {
		var refusal *launcherclient.Refusal
		if errors.As(err, &refusal) {
			return nil, &host.ConnectionFailure{Code: string(refusal.Code)}
		}
		return nil, err
	}
	if client.Welcome.HostID != discovery.HostID {
		client.Close()
		return nil, &host.ConnectionFailure{Code: "no_host"}
	}
	return client, nil
}

// This hygiene knows only explicit legacy locators. Managed locators remain
// exclusively in Core; neither the startup summary nor IPC exposes them.
func unsetViewCredentials(inv invocation) {
	if !inv.settingsSupplied {
		return
	}
	settings, err := host.ReadSettings(inv.settings)
	if err != nil {
		return
	}
	for _, binding := range settings.CredentialBindings {
		if binding.SourceKind == "environment" {
			_ = os.Unsetenv(binding.SourceLocator)
		}
	}
}

func runView(inv invocation, stdin *os.File, output io.Writer, interrupts <-chan os.Signal) int {
	unsetViewCredentials(inv)
	client, err := connectView(inv.colony)
	if err != nil && inv.role == "attach" && connectionCode(err) == "no_host" {
		// One bounded reread covers listen-before-publish without starting Core.
		time.Sleep(20 * time.Millisecond)
		client, err = connectView(inv.colony)
	}
	if err != nil {
		_ = terminal.WriteConnectionFailure(output, inv.format, connectionCode(err))
		return 1
	}
	ctx := context.Background()
	connection, err := viewConnection(ctx, client, inv.format)
	if err != nil {
		_ = terminal.WriteConnectionFailure(output, inv.format, viewCode(err))
		return 1
	}
	info, statErr := stdin.Stat()
	interactive := statErr == nil && info.Mode()&os.ModeCharDevice != 0
	err = terminal.Run(ctx, terminal.Config{Format: inv.format, Connection: connection, ColonyRoot: inv.colony, Input: stdin, Output: output, Interactive: interactive, Interrupts: interrupts, Describe: describe, Reconnect: func(ctx context.Context) (terminal.Connection, error) {
		client, err := connectView(inv.colony)
		if err != nil {
			return terminal.Connection{}, err
		}
		return viewConnection(ctx, client, inv.format)
	}})
	if err != nil {
		return 1
	}
	return 0
}

func viewConnection(ctx context.Context, client *launcherclient.Client, format terminal.Format) (connection terminal.Connection, err error) {
	defer func() {
		if err != nil {
			client.Close()
		}
	}()
	status, err := client.AwaitReady(ctx)
	if err != nil {
		code := "host_connection_lost"
		if status.State == "quiescing" || status.State == "stopped" {
			code = "host_stopping"
		}
		return terminal.Connection{}, &host.ConnectionFailure{Code: code}
	}
	var lines bytes.Buffer
	if format == terminal.Log {
		terminal.HostStateObserver(&lines, format)(status)
		printLogSummary(&lines, status.Startup)
	}
	list, err := client.WindowSessions(ctx)
	if err != nil {
		return terminal.Connection{}, err
	}
	var views []terminal.Agent
	indices := map[uuid.UUID]int{}
	grouped := map[uuid.UUID][]launcher.SessionRow{}
	for _, row := range list.Rows {
		i, ok := indices[row.AgentID]
		if !ok {
			i = len(views)
			indices[row.AgentID] = i
			views = append(views, terminal.Agent{AgentID: row.AgentID, Name: row.AgentName, SessionID: row.SessionID})
		}
		views[i].Contexts = append(views[i].Contexts, terminal.Context{
			ContextID: row.ContextID, Title: row.Title, UnknownHolds: row.UnknownHolds,
			UnknownHeldMicros: row.UnknownHeldMicros, QuarantinedChecks: row.QuarantinedChecks,
		})
		grouped[row.AgentID] = append(grouped[row.AgentID], row)
	}
	for i := range views {
		views[i].Session = client.Open(grouped[views[i].AgentID])
	}
	return terminal.Connection{
		Tools:    client,
		Services: client, DisabledServices: list.DisabledServices,
		TaskLists: client,
		Folders:   client, FolderRecovery: list.FolderRecovery, CommandRecovery: list.CommandRecovery,
		Inspector: client, HostID: client.Welcome.HostID, ConnectionID: client.Welcome.ConnectionID, Agents: views, Done: client.Done(), Err: client.Err, Stopping: client.Stopping, Shutdown: client.Shutdown, Close: client.Close, Code: viewCode, HostLines: lines.String(), HostStatus: &status, Health: list.Health, ThroughSeq: list.ThroughSeq}, nil
}

func viewCode(err error) string {
	var refusal *launcherclient.Refusal
	var failure *host.ConnectionFailure
	switch {
	case errors.As(err, &refusal):
		return string(refusal.Code)
	case errors.As(err, &failure):
		return failure.Code
	case errors.Is(err, launcher.ErrProtocol):
		return "protocol_error"
	case errors.Is(err, launcher.ErrIncompatible):
		return "incompatible"
	case errors.Is(err, launcherclient.ErrConnectionLost):
		return "host_connection_lost"
	default:
		return "unavailable"
	}
}

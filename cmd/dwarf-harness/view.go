package main

import (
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
		_ = terminal.WriteHostCause(output, connectionCode(err))
		return 1
	}
	defer client.Close()
	ctx := context.Background()
	status, err := client.AwaitReady(ctx)
	if err != nil {
		code := "host_connection_lost"
		if status.State == "quiescing" || status.State == "stopped" {
			code = "host_stopping"
		}
		_ = terminal.WriteHostCause(output, code)
		return 1
	}
	stateObserver(output)(status)
	printSummary(output, status.Startup)
	rows, err := client.Sessions(ctx)
	if err != nil {
		_ = terminal.WriteHostCause(output, "unavailable")
		return 1
	}
	var views []terminal.Agent
	indices := map[uuid.UUID]int{}
	grouped := map[uuid.UUID][]launcher.SessionRow{}
	for _, row := range rows {
		i, ok := indices[row.AgentID]
		if !ok {
			i = len(views)
			indices[row.AgentID] = i
			views = append(views, terminal.Agent{AgentID: row.AgentID, SessionID: row.SessionID})
		}
		views[i].Contexts = append(views[i].Contexts, terminal.Context{ContextID: row.ContextID, Title: row.Title})
		grouped[row.AgentID] = append(grouped[row.AgentID], row)
	}
	if len(views) == 0 {
		_ = terminal.WriteHostCause(output, "invalid_binding")
		return 1
	}
	for i := range views {
		views[i].Session = client.Open(grouped[views[i].AgentID])
	}
	info, statErr := stdin.Stat()
	interactive := statErr == nil && info.Mode()&os.ModeCharDevice != 0
	err = terminal.Run(ctx, terminal.Config{Agents: views, Input: stdin, Output: output, Interactive: interactive, Interrupts: interrupts, Describe: describe, Code: func(err error) string {
		var refusal *launcherclient.Refusal
		switch {
		case errors.As(err, &refusal):
			return string(refusal.Code)
		case errors.Is(err, launcher.ErrProtocol):
			return "protocol_error"
		case errors.Is(err, launcherclient.ErrConnectionLost):
			return "host_connection_lost"
		default:
			return ""
		}
	}, Shutdown: client.Shutdown, ConnectionDone: client.Done(), ConnectionError: client.Err})
	if err != nil {
		return 1
	}
	return 0
}

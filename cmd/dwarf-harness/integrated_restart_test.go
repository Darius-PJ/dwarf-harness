package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

var startupUnconfirmedFence func(*testing.T)

func integratedStartupSettings(t *testing.T, root string, origin ledger.Origin) string {
	t.Helper()
	t.Setenv("DWARF_INTEGRATED_SYNTHETIC_SOURCE", "synthetic-integration-only")
	store, _, err := ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reader, err := ledger.OpenReader(store.LogDir(), ledger.ReadOptions{Colony: store.Colony(), Through: ledger.ToEnd, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var scope uuid.UUID
	for scope == (uuid.UUID{}) {
		commit, err := reader.Next()
		if err != nil {
			t.Fatal("fixture credential scope is absent", err)
		}
		for _, record := range commit.Records {
			if record.Type == ledger.TypeRuntimeCredentialChanged {
				binding, err := ledger.DecodeRuntimeCredentialChanged(record.Payload)
				if err != nil {
					t.Fatal(err)
				}
				scope = binding.ScopeID
				break
			}
		}
	}
	settings := fmt.Sprintf(`{"schema":1,"contexts":[{"agent_id":%q,"context_id":%q,"route_id":%q,"expected_route_version":1,"credential_scope_id":%q,"max_output_tokens":32,"display_title":"General work","turn_policy":{}}],"credential_bindings":[{"scope_id":%q,"provider":"anthropic","source_kind":"environment","source_locator":"DWARF_INTEGRATED_SYNTHETIC_SOURCE"}]}`, origin.AgentID, origin.ContextID, uuid.NewV7(), scope, scope)
	name := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(name, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func integratedStartupRun(t *testing.T, root, settings string) (int, string) {
	t.Helper()
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	var output bytes.Buffer
	code := compositionRun(invocation{colony: root, settings: settings, settingsSupplied: true}, input, &output)
	return code, output.String()
}

// Recovery and provider-free native terminal assertions belong to the Core
// composition seam, not the detached executable's process-lifetime tests.
func compositionRun(inv invocation, input io.Reader, output io.Writer) int {
	ctx := context.Background()
	core := host.NewComposition(inv.colony, startupConfiguration(inv), output)
	defer core.Close()
	if failure := core.Compose(ctx, nil); failure != nil {
		printStartupFailure(output, terminal.Log, failure)
		return 1
	}
	var views []terminal.Agent
	index := map[uuid.UUID]int{}
	for _, setting := range core.Settings.Contexts {
		i, ok := index[setting.AgentID]
		if !ok {
			i = len(views)
			index[setting.AgentID] = i
			views = append(views, terminal.Agent{AgentID: setting.AgentID})
		}
		views[i].Contexts = append(views[i].Contexts, terminal.Context{ContextID: setting.ContextID, Title: setting.DisplayTitle})
	}
	for i := range views {
		view, err := core.Service.OpenSession(ctx, agents.Binding{AgentID: views[i].AgentID, ContextID: views[i].Contexts[0].ContextID})
		if err != nil {
			for _, opened := range views[:i] {
				opened.Session.Close()
			}
			printStartupFailure(output, terminal.Log, &host.Failure{Stage: "session", Class: host.Describe(err), Code: "startup_failed", Refusal: startupFailure(err, setup.Target{Kind: "context", ID: views[i].Contexts[0].ContextID}, "session")})
			return 1
		}
		views[i].Session = view
	}
	if terminal.Run(ctx, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Agents: views}, Input: input, Output: output, Describe: describe}) != nil {
		return 1
	}
	if core.Close() != nil {
		return 1
	}
	return 0
}

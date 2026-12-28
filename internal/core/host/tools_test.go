package host

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestToolsCommandGiveTakeList(t *testing.T) {
	// compositionFixture and the two Git registrations own process settings.
	ctx := t.Context()
	root, settings, binding := compositionFixture(t)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	h, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	if failure = h.Start(ctx, Configuration{Load: func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return settings, false, nil
	}}); failure != nil {
		t.Fatal(failure)
	}
	register := func(name string) uuid.UUID {
		t.Helper()
		repo := filepath.Join(filepath.Dir(root), name)
		if err := os.Mkdir(repo, 0700); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"init", "-b", "main"},
			{"-c", "user.name=Tools Test", "-c", "user.email=tools@example.invalid", "commit", "--allow-empty", "-m", "seed"},
			{"checkout", "--detach"},
		} {
			cmd := exec.CommandContext(ctx, "git", args...)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		proposal, err := workspace.Inspect(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		project, err := h.composition.Workspace.Register(ctx, proposal)
		if err != nil {
			t.Fatal(err)
		}
		return project.ID
	}
	project := register("Field notes")
	register("Archive")
	// A context's older full-root read also confers checks. The new
	// agent-wide read must not hide either right or leave either behind.
	service := h.composition.Service
	state, err := service.OwnerSetupSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.IssueGrant(ctx, binding, agents.GrantIssue{CommandID: uuid.NewV7(), ExpectedAuthorityVersion: uint64(state.AuthorityVersion), Spec: agents.GrantSpec{
		GrantID: uuid.NewV7(), Grantee: binding, Operations: []string{"file.read"},
		Resources: []ledger.Resource{{Kind: "workspace", Binding: ledger.Binding(binding), WorkspaceID: project}},
		DataClass: "workspace", Recipients: []agents.Binding{binding}, Lifetime: "until_revoked",
		Limits: ledger.Capacity{TurnSlots: 3, LocalSlots: 4, BufferBytes: 1 << 20, LocalUnits: 100, MaxOperationBytes: 1 << 20},
	}})
	if err != nil {
		t.Fatal(err)
	}
	run := func(line string) string {
		t.Helper()
		client := inspectionClient(t, h, root)
		list, err := client.Sessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		status, err := client.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		row := list.Rows[0]
		a := terminal.Agent{AgentID: row.AgentID, Name: row.AgentName, SessionID: row.SessionID, Session: client.Open(list.Rows), Contexts: []terminal.Context{{ContextID: row.ContextID, Title: row.Title}}}
		conn := terminal.Connection{Tools: client, Inspector: client, Agents: []terminal.Agent{a}, HostStatus: &status, ConnectionID: client.Welcome.ConnectionID, HostID: client.Welcome.HostID, Done: client.Done(), Err: client.Err, Close: client.Close}
		var out strings.Builder
		if err := terminal.Run(ctx, terminal.Config{Format: terminal.Plain, Connection: conn, Input: strings.NewReader(line + "\n"), Output: &out}); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		t.Logf("%s\n%s", line, text)
		for i := 0; i+36 <= len(text); i++ {
			if _, err := uuid.Parse(text[i : i+36]); err == nil {
				t.Fatalf("plain view disclosed an ID: %s", text)
			}
		}
		return text
	}
	before := h.composition.Store.Durable()
	if s := run("/tools give Scout-0 read"); !strings.Contains(s, "Field notes") || !strings.Contains(s, "Archive") {
		t.Fatal("missing project choices", s)
	}
	if s := run("/tools give Unknown tasks"); !strings.Contains(s, "Unknown") || !strings.Contains(s, "/tools") {
		t.Fatal("missing agent correction", s)
	}
	if s := run("/tools take Scout-0 unknown"); !strings.Contains(s, "Rights:") || h.composition.Store.Durable() != before {
		t.Fatal("a refused change wrote history or omitted the supported rights", s)
	}
	give := `/tools give scout-0 read in "Field notes"`
	if s := run(give); !strings.Contains(s, "Scout-0: Given read") || !strings.Contains(s, terminal.GeneralTitle) || !strings.Contains(s, "upgraded") || h.composition.Store.Durable() == before {
		t.Fatal("did not explain the change, coverage and upgrade", s)
	}
	if s := run("/tools"); !strings.Contains(s, "all contexts") || !strings.Contains(s, "comes with reading") || !strings.Contains(s, "file.read") {
		t.Fatal("missing new or context-specific rights", s)
	}
	after := h.composition.Store.Durable()
	if s := run(give); !strings.Contains(s, "Already holds") || h.composition.Store.Durable() != after {
		t.Fatal("second give repeated the change", s)
	}
	if s := run("/tools take Scout-0 read in Field notes"); !strings.Contains(s, "Taken away read") || !strings.Contains(s, "Checks came with") || h.composition.Store.Durable() == after {
		t.Fatal("take did not report lost checks", s)
	}
	if s := run("/tools Scout-0"); !strings.Contains(s, "no tool rights") {
		t.Fatal("read or checks survived the take", s)
	}
}

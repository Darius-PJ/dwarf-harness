package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func TestStartupNamesNewerColony(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name    string
		version int
	}{{"record_version", 3}, {"future_vocabulary", 2}, {"folder_grant", 3}, {"future_command", 1}} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			h := newSetupCLI(t)
			h.agent(t, "Scout")
			setupWrite(t, filepath.Join(h.root, "host-settings.json"), []byte(terminalHostSettings))
			h.apply(t, h.review(t, "startup set", map[string]any{"expected_revision": 0, "settings_file": "host-settings.json"}))
			_, state := h.snapshot(t)
			origin := state.Contexts[0]
			command := uuid.NewV7()
			// The reader must stop at an unknown record version even with
			// familiar content. A supported version can instead carry a new
			// vocabulary. Encode that future group outside today's codecs.
			right := "tasks"
			region, operations, _ := ledger.ToolRightsBundle(right)
			if row.version == 2 {
				right, region, operations = "sound_crater", "lunar_crater", []string{"crater.sound"}
			}
			sub := ledger.ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: origin.AgentID, Action: "give", Right: right}
			if row.name == "folder_grant" {
				sub.Right = "folder_change"
				region, operations, _ = ledger.ToolRightsBundle(sub.Right)
				sub.Folder = ledger.ToolRightsFolder{
					FolderID: uuid.NewV7(), Platform: "windows", Path: `C:\Notes`,
					Volume: "1234567890abcdef", File: "1234567890abcdef1234567890abcdef",
				}
			}
			digest := ledger.Digest(sha256.Sum256(setupJSON(t, sub)))
			issue := ledger.RuntimeGrantIssuedV2{
				GrantID: uuid.NewV7(), ExpectedAuthorityVersion: state.AuthorityVersion, AuthorityVersion: state.AuthorityVersion + 1,
				Grantee: ledger.ToolRightsGrantee{Scope: "agent", AgentID: origin.AgentID}, Operations: operations, Region: ledger.ToolRightsRegion{Kind: region, Folder: sub.Folder},
			}
			receipt := ledger.RuntimeToolRightsReceipt{CommandID: command, SubmissionSHA256: digest, Submission: sub, Outcome: "applied", AuthorityVersion: issue.AuthorityVersion}
			draft := func(kind string, version int, payload any) ledger.Draft {
				return ledger.Draft{Type: kind, TypeVersion: version, Actor: ledger.ActorOwner, AgentID: origin.AgentID, ExecutionSessionID: origin.SessionID, ContextID: origin.ContextID, OperationID: command, Payload: setupJSON(t, payload)}
			}
			drafts := []ledger.Draft{
				draft(ledger.TypeCommand, 1, ledger.Command{CommandID: command, SubmissionSHA256: digest}),
				draft(ledger.TypeRuntimeGrantIssued, row.version, issue),
				draft(ledger.TypeRuntimeToolRightsReceipt, 1, receipt),
			}
			if row.name == "future_command" {
				next := ledger.CommandSubmission{Schema: 18, Actor: "agent", Origin: ledger.Origin{AgentID: origin.AgentID, SessionID: origin.SessionID, ContextID: origin.ContextID}, TurnID: uuid.NewV7(), Operation: "command.future", Arguments: struct{}{}}
				digest := ledger.Digest(sha256.Sum256(setupJSON(t, next)))
				drafts = []ledger.Draft{
					draft(ledger.TypeCommand, 1, ledger.Command{CommandID: command, SubmissionSHA256: digest}),
					draft(ledger.TypeRuntimeCommandRequested, 1, ledger.RuntimeCommandRequested{CommandID: command, SubmissionSHA256: digest, Submission: next}),
				}
				for i := range drafts {
					drafts[i].Actor, drafts[i].TurnID = ledger.ActorAgent, next.TurnID
				}
			}
			future, err := ledger.NewCatalogue(
				ledger.TypeVersion{Type: ledger.TypeCommand, Version: 1},
				ledger.TypeVersion{Type: ledger.TypeRuntimeGrantIssued, Version: row.version},
				ledger.TypeVersion{Type: ledger.TypeRuntimeToolRightsReceipt, Version: 1},
				ledger.TypeVersion{Type: ledger.TypeRuntimeCommandRequested, Version: 1},
			)
			if err != nil {
				t.Fatal(err)
			}
			store, _, err := ledgerstore.Open(h.colony, future)
			if err != nil {
				t.Fatal(err)
			}
			logDir := store.LogDir()
			_, err = store.Submit(t.Context(), drafts[0], drafts[1:])
			if err := errors.Join(err, store.Close()); err != nil {
				t.Fatal(err)
			}
			readLog := func() []byte {
				t.Helper()
				entries, err := os.ReadDir(logDir)
				if err != nil || len(entries) != 1 {
					t.Fatalf("expected one ledger segment: %v %v", entries, err)
				}
				data, err := os.ReadFile(filepath.Join(logDir, ledger.SegmentName(1)))
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			before := readLog()
			line := newHostLifeline(t, false)
			output, err := line.command(t, "--host", "--no-terminal", "--colony-dir", h.colony).CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(output), "newer version") || strings.Contains(string(output), "doctor") {
				t.Fatalf("expected an upgrade refusal, not damage or a repair: %v\n%s", err, output)
			}
			if !bytes.Equal(readLog(), before) {
				t.Fatal("startup changed a ledger this version cannot read")
			}
			t.Logf("%s", output)
		})
	}
}

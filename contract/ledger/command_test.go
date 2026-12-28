package ledger

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
	"uuid"
)

func commandRecordGroup(commit, command uuid.UUID, index int64, sub CommandSubmission) goldenCommit {
	digest := Digest(sha256.Sum256(mustEncode(sub)))
	draft := func(typ string, p payload) Draft {
		return Draft{Type: typ, TypeVersion: 1, Actor: Actor(sub.Actor), AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID,
			ContextID: sub.Origin.ContextID, TurnID: sub.TurnID, OperationID: command, Payload: mustEncode(p)}
	}
	var effect Draft
	switch sub.Operation {
	case "command.run":
		effect = draft(TypeRuntimeCommandRequested, RuntimeCommandRequested{command, digest, sub})
	case "command.return":
		effect = draft(TypeRuntimeCommandReturning, RuntimeCommandReturning{command, digest, sub})
	case "command.end":
		effect = draft(TypeRuntimeCommandEnded, RuntimeCommandEnded{command, digest, sub})
	}
	return goldenCommit{
		header: CommitHeader{ColonyID: fid("60"), CommitID: commit, EventTimeNS: 1793000800000000000 + index},
		drafts: []Draft{draft(TypeCommand, Command{command, digest}), effect},
	}
}

func TestCommandRecordsRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	origin, turn := Origin{fid("a1"), fid("b1"), fid("d1")}, fid("68")
	give := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: origin.AgentID, Action: "give", Right: "commands"}
	network := give
	network.Right = "command_network"
	take := network
	take.Action = "take"
	grantee := ToolRightsGrantee{"agent", origin.AgentID}
	kind, runOps, _ := ToolRightsBundle(give.Right)
	networkKind, networkOps, _ := ToolRightsBundle(network.Right)
	issue := RuntimeGrantIssuedV2{fid("61"), 0, 1, grantee, runOps, ToolRightsRegion{Kind: kind}}
	issueNetwork := RuntimeGrantIssuedV2{fid("62"), 1, 2, grantee, networkOps, ToolRightsRegion{Kind: networkKind}}
	revoke := RuntimeGrantRevokedV2{2, 3, origin.AgentID, []ToolRightsMask{{issueNetwork.GrantID, networkOps}}}
	grants := []goldenCommit{
		toolRightsGroup(fid("c1"), fid("f1"), 1, give, TypeRuntimeGrantIssued, issue),
		toolRightsGroup(fid("c2"), fid("f2"), 2, network, TypeRuntimeGrantIssued, issueNetwork),
		toolRightsGroup(fid("c3"), fid("f3"), 3, take, TypeRuntimeGrantRevoked, revoke),
	}

	// The log selects private objects by digest and length, not body_refs.
	before := FolderFileState{"file", &ObjectRef{sha256.Sum256([]byte("old\n")), 4}}
	after := FolderFileState{"file", &ObjectRef{sha256.Sum256([]byte("new\n")), 4}}
	entries := []FolderChangeEntry{{"notes/note.txt", before, after}, {"notes/other.txt", before, FolderFileState{State: "absent"}}}
	manifest := mustEncode(CommandManifest{1, entries})
	results := mustEncode(CommandResults{1, []CommandResultEntry{
		{Path: entries[0].Path, State: "applied", Receipt: 17},
		{Path: entries[1].Path, State: "not_applied", Cause: "conflict"},
	}})
	m, err := DecodeCommandManifest(manifest)
	if err != nil || !bytes.Equal(mustEncode(m), manifest) {
		t.Fatalf("manifest did not round-trip: %v", err)
	}
	r, err := DecodeCommandResults(results)
	if err != nil || !bytes.Equal(mustEncode(r), results) {
		t.Fatalf("results did not round-trip: %v", err)
	}

	run := CommandRunArguments{
		ToolID: fid("69"), StartedSequence: 8, RequestSHA256: sha256.Sum256([]byte("command request")),
		CommandGrantID: issue.GrantID, ReadGrantID: fid("66"), WorkspaceID: fid("65"), Kind: "folder", Path: "notes",
		Containment: "appcontainer", Image: `C:\Windows\System32\cmd.exe`, Limits: CommandLimits{120000, 120000, 25, 512 << 20, 16, 1 << 20},
	}
	request := CommandSubmission{18, "agent", origin, turn, "command.run", run}
	returning := CommandSubmission{18, "core", origin, turn, "command.return", CommandReturnArguments{
		RequestSequence: 11, ExitCode: 0, Manifest: ObjectRef{sha256.Sum256(manifest), int64(len(manifest))},
	}}
	change := FolderChangeSubmission{17, "agent", origin, turn, "folder.command_change", FolderIntentArguments{
		FolderID: run.WorkspaceID, GrantID: fid("67"), ToolID: run.ToolID, StartedSequence: run.StartedSequence,
		RequestSHA256: run.RequestSHA256, Entries: entries[:1],
	}}
	finish := FolderChangeSubmission{17, "core", origin, turn, "folder.finish", FolderResultArguments{IntentSequence: 15, Outcome: "applied"}}
	end := CommandSubmission{18, "core", origin, turn, "command.end", CommandEndArguments{
		RequestSequence: 11, Outcome: "exited", ExitCode: new(int64), Closure: "closed", Cleanup: "removed", ElapsedMS: 75,
		Results: &ObjectRef{sha256.Sum256(results), int64(len(results))},
	}}
	commits := roundTripToolRights(t, "testdata/f3/164/log", grants,
		commandRecordGroup(fid("c4"), fid("f4"), 4, request),
		commandRecordGroup(fid("c5"), fid("f5"), 5, returning),
		folderChangeGroup(fid("c6"), fid("f6"), 6, change),
		folderChangeGroup(fid("c7"), fid("f7"), 7, finish),
		commandRecordGroup(fid("c8"), fid("f8"), 8, end),
	)
	checkFolderGroups(t, commits[5:7])
	for _, c := range []Commit{commits[3], commits[4], commits[7]} {
		if len(c.Records) != 2 || c.Records[0].Type != TypeCommand {
			t.Fatalf("invalid command group at %d", c.First)
		}
		cmd, err := DecodeCommand(c.Records[0].Payload)
		if err != nil || !bytes.Equal(mustEncode(cmd), c.Records[0].Payload) {
			t.Fatalf("command at %d: %v", c.First, err)
		}
		effect := c.Records[1]
		var record RuntimeCommandRequested
		var decoded payload
		switch effect.Type {
		case TypeRuntimeCommandRequested:
			record, err = DecodeRuntimeCommandRequested(effect.Payload)
			decoded = record
		case TypeRuntimeCommandReturning:
			var p RuntimeCommandReturning
			p, err = DecodeRuntimeCommandReturning(effect.Payload)
			record, decoded = RuntimeCommandRequested(p), p
		case TypeRuntimeCommandEnded:
			var p RuntimeCommandEnded
			p, err = DecodeRuntimeCommandEnded(effect.Payload)
			record, decoded = RuntimeCommandRequested(p), p
		default:
			t.Fatalf("unexpected type at %d: %s", c.Last, effect.Type)
		}
		if err != nil || !bytes.Equal(mustEncode(decoded), effect.Payload) || record.CommandID != cmd.CommandID || record.SubmissionSHA256 != cmd.SubmissionSHA256 {
			t.Fatalf("record at %d did not round-trip or bind its command: %v", c.Last, err)
		}
		again, err := DecodeCommandSubmission(mustEncode(record.Submission))
		if err != nil || Digest(sha256.Sum256(mustEncode(again))) != cmd.SubmissionSHA256 {
			t.Fatalf("schema-18 preimage at %d: %v", c.Last, err)
		}
	}

	// Future containment stops consumption before digest comparison. An
	// extra member of known limits is malformed, even with that token.
	future := bytes.Replace(commits[3].Records[1].Payload, []byte("appcontainer"), []byte("future"), 1)
	if _, err := DecodeRuntimeCommandRequested(future); !errors.Is(err, ErrUnsupportedCommand) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown containment: %v", err)
	}
	bad := bytes.Replace(future, []byte(`"limits":{`), []byte(`"limits":{"extra":1,`), 1)
	if _, err := DecodeRuntimeCommandRequested(bad); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrUnsupportedCommand) {
		t.Errorf("unrecognized limit: %v", err)
	}
}

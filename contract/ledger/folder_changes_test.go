package ledger

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
	"uuid"
)

func folderChangeGroup(commit, command uuid.UUID, index int64, sub FolderChangeSubmission) goldenCommit {
	digest := Digest(sha256.Sum256(mustEncode(sub)))
	draft := func(typ string, p payload) Draft {
		return Draft{Type: typ, TypeVersion: 1, Actor: Actor(sub.Actor), AgentID: sub.Origin.AgentID, ExecutionSessionID: sub.Origin.SessionID,
			ContextID: sub.Origin.ContextID, TurnID: sub.TurnID, OperationID: command, Payload: mustEncode(p)}
	}
	var effect Draft
	if sub.Operation == "folder.finish" {
		effect = draft(TypeRuntimeFolderChangeResult, RuntimeFolderChangeResult{command, digest, sub})
	} else {
		effect = draft(TypeRuntimeFolderChangeIntended, RuntimeFolderChangeIntended{command, digest, sub})
	}
	return goldenCommit{
		header: CommitHeader{ColonyID: fid("60"), CommitID: commit, EventTimeNS: 1793000800000000000 + index},
		drafts: []Draft{draft(TypeCommand, Command{command, digest}), effect},
	}
}

func TestFolderRecordsRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	origin := Origin{fid("a1"), fid("b1"), fid("d1")}
	folder := ToolRightsFolder{fid("65"), "windows", `C:\Work\Notes`, "0123456789abcdef", "0123456789abcdef0123456789abcdef"}
	read := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: origin.AgentID, Action: "give", Right: "folder_read", Folder: folder}
	change, take := read, read
	change.Right = "folder_change"
	take.Action = "take"
	grantee := ToolRightsGrantee{"agent", origin.AgentID}
	kind, readOps, _ := ToolRightsBundle(read.Right)
	region := ToolRightsRegion{Kind: kind, Folder: folder}
	_, changeOps, _ := ToolRightsBundle(change.Right)
	issueRead := RuntimeGrantIssuedV2{fid("66"), 0, 1, grantee, readOps, region}
	issueChange := RuntimeGrantIssuedV2{fid("67"), 1, 2, grantee, changeOps, region}
	revoke := RuntimeGrantRevokedV2{2, 3, origin.AgentID, []ToolRightsMask{{issueRead.GrantID, readOps}}}
	grants := []goldenCommit{
		toolRightsGroup(fid("c6"), fid("f6"), 1, read, TypeRuntimeGrantIssued, issueRead),
		toolRightsGroup(fid("c7"), fid("f7"), 2, change, TypeRuntimeGrantIssued, issueChange),
		toolRightsGroup(fid("c8"), fid("f8"), 3, take, TypeRuntimeGrantRevoked, revoke),
	}

	before := FolderFileState{"file", &ObjectRef{sha256.Sum256([]byte("old\n")), 4}}
	after := FolderFileState{"file", &ObjectRef{sha256.Sum256(nil), 0}}
	edit := FolderChangeSubmission{17, "agent", origin, fid("68"), "folder.edit", FolderIntentArguments{
		FolderID: folder.FolderID, GrantID: issueChange.GrantID, ToolID: fid("69"), StartedSequence: 8,
		RequestSHA256: sha256.Sum256([]byte("edit request")), Entries: []FolderChangeEntry{{"note.txt", before, after}},
	}}
	restore := FolderChangeSubmission{17, "owner", origin, uuid.UUID{}, "folder.restore", FolderIntentArguments{
		FolderID: folder.FolderID, RestoreOf: 11, Entries: []FolderChangeEntry{{"note.txt", after, before}},
	}}
	finish := func(turn uuid.UUID, seq int64) FolderChangeSubmission {
		return FolderChangeSubmission{17, "core", origin, turn, "folder.finish", FolderResultArguments{IntentSequence: seq, Outcome: "applied"}}
	}
	commits := roundTripToolRights(t, "testdata/f3/163/log", grants,
		folderChangeGroup(fid("c9"), fid("f9"), 4, edit),
		folderChangeGroup(fid("ca"), fid("fa"), 5, finish(edit.TurnID, 11)),
		folderChangeGroup(fid("cb"), fid("fb"), 6, restore),
		folderChangeGroup(fid("cc"), fid("fc"), 7, finish(restore.TurnID, 15)),
	)
	checkFolderGroups(t, commits[len(grants):])

	// Stop on a future vocabulary before interpreting its members or digest.
	future := func(raw []byte) []byte {
		return bytes.Replace(raw, []byte(`"platform":"windows"`), []byte(`"platform":"future","device":1`), 1)
	}
	if _, err := DecodeRuntimeGrantIssuedV2(future(commits[0].Records[1].Payload)); !errors.Is(err, ErrUnsupportedToolRights) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown grant platform: %v", err)
	}
	if _, err := DecodeRuntimeToolRightsReceipt(future(commits[2].Records[2].Payload)); !errors.Is(err, ErrUnsupportedToolRights) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown take platform: %v", err)
	}
	intent := commits[3].Records[1].Payload
	if _, err := DecodeRuntimeFolderChangeIntended(bytes.Replace(intent, []byte("folder.edit"), []byte("folder.future"), 1)); !errors.Is(err, ErrUnsupportedFolderChange) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown operation: %v", err)
	}
	if _, err := DecodeRuntimeFolderChangeIntended(bytes.Replace(intent, []byte(`"state":"file"`), []byte(`"state":"future"`), 1)); !errors.Is(err, ErrUnsupportedFolderChange) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown file state: %v", err)
	}
	result := commits[4].Records[1].Payload
	if _, err := DecodeRuntimeFolderChangeResult(bytes.Replace(result, []byte("applied"), []byte("future"), 1)); !errors.Is(err, ErrUnsupportedFolderChange) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown outcome: %v", err)
	}
}

func checkFolderGroups(t *testing.T, commits []Commit) {
	t.Helper()
	for _, c := range commits {
		if len(c.Records) != 2 {
			t.Fatalf("folder group at %d has %d records", c.First, len(c.Records))
		}
		command, err := DecodeCommand(c.Records[0].Payload)
		if err != nil || !bytes.Equal(mustEncode(command), c.Records[0].Payload) {
			t.Fatalf("command at %d: %v", c.First, err)
		}
		r := c.Records[1]
		var sub FolderChangeSubmission
		switch r.Type {
		case TypeRuntimeFolderChangeIntended:
			p, err := DecodeRuntimeFolderChangeIntended(r.Payload)
			if err != nil || !bytes.Equal(mustEncode(p), r.Payload) || p.CommandID != command.CommandID || p.SubmissionSHA256 != command.SubmissionSHA256 {
				t.Fatalf("intent at %d did not round-trip or bind its command: %v", c.Last, err)
			}
			sub = p.Submission
		case TypeRuntimeFolderChangeResult:
			p, err := DecodeRuntimeFolderChangeResult(r.Payload)
			if err != nil || !bytes.Equal(mustEncode(p), r.Payload) || p.CommandID != command.CommandID || p.SubmissionSHA256 != command.SubmissionSHA256 {
				t.Fatalf("result at %d did not round-trip or bind its command: %v", c.Last, err)
			}
			sub = p.Submission
		default:
			t.Fatalf("unexpected record at %d: %s", c.Last, r.Type)
		}
		again, err := DecodeFolderChangeSubmission(mustEncode(sub))
		if err != nil || Digest(sha256.Sum256(mustEncode(again))) != command.SubmissionSHA256 {
			t.Fatalf("schema-17 preimage at %d: %v", c.Last, err)
		}
	}
}

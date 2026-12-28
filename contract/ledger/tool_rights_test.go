package ledger

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"uuid"
)

const toolRightsDir = "testdata/f3/160/log"

func toolRightsGroup(commit, command uuid.UUID, version int64, sub ToolRightsSubmission, typ string, effect payload) goldenCommit {
	digest := Digest(sha256.Sum256(mustEncode(sub)))
	receipt := RuntimeToolRightsReceipt{command, digest, sub, "applied", version}
	draft := func(name string, v int, p payload) Draft {
		return Draft{Type: name, TypeVersion: v, Actor: ActorOwner, AgentID: sub.AgentID, ExecutionSessionID: fid("b1"), ContextID: fid("d1"), OperationID: command, Payload: mustEncode(p)}
	}
	return goldenCommit{
		header: CommitHeader{ColonyID: fid("60"), CommitID: commit, EventTimeNS: 1793000800000000000 + version},
		drafts: []Draft{draft(TypeCommand, 1, Command{command, digest}), draft(typ, 2, effect), draft(TypeRuntimeToolRightsReceipt, 1, receipt)},
	}
}

// Grants can be interleaved with the records they authorize.
func roundTripToolRights(t *testing.T, dir string, grants []goldenCommit, changes ...goldenCommit) []Commit {
	t.Helper()
	g := mustBuild(t, func() (*goldenLog, error) {
		return buildLog(dir, fid("60"), Consumption{
			TypeCommand: {1}, TypeRuntimeGrantIssued: {1, 2}, TypeRuntimeGrantRevoked: {1, 2}, TypeRuntimeToolRightsReceipt: {1},
			TypeRuntimeFolderChangeIntended: {1}, TypeRuntimeFolderChangeResult: {1},
			TypeRuntimeCommandRequested: {1}, TypeRuntimeCommandReturning: {1}, TypeRuntimeCommandEnded: {1},
			TypeRuntimeOnlineServiceChanged: {1}, TypeRuntimeOnlineActionRequested: {1}, TypeRuntimeOnlineActionEnded: {1},
			TypeRuntimeToolStarted: {1}, TypeRuntimeToolResult: {1}, TypeRuntimeLoopReceipt: {1},
		}, append(grants, changes...))
	})
	path := filepath.Join(g.dir, g.final())
	if *update {
		if err := os.MkdirAll(g.dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, g.files[g.final()], 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, g.files[g.final()]) || bytes.ContainsRune(data, '\r') {
		t.Fatalf("%s differs from the encoded groups, contains CR or cannot be read: %v", path, err)
	}
	t.Logf("%s SHA-256=%x", path, sha256.Sum256(data))
	commits, _, err := readAll(g.dir, ReadOptions{Colony: g.colony, Through: ToEnd, Consume: g.consume})
	if err != nil || len(commits) != len(grants)+len(changes) {
		t.Fatalf("tool rights log: commits %v, error %v", lasts(commits), err)
	}
	for i, c := range commits {
		if i >= len(grants) && c.Records[len(c.Records)-1].Type != TypeRuntimeToolRightsReceipt {
			continue
		}
		if len(c.Records) != 3 || i < len(grants) && c.Last != uint64(3*(i+1)) {
			t.Fatalf("group %d ends at %d with %d records", i, c.Last, len(c.Records))
		}
		command, err := DecodeCommand(c.Records[0].Payload)
		if err != nil {
			t.Fatal(err)
		}
		raw := c.Records[2].Payload
		r, err := DecodeRuntimeToolRightsReceipt(raw)
		if err != nil || !bytes.Equal(mustEncode(r), raw) || r.CommandID != command.CommandID || r.SubmissionSHA256 != command.SubmissionSHA256 {
			t.Fatalf("receipt at %d does not round-trip or bind its command: %v", c.Last, err)
		}
		sub, err := DecodeToolRightsSubmission(mustEncode(r.Submission))
		if err != nil || sub != r.Submission || Digest(sha256.Sum256(mustEncode(sub))) != command.SubmissionSHA256 {
			t.Fatalf("schema-15 preimage at %d: %v", c.Last, err)
		}
		effect := c.Records[1].Payload
		switch sub.Action {
		case "give":
			p, err := DecodeRuntimeGrantIssuedV2(effect)
			if err != nil || !bytes.Equal(mustEncode(p), effect) {
				t.Fatalf("give at %d did not round-trip: %v", c.Last, err)
			}
		case "take":
			q, err := DecodeRuntimeGrantRevokedV2(effect)
			if err != nil || !bytes.Equal(mustEncode(q), effect) {
				t.Fatalf("take at %d did not round-trip: %v", c.Last, err)
			}
		default:
			t.Fatalf("unknown action at %d: %q", c.Last, sub.Action)
		}
	}
	return commits
}

func TestToolRightsRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	agent, workspace, grant := fid("a1"), fid("61"), fid("62")
	give := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: agent, Action: "give", Right: "read", WorkspaceID: workspace}
	take := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: agent, Action: "take", Right: "read"}
	ops := []string{"file.read", "file.search"}
	issue := RuntimeGrantIssuedV2{grant, 0, 1, ToolRightsGrantee{"agent", agent}, ops, ToolRightsRegion{Kind: "workspace", WorkspaceID: workspace}}
	revoke := RuntimeGrantRevokedV2{1, 2, agent, []ToolRightsMask{{grant, ops}}}
	commits := roundTripToolRights(t, toolRightsDir, []goldenCommit{
		toolRightsGroup(fid("c1"), fid("f1"), 1, give, TypeRuntimeGrantIssued, issue),
		toolRightsGroup(fid("c2"), fid("f2"), 2, take, TypeRuntimeGrantRevoked, revoke),
	})
	issued := commits[0].Records[1].Payload
	revoked := commits[1].Records[1].Payload
	if _, err := DecodeRuntimeGrantIssued(issued); !errors.Is(err, ErrInvalid) {
		t.Errorf("version 1 decoded a version 2 give: %v", err)
	}
	if _, err := DecodeRuntimeGrantRevoked(revoked); !errors.Is(err, ErrInvalid) {
		t.Errorf("version 1 decoded a version 2 take: %v", err)
	}

	// A later kind can bring its own members. A malformed operation still
	// invalidates the record even when this build cannot interpret the kind.
	future := bytes.Replace(issued, []byte(`"kind":"workspace"`), []byte(`"kind":"future","address":1`), 1)
	if _, err := DecodeRuntimeGrantIssuedV2(future); !errors.Is(err, ErrUnsupportedToolRights) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown region: %v", err)
	}
	if _, err := DecodeRuntimeGrantIssuedV2(bytes.Replace(future, []byte("file.read"), []byte("file..read"), 1)); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrUnsupportedToolRights) {
		t.Errorf("malformed operation in unknown region: %v", err)
	}
	if _, err := DecodeRuntimeGrantRevokedV2(bytes.Replace(revoked, []byte("file.search"), []byte("future.run"), 1)); !errors.Is(err, ErrUnsupportedToolRights) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown masked operation: %v", err)
	}
	receipt := commits[0].Records[2].Payload
	if _, err := DecodeRuntimeToolRightsReceipt(bytes.Replace(receipt, []byte(`"read"`), []byte(`"future"`), 1)); !errors.Is(err, ErrUnsupportedToolRights) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown right before digest comparison: %v", err)
	}
	if _, err := DecodeRuntimeToolRightsReceipt(bytes.Replace(receipt, []byte(`"read"`), []byte(`"change"`), 1)); !errors.Is(err, ErrInvalid) {
		t.Errorf("receipt no longer matches submission digest: %v", err)
	}
}

func TestToolRightsFinishRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	// Changing the tasks bundle would invalidate earlier grants on replay.
	kind, ops, ok := ToolRightsBundle("tasks")
	if !ok || kind != "assigned_task" || !slices.Equal(ops, []string{"task.cancel", "task.inspect", "task.resume", "task.start", "task.submit", "task.wait"}) {
		t.Fatalf("tasks bundle changed: %s %v", kind, ops)
	}

	agent, grant := fid("a1"), fid("65")
	give := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: agent, Action: "give", Right: "finish"}
	take := give
	take.Action = "take"
	kind, ops, ok = ToolRightsBundle("finish")
	if !ok || kind != "assigned_task" || !slices.Equal(ops, []string{"task.complete"}) {
		t.Fatalf("wrong finish bundle: %s %v", kind, ops)
	}
	issue := RuntimeGrantIssuedV2{grant, 0, 1, ToolRightsGrantee{"agent", agent}, ops, ToolRightsRegion{Kind: kind}}
	revoke := RuntimeGrantRevokedV2{1, 2, agent, []ToolRightsMask{{grant, ops}}}
	roundTripToolRights(t, "testdata/f3/160/finish/log", []goldenCommit{
		toolRightsGroup(fid("c6"), fid("f6"), 1, give, TypeRuntimeGrantIssued, issue),
		toolRightsGroup(fid("c7"), fid("f7"), 2, take, TypeRuntimeGrantRevoked, revoke),
	})
	give.WorkspaceID = fid("61")
	if _, err := give.Encode(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("finish give with a workspace: %v", err)
	}
}

func TestWebRightsRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	agent, grant := fid("a1"), fid("63")
	site := ToolRightsWeb{Access: "site", Origin: WebSite{Scheme: "https", Host: "docs.example", Port: 443}}
	all := ToolRightsWeb{Access: "all_public"}
	give := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: agent, Action: "give", Right: "web", Web: site}
	giveAll, take := give, give
	giveAll.Web = all
	take.Action = "take"
	grantee := ToolRightsGrantee{"agent", agent}
	ops := []string{"web.read"}
	issue := RuntimeGrantIssuedV2{grant, 0, 1, grantee, ops, ToolRightsRegion{Kind: "web", ToolRightsWeb: site}}
	issueAll := RuntimeGrantIssuedV2{fid("64"), 1, 2, grantee, ops, ToolRightsRegion{Kind: "web", ToolRightsWeb: all}}
	revoke := RuntimeGrantRevokedV2{2, 3, agent, []ToolRightsMask{{grant, ops}}}
	commits := roundTripToolRights(t, "testdata/f3/161/log", []goldenCommit{
		toolRightsGroup(fid("c3"), fid("f3"), 1, give, TypeRuntimeGrantIssued, issue),
		toolRightsGroup(fid("c4"), fid("f4"), 2, giveAll, TypeRuntimeGrantIssued, issueAll),
		toolRightsGroup(fid("c5"), fid("f5"), 3, take, TypeRuntimeGrantRevoked, revoke),
	})

	// A future access value can carry its own members, even before the
	// receipt's submission digest can be understood.
	future := func(raw []byte) []byte {
		return bytes.Replace(raw, []byte(`"access":"site"`), []byte(`"access":"future","scope":1`), 1)
	}
	issued := commits[0].Records[1].Payload
	if _, err := DecodeRuntimeGrantIssuedV2(future(issued)); !errors.Is(err, ErrUnsupportedToolRights) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown web region access: %v", err)
	}
	if _, err := DecodeRuntimeToolRightsReceipt(future(commits[0].Records[2].Payload)); !errors.Is(err, ErrUnsupportedToolRights) || errors.Is(err, ErrInvalid) {
		t.Errorf("unknown web submission access: %v", err)
	}
	if _, err := DecodeRuntimeGrantIssuedV2(bytes.Replace(issued, []byte("docs.example"), []byte("Docs.example"), 1)); !errors.Is(err, ErrInvalid) {
		t.Errorf("non-canonical site: %v", err)
	}
}

func TestSearchRightsRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	agent, grant := fid("a1"), fid("66")
	search := ToolRightsSearch{RouteID: fid("67")}
	give := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: agent, Action: "give", Right: "search", Search: search}
	take := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: agent, Action: "take", Right: "search"}
	kind, ops, _ := ToolRightsBundle(give.Right)
	issue := RuntimeGrantIssuedV2{grant, 0, 1, ToolRightsGrantee{"agent", agent}, ops, ToolRightsRegion{Kind: kind, ToolRightsSearch: search}}
	revoke := RuntimeGrantRevokedV2{1, 2, agent, []ToolRightsMask{{grant, ops}}}
	commits := roundTripToolRights(t, "testdata/f3/162/log", []goldenCommit{
		toolRightsGroup(fid("c8"), fid("f8"), 1, give, TypeRuntimeGrantIssued, issue),
		toolRightsGroup(fid("c9"), fid("f9"), 2, take, TypeRuntimeGrantRevoked, revoke),
	})

	// Use a valid operation for the other kind so only route_id is wrong.
	other := bytes.Replace(commits[0].Records[1].Payload, []byte(`"web.search"`), []byte(`"task.complete"`), 1)
	other = bytes.Replace(other, []byte(`"kind":"search"`), []byte(`"kind":"assigned_task"`), 1)
	if _, err := DecodeRuntimeGrantIssuedV2(other); !errors.Is(err, ErrInvalid) {
		t.Errorf("route_id in assigned_task region: %v", err)
	}
}

func TestToolRightsReaderFence(t *testing.T) {
	t.Parallel()
	opts := ReadOptions{Colony: fid("60"), Through: ToEnd, Consume: Consumption{
		TypeCommand: {1}, TypeRuntimeGrantIssued: {1}, TypeRuntimeGrantRevoked: {1},
	}}
	// A take against old grants can also be the first change an old reader sees.
	for i, typ := range []string{TypeRuntimeGrantIssued, TypeRuntimeGrantRevoked} {
		opts.After = uint64(3 * i)
		commits, cursor, err := readAll(toolRightsDir, opts)
		var fence *UnsupportedVersionError
		if !errors.As(err, &fence) || fence.Type != typ || fence.Version != 2 || fence.Seq != opts.After+2 || cursor != opts.After || len(commits) != 0 {
			t.Fatalf("version 1 reader after %d: commits %v, cursor %d, error %v", opts.After, lasts(commits), cursor, err)
		}
	}
	opts.After = 0
	opts.Consume[TypeRuntimeGrantIssued], opts.Consume[TypeRuntimeGrantRevoked] = []int{1, 2}, []int{1, 2}
	opts.Consume[TypeRuntimeToolRightsReceipt] = []int{1}
	commits, cursor, err := readAll(toolRightsDir, opts)
	if err != nil || cursor != 6 || !slices.Equal(seqs(commits), []uint64{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("both versions: records %v, cursor %d, error %v", seqs(commits), cursor, err)
	}
}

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

func toolRightsLog() (*goldenLog, error) {
	colony, agent, workspace, grant := fid("60"), fid("a1"), fid("61"), fid("62")
	group := func(commit, command uuid.UUID, version int64, sub ToolRightsSubmission, typ string, effect payload) goldenCommit {
		digest := Digest(sha256.Sum256(mustEncode(sub)))
		receipt := RuntimeToolRightsReceipt{command, digest, sub, "applied", version}
		draft := func(name string, v int, p payload) Draft {
			return Draft{Type: name, TypeVersion: v, Actor: ActorOwner, AgentID: agent, ExecutionSessionID: fid("b1"), ContextID: fid("d1"), OperationID: command, Payload: mustEncode(p)}
		}
		return goldenCommit{
			header: CommitHeader{ColonyID: colony, CommitID: commit, EventTimeNS: 1793000800000000000 + version},
			drafts: []Draft{draft(TypeCommand, 1, Command{command, digest}), draft(typ, 2, effect), draft(TypeRuntimeToolRightsReceipt, 1, receipt)},
		}
	}
	give := ToolRightsSubmission{15, "owner", agent, "give", "read", workspace}
	take := ToolRightsSubmission{Schema: 15, Actor: "owner", AgentID: agent, Action: "take", Right: "read"}
	ops := []string{"file.read", "file.search"}
	issue := RuntimeGrantIssuedV2{grant, 0, 1, ToolRightsGrantee{"agent", agent}, ops, ToolRightsRegion{"workspace", workspace}}
	revoke := RuntimeGrantRevokedV2{1, 2, agent, []ToolRightsMask{{grant, ops}}}
	return buildLog(toolRightsDir, colony, Consumption{
		TypeCommand: {1}, TypeRuntimeGrantIssued: {1, 2}, TypeRuntimeGrantRevoked: {1, 2}, TypeRuntimeToolRightsReceipt: {1},
	}, []goldenCommit{
		group(fid("c1"), fid("f1"), 1, give, TypeRuntimeGrantIssued, issue),
		group(fid("c2"), fid("f2"), 2, take, TypeRuntimeGrantRevoked, revoke),
	})
}

func TestToolRightsRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	g := mustBuild(t, toolRightsLog)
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
	if err != nil || !slices.Equal(lasts(commits), []uint64{3, 6}) || len(commits[0].Records) != 3 || len(commits[1].Records) != 3 {
		t.Fatalf("give and take groups: commits %v, error %v", lasts(commits), err)
	}
	for _, c := range commits {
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
	}
	issued := commits[0].Records[1].Payload
	p, err := DecodeRuntimeGrantIssuedV2(issued)
	if err != nil || !bytes.Equal(mustEncode(p), issued) {
		t.Fatalf("give did not round-trip: %v", err)
	}
	revoked := commits[1].Records[1].Payload
	q, err := DecodeRuntimeGrantRevokedV2(revoked)
	if err != nil || !bytes.Equal(mustEncode(q), revoked) {
		t.Fatalf("take did not round-trip: %v", err)
	}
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

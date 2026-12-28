package ledger

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

const taskListDir = "testdata/f3/166/log"

func taskListLog() (*goldenLog, error) {
	// Use the F3-10 registration unchanged so the first receipt is version 1.
	groups := privateInputs()[:1]
	origin := Origin{fid("a1"), fid("b1"), fid("d1")}
	binding := TaskBinding{fid("51"), fid("52"), 1}
	const start = 1793000900000000000
	limits := TaskListLimits{2, start + 60000000000, 500000}
	on := TaskListOnArguments{limits.MaxTurns, 60000000000, limits.AllowanceMicros}
	run := fid("71")
	add := func(actor Actor, action, state string, count int64, args any, details TaskListEndArguments) {
		index := len(groups)
		command := fid(fmt.Sprintf("%02x", 0x80+index))
		version := int64(index)
		sub := TaskListSubmission{16, string(actor), origin, "task_list." + action, run, version - 1, args}
		digest := Digest(sha256.Sum256(mustEncode(sub)))
		effect := RuntimeTaskListChanged{run, version - 1, version, action, state, limits, count, details.Reason, details.Cause, details.TaskBinding, details.TurnID, details.RelatedTaskID}
		receipt := RuntimeCommandReceiptV2{command, digest, sub, "recorded", 6 + 3*(version-1) + 2}
		draft := func(typ string, v int, principal Actor, p payload) Draft {
			return Draft{Type: typ, TypeVersion: v, Actor: principal, AgentID: origin.AgentID, ExecutionSessionID: origin.SessionID, ContextID: origin.ContextID, OperationID: command, Payload: mustEncode(p)}
		}
		groups = append(groups, goldenCommit{
			header: CommitHeader{ColonyID: privateColony, CommitID: fid(fmt.Sprintf("%02x", 0xe0+index)), EventTimeNS: start + version - 1},
			drafts: []Draft{draft(TypeCommand, 1, actor, Command{command, digest}), draft(TypeRuntimeTaskListChanged, 1, ActorCore, effect), draft(TypeRuntimeCommandReceipt, 2, actor, receipt)},
		})
	}
	empty := TaskListEmptyArguments{}
	add(ActorOwner, "on", "on", 0, on, TaskListEndArguments{})
	add(ActorCore, "turn", "on", 1, TaskListTurnArguments{fid("61"), binding}, TaskListEndArguments{TaskBinding: &binding, TurnID: fid("61")})
	end := TaskListEndArguments{Reason: "start_refused", Cause: "denied", TaskBinding: &binding, TurnID: fid("61")}
	add(ActorCore, "end", "stopped", 1, end, end)
	add(ActorOwner, "resume", "on", 1, empty, TaskListEndArguments{})
	add(ActorCore, "turn", "on", 2, TaskListTurnArguments{fid("62"), binding}, TaskListEndArguments{TaskBinding: &binding, TurnID: fid("62")})
	add(ActorOwner, "off", "stopped", 2, empty, TaskListEndArguments{Reason: "owner_off"})
	run = fid("72")
	limits.DeadlineUTCNS += 6
	add(ActorOwner, "on", "on", 0, on, TaskListEndArguments{})
	add(ActorOwner, "stop", "stopped", 0, empty, TaskListEndArguments{Reason: "owner_stop"})
	consume := maps.Clone(privateTypes)
	consume[TypeRuntimeTaskListChanged], consume[TypeRuntimeCommandReceipt] = []int{1}, []int{1, 2}
	return buildLog(taskListDir, privateColony, consume, groups)
}

func TestTaskListRoundTrip(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	g := mustBuild(t, taskListLog)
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
	commits, cursor, err := readAll(g.dir, ReadOptions{Colony: g.colony, After: 6, Through: ToEnd, Consume: g.consume})
	if err != nil || len(commits) != 8 || cursor != 30 {
		t.Fatalf("task list groups: commits %v, cursor %d, error %v", lasts(commits), cursor, err)
	}
	for _, c := range commits {
		command, err := DecodeCommand(c.Records[0].Payload)
		if err != nil || !bytes.Equal(mustEncode(command), c.Records[0].Payload) {
			t.Fatalf("command at %d: %v", c.First, err)
		}
		effect, err := DecodeRuntimeTaskListChanged(c.Records[1].Payload)
		if err != nil || !bytes.Equal(mustEncode(effect), c.Records[1].Payload) {
			t.Fatalf("change at %d: %v", c.First+1, err)
		}
		raw := c.Records[2].Payload
		r, err := DecodeRuntimeCommandReceiptV2(raw)
		if err != nil || !bytes.Equal(mustEncode(r), raw) || r.CommandID != command.CommandID || r.SubmissionSHA256 != command.SubmissionSHA256 || r.EffectSequence != int64(c.Records[1].Seq) {
			t.Fatalf("receipt at %d does not round-trip or bind its command and effect: %v", c.Last, err)
		}
		sub, err := DecodeTaskListSubmission(mustEncode(r.Submission))
		if err != nil || sub.Operation != "task_list."+effect.Action || Digest(sha256.Sum256(mustEncode(sub))) != command.SubmissionSHA256 {
			t.Fatalf("schema-16 preimage at %d: %v", c.Last, err)
		}
	}
	raw := commits[0].Records[2].Payload
	command, err := DecodeCommand(commits[0].Records[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	digest := []byte(fmt.Sprintf("%x", command.SubmissionSHA256[:]))
	other := []byte(fmt.Sprintf("%x", sha256.Sum256(raw)))
	bad := bytes.Replace(raw, digest, other, 1)
	if _, err := DecodeRuntimeCommandReceiptV2(bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("receipt with a digest different from the command: %v", err)
	}
}

func TestTaskListOldReaderRefuses(t *testing.T) {
	t.Parallel()
	opts := ReadOptions{Colony: privateColony, Through: ToEnd, Consume: privateTypes}
	_, cursor, err := readAll(privateDir, opts)
	if err != nil || cursor != mustPrivate(t).end().Seq {
		t.Fatalf("never-enabled log: cursor %d, error %v", cursor, err)
	}
	commits, cursor, err := readAll(taskListDir, opts)
	var fence *UnsupportedVersionError
	if !errors.As(err, &fence) || fence.Type != TypeRuntimeCommandReceipt || fence.Version != 2 || fence.Seq != 9 || cursor != 6 || len(commits) != 1 {
		t.Fatalf("version 1 reader: commits %v, cursor %d, error %v", lasts(commits), cursor, err)
	}
}

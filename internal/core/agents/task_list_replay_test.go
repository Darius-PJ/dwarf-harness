package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func submitListFixture(t *testing.T, f *serviceFixture, d []ledger.Draft) {
	t.Helper()
	if _, err := f.store.Submit(context.Background(), d[0], d[1:]); err != nil {
		t.Fatal(err)
	}
}

func TestTaskListReplay(t *testing.T) {
	t.Parallel()
	_, groups := scopedGoldenCommits(t, "166")
	for _, name := range []string{"resume_then_off", "over_turn_limit"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := scopedGoldenFixture(t, "10", 1)
			for _, group := range groups[1:6] {
				submitListFixture(t, f, draftsOf(group))
			}
			last := draftsOf(groups[6])
			if name == "over_turn_limit" {
				// Attempt a third distinct turn instead of off. Keep the wire
				// count at the cap so the individual payloads are valid.
				last = draftsOf(groups[5])
				r := scopedDecode(t, ledger.DecodeRuntimeCommandReceiptV2, last[2].Payload)
				a := r.Submission.Arguments.(ledger.TaskListTurnArguments)
				a.TurnID = uuid.NewV7()
				r.Submission.Arguments = a
				r.Submission.ExpectedVersion++
				r.CommandID, r.EffectSequence = uuid.NewV7(), int64(f.store.Durable()+2)
				r.SubmissionSHA256 = sha256.Sum256(testPayload(t, r.Submission))
				c := scopedDecode(t, ledger.DecodeRuntimeTaskListChanged, last[1].Payload)
				c.ExpectedVersion, c.Version, c.TurnID = c.Version, c.Version+1, a.TurnID
				for i := range last {
					last[i].OperationID = r.CommandID
				}
				last[0].Payload = testPayload(t, ledger.Command{CommandID: r.CommandID, SubmissionSHA256: r.SubmissionSHA256})
				last[1].Payload, last[2].Payload = testPayload(t, c), testPayload(t, r)
			}
			submitListFixture(t, f, last)
			ctx := context.Background()
			before := f.store.Durable()
			s, report, err := Open(ctx, f.store, f.root, DefaultLimits())
			f.service = s
			if name == "over_turn_limit" {
				if !errors.Is(err, ErrInconsistent) || s != nil || f.store.Durable() != before {
					t.Fatalf("Open did not refuse a turn past the cap without writing: %v", err)
				}
				return
			}
			if err != nil || len(report.Issues) != 0 || f.store.Durable() != before {
				t.Fatalf("replay changed the log or refused a valid list: %+v %v", report, err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			list := s.p.taskLists[last[0].AgentID]
			c := list.snapshot
			first := scopedDecode(t, ledger.DecodeRuntimeTaskListChanged, groups[2].Records[1].Payload)
			second := scopedDecode(t, ledger.DecodeRuntimeTaskListChanged, groups[5].Records[1].Payload)
			if list.unsupported || c.Version != 6 || c.RunID != first.RunID || c.State != "stopped" || c.Reason != "owner_off" || c.Limits != first.Limits || c.TurnsStarted != 2 || !list.turns[first.TurnID] || !list.turns[second.TurnID] || list.lastTurn.TurnID != second.TurnID {
				t.Fatalf("resume or off lost the run, its turn history or its limits: %+v", list)
			}
			end := groups[3].Records[0].OperationID
			match, err := s.findCommand(ctx, nil, end, 0, before)
			if err != nil || !match.found || match.taskList == nil || match.taskList.change.Reason != "start_refused" {
				t.Fatalf("earlier stop is not recoverable by command ID: %v", err)
			}
		})
	}
}

func TestTaskBoundaryReplay(t *testing.T) {
	t.Parallel()
	_, loops := loopGoldenGroups(t)
	ending := loops[len(loops)-1].index
	_, lists := scopedGoldenCommits(t, "166")
	for _, name := range []string{"enabled", "never_enabled"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, commits := scopedGoldenFixture(t, "15", ending)
			if name == "enabled" {
				// Both chapters use the same agent, with the list on General
				// and this released turn on the agent's work context.
				on := draftsOf(lists[1])
				r := scopedDecode(t, ledger.DecodeRuntimeCommandReceiptV2, on[2].Payload)
				r.EffectSequence = int64(f.store.Durable() + 2)
				on[2].Payload = testPayload(t, r)
				submitListFixture(t, f, on)
			}
			g, err := decodeLoopGroup(draftsOf(commits[ending]), commits[ending].First)
			if err != nil {
				t.Fatal(err)
			}
			a := g.receipt.Submission.Arguments.(ledger.LoopEndArguments)
			a.Outcome, a.Reason, a.FinalMessageObject = "yielded", "task_boundary", nil
			g.receipt.Submission.Arguments = a
			g.ending.Outcome, g.ending.Reason, g.ending.FinalMessageObject = a.Outcome, a.Reason, nil
			submitListFixture(t, f, loopGroupDrafts(t, g, f.store.Durable()+1))
			before := f.store.Durable()
			s, report, err := Open(context.Background(), f.store, f.root, DefaultLimits())
			f.service = s
			if name == "enabled" {
				if err != nil || len(report.Issues) != 0 || f.store.Durable() != before {
					t.Fatalf("Open refused or rewrote an enabled agent's yield: %+v %v", report, err)
				}
			} else if !errors.Is(err, ErrInconsistent) || s != nil || f.store.Durable() != before {
				t.Fatalf("Open did not reject a yield before the first task list record: %v", err)
			}
		})
	}
}

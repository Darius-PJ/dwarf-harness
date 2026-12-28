package launcher

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

func TestTaskListWire(t *testing.T) {
	t.Parallel()
	change := TaskListSet{AgentID: testID(2), Action: "on", MaxTurns: 8, DurationNS: 1800000000000, AllowanceMicros: 2500000, NoticeShown: true}
	req := Request{Envelope: testEnvelope("request"), RPCID: 1, Operation: "task_list.set", CommandID: testID(3), Arguments: change}
	raw := mustEncode(t, req, req.Operation)
	if got, err := readyServer(t).Decode(raw); err != nil || !reflect.DeepEqual(got, req) {
		t.Fatalf("set lost its identity or limits: %#v: %v", got, err)
	}
	bad := bytes.Replace(raw, []byte(`"action":"on"`), []byte(`"action":"extend"`), 1)
	if _, err := readyServer(t).Decode(bad); !errors.Is(err, ErrProtocol) {
		t.Fatalf("unknown action was not refused: %v", err)
	}
	status := Request{Envelope: testEnvelope("request"), RPCID: 2, Operation: "task_list.status", Arguments: TaskListStatus{AgentID: change.AgentID}}
	result := TaskListResult{Outcome: "status", RunID: testID(4), State: "on", MaxTurns: 8, TurnsStarted: 2, DeadlineUTCNS: 1900000000000000000, AllowanceMicros: 2500000, SettledMicros: "9223372036854775808", HeldMicros: "0", RemainingMicros: "-9223372036852275808", ThroughSeq: 100}
	for _, frame := range []any{status, Response{Envelope: testEnvelope("response"), RPCID: 2, Code: OK, Last: true, Result: result}} {
		got, err := Decode(mustEncode(t, frame, status.Operation), status.Operation)
		if err != nil || !reflect.DeepEqual(got, frame) {
			t.Fatalf("status lost exact balances: %#v: %v", got, err)
		}
	}
}

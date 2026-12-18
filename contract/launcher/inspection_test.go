package launcher

import (
	"reflect"
	"testing"
)

func TestInspectionRoundTripAndDisclosure(t *testing.T) {
	t.Parallel()
	page := InspectionPage{QueryID: testID(30), ThroughSequence: 40, Mode: "ordinary", Rows: []TimelineRow{{Sequence: 12, Kind: "workspace.scratch_changed", AgentID: testID(4), ContextID: testID(6), TurnID: testID(8), ChangedCount: 1, Withheld: "withheld_local_content"}}, Next: true}
	rows := []struct {
		op           string
		args, result any
	}{
		{"inspect.timeline", InspectTimeline{AgentID: testID(4)}, page},
		{"inspect.next", InspectQuery{QueryID: page.QueryID}, page},
		{"inspect.close", InspectQuery{QueryID: page.QueryID}, EmptyResult{}},
		{"inspect.diagnostic", InspectDiagnostic{}, DiagnosticStatus{}},
	}
	for _, row := range rows {
		request := Request{Envelope: testEnvelope("request"), RPCID: 1, Operation: row.op, Arguments: row.args}
		got, err := Decode(mustEncode(t, request, ""), "")
		if err != nil || !reflect.DeepEqual(got, request) {
			t.Fatalf("%s request: %#v %v", row.op, got, err)
		}
		response := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Last: true, Result: row.result}
		got, err = Decode(mustEncode(t, response, row.op), row.op)
		if err != nil || !reflect.DeepEqual(got, response) {
			t.Fatalf("%s result: %#v %v", row.op, got, err)
		}
	}
	page.Rows[0].ChangedPath = "private/path-sentinel"
	response := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Last: true, Result: page}
	if _, err := Encode(response, "inspect.timeline"); err == nil {
		t.Fatal("ordinary page allowed local detail")
	}
	page.Mode = "diagnostic"
	response.Result = page
	if _, err := Encode(response, "inspect.timeline"); err != nil {
		t.Fatal(err)
	}
}

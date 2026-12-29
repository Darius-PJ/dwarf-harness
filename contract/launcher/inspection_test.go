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
	recent := InspectionPage{Kind: "timeline", View: "plain", QueryID: testID(30), ThroughSequence: 40, Mode: "ordinary", Counted: 7,
		Rows: []TimelineRow{{Sequence: 34, Kind: "runtime.tool_result", Status: "ok", Operation: "web.read", AgentID: testID(4), SessionID: testID(5), ContextID: testID(6), TurnID: testID(7), ToolID: testID(8), SourceSequence: 26,
			Facts: &TimelineFacts{Tool: &TimelineTool{Site: "https://example.org"}}}}}
	reply := Response{Envelope: testEnvelope("response"), RPCID: 1, Code: OK, Last: true, Result: recent}
	got, err := Decode(mustEncode(t, reply, "inspect.timeline"), "inspect.timeline")
	if err != nil || !reflect.DeepEqual(got, reply) {
		t.Fatalf("recent round trip: %+v %v", got, err)
	}
	recent.Rows[0].Facts.Tool.Site += "/private?q=secret"
	if _, err := Encode(reply, "inspect.next"); err == nil {
		t.Fatal("page address escaped as a site")
	}
	recent.Rows[0].Facts.Tool.Site = "https://example.org"
	recent.Rows[0].Withheld = "content_withheld"
	if _, err := Encode(reply, "inspect.timeline"); err == nil {
		t.Fatal("withheld notice disclosed its site")
	}
	recent.Rows[0].Withheld = ""
	recent.View, recent.Counted = "details", 0
	reply.Result = recent
	if _, err := Encode(reply, "inspect.timeline"); err == nil {
		t.Fatal("plain facts escaped on a technical page")
	}
	r := &recent.Rows[0]
	r.Facts = nil
	r.Web = &WebNotice{ToolID: r.ToolID, Outcome: "denied", Cause: WebCause{Code: "web_right_taken"}}
	if _, err := Encode(reply, "inspect.timeline"); err == nil {
		t.Fatal("a successful read carried a denial")
	}
	recent.View = "plain"
	r.Web = nil
	r.Kind, r.Operation, r.Status = "runtime.folder_change_result", "folder.rename", "applied"
	r.Folder = &FolderNotice{ToolID: r.ToolID, FolderID: testID(9), Folder: "Notes", Operation: r.Operation,
		Path: "z.txt", NewPath: "a.txt", Native: r.Status, Change: r.SourceSequence}
	reply.Result = recent
	if got, err := Decode(mustEncode(t, reply, "inspect.timeline"), "inspect.timeline"); err != nil || !reflect.DeepEqual(got, reply) {
		t.Fatalf("native change: %+v %v", got, err)
	}
	r.Folder.Change--
	if _, err := Encode(reply, "inspect.timeline"); err == nil {
		t.Fatal("native end described another change")
	}
	r.Folder.Change = r.SourceSequence
	r.Folder.NewPath = "../outside.txt"
	if _, err := Encode(reply, "inspect.timeline"); err == nil {
		t.Fatal("native rename disclosed a path outside its folder")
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

package launcherclient

import (
	"context"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

func TestInspectionScanContinuation(t *testing.T) {
	t.Parallel()
	id := uuid.NewV7()
	requests := make(chan launcher.Request, 4)
	calls := 0
	client, _ := pipeClient(t, func(request launcher.Request) any {
		requests <- request
		calls++
		page := launcher.InspectionPage{QueryID: id, ThroughSequence: 50, Mode: "ordinary", Rows: []launcher.TimelineRow{}, Next: true, ScanPending: true}
		if calls == 4 {
			page.Next, page.ScanPending = false, false
			page.Rows = []launcher.TimelineRow{{Sequence: 50, Kind: "envelope"}}
		}
		return page
	})
	progress := 0
	page, err := client.inspectionPage(context.Background(), "inspect.timeline", launcher.InspectTimeline{}, func() { progress++ }, 2)
	if err != nil || !page.ScanPending || !page.Next || page.QueryID != id || progress != 1 || len(requests) != 3 {
		t.Fatalf("scan guard lost query/progress: %+v progress=%d requests=%d err=%v", page, progress, len(requests), err)
	}
	first := <-requests
	if first.Operation != "inspect.timeline" {
		t.Fatal("first request", first.Operation)
	}
	for range 2 {
		request := <-requests
		if request.Operation != "inspect.next" || request.Arguments.(launcher.InspectQuery).QueryID != id {
			t.Fatal("automatic continuation restarted query", request.Operation)
		}
	}
	page, err = client.InspectionNext(context.Background(), page.QueryID, func() { progress++ })
	if err != nil || page.Next || len(page.Rows) != 1 || page.Rows[0].Sequence != 50 || progress != 1 {
		t.Fatalf("explicit more failed to finish held query: %+v %v", page, err)
	}
	last := <-requests
	if last.Operation != "inspect.next" || last.Arguments.(launcher.InspectQuery).QueryID != id {
		t.Fatal("more lost held query", last.Operation)
	}
}

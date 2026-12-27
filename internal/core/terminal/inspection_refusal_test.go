package terminal

import (
	"io"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

func TestLogQueuedTimelineConnectionLoss(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	r := runner{ctx: t.Context(), cfg: Config{Format: Log, Output: &out}, selected: lineIDs{agent: uuid.NewV7()}}
	peer := inspectionPeer(t, func(req launcher.Request) any {
		t.Error("queued read reached the host", req.Operation)
		return nil
	})
	r.install(Connection{Inspector: peer})
	// Lose the connection after accepting the line, before the worker takes it.
	r.line("/timeline")
	r.lost(io.ErrUnexpectedEOF)
	const want = "[terminal] not_sent:  id=00000000-0000-0000-0000-000000000000 turn=00000000-0000-0000-0000-000000000000 the command was not sent and will not be replayed; next: use /reconnect, then send it again only if it is still wanted\n"
	if !strings.HasSuffix(out.String(), "\n"+want) {
		t.Fatalf("queued inspection changed the log refusal: %q", out.String())
	}
}

type inspectionOwnerRefusal struct{}

func (inspectionOwnerRefusal) Error() string { return "private error text" }
func (inspectionOwnerRefusal) OwnerRefusal() (launcher.Code, launcher.RefusalDetail, string) {
	return launcher.Busy, launcher.RefusalDetail{Class: "runtime", Reason: "paid_active", Name: "check-one"}, "running"
}
func TestInspectionRefusalKeepsCodeAdviceAndMetadata(t *testing.T) {
	text := (&runner{}).describe(inspectionOwnerRefusal{})
	for _, want := range []string{"paid_active", "name=check-one", "state=running", hostCauses["busy"].Cause, hostCauses["busy"].Next} {
		if !strings.Contains(text, want) {
			t.Fatalf("lost actionable refusal detail %q: %s", want, text)
		}
	}
	if strings.Contains(text, "private error text") || strings.Contains(text, hostCauses["unavailable"].Cause) {
		t.Fatal(text)
	}
}

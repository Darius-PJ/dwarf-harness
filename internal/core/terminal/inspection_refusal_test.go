package terminal

import (
	"strings"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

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

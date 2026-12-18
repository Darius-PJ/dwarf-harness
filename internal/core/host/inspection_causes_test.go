package host

import (
	"errors"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/agents"
)

func TestInspectionSynchronousRefusalKeepsCause(t *testing.T) {
	t.Parallel()
	scope, route, credential := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	for _, row := range []struct {
		err    error
		code   launcher.Code
		reason string
	}{
		{errors.Join(agents.ErrDenied, &agents.RefusalCause{Code: "spend_disabled", Scope: ledger.PaidScope{Kind: "grant", ID: scope}, RouteID: route, CredentialScopeID: credential}, errors.New("private-native-error")), launcher.Unauthorized, "spend_disabled"},
		{&agents.BusyError{Reason: "budget_exposure", Scope: ledger.PaidScope{Kind: "grant", ID: scope}}, launcher.Busy, "budget_exposure"},
	} {
		c := &connection{ctx: t.Context(), id: uuid.NewV7(), output: make(chan outbound, 1)}
		request := launcher.Request{RPCID: 1, Operation: "session.submit"}
		c.respondError(request, refusalCode(row.err), nil, row.err)
		message := <-c.output
		raw, err := launcher.Encode(*message.response, message.operation)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := launcher.Decode(raw, message.operation)
		if err != nil {
			t.Fatal(err)
		}
		response := decoded.(launcher.Response)
		if response.Code != row.code || response.Refusal == nil || response.Refusal.Reason != row.reason || response.Refusal.ScopeKind != "grant" || response.Refusal.ScopeID != scope || response.Refusal.Operation != "session.submit" {
			t.Fatalf("lost typed cause: %s", raw)
		}
		if row.reason == "spend_disabled" && (response.Refusal.RouteID != route || response.Refusal.CredentialScopeID != credential) {
			t.Fatalf("lost route identity: %s", raw)
		}
		if strings.Contains(string(raw), "private-native-error") {
			t.Fatal("raw error leaked")
		}
	}
}

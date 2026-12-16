package agents

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// NewMidTurnTerminalHostFixture constructs and closes the colony before the
// helper host starts. Its provider serves only the four assigned requests.
func NewMidTurnTerminalHostFixture(t *testing.T) (TerminalHostFixture, uuid.UUID) {
	t.Helper()
	const source = "package check\nimport \"testing\"\nfunc TestRequired(t *testing.T){t.Fatal(\"terminal check diagnostic\")}\n"
	var workspaceID uuid.UUID
	var posts atomic.Int64
	f := newValidationFixture(t, []string{source}, false, func(w http.ResponseWriter, r *http.Request) {
		model, _ := turnRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		call := posts.Add(1)
		switch call {
		case 1, 2, 4:
			fmt.Fprint(w, turnAnthropic(model, []struct{ ID, Name, Arguments string }{{fmt.Sprintf("terminal-check-%d", call), "checks_run_v1", midTurnArguments(workspaceID, false)}}, ""))
		case 3:
			fmt.Fprint(w, turnAnthropic(model, nil, "answer"))
		default:
			t.Error("recording failure caused an extra provider request")
			fmt.Fprint(w, turnAnthropic(model, nil, "stop"))
		}
	})
	workspaceID = f.registered.ID
	f.capacity.Validation.MidTurnChecks = midTurnBounds(1, 900000)
	f.activate(t)
	midTurnGrant(t, f, bindingOf(f.origin), workspaceID)
	f.raiseDispatchBound(t, &f.setting)
	h := TerminalHostFixture{Root: f.root, ColonyID: f.store.Colony(), Authority: f.service.deps.paidTestAuthority}
	conn, err := tls.Dial("tcp", h.Authority, &tls.Config{RootCAs: f.service.deps.paidTestRoots, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	h.Certificate = conn.ConnectionState().PeerCertificates[0].Raw
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	h.Settings.Contexts = []terminal.ContextSettings{promotionTerminalSetting(f.setting)}
	h.Settings.ValidationCapacity = f.capacity.Validation
	h.Settings.CredentialBindings = []terminal.CredentialBinding{{ScopeID: f.credential.ScopeID, Provider: "anthropic", SourceKind: "environment", SourceLocator: paidTestEnvironment, RevokePreviousVersion: f.credential.CredentialVersion}}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		t.Logf("terminal_provider_requests=%d", posts.Load())
		if !t.Failed() && posts.Load() != 4 {
			t.Errorf("terminal provider requests: want=4 got=%d", posts.Load())
		}
	})
	return h, workspaceID
}

// BindMidTurnTerminalHost runs only at the host's existing pre-loop binding
// stage. It changes no executor: the second real native start arms one failure
// at the audit-body publication boundary.
func BindMidTurnTerminalHost(ctx context.Context, s *Service, fixture TerminalHostFixture, settings terminal.Settings) (terminal.Settings, error) {
	settings, err := fixture.Bindings(ctx, s, settings)
	if err != nil {
		return settings, err
	}
	store := &midTurnTerminalFaultStore{privateStore: s.store}
	var starts atomic.Int64
	s.deps.midTurnStarted = func(uuid.UUID, int64, int) {
		if starts.Add(1) == 2 {
			store.armed.Store(true)
		}
	}
	s.store = store
	return settings, nil
}

type midTurnTerminalFaultStore struct {
	privateStore
	armed, failed atomic.Bool
}

func (s *midTurnTerminalFaultStore) PublishBody(ctx context.Context, body io.Reader) (ledger.Digest, int64, error) {
	if s.armed.Load() && s.failed.CompareAndSwap(false, true) {
		return ledger.Digest{}, 0, errors.New("synthetic audit-body publication failure")
	}
	return s.privateStore.PublishBody(ctx, body)
}

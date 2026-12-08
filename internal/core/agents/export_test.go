package agents

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/providers"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// TerminalHostFixture contains only the inputs needed to reopen the real colony
// in a helper host. No test authority is compiled into the production binary.
type TerminalHostFixture struct {
	Root, Authority string
	ColonyID        uuid.UUID
	Certificate     []byte
	Settings        terminal.Settings
}

func NewTerminalHostFixture(t *testing.T, handler http.HandlerFunc, maxLive int64) TerminalHostFixture {
	t.Helper()
	f := newTurnFixture(t, "anthropic", handler, nil)
	second := f.workSetting(t, 231000, "Catch-up work")
	f.raiseDispatchBound(t, &f.setting, &second)
	out := TerminalHostFixture{Root: f.root, ColonyID: f.store.Colony(), Authority: f.service.deps.paidTestAuthority}
	// Obtain the fixture server's certificate over its trusted TLS connection;
	// the handshake sends no provider request.
	conn, err := tls.Dial("tcp", out.Authority, &tls.Config{RootCAs: f.service.deps.paidTestRoots, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	out.Certificate = conn.ConnectionState().PeerCertificates[0].Raw
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	for _, setting := range []LoopContextSettings{f.setting, second} {
		p := setting.Policy
		out.Settings.Contexts = append(out.Settings.Contexts, terminal.ContextSettings{AgentID: setting.Binding.AgentID, ContextID: setting.Binding.ContextID, RouteID: setting.RouteID, ExpectedRouteVersion: setting.ExpectedRouteVersion, CredentialScopeID: setting.CredentialScopeID, MaxOutputTokens: setting.MaxOutputTokens, DisplayTitle: setting.DisplayTitle, TaskBinding: setting.TaskBinding, Policy: terminal.Policy{MaxModelCalls: p.MaxModelCalls, MaxToolCalls: p.MaxToolCalls, TimeoutMS: setting.TimeoutMS, MaxArgumentBytes: p.MaxArgumentBytes, MaxResultBytes: p.MaxResultBytes, MaxDiscoveryEntries: p.MaxDiscoveryEntries, MaxSearchEntries: p.MaxSearchEntries, MaxSearchMatches: p.MaxSearchMatches, MaxLiveBytes: maxLive}})
	}
	out.Settings.CredentialBindings = []terminal.CredentialBinding{{ScopeID: f.credential.ScopeID, Provider: "anthropic", SourceKind: "environment", SourceLocator: paidTestEnvironment, RevokePreviousVersion: f.credential.CredentialVersion}}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Load keeps the store type inside this test-only seam; the external fixture
// needs no ledgerstore import just to supply Configuration.Load.
func (f TerminalHostFixture) Load() func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
	return func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return f.Settings, true, nil
	}
}

func (f TerminalHostFixture) Bindings(ctx context.Context, s *Service, settings terminal.Settings) (terminal.Settings, error) {
	certificate, err := x509.ParseCertificate(f.Certificate)
	if err != nil {
		return settings, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(certificate)
	s.deps.paidTestAuthority, s.deps.paidTestRoots = f.Authority, roots
	limits := s.paid.limits
	limits.DispatchTimeout, limits.TLSHandshakeTimeout, limits.ResponseHeaderTimeout = 30*time.Minute, 30*time.Minute, 30*time.Minute
	transport, err := providers.NewTransportWithRoots(providers.Limits{MaxActivePaid: limits.MaxActivePaid, DispatchTimeout: limits.DispatchTimeout, TLSHandshakeTimeout: limits.TLSHandshakeTimeout, ResponseHeaderTimeout: limits.ResponseHeaderTimeout}, roots, nil)
	if err != nil {
		return settings, err
	}
	s.paid.transport.CloseIdleConnections()
	s.paid.limits, s.paid.transport = limits, transport
	first := settings.Contexts[0]
	route := s.p.paidRoutes[first.RouteID]
	profile := providerProfile(route.Profile)
	profile.Authority = f.Authority
	profile.CapabilityVersion += "-helper-host"
	raw, err := profile.Canonical()
	if err != nil {
		return settings, err
	}
	_, err = s.ConfigurePaidRoute(ctx, Binding{AgentID: first.AgentID, ContextID: first.ContextID}, PaidRouteConfiguration{CommandID: uuid.NewV7(), RouteID: route.RouteID, ExpectedVersion: route.Version, Enabled: true, CredentialScopeID: route.CredentialScopeID, Profile: raw})
	if err != nil {
		return settings, err
	}
	for i := range settings.Contexts {
		settings.Contexts[i].ExpectedRouteVersion = s.p.paidRoutes[settings.Contexts[i].RouteID].Version
	}
	return settings, nil
}

func TerminalNoPersistedValue(t *testing.T, root, value string) {
	t.Helper()
	loopNoPersistedValue(t, root, value)
}

// TerminalObserveLiveOverflow only reads subscribers captured before the test
// stalls a view. Closed subscribers have left live.subs but remain observable.
func TerminalObserveLiveOverflow(s *Service, turn uuid.UUID) func() (int, int) {
	s.mu.Lock()
	runtime := s.loop
	s.mu.Unlock()
	runtime.mu.Lock()
	active := runtime.turns[turn]
	runtime.mu.Unlock()
	if active == nil {
		return nil
	}
	live := active.live
	live.mu.Lock()
	subs := make([]*loopTextSubscriber, 0, len(live.subs))
	for sub := range live.subs {
		subs = append(subs, sub)
	}
	live.mu.Unlock()
	return func() (int, int) {
		live.mu.Lock()
		defer live.mu.Unlock()
		overflowed := 0
		for _, sub := range subs {
			if sub.closed && sub.err == session.ErrReattachRequired {
				overflowed++
			}
		}
		return len(subs), overflowed
	}
}

// TerminalRequestRecords reads the real complete ledger prefix, without
// acquiring its writer, for the reconnect row's no-replay oracle.
func TerminalRequestRecords(t *testing.T, f TerminalHostFixture, command, turn uuid.UUID) (bindings, admissions int, through uint64) {
	t.Helper()
	reader, err := ledger.OpenReader(filepath.Join(f.Root, "log"), ledger.ReadOptions{Colony: f.ColonyID, Through: ledger.ToEnd, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	}()
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		through = commit.Last
		for _, record := range commit.Records {
			if record.Type == ledger.TypeRuntimeWorkAdmitted && record.TurnID == turn {
				admissions++
			}
			if record.Type == ledger.TypeLauncherCommandBound {
				bound, err := ledger.DecodeLauncherCommandBound(record.Payload)
				if err != nil {
					t.Fatal(err)
				}
				if bound.RequestID == command {
					bindings++
				}
			}
		}
	}
}

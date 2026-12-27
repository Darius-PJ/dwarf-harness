package agents

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

// PromotionTerminalFixture finishes all colony construction before a helper
// host owns it. Its remaining methods only observe or serve the check's pipe.
type PromotionTerminalFixture struct {
	Host        TerminalHostFixture
	WorkspaceID uuid.UUID
	CommonDir   string
	SubjectPath string // first context's working copy, read by TestRequired
	barrier     *promotionPipeBarrier
}

func promotionTerminalSetting(s LoopContextSettings) terminal.ContextSettings {
	p := s.Policy
	return terminal.ContextSettings{AgentID: s.Binding.AgentID, ContextID: s.Binding.ContextID, RouteID: s.RouteID, ExpectedRouteVersion: s.ExpectedRouteVersion, CredentialScopeID: s.CredentialScopeID, MaxOutputTokens: s.MaxOutputTokens, DisplayTitle: s.DisplayTitle, TaskBinding: s.TaskBinding, Policy: terminal.Policy{MaxModelCalls: p.MaxModelCalls, MaxToolCalls: p.MaxToolCalls, TimeoutMS: s.TimeoutMS, MaxArgumentBytes: p.MaxArgumentBytes, MaxResultBytes: p.MaxResultBytes, MaxDiscoveryEntries: p.MaxDiscoveryEntries, MaxSearchEntries: p.MaxSearchEntries, MaxSearchMatches: p.MaxSearchMatches, MaxLiveBytes: p.MaxLiveBytes}}
}

func NewPromotionTerminalFixture(t *testing.T) PromotionTerminalFixture {
	t.Helper()
	source, barrier := promotionCheckBarrier(t)
	f := newValidationFixture(t, []string{source}, false, func(w http.ResponseWriter, r *http.Request) {
		t.Error("promotion terminal called a provider")
		http.Error(w, "unexpected provider request", 500)
	})
	// Reserve the held leader and one queued successor, but keep one lane.
	c := f.capacity.Validation
	c.QueuedJobs, c.JobsPerPair = 2, 2
	c.MaterializedBytes *= 2
	c.OutputBytes *= 2
	c.MemoryBytes *= 2
	c.Processes *= 2
	c.CPUUnits *= 2
	second := f.workSetting(t, 236000, "Landing work")
	third := f.workSetting(t, 236100, "Separate work")
	f.activate(t)
	var subject string
	for i, setting := range []LoopContextSettings{f.setting, second} {
		scratch, err := f.workspace.Scratch(t.Context(), setting.Binding.ContextID, f.registered.ID)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(scratch.Dir, fmt.Sprintf("change%d.go", i)), []byte(fmt.Sprintf("package check\n// change %d\n", i)))
		if i == 0 {
			subject = filepath.Join(scratch.Dir, "subject.go")
		}
	}
	h := promotionHostFixture(t, f, f.setting, second, third)
	return PromotionTerminalFixture{Host: h, WorkspaceID: f.registered.ID, CommonDir: f.registered.CommonDir, SubjectPath: subject, barrier: barrier}
}

// NewLandingFixture uses unchanged scratches so admission needs no check child.
func NewLandingFixture(t *testing.T, handler http.HandlerFunc) TerminalHostFixture {
	t.Helper()
	f := newValidationFixture(t, []string{validationPassing}, false, handler)
	second := f.workSetting(t, 236000, "Landing work")
	f.activate(t)
	for _, setting := range []LoopContextSettings{f.setting, second} {
		if _, err := f.workspace.Scratch(t.Context(), setting.Binding.ContextID, f.registered.ID); err != nil {
			t.Fatal(err)
		}
	}
	return promotionHostFixture(t, f, f.setting, second)
}

// HoldLanding holds the real context gate between F7 binding and native admission.
func (f TerminalHostFixture) HoldLanding(t *testing.T, s *Service) func() {
	t.Helper()
	first := f.Settings.Contexts[0]
	release, err := s.acquireScope(t.Context(), scopeKey{agent: first.AgentID, context: first.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(release)
	t.Cleanup(release)
	return release
}

func promotionHostFixture(t *testing.T, f *validationFixture, settings ...LoopContextSettings) TerminalHostFixture {
	t.Helper()
	h := TerminalHostFixture{Root: f.root, ColonyID: f.store.Colony(), Authority: f.service.deps.paidTestAuthority}
	conn, err := tls.Dial("tcp", h.Authority, &tls.Config{RootCAs: f.service.deps.paidTestRoots, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	h.Certificate = conn.ConnectionState().PeerCertificates[0].Raw
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	for _, setting := range settings {
		h.Settings.Contexts = append(h.Settings.Contexts, promotionTerminalSetting(setting))
	}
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
	return h
}

func (f PromotionTerminalFixture) NextCheck(t *testing.T) func(string) {
	t.Helper()
	f.barrier.start(t)
	ctx, cancel := context.WithTimeout(t.Context(), promotionBarrierTimeout)
	defer cancel()
	select {
	case call := <-f.barrier.calls:
		if call.err != nil {
			t.Fatal(call.err)
		}
		var once sync.Once
		release := func(reply string) { once.Do(func() { call.reply <- reply }) }
		t.Cleanup(func() { release("test ended") })
		return release
	case <-ctx.Done():
		t.Fatalf("terminal promotion check barrier: %v; %s", ctx.Err(), f.barrier.snapshot())
	}
	return nil
}

// PromotionTerminalRecords uses only the read-only ledger reader. It neither
// acquires the writer nor opens agents/workspace services in a live host.
func PromotionTerminalRecords(t *testing.T, f TerminalHostFixture) map[string]int {
	t.Helper()
	counts := make(map[string]int)
	promotionTerminalScan(t, f, func(r ledger.Record) { counts[r.Type]++ })
	return counts
}

func promotionTerminalScan(t *testing.T, f TerminalHostFixture, visit func(ledger.Record)) {
	t.Helper()
	reader, err := ledger.OpenReader(filepath.Join(f.Root, "log"), ledger.ReadOptions{Colony: f.ColonyID, Through: ledger.ToEnd, AllTypes: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for {
		commit, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range commit.Records {
			visit(record)
		}
	}
}

func PromotionTerminalMain(t *testing.T, commonDir string) string {
	t.Helper()
	return strings.TrimSpace(promotionMainRef(t, commonDir))
}

// NewPromotionTerminalRecovery uses S3's unchanged crash child, then the
// explicitly permitted third-tip construction before any helper host starts.
func NewPromotionTerminalRecovery(t *testing.T, ctx context.Context, template TerminalHostFixture) (PromotionTerminalFixture, uuid.UUID, string) {
	t.Helper()
	container := testRoot(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, executable, "-test.run=^TestPromotionRecovery$")
	command.Env = append(os.Environ(), "DWARF_PROMOTION_CRASH=before_acceptance", "TMP="+container, "TEMP="+container, "TMPDIR="+container)
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr, protocol bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	})
	var signal promotionCrashSignal
	if err := gob.NewDecoder(io.TeeReader(output, &protocol)).Decode(&signal); err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		waited = true
		t.Fatalf("promotion terminal crash child: %v stdout=%q stderr=%q", err, protocol.String(), stderr.String())
	}
	if relative, err := filepath.Rel(container, signal.Root); err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		t.Fatalf("crash colony escaped its temporary root: %v", err)
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	err = command.Wait()
	waited = true
	var killed *exec.ExitError
	if !errors.As(err, &killed) {
		t.Fatalf("crash child was not killed at the acceptance barrier: %v", err)
	}
	// The fixtures share the golden colony UUID. Reuse only the parent's live
	// loopback provider/certificate; the child supplied the actual loop binding.
	h := TerminalHostFixture{Root: signal.Root, ColonyID: template.ColonyID, Authority: template.Authority, Certificate: template.Certificate}
	h.Settings.Contexts = []terminal.ContextSettings{promotionTerminalSetting(signal.Setting)}
	h.Settings.ValidationCapacity = signal.Capacity.Validation
	var credential uuid.UUID
	promotionTerminalScan(t, h, func(record ledger.Record) {
		if record.Type == ledger.TypeRuntimeCredentialChanged {
			changed := scopedDecode(t, ledger.DecodeRuntimeCredentialChanged, record.Payload)
			if changed.ScopeID == signal.Setting.CredentialScopeID && changed.Action == "bind" {
				credential = changed.CredentialVersion
			}
		}
	})
	h.Settings.CredentialBindings = []terminal.CredentialBinding{{ScopeID: signal.Setting.CredentialScopeID, Provider: "anthropic", SourceKind: "environment", SourceLocator: paidTestEnvironment, RevokePreviousVersion: credential}}
	git := func(input string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir", signal.CommonDir}, args...)...)
		cmd.Stdin = strings.NewReader(input)
		body, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("third-tip git %v: %v %s", args, err, body)
		}
		return strings.TrimSpace(string(body))
	}
	target := git("", "rev-parse", "refs/heads/main")
	tree := git("", "rev-parse", target+"^{tree}")
	third := git("unrelated owner tip\n", "-c", "user.name=Promotion Test", "-c", "user.email=promotion@example.invalid", "-c", "commit.gpgsign=false", "commit-tree", tree, "-p", target)
	if third == target || third == strings.TrimSpace(signal.BeforeMain) {
		t.Fatal("third tip is not distinct from the intent's old and target tips")
	}
	git("", "update-ref", "refs/heads/main", third, target)
	return PromotionTerminalFixture{Host: h, WorkspaceID: signal.WorkspaceID, CommonDir: signal.CommonDir}, signal.RequestID, third
}

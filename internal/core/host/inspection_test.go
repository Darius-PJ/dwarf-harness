package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/launcherclient"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

type inspectionTransport struct{ conn *localipc.Conn }

func (t inspectionTransport) ReadFrame(handshake bool) ([]byte, error) {
	return localipc.ReadFrame(t.conn, handshake)
}
func (t inspectionTransport) WriteFrame(raw []byte) error { return localipc.WriteFrame(t.conn, raw) }
func (t inspectionTransport) Close() error                { return t.conn.Close() }
func inspectionClient(t *testing.T, h *Host, root string) *launcherclient.Client {
	t.Helper()
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := owner.ReadDiscovery(root, h.Status().ColonyID)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := owner.Dial(discovery)
	if err != nil {
		t.Fatal(err)
	}
	client, err := launcherclient.New(inspectionTransport{conn}, h.Status().ColonyID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}
func inspectionTree(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	tree := map[string][32]byte{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// Store and process-owner locks are byte-range locked on Windows.
		// Their names still participate in the inventory; their bytes cannot.
		if info.Name() == "lock" || !info.Mode().IsRegular() {
			tree[name] = [32]byte{}
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		tree[name] = sha256.Sum256(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}
func inspectionReason(t *testing.T, err error, want string) {
	t.Helper()
	var refusal *launcherclient.Refusal
	if !errors.As(err, &refusal) || refusal.Reason != want {
		t.Fatalf("cause: %v, want %s", err, want)
	}
}

type stoppedInspectionPump struct{ session.Session }

func (s stoppedInspectionPump) Since(context.Context, uint64, int) (session.EventPage, error) {
	return session.EventPage{}, session.ErrClosed
}

func TestInspectionConnectionIsolationAndTerminal(t *testing.T) {
	// compositionFixture owns a process environment variable.
	ctx := context.Background()
	root, settings, binding := compositionFixture(t)
	h, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	// Readiness refuses without dereferencing an unpublished composition.
	beforeReady := inspectionClient(t, h, root)
	_, err := beforeReady.Timeline(ctx, launcher.InspectTimeline{}, nil)
	inspectionReason(t, err, "inspection_not_ready")
	beforeReady.Close()
	if failure = h.Start(ctx, Configuration{Load: func(context.Context, *ledgerstore.Store) (terminal.Settings, bool, error) {
		return settings, false, nil
	}}); failure != nil {
		t.Fatal(failure)
	}
	a, b := inspectionClient(t, h, root), inspectionClient(t, h, root)
	list, err := a.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	views := list.Rows
	view := b.Open(views)
	defer view.Close()
	const sentinel = "private-inspection-sentinel.txt"
	// These are valid F2 observations, not a check launch or a model turn.
	// No body is referenced or opened to project their recorded path fields.
	p := ledger.ScratchChanged{ObservationID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), ScratchID: uuid.NewV7(), ContextID: binding.ContextID, PreviousCommit: strings.Repeat("1", 40), PreviousTree: strings.Repeat("2", 40), ScratchCommit: strings.Repeat("3", 40), ScratchTree: strings.Repeat("4", 40), WrittenPaths: []string{sentinel}, ChangedPaths: []string{sentinel}, InputsRevision: 1, CaptureInputsSHA256: ledger.Digest(sha256.Sum256([]byte("capture"))), ScratchRules: "scratch/1", ManifestSHA256: ledger.Digest(sha256.Sum256([]byte("manifest"))), PinID: uuid.NewV7()}
	payload, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	registration := ledger.WorkspaceRegistered{WorkspaceID: p.WorkspaceID, CommonDir: filepath.ToSlash(filepath.Join(root, "owner-level-sentinel", ".git")), ObjectFormat: "sha1"}
	registered, err := registration.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.composition.Store.Append(ctx, []ledger.Draft{{Type: ledger.TypeWorkspaceRegistered, TypeVersion: 1, Actor: ledger.ActorOwner, Payload: registered}}); err != nil {
		t.Fatal(err)
	}
	drafts := make([]ledger.Draft, 40)
	for i := range drafts {
		drafts[i] = ledger.Draft{Type: ledger.TypeScratchChanged, TypeVersion: 1, Actor: ledger.ActorCore, ContextID: binding.ContextID, Payload: payload}
	}
	secretObservation := p
	secretObservation.WrittenPaths = []string{sentinel, "synthetic-host-test-only"}
	secretObservation.ChangedPaths = append([]string(nil), secretObservation.WrittenPaths...)
	drafts[0].Payload, err = secretObservation.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.composition.Store.Append(ctx, drafts); err != nil {
		t.Fatal(err)
	}
	// Establish the quiescent projection before checking read-only commands.
	snapshot, err := view.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before := inspectionTree(t, root)
	height := h.composition.Store.Durable()
	unchanged := func() {
		t.Helper()
		if h.composition.Store.Durable() != height || !reflect.DeepEqual(before, inspectionTree(t, root)) {
			t.Fatal("owner inspection changed colony files or ledger")
		}
		after, err := view.Snapshot(ctx)
		if err != nil || !reflect.DeepEqual(snapshot, after) {
			t.Fatal("owner inspection changed context projection", err)
		}
	}
	contains := func(value any) bool { raw, _ := json.Marshal(value); return bytes.Contains(raw, []byte(sentinel)) }
	on, off := true, false
	if _, err = a.Diagnostic(ctx, &on); err != nil {
		t.Fatal(err)
	}
	// A context-only observation belongs to the registered agent. The
	// current host settings supply a title, but the log never recorded one.
	plain, err := a.Timeline(ctx, launcher.InspectTimeline{View: "plain", AgentID: binding.AgentID}, nil)
	if err != nil || !plain.Next || contains(plain) || len(plain.Rows) == 0 {
		t.Fatalf("diagnostic plain history: %+v %v", plain, err)
	}
	identified := false
	for _, row := range plain.Rows {
		if row.Kind != ledger.TypeScratchChanged || row.Withheld != "" {
			continue
		}
		if row.Facts == nil || row.Facts.Identity == nil || row.Facts.Identity.AgentName != "Scout-0" || row.Facts.Identity.ContextTitle != "" {
			t.Fatalf("wrong historical identity: %+v", row)
		}
		identified = true
	}
	if !identified {
		t.Fatal("context-only changes not attributed")
	}
	unchanged()
	// The production adapter releases clean local detail and vetoes the
	// composition fixture's real resident Secret on the same connection.
	pageA, err := a.Timeline(ctx, launcher.InspectTimeline{}, nil)
	if err != nil || !contains(pageA) || !pageA.Next {
		t.Fatalf("A private page: %+v %v", pageA, err)
	}
	withheld := false
	for _, row := range pageA.Rows {
		withheld = withheld || row.Withheld == "content_withheld"
	}
	encoded, _ := json.Marshal(pageA)
	if !withheld || bytes.Contains(encoded, []byte("synthetic-host-test-only")) {
		t.Fatal("real resident credential leaked or was not vetoed")
	}
	unchanged()
	pageB, err := b.Timeline(ctx, launcher.InspectTimeline{}, nil)
	if err != nil || contains(pageB) || pageB.Mode != "ordinary" {
		t.Fatalf("B ordinary page: %+v %v", pageB, err)
	}
	unchanged()
	_, err = b.InspectionNext(ctx, pageA.QueryID, nil)
	inspectionReason(t, err, "inspection_cursor_lost")
	unchanged()
	fresh := inspectionClient(t, h, root)
	status, err := fresh.Diagnostic(ctx, nil)
	if err != nil || status.Enabled {
		t.Fatal("fresh connection inherited mode", err)
	}
	fresh.Close()
	command, err := terminal.DecodeCommand([]byte(`{"operation":"inspect.diagnostic","arguments":{"enabled":true}}`))
	if err == nil {
		t.Fatal("/send accepted owner inspection", command)
	}
	_, err = view.Do(ctx, session.Command{})
	if err == nil || contains(err) {
		t.Fatal("Session.Do accepted owner inspection or leaked detail", err)
	}
	events, err := view.Since(ctx, 0, 128)
	if err != nil || contains(events) {
		t.Fatal("Session.Since leaked diagnostic text", err)
	}
	text, subscription, err := view.LiveText(ctx, uuid.NewV7())
	if subscription != nil {
		subscription.Close()
	}
	if contains(text) || contains(err) {
		t.Fatal("text stream leaked diagnostic text")
	}
	if _, err = a.Diagnostic(ctx, &off); err != nil {
		t.Fatal(err)
	}
	_, err = a.InspectionNext(ctx, pageA.QueryID, nil)
	inspectionReason(t, err, "inspection_no_query")
	ordinary, err := a.Timeline(ctx, launcher.InspectTimeline{}, nil)
	if err != nil || contains(ordinary) || ordinary.Mode != "ordinary" {
		t.Fatal("next page after off is not ordinary", err)
	}
	unchanged()
	if err = a.InspectionClose(ctx, ordinary.QueryID); err != nil {
		t.Fatal(err)
	}
	_, err = a.InspectionNext(ctx, ordinary.QueryID, nil)
	inspectionReason(t, err, "inspection_no_query")
	if _, err = a.Diagnostic(ctx, &on); err != nil {
		t.Fatal(err)
	}
	a.Close()
	reconnected := inspectionClient(t, h, root)
	status, err = reconnected.Diagnostic(ctx, nil)
	if err != nil || status.Enabled {
		t.Fatal("reconnect inherited diagnostic mode", err)
	}
	// A permanently stopped event pump must not block explicit owner reads.
	var output bytes.Buffer
	input := strings.NewReader("/timeline\n/more\n/more\n/diagnostic on\n/timeline\n/diagnostic off\n/diagnostic status\n/timeline {\"from\":\"private-input-sentinel\"}\n/diagnostic status\n/send {\"operation\":\"inspect.diagnostic\",\"arguments\":{\"enabled\":true}}\n/timeline {\"agent_id\":\"all\"}\n")
	sessions, err := reconnected.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sessionView := reconnected.Open(sessions.Rows)
	err = terminal.Run(ctx, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Inspector: reconnected, HostID: reconnected.Welcome.HostID, Agents: []terminal.Agent{{AgentID: views[0].AgentID, SessionID: views[0].SessionID, Session: stoppedInspectionPump{sessionView}, Contexts: []terminal.Context{{ContextID: binding.ContextID, Title: terminal.GeneralTitle}}}}, Done: reconnected.Done(), Err: reconnected.Err, Close: reconnected.Close}, Input: input, Output: &output})
	if err != nil {
		t.Fatal(err)
	}
	printed := output.String()
	for _, want := range []string{"[timeline]", "more_rows", "content_withheld", "inspection_invalid_selection", "/help inspect"} {
		if !strings.Contains(printed, want) {
			t.Fatalf("terminal lacks %q: %s", want, printed)
		}
	}
	var observed []int64
	ordinaryOutput := strings.SplitN(printed, "[terminal] diagnostic on", 2)[0]
	if strings.Contains(ordinaryOutput, "kind=workspace.registered") || !strings.Contains(printed, "kind=workspace.registered") {
		t.Fatalf("explicit all did not distinguish the owner-level record from selected-agent history: %s", printed)
	}
	for _, line := range strings.Split(ordinaryOutput, "\n") {
		var sequence, subrow int64
		if n, _ := fmt.Sscanf(line, "[timeline] sequence=%d subrow=%d", &sequence, &subrow); n == 2 && subrow == 0 && strings.Contains(line, "kind="+ledger.TypeScratchChanged) {
			observed = append(observed, sequence)
		}
	}
	wantSequences := make([]int64, 40)
	for i := range wantSequences {
		wantSequences[i] = int64(height) - 39 + int64(i)
	}
	if !reflect.DeepEqual(observed, wantSequences) || strings.Contains(ordinaryOutput, "inspection_no_query") {
		t.Fatalf("selected-agent pages lost context-linked scratch changes: %v", observed)
	}
	if strings.Contains(ordinaryOutput, sentinel) || strings.Contains(printed, "private-input-sentinel") || strings.Contains(printed, "synthetic-host-test-only") {
		t.Fatal("ordinary/invalid terminal line disclosed input", printed)
	}
	unchanged()
}

func TestInspectionSavedTerminalPages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "colony")
	colony := uuid.MustParse("019a1700-0000-7000-8000-000000000001")
	store, err := ledgerstore.CreateWithID(root, ledger.Defined(), colony)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	name := ledger.SegmentName(1)
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "contract", "ledger", "testdata", "f4", "152", "log", name))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "log", name), raw, 0600); err != nil {
		t.Fatal(err)
	}
	h, failure := NewCandidate(root)
	if failure != nil {
		t.Fatal(failure)
	}
	t.Cleanup(func() {
		if err := h.Abort(); err != nil {
			t.Error(err)
		}
	})
	store, _, err = h.claim.Open(ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	// This read-only host owns only the saved Store: no producer replay,
	// provider, check executor, body read or event-pump is needed.
	h.mu.Lock()
	h.composition = &Composition{Store: store}
	h.transitionLocked("ready", 3, "")
	h.mu.Unlock()
	before := inspectionTree(t, root)
	client := inspectionClient(t, h, root)
	recent, err := client.Timeline(ctx, launcher.InspectTimeline{View: "plain"}, nil)
	if err != nil || recent.View != "plain" || !recent.Next || recent.Counted == 0 {
		t.Fatalf("recent history first page: %+v %v", recent, err)
	}
	var endings []string
	for {
		for _, row := range recent.Rows {
			if row.Kind == ledger.TypeRuntimeTurnResult {
				if row.Facts == nil || row.Facts.Notice == "answer" || row.Facts.ModelCalls == nil || *row.Facts.ModelCalls != 1 || row.Output != nil {
					t.Fatalf("cutoff lost its call count or invented an answer: %+v", row)
				}
				endings = append(endings, row.Status)
			}
		}
		if !recent.Next {
			break
		}
		recent, err = client.InspectionNext(ctx, recent.QueryID, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(endings, []string{"cancelled", "interrupted"}) {
		t.Fatalf("cutoffs across pages: %v", endings)
	}
	var output bytes.Buffer
	err = terminal.Run(ctx, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Inspector: client, HostID: client.Welcome.HostID, Done: client.Done(), Err: client.Err, Close: client.Close}, Input: strings.NewReader("/timeline\n" + strings.Repeat("/more\n", 20)), Output: &output})
	if err != nil {
		t.Fatal(err)
	}
	var sequences []int64
	for _, line := range strings.Split(output.String(), "\n") {
		var sequence, subrow int64
		if n, _ := fmt.Sscanf(line, "[timeline] sequence=%d subrow=%d", &sequence, &subrow); n == 2 && subrow == 0 {
			sequences = append(sequences, sequence)
		}
	}
	want := make([]int64, 378)
	for i := range want {
		want[i] = int64(i + 1)
	}
	if !reflect.DeepEqual(sequences, want) {
		t.Fatalf("terminal skipped/reordered saved commit siblings: %v\n%s", sequences, output.String())
	}
	for _, part := range []string{"context=0199c000-0000-7000-8000-0000000000d1", "context=0199c000-0000-7000-8000-0000000000d2", "turn=019a1300-0000-7000-8000-000000000421", "turn=019a1520-0000-7000-8000-00000000c001", "purpose=mid_turn", "check=\"unit\"", "artifact=events"} {
		if !strings.Contains(output.String(), part) {
			t.Fatalf("terminal lost saved provenance/metadata %q", part)
		}
	}
	if store.Durable() != 378 || !reflect.DeepEqual(before, inspectionTree(t, root)) {
		t.Fatal("terminal pages changed saved colony")
	}
	// A corrupt saved tail is a source failure, never an apparent end.
	logPath := filepath.Join(root, "log", name)
	if err = os.WriteFile(logPath, raw[:len(raw)-1], 0600); err != nil {
		t.Fatal(err)
	}
	corruptBefore := inspectionTree(t, root)
	client = inspectionClient(t, h, root)
	output.Reset()
	err = terminal.Run(ctx, terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Inspector: client, HostID: client.Welcome.HostID, Done: client.Done(), Err: client.Err, Close: client.Close}, Input: strings.NewReader("/timeline\n" + strings.Repeat("/more\n", 20) + "/diagnostic status\n"), Output: &output})
	if err != nil {
		t.Fatal(err)
	}
	printed := output.String()
	if !strings.Contains(printed, "inspection_read_failed") || strings.Contains(printed, "mode=ordinary end") || !strings.Contains(printed, "diagnostic off") {
		t.Fatalf("source failure hid failure or broke next inspection: %s", printed)
	}
	if store.Durable() != 378 || !reflect.DeepEqual(corruptBefore, inspectionTree(t, root)) {
		t.Fatal("source-error command changed saved colony")
	}
	if err = os.WriteFile(logPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	// Quiesce drops an outstanding Reader before Store closure. A following
	// request gets a fixed stopping cause rather than reading a closing Store.
	client = inspectionClient(t, h, root)
	page, err := client.Timeline(ctx, launcher.InspectTimeline{}, nil)
	if err != nil || !page.Next {
		t.Fatal("open query", err)
	}
	h.mu.Lock()
	h.transitionLocked("quiescing", 4, "")
	h.mu.Unlock()
	_, err = client.InspectionNext(ctx, page.QueryID, nil)
	inspectionReason(t, err, "inspection_stopping")
	h.submissions.Wait()
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(logPath, logPath+".closed"); err != nil {
		t.Fatal("quiesce retained a reader handle", err)
	}
}

package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/credentials"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

func inspectionSecretPage(t *testing.T, service *Service, body, stderr, selector string) launcher.TimelineRow {
	t.Helper()
	colony := uuid.MustParse("019a1700-0000-7000-8000-000000000001")
	reader, err := ledger.OpenReaderWithCheckpoint(filepath.Join("..", "..", "..", "contract", "ledger", "testdata", "f2", "20", "log"), ledger.ReadOptions{Colony: colony, Through: 76, AllTypes: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var drafts []ledger.Draft
	var records []ledger.Record
	for {
		commit, e := reader.Next()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		records = append(records, commit.Records...)
		for _, r := range commit.Records {
			drafts = append(drafts, r.Draft)
		}
	}
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	finish, err := ledger.DecodeValidationAttemptFinished(drafts[73].Payload)
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[ledger.Digest]string{}
	finish.Artifacts = nil
	drafts[73].BodyRefs = nil
	for _, source := range []struct{ kind, text string }{{"events", body}, {"stderr", stderr}} {
		if source.kind == "stderr" && source.text == "" {
			continue
		}
		digest := ledger.Digest(sha256.Sum256([]byte(source.text)))
		bodies[digest] = source.text
		finish.Artifacts = append(finish.Artifacts, ledger.ValidationArtifact{Kind: source.kind, SHA256: digest, Bytes: int64(len(source.text)), Complete: true})
		drafts[73].BodyRefs = append(drafts[73].BodyRefs, digest)
	}
	slices.SortFunc(drafts[73].BodyRefs, func(a, b ledger.Digest) int { return strings.Compare(a.String(), b.String()) })
	drafts[73].Payload, err = finish.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var raw []byte
	chain := ledger.Genesis()
	for start := 0; start < len(records); {
		end := start + records[start].CommitCount
		encoded, next, e := ledger.EncodeCommit(chain, ledger.CommitHeader{ColonyID: colony, CommitID: uuid.NewV7(), EventTimeNS: records[start].EventTimeNS}, drafts[start:end])
		if e != nil {
			t.Fatal(e)
		}
		raw = append(raw, encoded...)
		chain = next
		start = end
	}
	root := filepath.Join(t.TempDir(), "colony")
	store, err := ledgerstore.CreateWithID(root, ledger.Defined(), colony)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "log", ledger.SegmentName(1)), raw, 0600); err != nil {
		t.Fatal(err)
	}
	store, _, err = ledgerstore.Open(root, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, text := range bodies {
		if _, _, err = store.PublishBody(context.Background(), strings.NewReader(text)); err != nil {
			t.Fatal(err)
		}
	}
	query, err := inspection.NewOutput(store, launcher.InspectOutput{Sequence: 74, Artifact: selector}, true, service.InspectionVeto)
	if err != nil {
		t.Fatal(err)
	}
	defer query.Close()
	page, err := query.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 {
		t.Fatalf("unexpected output page: %+v", page)
	}
	return page.Rows[0]
}
func TestInspectionCredentialVetoWholeSource(t *testing.T) {
	const key = "synthetic-inspection-&secret"
	t.Setenv("DWARF_INSPECTION_FAKE", key)
	secret, err := credentials.Environment("DWARF_INSPECTION_FAKE").Bind()
	if err != nil {
		t.Fatal(err)
	}
	defer secret.Release()
	s := &Service{}
	id := uuid.NewV7()
	s.paid = &paidRuntime{secrets: map[uuid.UUID]*credentials.Secret{id: secret}}
	s.p.paidCredentials = map[uuid.UUID]ledger.RuntimeCredentialChanged{id: {CredentialVersion: id}}
	for _, text := range []string{strings.Repeat("x", 16380) + key, "prefix-" + strings.ReplaceAll(key, "&", `\u0026`)} {
		body := `{"Action":"output","Output":"` + text + `"}` + "\n"
		row := inspectionSecretPage(t, s, body, "", "events")
		if row.Text != "" || row.Output.Availability != "content_withheld" {
			t.Fatalf("whole-source veto leaked: %+v", row)
		}
	}
	prefix, suffix, _ := strings.Cut(key, "&")
	suffix = "&" + suffix
	event := func(test, output string) string {
		return `{"Action":"output","Package":"example","Test":"` + test + `","Output":"` + output + `"}` + "\n"
	}
	for _, tc := range []struct{ name, selector, body, stderr, artifact string }{
		{"consecutive_events", "events", event("TestSplit", prefix) + event("TestSplit", suffix), "", "events"},
		{"priority_order", "diagnostic", event("", prefix) + event("TestOther", "safe") + event("", suffix), "", "events"},
		{"rest_order", "diagnostic", event("TestSplit", prefix) + event("", "safe") + event("TestSplit", suffix), "", "events"},
		{"withheld_stderr_hides_events", "diagnostic", event("", "safe-before-stderr"), key, "stderr"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := inspectionSecretPage(t, s, tc.body, tc.stderr, tc.selector)
			if row.Text != "" || row.Output.Availability != "content_withheld" || row.Output.Artifact != tc.artifact {
				t.Fatalf("released text before the whole selection passed its veto: %+v", row)
			}
		})
	}
	if got := s.InspectionVeto(inspection.JSON, []byte(`{"synthetic-inspection-\u0026secret":"safe"}`)); got != inspection.Match {
		t.Fatalf("escaped key: %v", got)
	}
	if got := s.InspectionVeto(inspection.JSONLines, []byte("{bad}\n")); got != inspection.Undecodable {
		t.Fatalf("malformed complete line: %v", got)
	}
	if got := s.InspectionVeto(inspection.CutJSONLines, []byte("{\"safe\":1}\ncut-"+key)); got != inspection.Match {
		t.Fatalf("cut tail escaped raw scan: %v", got)
	}
	s.paid = nil
	if got := s.InspectionVeto(inspection.Text, []byte("clean")); got != inspection.GuardUnavailable {
		t.Fatalf("restored version released detail: %v", got)
	}
	s.p.paidCredentials = nil
	if got := s.InspectionVeto(inspection.Text, []byte("clean")); got != inspection.Clean {
		t.Fatalf("empty credential set: %v", got)
	}
}
func TestInspectionSourceBoundObject(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t, serviceDeps{})
	b := registerPrivate(t, f.service, 10)
	other := createPrivate(t, f.service, b, 20)
	const content = `{"error":{"code":"invalid_arguments"}}`
	writePrivate(t, f.service, b, 30, 1, Change{"memory", "replace", []byte(content)})
	snapshot, err := f.service.Snapshot(context.Background(), ReadBinding{b, "context"})
	if err != nil {
		t.Fatal(err)
	}
	// At the native end there is no tool response to read. The rename's
	// destination sorts before its source; the intent, not lexical order,
	// decides which path was moved.
	args := folderFileArgs{NewPath: "a.txt"}
	args.Path, args.WorkspaceID = "z.txt", uuid.NewV7()
	request := modelJSON(modelToolInvocation{Operation: "folder.rename", Folder: "Notes", Arguments: modelJSON(args)})
	writePrivate(t, f.service, b, 31, 2, Change{"memory", "replace", request})
	rename := ledger.Record{Draft: ledger.Draft{Type: ledger.TypeRuntimeFolderChangeResult, AgentID: b.AgentID, ExecutionSessionID: privateID(11), ContextID: b.ContextID, TurnID: uuid.NewV7()}}
	tool := uuid.NewV7()
	evidence := inspection.TimelineEvidence{
		Start: ledger.RuntimeToolStarted{ToolID: tool, ParentTurnID: rename.TurnID, Operation: "folder.rename",
			RequestObject: ledger.ObjectRef{SHA256: sha256.Sum256(request), Bytes: int64(len(request))}},
		Request: 20, Native: &ledger.FolderResultArguments{IntentSequence: 20, Outcome: "applied"},
		Intent: &ledger.FolderIntentArguments{FolderID: args.WorkspaceID, ToolID: tool, Entries: []ledger.FolderChangeEntry{
			{Path: "a.txt", Before: ledger.FolderFileState{State: "absent"}},
			{Path: "z.txt", Before: ledger.FolderFileState{State: "file"}},
		}},
	}
	c := ledger.Commit{Records: []ledger.Record{rename}}
	value, problem := f.service.TimelineNotice(t.Context(), c, 0, evidence, tool)
	move, ok := value.(session.FolderNotice)
	if !ok || problem != "" || move.Path != "z.txt" || move.NewPath != "a.txt" || move.Folder != "Notes" || move.Outcome != "" {
		t.Fatalf("rename without a tool response: %+v %q", value, problem)
	}
	evidence.Intent.Entries[0].Path = "different.txt"
	if value, problem := f.service.TimelineNotice(t.Context(), c, 0, evidence, tool); value != nil || problem != "unsupported" {
		t.Fatalf("described a rename with a different destination: %+v %q", value, problem)
	}
	head := snapshot.Heads["memory"]
	result := ledger.RuntimeToolResult{ToolID: uuid.NewV7(), StartedSequence: 1, Outcome: "refused", ResultObject: ledger.ObjectRef{SHA256: head.SHA256, Bytes: head.Bytes}}
	payload, err := result.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Append(context.Background(), []ledger.Draft{{Type: ledger.TypeRuntimeToolResult, TypeVersion: 1, Actor: ledger.ActorCore, AgentID: b.AgentID, ExecutionSessionID: privateID(11), ContextID: b.ContextID, Payload: payload}}); err != nil {
		t.Fatal(err)
	}
	reader, err := ledger.OpenReaderWithCheckpoint(f.store.LogDir(), ledger.ReadOptions{Colony: f.store.Colony(), Through: f.store.Durable(), AllTypes: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var source ledger.Record
	for {
		commit, e := reader.Next()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		for _, record := range commit.Records {
			if record.Type == ledger.TypeRuntimeToolResult {
				source = record
			}
		}
	}
	data, err := f.service.ReadInspectionObject(context.Background(), source, "result")
	if err != nil || string(data) != content {
		t.Fatalf("source-bound result: %q %v", data, err)
	}
	if data, err = f.service.ReadInspectionObject(context.Background(), source, "argument"); err == nil || len(data) != 0 {
		t.Fatal("result source selected a different artifact")
	}

	// The native ending stands even if the command text and manifest
	// results have disappeared from the private object store.
	missing := ledger.ObjectRef{SHA256: ledger.Digest(sha256.Sum256([]byte("missing"))), Bytes: 7}
	end := source
	end.Type, end.TurnID, end.OperationID = ledger.TypeRuntimeCommandEnded, uuid.NewV7(), uuid.NewV7()
	evidence = inspection.TimelineEvidence{
		Start:   ledger.RuntimeToolStarted{ToolID: result.ToolID, ParentTurnID: end.TurnID, Operation: "command.run", RequestObject: missing},
		Command: &ledger.CommandRunArguments{Containment: "appcontainer", Limits: ledger.CommandLimits{WallMS: 1000}},
		End:     &ledger.CommandEndArguments{RequestSequence: 2, Outcome: "exited", ExitCode: new(int64(4)), Closure: "closed", Cleanup: "pending", Results: &missing},
		Agent:   "Scout-0", Request: 2,
	}
	sub := ledger.CommandSubmission{Schema: 18, Actor: "core", Operation: "command.end", TurnID: end.TurnID, Arguments: *evidence.End,
		Origin: ledger.Origin{AgentID: end.AgentID, SessionID: end.ExecutionSessionID, ContextID: end.ContextID}}
	digest, err := sub.Digest()
	if err != nil {
		t.Fatal(err)
	}
	end.Payload = paidEncode(t, ledger.RuntimeCommandEnded{CommandID: end.OperationID, Submission: sub, SubmissionSHA256: digest})
	notice, reason := f.service.TimelineNotice(context.Background(), ledger.Commit{Records: []ledger.Record{end}}, 0, evidence, result.ToolID)
	n, ok := notice.(session.CommandNotice)
	if !ok || reason != "unavailable" || n.Outcome != "exited" || n.ExitCode == nil || *n.ExitCode != 4 || n.Closure != "closed" || n.Cleanup != "pending" || n.Command != "" || n.HasResults {
		t.Fatalf("ending without private evidence: %+v, %q", notice, reason)
	}
	source.ContextID = other.ContextID
	if data, err = f.service.ReadInspectionObject(context.Background(), source, "result"); err == nil || len(data) != 0 {
		t.Fatal("source-bound object crossed context directories")
	}
}

func TestInspectionUnresolvedRunAndRingIsolation(t *testing.T) {
	t.Parallel()
	turn, other, run, unrelated := uuid.NewV7(), uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	s := &Service{loop: &loopRuntime{}, validation: &validationRuntime{midTurnFailure: errors.New("private native-path-sentinel"), pending: map[uuid.UUID]validationPlan{run: {midturn: &midTurnPlan{}}, unrelated: {midturn: &midTurnPlan{}}}}}
	s.p.midturn = map[uuid.UUID]*midTurnRun{run: {turn: turn, origin: ledger.Origin{AgentID: uuid.NewV7(), ContextID: uuid.NewV7()}}, unrelated: {turn: other}}
	got := s.InspectionCauses(turn)
	if len(got) != 1 || got[0].Code != "checks_recording_failed" || got[0].RunID != run {
		t.Fatalf("wrong unresolved run: %+v", got)
	}
	s.p.midturn[run].ending = &ledger.ValidationMidTurnEnded{}
	if got = s.InspectionCauses(turn); len(got) != 0 {
		t.Fatalf("ended run blamed: %+v", got)
	}
	for range 40 {
		s.loop.ownerCauses.capture(inspection.Cause{TurnID: uuid.NewV7(), Code: "budget_exposure"})
	}
	s.loop.ownerCauses.capture(inspection.Cause{TurnID: turn, Code: "spend_disabled", ScopeKind: "grant", ScopeID: run})
	got = s.InspectionCauses(turn)
	got[0].Code = "mutated"
	if actual := s.InspectionCauses(turn); len(actual) != 1 || actual[0].Code != "spend_disabled" || s.loop.ownerCauses.count != 32 {
		t.Fatalf("ring not bounded/copied: %+v", actual)
	}
}

type inspectionTestTerminal struct {
	terminal.Inspector
	service *Service
	query   *inspection.Query
}

func (i *inspectionTestTerminal) Cause(ctx context.Context, s launcher.InspectCause, _ func()) (launcher.InspectionPage, error) {
	q, err := inspection.NewCause(i.service.store, s, false, i.service)
	if err != nil {
		return launcher.InspectionPage{}, err
	}
	i.query = q
	return q.Next(ctx)
}
func (i *inspectionTestTerminal) InspectionNext(ctx context.Context, _ uuid.UUID, _ func()) (launcher.InspectionPage, error) {
	return i.query.Next(ctx)
}

func TestInspectionQuantumPaidRefusalTerminal(t *testing.T) {
	t.Parallel()
	ready, release := make(chan uuid.UUID, 1), make(chan struct{})
	var once sync.Once
	f := newTurnFixture(t, "anthropic", func(http.ResponseWriter, *http.Request) { t.Error("refused boundary made a provider call") }, func(d *serviceDeps) {
		d.afterLoopPrepare = func(id uuid.UUID) { once.Do(func() { ready <- id; <-release }) }
	})
	f.enable(t)
	_, start := f.send(t)
	turn := <-ready
	if turn != start.TurnID {
		t.Fatal("foreign boundary")
	}
	f.service.loop.mu.Lock()
	done := f.service.loop.turns[turn].done
	f.service.loop.mu.Unlock()
	// Change the predicate after preparation and before the real quantum.
	scope := ledger.PaidScope{Kind: "grant", ID: f.grant}
	f.liveSpend(t, scope, SpendTermsInput{Enabled: false, Mode: "finite", USD: "100.000000", PeriodKind: "utc_day"})
	close(release)
	<-done
	rows := f.service.InspectionCauses(turn)
	if len(rows) != 1 || rows[0].Code != "spend_disabled" || rows[0].ScopeID != f.grant {
		t.Fatalf("quantum lost typed refusal before normalization: %+v", rows)
	}
	inspector := &inspectionTestTerminal{service: f.service}
	var output bytes.Buffer
	err := terminal.Run(context.Background(), terminal.Config{Format: terminal.Log, Connection: terminal.Connection{Inspector: inspector}, Input: strings.NewReader(`/cause {"turn":"` + turn.String() + `"}` + "\n"), Output: &output})
	if inspector.query != nil {
		defer inspector.query.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"spend_disabled", "evidence=live", "scope_kind=grant", f.grant.String()} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("original typed live cause absent from stopped-pump terminal: %s", output.String())
		}
	}
	// The retained record cannot acquire today's scope or ceiling, even when a
	// fresh reader has no live ring (as after a host restart).
	f.liveSpend(t, scope, SpendTermsInput{Enabled: true, Mode: "finite", USD: "200.000000", PeriodKind: "utc_day"})
	historical, err := inspection.NewCause(f.store, launcher.InspectCause{Kind: "turn", ID: turn}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer historical.Close()
	found := false
	for {
		page, e := historical.Next(context.Background())
		if e != nil {
			t.Fatal(e)
		}
		for _, row := range page.Rows {
			if row.Cause != nil {
				if row.Cause.Evidence != "not_recorded" || row.Cause.ScopeKind != "" || row.Cause.ScopeID != (uuid.UUID{}) {
					t.Fatalf("today's ceiling was projected into the retained refusal: %+v", row)
				}
				found = true
			}
		}
		if !page.Next {
			break
		}
	}
	if !found {
		t.Fatal("retained refusal disappeared after ceiling change")
	}
	t.Log("in-process terminal smoke; does not execute main; no provider request; event pump absent")
}

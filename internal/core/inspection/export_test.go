package inspection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledgerexport"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func exported(t *testing.T, store BodyStore, selection launcher.InspectExport, diagnostic bool, veto Veto) ([]byte, []ledgerexport.Line) {
	t.Helper()
	q, err := NewExport(store, selection, diagnostic, veto, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	q.limits.commits = 2
	var raw bytes.Buffer
	var ordinal int64
	for {
		page, err := q.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) > launcher.MaxInspectionBytes {
			t.Fatal("unbounded page")
		}
		if chunk := page.Export; chunk != nil {
			if chunk.Ordinal != ordinal || len(chunk.Data) > 32<<10 || chunk.Last == page.Next {
				t.Fatal("invalid chunk sequence")
			}
			raw.Write(chunk.Data)
			ordinal++
		} else if !page.ScanPending {
			t.Fatal("empty non-scanning page")
		}
		if !page.Next {
			break
		}
	}
	d := ledgerexport.NewDecoder(bytes.NewReader(raw.Bytes()))
	var lines []ledgerexport.Line
	for {
		line, err := d.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	return raw.Bytes(), lines
}

func TestExportPythonEvents(t *testing.T) {
	t.Parallel()
	store, events := pythonOutputFixture(t, false)
	records := chapterRecords(t, savedStore{store.Colony(), store.LogDir(), store.Durable()})
	selection := launcher.InspectExport{
		Selector:   launcher.ExportSelector{Kind: "turn", ID: records[142].TurnID},
		Bodies:     []launcher.ExportBodySelector{{SourceSequence: 143, Artifact: "events"}},
		Diagnostic: true,
	}
	_, lines := exported(t, store, selection, true, cleanVeto)
	var included *ledgerexport.Body
	var data []byte
	for _, line := range lines {
		if b := line.Body; b != nil && b.SourceSequence == 143 && b.Status == "included" {
			included = b
		}
		if line.Chunk != nil {
			data = append(data, line.Chunk.Data...)
		}
	}
	if included == nil || included.Encoding != "json" || string(data) != events {
		t.Fatalf("Python events export: %+v, %d bytes", included, len(data))
	}
}

func TestExportChosenBodiesAndDirectSupport(t *testing.T) {
	t.Parallel()
	events := "{\"Action\":\"output\",\"Output\":\"" + strings.Repeat("safe-output-", 4000) + "\\n\"}\n"
	store, digest := outputFixture(t, "f4/152", 378, 143, events)
	source := chapterRecords(t, savedStore{store.Colony(), store.LogDir(), store.Durable()})
	selected := source[142]
	from, until := selected.EventTimeNS, selected.EventTimeNS+1
	selection := launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "agent", AgentID: selected.AgentID, From: &from, Until: &until}, Bodies: []launcher.ExportBodySelector{{SourceSequence: 143, Artifact: "events"}}, Diagnostic: true}
	before := bodyTree(t, store.bodies)
	raw, lines := exported(t, store, selection, true, cleanVeto)
	var selectedSequences, supportSequences []uint64
	var included []byte
	var footer *ledgerexport.Footer
	var sourceDigest string
	var privateObjects []ledgerexport.Body
	privateRefs := map[string]uint64{}
	for _, record := range source {
		if record.Type == ledger.TypeRuntimeTurnBound && record.TurnID == selected.TurnID {
			bound, err := ledger.DecodeRuntimeTurnBound(record.Payload)
			if err != nil {
				t.Fatal(err)
			}
			for _, ref := range []ledger.ObjectRef{bound.InputObject, bound.PolicyObject, bound.RenderObject} {
				privateRefs[ref.SHA256.String()] = uint64(ref.Bytes)
			}
		}
	}
	for _, line := range lines {
		if r := line.Record; r != nil {
			if r.Role == "selected" {
				selectedSequences = append(selectedSequences, r.Sequence)
			} else {
				supportSequences = append(supportSequences, r.Sequence)
				if r.SupportForSequence != 143 {
					t.Fatalf("support dependant: %+v", r)
				}
			}
		}
		if b := line.Body; b != nil && b.Status == "included" {
			sourceDigest = b.SourceSHA256
			if b.SourceSequence != 143 || b.SourceSHA256 != digest.String() {
				t.Fatalf("wrong chosen reference: %+v", b)
			}
		}
		if b := line.Body; b != nil && b.Storage == "context_object" {
			privateObjects = append(privateObjects, *b)
			if b.Status != "not_selected" || b.ExportedBytes != nil || b.ExportedSHA256 != "" || b.Encoding != "" || privateRefs[b.SourceSHA256] != b.SourceBytes {
				t.Fatalf("private object described as releasable: %+v", b)
			}
		}
		if line.Chunk != nil {
			for _, b := range privateObjects {
				if line.Chunk.SourceSequence == b.SourceSequence && line.Chunk.ReferenceIndex == b.ReferenceIndex {
					t.Fatal("private object bytes escaped")
				}
			}
			included = append(included, line.Chunk.Data...)
		}
		if line.Footer != nil {
			footer = line.Footer
		}
	}
	if !reflect.DeepEqual(selectedSequences, []uint64{142, 143, 144, 145}) {
		t.Fatalf("selected %v", selectedSequences)
	}
	if !slices.Contains(supportSequences, uint64(129)) || !slices.Contains(supportSequences, uint64(140)) {
		t.Fatalf("direct support and commit companions: %v", supportSequences)
	}
	if string(included) != events || sourceDigest == "" || footer.BodiesIncluded != 1 || footer.BodiesWithheld != 5 || len(privateObjects) != 3 {
		t.Fatalf("chosen bytes/counts: %d %+v", len(included), footer)
	}
	if footer.Records != uint64(len(selectedSequences)+len(supportSequences)) || store.Durable() != 378 || !reflect.DeepEqual(before, bodyTree(t, store.bodies)) {
		t.Fatal("export changed source or counted incorrectly")
	}
	selection.Diagnostic = false
	ordinary, ordinaryLines := exported(t, store, selection, true, cleanVeto)
	if bytes.Contains(ordinary, []byte("safe-output")) {
		t.Fatal("ordinary export inherited view mode")
	}
	for _, line := range ordinaryLines {
		if line.Chunk != nil {
			t.Fatal("ordinary text escaped")
		}
	}
	if bytes.Equal(raw, ordinary) {
		t.Fatal("diagnostic policy had no effect")
	}
}

func bodyTree(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[path] = sha256.Sum256(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestExportIDSelectorsAndMissingDirectSupport(t *testing.T) {
	t.Parallel()
	store, _ := outputFixture(t, "f4/152", 378, 143, "{\"Action\":\"output\",\"Output\":\"safe\\n\"}\n")
	turn := uuid.MustParse("019a1300-0000-7000-8000-000000000421")
	_, lines := exported(t, store, launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "turn", ID: turn}}, false, cleanVeto)
	var selected []uint64
	for _, line := range lines {
		if line.Record != nil && line.Record.Role == "selected" {
			selected = append(selected, line.Record.Sequence)
		}
	}
	if !slices.Contains(selected, uint64(143)) || slices.Contains(selected, uint64(358)) {
		t.Fatalf("turn selector mixed turns: %v", selected)
	}

	root := filepath.Join(t.TempDir(), "colony")
	simple, err := ledgerstore.CreateWithID(root, ledger.Defined(), uuid.NewV7())
	if err != nil {
		t.Fatal(err)
	}
	defer simple.Close()
	task := uuid.NewV7()
	payload, err := (ledger.RuntimeTaskChanged{TaskID: task, Action: "create", Version: 1, CreatorActor: "owner", Creator: ledger.Origin{AgentID: uuid.NewV7(), SessionID: uuid.NewV7(), ContextID: uuid.NewV7()}, Description: ledger.ObjectRef{SHA256: ledger.Digest(sha256.Sum256([]byte("private-description"))), Bytes: 19}, AcceptanceSHA256: ledger.Digest(sha256.Sum256([]byte("acceptance"))), Dependencies: []uuid.UUID{}, Audience: []uuid.UUID{uuid.NewV7()}, State: "waiting"}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = simple.Append(context.Background(), []ledger.Draft{{Type: ledger.TypeRuntimeTaskChanged, TypeVersion: 1, Actor: ledger.ActorOwner, Payload: payload}}); err != nil {
		t.Fatal(err)
	}
	_, taskLines := exported(t, simple, launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "task", ID: task}}, false, cleanVeto)
	if taskLines[1].Record == nil || taskLines[1].Record.Payload.Facts[0].TaskID != task {
		t.Fatal("task identity not selected")
	}

	// A source-bound missing context must remain unavailable, never inferred
	// from the selected agent. The footer counts that missing direct identity.
	agent, contextID := uuid.NewV7(), uuid.NewV7()
	change := ledger.ScratchChanged{ObservationID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), ScratchID: uuid.NewV7(), ContextID: contextID, PreviousCommit: strings.Repeat("1", 40), PreviousTree: strings.Repeat("2", 40), ScratchCommit: strings.Repeat("3", 40), ScratchTree: strings.Repeat("4", 40), WrittenPaths: []string{"local-sentinel"}, ChangedPaths: []string{"local-sentinel"}, InputsRevision: 1, CaptureInputsSHA256: ledger.Digest(sha256.Sum256([]byte("capture"))), ScratchRules: "scratch/1", ManifestSHA256: ledger.Digest(sha256.Sum256([]byte("manifest"))), PinID: uuid.NewV7()}
	payload, err = change.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = simple.Append(context.Background(), []ledger.Draft{{Type: ledger.TypeScratchChanged, TypeVersion: 1, Actor: ledger.ActorAgent, AgentID: agent, ContextID: contextID, Payload: payload}}); err != nil {
		t.Fatal(err)
	}
	raw, missing := exported(t, simple, launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "agent", AgentID: agent}}, false, cleanVeto)
	if bytes.Contains(raw, []byte("local-sentinel")) || missing[len(missing)-1].Footer.SupportUnavailable != 2 {
		t.Fatalf("unavailable support: %+v", missing[len(missing)-1].Footer)
	}
}

func TestExportSealedSupportUsesOnlyCoarseIdentities(t *testing.T) {
	t.Parallel()
	store, _ := outputFixture(t, "f2/20", 106, 74, "{\"Action\":\"output\",\"Output\":\"safe\\n\"}\n")
	source := chapterRecords(t, savedStore{store.Colony(), store.LogDir(), store.Durable()})
	queued := source[63]
	attempt, err := ledger.DecodeValidationAttemptQueued(queued.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var definition ledger.Record
	for _, record := range source {
		if record.Type == ledger.TypeValidationCheckDefined {
			p, err := ledger.DecodeValidationCheckDefined(record.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if p.DefinitionID == attempt.DefinitionID {
				definition = record
			}
		}
	}
	if definition.Seq == 0 {
		t.Fatal("saved chapter lacks the check definition")
	}
	selectAt := func(record ledger.Record) launcher.InspectExport {
		from, until := record.EventTimeNS, record.EventTimeNS+1
		return launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "agent", AgentID: record.AgentID, From: &from, Until: &until}}
	}
	selection := selectAt(queued)
	// Even a kind absent from this coarse source must not become a reference
	// existence oracle or prevent the file from receiving its footer.
	selection.Bodies = []launcher.ExportBodySelector{{SourceSequence: int64(queued.Seq), Artifact: "events"}}
	raw, lines := exported(t, store, selection, true, cleanVeto)
	var coarse bool
	for _, line := range lines {
		if line.Body != nil && line.Body.SourceSequence == queued.Seq {
			t.Fatal("coarse source disclosed a descriptor")
		}
		if record := line.Record; record != nil {
			if record.Sequence == definition.Seq {
				t.Fatal("payload-only definition disclosed as support")
			}
			if record.Sequence == queued.Seq {
				coarse = record.Payload != nil && len(record.Payload.Facts) == 1 && record.Payload.Facts[0].Visibility == "sealed" && record.Payload.Facts[0].AttemptID == (uuid.UUID{})
			}
		}
	}
	if !coarse || bytes.Contains(raw, []byte(attempt.DefinitionID.String())) {
		t.Fatal("ordinary selection widened or lost its coarse identities")
	}

	selection.Diagnostic = true
	selection.Bodies = nil
	_, lines = exported(t, store, selection, true, cleanVeto)
	var diagnosticDefinition, diagnosticAttempt bool
	for _, line := range lines {
		if record := line.Record; record != nil {
			diagnosticDefinition = diagnosticDefinition || record.Sequence == definition.Seq
			if record.Sequence == queued.Seq && record.Payload != nil {
				diagnosticAttempt = record.Payload.Facts[0].AttemptID == attempt.AttemptID
			}
		}
	}
	if !diagnosticDefinition || !diagnosticAttempt {
		t.Fatal("explicit audit lost its payload dependencies or attempt identity")
	}

	// A later visible row still finds the defining queued record even though
	// that defining record itself was projected coarsely in ordinary mode.
	decision := ledger.ValidationVisibilityChanged{ValidationID: attempt.ValidationID, AttemptIDs: []uuid.UUID{attempt.AttemptID}, ExpectedVersion: 1, State: "audit_only_obsolete", AuthorizationSHA256: ledger.Digest(sha256.Sum256([]byte("recorded owner audit")))}
	payload, err := decision.Encode()
	if err != nil {
		t.Fatal(err)
	}
	draft := queued.Draft
	draft.Type, draft.Payload = ledger.TypeValidationVisibilityChanged, payload
	if _, err = store.Append(context.Background(), []ledger.Draft{draft}); err != nil {
		t.Fatal(err)
	}
	source = chapterRecords(t, savedStore{store.Colony(), store.LogDir(), store.Durable()})
	_, lines = exported(t, store, selectAt(source[len(source)-1]), false, cleanVeto)
	var definingSupport bool
	for _, line := range lines {
		if record := line.Record; record != nil && record.Sequence == queued.Seq && record.Role == "support" {
			definingSupport = true
		}
	}
	if !definingSupport {
		t.Fatal("coarse projection lost its defining identity")
	}
}

func TestExportSharedBodyReferenceAndOriginBound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := ledgerstore.CreateWithID(filepath.Join(t.TempDir(), "colony"), ledger.Defined(), uuid.NewV7())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	chapter := chapterRecords(t, savedChapter(t, "f2/20", 106))
	finish, err := ledger.DecodeValidationAttemptFinished(chapter[73].Payload)
	if err != nil {
		t.Fatal(err)
	}
	text := "{\"Action\":\"output\",\"Output\":\"shared-safe\\n\"}\n"
	digest, _, err := store.PublishBody(ctx, strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	finish.Artifacts = []ledger.ValidationArtifact{{Kind: "events", SHA256: digest, Bytes: int64(len(text)), Complete: true}, {Kind: "stdout", SHA256: digest, Bytes: int64(len(text)), Complete: true}}
	draft := chapter[73].Draft
	draft.BodyRefs = []ledger.Digest{digest}
	draft.Payload, err = finish.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(ctx, []ledger.Draft{draft}); err != nil {
		t.Fatal(err)
	}
	_, lines := exported(t, store, launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "agent", AgentID: draft.AgentID}, Bodies: []launcher.ExportBodySelector{{SourceSequence: 1, Artifact: "events"}, {SourceSequence: 1, Artifact: "stdout"}}, Diagnostic: true}, true, cleanVeto)
	var decoded []byte
	for _, line := range lines {
		if line.Chunk != nil {
			decoded = append(decoded, line.Chunk.Data...)
		}
	}
	if string(decoded) != text || lines[len(lines)-1].Footer.BodiesIncluded != 1 {
		t.Fatal("shared digest duplicated or lost a chosen selector")
	}

	midturn := chapterRecords(t, savedChapter(t, "f4/152", 378))[142].Draft
	ambiguous, err := ledger.DecodeValidationMidTurnCheckFinished(midturn.Payload)
	if err != nil {
		t.Fatal(err)
	}
	otherText := "{\"Action\":\"output\",\"Output\":\"other\\n\"}\n"
	otherDigest, _, err := store.PublishBody(ctx, strings.NewReader(otherText))
	if err != nil {
		t.Fatal(err)
	}
	ambiguous.Artifacts = []ledger.ValidationArtifact{{Kind: "events", SHA256: otherDigest, Bytes: int64(len(otherText)), Complete: true}}
	ambiguous.Attempt.Artifacts = []ledger.ValidationArtifact{{Kind: "events", SHA256: digest, Bytes: int64(len(text)), Complete: true}}
	midturn.BodyRefs = []ledger.Digest{digest, otherDigest}
	slices.SortFunc(midturn.BodyRefs, func(a, b ledger.Digest) int { return strings.Compare(a.String(), b.String()) })
	midturn.Payload, err = ambiguous.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(ctx, []ledger.Draft{midturn}); err != nil {
		t.Fatal(err)
	}
	selector := launcher.ExportBodySelector{SourceSequence: 2, Artifact: "events"}
	q, err := NewExport(store, launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "agent", AgentID: midturn.AgentID}, Bodies: []launcher.ExportBodySelector{selector}, Diagnostic: true}, true, cleanVeto, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = q.Next(ctx)
	var named interface {
		ExportBodySelector() launcher.ExportBodySelector
	}
	if !errors.As(err, &named) || named.ExportBodySelector() != selector {
		t.Fatalf("ambiguous selector was guessed or unnamed: %v", err)
	}
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}

	contexts, err := ledgerstore.CreateWithID(filepath.Join(t.TempDir(), "contexts"), ledger.Defined(), uuid.NewV7())
	if err != nil {
		t.Fatal(err)
	}
	defer contexts.Close()
	var registration ledger.Draft
	for _, record := range chapter {
		if record.Type == ledger.TypeRuntimeContextCreated {
			registration = record.Draft
			break
		}
	}
	other := registration
	other.AgentID, other.ExecutionSessionID, other.ContextID = uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	if _, err = contexts.Append(ctx, []ledger.Draft{registration, other}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"agent", "turn"} {
		selection := launcher.ExportSelector{Kind: kind}
		if kind == "agent" {
			selection.AgentID = registration.AgentID
		} else {
			selection.ID = uuid.NewV7()
		}
		q, err := NewExport(contexts, launcher.InspectExport{Selector: selection}, false, cleanVeto, nil)
		if err != nil {
			t.Fatal(err)
		}
		q.limits.joins = 1
		for {
			p, e := q.Next(ctx)
			if e != nil {
				if kind != "agent" || e.(*Failure).Code != "export_agent_origins_too_large" {
					t.Fatal(e)
				}
				break
			}
			if !p.Next {
				if kind == "agent" {
					t.Fatal("agent context bound disappeared")
				}
				break
			}
		}
		if err = q.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExportLandingAndSourceFailure(t *testing.T) {
	t.Parallel()
	store, _ := outputFixture(t, "f2/20", 106, 74, "{\"Action\":\"output\",\"Output\":\"sealed-text\\n\"}\n")
	records := chapterRecords(t, savedStore{store.Colony(), store.LogDir(), store.Durable()})
	admitted, err := ledger.DecodePromotionAdmitted(records[53].Payload)
	if err != nil {
		t.Fatal(err)
	}
	_, lines := exported(t, store, launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "landing", ID: admitted.RequestID}}, false, cleanVeto)
	var seqs []uint64
	for _, line := range lines {
		if line.Record != nil && line.Record.Role == "selected" {
			seqs = append(seqs, line.Record.Sequence)
		}
	}
	if !slices.Contains(seqs, uint64(54)) || !slices.Contains(seqs, uint64(74)) {
		t.Fatalf("landing chain: %v", seqs)
	}
	selection := launcher.InspectExport{Selector: launcher.ExportSelector{Kind: "landing", ID: admitted.RequestID}, Bodies: []launcher.ExportBodySelector{{SourceSequence: 74, Artifact: "events"}}, Diagnostic: true}
	if _, err := NewExport(store, selection, false, cleanVeto, nil); err == nil {
		t.Fatal("diagnostic export started without mode")
	}
	// The chosen finish is known, but an impossible source cannot produce a
	// complete file. Its fixed refusal must not echo the supplied identity.
	selection.Bodies[0].SourceSequence = 1
	q, err := NewExport(store, selection, true, cleanVeto, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var raw bytes.Buffer
	for {
		p, e := q.Next(context.Background())
		if e != nil {
			if e.(*Failure).Code != "export_body_selector_unavailable" {
				t.Fatal(e)
			}
			break
		}
		if p.Export != nil {
			raw.Write(p.Export.Data)
		}
		if !p.Next {
			t.Fatal("missing body acknowledged complete")
		}
	}
	if bytes.Contains(raw.Bytes(), []byte(`"complete":true`)) {
		t.Fatal("failed selection wrote footer")
	}
}

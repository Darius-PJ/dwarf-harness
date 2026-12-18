package inspection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/contract/ledgerexport"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
)

const maxExportSupport = 65536

type exportSelectorFailure struct{ selector launcher.ExportBodySelector }

func (e *exportSelectorFailure) Error() string                                   { return "export_body_selector_ambiguous" }
func (e *exportSelectorFailure) Unwrap() error                                   { return fail("export_body_selector_ambiguous") }
func (e *exportSelectorFailure) ExportBodySelector() launcher.ExportBodySelector { return e.selector }

// SetupExportProjector keeps F3-150 decoding in setup, without an inspection
// import of setup (which composes agents). Nil leaves that family unconsumed.
type SetupExportProjector func(ledger.Record) (ledgerexport.Fact, []ledgerexport.Body, error)

type exportIdentity struct {
	kind     string
	id       uuid.UUID
	version  int64
	sequence uint64
}
type exportNeed struct {
	first uint64
	found bool
}
type exportRecord struct {
	source         ledger.Record
	facts          []ledgerexport.Fact
	rows           []launcher.TimelineRow
	defines, needs []exportIdentity
	bodies         []exportBody
	supported      bool
	coarse         bool
}
type exportBody struct {
	descriptor ledgerexport.Body
	artifact   string
	aliases    []string
	complete   bool
	finish     *ledger.ValidationAttemptFinished
}

// ExportQuery owns two linear scans at one numeric H. The retained support map
// contains only dependencies of selected records, never every record seen.
type ExportQuery struct {
	mu                     sync.Mutex
	id                     uuid.UUID
	store                  BodyStore
	selection              launcher.InspectExport
	setup                  SetupExportProjector
	q                      *Query
	consume                ledger.Consumption
	reader                 *ledger.Reader
	through                uint64
	pass                   int
	support                map[exportIdentity]*exportNeed
	taskTurns, landingRuns map[uuid.UUID]bool
	chosen                 map[launcher.ExportBodySelector]bool
	pending                []exportRecord
	roles                  []uint64
	current                *exportRecord
	bodyIndex              int
	bodyData               []byte
	bodyOffset             int
	bodyOrdinal            uint64
	buffer                 bytes.Buffer
	encoder                *ledgerexport.Encoder
	ordinal                int64
	footer                 bool
	closed                 bool
	limits                 scanLimits
}

func NewExport(store BodyStore, selection launcher.InspectExport, diagnostic bool, veto Veto, setup SetupExportProjector) (*ExportQuery, error) {
	selector := ledgerexport.Selector{Kind: selection.Selector.Kind, AgentID: selection.Selector.AgentID, From: selection.Selector.From, Until: selection.Selector.Until, ID: selection.Selector.ID}
	if selector.Validate() != nil {
		return nil, fail("inspection_invalid_selection")
	}
	if selection.Diagnostic && !diagnostic {
		return nil, fail("diagnostic_required")
	}
	q := &ExportQuery{id: uuid.NewV7(), store: store, selection: selection, setup: setup, through: store.Durable(), pass: 1, support: map[exportIdentity]*exportNeed{}, taskTurns: map[uuid.UUID]bool{}, landingRuns: map[uuid.UUID]bool{}, chosen: map[launcher.ExportBodySelector]bool{}, limits: defaultLimits}
	if q.through > math.MaxInt64 {
		return nil, fail("export_selection_too_large")
	}
	if selection.Selector.From != nil {
		value := *selection.Selector.From
		q.selection.Selector.From = &value
	}
	if selection.Selector.Until != nil {
		value := *selection.Selector.Until
		q.selection.Selector.Until = &value
	}
	q.selection.Bodies = slices.Clone(selection.Bodies)
	for _, body := range selection.Bodies {
		if body.SourceSequence < 1 || uint64(body.SourceSequence) > q.through || !slices.Contains([]string{"events", "stderr", "stdout"}, body.Artifact) {
			return nil, fail("export_body_selector_unavailable")
		}
		if _, exists := q.chosen[body]; exists {
			return nil, fail("inspection_invalid_selection")
		}
		q.chosen[body] = false
	}
	q.consume = timelineConsumption()
	for _, typ := range []string{ledger.TypeRuntimeTaskChanged, ledger.TypeRuntimeReviewRequested, ledger.TypeRuntimeReviewResult, ledger.TypeRuntimePaidRouteConfigured, ledger.TypeRuntimePaidReserved, ledger.TypeRuntimePaidDispatchIntent, ledger.TypeRuntimePaidResult, ledger.TypeRuntimePaidOverrunAcknowledged} {
		q.consume[typ] = []int{1}
	}
	if setup != nil {
		q.consume[ledger.TypeRuntimeSetupApplied] = []int{1}
		q.consume[ledger.TypeRuntimeSetupReceipt] = []int{1}
	}
	q.q = &Query{diagnostic: selection.Diagnostic, veto: veto}
	q.q.state.init()
	reader, err := q.open()
	if err != nil {
		return nil, err
	}
	q.reader = reader
	q.encoder = ledgerexport.NewEncoder(&q.buffer)
	return q, nil
}
func (q *ExportQuery) open() (*ledger.Reader, error) {
	reader, err := ledger.OpenReaderWithCheckpoint(q.store.LogDir(), ledger.ReadOptions{Colony: q.store.Colony(), Through: q.through, Consume: q.consume, AllTypes: true}, nil)
	if err != nil {
		return nil, sourceFailure(err)
	}
	return reader, nil
}
func (q *ExportQuery) ID() uuid.UUID { return q.id }
func (q *ExportQuery) Close() error  { q.mu.Lock(); defer q.mu.Unlock(); return q.close() }
func (q *ExportQuery) close() error {
	q.closed = true
	q.pending = nil
	q.current = nil
	q.bodyData = nil
	q.support = nil
	q.taskTurns = nil
	q.landingRuns = nil
	q.q.state = timelineState{}
	q.buffer.Reset()
	if q.reader == nil {
		return nil
	}
	err := q.reader.Close()
	q.reader = nil
	if err != nil {
		return sourceFailure(err)
	}
	return nil
}
func (q *ExportQuery) Next(ctx context.Context) (page launcher.InspectionPage, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return page, fail("inspection_cursor_lost")
	}
	defer func() {
		if err != nil {
			closeErr := q.close()
			var selector *exportSelectorFailure
			if errors.As(err, &selector) && closeErr == nil {
				err = selector
			} else {
				err = sourceFailure(errors.Join(err, closeErr))
			}
			page = launcher.InspectionPage{}
		}
	}()
	mode := "ordinary"
	if q.selection.Diagnostic {
		mode = "diagnostic"
	}
	page = launcher.InspectionPage{QueryID: q.id, ThroughSequence: int64(q.through), Kind: "export", Mode: mode, Rows: []launcher.TimelineRow{}, Next: true}
	commits, decoded := 0, 0
	for {
		if ctx.Err() != nil {
			return page, fail("inspection_read_failed")
		}
		if q.buffer.Len() > 0 {
			count := min(q.buffer.Len(), 32<<10)
			data := append([]byte(nil), q.buffer.Next(count)...)
			last := q.footer && q.buffer.Len() == 0
			page.Export = &launcher.InspectionExport{Ordinal: q.ordinal, Data: data, Last: last}
			q.ordinal++
			page.Next = !last
			if last {
				if err := q.close(); err != nil {
					return page, err
				}
			}
			return page, nil
		}
		if q.current != nil {
			if err := q.nextBody(ctx); err != nil {
				return page, err
			}
			continue
		}
		if len(q.pending) > 0 {
			record := q.pending[0]
			role := q.roles[0]
			q.pending = q.pending[1:]
			q.roles = q.roles[1:]
			if role == 0 {
				continue
			}
			if err := q.writeRecord(record, role); err != nil {
				return page, err
			}
			q.current = &record
			q.bodyIndex = 0
			continue
		}
		if q.reader.Cursor() == q.through {
			if err := q.reader.Close(); err != nil {
				return page, err
			}
			q.reader = nil
			if q.pass == 1 {
				q.pass = 2
				q.q.state.init()
				reader, err := q.open()
				if err != nil {
					return page, err
				}
				q.reader = reader
				selector := q.selection.Selector
				header := ledgerexport.Header{Kind: "header", Format: ledgerexport.Format, Version: ledgerexport.Version, ColonyID: q.store.Colony(), ThroughSequence: q.through, Selector: ledgerexport.Selector{Kind: selector.Kind, AgentID: selector.AgentID, From: selector.From, Until: selector.Until, ID: selector.ID}, Mode: mode, Redacted: true}
				if err := q.encoder.Write(ledgerexport.Line{Header: &header}); err != nil {
					return page, err
				}
				continue
			}
			for _, found := range q.chosen {
				if !found {
					return page, fail("export_body_selector_unavailable")
				}
			}
			var unavailable uint64
			for _, need := range q.support {
				if !need.found {
					unavailable++
				}
			}
			footer, err := q.encoder.Footer(unavailable)
			if err != nil {
				return page, err
			}
			if err = q.encoder.Write(footer); err != nil {
				return page, err
			}
			q.footer = true
			continue
		}
		if commits >= q.limits.commits || decoded >= q.limits.bytes {
			page.ScanPending = true
			return page, nil
		}
		commit, err := q.reader.Next()
		if err != nil {
			if err == io.EOF {
				return page, fail("inspection_inconsistent")
			}
			return page, err
		}
		commits++
		for _, record := range commit.Records {
			decoded += len(record.JSON)
		}
		q.q.commit = commit
		records := make([]exportRecord, 0, len(commit.Records))
		roles := make([]uint64, 0, len(commit.Records))
		var companion uint64
		for _, source := range commit.Records {
			if q.selection.Selector.Kind == "agent" {
				if err := q.q.state.origins.observe(source); err != nil {
					return page, err
				}
				if len(q.q.state.origins) > q.limits.joins {
					return page, fail("export_agent_origins_too_large")
				}
			}
			projected, err := q.project(source)
			if err != nil {
				return page, err
			}
			selected := q.matches(projected)
			if q.q.state.size() > q.limits.joins {
				if len(q.q.state.origins) > 0 {
					return page, fail("export_agent_origins_too_large")
				}
				return page, fail("export_join_limit")
			}
			if q.pass == 1 {
				if selected {
					for _, identity := range projected.needs {
						if _, exists := q.support[identity]; !exists {
							if len(q.support) == maxExportSupport {
								return page, fail("export_selection_too_large")
							}
							q.support[identity] = &exportNeed{first: source.Seq}
						}
					}
				}
				continue
			}
			var dependant uint64
			for _, identity := range append(projected.defines, exportIdentity{sequence: source.Seq}) {
				if need := q.support[identity]; need != nil {
					need.found = true
					if dependant == 0 || need.first < dependant {
						dependant = need.first
					}
				}
			}
			if selected {
				dependant = source.Seq
			}
			if dependant != 0 && (companion == 0 || dependant < companion) {
				companion = dependant
			}
			records = append(records, projected)
			roles = append(roles, dependant)
		}
		if q.pass == 2 && companion != 0 {
			for i := range roles {
				if roles[i] == 0 {
					roles[i] = companion
				}
			}
			q.pending, q.roles = records, roles
		}
	}
}

func (q *ExportQuery) matches(r exportRecord) bool {
	selector := q.selection.Selector
	for _, fact := range r.facts {
		switch selector.Kind {
		case "agent":
			if fact.AgentID == selector.AgentID && (selector.From == nil || r.source.EventTimeNS >= *selector.From) && (selector.Until == nil || r.source.EventTimeNS < *selector.Until) {
				return true
			}
		case "turn":
			if fact.TurnID == selector.ID {
				return true
			}
		case "task":
			if fact.TaskID == selector.ID || q.taskTurns[fact.TurnID] {
				return true
			}
		case "landing":
			if fact.RequestID == selector.ID || q.landingRuns[fact.ValidationID] {
				return true
			}
		}
	}
	return false
}

func (q *ExportQuery) writeRecord(r exportRecord, dependant uint64) error {
	source := r.source
	record := ledgerexport.Record{Kind: "record", Sequence: source.Seq, SourceRecordHash: source.Hash, SourceCommitID: source.CommitID, SourceCommitFirst: source.Seq - uint64(source.CommitIndex), SourceCommitLast: source.Seq - uint64(source.CommitIndex) + uint64(source.CommitCount) - 1, Role: "support", Type: source.Type, TypeVersion: source.TypeVersion, EventTimeNS: source.EventTimeNS, AgentID: source.AgentID, SessionID: source.ExecutionSessionID, ContextID: source.ContextID, TurnID: source.TurnID, OperationID: source.OperationID, Withheld: []ledgerexport.Withheld{}, SupportForSequence: dependant}
	if q.matches(r) {
		record.Role = "selected"
		record.SupportForSequence = 0
	}
	if r.supported {
		record.Payload = &ledgerexport.Payload{Facts: r.facts}
		for index, row := range r.rows {
			if row.Withheld != "" {
				field := "/facts"
				if row.Kind == ledger.TypeWorkspaceRegistered {
					field = fmt.Sprintf("/facts/%d/workspace_path", index)
				} else if row.Kind == ledger.TypeScratchChanged || row.Kind == ledger.TypeScratchMergeBack || row.Kind == ledger.TypePromotionAccepted {
					field = fmt.Sprintf("/facts/%d/changed_path", index)
				}
				w := ledgerexport.Withheld{Field: field, Reason: row.Withheld}
				if !slices.Contains(record.Withheld, w) {
					record.Withheld = append(record.Withheld, w)
				}
			}
			if row.Join != "" {
				w := ledgerexport.Withheld{Field: "/support", Reason: "record_unavailable"}
				if !slices.Contains(record.Withheld, w) {
					record.Withheld = append(record.Withheld, w)
				}
			}
		}
		// Check all released strings together, including ordinary check/test names.
		raw, err := json.Marshal(record.Payload)
		if err != nil {
			return err
		}
		if reason := q.veto(JSON, raw); reason != "" {
			record.Payload = nil
			record.Withheld = []ledgerexport.Withheld{{Field: "", Reason: reason}}
		}
	} else {
		record.Withheld = []ledgerexport.Withheld{{Field: "", Reason: "unsupported_payload"}}
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(raw)+1 > ledgerexport.MaxLineBytes {
		return fail("export_record_too_large")
	}
	return q.encoder.Write(ledgerexport.Line{Record: &record})
}
func (q *ExportQuery) veto(class ContentClass, body []byte) string {
	if q.q.veto == nil {
		return "credential_guard_unavailable"
	}
	switch q.q.veto(class, body) {
	case Clean:
		return ""
	case Match:
		return "content_withheld"
	case Undecodable:
		return "unsupported_body"
	default:
		return "credential_guard_unavailable"
	}
}
func (q *ExportQuery) nextBody(ctx context.Context) error {
	if q.current.coarse {
		// A chosen sealed source is found without revealing whether its
		// payload has that artifact, or how many references it carries.
		for selector := range q.chosen {
			if uint64(selector.SourceSequence) == q.current.source.Seq {
				q.chosen[selector] = true
			}
		}
		q.current = nil
		return nil
	}
	if q.bodyData != nil {
		if q.bodyOffset < len(q.bodyData) {
			end := min(q.bodyOffset+ledgerexport.MaxBodyChunk, len(q.bodyData))
			descriptor := q.current.bodies[q.bodyIndex-1].descriptor
			chunk := ledgerexport.BodyChunk{Kind: "body_chunk", SourceSequence: descriptor.SourceSequence, ReferenceIndex: descriptor.ReferenceIndex, Ordinal: q.bodyOrdinal, Data: q.bodyData[q.bodyOffset:end]}
			if err := q.encoder.Write(ledgerexport.Line{Chunk: &chunk}); err != nil {
				return err
			}
			q.bodyOffset = end
			q.bodyOrdinal++
			return nil
		}
		q.bodyData = nil
	}
	if q.bodyIndex == len(q.current.bodies) {
		q.current = nil
		return nil
	}
	body := q.current.bodies[q.bodyIndex]
	q.bodyIndex++
	selected := false
	for _, artifact := range append([]string{body.artifact}, body.aliases...) {
		selector := launcher.ExportBodySelector{SourceSequence: int64(body.descriptor.SourceSequence), Artifact: artifact}
		if found, exists := q.chosen[selector]; exists {
			if found {
				return &exportSelectorFailure{selector: selector}
			}
			q.chosen[selector] = true
			selected = true
		}
	}
	if selected {
		if !q.selection.Diagnostic {
			body.descriptor.Status = "withheld_local_content"
		} else if body.finish == nil || !slices.Contains([]string{"events", "stderr", "stdout"}, body.artifact) {
			body.descriptor.Status = "unsupported_body"
		} else {
			digest, err := ledger.ParseDigest(body.descriptor.SourceSHA256)
			if err != nil {
				return fail("inspection_inconsistent")
			}
			data, err := q.store.ReadBody(ctx, digest)
			if err != nil {
				body.descriptor.Status = bodyFailure(err)
				if body.descriptor.Status == "inspection_read_failed" {
					return fail("inspection_read_failed")
				}
			} else if uint64(len(data)) != body.descriptor.SourceBytes || sha256.Sum256(data) != [32]byte(digest) {
				body.descriptor.Status = "artifact_corrupt"
			} else {
				class := Text
				encoding := "utf8"
				if body.artifact == "events" {
					class = JSONLines
					encoding = "json"
					if !body.complete {
						class = CutJSONLines
					}
				}
				reason := q.veto(class, data)
				if reason == "" && body.artifact == "events" {
					// The file preserves the recorded events, so scan every reassembly order
					// offered by /output, not just each separable JSON token.
					for _, view := range []string{"events", "diagnostic"} {
						err = validation.CheckDiagnosticEvents(*body.finish, view, data, func(text []byte) error {
							if why := q.veto(Text, text); why != "" {
								return fail(why)
							}
							return nil
						})
						if err != nil {
							reason = bodyFailure(err)
							break
						}
					}
				}
				if reason != "" {
					body.descriptor.Status = reason
				} else {
					body.descriptor.Status = "included"
					if !body.complete && body.artifact == "events" {
						end := bytes.LastIndexByte(data, '\n') + 1
						data = data[:end]
						body.descriptor.Status = "redacted"
					}
					sum := ledger.Digest(sha256.Sum256(data))
					size := uint64(len(data))
					body.descriptor.Encoding = encoding
					body.descriptor.ExportedSHA256 = sum.String()
					body.descriptor.ExportedBytes = &size
					q.bodyData = data
					q.bodyOffset = 0
					q.bodyOrdinal = 0
				}
			}
		}
	}
	return q.encoder.Write(ledgerexport.Line{Body: &body.descriptor})
}

func exportFact(row launcher.TimelineRow) ledgerexport.Fact {
	return ledgerexport.Fact{Kind: row.Kind, AgentID: row.AgentID, ContextID: row.ContextID, TurnID: row.TurnID, OperationID: row.OperationID, WorkID: row.WorkID, WorkspaceID: row.WorkspaceID, RequestID: row.RequestID, GenerationID: row.GenerationID, ValidationID: row.ValidationID, AttemptID: row.AttemptID, ToolID: row.ToolID, SourceSequence: uint64(row.SourceSequence), Status: row.Status, Reason: row.Reason, Operation: row.Operation, Purpose: row.Purpose, Visibility: row.Visibility, CheckName: row.CheckName, TestName: row.TestName, ChangedCount: uint64(row.ChangedCount), ChangedPath: row.ChangedPath, WorkspacePath: row.WorkspacePath}
}

// Defining records (closed rules; no recursive dependency expansion):
// context -> context_created; work -> work_admitted; turn -> turn_bound;
// tool -> tool_started; task -> task_changed(create); task/version -> each
// task_changed; assignment -> task_changed(create/claim/assign/reassign);
// review -> review_requested; route/version -> paid_route_configured;
// paid -> paid_reserved; landing -> promotion_admitted;
// generation -> generation_derived; definition -> check_defined;
// validation -> requested; attempt -> attempt_queued; evidence -> evidence;
// mid_turn -> mid_turn_requested; mid_attempt -> mid_turn_check_started;
// workspace -> workspace_registered; scratch -> scratch_created;
// activation -> policy_activation_requested.
// Direct source sequences are matched exactly in pass two. Unmatched keys are
// counted in the footer, never filled from today's live configuration.
func (q *ExportQuery) project(source ledger.Record) (exportRecord, error) {
	r := exportRecord{source: source, supported: q.consume[source.Type] != nil}
	rows, err := q.q.project(source)
	if err != nil {
		return r, err
	}
	for i := range rows {
		if err := q.q.state.origins.attribute(&rows[i]); err != nil {
			return r, err
		}
	}
	r.rows = rows
	r.coarse = !q.selection.Diagnostic && len(rows) == 1 && rows[0].Visibility == "sealed" && rows[0].Withheld == "withheld_local_content"
	for _, row := range rows {
		r.facts = append(r.facts, exportFact(row))
	}
	if len(r.facts) == 0 {
		r.facts = []ledgerexport.Fact{exportFact(envelope(source))}
		r.facts[0].Kind = source.Type
	}
	fact := &r.facts[0]
	need := func(kind string, id uuid.UUID) {
		if id != (uuid.UUID{}) {
			r.needs = append(r.needs, exportIdentity{kind: kind, id: id})
		}
	}
	define := func(kind string, id uuid.UUID) {
		if id != (uuid.UUID{}) {
			r.defines = append(r.defines, exportIdentity{kind: kind, id: id})
		}
	}
	sequence := func(seq int64) {
		if seq > 0 {
			r.needs = append(r.needs, exportIdentity{sequence: uint64(seq)})
		}
	}
	task := func(binding *ledger.TaskBinding) {
		if binding != nil {
			fact.TaskID = binding.TaskID
			fact.AssignmentID = binding.AssignmentID
			need("task", binding.TaskID)
			need("assignment", binding.AssignmentID)
			if q.selection.Selector.Kind == "task" && binding.TaskID == q.selection.Selector.ID && fact.TurnID != (uuid.UUID{}) {
				q.taskTurns[fact.TurnID] = true
			}
		}
	}
	object := func(kind string, ref ledger.ObjectRef) {
		r.bodies = append(r.bodies, exportBody{descriptor: ledgerexport.Body{Kind: "body", SourceSequence: source.Seq, ReferenceIndex: uint64(len(source.BodyRefs) + len(r.bodies)), Storage: "context_object", SourceSHA256: ref.SHA256.String(), SourceBytes: uint64(ref.Bytes), Status: "not_selected"}, artifact: kind})
	}
	artifacts := func(finish *ledger.ValidationAttemptFinished, list []ledger.ValidationArtifact) error {
		if r.coarse {
			return nil
		}
		for _, a := range list {
			index := slices.Index(source.BodyRefs, a.SHA256)
			if index < 0 {
				return fail("inspection_inconsistent")
			}
			shared := -1
			for i, body := range r.bodies {
				if body.artifact == a.Kind || slices.Contains(body.aliases, a.Kind) {
					selector := launcher.ExportBodySelector{SourceSequence: int64(source.Seq), Artifact: a.Kind}
					if _, chosen := q.chosen[selector]; chosen {
						return &exportSelectorFailure{selector: selector}
					}
				}
				if body.descriptor.Storage == "body" && body.descriptor.ReferenceIndex == uint64(index) {
					shared = i
				}
			}
			if shared >= 0 {
				body := &r.bodies[shared]
				if body.descriptor.SourceBytes != uint64(a.Bytes) {
					return fail("inspection_inconsistent")
				}
				if a.Kind == "events" || body.finish == nil && finish != nil {
					body.aliases = append(body.aliases, body.artifact)
					body.artifact = a.Kind
					body.complete = a.Complete
					body.finish = finish
				} else {
					body.aliases = append(body.aliases, a.Kind)
				}
			} else {
				r.bodies = append(r.bodies, exportBody{descriptor: ledgerexport.Body{Kind: "body", SourceSequence: source.Seq, ReferenceIndex: uint64(index), Storage: "body", SourceSHA256: a.SHA256.String(), SourceBytes: uint64(a.Bytes), Status: "not_selected"}, artifact: a.Kind, complete: a.Complete, finish: finish})
			}
		}
		return nil
	}
	switch source.Type {
	case ledger.TypeRuntimeContextCreated:
		define("context", source.ContextID)
	case ledger.TypeRuntimeWorkAdmitted:
		p, e := ledger.DecodeRuntimeWorkAdmitted(source.Payload)
		if e != nil {
			return r, e
		}
		define("work", p.WorkID)
		task(p.TaskBinding)
	case ledger.TypeRuntimeTurnBound:
		p, e := ledger.DecodeRuntimeTurnBound(source.Payload)
		if e != nil {
			return r, e
		}
		define("turn", p.TurnID)
		sequence(p.AdmissionSequence)
		object("input", p.InputObject)
		object("policy", p.PolicyObject)
		object("render", p.RenderObject)
	case ledger.TypeRuntimeToolStarted:
		p, e := ledger.DecodeRuntimeToolStarted(source.Payload)
		if e != nil {
			return r, e
		}
		define("tool", p.ToolID)
		need("paid", p.AttemptID)
		object("argument", p.RequestObject)
	case ledger.TypeRuntimeToolResult:
		p, e := ledger.DecodeRuntimeToolResult(source.Payload)
		if e != nil {
			return r, e
		}
		sequence(p.StartedSequence)
		sequence(p.EffectReceiptSequence)
		object("result", p.ResultObject)
	case ledger.TypeRuntimeTurnResult:
		p, e := ledger.DecodeRuntimeTurnResult(source.Payload)
		if e != nil {
			return r, e
		}
		sequence(p.BoundSequence)
		sequence(p.EndingSequence)
		if p.FinalMessageObject != nil {
			object("final", *p.FinalMessageObject)
		}
	case ledger.TypeRuntimeTaskChanged:
		p, e := ledger.DecodeRuntimeTaskChanged(source.Payload)
		if e != nil {
			return r, e
		}
		fact.TaskID = p.TaskID
		fact.Status = p.State
		fact.Reason = p.WaitReason
		if p.Action == "create" {
			define("task", p.TaskID)
		} else {
			need("task", p.TaskID)
		}
		need("context", p.Creator.ContextID)
		for _, dependency := range p.Dependencies {
			need("task", dependency)
		}
		r.defines = append(r.defines, exportIdentity{kind: "task", id: p.TaskID, version: p.Version})
		if p.ExpectedVersion > 0 {
			r.needs = append(r.needs, exportIdentity{kind: "task", id: p.TaskID, version: p.ExpectedVersion})
		}
		if p.Assignment != nil {
			fact.AssignmentID = p.Assignment.AssignmentID
			fact.AgentID = p.Assignment.Assignee.AgentID
			fact.ContextID = p.Assignment.Assignee.ContextID
			if slices.Contains([]string{"create", "claim", "assign", "reassign"}, p.Action) {
				define("assignment", p.Assignment.AssignmentID)
			} else {
				need("assignment", p.Assignment.AssignmentID)
			}
		}
		object("description", p.Description)
		for _, subject := range []*ledger.SubjectRef{p.WaitArtifact, p.Submission, p.FailureEvidence} {
			if subject != nil && subject.Kind == "artifact" {
				sequence(subject.Artifact.SourceSequence)
			}
		}
	case ledger.TypeRuntimeReviewRequested:
		p, e := ledger.DecodeRuntimeReviewRequested(source.Payload)
		if e != nil {
			return r, e
		}
		fact.TaskID = p.Binding.TaskID
		fact.AssignmentID = p.Binding.AssignmentID
		fact.AgentID = p.Binding.Assignee.AgentID
		fact.ContextID = p.Binding.Assignee.ContextID
		fact.Status = "requested"
		define("review", p.RequestID)
		need("assignment", p.Binding.AssignmentID)
		r.needs = append(r.needs, exportIdentity{kind: "task", id: p.Binding.TaskID, version: p.Binding.TaskVersion})
	case ledger.TypeRuntimeReviewResult:
		p, e := ledger.DecodeRuntimeReviewResult(source.Payload)
		if e != nil {
			return r, e
		}
		fact.TaskID = p.Binding.TaskID
		fact.AssignmentID = p.Binding.AssignmentID
		fact.AgentID = p.Binding.Assignee.AgentID
		fact.ContextID = p.Binding.Assignee.ContextID
		fact.Status = p.Verdict
		sequence(p.RequestSequence)
	case ledger.TypeRuntimePaidRouteConfigured:
		p, e := ledger.DecodeRuntimePaidRouteConfigured(source.Payload)
		if e != nil {
			return r, e
		}
		fact.RouteID = p.RouteID
		fact.Status = "configured"
		r.defines = append(r.defines, exportIdentity{kind: "route", id: p.RouteID, version: p.Version})
	case ledger.TypeRuntimePaidReserved:
		p, e := ledger.DecodeRuntimePaidReserved(source.Payload)
		if e != nil {
			return r, e
		}
		fact.AttemptID = p.AttemptID
		fact.TurnID = p.ParentTurnID
		fact.RouteID = p.RouteID
		fact.Status = "reserved"
		define("paid", p.AttemptID)
		task(p.TaskBinding)
		r.needs = append(r.needs, exportIdentity{kind: "route", id: p.RouteID, version: p.RouteVersion})
		object("paid_input", p.InputObject)
	case ledger.TypeRuntimePaidDispatchIntent:
		p, e := ledger.DecodeRuntimePaidDispatchIntent(source.Payload)
		if e != nil {
			return r, e
		}
		fact.AttemptID = p.AttemptID
		fact.Status = "dispatch_intent"
		need("paid", p.AttemptID)
	case ledger.TypeRuntimePaidResult:
		p, e := ledger.DecodeRuntimePaidResult(source.Payload)
		if e != nil {
			return r, e
		}
		fact.AttemptID = p.AttemptID
		fact.Status = p.Kind
		need("paid", p.AttemptID)
		sequence(p.PreviousResultSequence)
		if p.EvidenceObject != nil {
			object("paid_evidence", *p.EvidenceObject)
		}
		for _, ref := range p.MessageObjects {
			object("paid_message", ref)
		}
	case ledger.TypeRuntimePaidOverrunAcknowledged:
		p, e := ledger.DecodeRuntimePaidOverrunAcknowledged(source.Payload)
		if e != nil {
			return r, e
		}
		fact.AttemptID = p.AttemptID
		fact.Status = "acknowledged"
		need("paid", p.AttemptID)
		sequence(p.ResultSequence)
	case ledger.TypeWorkspaceRegistered:
		define("workspace", fact.WorkspaceID)
	case ledger.TypeScratchCreated:
		p, e := ledger.DecodeScratchCreated(source.Payload)
		if e != nil {
			return r, e
		}
		define("scratch", p.ScratchID)
	case ledger.TypePromotionAdmitted:
		p, e := ledger.DecodePromotionAdmitted(source.Payload)
		if e != nil {
			return r, e
		}
		define("landing", p.RequestID)
		need("scratch", p.ScratchID)
		need("landing", p.ParentRequestID)
		need("landing", p.RestartFrom)
	case ledger.TypeGenerationDerived:
		p, e := ledger.DecodeGenerationDerived(source.Payload)
		if e != nil {
			return r, e
		}
		define("generation", p.GenerationID)
		need("generation", p.Supersedes)
		need("landing", p.PredecessorRequestID)
		need("generation", p.PredecessorGenerationID)
		sequence(p.PredecessorWitnessSeq)
	case ledger.TypePolicyActivationRequested:
		define("activation", fact.RequestID)
	case ledger.TypePolicyActivationHoldChanged, ledger.TypePolicyActivationEnded, ledger.TypePolicyActivated:
		need("activation", fact.RequestID)
	case ledger.TypeValidationCheckDefined:
		p, e := ledger.DecodeValidationCheckDefined(source.Payload)
		if e != nil {
			return r, e
		}
		define("definition", p.DefinitionID)
	case ledger.TypeValidationRequested:
		p, e := ledger.DecodeValidationRequested(source.Payload)
		if e != nil {
			return r, e
		}
		define("validation", p.ValidationID)
		sequence(p.Trigger.SourceSequence)
		sequence(p.Subject.SourceSequence)
		sequence(p.Subject.GenerationSequence)
		sequence(p.Subject.PredecessorWitnessSeq)
		for _, check := range p.RequiredChecks {
			need("definition", check.DefinitionID)
		}
		if q.selection.Selector.Kind == "landing" && p.Subject.RequestID == q.selection.Selector.ID {
			q.landingRuns[p.ValidationID] = true
		}
	case ledger.TypeValidationAttemptQueued:
		p, e := ledger.DecodeValidationAttemptQueued(source.Payload)
		if e != nil {
			return r, e
		}
		define("attempt", p.AttemptID)
		need("definition", p.DefinitionID)
		sequence(p.Subject.SourceSequence)
		sequence(p.Subject.GenerationSequence)
	case ledger.TypeValidationAttemptFinished:
		p, e := ledger.DecodeValidationAttemptFinished(source.Payload)
		if e != nil {
			return r, e
		}
		if e = artifacts(&p, p.Artifacts); e != nil {
			return r, e
		}
	case ledger.TypeValidationEvidence:
		p, e := ledger.DecodeValidationEvidence(source.Payload)
		if e != nil {
			return r, e
		}
		define("evidence", p.EvidenceID)
		need("definition", p.DefinitionID)
		for _, id := range p.AttemptIDs {
			need("attempt", id)
		}
		sequence(p.Subject.SourceSequence)
	case ledger.TypeValidationRequestEnded:
		p, e := ledger.DecodeValidationRequestEnded(source.Payload)
		if e != nil {
			return r, e
		}
		for _, id := range p.EvidenceIDs {
			need("evidence", id)
		}
	case ledger.TypeValidationVisibilityChanged:
		p, e := ledger.DecodeValidationVisibilityChanged(source.Payload)
		if e != nil {
			return r, e
		}
		for _, id := range p.AttemptIDs {
			need("attempt", id)
		}
		sequence(p.PredecessorAcceptanceSequence)
	case ledger.TypeValidationMidTurnRequested:
		p, e := ledger.DecodeValidationMidTurnRequested(source.Payload)
		if e != nil {
			return r, e
		}
		define("mid_turn", p.RunID)
		sequence(p.ToolStartedSequence)
		sequence(p.TurnBoundSequence)
		sequence(p.ReadGrantSequence)
		need("scratch", p.RootScratchID)
	case ledger.TypeValidationMidTurnCheckStarted:
		p, e := ledger.DecodeValidationMidTurnCheckStarted(source.Payload)
		if e != nil {
			return r, e
		}
		define("mid_attempt", p.AttemptID)
	case ledger.TypeValidationMidTurnCheckFinished:
		p, e := ledger.DecodeValidationMidTurnCheckFinished(source.Payload)
		if e != nil {
			return r, e
		}
		if p.Attempt != nil {
			if e = artifacts(p.Attempt, p.Attempt.Artifacts); e != nil {
				return r, e
			}
		}
		if e = artifacts(nil, p.Artifacts); e != nil {
			return r, e
		}
	case ledger.TypeValidationMidTurnEnded:
		p, e := ledger.DecodeValidationMidTurnEnded(source.Payload)
		if e != nil {
			return r, e
		}
		sequence(p.CapturedSequence)
		for _, seq := range p.FinishedSequences {
			sequence(seq)
		}
	case ledger.TypeRuntimeSetupApplied, ledger.TypeRuntimeSetupReceipt:
		if q.setup != nil {
			f, bodies, e := q.setup(source)
			if e != nil {
				return r, e
			}
			if f.Kind != "" {
				r.facts = []ledgerexport.Fact{f}
				fact = &r.facts[0]
			}
			for _, body := range bodies {
				r.bodies = append(r.bodies, exportBody{descriptor: body})
			}
		}
	}
	if r.coarse {
		// Keep the source's defining identities, but never let payload-only
		// dependencies or descriptors widen the single projection's coarse row.
		r.needs = nil
		r.bodies = nil
	}
	for _, f := range r.facts {
		need("context", f.ContextID)
		need("turn", f.TurnID)
		need("work", f.WorkID)
		need("tool", f.ToolID)
		need("workspace", f.WorkspaceID)
		if !slices.Contains([]string{ledger.TypePolicyActivationRequested, ledger.TypePolicyActivationHoldChanged, ledger.TypePolicyActivationEnded, ledger.TypePolicyActivated}, source.Type) {
			need("landing", f.RequestID)
		}
		need("generation", f.GenerationID)
		if f.Purpose == "mid_turn" {
			need("mid_turn", f.ValidationID)
			need("mid_attempt", f.AttemptID)
		} else if f.ValidationID != (uuid.UUID{}) {
			need("validation", f.ValidationID)
			need("attempt", f.AttemptID)
		}
		sequence(int64(f.SourceSequence))
	}
	// Self-definitions are not dependencies, and unknown families have no typed
	// dependencies even when their envelope happens to name a context or turn.
	r.needs = slices.DeleteFunc(r.needs, func(key exportIdentity) bool {
		return !r.supported || key.sequence == source.Seq || slices.Contains(r.defines, key)
	})
	slices.SortFunc(r.bodies, func(a, b exportBody) int {
		if a.descriptor.ReferenceIndex < b.descriptor.ReferenceIndex {
			return -1
		}
		if a.descriptor.ReferenceIndex > b.descriptor.ReferenceIndex {
			return 1
		}
		return 0
	})
	if len(q.taskTurns)+len(q.landingRuns) > maxExportSupport {
		return r, fail("export_selection_too_large")
	}
	return r, nil
}

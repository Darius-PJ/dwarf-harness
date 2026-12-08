package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"
)

const midTurnGoldenDir = "testdata/f4/152/log"
const midTurnGoldenBackend = "windows-host-build-appcontainer-run-v1"

func midTurnID(n int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("019a1520-0000-7000-8000-%012x", n))
}

type midTurnGolden struct {
	*validationGoldenSetup
	origin        Origin
	bound         RuntimeTurnBound
	boundSequence int64
	owner         RuntimeContinuationChanged
	grantSequence int64
	authority     int64
	turnAdmission RuntimeWorkAdmitted
	reserve       RuntimePaidReserved
	checks        []MidTurnCheck
	entries       []json.RawMessage
	transcript    ObjectRef
	revision      int64
	paidAttempt   uuid.UUID
}

type midTurnGoldenRun struct {
	request      ValidationMidTurnRequested
	capture      ValidationMidTurnCaptured
	captured     int64
	started      map[int]ValidationMidTurnCheckStarted
	finished     []int64
	version      int64
	tool         RuntimeToolStarted
	toolSequence int64
}

func (s *midTurnGolden) object(data []byte) ObjectRef {
	h := Digest(sha256.Sum256(data))
	s.files["objects/agents/Ada-a1/contexts/"+s.origin.ContextID.String()+"/core/objects/"+h.String()] = data
	return ObjectRef{h, int64(len(data))}
}
func (s *midTurnGolden) draft(command uuid.UUID, typ string, actor Actor, p payload) Draft {
	return Draft{Type: typ, TypeVersion: 1, Actor: actor, AgentID: s.origin.AgentID, ExecutionSessionID: s.origin.SessionID, ContextID: s.origin.ContextID, TurnID: s.turn, OperationID: command, Payload: mustEncode(p)}
}
func (s *midTurnGolden) journal(kind string, attempt, tool uuid.UUID, content any) {
	v := struct {
		Schema    int       `json:"schema"`
		Kind      string    `json:"kind"`
		Origin    Origin    `json:"origin"`
		TurnID    uuid.UUID `json:"turn_id"`
		Ordinal   int       `json:"ordinal"`
		Provider  string    `json:"provider,omitempty"`
		Model     string    `json:"model,omitempty"`
		AttemptID uuid.UUID `json:"attempt_id,omitzero"`
		ToolID    uuid.UUID `json:"tool_id,omitzero"`
		Content   any       `json:"content"`
	}{Schema: 1, Kind: kind, Origin: s.origin, TurnID: s.turn, Ordinal: len(s.entries) + 1, AttemptID: attempt, ToolID: tool, Content: content}
	if attempt != (uuid.UUID{}) {
		v.Provider, v.Model = s.reserve.Request.Provider, s.reserve.Request.Model
	}
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	s.entries = append(s.entries, raw)
}
func (s *midTurnGolden) addLoop(sub LoopSubmission, effects ...payload) int64 {
	command := midTurnID(0x1000 + len(s.inputs))
	h := Digest(sha256.Sum256(mustEncode(sub)))
	d := []Draft{s.draft(command, TypeCommand, Actor(sub.Actor), Command{command, h})}
	for _, effect := range effects {
		d = append(d, s.draft(command, loopPayloadType(effect), ActorCore, effect))
	}
	seq := int64(s.sequence) + int64(len(d))
	d = append(d, s.draft(command, TypeRuntimeLoopReceipt, Actor(sub.Actor), RuntimeLoopReceipt{command, h, sub, "applied", seq}))
	s.fixed(d...)
	return seq
}
func (s *midTurnGolden) addOwner(operation string, newOperation bool) {
	command := midTurnID(0x1000 + len(s.inputs))
	p := &s.owner
	if newOperation {
		p.OperationID, p.Generation = command, p.Generation+1
	}
	p.Version = p.ExpectedVersion + 1
	sub := ContinuationSubmission{7, "core", s.origin, s.turn, operation, p.ExpectedVersion, p.ExpectedState, p.arguments()}
	if operation == "owner.stop" {
		sub.Actor = "owner"
	}
	h := Digest(sha256.Sum256(mustEncode(sub)))
	s.fixed(s.draft(command, TypeCommand, Actor(sub.Actor), Command{command, h}), s.draft(command, TypeRuntimeContinuationChanged, ActorCore, *p), s.draft(command, TypeRuntimeContinuationReceipt, Actor(sub.Actor), RuntimeContinuationReceipt{command, h, sub, "recorded", int64(s.sequence) + 2}))
	p.ExpectedVersion, p.ExpectedState = p.Version, p.State
}
func (s *midTurnGolden) initializeOwner() {
	s.owner = RuntimeContinuationChanged{TurnID: s.turn, BoundSequence: s.boundSequence, ExpectedState: "absent", State: "ready", WaitReason: "none", DeadlineUTCNS: 1793000800000000000 + int64(24*time.Hour), Pending: []ContinuationPending{}, NoticeCursors: []ContinuationNoticeCursor{}}
	s.addOwner("owner.initialize", true)
	s.entries = nil
	s.journal("turn_input", uuid.UUID{}, uuid.UUID{}, map[string]any{"input_object": s.bound.InputObject})
}
func (s *midTurnGolden) addPaid(sub PaidSubmission, effect payload, typ string, version int64, outcome string, command uuid.UUID) int64 {
	h := Digest(sha256.Sum256(mustEncode(sub)))
	r := RuntimePaidReceipt{CommandID: command, SubmissionSHA256: h, Submission: sub, Outcome: outcome, Version: version, AttemptID: s.paidAttempt}
	first := s.fixed(s.draft(command, TypeCommand, Actor(sub.Actor), Command{command, h}), s.draft(command, typ, ActorCore, effect), s.draft(command, TypeRuntimePaidReceipt, Actor(sub.Actor), r))
	return int64(first + 1)
}
func (s *midTurnGolden) modelResponse(number int) {
	p := s.reserve
	s.paidAttempt = midTurnID(0x2000 + number)
	p.AttemptID, p.ParentTurnID, p.AuthorityVersion = s.paidAttempt, s.turn, s.authority
	p.AdmissionUTCNS = 1793000800000000000 + int64(len(s.inputs))*int64(time.Second)
	p.AdmissionPeriod = time.Unix(0, p.AdmissionUTCNS).UTC().Format("2006-01-02")
	command := midTurnID(0x2100 + number)
	s.owner.State = "model_pending"
	s.owner.Pending = []ContinuationPending{{Kind: "paid_attempt", ID: p.AttemptID, CommandID: command}}
	s.addOwner("owner.advance", true)
	seq := s.addPaid(PaidSubmission{4, "agent", s.origin, "paid.admit", p.GrantID, paidAdmitArguments(p)}, p, TypeRuntimePaidReserved, 1, "reserved", command)
	s.owner.Pending[0].SourceSequence, s.owner.Pending[0].ExpectedVersion = seq, 1
	s.addOwner("owner.advance", false)
	intent := RuntimePaidDispatchIntent{p.AttemptID, 1, 2, p.AuthorityVersion, p.Quote.RequestSHA256, p.Quote.QuoteSHA256, p.Request.Credential, 1793000800000000000 + int64(len(s.inputs))*int64(time.Second)}
	s.addPaid(PaidSubmission{4, "core", s.origin, "paid.dispatch", p.GrantID, PaidAttemptArguments{p.AttemptID, 1}}, intent, TypeRuntimePaidDispatchIntent, 2, "sent", midTurnID(0x2200+number))
	s.owner.ModelCalls++
	output := s.object([]byte("Synthetic declared-check calls; not a frozen model-tool encoding."))
	observation := s.object([]byte(fmt.Sprintf(`{"kind":"paid_observation","synthetic":true,"attempt_id":%q}`, p.AttemptID)))
	result := paidResultFixture("usage")
	result.AttemptID, result.EvidenceObject, result.EvidenceSHA256, result.MessageObjects = p.AttemptID, &observation, observation.SHA256, []ObjectRef{output}
	*result.OutputStarted = true
	s.addPaid(PaidSubmission{4, "core", s.origin, "paid.observe", p.GrantID, PaidObserveArguments{p.AttemptID, 2, "usage", observation.SHA256, observation, []ObjectRef{output}}}, result, TypeRuntimePaidResult, 3, "settled", midTurnID(0x2300+number))
	s.journal("model_response", p.AttemptID, uuid.UUID{}, map[string]any{"output_objects": []ObjectRef{output}, "replay_object": s.object([]byte(`[]`))})
	s.owner.State, s.owner.Pending = "ready", []ContinuationPending{}
	s.addOwner("owner.advance", false)
}
func (s *midTurnGolden) group(command uuid.UUID, operation string, version int64, pinned bool, effect func(*goldenLog) payload) int64 {
	first, turn, origin := s.sequence+1, s.turn, s.origin
	count := 3
	if pinned {
		count++
	}
	s.add(count, func(g *goldenLog) []Draft {
		p := effect(g)
		var args any
		var typ string
		var run, pin uuid.UUID
		switch v := p.(type) {
		case ValidationMidTurnRequested:
			args, typ, run, pin = MidTurnRunArguments(v), TypeValidationMidTurnRequested, v.RunID, v.PinID
		case ValidationMidTurnCaptured:
			args, typ, run, pin = MidTurnCaptureArguments(v), TypeValidationMidTurnCaptured, v.RunID, v.PinID
		case ValidationMidTurnCheckStarted:
			args, typ, run = MidTurnStartArguments(v), TypeValidationMidTurnCheckStarted, v.RunID
		case ValidationMidTurnCheckFinished:
			args, typ, run, pin = MidTurnFinishArguments(v), TypeValidationMidTurnCheckFinished, v.RunID, v.PinID
		case ValidationMidTurnEnded:
			args, typ, run = MidTurnEndArguments{v.RunID, v.Outcome, v.Reason, v.CapturedSequence, v.FinishedSequences, v.NotRunCheckIDs, v.ResourceState, v.ChargedMS, v.ElapsedNS}, TypeValidationMidTurnEnded, v.RunID
		default:
			panic("unknown mid-turn golden effect")
		}
		sub := MidTurnSubmission{14, "core", origin, turn, operation, version, args}
		h := Digest(sha256.Sum256(mustEncode(sub)))
		r := ValidationMidTurnReceipt{command, h, sub, run, int64(first + 1), "recorded"}
		refs, err := MidTurnBodyRefs(p)
		if err != nil {
			panic(err)
		}
		d := []Draft{{Type: TypeCommand, Payload: mustEncode(Command{command, h})}, {Type: typ, BodyRefs: refs, Payload: mustEncode(p)}}
		if pinned {
			d = append(d, Draft{Type: TypeBodyPin, BodyRefs: refs, Payload: mustEncode(BodyPin{pin})})
		}
		d = append(d, Draft{Type: TypeValidationMidTurnReceipt, Payload: mustEncode(r)})
		for i := range d {
			d[i].TypeVersion, d[i].Actor, d[i].AgentID, d[i].ExecutionSessionID, d[i].ContextID, d[i].TurnID, d[i].OperationID = 1, ActorCore, origin.AgentID, origin.SessionID, origin.ContextID, turn, command
		}
		return d
	})
	return int64(first + 1)
}
func (s *midTurnGolden) run(number int, ordinal, spent int64, selected []MidTurnCheck) *midTurnGoldenRun {
	b := &midTurnGoldenRun{version: 1, started: map[int]ValidationMidTurnCheckStarted{}, finished: []int64{}}
	id, tool := midTurnID(0x3000+number), midTurnID(0x4000+number)
	request := s.object([]byte(fmt.Sprintf(`{"schema":1,"synthetic_check_selection":%d}`, number)))
	b.tool = RuntimeToolStarted{ToolID: tool, ParentTurnID: s.turn, AttemptID: s.paidAttempt, ProviderCallID: fmt.Sprintf("synthetic-check-call-%d", number), ToolName: "checks_run_v1", ToolSchema: 1, RequestObject: request, RequestSHA256: request.SHA256, EffectCommandID: id, Operation: "checks.run", Target: &Resource{Kind: "workspace", WorkspaceID: s.workspace, Binding: Binding{s.origin.AgentID, s.origin.ContextID}, PathPrefix: ""}}
	s.owner.State = "tool_pending"
	s.owner.Pending = []ContinuationPending{{Kind: "midturn_checks", ID: id, CommandID: id, ExpectedVersion: 1}, {Kind: "tool", ID: tool, CommandID: id, ExpectedVersion: 1}}
	s.addOwner("owner.advance", true)
	b.toolSequence = s.addLoop(LoopSubmission{6, "agent", s.origin, s.turn, "tool.begin", 0, LoopToolBeginArguments(b.tool)}, b.tool)
	s.journal("tool_request", s.paidAttempt, tool, map[string]any{"request_object": request})
	s.owner.Pending[1].SourceSequence = b.toolSequence
	s.addOwner("owner.advance", false)
	b.request = ValidationMidTurnRequested{RunID: id, ToolID: tool, ToolStartedSequence: b.toolSequence, RequestSHA256: request.SHA256, RootScratchID: midTurnID(7), WorkspaceID: s.workspace, ReadGrantID: midTurnID(8), ReadGrantSequence: s.grantSequence, TurnBoundSequence: s.boundSequence, TurnPolicySHA256: s.bound.PolicyObject.SHA256, CheckPolicyHash: s.checkPolicy, EnvironmentPolicyHash: s.environmentPolicy, Checks: slices.Clone(selected), Bounds: MidTurnBounds{8, 300000, 1000}, RunOrdinal: ordinal, SpentMS: spent, BudgetMS: 300000 - spent, PinID: midTurnID(0x5000 + number)}
	seq := s.group(id, "checks.run", 0, true, func(g *goldenLog) payload { b.request.ActivationRecordHash = g.hash(s.activation); return b.request })
	s.owner.Pending[0].SourceSequence = seq
	s.addOwner("owner.advance", false)
	return b
}
func (s *midTurnGolden) captureRun(b *midTurnGoldenRun, number int) {
	manifest := s.body(mustEncode(FileManifest{FileManifestFormat, 1, s.validationGoldenSetup.checks.Checks[0].DefiningFiles}))
	b.capture = ValidationMidTurnCaptured{RunID: b.request.RunID, CaptureID: midTurnID(0x6000 + number), ScratchID: midTurnID(7), ObjectFormat: "sha1", Tree: strings.Repeat("b2", 20), CaptureInputsRevision: 1, CaptureInputsSHA256: s.capture, RawManifestSHA256: manifest, MaterializedManifestSHA256: manifest, PinID: midTurnID(0x7000 + number)}
	b.captured = s.group(midTurnID(0x1000+len(s.inputs)), "checks.capture", b.version, true, func(*goldenLog) payload { return b.capture })
	b.version++
}
func (s *midTurnGolden) startCheck(b *midTurnGoldenRun, index, number int) {
	turn, origin := s.turn, s.origin
	p := ValidationMidTurnCheckStarted{RunID: b.request.RunID, AttemptID: midTurnID(0x8000 + number), ExecutionID: midTurnID(0x9000 + number), Ordinal: int64(index + 1), CheckID: b.request.Checks[index].CheckID, RunnerSHA256: validationFixtureDigest("mid-turn host-build runner"), AdapterSHA256: validationFixtureDigest("go-test-json/1 adapter"), Backend: midTurnGoldenBackend, NativeRootID: uuid.MustParse(fmt.Sprintf("15200000-0000-4000-8000-%012x", number)), WallMS: 10000, StopGraceMS: 1000}
	s.group(midTurnID(0x1000+len(s.inputs)), "checks.start", b.version, false, func(*goldenLog) payload {
		check := b.request.Checks[index]
		binding := MidTurnBinding{1, validationID(1), origin, turn, b.request.ToolID, b.request.RunID, b.capture.CaptureID, b.capture.MaterializedManifestSHA256, p.AttemptID, p.ExecutionID, p.Ordinal, check.CheckSHA256, check.EnvironmentSHA256, check.InventorySHA256, b.request.ActivationRecordHash, b.request.CheckPolicyHash, b.request.EnvironmentPolicyHash, p.RunnerSHA256, p.AdapterSHA256, p.NativeRootID, p.WallMS, p.StopGraceMS, p.Backend}
		data := mustEncode(binding)
		p.BindingSHA256 = Digest(sha256.Sum256(data))
		if number == 1 {
			s.files["preimages/binding.json"] = data
		}
		b.started[index] = p
		return p
	})
	b.version++
}
func (s *midTurnGolden) finishCheck(b *midTurnGoldenRun, index, number int, kind string) {
	pinned := kind != "interrupted" && kind != "not_started"
	seq := s.group(midTurnID(0x1000+len(s.inputs)), "checks.finish", b.version, pinned, func(*goldenLog) payload {
		start, started := b.started[index]
		p := ValidationMidTurnCheckFinished{RunID: b.request.RunID, Ordinal: int64(index + 1), CheckID: b.request.Checks[index].CheckID, NativeState: "not_started", Artifacts: []ValidationArtifact{}}
		if kind == "interrupted" {
			p.Outcome, p.Reason, p.NativeState, p.NativeRootID = "interrupted", "interrupted", "closed", start.NativeRootID
			return p
		}
		attempt, execution := start.AttemptID, start.ExecutionID
		if !started {
			attempt, execution = midTurnID(0x8000+number), midTurnID(0x9000+number)
		}
		canary := s.validationGoldenSetup.checks.Checks[0].Canary.TemplateSHA256
		a := ValidationAttemptFinished{ValidationID: p.RunID, AttemptID: attempt, RunID: execution, Outcome: "infra_failure", Reason: "environment_unavailable", ClosureProof: "not_started", Canary: ValidationCanaryResult{State: "not_run", TemplateSHA256: canary}, RequiredResults: []ValidationRequiredResult{}, Artifacts: []ValidationArtifact{}, InputIntegrity: "unavailable"}
		if started {
			a.Started, a.ExitKnown, a.ExitCode, a.RootExited, a.TreeClosed, a.IOJoined, a.ClosureProof, a.InputIntegrity, a.RootPID, a.ProcessRunID = true, true, new(int64(1)), true, true, true, "live", "verified", 42, validationFixtureProcessID(attempt)
			a.Canary.CanarySHA256, a.Canary.NonceSHA256 = validationFixtureDigest("synthetic canary"), validationFixtureDigest(attempt.String()+" nonce")
			a.RequiredResults = []ValidationRequiredResult{{"example.test/unit", "TestUnit", "missing"}}
			a.Reason = "build_failed"
			if kind != "build_failed" {
				a.Outcome, a.Reason = "passed", "required_passed"
				a.RequiredResults[0].Outcome = "passed"
				a.Canary = ValidationCanaryResult{State: "expected_failed", TemplateSHA256: canary, CanarySHA256: validationFixtureDigest("synthetic canary"), NonceSHA256: validationFixtureDigest(attempt.String() + " nonce"), ObservedPID: 42, MarkerSHA256: validationFixtureDigest(attempt.String() + " marker")}
				p.NativeState, p.NativeRootID, p.NativeRunID = "closed", start.NativeRootID, uuid.MustParse(fmt.Sprintf("15210000-0000-4000-8000-%012x", number))
				if kind == "quarantined" {
					a.Outcome, a.Reason, a.TreeClosed, a.ClosureProof = "incomplete", "closure_unconfirmed", false, "unconfirmed"
					a.RequiredResults[0].Outcome = "unfinished"
					p.NativeState = "quarantined"
				}
				body := []byte(fmt.Sprintf("Synthetic native receipt for %s; its body layout is not frozen.\n", attempt))
				p.Artifacts = []ValidationArtifact{{"native_receipt", s.body(body), int64(len(body)), kind != "quarantined"}}
			}
			for _, kind := range []string{"events", "integrity", "manifest", "overlay", "stderr", "stdout"} {
				body := []byte(kind + " " + attempt.String() + "\n")
				a.Artifacts = append(a.Artifacts, ValidationArtifact{kind, s.body(body), int64(len(body)), true})
			}
			p.ElapsedNS = new(int64(1000000000))
		}
		p.Attempt, p.Outcome, p.Reason = &a, a.Outcome, a.Reason
		if pinned {
			p.PinID = midTurnID(0xa000 + number)
		}
		return p
	})
	b.finished = append(b.finished, seq)
	b.version++
}
func (s *midTurnGolden) endRun(b *midTurnGoldenRun, outcome, resource string, charged int64, recovered bool) {
	notRun := []string{}
	for _, check := range b.request.Checks[len(b.finished):] {
		notRun = append(notRun, check.CheckID)
	}
	p := ValidationMidTurnEnded{RunID: b.request.RunID, ExpectedVersion: b.version, Outcome: outcome, Reason: outcome, CapturedSequence: b.captured, FinishedSequences: slices.Clone(b.finished), NotRunCheckIDs: notRun, ResourceState: resource, ChargedMS: charged}
	if !recovered {
		p.ElapsedNS = new(charged * 1_000_000)
	}
	effect := s.group(midTurnID(0x1000+len(s.inputs)), "checks.end", b.version, false, func(*goldenLog) payload { return p })
	result := s.object([]byte(fmt.Sprintf(`{"schema":1,"synthetic_result_for":%q}`, b.request.RunID)))
	s.journal("tool_result", s.paidAttempt, b.tool.ToolID, map[string]any{"result_object": result})
	r := RuntimeToolResult{ToolID: b.tool.ToolID, StartedSequence: b.toolSequence, Outcome: "ok", ResultObject: result, EffectReceiptSequence: effect + 1}
	s.addLoop(LoopSubmission{6, "core", s.origin, s.turn, "tool.result", 1, LoopToolResultArguments(r)}, r)
	s.owner.ToolDispatches++
	if !recovered {
		s.owner.State, s.owner.Pending = "ready", []ContinuationPending{}
		s.addOwner("owner.advance", false)
	}
}
func (s *midTurnGolden) closeTurn(cancelled bool) {
	outcome, reason, operation := "interrupted", "shutdown", "turn.end"
	command := midTurnID(0xb000 + len(s.inputs))
	if cancelled {
		outcome, reason, operation, command = "cancelled", "cancelled", "turn.cancel", s.owner.CancelCommandID
	}
	s.owner.State, s.owner.ResumeState, s.owner.WaitReason, s.owner.Pending = "reconciling", "", "none", []ContinuationPending{}
	s.addOwner("owner.reconcile", s.owner.ExpectedState != "stopping")
	sub := ScopedSubmission{Schema: 2, Actor: "core", Origin: s.origin, Operation: operation, Target: Resource{Kind: "context", Binding: Binding{s.origin.AgentID, s.origin.ContextID}, Scope: "context", Slots: []string{}}, GrantID: paidID(0x413), Expected: ScopedExpected{Version: 1}, Arguments: WorkEndArguments{s.turn, outcome}}
	h := Digest(sha256.Sum256(mustEncode(sub)))
	seq := s.fixed(s.draft(command, TypeCommand, ActorCore, Command{command, h}), s.draft(command, TypeRuntimeWorkEnded, ActorCore, RuntimeWorkEnded{WorkID: s.turn, ExpectedVersion: 1, Version: 2, Outcome: outcome}), s.draft(command, TypeRuntimeScopedReceipt, ActorCore, RuntimeScopedReceipt{CommandID: command, SubmissionSHA256: h, Submission: sub, Outcome: "recorded", Version: 2, WorkID: s.turn})) + 1
	s.journal("turn_end", uuid.UUID{}, uuid.UUID{}, map[string]any{"outcome": outcome, "reason": reason})
	raw, err := json.Marshal(struct {
		Schema  int               `json:"schema"`
		Entries []json.RawMessage `json:"entries"`
	}{1, s.entries})
	if err != nil {
		panic(err)
	}
	manifest := s.object(raw)
	revision := PrivateTurnRevision{"context", s.revision, s.revision + 1, []PrivateChange{{Slot: "transcript", Mode: "append", SHA256: manifest.SHA256, Bytes: manifest.Bytes, PreviousSHA256: s.transcript.SHA256}}}
	s.addLoop(LoopSubmission{6, "core", s.origin, s.turn, "loop.end", 1, LoopEndArguments{TurnID: s.turn, BoundSequence: s.boundSequence, Outcome: outcome, Reason: reason, ModelCalls: s.owner.ModelCalls, ToolDispatches: s.owner.ToolDispatches, EndingCommandID: command}}, revision, RuntimeTurnResult{TurnID: s.turn, BoundSequence: s.boundSequence, Outcome: outcome, Reason: reason, ModelCalls: s.owner.ModelCalls, ToolDispatches: s.owner.ToolDispatches, EndingSequence: int64(seq)})
	s.revision, s.transcript = s.revision+1, manifest
	s.owner.State, s.owner.StopReason, s.owner.NativeEndingSequence = "terminal", reason, int64(seq)
	s.addOwner("owner.close", false)
}

func midTurnInputs() (*goldenLog, map[string][]byte, error) {
	s := &midTurnGolden{validationGoldenSetup: &validationGoldenSetup{files: map[string][]byte{}, workspace: midTurnID(2)}, origin: Origin{fid("a1"), fid("b1"), fid("d2")}, revision: 1}
	s.validationGoldenSetup.origin = ValidationOrigin{AgentID: s.origin.AgentID, ExecutionSessionID: s.origin.SessionID, ContextID: s.origin.ContextID}
	prior, files := loopInputs()
	for _, c := range prior {
		if s.turn != (uuid.UUID{}) {
			break
		}
		s.fixed(c.drafts...)
		s.inputs[len(s.inputs)-1].header.EventTimeNS = c.header.EventTimeNS
		for _, d := range c.drafts {
			for path, data := range files {
				if bytes.Contains(d.Payload, []byte(filepath.Base(path))) {
					s.files[path] = data
				}
			}
			switch d.Type {
			case TypeRuntimeGrantIssued:
				p, _ := DecodeRuntimeGrantIssued(d.Payload)
				s.authority = max(s.authority, p.AuthorityVersion)
			case TypeRuntimeWorkAdmitted:
				p, _ := DecodeRuntimeWorkAdmitted(d.Payload)
				if p.WorkID == paidID(0x421) {
					s.turnAdmission = p
				}
			case TypeRuntimeTurnBound:
				s.bound, _ = DecodeRuntimeTurnBound(d.Payload)
				s.turn, s.boundSequence = s.bound.TurnID, int64(s.sequence)-1
			}
		}
	}
	for _, c := range prior {
		for _, d := range c.drafts {
			if d.Type == TypeRuntimePaidReserved && s.reserve.AttemptID == (uuid.UUID{}) {
				s.reserve, _ = DecodeRuntimePaidReserved(d.Payload)
				for path, data := range files {
					if strings.HasSuffix(path, s.reserve.InputObject.SHA256.String()) {
						s.files[path] = data
					}
				}
			}
		}
	}
	for _, text := range []string{scopedInstructions, ""} {
		h := Digest(sha256.Sum256([]byte(text)))
		s.files["objects/"+h.String()] = []byte(text)
		s.files["objects/agents/Ada-a1/core/objects/"+h.String()] = []byte(text)
		for _, id := range []uuid.UUID{fid("d1"), fid("d2")} {
			s.files["objects/agents/Ada-a1/contexts/"+id.String()+"/core/objects/"+h.String()] = []byte(text)
		}
	}
	// The chapter changes its own binding only; predecessor golden bytes stay put.
	bindingDrafts := s.inputs[len(s.inputs)-1].build(nil)
	s.bound.PolicyObject = s.object([]byte(fmt.Sprintf(`{"schema":1,"max_model_calls":2,"max_tool_calls":8,"deadline_utc_ns":%d,"max_argument_bytes":65536,"max_result_bytes":65536,"max_discovery_entries":8,"max_search_entries":4096,"max_search_matches":100,"max_live_bytes":65536}`, 1793000800000000000+int64(24*time.Hour))))
	s.bound.RenderObject = s.object([]byte(fmt.Sprintf(`{"schema":1,"origin":%s,"turn_id":%q,"provider":%q,"model":%q}`, mustJSON(s.origin), s.turn, s.reserve.Request.Provider, s.reserve.Request.Model)))
	br, _ := DecodeRuntimeLoopReceipt(bindingDrafts[2].Payload)
	ba := br.Submission.Arguments.(LoopBindArguments)
	ba.PolicyObject, ba.RenderObject = s.bound.PolicyObject, s.bound.RenderObject
	br.Submission.Arguments = ba
	br.SubmissionSHA256 = Digest(sha256.Sum256(mustEncode(br.Submission)))
	bindingDrafts[0].Payload = mustEncode(Command{br.CommandID, br.SubmissionSHA256})
	bindingDrafts[1].Payload = mustEncode(s.bound)
	bindingDrafts[2].Payload = mustEncode(br)
	s.validationGoldenSetup.checks, s.environment, _ = validationConfigFixture()
	s.validationGoldenSetup.checks.WorkspaceID, s.environment.WorkspaceID = s.workspace, s.workspace
	goMod := []byte("module example.test/unit\n\ngo 1.27\n")
	goTest := []byte("package unit\n\nimport \"testing\"\n\nfunc TestUnit(t *testing.T) {}\n")
	mod := ValidationFile{"go.mod", "100644", int64(len(goMod)), s.body(goMod)}
	check := s.validationGoldenSetup.checks.Checks[0]
	check.CheckID = "unit"
	check.DefiningFiles = []ValidationFile{mod, {"unit_test.go", "100644", int64(len(goTest)), s.body(goTest)}}
	check.Canary.TemplateSHA256 = s.body([]byte("synthetic go-fail-v1 template\n"))
	other := check
	other.CheckID = "unit_second"
	s.validationGoldenSetup.checks.Checks = []CheckSpec{check, other}
	s.validationGoldenSetup.checks.Required = []string{check.CheckID, other.CheckID}
	s.environment.Environments[0].LockFiles = []ValidationFile{mod}
	tool := []byte("synthetic pinned go executable\n")
	toolHash := s.body(tool)
	s.environment.Environments[0].ExecutableSHA256 = toolHash
	s.environment.Environments[0].ToolchainManifestSHA256 = s.body(mustEncode(FileManifest{FileManifestFormat, 1, []ValidationFile{{"bin/go.exe", "100755", int64(len(tool)), toolHash}}}))
	s.environment.Environments[0].DependencyManifestSHA256 = s.body(mustEncode(FileManifest{FileManifestFormat, 1, []ValidationFile{}}))
	s.checkPolicy, s.environmentPolicy = s.body(mustEncode(s.validationGoldenSetup.checks)), s.body(mustEncode(s.environment))
	s.capture = s.body(scopedCaptureFixture())
	s.law = s.body([]byte("synthetic field law\n"))
	s.policy = s.body([]byte(`{"format":"dwarf-harness/validation-policy","schema_version":1,"flake_rate_prior":{"numerator":1,"denominator":20},"failure_repair_confidence":{"numerator":99,"denominator":100},"quarantine_threshold":{"numerator":1,"denominator":2}}`))
	s.fixed(Draft{Type: TypeWorkspaceRegistered, TypeVersion: 1, Actor: ActorOwner, Payload: mustEncode(WorkspaceRegistered{s.workspace, "C:/fixture/midturn-repo/.git", "sha1"})}, Draft{Type: TypeCaptureInputsPinned, TypeVersion: 1, Actor: ActorOwner, BodyRefs: []Digest{s.capture}, Payload: mustEncode(CaptureInputsPinned{s.workspace, 1, s.capture, midTurnID(3)})}, Draft{Type: TypeBodyPin, TypeVersion: 1, Actor: ActorOwner, BodyRefs: []Digest{s.capture}, Payload: mustEncode(BodyPin{midTurnID(3)})})
	approval := PolicyActivationRequested{RequestID: midTurnID(4), OwnerApprovalID: midTurnID(5), FieldLawSHA256: s.law, ValidationPolicyHash: s.policy, WorkspacePolicies: []WorkspacePolicy{{s.workspace, s.checkPolicy, s.environmentPolicy}}, AffectedWorkspaceIDs: []uuid.UUID{s.workspace}, Schedule: ScheduleImmediate, AdmissionUTCNS: 1793000800000000000, NotBeforeUTCNS: 1793000800000000000, PinID: midTurnID(6)}
	refs := sortedDigests(s.law, s.policy, s.checkPolicy, s.environmentPolicy)
	request := s.fixed(Draft{Type: TypePolicyActivationRequested, TypeVersion: 1, Actor: ActorOwner, BodyRefs: refs, Payload: mustEncode(approval)}, Draft{Type: TypeBodyPin, TypeVersion: 1, Actor: ActorOwner, BodyRefs: refs, Payload: mustEncode(BodyPin{approval.PinID})})
	s.add(1, func(g *goldenLog) []Draft {
		return []Draft{{Type: TypePolicyActivationHoldChanged, TypeVersion: 1, Actor: ActorCore, Payload: mustEncode(PolicyActivationHoldChanged{RequestID: approval.RequestID, ActivationRequestRecordHash: g.hash(request), Hold: HoldDue, ObservedUTCNS: 1793000801000000000})}}
	})
	s.activation = s.add(1, func(g *goldenLog) []Draft {
		return []Draft{{Type: TypePolicyActivated, TypeVersion: 1, Actor: ActorCore, BodyRefs: refs, Payload: mustEncode(PolicyActivated{ActivationID: approval.RequestID, Epoch: 1, FieldLawSHA256: s.law, ValidationPolicyHash: s.policy, WorkspacePolicies: approval.WorkspacePolicies, OwnerApprovalID: approval.OwnerApprovalID, ActivationRequestRecordHash: g.hash(request), NotBeforeUTCNS: approval.NotBeforeUTCNS, EffectiveUTCNS: 1793000802000000000})}}
	})
	s.fixed(Draft{Type: TypeScratchCreated, TypeVersion: 1, Actor: ActorCore, ContextID: s.origin.ContextID, Payload: mustEncode(ScratchCreated{ScratchID: midTurnID(7), WorkspaceID: s.workspace, ContextID: s.origin.ContextID, Dir: "15201520", Branch: "refs/heads/dwarf-harness/15201520", BaseCommit: strings.Repeat("a1", 20), AnchorTree: strings.Repeat("b2", 20)})})
	for i, check := range s.validationGoldenSetup.checks.Checks {
		env := s.environment.Environments[0]
		cb, _ := check.CheckPreimage()
		eb, _ := env.EnvironmentPreimage()
		ib, _ := check.InventoryPreimage()
		def := ValidationCheckDefined{midTurnID(50 + i), s.workspace, check.CheckID, Digest(sha256.Sum256(cb)), s.checkPolicy, s.environmentPolicy, Digest(sha256.Sum256(eb)), Digest(sha256.Sum256(ib)), check.DefiningFiles, ValidationLineage{OriginKind: "owner_policy"}, midTurnID(60 + i)}
		s.checks = append(s.checks, MidTurnCheck{def.CheckID, def.CheckSHA256, def.EnvironmentSHA256, def.InventorySHA256})
		s.validationGoldenSetup.group(2, func(*goldenLog) (ValidationSubmission, []Draft) {
			refs, err := ValidationBodyRefs(def, &check, &env)
			if err != nil {
				panic(err)
			}
			d := validationFixtureDraft(TypeValidationCheckDefined, def)
			d.BodyRefs = refs
			return s.submission("define", "core", 0, ValidationDefineArguments(def)), []Draft{d, validationFixturePin(def.PinID, refs)}
		})
	}
	grant := RuntimeGrantIssued{GrantID: midTurnID(8), ExpectedAuthorityVersion: s.authority, AuthorityVersion: s.authority + 1, Grantee: Binding{s.origin.AgentID, s.origin.ContextID}, Operations: []string{"file.read"}, Resources: []Resource{{Kind: "workspace", WorkspaceID: s.workspace, Binding: Binding{s.origin.AgentID, s.origin.ContextID}, PathPrefix: ""}}, DataClass: "workspace", Recipients: []Binding{{s.origin.AgentID, s.origin.ContextID}}, Limits: Capacity{2, 8, 134217728, 1000, 4194304}, Lifetime: "until_revoked"}
	gs := ScopedSubmission{Schema: 2, Actor: "owner", Origin: s.origin, Operation: "grant.issue", Target: grant.Resources[0], Expected: ScopedExpected{AuthorityVersion: new(s.authority)}, Arguments: scopedIssueArguments(grant)}
	gh := Digest(sha256.Sum256(mustEncode(gs)))
	gc := midTurnID(9)
	gd := []Draft{s.draft(gc, TypeCommand, ActorOwner, Command{gc, gh}), s.draft(gc, TypeRuntimeGrantIssued, ActorOwner, grant), s.draft(gc, TypeRuntimeScopedReceipt, ActorOwner, RuntimeScopedReceipt{CommandID: gc, SubmissionSHA256: gh, Submission: gs, Outcome: "applied", Version: grant.AuthorityVersion})}
	for i := range gd {
		gd[i].TurnID = uuid.UUID{}
	}
	s.grantSequence = int64(s.fixed(gd...) + 1)
	s.authority++
	s.initializeOwner()
	s.modelResponse(1)
	b := s.run(1, 1, 0, s.checks)
	s.captureRun(b, 1)
	s.startCheck(b, 0, 1)
	s.finishCheck(b, 0, 1, "build_failed")
	s.startCheck(b, 1, 2)
	s.finishCheck(b, 1, 2, "passed")
	s.endRun(b, "finished", "released", 2500, false)
	b = s.run(2, 2, 2500, s.checks[:1])
	s.captureRun(b, 2)
	s.startCheck(b, 0, 3)
	s.finishCheck(b, 0, 3, "passed")
	s.endRun(b, "finished", "cleanup_pending", 1500, false)
	b = s.run(3, 3, 4000, s.checks)
	s.endRun(b, "unavailable", "not_started", 1, false)
	b = s.run(4, 4, 4001, s.checks[:1])
	s.captureRun(b, 4)
	s.startCheck(b, 0, 4)
	s.finishCheck(b, 0, 4, "quarantined")
	s.endRun(b, "finished", "quarantined", 1500, false)
	b = s.run(5, 5, 5501, s.checks[:1])
	s.captureRun(b, 5)
	s.startCheck(b, 0, 5)
	s.owner.State, s.owner.ResumeState, s.owner.WaitReason = "waiting_resource", "tool_pending", "checks_run"
	s.addOwner("owner.advance", false)
	s.finishCheck(b, 0, 5, "interrupted")
	s.endRun(b, "interrupted", "released", b.request.BudgetMS, true)
	s.closeTurn(false)
	// A second real turn owns the cancellation and observed not-started suffix.
	s.turn = midTurnID(0xc001)
	admit := s.turnAdmission
	admit.WorkID, admit.AuthorityVersion = s.turn, s.authority
	command := midTurnID(0xc002)
	sub := ScopedSubmission{Schema: 2, Actor: "agent", Origin: s.origin, Operation: "turn.start", Target: admit.Target, GrantID: admit.GrantID, Arguments: TurnStartArguments{s.turn, admit.TaskBinding}}
	h := Digest(sha256.Sum256(mustEncode(sub)))
	admitted := s.fixed(s.draft(command, TypeCommand, ActorAgent, Command{command, h}), s.draft(command, TypeRuntimeWorkAdmitted, ActorCore, admit), s.draft(command, TypeRuntimeScopedReceipt, ActorAgent, RuntimeScopedReceipt{CommandID: command, SubmissionSHA256: h, Submission: sub, Outcome: "admitted", Version: 1, WorkID: s.turn})) + 1
	s.bound.TurnID, s.bound.AdmissionSequence = s.turn, int64(admitted)
	s.bound.RenderObject = s.object([]byte(fmt.Sprintf(`{"schema":1,"origin":%s,"turn_id":%q,"provider":%q,"model":%q}`, mustJSON(s.origin), s.turn, s.reserve.Request.Provider, s.reserve.Request.Model)))
	s.boundSequence = s.addLoop(LoopSubmission{6, "owner", s.origin, s.turn, "loop.bind", 0, LoopBindArguments{s.turn, command, s.bound.InputObject, s.bound.PolicyObject, s.bound.RenderObject}}, s.bound)
	s.initializeOwner()
	s.modelResponse(2)
	b = s.run(6, 1, 0, s.checks)
	s.captureRun(b, 6)
	s.owner.State, s.owner.StopReason, s.owner.CancelCommandID = "stopping", "cancelled", midTurnID(0xc003)
	s.addOwner("owner.stop", true)
	s.finishCheck(b, 0, 6, "not_started")
	s.endRun(b, "cancelled", "released", 100, true)
	s.closeTurn(true)
	consume := Consumption{}
	for tv := range Defined().set {
		consume[tv.Type] = append(consume[tv.Type], tv.Version)
	}
	g, err := buildLog(midTurnGoldenDir, validationID(1), consume, s.inputs)
	if err != nil {
		return nil, nil, err
	}
	for name, data := range g.files {
		s.files["log/"+name] = data
	}
	return g, s.files, nil
}

func decodeMidTurnFixture(typ string, data json.RawMessage) (payload, error) {
	switch typ {
	case TypeValidationMidTurnRequested:
		return DecodeValidationMidTurnRequested(data)
	case TypeValidationMidTurnCaptured:
		return DecodeValidationMidTurnCaptured(data)
	case TypeValidationMidTurnCheckStarted:
		return DecodeValidationMidTurnCheckStarted(data)
	case TypeValidationMidTurnCheckFinished:
		return DecodeValidationMidTurnCheckFinished(data)
	case TypeValidationMidTurnEnded:
		return DecodeValidationMidTurnEnded(data)
	case TypeValidationMidTurnReceipt:
		return DecodeValidationMidTurnReceipt(data)
	case TypeCommand:
		return DecodeCommand(data)
	case TypeBodyPin:
		return DecodeBodyPin(data)
	default:
		return nil, fmt.Errorf("not a mid-turn group type: %s", typ)
	}
}

func TestGoldenF4_152(t *testing.T) {
	if !*update {
		t.Parallel()
	}
	g, files, err := midTurnInputs()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(midTurnGoldenDir)
	if *update {
		for name, data := range files {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if _, ok := files[filepath.ToSlash(name)]; !ok {
			return fmt.Errorf("unexpected mid-turn fixture %s", name)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil || !bytes.Equal(data, files[name]) || bytes.ContainsRune(data, '\r') {
			t.Fatalf("fixture %s differs, contains CR, or cannot be read: %v", name, err)
		}
		t.Logf("%s SHA-256=%x", name, sha256.Sum256(data))
	}
	commits, cursor, err := readAll(g.dir, ReadOptions{Colony: g.colony, Through: ToEnd, Consume: g.consume})
	if err != nil {
		t.Fatal(err)
	}
	requests := map[uuid.UUID]ValidationMidTurnRequested{}
	captures := map[uuid.UUID]ValidationMidTurnCaptured{}
	ends := map[uuid.UUID]int64{}
	var firstBinding []byte
	for _, c := range commits {
		last := c.Records[len(c.Records)-1]
		if last.Type != TypeValidationMidTurnReceipt {
			for _, r := range c.Records {
				if r.Type == TypeRuntimeToolResult {
					p, err := DecodeRuntimeToolResult(r.Payload)
					if err != nil {
						t.Fatal(err)
					}
					matched := false
					for run, req := range requests {
						if req.ToolID == p.ToolID {
							matched = true
							if p.EffectReceiptSequence != ends[run] || ends[run] == 0 {
								t.Fatalf("tool ending join at %d", r.Seq)
							}
						}
					}
					if !matched {
						t.Fatalf("unmatched tool result %d", r.Seq)
					}
				}
			}
			continue
		}
		r, err := DecodeValidationMidTurnReceipt(last.Payload)
		if err != nil {
			t.Fatal(err)
		}
		sub := r.Submission
		command, err := DecodeCommand(c.Records[0].Payload)
		if err != nil || command.CommandID != r.CommandID || command.SubmissionSHA256 != r.SubmissionSHA256 || r.SubmissionSHA256 != Digest(sha256.Sum256(mustEncode(sub))) || r.EffectSequence != int64(c.First+1) {
			t.Fatalf("group identity at %d: %v", c.First, err)
		}
		decoded, err := DecodeMidTurnSubmission(mustEncode(sub))
		if err != nil || !bytes.Equal(mustEncode(decoded), mustEncode(sub)) {
			t.Fatal("submission round trip", err)
		}
		for _, record := range c.Records {
			p, err := decodeMidTurnFixture(record.Type, record.Payload)
			if err != nil || !bytes.Equal(mustEncode(p), record.Payload) {
				t.Fatalf("payload round trip at %d: %v", record.Seq, err)
			}
			if record.TypeVersion != 1 || record.Actor != ActorCore || record.AgentID != sub.Origin.AgentID || record.ExecutionSessionID != sub.Origin.SessionID || record.ContextID != sub.Origin.ContextID || record.TurnID != sub.TurnID || record.OperationID != r.CommandID || record.MeasurementPath != "" {
				t.Fatalf("envelope at %d", record.Seq)
			}
		}
		effect := c.Records[1]
		p, err := decodeMidTurnFixture(effect.Type, effect.Payload)
		if err != nil {
			t.Fatal(err)
		}
		var expectedType string
		var pin uuid.UUID
		switch v := p.(type) {
		case ValidationMidTurnRequested:
			requests[v.RunID] = v
			expectedType, pin = TypeValidationMidTurnRequested, v.PinID
		case ValidationMidTurnCaptured:
			captures[v.RunID] = v
			expectedType, pin = TypeValidationMidTurnCaptured, v.PinID
		case ValidationMidTurnCheckStarted:
			expectedType = TypeValidationMidTurnCheckStarted
			req, cap := requests[v.RunID], captures[v.RunID]
			check := req.Checks[v.Ordinal-1]
			binding := MidTurnBinding{1, g.colony, sub.Origin, sub.TurnID, req.ToolID, v.RunID, cap.CaptureID, cap.MaterializedManifestSHA256, v.AttemptID, v.ExecutionID, v.Ordinal, check.CheckSHA256, check.EnvironmentSHA256, check.InventorySHA256, req.ActivationRecordHash, req.CheckPolicyHash, req.EnvironmentPolicyHash, v.RunnerSHA256, v.AdapterSHA256, v.NativeRootID, v.WallMS, v.StopGraceMS, v.Backend}
			data := mustEncode(binding)
			if Digest(sha256.Sum256(data)) != v.BindingSHA256 {
				t.Fatalf("binding at %d", effect.Seq)
			}
			if firstBinding == nil {
				firstBinding = data
			}
		case ValidationMidTurnCheckFinished:
			expectedType, pin = TypeValidationMidTurnCheckFinished, v.PinID
		case ValidationMidTurnEnded:
			expectedType = TypeValidationMidTurnEnded
			ends[v.RunID] = int64(last.Seq)
		}
		want := []string{TypeCommand, expectedType, TypeValidationMidTurnReceipt}
		if pin != (uuid.UUID{}) {
			want = []string{TypeCommand, expectedType, TypeBodyPin, TypeValidationMidTurnReceipt}
		}
		if len(c.Records) != len(want) {
			t.Fatal("group count")
		}
		for i, typ := range want {
			if c.Records[i].Type != typ {
				t.Fatal("group order")
			}
		}
		refs, err := MidTurnBodyRefs(p)
		if err != nil || !slices.Equal(refs, effect.BodyRefs) {
			t.Fatal("effect refs", err)
		}
		if pin != (uuid.UUID{}) {
			bodyPin, err := DecodeBodyPin(c.Records[2].Payload)
			if err != nil || bodyPin.PinID != pin || !slices.Equal(effect.BodyRefs, c.Records[2].BodyRefs) {
				t.Fatal("pin join", err)
			}
		}
	}
	if !bytes.Equal(firstBinding, files["preimages/binding.json"]) {
		t.Fatal("binding preimage file differs")
	}
	t.Logf("commits=%d records=%d runs=%d", len(commits), cursor, len(ends))
	t.Run("reason rejects hyphen", func(t *testing.T) {
		t.Parallel()
		p := ValidationMidTurnEnded{RunID: midTurnID(1), ExpectedVersion: 1, Outcome: "unavailable", Reason: "not-ready", FinishedSequences: []int64{}, NotRunCheckIDs: []string{"unit"}, ResourceState: "not_started"}
		if _, err := p.Encode(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("hyphen reason accepted: %v", err)
		}
	})
	t.Run("backend rejects uppercase", func(t *testing.T) {
		t.Parallel()
		p := ValidationMidTurnCheckStarted{RunID: midTurnID(1), AttemptID: midTurnID(2), ExecutionID: midTurnID(3), Ordinal: 1, CheckID: "unit", RunnerSHA256: scopedHash("runner"), AdapterSHA256: scopedHash("adapter"), BindingSHA256: scopedHash("binding"), Backend: "Windows-host-build-appcontainer-run-v1", WallMS: 100, StopGraceMS: 1}
		if _, err := p.Encode(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("uppercase backend accepted: %v", err)
		}
	})
}

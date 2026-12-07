package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"
)

const promotionReceiptDir = "testdata/f2/20"

func promotionID(n int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("019a2000-0000-7000-8000-%012x", n))
}

func promotionReceiptInputs() (*goldenLog, map[string][]byte, error) {
	s := &validationGoldenSetup{files: map[string][]byte{}, workspace: validationID(2), origin: ValidationOrigin{AgentID: fid("a1"), ExecutionSessionID: fid("b1"), ContextID: fid("d2")}}
	origin := Origin{s.origin.AgentID, s.origin.ExecutionSessionID, s.origin.ContextID}
	for _, c := range privateInputs()[:2] {
		s.fixed(c.drafts...)
	}
	for _, text := range []string{scopedInstructions, ""} {
		digest := validationFixtureDigest(text)
		s.files["objects/agents/Ada-a1/core/objects/"+digest.String()] = []byte(text)
		for _, context := range []uuid.UUID{fid("d1"), fid("d2")} {
			s.files["objects/agents/Ada-a1/contexts/"+context.String()+"/core/objects/"+digest.String()] = []byte(text)
		}
	}
	s.checks, s.environment, _ = validationConfigFixture()
	s.checks.WorkspaceID, s.environment.WorkspaceID = s.workspace, s.workspace
	mod := []byte("module example.test/unit\n\ngo 1.27\n")
	test := []byte("package unit\n\nimport \"testing\"\n\nfunc TestUnit(t *testing.T) {}\n")
	s.checks.Checks[0].DefiningFiles = []ValidationFile{{"go.mod", "100644", int64(len(mod)), s.body(mod)}, {"unit_test.go", "100644", int64(len(test)), s.body(test)}}
	s.checks.Checks[0].Canary.TemplateSHA256 = s.body([]byte("go-fail-v1 testing-error-v1 fixture template\n"))
	s.environment.Environments[0].LockFiles = s.checks.Checks[0].DefiningFiles[:1]
	tool := []byte("synthetic executable bytes\n")
	s.environment.Environments[0].ExecutableSHA256 = s.body(tool)
	s.environment.Environments[0].ToolchainManifestSHA256 = s.body(mustEncode(FileManifest{FileManifestFormat, 1, []ValidationFile{{"bin/go.exe", "100755", int64(len(tool)), s.body(tool)}}}))
	s.environment.Environments[0].DependencyManifestSHA256 = s.body(mustEncode(FileManifest{FileManifestFormat, 1, []ValidationFile{}}))
	s.checkPolicy, s.environmentPolicy = s.body(mustEncode(s.checks)), s.body(mustEncode(s.environment))
	s.capture = s.body(scopedCaptureFixture())
	s.law = s.body([]byte("synthetic immutable field law fixture\n"))
	s.policy = s.body([]byte(`{"format":"dwarf-harness/validation-policy","schema_version":1,"flake_rate_prior":{"numerator":1,"denominator":20},"failure_repair_confidence":{"numerator":99,"denominator":100},"quarantine_threshold":{"numerator":1,"denominator":2}}`))
	s.fixed(
		Draft{Type: TypeWorkspaceRegistered, TypeVersion: 1, Actor: ActorOwner, Payload: mustEncode(WorkspaceRegistered{s.workspace, "C:/fixture/promotion-repo/.git", "sha1"})},
		Draft{Type: TypeCaptureInputsPinned, TypeVersion: 1, Actor: ActorOwner, BodyRefs: []Digest{s.capture}, Payload: mustEncode(CaptureInputsPinned{s.workspace, 1, s.capture, promotionID(1)})},
		Draft{Type: TypeBodyPin, TypeVersion: 1, Actor: ActorOwner, BodyRefs: []Digest{s.capture}, Payload: mustEncode(BodyPin{promotionID(1)})},
	)
	approval := PolicyActivationRequested{RequestID: promotionID(2), OwnerApprovalID: promotionID(3), FieldLawSHA256: s.law, ValidationPolicyHash: s.policy, WorkspacePolicies: []WorkspacePolicy{{s.workspace, s.checkPolicy, s.environmentPolicy}}, AffectedWorkspaceIDs: []uuid.UUID{s.workspace}, Schedule: ScheduleImmediate, AdmissionUTCNS: 1793000800000000000, NotBeforeUTCNS: 1793000800000000000, PinID: promotionID(4)}
	refs := sortedDigests(s.law, s.policy, s.checkPolicy, s.environmentPolicy)
	approvalSeq := s.fixed(
		Draft{Type: TypePolicyActivationRequested, TypeVersion: 1, Actor: ActorOwner, BodyRefs: refs, Payload: mustEncode(approval)},
		Draft{Type: TypeBodyPin, TypeVersion: 1, Actor: ActorOwner, BodyRefs: refs, Payload: mustEncode(BodyPin{approval.PinID})},
	)
	s.add(1, func(g *goldenLog) []Draft {
		return []Draft{{Type: TypePolicyActivationHoldChanged, TypeVersion: 1, Actor: ActorCore, Payload: mustEncode(PolicyActivationHoldChanged{RequestID: approval.RequestID, ActivationRequestRecordHash: g.hash(approvalSeq), Hold: HoldDue, ObservedUTCNS: approval.AdmissionUTCNS})}}
	})
	s.activation = s.add(1, func(g *goldenLog) []Draft {
		return []Draft{{Type: TypePolicyActivated, TypeVersion: 1, Actor: ActorCore, BodyRefs: refs, Payload: mustEncode(PolicyActivated{ActivationID: approval.RequestID, Epoch: 1, FieldLawSHA256: s.law, ValidationPolicyHash: s.policy, WorkspacePolicies: approval.WorkspacePolicies, OwnerApprovalID: approval.OwnerApprovalID, ActivationRequestRecordHash: g.hash(approvalSeq), NotBeforeUTCNS: approval.NotBeforeUTCNS, EffectiveUTCNS: approval.NotBeforeUTCNS})}}
	})
	b0, t0, d1, t1 := strings.Repeat("a1", 20), strings.Repeat("b2", 20), strings.Repeat("c3", 20), strings.Repeat("d4", 20)
	d2, t2 := strings.Repeat("e5", 20), strings.Repeat("f6", 20)
	scratch := promotionID(10)
	workspaceDraft := func(typ string, actor Actor, p payload, refs ...Digest) Draft {
		return Draft{Type: typ, TypeVersion: 1, Actor: actor, ContextID: origin.ContextID, BodyRefs: refs, Payload: mustEncode(p)}
	}
	s.fixed(workspaceDraft(TypeScratchCreated, ActorCore, ScratchCreated{ScratchID: scratch, WorkspaceID: s.workspace, ContextID: origin.ContextID, Dir: "20202020", Branch: "refs/heads/dwarf-harness/20202020", BaseCommit: b0, AnchorTree: t0}))
	check, environment := s.checks.Checks[0], s.environment.Environments[0]
	checkBytes, err := check.CheckPreimage()
	if err != nil {
		return nil, nil, err
	}
	environmentBytes, err := environment.EnvironmentPreimage()
	if err != nil {
		return nil, nil, err
	}
	inventoryBytes, err := check.InventoryPreimage()
	if err != nil {
		return nil, nil, err
	}
	definition := ValidationCheckDefined{promotionID(20), s.workspace, check.CheckID, Digest(sha256.Sum256(checkBytes)), s.checkPolicy, s.environmentPolicy, Digest(sha256.Sum256(environmentBytes)), Digest(sha256.Sum256(inventoryBytes)), check.DefiningFiles, ValidationLineage{OriginKind: "owner_policy"}, promotionID(21)}
	s.group(2, func(*goldenLog) (ValidationSubmission, []Draft) {
		refs, err := ValidationBodyRefs(definition, &check, &environment)
		if err != nil {
			panic(err)
		}
		d := validationFixtureDraft(TypeValidationCheckDefined, definition)
		d.BodyRefs = refs
		return s.submission("define", "core", 0, ValidationDefineArguments(definition)), []Draft{d, validationFixturePin(definition.PinID, refs)}
	})
	manifest := s.body([]byte("synthetic promotion capture manifest\n"))
	admit := func(n, lineage int, checkpoint int64, head, restart uuid.UUID, baseline, sealed string, bound bool) (PromotionAdmitted, uint64) {
		id := promotionID(100 + n)
		args := LauncherPromotionRequest{s.workspace, head, restart}
		sub := PromotionSubmission{Schema: PromotionSubmissionSchema, Actor: "owner", Origin: origin, Operation: "promotion.request", Arguments: args}
		if bound {
			target := LauncherTarget{Kind: "context", ID: origin.ContextID, Revision: 1}
			sub.Expected = &target
			meaning := LauncherMeaning{Version: LauncherMeaningVersion, Origin: origin, CommandID: id, Operation: sub.Operation, Expected: target, Arguments: args}
			digest, err := meaning.Digest()
			if err != nil {
				panic(err)
			}
			uid := int64(1000)
			binding := LauncherCommandBound{RequestID: id, Principal: LauncherPrincipal{Kind: "unix_uid", UID: &uid}, Origin: origin, Operation: sub.Operation, Target: target, RequestSHA256: digest}
			bindingSub := LauncherSubmission{Schema: LauncherSubmissionSchema, Actor: "owner", Origin: origin, Operation: "launcher.bind", RequestID: id, RequestSHA256: digest, Arguments: binding.arguments()}
			bindingDigest := Digest(sha256.Sum256(mustEncode(bindingSub)))
			command := promotionID(900 + n)
			first := s.sequence + 1
			drafts := []Draft{{Type: TypeCommand, TypeVersion: 1, Payload: mustEncode(Command{command, bindingDigest})}, {Type: TypeLauncherCommandBound, TypeVersion: 1, Payload: mustEncode(binding)}, {Type: TypeLauncherCommandReceipt, TypeVersion: 1, Payload: mustEncode(LauncherCommandReceipt{command, bindingDigest, bindingSub, "recorded", int64(first + 1)})}}
			for i := range drafts {
				drafts[i].Actor, drafts[i].AgentID, drafts[i].ExecutionSessionID, drafts[i].ContextID, drafts[i].OperationID = ActorOwner, origin.AgentID, origin.SessionID, origin.ContextID, command
			}
			s.fixed(drafts...)
		}
		a := PromotionAdmitted{RequestID: id, WorkspaceID: s.workspace, ScratchID: scratch, ContextID: origin.ContextID, LineageID: promotionID(lineage), Checkpoint: checkpoint, ParentRequestID: head, RestartFrom: restart, ScratchBase: b0, BaselineTree: baseline, DeltaBaseTree: baseline, CaptureID: promotionID(300 + n), SealedTree: sealed, ManifestSHA256: manifest, InputsRevision: 1, CaptureInputsSHA256: s.capture, PinID: promotionID(400 + n)}
		digest := Digest(sha256.Sum256(mustEncode(sub)))
		first := s.sequence + 1
		receipt := PromotionReceipt{id, digest, sub, "admitted", id, int64(first + 1)}
		commandDraft := Draft{Type: TypeCommand, TypeVersion: 1, Actor: ActorOwner, AgentID: origin.AgentID, ExecutionSessionID: origin.SessionID, ContextID: origin.ContextID, OperationID: id, Payload: mustEncode(Command{id, digest})}
		receiptDraft := commandDraft
		receiptDraft.Type, receiptDraft.Payload = TypePromotionReceipt, mustEncode(receipt)
		s.fixed(commandDraft, workspaceDraft(TypePromotionAdmitted, ActorOwner, a, manifest), workspaceDraft(TypeBodyPin, ActorOwner, BodyPin{a.PinID}, manifest), receiptDraft)
		return a, first + 1
	}
	generation := func(n int, a PromotionAdmitted, predecessor, tree, commit, derived string, witness uint64) (GenerationDerived, uint64) {
		g := GenerationDerived{GenerationID: promotionID(500 + n), RequestID: a.RequestID, PredecessorCommit: predecessor, PredecessorTree: tree, InputsRevision: 1, IntegrationRules: "integration-rules/1", Outcome: GenerationClean, DerivedCommit: commit, DerivedTree: derived, PredecessorWitnessSeq: int64(witness)}
		return g, s.fixed(workspaceDraft(TypeGenerationDerived, ActorCore, g))
	}
	// Every run has the complete required set, one start/finish/evidence per check.
	run := func(n int, a PromotionAdmitted, admission uint64, generation GenerationDerived, generationSeq uint64, outcome string) (uuid.UUID, uint64) {
		id, attempt, runID, pin := promotionID(600+n), promotionID(700+n), promotionID(800+n), promotionID(1000+n)
		var requested ValidationRequested
		var queued ValidationAttemptQueued
		var started ValidationAttemptStarted
		s.group(3, func(g *goldenLog) (ValidationSubmission, []Draft) {
			subject := ValidationSubject{Kind: "generation", WorkspaceID: s.workspace, ObjectFormat: "sha1", SourceSequence: int64(admission), SourceRecordHash: g.hash(admission), Commit: generation.DerivedCommit, Tree: generation.DerivedTree, CaptureInputsRevision: 1, CaptureInputsSHA256: s.capture, SourceManifestSHA256: manifest, RequestID: a.RequestID, CaptureID: a.CaptureID, SubmissionTree: a.SealedTree, SubmissionBase: a.DeltaBaseTree, GenerationID: generation.GenerationID, GenerationSequence: int64(generationSeq), GenerationHash: g.hash(generationSeq), PredecessorCommit: generation.PredecessorCommit, PredecessorTree: generation.PredecessorTree, IntegrationRules: generation.IntegrationRules, PredecessorWitnessSeq: generation.PredecessorWitnessSeq}
			requested = ValidationRequested{ValidationID: id, Origin: s.origin, Trigger: ValidationTrigger{Kind: "promotion", SourceSequence: int64(admission), SourceRecordHash: g.hash(admission)}, Subject: subject, ActivationRecordHash: g.hash(s.activation), Epoch: 1, FieldLawSHA256: s.law, ValidationPolicyHash: s.policy, CheckPolicyHash: s.checkPolicy, EnvironmentPolicyHash: s.environmentPolicy, RequiredChecks: []ValidationRequiredCheck{{check.CheckID, definition.DefinitionID, definition.CheckSHA256, definition.EnvironmentSHA256, definition.InventorySHA256}}, CapacityProfileSHA256: validationFixtureDigest("promotion capacity profile")}
			auth := requested.AuthorizationDocument()
			requested.Authorization = ValidationAuthorization{auth.Principal, s.body(mustEncode(auth))}
			queued = ValidationAttemptQueued{ValidationID: id, AttemptID: attempt, RunID: runID, Ordinal: 1, Subject: subject, DefinitionID: definition.DefinitionID, CheckSHA256: definition.CheckSHA256, EnvironmentSHA256: definition.EnvironmentSHA256, InventorySHA256: definition.InventorySHA256, RunnerSHA256: validationFixtureDigest("runner/1"), AdapterSHA256: validationFixtureDigest("go-test-json/1 adapter")}
			binding := ValidationBinding{1, validationID(1), requested.Origin, requested.Trigger, subject, requested.ActivationRecordHash, requested.Epoch, requested.FieldLawSHA256, requested.ValidationPolicyHash, requested.CheckPolicyHash, requested.EnvironmentPolicyHash, queued.CheckSHA256, queued.EnvironmentSHA256, queued.InventorySHA256, queued.RunnerSHA256, queued.AdapterSHA256}
			queued.BindingSHA256 = Digest(sha256.Sum256(mustEncode(binding)))
			return s.submission("request", "core", 0, ValidationRequestArguments{requested, []ValidationAttemptQueued{queued}, pin}), []Draft{validationFixtureDraft(TypeValidationRequested, requested), validationFixtureDraft(TypeValidationAttemptQueued, queued), validationFixturePin(pin, []Digest{requested.Authorization.SourcePermissionsSHA256})}
		})
		s.group(1, func(*goldenLog) (ValidationSubmission, []Draft) {
			p := ValidationRequestChanged{id, 1, "running", "started", []ValidationClosedAttempt{}}
			return s.submission("advance", "core", 1, ValidationChangeArguments{id, "started"}), []Draft{validationFixtureDraft(TypeValidationRequestChanged, p)}
		})
		s.group(1, func(*goldenLog) (ValidationSubmission, []Draft) {
			canary := []byte("package unit\n\nimport \"testing\"\n\nfunc TestDwarfCanaryV1(t *testing.T) { t.Error(\"fixture canary\") }\n")
			started = ValidationAttemptStarted{id, attempt, runID, s.body(mustEncode(FileManifest{FileManifestFormat, 1, check.DefiningFiles})), s.body(mustEncode(FileManifest{FileManifestFormat, 1, []ValidationFile{{check.Canary.File, "100644", int64(len(canary)), Digest(sha256.Sum256(canary))}}})), Digest(sha256.Sum256(canary)), validationFixtureDigest(runID.String() + " nonce"), validationFixtureDigest(runID.String() + " environment")}
			return s.submission("launch", "core", 2, ValidationLaunchArguments(started)), []Draft{validationFixtureDraft(TypeValidationAttemptStarted, started)}
		})
		evidenceID := promotionID(1100 + n)
		s.group(2, func(*goldenLog) (ValidationSubmission, []Draft) {
			exit := int64(1)
			reason := "required_passed"
			if outcome == "failed" {
				reason = "required_failed"
			}
			finished := ValidationAttemptFinished{ValidationID: id, AttemptID: attempt, RunID: runID, Outcome: outcome, Reason: reason, Started: true, ExitKnown: true, ExitCode: &exit, RootExited: true, TreeClosed: true, IOJoined: true, ClosureProof: "live", Canary: ValidationCanaryResult{State: "expected_failed", TemplateSHA256: check.Canary.TemplateSHA256, CanarySHA256: started.CanarySHA256, NonceSHA256: started.NonceSHA256, ObservedPID: 42, MarkerSHA256: validationFixtureDigest(runID.String() + " marker")}, RequiredResults: []ValidationRequiredResult{{"example.test/unit", "TestUnit", outcome}}, Artifacts: []ValidationArtifact{}, InputIntegrity: "verified", RootPID: 42, ProcessRunID: validationFixtureProcessID(attempt)}
			for _, kind := range []string{"events", "integrity", "manifest", "overlay", "stderr", "stdout"} {
				data := []byte(kind + " " + attempt.String() + " " + outcome + "\n")
				if kind == "manifest" {
					data = s.files["bodies/"+started.MaterializedManifestSHA256.String()]
				}
				if kind == "overlay" {
					data = s.files["bodies/"+started.OverlaySHA256.String()]
				}
				finished.Artifacts = append(finished.Artifacts, ValidationArtifact{kind, s.body(data), int64(len(data)), true})
			}
			comparison := ValidationComparison{1, queued.Subject, queued.CheckSHA256, queued.EnvironmentSHA256, queued.InventorySHA256, requested.FieldLawSHA256, requested.ValidationPolicyHash, queued.RunnerSHA256, queued.AdapterSHA256}
			evidence := ValidationEvidence{EvidenceID: evidenceID, ValidationID: id, Subject: queued.Subject, DefinitionID: definition.DefinitionID, CheckSHA256: definition.CheckSHA256, EnvironmentSHA256: definition.EnvironmentSHA256, ComparisonSHA256: Digest(sha256.Sum256(mustEncode(comparison))), BindingSHA256: queued.BindingSHA256, AttemptIDs: []uuid.UUID{attempt}, Summary: outcome, FailureGrade: "none", RequiredCount: 2, Prior: ValidationRational{1, 20}, Confidence: ValidationRational{99, 100}}
			if outcome == "passed" {
				evidence.PassCount = 1
			} else {
				evidence.FailureCount = 1
			}
			return s.submission("finish", "core", 2, ValidationFinishArguments{AttemptFinished: finished, Evidence: evidence}), []Draft{validationFixtureDraft(TypeValidationAttemptFinished, finished), validationFixtureDraft(TypeValidationEvidence, evidence)}
		})
		first := s.group(2, func(*goldenLog) (ValidationSubmission, []Draft) {
			args := ValidationEndArguments{id, "finished", "completed", []uuid.UUID{evidenceID}, []string{}}
			ended := ValidationRequestEnded{id, 2, args.Outcome, args.Reason, args.EvidenceIDs, args.NotLaunchedCheckIDs}
			return s.submission("end", "core", 2, args), []Draft{validationFixtureDraft(TypeValidationRequestEnded, ended), {Type: TypeBodyUnpin, TypeVersion: 1, Actor: ActorCore, Payload: mustEncode(BodyUnpin{pin})}}
		})
		return id, first + 1
	}
	first, firstSeq := admit(1, 201, 1, uuid.UUID{}, uuid.UUID{}, t0, t1, true)
	firstGen, firstGenSeq := generation(1, first, b0, t0, d1, t1, 0)
	validation, ended := run(1, first, firstSeq, firstGen, firstGenSeq, "passed")
	intentID := promotionID(1201)
	s.add(1, func(g *goldenLog) []Draft {
		return []Draft{workspaceDraft(TypeFinalizationIntended, ActorCore, FinalizationIntended{IntentID: intentID, RequestID: first.RequestID, GenerationID: firstGen.GenerationID, PredecessorCommit: b0, PredecessorTree: t0, TargetCommit: d1, TargetTree: t1, FinalizationRules: "finalization-rules/1", ActivationRecordHash: g.hash(s.activation), ValidationWitness: &PromotionValidationWitness{validation, int64(ended), g.hash(ended)}})}
	})
	acceptance := s.fixed(workspaceDraft(TypePromotionAccepted, ActorCore, PromotionAccepted{IntentID: intentID, RequestID: first.RequestID, GenerationID: firstGen.GenerationID, PredecessorCommit: b0, PredecessorTree: t0, AcceptedCommit: d1, AcceptedTree: t1, ChangedPaths: []string{"unit_test.go"}}), workspaceDraft(TypeBodyUnpin, ActorCore, BodyUnpin{first.PinID}))
	second, secondSeq := admit(2, 201, 2, first.RequestID, uuid.UUID{}, t1, t2, false)
	secondGen, secondGenSeq := generation(2, second, d1, t1, d2, t2, acceptance)
	dependent, _ := admit(3, 201, 3, second.RequestID, uuid.UUID{}, t2, strings.Repeat("17", 20), false)
	failedValidation, _ := run(2, second, secondSeq, secondGen, secondGenSeq, "failed")
	s.fixed(workspaceDraft(TypePromotionFailed, ActorCore, PromotionFailed{RequestID: second.RequestID, Outcome: FailedValidationFailed, GenerationID: secondGen.GenerationID, Reason: "required_check_failed", ValidationID: failedValidation}), workspaceDraft(TypePromotionFailed, ActorCore, PromotionFailed{RequestID: dependent.RequestID, Outcome: FailedDependencyFailed, FailedRequestID: second.RequestID}), workspaceDraft(TypeBodyUnpin, ActorCore, BodyUnpin{second.PinID}), workspaceDraft(TypeBodyUnpin, ActorCore, BodyUnpin{dependent.PinID}))
	unavailable, _ := admit(4, 204, 1, uuid.UUID{}, dependent.RequestID, t1, t2, true)
	s.fixed(workspaceDraft(TypePromotionFailed, ActorCore, PromotionFailed{RequestID: unavailable.RequestID, Outcome: FailedValidationUnavailable, Reason: "evidence_unavailable"}), workspaceDraft(TypeBodyUnpin, ActorCore, BodyUnpin{unavailable.PinID}))
	cancelled, _ := admit(5, 205, 1, uuid.UUID{}, unavailable.RequestID, t1, t2, false)
	s.fixed(workspaceDraft(TypePromotionFailed, ActorOwner, PromotionFailed{RequestID: cancelled.RequestID, Outcome: FailedCancelled}), workspaceDraft(TypeBodyUnpin, ActorCore, BodyUnpin{cancelled.PinID}))
	unchanged, _ := admit(6, 206, 1, uuid.UUID{}, cancelled.RequestID, t1, t1, false)
	unchangedGen, _ := generation(6, unchanged, d1, t1, d1, t1, acceptance)
	s.fixed(workspaceDraft(TypePromotionNoChange, ActorCore, PromotionNoChange{RequestID: unchanged.RequestID, GenerationID: unchangedGen.GenerationID, PredecessorWitnessSeq: int64(acceptance), PredecessorCommit: d1, PredecessorTree: t1}), workspaceDraft(TypeBodyUnpin, ActorCore, BodyUnpin{unchanged.PinID}))
	consume := Consumption{}
	for tv := range Defined().set {
		consume[tv.Type] = append(consume[tv.Type], tv.Version)
	}
	g, err := buildLog(promotionReceiptDir+"/log", validationID(1), consume, s.inputs)
	if err != nil {
		return nil, nil, err
	}
	for name, data := range g.files {
		s.files["log/"+name] = data
	}
	return g, s.files, nil
}

func decodePromotionFixture(typ string, data json.RawMessage) (payload, error) {
	switch typ {
	case TypePromotionReceipt:
		return DecodePromotionReceipt(data)
	case TypeLauncherCommandBound:
		return DecodeLauncherCommandBound(data)
	case TypeLauncherCommandReceipt:
		return DecodeLauncherCommandReceipt(data)
	case TypeCommand, TypeBodyPin, TypeBodyUnpin:
		return decodeF0(typ, data)
	case TypeRuntimeAgentRegistered, TypeRuntimeContextCreated, TypePrivateRevision, TypeRuntimeCommandReceipt:
		return decodeF3_10(typ, data)
	case TypeWorkspaceRegistered, TypeCaptureInputsPinned, TypeScratchCreated:
		return decodeF2_05(typ, data)
	case TypePromotionAdmitted, TypeGenerationDerived, TypePromotionFailed:
		return decodeF2_06(typ, data)
	case TypeFinalizationIntended, TypePromotionAccepted, TypePromotionNoChange:
		return decodeF2_08(typ, data)
	case TypePolicyActivationRequested, TypePolicyActivationHoldChanged, TypePolicyActivated:
		return decodeF2_09(typ, data)
	default:
		return decodeValidationFixture(typ, data)
	}
}

func TestGoldenF2_20(t *testing.T) {
	g, files, err := promotionReceiptInputs()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		for name, data := range files {
			path := filepath.Join(promotionReceiptDir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		data, err := os.ReadFile(filepath.Join(promotionReceiptDir, filepath.FromSlash(name)))
		if err != nil || !bytes.Equal(data, files[name]) {
			t.Fatalf("fixture %s differs: %v", name, err)
		}
		if bytes.Contains(data, []byte{'\r'}) {
			t.Fatalf("CR in %s", name)
		}
		t.Logf("%s SHA-256=%x", name, sha256.Sum256(data))
	}
	if err := filepath.WalkDir(promotionReceiptDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(promotionReceiptDir, path)
		if err != nil {
			return err
		}
		if _, exists := files[filepath.ToSlash(name)]; !exists {
			return fmt.Errorf("unexpected fixture %s", name)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	commits, cursor, err := readAll(g.dir, ReadOptions{Colony: g.colony, Through: ToEnd, Consume: g.consume})
	if err != nil {
		t.Fatal(err)
	}
	records := map[uint64]Record{}
	bindings := map[uuid.UUID]LauncherCommandBound{}
	sequences := map[string][]uint64{}
	requests := map[uuid.UUID]ValidationRequested{}
	queued := map[uuid.UUID]ValidationAttemptQueued{}
	started := map[uuid.UUID]bool{}
	finished := map[uuid.UUID]ValidationAttemptFinished{}
	for _, commit := range commits {
		checkPromotionSetupGroup(t, commit)
		for _, record := range commit.Records {
			records[record.Seq] = record
			sequences[record.Type] = append(sequences[record.Type], record.Seq)
			p, err := decodePromotionFixture(record.Type, record.Payload)
			if err != nil {
				t.Fatalf("seq %d: %v", record.Seq, err)
			}
			encoded, err := p.Encode()
			if err != nil || !bytes.Equal(encoded, record.Payload) {
				t.Fatalf("seq %d does not round-trip: %v", record.Seq, err)
			}
			for _, digest := range record.BodyRefs {
				body, exists := files["bodies/"+digest.String()]
				if !exists || Digest(sha256.Sum256(body)) != digest {
					t.Fatalf("seq %d references a missing or corrupt body", record.Seq)
				}
			}
			switch p := p.(type) {
			case ValidationRequested:
				requests[p.ValidationID] = p
			case ValidationAttemptQueued:
				queued[p.AttemptID] = p
			case ValidationAttemptStarted:
				started[p.AttemptID] = true
			case ValidationAttemptFinished:
				finished[p.AttemptID] = p
			}
			if bound, ok := p.(LauncherCommandBound); ok {
				bindings[bound.RequestID] = bound
			}
			if intent, ok := p.(FinalizationIntended); ok {
				w := intent.ValidationWitness
				if w == nil {
					t.Fatal("native intent has no witness")
				}
				r := records[uint64(w.EndedSequence)]
				ending, err := DecodeValidationRequestEnded(r.Payload)
				if err != nil || r.Type != TypeValidationRequestEnded || ending.ValidationID != w.ValidationID || ending.Outcome != "finished" || w.EndedHash != g.hash(r.Seq) || len(ending.NotLaunchedCheckIDs) != 0 {
					t.Fatalf("witness does not name a finished run: %+v %v", w, err)
				}
				request := requests[w.ValidationID]
				source := records[uint64(request.Trigger.SourceSequence)]
				admission, admissionErr := DecodePromotionAdmitted(source.Payload)
				generationRecord := records[uint64(request.Subject.GenerationSequence)]
				generation, generationErr := DecodeGenerationDerived(generationRecord.Payload)
				if admissionErr != nil || generationErr != nil || request.Trigger.Kind != "promotion" ||
					request.Trigger.SourceRecordHash != g.hash(source.Seq) || admission.RequestID != intent.RequestID ||
					request.Origin.ContextID != admission.ContextID || request.IncidentID != (uuid.UUID{}) || request.ReproductionPlan != nil ||
					request.ActivationRecordHash != intent.ActivationRecordHash || generation.GenerationID != intent.GenerationID ||
					request.Subject.GenerationID != generation.GenerationID || request.Subject.GenerationHash != g.hash(generationRecord.Seq) ||
					request.Subject.Commit != intent.TargetCommit || request.Subject.Tree != intent.TargetTree ||
					len(ending.EvidenceIDs) != len(request.RequiredChecks) {
					t.Fatal("witness run is not bound to the intended promotion generation")
				}
				for i, id := range ending.EvidenceIDs {
					found := false
					for _, prior := range records {
						if prior.Type != TypeValidationEvidence {
							continue
						}
						e, err := DecodeValidationEvidence(prior.Payload)
						if err != nil {
							t.Fatal(err)
						}
						if e.EvidenceID == id {
							found = e.ValidationID == w.ValidationID && e.Summary == "passed" && e.PassCount > 0 && e.FailureCount == 0 && prior.Seq < r.Seq
							if len(e.AttemptIDs) != 1 || e.Subject != request.Subject {
								t.Fatal("passing evidence does not cover the requested subject")
							}
							attempt := queued[e.AttemptIDs[0]]
							finish := finished[attempt.AttemptID]
							if !started[attempt.AttemptID] || finish.Outcome != "passed" || finish.ValidationID != w.ValidationID ||
								attempt.Ordinal != int64(i+1) || attempt.ValidationID != w.ValidationID ||
								attempt.Subject != request.Subject || attempt.CheckSHA256 != request.RequiredChecks[i].CheckSHA256 ||
								e.BindingSHA256 != attempt.BindingSHA256 {
								t.Fatal("witness run lacks an ordered complete passing attempt")
							}
						}
					}
					if !found {
						t.Fatal("witness ending lacks passing evidence")
					}
				}
			}
		}
		last := commit.Records[len(commit.Records)-1]
		if last.Type != TypePromotionReceipt && last.Type != TypeLauncherCommandReceipt {
			continue
		}
		command, err := DecodeCommand(commit.Records[0].Payload)
		if err != nil {
			t.Fatal(err)
		}
		var submission json.RawMessage
		var digest Digest
		var origin Origin
		var commandID uuid.UUID
		if last.Type == TypePromotionReceipt {
			r, err := DecodePromotionReceipt(last.Payload)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{TypeCommand, TypePromotionAdmitted, TypeBodyPin, TypePromotionReceipt}
			if len(commit.Records) != len(want) {
				t.Fatal("native group length")
			}
			for i, typ := range want {
				if commit.Records[i].Type != typ {
					t.Fatal("native group order")
				}
			}
			a, err := DecodePromotionAdmitted(commit.Records[1].Payload)
			if err != nil || a.RequestID != r.CommandID || a.ContextID != r.Submission.Origin.ContextID || r.EffectSequence != int64(commit.First+1) || a.WorkspaceID != r.Submission.Arguments.WorkspaceID || a.ParentRequestID != r.Submission.Arguments.Head || a.RestartFrom != r.Submission.Arguments.RestartFrom {
				t.Fatalf("native admission identity: %v", err)
			}
			pin, err := DecodeBodyPin(commit.Records[2].Payload)
			if err != nil || pin.PinID != a.PinID {
				t.Fatalf("native admission pin: %v", err)
			}
			for _, effect := range commit.Records[1:3] {
				if effect.Actor != ActorOwner || effect.ContextID != a.ContextID || !slices.Equal(effect.BodyRefs, []Digest{a.ManifestSHA256}) || effect.TurnID != (uuid.UUID{}) || effect.AgentID != (uuid.UUID{}) || effect.ExecutionSessionID != (uuid.UUID{}) || effect.OperationID != (uuid.UUID{}) || effect.MeasurementPath != "" {
					t.Fatal("F2 admission envelope")
				}
			}
			if binding, exists := bindings[r.RequestID]; exists {
				if r.Submission.Expected == nil || *r.Submission.Expected != binding.Target {
					t.Fatal("expected differs from binding target")
				}
				meaning := LauncherMeaning{Version: LauncherMeaningVersion, Origin: r.Submission.Origin, CommandID: r.CommandID, Operation: r.Submission.Operation, Expected: *r.Submission.Expected, Arguments: r.Submission.Arguments}
				got, err := meaning.Digest()
				if err != nil || got != binding.RequestSHA256 {
					t.Fatalf("bound native meaning differs: %v", err)
				}
			}
			submission, digest, origin, commandID = mustEncode(r.Submission), r.SubmissionSHA256, r.Submission.Origin, r.CommandID
		} else {
			r, err := DecodeLauncherCommandReceipt(last.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if len(commit.Records) != 3 || commit.Records[0].Type != TypeCommand || commit.Records[1].Type != TypeLauncherCommandBound || r.EffectSequence != int64(commit.First+1) {
				t.Fatal("launcher group order or effect")
			}
			submission, digest, origin, commandID = mustEncode(r.Submission), r.SubmissionSHA256, r.Submission.Origin, r.CommandID
		}
		if command.CommandID != commandID || command.SubmissionSHA256 != digest || Digest(sha256.Sum256(submission)) != digest {
			t.Fatal("group command digest")
		}
		for i, record := range commit.Records {
			if last.Type == TypePromotionReceipt && i != 0 && i != len(commit.Records)-1 {
				continue
			}
			if record.Actor != ActorOwner || record.AgentID != origin.AgentID || record.ExecutionSessionID != origin.SessionID || record.ContextID != origin.ContextID || record.OperationID != commandID || record.TurnID != (uuid.UUID{}) || len(record.BodyRefs) != 0 || record.MeasurementPath != "" {
				t.Fatal("command group envelope")
			}
		}
	}
	for typ, want := range map[string][]uint64{
		TypePromotionReceipt:     {29, 56, 61, 91, 97, 103},
		TypeLauncherCommandBound: {24, 86},
		TypeFinalizationIntended: {50},
		TypePromotionAccepted:    {51},
		TypePromotionFailed:      {81, 82, 92, 98},
		TypePromotionNoChange:    {105},
	} {
		if !slices.Equal(sequences[typ], want) {
			t.Fatalf("missing golden scenario for %s: got %v want %v", typ, sequences[typ], want)
		}
	}
	for _, typ := range slices.Sorted(maps.Keys(sequences)) {
		t.Logf("SEQUENCES %s %v", typ, sequences[typ])
	}
	t.Logf("Defined=%d commits=%d records=%d", len(Defined().set), len(commits), cursor)
}

// Check the earlier-family groups that make the new admission and proof usable.
// Native and launcher groups are checked with their cross-family joins above.
func checkPromotionSetupGroup(t *testing.T, c Commit) {
	t.Helper()
	first, last := c.Records[0], c.Records[len(c.Records)-1]
	if last.Type == TypePromotionReceipt || last.Type == TypeLauncherCommandReceipt {
		return
	}
	var want []string
	var origin Origin
	var commandID uuid.UUID
	actor := ActorCore
	switch last.Type {
	case TypeRuntimeCommandReceipt:
		want = []string{TypeCommand, TypeRuntimeContextCreated, TypePrivateRevision, TypeRuntimeCommandReceipt}
		context := fid("d2")
		if c.First == 1 {
			want = []string{TypeCommand, TypeRuntimeAgentRegistered, TypeRuntimeContextCreated, TypePrivateRevision, TypePrivateRevision, TypeRuntimeCommandReceipt}
			context = fid("d1")
		}
		origin, actor = Origin{fid("a1"), fid("b1"), context}, ActorOwner
		command, err := DecodeCommand(first.Payload)
		if err != nil {
			t.Fatal(err)
		}
		commandID = command.CommandID
		receipt, err := DecodeRuntimeCommandReceipt(last.Payload)
		if err != nil || receipt.CommandID != commandID || receipt.SubmissionSHA256 != command.SubmissionSHA256 {
			t.Fatal("setup receipt identity")
		}
	case TypeValidationReceipt:
		receipt, err := DecodeValidationReceipt(last.Payload)
		if err != nil {
			t.Fatal(err)
		}
		effects := map[string][]string{
			"validation.define":  {TypeValidationCheckDefined, TypeBodyPin},
			"validation.request": {TypeValidationRequested, TypeValidationAttemptQueued, TypeBodyPin},
			"validation.advance": {TypeValidationRequestChanged},
			"validation.launch":  {TypeValidationAttemptStarted},
			"validation.finish":  {TypeValidationAttemptFinished, TypeValidationEvidence},
			"validation.end":     {TypeValidationRequestEnded, TypeBodyUnpin},
		}[receipt.Operation]
		if effects == nil {
			t.Fatal("unexpected validation scenario")
		}
		want = append(append([]string{TypeCommand}, effects...), TypeValidationReceipt)
		origin = receipt.Submission.Origin
		command, err := DecodeCommand(first.Payload)
		if err != nil || command.CommandID != receipt.CommandID || command.SubmissionSHA256 != receipt.SubmissionSHA256 ||
			receipt.SubmissionSHA256 != Digest(sha256.Sum256(mustEncode(receipt.Submission))) || receipt.EffectSequence != int64(c.First+1) {
			t.Fatal("validation command, receipt or effect differs")
		}
		commandID = command.CommandID
	default:
		want = []string{first.Type}
		switch first.Type {
		case TypeWorkspaceRegistered:
			want = []string{TypeWorkspaceRegistered, TypeCaptureInputsPinned, TypeBodyPin}
			actor = ActorOwner
		case TypePolicyActivationRequested:
			want = []string{TypePolicyActivationRequested, TypeBodyPin}
			actor = ActorOwner
		case TypePolicyActivationHoldChanged, TypePolicyActivated:
		case TypeScratchCreated, TypeGenerationDerived, TypeFinalizationIntended:
			origin.ContextID = fid("d2")
		case TypePromotionAccepted, TypePromotionNoChange, TypePromotionFailed:
			origin.ContextID = fid("d2")
			want = append(want, TypeBodyUnpin)
			if first.Type == TypePromotionFailed {
				failure, err := DecodePromotionFailed(first.Payload)
				if err != nil {
					t.Fatal(err)
				}
				if failure.Outcome == FailedValidationFailed {
					want = []string{TypePromotionFailed, TypePromotionFailed, TypeBodyUnpin, TypeBodyUnpin}
				}
			}
		default:
			t.Fatalf("unexpected setup group at %d", c.First)
		}
	}
	if len(c.Records) != len(want) {
		t.Fatalf("group length at %d", c.First)
	}
	for i, record := range c.Records {
		wantActor := actor
		if record.Type == TypePrivateRevision {
			wantActor = ActorCore
		}
		if record.Type == TypePromotionFailed {
			failure, err := DecodePromotionFailed(record.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if failure.Outcome == FailedCancelled {
				wantActor = ActorOwner
			}
		}
		if record.Type != want[i] || record.Actor != wantActor || record.AgentID != origin.AgentID ||
			record.ExecutionSessionID != origin.SessionID || record.ContextID != origin.ContextID || record.OperationID != commandID ||
			record.TurnID != (uuid.UUID{}) || record.MeasurementPath != "" {
			t.Fatalf("group order or envelope at %d", record.Seq)
		}
	}
}

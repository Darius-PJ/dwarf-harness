package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

type promotionGateFixture struct {
	*serviceFixture
	request    Request
	generation ledger.GenerationDerived
	subject    ledger.ValidationSubject
	checks     ledger.WorkspaceChecks
	active     ActivePolicy
	approval   ActivationRequest
}

func newPromotionGateFixture(t *testing.T, history gitFixture) *promotionGateFixture {
	t.Helper()
	f := &promotionGateFixture{serviceFixture: serviceFromHistory(t, history)}
	body := readTestFile(t, filepath.Join("..", "..", "..", "contract", "ledger", "testdata", "f4", "18", "workspace-checks.json"))
	var err error
	f.checks, _, err = ledger.LoadWorkspaceChecks(body)
	if err != nil {
		t.Fatal(err)
	}
	f.checks.WorkspaceID = f.w.ID
	body = encoded(t, f.checks)
	clock := &activationClock{ns: 100}
	f.approval = activationForWorkspace(t, f.serviceFixture, clock)
	old := f.approval.Target.WorkspacePolicies[0].CheckPolicyHash
	delete(f.approval.Artifacts, old)
	hash := ledger.Digest(sha256.Sum256(body))
	f.approval.Artifacts[hash] = body
	f.approval.Target.WorkspacePolicies[0].CheckPolicyHash = hash
	mustActivation(t, f.svc, f.approval)
	clock.set(1200, nil)
	if err := f.svc.advanceActivation(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.active, err = f.svc.ActivePolicy(context.Background(), ledger.ActorOwner)
	if err != nil {
		t.Fatal(err)
	}
	scratch := mustScratch(t, f.serviceFixture, uuid.NewV7())
	writeTestFile(t, filepath.Join(scratch.Dir, "native.txt"), []byte("native leader\n"))
	f.request = nativeRequest(f.serviceFixture, scratch)
	mustNativeAdmit(t, f.serviceFixture, f.request)
	prepared, err := f.svc.PreparePromotion(context.Background(), f.w.ID)
	if err != nil || prepared.State.RequestID != f.request.RequestID || prepared.Generation.Outcome != ledger.GenerationClean || prepared.NoChange {
		t.Fatalf("prepare native leader: %+v %v", prepared, err)
	}
	f.generation = prepared.Generation
	source, err := f.svc.ResolveValidationSubject(context.Background(), ValidationSelector{Kind: "generation", WorkspaceID: f.w.ID, ContextID: scratch.ContextID, RequestID: f.request.RequestID, GenerationID: f.generation.GenerationID})
	if err != nil {
		t.Fatal(err)
	}
	f.subject = source.Descriptor()
	return f
}

func promotionDigest(text string) ledger.Digest { return ledger.Digest(sha256.Sum256([]byte(text))) }

// These are durable F4 groups made by the frozen encoders, not a caller-supplied
// verdict or a validation engine mock. All effects carry the run's own origin.
func appendPromotionValidationGroup(t *testing.T, f *promotionGateFixture, validationID uuid.UUID, operation string, version int64, args any, effects []ledger.Draft) uint64 {
	t.Helper()
	origin := f.request.Native.Submission.Origin
	sub := ledger.ValidationSubmission{Schema: 10, Actor: "core", Origin: origin, Operation: "validation." + operation, ExpectedVersion: version, Arguments: args}
	if request, ok := args.(ledger.ValidationRequestArguments); ok && (request.Requested.Trigger.Kind == "explicit" || request.Requested.Trigger.Kind == "reproduction") {
		sub.Actor = "owner"
	}
	commandID := uuid.NewV7()
	digest := ledger.Digest(sha256.Sum256(encoded(t, sub)))
	first := f.store.Durable() + 1
	receiptVersion := version
	if operation == "request" || operation == "reproduce" {
		receiptVersion = 1
	}
	if operation == "advance" || operation == "end" {
		receiptVersion++
	}
	receipt := ledger.ValidationReceipt{CommandID: commandID, SubmissionSHA256: digest, Submission: sub, ValidationID: validationID, Operation: sub.Operation, Version: receiptVersion, EffectSequence: int64(first + 1)}
	drafts := []ledger.Draft{{Type: ledger.TypeCommand, Payload: encoded(t, ledger.Command{CommandID: commandID, SubmissionSHA256: digest})}}
	drafts = append(drafts, effects...)
	drafts = append(drafts, ledger.Draft{Type: ledger.TypeValidationReceipt, Payload: encoded(t, receipt)})
	for i := range drafts {
		drafts[i].TypeVersion, drafts[i].Actor = 1, ledger.ActorCore
		drafts[i].AgentID, drafts[i].ExecutionSessionID, drafts[i].ContextID, drafts[i].OperationID = origin.AgentID, origin.SessionID, origin.ContextID, commandID
	}
	drafts[0].Actor, drafts[len(drafts)-1].Actor = ledger.Actor(sub.Actor), ledger.Actor(sub.Actor)
	if _, err := f.store.SubmitAt(context.Background(), first-1, drafts[0], drafts[1:]); err != nil {
		t.Fatal(err)
	}
	return first + 1
}

type promotionRun struct {
	id        uuid.UUID
	requested uint64
	witness   ledger.PromotionValidationWitness
}

func appendPromotionRun(t *testing.T, f *promotionGateFixture, mode string) promotionRun {
	t.Helper()
	origin := f.request.Native.Submission.Origin
	r := ledger.ValidationRequested{ValidationID: uuid.NewV7(), Origin: ledger.ValidationOrigin{AgentID: origin.AgentID, ExecutionSessionID: origin.SessionID, ContextID: origin.ContextID}, Trigger: ledger.ValidationTrigger{Kind: "promotion", SourceSequence: f.subject.SourceSequence, SourceRecordHash: f.subject.SourceRecordHash}, Subject: f.subject, ActivationRecordHash: f.active.RecordHash, Epoch: int64(f.active.Epoch), FieldLawSHA256: f.active.Target.FieldLawSHA256, ValidationPolicyHash: f.active.Target.ValidationPolicyHash, CheckPolicyHash: f.active.Target.WorkspacePolicies[0].CheckPolicyHash, EnvironmentPolicyHash: f.active.Target.WorkspacePolicies[0].EnvironmentPolicyHash, CapacityProfileSHA256: promotionDigest("capacity")}
	if mode != "legacy" {
		r.Backend = ledger.ValidationSandboxBackend
	}
	checks := f.checks.Checks
	if mode == "missing_required" || mode == "reproduction" {
		checks = checks[:1]
	}
	for _, check := range checks {
		preimage, err := check.CheckPreimage()
		if err != nil {
			t.Fatal(err)
		}
		inventory, err := check.InventoryPreimage()
		if err != nil {
			t.Fatal(err)
		}
		r.RequiredChecks = append(r.RequiredChecks, ledger.ValidationRequiredCheck{CheckID: check.CheckID, DefinitionID: uuid.NewV7(), CheckSHA256: ledger.Digest(sha256.Sum256(preimage)), EnvironmentSHA256: promotionDigest(check.EnvironmentID), InventorySHA256: ledger.Digest(sha256.Sum256(inventory))})
	}
	operation := "request"
	if mode == "explicit" {
		r.Trigger = ledger.ValidationTrigger{Kind: "explicit"}
	}
	if mode == "reproduction" {
		operation = "reproduce"
		r.Trigger.Kind = "reproduction"
		r.IncidentID, r.IncidentVersion = uuid.NewV7(), 1
		r.ReproductionPlan = []ledger.ValidationReproductionPlan{{Subject: r.Subject, DefinitionID: r.RequiredChecks[0].DefinitionID, Executions: 1}}
	}
	if mode == "wrong_generation" {
		r.Subject.GenerationID = uuid.NewV7()
	}
	auth := r.AuthorizationDocument()
	authorization, _, err := f.store.PublishBody(context.Background(), bytes.NewReader(encoded(t, auth)))
	if err != nil {
		t.Fatal(err)
	}
	r.Authorization = ledger.ValidationAuthorization{Principal: auth.Principal, SourcePermissionsSHA256: authorization}
	var attempts []ledger.ValidationAttemptQueued
	for i, check := range r.RequiredChecks {
		q := ledger.ValidationAttemptQueued{ValidationID: r.ValidationID, AttemptID: uuid.NewV7(), RunID: uuid.NewV7(), Ordinal: int64(i + 1), Subject: r.Subject, DefinitionID: check.DefinitionID, CheckSHA256: check.CheckSHA256, EnvironmentSHA256: check.EnvironmentSHA256, InventorySHA256: check.InventorySHA256, RunnerSHA256: promotionDigest("runner"), AdapterSHA256: promotionDigest(checks[i].Adapter)}
		if mode == "reproduction" {
			q.IncidentID, q.IncidentExecutionIndex = r.IncidentID, 2
		}
		binding := ledger.ValidationBinding{Schema: 1, ColonyID: f.store.Colony(), Origin: r.Origin, Trigger: r.Trigger, Subject: q.Subject, ActivationRecordHash: r.ActivationRecordHash, Epoch: r.Epoch, FieldLawSHA256: r.FieldLawSHA256, ValidationPolicyHash: r.ValidationPolicyHash, CheckPolicyHash: r.CheckPolicyHash, EnvironmentPolicyHash: r.EnvironmentPolicyHash, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256}
		q.BindingSHA256 = ledger.Digest(sha256.Sum256(encoded(t, binding)))
		attempts = append(attempts, q)
	}
	pin := uuid.NewV7()
	effects := []ledger.Draft{{Type: ledger.TypeValidationRequested, Payload: encoded(t, r)}}
	for _, q := range attempts {
		effects = append(effects, ledger.Draft{Type: ledger.TypeValidationAttemptQueued, Payload: encoded(t, q)})
	}
	effects = append(effects, ledger.Draft{Type: ledger.TypeBodyPin, BodyRefs: []ledger.Digest{r.Authorization.SourcePermissionsSHA256}, Payload: encoded(t, ledger.BodyPin{PinID: pin})})
	run := promotionRun{id: r.ValidationID}
	run.requested = appendPromotionValidationGroup(t, f, r.ValidationID, operation, 0, ledger.ValidationRequestArguments{Requested: r, Attempts: attempts, PinID: pin}, effects)
	changed := ledger.ValidationRequestChanged{ValidationID: r.ValidationID, ExpectedVersion: 1, State: "running", Reason: "started", ClosedAttempts: []ledger.ValidationClosedAttempt{}}
	appendPromotionValidationGroup(t, f, r.ValidationID, "advance", 1, ledger.ValidationChangeArguments{ValidationID: r.ValidationID, Reason: "started"}, []ledger.Draft{{Type: ledger.TypeValidationRequestChanged, Payload: encoded(t, changed)}})
	var evidenceIDs []uuid.UUID
	for i, q := range attempts {
		start := ledger.ValidationAttemptStarted{ValidationID: r.ValidationID, AttemptID: q.AttemptID, RunID: q.RunID, MaterializedManifestSHA256: promotionDigest("manifest"), OverlaySHA256: promotionDigest("overlay"), CanarySHA256: promotionDigest("canary"), NonceSHA256: promotionDigest(q.RunID.String()), ConcreteEnvironmentSHA256: promotionDigest("environment")}
		appendPromotionValidationGroup(t, f, r.ValidationID, "launch", 2, ledger.ValidationLaunchArguments(start), []ledger.Draft{{Type: ledger.TypeValidationAttemptStarted, Payload: encoded(t, start)}})
		exit := int64(1)
		finish := ledger.ValidationAttemptFinished{ValidationID: r.ValidationID, AttemptID: q.AttemptID, RunID: q.RunID, Outcome: "passed", Reason: "required_passed", Started: true, ExitKnown: true, ExitCode: &exit, RootExited: true, TreeClosed: true, IOJoined: true, ClosureProof: "live", Canary: ledger.ValidationCanaryResult{State: "expected_failed", TemplateSHA256: checks[i].Canary.TemplateSHA256, CanarySHA256: start.CanarySHA256, NonceSHA256: start.NonceSHA256, ObservedPID: 42, MarkerSHA256: promotionDigest("marker")}, InputIntegrity: "verified", RootPID: 42, ProcessRunID: uuid.NewV7()}
		for _, node := range checks[i].Inventory {
			finish.RequiredResults = append(finish.RequiredResults, ledger.ValidationRequiredResult{Package: node.Package, Name: node.Name, Outcome: "passed"})
		}
		kinds := []string{"events", "integrity", "manifest", "overlay", "stderr"}
		if mode != "legacy" && mode != "mixed" {
			finish.Execution = &ledger.ValidationExecution{Sandbox: "ran", HostBuild: "not_run"}
			if checks[i].Adapter == "go-test-json" {
				finish.Execution.HostBuild = "ran"
				kinds = append(kinds, "stdout")
			}
			if mode == "wrong_build" && i == 0 {
				if finish.Execution.HostBuild == "ran" {
					finish.Execution.HostBuild = "not_run"
					kinds = kinds[:5]
				} else {
					finish.Execution.HostBuild = "ran"
					kinds = append(kinds, "stdout")
				}
			}
			if mode == "missing_result" && i == 0 {
				finish.RequiredResults[0].Name = "A"
			}
		}
		for _, kind := range kinds {
			hash := promotionDigest(kind)
			if kind == "integrity" {
				hash = start.OverlaySHA256
			}
			finish.Artifacts = append(finish.Artifacts, ledger.ValidationArtifact{Kind: kind, SHA256: hash, Bytes: 1, Complete: true})
		}
		comparison := ledger.ValidationComparison{Schema: 1, Subject: q.Subject, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, FieldLawSHA256: r.FieldLawSHA256, ValidationPolicyHash: r.ValidationPolicyHash, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256}
		evidence := ledger.ValidationEvidence{EvidenceID: uuid.NewV7(), ValidationID: r.ValidationID, Subject: q.Subject, DefinitionID: q.DefinitionID, CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, ComparisonSHA256: ledger.Digest(sha256.Sum256(encoded(t, comparison))), BindingSHA256: q.BindingSHA256, AttemptIDs: []uuid.UUID{q.AttemptID}, Summary: "passed", FailureGrade: "none", PassCount: 1, RequiredCount: 2, Prior: ledger.ValidationRational{Numerator: 1, Denominator: 20}, Confidence: ledger.ValidationRational{Numerator: 99, Denominator: 100}}
		if mode == "flaky" && i == 0 {
			evidence.Summary, evidence.FailureCount = "flaky", 1
			evidence.AttemptIDs = []uuid.UUID{uuid.NewV7(), q.AttemptID}
		}
		appendPromotionValidationGroup(t, f, r.ValidationID, "finish", 2, ledger.ValidationFinishArguments{AttemptFinished: finish, Evidence: evidence}, []ledger.Draft{{Type: ledger.TypeValidationAttemptFinished, Payload: encoded(t, finish)}, {Type: ledger.TypeValidationEvidence, Payload: encoded(t, evidence)}})
		evidenceIDs = append(evidenceIDs, evidence.EvidenceID)
	}
	if mode == "unended" {
		return run
	}
	ending := ledger.ValidationRequestEnded{ValidationID: r.ValidationID, ExpectedVersion: 2, Outcome: "finished", Reason: "completed", EvidenceIDs: evidenceIDs, NotLaunchedCheckIDs: []string{}}
	sequence := appendPromotionValidationGroup(t, f, r.ValidationID, "end", 2, ledger.ValidationEndArguments{ValidationID: r.ValidationID, Outcome: ending.Outcome, Reason: ending.Reason, EvidenceIDs: evidenceIDs, NotLaunchedCheckIDs: []string{}}, []ledger.Draft{{Type: ledger.TypeValidationRequestEnded, Payload: encoded(t, ending)}, {Type: ledger.TypeBodyUnpin, Payload: encoded(t, ledger.BodyUnpin{PinID: pin})}})
	for _, commit := range serviceCommits(t, f.store) {
		for _, record := range commit.Records {
			if record.Seq == sequence {
				hash, err := ledger.ParseDigest(record.Hash)
				if err != nil {
					t.Fatal(err)
				}
				run.witness = ledger.PromotionValidationWitness{ValidationID: r.ValidationID, EndedSequence: int64(sequence), EndedHash: hash}
			}
		}
	}
	return run
}

func TestPromotionGate(t *testing.T) {
	t.Parallel()
	history := newGitFixture(t, "sha1")
	for _, mode := range []string{"pass", "legacy", "mixed", "missing_result", "wrong_build", "explicit", "reproduction", "missing_required", "flaky", "wrong_generation", "unended", "superseded"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newPromotionGateFixture(t, history)
			run := appendPromotionRun(t, f, mode)
			if mode == "legacy" {
				intent := ledger.FinalizationIntended{ValidationWitness: &run.witness, ActivationRecordHash: f.active.RecordHash}
				if err := f.svc.recoverPromotionProof(t.Context(), f.svc.workspaces[f.w.ID], f.svc.requests[f.request.RequestID], intent); err != nil {
					t.Fatalf("lost previously committed legacy witness: %v", err)
				}
			}
			var successor Request
			if mode == "pass" || mode == "unended" {
				// Admission leaves an unconsumed tail after the unended run.
				scratch := f.svc.scratches[f.svc.requests[f.request.RequestID].admission.ScratchID].Scratch
				writeTestFile(t, filepath.Join(scratch.Dir, "later.txt"), []byte("later\n"))
				successor = nativeRequest(f.serviceFixture, scratch)
				successor.Head = f.request.RequestID
				successor.Native.Submission.Arguments.Head = successor.Head
				mustNativeAdmit(t, f.serviceFixture, successor)
				if _, err := f.svc.PreparePromotion(context.Background(), f.w.ID); err != nil {
					t.Fatal(err)
				}
				state, err := f.svc.PromotionState(successor.RequestID)
				if err != nil || state.GenerationID != (uuid.UUID{}) {
					t.Fatalf("speculative successor: %+v %v", state, err)
				}
			}
			if mode == "superseded" {
				next := f.approval
				next.RequestID, next.OwnerApprovalID, next.ExpectedActiveRecordHash = uuid.NewV7(), uuid.NewV7(), f.active.RecordHash
				next.Schedule = ActivationSchedule{Mode: ledger.ScheduleImmediate}
				mustActivation(t, f.svc, next)
				if err := f.svc.advanceActivation(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			before := f.store.Durable()
			updates := countMainUpdates(f.svc.git)
			state, err := f.svc.CompletePromotion(context.Background(), f.request.RequestID, f.generation.GenerationID, run.id, run.requested)
			t.Logf("state=%s outcome=%s reason=%s error=%v", state.State, state.FailureOutcome, state.Reason, err)
			if mode == "pass" {
				if err != nil || state.State != RequestAccepted || *updates != 1 {
					t.Fatalf("pass: %+v %v updates=%d", state, err, *updates)
				}
				var intent ledger.FinalizationIntended
				var accepted ledger.PromotionAccepted
				for _, commit := range serviceCommits(t, f.store) {
					for _, record := range commit.Records {
						if record.Seq <= before {
							continue
						}
						if record.Type == ledger.TypeFinalizationIntended {
							intent, err = ledger.DecodeFinalizationIntended(record.Payload)
							if err != nil {
								t.Fatal(err)
							}
						}
						if record.Type == ledger.TypePromotionAccepted {
							accepted, err = ledger.DecodePromotionAccepted(record.Payload)
							if err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				if intent.ValidationWitness == nil || *intent.ValidationWitness != run.witness || intent.ActivationRecordHash != f.active.RecordHash || accepted.AcceptedTree != f.generation.DerivedTree {
					t.Fatalf("acceptance lacks exact proof: %+v %+v", intent, accepted)
				}
				prepared, err := f.svc.PreparePromotion(context.Background(), f.w.ID)
				if err != nil || prepared.State.RequestID != successor.RequestID || prepared.Generation.GenerationID == (uuid.UUID{}) {
					t.Fatalf("next leader: %+v %v", prepared, err)
				}
				return
			}
			commit, tree, tipErr := f.svc.mainTip(context.Background(), f.svc.workspaces[f.w.ID])
			if tipErr != nil || *updates != 0 || commit != f.generation.PredecessorCommit || tree != f.generation.PredecessorTree {
				t.Fatalf("refusal moved main: %s %s %v updates=%d", commit, tree, tipErr, *updates)
			}
			if mode == "unended" || mode == "superseded" {
				reason := "validation_pending"
				if mode == "superseded" {
					reason = "requirements_changed"
				}
				assertUnavailable(t, err, reason)
				if f.store.Durable() != before || state.State != RequestPending {
					t.Fatal("pending or held run ended promotion")
				}
				snapshot, err := f.svc.PromotionState(f.request.RequestID)
				if err != nil || snapshot.State != state {
					t.Fatalf("pending request unusable: %+v %v", snapshot, err)
				}
				return
			}
			outcome, reason := ledger.FailedValidationUnavailable, "evidence_unavailable"
			if mode == "flaky" {
				reason = "validation_nonpassing"
			}
			if err != nil || state.State != RequestRejected || state.FailureOutcome != outcome || state.Reason != reason || state.ValidationID != run.id {
				t.Fatalf("rejection: %+v %v", state, err)
			}
		})
	}
}

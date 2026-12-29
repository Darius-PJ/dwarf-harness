package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestGoldenF4_167(t *testing.T) {
	t.Parallel()
	g, _, err := validationInputs(ValidationSandboxBackend)
	if err != nil {
		t.Fatal(err)
	}
	// The referenced bodies and setup objects already live in F4-17.
	checkValidationFixtures(t, g.dir, g.files)
	commits, cursor, err := readAll(g.dir, ReadOptions{Colony: g.colony, Through: ToEnd, Consume: g.consume})
	if err != nil {
		t.Fatal(err)
	}
	var request ValidationRequested
	var finish ValidationAttemptFinished
	var finishSub ValidationSubmission
	for _, c := range commits {
		if len(c.Records) < 3 {
			continue
		}
		effect := c.Records[1]
		if effect.Type != TypeValidationRequested && effect.Type != TypeValidationAttemptFinished {
			continue
		}
		command, err := DecodeCommand(c.Records[0].Payload)
		if err != nil {
			t.Fatal(err)
		}
		raw := c.Records[len(c.Records)-1].Payload
		r, err := DecodeValidationReceipt(raw)
		if err != nil || !bytes.Equal(mustEncode(r), raw) || r.CommandID != command.CommandID || r.SubmissionSHA256 != command.SubmissionSHA256 || r.EffectSequence != int64(effect.Seq) {
			t.Fatalf("receipt at %d does not bind the command and effect: %v", c.Last, err)
		}
		sub, err := DecodeValidationSubmission(mustEncode(r.Submission))
		if err != nil {
			t.Fatal(err)
		}
		switch effect.Type {
		case TypeValidationRequested:
			request, err = DecodeValidationRequested(effect.Payload)
			if err != nil || !bytes.Equal(mustEncode(request), effect.Payload) || !bytes.Equal(mustEncode(sub.Arguments.(ValidationRequestArguments).Requested), effect.Payload) {
				t.Fatalf("request differs from its submission: %v", err)
			}
		case TypeValidationAttemptFinished:
			finish, err = DecodeValidationAttemptFinished(effect.Payload)
			if err != nil || !bytes.Equal(mustEncode(finish), effect.Payload) || !bytes.Equal(mustEncode(sub.Arguments.(ValidationFinishArguments).AttemptFinished), effect.Payload) {
				t.Fatalf("finish differs from its submission: %v", err)
			}
			finishSub = sub
		}
	}
	if request.Backend != ValidationSandboxBackend || finish.Execution == nil || finish.Execution.Sandbox != "ran" || finish.Execution.HostBuild != "ran" || finish.Outcome != "passed" || request.CheckExecution(finish) != nil {
		t.Fatal("passing Go request lacks joined host build and sandbox proof")
	}
	t.Logf("commits=%d records=%d", len(commits), cursor)

	legacyRequest, legacyFinish := request, finish
	legacyRequest.Backend, legacyFinish.Execution = "", nil
	if legacyRequest.CheckExecution(legacyFinish) != nil || !errors.Is(request.CheckExecution(legacyFinish), ErrInvalid) || !errors.Is(legacyRequest.CheckExecution(finish), ErrInvalid) {
		t.Fatal("execution must be present exactly for a new request")
	}
	other := request
	other.ValidationID = validationID(102)
	if !errors.Is(other.CheckExecution(finish), ErrInvalid) {
		t.Fatal("execution joined to another request")
	}
	badBackend := bytes.Replace(mustEncode(request), []byte(ValidationSandboxBackend), []byte("future"), 1)
	if _, err := DecodeValidationRequested(badBackend); !errors.Is(err, ErrInvalid) {
		t.Errorf("unsupported request backend: %v", err)
	}
	badPass := bytes.Replace(mustEncode(finish), []byte(`"sandbox":"ran"`), []byte(`"sandbox":"not_run"`), 1)
	if _, err := DecodeValidationAttemptFinished(badPass); !errors.Is(err, ErrInvalid) {
		t.Errorf("passed without a resumed test: %v", err)
	}
	badExit, badPID, noRoot := finish, finish, finish
	zero := int64(0)
	badExit.ExitCode = &zero
	badPID.Canary.ObservedPID++
	noRoot.RootPID = 0
	rejectExecutionProof(t, "pass with exit zero", badExit)
	rejectExecutionProof(t, "pass with another process's marker", badPID)
	rejectExecutionProof(t, "pass without a root PID", noRoot)
	for _, field := range []string{`"host_build":"future"`, `"host_build":"ran","pid":42`} {
		bad := bytes.Replace(mustEncode(finishSub), []byte(`"host_build":"ran"`), []byte(field), 1)
		if _, err := DecodeValidationSubmission(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid nested execution %s: %v", field, err)
		}
	}

	// A live finish must not pass off missing facts as crash recovery, even
	// when the effect alone has the interrupted shape.
	live := finishSub.Arguments.(ValidationFinishArguments)
	f := &live.AttemptFinished
	f.Outcome, f.Reason = "incomplete", "interrupted"
	f.Canary.State, f.Canary.ObservedPID, f.Canary.MarkerSHA256 = "not_run", 0, Digest{}
	f.RequiredResults[0].Outcome = "missing"
	f.Execution.Sandbox = "unknown"
	live.Evidence.Summary, live.Evidence.PassCount = "inconclusive", 0
	finishSub.Arguments = live
	if err := request.CheckExecution(*f); err != nil {
		t.Fatalf("interrupted finish: %v", err)
	}
	if _, err := finishSub.Encode(); !errors.Is(err, ErrInvalid) {
		t.Errorf("live finish with unknown execution: %v", err)
	}
}

// The same finish without execution is still valid historical evidence.
func rejectExecutionProof(t *testing.T, name string, f ValidationAttemptFinished) {
	t.Helper()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeValidationAttemptFinished(raw); !errors.Is(err, ErrInvalid) {
		t.Errorf("%s: %v", name, err)
	}
	f.Execution = nil
	if _, err := DecodeValidationAttemptFinished(mustEncode(f)); err != nil {
		t.Errorf("historical %s: %v", name, err)
	}
}

func TestValidationExecutionWithoutSandboxRun(t *testing.T) {
	t.Parallel()
	id := validationID(1)
	d := validationFixtureDigest("canary")
	f := ValidationAttemptFinished{
		ValidationID: id, AttemptID: validationID(2), RunID: validationID(3), Outcome: "infra_failure", Reason: "build_failed",
		Started: true, RootExited: true, TreeClosed: true, IOJoined: true, ClosureProof: "live", InputIntegrity: "verified",
		Canary:          ValidationCanaryResult{State: "not_run", TemplateSHA256: d, CanarySHA256: d, NonceSHA256: d},
		RequiredResults: []ValidationRequiredResult{{Package: "example.test/unit", Name: "TestUnit", Outcome: "missing"}},
		Artifacts:       []ValidationArtifact{}, Execution: &ValidationExecution{Sandbox: "not_run", HostBuild: "ran"},
	}
	if _, err := f.Encode(); err != nil {
		t.Fatalf("host build failure: %v", err)
	}
	notStarted := f
	notStarted.ClosureProof = "not_started"
	rejectExecutionProof(t, "host build ran with not_started closure", notStarted)
	notStarted.Execution = &ValidationExecution{Sandbox: "ran", HostBuild: "not_run"}
	rejectExecutionProof(t, "sandbox ran with not_started closure", notStarted)
	f.Started, f.RootExited, f.TreeClosed, f.IOJoined, f.ClosureProof = false, false, false, false, "not_started"
	f.RequiredResults = []ValidationRequiredResult{}
	if _, err := f.Encode(); !errors.Is(err, ErrInvalid) {
		t.Errorf("host build claimed without a start: %v", err)
	}
	f.Execution.HostBuild, f.Reason = "not_run", "environment_unavailable"
	if _, err := f.Encode(); err != nil {
		t.Fatalf("prelaunch refusal: %v", err)
	}
	mid := ValidationMidTurnCheckFinished{RunID: id, Ordinal: 1, CheckID: "unit", Outcome: f.Outcome, Reason: f.Reason, Attempt: &f, NativeState: "not_started", Artifacts: []ValidationArtifact{}}
	if _, err := mid.Encode(); !errors.Is(err, ErrInvalid) {
		t.Errorf("mid-turn writer accepted execution: %v", err)
	}
	raw, err := json.Marshal(mid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeValidationMidTurnCheckFinished(raw); !errors.Is(err, ErrInvalid) {
		t.Errorf("mid-turn reader accepted execution: %v", err)
	}
	f.Execution.Sandbox = "unknown"
	if _, err := f.Encode(); !errors.Is(err, ErrInvalid) {
		t.Errorf("ordinary refusal with unknown execution: %v", err)
	}
	f.Outcome, f.Reason = "incomplete", "interrupted"
	sub := ValidationSubmission{Schema: 10, Actor: "core", Origin: Origin{fid("a1"), fid("b1"), fid("d2")}, Operation: "validation.reconcile", ExpectedVersion: 2, Arguments: ValidationReconcileArguments{ValidationID: id, AttemptFinished: &f}}
	decoded, err := DecodeValidationSubmission(mustEncode(sub))
	if err != nil || !bytes.Equal(mustEncode(decoded), mustEncode(sub)) {
		t.Fatalf("reconciliation lost missing execution evidence: %v", err)
	}
}

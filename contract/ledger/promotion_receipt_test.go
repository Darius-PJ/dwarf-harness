package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"uuid"
)

const promotionV7Meaning = `{"version":1,"origin":{"agent_id":"018f0000-0000-7000-8000-000000000001","session_id":"018f0000-0000-7000-8000-000000000002","context_id":"018f0000-0000-7000-8000-000000000003"},"command_id":"018f0000-0000-7000-8000-000000000004","operation":"promotion.request","expected":{"kind":"context","id":"018f0000-0000-7000-8000-000000000003","revision":1},"arguments":{"workspace_id":"018f0000-0000-7000-8000-000000000005","head":"018f0000-0000-7000-8000-000000000006"}}`

func TestPromotionMeaningHeads(t *testing.T) {
	t.Parallel()
	base, err := DecodeLauncherMeaning([]byte(promotionV7Meaning))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := base.Encode()
	digest, digestErr := base.Digest()
	if err != nil || digestErr != nil || string(encoded) != promotionV7Meaning || digest.String() != "573bbab375e72af69f7546e820394d41a52957ff30f5f1b7feb7504e41d3d7f9" {
		t.Fatalf("v7 meaning changed: %s %s %v %v", encoded, digest, err, digestErr)
	}
	for _, restart := range []uuid.UUID{{}, fid("71")} {
		p := base
		a := p.Arguments.(LauncherPromotionRequest)
		a.Head, a.RestartFrom = uuid.UUID{}, restart
		p.Arguments = a
		encoded, err := p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := DecodeLauncherMeaning(encoded)
		if err != nil || decoded.Arguments != a {
			t.Fatalf("zero head did not round-trip: %+v %v", decoded, err)
		}
		want, err := p.Digest()
		got, gotErr := decoded.Digest()
		if err != nil || gotErr != nil || got != want || got != Digest(sha256.Sum256(encoded)) {
			t.Fatalf("zero head digest changed: %v %v", err, gotErr)
		}
		a.WorkspaceID = uuid.UUID{}
		p.Arguments = a
		if _, err := p.Encode(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("zero workspace encoded: %v", err)
		}
		invalid, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeLauncherMeaning(invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("zero workspace decoded: %v", err)
		}
	}
	golden, err := os.ReadFile("testdata/f7/30/log/00000000000000000001.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if got := (Digest(sha256.Sum256(golden))).String(); got != "116c53eb4fa67bcf2d384a3f6da3c039290b1a14fd7bd1d5ca998bb1cac4f1b1" {
		t.Fatalf("F7-30 golden changed: %s", got)
	}
}

func TestPromotionReceiptMismatch(t *testing.T) {
	t.Parallel()
	sub := PromotionSubmission{Schema: PromotionSubmissionSchema, Actor: "owner", Origin: Origin{fid("a1"), fid("b1"), fid("d2")}, Operation: "promotion.request", Arguments: LauncherPromotionRequest{WorkspaceID: fid("51")}}
	receipt := PromotionReceipt{CommandID: fid("61"), SubmissionSHA256: Digest(sha256.Sum256(mustEncode(sub))), Submission: sub, Outcome: "admitted", RequestID: fid("61"), EffectSequence: 2}
	for _, change := range []func(*PromotionReceipt){
		func(p *PromotionReceipt) { p.SubmissionSHA256[0] ^= 1 },
		func(p *PromotionReceipt) { p.RequestID = fid("62") },
	} {
		p := receipt
		change(&p)
		if _, err := p.Encode(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("mismatched receipt encoded: %v", err)
		}
		wire, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodePromotionReceipt(wire); !errors.Is(err, ErrInvalid) {
			t.Fatalf("mismatched receipt decoded: %v", err)
		}
	}
}

func TestPromotionValidationWitnessRequiredMembers(t *testing.T) {
	t.Parallel()
	intent := f2_08Payloads()[0].p.(FinalizationIntended)
	wire := mustEncode(intent)
	for _, witness := range []string{`{"validation_id":"0199c000-0000-7000-8000-000000000061"}`, `null`} {
		invalid := append(bytes.Clone(wire[:len(wire)-1]), []byte(`,"validation_witness":`+witness+`}`)...)
		if _, err := DecodeFinalizationIntended(invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("incomplete witness decoded: %v", err)
		}
	}
}

func TestPromotionValidationFailureRequiredMembers(t *testing.T) {
	t.Parallel()
	complete := PromotionFailed{RequestID: fid("61"), Outcome: FailedValidationFailed, GenerationID: fid("62"), ValidationID: fid("63"), Reason: "required_check_failed"}
	for _, change := range []func(*PromotionFailed){
		func(p *PromotionFailed) { p.ValidationID = uuid.UUID{} },
		func(p *PromotionFailed) { p.Reason = "" },
	} {
		p := complete
		change(&p)
		if _, err := p.Encode(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("incomplete validation failure encoded: %v", err)
		}
		wire, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodePromotionFailed(wire); !errors.Is(err, ErrInvalid) {
			t.Fatalf("incomplete validation failure decoded: %v", err)
		}
	}
}

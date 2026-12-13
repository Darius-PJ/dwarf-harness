package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/ledgerstore"
)

func TestGoldenF2_20Opens(t *testing.T) {
	t.Parallel()
	source := filepath.Join("..", "..", "..", "contract", "ledger", "testdata", "f2", "20")
	colony := t.TempDir()
	if err := os.CopyFS(colony, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	line, _, _ := bytes.Cut(readTestFile(t, filepath.Join(colony, "log", "00000000000000000001.jsonl")), []byte{'\n'})
	_, envelope, _ := bytes.Cut(line, []byte{'\t'})
	var header struct {
		Colony uuid.UUID `json:"colony_id"`
	}
	if err := json.Unmarshal(envelope, &header); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(colony, "colony.json"), fmt.Appendf(nil, "{\"format\":1,\"colony_id\":\"%s\"}\n", header.Colony))
	store, _, err := ledgerstore.Open(colony, ledger.Defined())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc, _, err := Open(context.Background(), store, colony, serviceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	rows := []struct {
		id, state, outcome, reason, validation string
	}{
		{"065", RequestAccepted, "", "", ""},
		{"066", RequestRejected, ledger.FailedValidationFailed, "required_check_failed", "019a2000-0000-7000-8000-00000000025a"},
		{"067", RequestDependencyFailed, "", "", ""},
		{"068", RequestRejected, ledger.FailedValidationUnavailable, "evidence_unavailable", ""},
		{"069", RequestCancelled, "", "", ""},
		{"06a", RequestNoChange, "", "", ""},
	}
	for _, row := range rows {
		id := uuid.MustParse("019a2000-0000-7000-8000-000000000" + row.id)
		got, err := svc.PromotionState(id)
		var validation uuid.UUID
		if row.validation != "" {
			validation = uuid.MustParse(row.validation)
		}
		if err != nil || !got.Native || got.State.State != row.state || got.State.FailureOutcome != row.outcome || got.State.Reason != row.reason || got.State.ValidationID != validation || got.IntentPending || got.RecoveryPending {
			t.Fatalf("golden %s: %+v %v", row.id, got, err)
		}
		t.Logf("%s state=%s outcome=%s reason=%s validation=%s", row.id, got.State.State, got.State.FailureOutcome, got.State.Reason, got.State.ValidationID)
	}
	if store.Durable() != 106 {
		t.Fatalf("Open appended to frozen history: tail=%d", store.Durable())
	}
}

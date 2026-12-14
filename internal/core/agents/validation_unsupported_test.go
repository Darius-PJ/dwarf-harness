//go:build !windows

package agents

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/session"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func TestValidationUnsupported(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t, serviceDeps{})
	binding := registerPrivate(t, f.service, 172000)
	capacity := workspace.ProvisionalCapacityProfile()
	capacity.Validation = &workspace.ValidationCapacity{Lanes: 1, QueuedJobs: 1, JobsPerPair: 1, MaterializedBytes: 1, OutputBytes: 1, MemoryBytes: 1, Processes: 1, CPUUnits: 1, PerJob: workspace.ValidationResources{MaterializedBytes: 1, OutputBytes: 1, MemoryBytes: 1, Processes: 1, CPUUnits: 1}}
	ws, _, err := workspace.Open(t.Context(), f.store, f.root, workspace.Config{Capacity: &capacity})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	defer f.service.Close()
	before := f.store.Durable()
	if err := f.service.AttachValidations(t.Context(), ValidationOptions{Workspace: ws, Capacity: &capacity, SeedRoot: validationSeedRoot(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ReconcileValidations(t.Context()); err != nil {
		t.Fatal(err)
	}
	ids, err := f.service.initialIDs(t.Context(), &historyReadSet{}, binding, false)
	if err != nil {
		t.Fatal(err)
	}
	view, err := f.service.requestValidation(t.Context(), ids, uuid.NewV7(), session.ValidationRequest{WorkspaceID: uuid.NewV7(), Subject: session.ValidationSubject{Kind: "canonical"}}, ledger.ValidationTrigger{Kind: "explicit"}, uuid.UUID{})
	if !errors.Is(err, ErrUnavailable) || view.ValidationID != (uuid.UUID{}) || f.store.Durable() != before {
		t.Fatalf("unsupported host admitted work: %+v %v", view, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "validation")); !os.IsNotExist(err) {
		t.Fatalf("unsupported runner created a directory: %v", err)
	}
}

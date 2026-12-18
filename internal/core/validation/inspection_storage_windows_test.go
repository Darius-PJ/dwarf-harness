package validation_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/inspection"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
)

type seedStorageOwner struct {
	inspection.Owner
	snapshot inspection.StorageSnapshot
}

func (o seedStorageOwner) InspectionStorage(context.Context) (inspection.StorageSnapshot, error) {
	return o.snapshot, nil
}

func TestInspectionSeedColdFallback(t *testing.T) {
	// The observation table is process-wide. Do not run this test in parallel
	// with another seed test's teardown or table eviction.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spec := ledger.EnvironmentSpec{OS: "windows", Arch: "amd64", ToolchainRoot: filepath.Join(root, "toolchain")}
	key, _, err := validation.StorageKeys(spec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, key)
	if err := os.WriteFile(path, []byte("invalid seed: regular file"), 0600); err != nil {
		t.Fatal(err)
	}
	validation.ExerciseInspectionSeed(t, root, filepath.Join(root, "unused-run"), spec)
	q, err := inspection.NewStorage(context.Background(), seedStorageOwner{snapshot: inspection.StorageSnapshot{RunsRoot: root, SeedsRoot: root, KeysKnown: true, CurrentKeys: map[string]bool{key: true}}}, true, func(inspection.ContentClass, []byte) inspection.VetoResult { return inspection.Clean })
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	found := false
	for {
		page, err := q.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Rows {
			if row.Storage.Path == path {
				found = true
				if row.Storage.FallbackCause != "seed_invalid" || row.Storage.FallbackCount != 1 || row.Storage.Match != "current" || row.Storage.Advice != "seed_delete_safe" {
					t.Fatalf("fallback observation lost: %+v", row.Storage)
				}
			}
		}
		if !page.Next {
			break
		}
	}
	if !found {
		t.Fatal("cold fallback missing from storage")
	}
	if _, err := os.Lstat(filepath.Join(root, "unused-run")); !os.IsNotExist(err) {
		t.Fatalf("seed fallback launched or staged a child: %v", err)
	}
}

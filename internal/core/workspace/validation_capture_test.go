package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

func TestCaptureForValidation(t *testing.T) {
	t.Parallel()
	f := newServiceFixture(t)
	ctx := context.Background()
	scratch := mustScratch(t, f, uuid.NewV7())
	writer := mustWriter(t, f, testWriteBinding(scratch))
	writeTestFile(t, filepath.Join(scratch.Dir, "first.txt"), []byte("not yet observed\n"))
	before := snapshotRequestEffects(t, f)
	state := f.svc.scratches[scratch.ID]
	captured, err := writer.CaptureForValidation(ctx, canonicalTempDir(t), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := captured.Release(); err != nil {
			t.Error(err)
		}
	})
	if got := readTestFile(t, filepath.Join(captured.Directory(), "first.txt")); string(got) != "not yet observed\n" {
		t.Fatalf("snapshot: %q", got)
	}
	var files []ledger.ValidationFile
	_, err = ledger.LoadFileManifest(bytes.NewReader(captured.MaterializedManifest()), 100, func(f ledger.ValidationFile) error { files = append(files, f); return nil })
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range files {
		if file.Path == "first.txt" {
			found = file.SHA256 == sha256.Sum256([]byte("not yet observed\n"))
		}
	}
	if !found || captured.RawManifestSHA256() != sha256.Sum256(captured.RawManifest()) || captured.MaterializedManifestSHA256() != sha256.Sum256(captured.MaterializedManifest()) {
		t.Fatal("capture manifests do not describe the edit")
	}
	if captured.Tree() == scratch.TipTree || captured.ScratchID() != scratch.ID || captured.ParentScratchID() != scratch.ParentScratchID {
		t.Fatal("capture lost scratch identity or edit")
	}
	after := snapshotRequestEffects(t, f)
	// Capture may add unreferenced objects, but never a ref or durable record.
	if before.Durable != after.Durable || before.Capture.Refs != after.Capture.Refs || !reflect.DeepEqual(state, f.svc.scratches[scratch.ID]) {
		t.Fatal("capture changed durable state, refs or observation")
	}
	// Private tmp may be absent, empty, or contain only directories, never files.
	for path, kind := range after.Capture.Tmp {
		if kind != "directory" {
			t.Fatalf("private capture tmp contains a file: %s", path)
		}
	}
	lease, err := writer.Lease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(scratch.Dir, "second.txt"), []byte("after capture\n"))
	lease()
	frozen, resume := make(chan struct{}), make(chan struct{})
	f.svc.deps.afterWriterFreeze = func() { close(frozen); <-resume }
	done := make(chan error, 1)
	var observation Observation
	go func() { var err error; observation, err = writer.CommitObserved(ctx); done <- err }()
	<-frozen
	busyRoot := canonicalTempDir(t)
	_, busyErr := writer.CaptureForValidation(ctx, busyRoot, 1<<20)
	var busy *BusyError
	if !errors.As(busyErr, &busy) || busy.Reason != "context_busy" {
		t.Errorf("capture contention: %v", busyErr)
	}
	entries, readErr := os.ReadDir(busyRoot)
	if readErr != nil || len(entries) != 0 || f.store.Durable() != before.Durable {
		t.Error("busy capture changed state or created snapshot")
	}
	close(resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.svc.deps.afterWriterFreeze = nil
	subject, err := f.svc.ResolveValidationSubject(ctx, ValidationSelector{Kind: "observation", WorkspaceID: f.w.ID, ContextID: scratch.ContextID, ObservationID: observation.ID})
	if err != nil {
		t.Fatal(err)
	}
	exported, err := f.svc.ExportValidationSubject(ctx, subject, canonicalTempDir(t), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(readTestFile(t, filepath.Join(exported.Directory(), "first.txt"))) != "not yet observed\n" || string(readTestFile(t, filepath.Join(exported.Directory(), "second.txt"))) != "after capture\n" {
		t.Fatal("observation lost edits across capture")
	}
}

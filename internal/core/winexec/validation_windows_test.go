package winexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestValidationSeededWork(t *testing.T) {
	t.Parallel()
	for _, arg := range os.Args {
		if arg == "--validation-seed" {
			input, err := os.ReadFile(os.Getenv("SEALED"))
			if err != nil || string(input) != "sealed data" {
				t.Fatalf("sealed input: %q %v", input, err)
			}
			seed, err := os.ReadFile("seed")
			if err != nil || string(seed) != "seed data" {
				t.Fatalf("work seed: %q %v", seed, err)
			}
			if err := os.WriteFile("seed", []byte("rewritten"), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile("seed"); err != nil || string(got) != "rewritten" {
				t.Fatalf("private rewrite: %q %v", got, err)
			}
			if os.Getenv("LITERAL") != "literal value" {
				t.Fatal("literal variable changed")
			}
			fmt.Fprintf(os.Stdout, "seeded-pid=%d literal=%s sealed=%s\n", os.Getpid(), os.Getenv("LITERAL"), input)
			return
		}
	}
	e := testExecutor(t)
	payload, err := testPayload(t)
	if err != nil {
		t.Fatal(err)
	}
	source := func(b []byte) *FileSource {
		return &FileSource{Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }, Bytes: uint64(len(b)), SHA256: sha256.Sum256(b)}
	}
	literal := "literal value"
	request := testRequest(t)
	request.Args = []string{"-test.run=^TestValidationSeededWork$", "--", "--validation-seed"}
	request.Files = []InputFile{{Path: "payload.exe", Source: source(payload.image)}, {Path: "note", Source: source([]byte("sealed data"))}}
	request.WorkSeeds = []InputFile{{Path: "pkg/seed", Source: source([]byte("seed data"))}}
	request.Directory = TreePath{Tree: "work", Path: "pkg"}
	request.Variables = []Variable{{Name: "LITERAL", Value: &literal}, {Name: "SEALED", Path: &TreePath{Tree: "input", Path: "note"}}}
	request.Limits.StopGrace = 30 * time.Second
	request.Deadline = time.Now().Add(request.Limits.Wall + request.Limits.StopGrace)
	started, pid := 0, 0
	request.Started = func(p int) { started++; pid = p }
	receipt, err := e.Run(context.Background(), request)
	if err != nil || receipt.State != Closed || receipt.OutputState != CompleteSealed || !receipt.TreeExited {
		t.Fatalf("seeded run: %+v %v stdout=%s stderr=%s", receipt, err, receipt.Stdout, receipt.Stderr)
	}
	if started != 1 || pid <= 0 || !strings.Contains(string(receipt.Stdout), fmt.Sprintf("seeded-pid=%d literal=literal value sealed=sealed data", pid)) {
		t.Fatal("payload or synchronous start evidence missing")
	}
	id, err := e.Identity()
	if err != nil || id != receipt.RootID {
		t.Fatalf("root identity: %v %v", id, err)
	}
	request.WorkSeeds[0].Source.SHA256 = sha256.Sum256([]byte("different"))
	started = 0
	request.Deadline = time.Now().Add(request.Limits.Wall + request.Limits.StopGrace)
	refused, err := e.Run(context.Background(), request)
	if err == nil || started != 0 || refused.RootPID != 0 {
		t.Fatalf("mismatched seed launched: %+v %v", refused, err)
	}
	entries, err := os.ReadDir(filepath.Join(e.root, "runs"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused source left fence: %v %v", entries, err)
	}
}

func TestExecutorCloseFailure(t *testing.T) {
	t.Parallel()
	e := testExecutor(t)
	// Preserve the real handle for cleanup; a fixed invalid handle cannot be
	// reused by another parallel fixture as a prematurely closed one could.
	handle := e.runsHandle
	t.Cleanup(func() {
		if err := windows.CloseHandle(handle); err != nil {
			t.Error(err)
		}
	})
	// Set only the kernel-handle bit, not -1 (the current-process pseudohandle).
	e.runsHandle = ^windows.Handle(0)/2 + 1
	if err := e.Close(); !errors.Is(err, ErrCloseFailed) || !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		t.Fatalf("new close failure lost its classification or cause: %v", err)
	}
	// A failed handle release must not strand the executor's admission lock.
	reopened, err := Open(context.Background(), e.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

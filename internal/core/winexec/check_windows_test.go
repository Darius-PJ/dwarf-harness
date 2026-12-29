package winexec

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"golang.org/x/sys/windows"
)

func testCheckRoot(t *testing.T, colony string, id uuid.UUID) string {
	t.Helper()
	attempt := filepath.Join(colony, "v"+id.String())
	if err := os.Mkdir(attempt, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(attempt, "n")
}

func checkPayload(t *testing.T) {
	pin := `judged\input`
	read := func(path, want string) {
		t.Helper()
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("read %s: %q %v", path, data, err)
		}
	}
	read(pin, "original")
	if err := os.WriteFile(`judged\ordinary`, []byte("written"), 0600); err != nil {
		t.Fatal(err)
	}
	read(`judged\ordinary`, "written")
	if err := os.WriteFile("replacement", []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	denied := func(action string, err error) {
		t.Helper()
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Fatalf("%s not denied: %v", action, err)
		}
	}
	denied("overwrite", os.WriteFile(pin, []byte("other"), 0600))
	denied("replace", os.Rename("replacement", pin))
	denied("rename", os.Rename(pin, "moved"))
	denied("delete", os.Remove(pin))
	denied("substitute directory", os.Rename("judged", "old"))
	read(pin, "original")
	// A refused mutation must not hide the expected nonzero canary exit.
	fmt.Println(os.Getpid())
	windows.ExitProcess(1)
}

func TestContainedLandingIntegrity(t *testing.T) {
	t.Parallel()
	if os.Args[len(os.Args)-1] == "--protected-input" {
		checkPayload(t)
		return
	}
	ctx, colony, id := context.Background(), t.TempDir(), uuid.NewV7()
	root := testCheckRoot(t, colony, id)
	e, err := OpenCheck(ctx, colony, root, id)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	request := testRequest(t)
	request.Args = []string{"-test.run=^TestContainedLandingIntegrity$", "--", "--protected-input"}
	request.Directory = TreePath{Tree: "work", Path: "s"}
	original := []byte("original")
	source := &FileSource{Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(original)), nil }, Bytes: uint64(len(original)), SHA256: sha256.Sum256(original)}
	request.WorkSeeds = []InputFile{{Path: "s/judged/ordinary", Data: []byte("unchanged")}, {Path: "s/judged/input", Protected: true, Source: source}}
	r, err := e.Run(ctx, request)
	if err != ErrProcessExit || r.Outcome != Exited || !r.ExitCodeKnown || r.ExitCode != 1 || r.ResumedUTC.IsZero() || r.RootPID == 0 || string(r.Stdout) != fmt.Sprintln(r.RootPID) ||
		r.State != Closed || !r.ResourcesReusable || !r.TreeExited || !r.RootExited || !r.IOJoined || r.OutputState != CompleteSealed || r.WorkIntegrity != "verified" || len(r.Observations) != 1 ||
		r.Observations[0] != (SeedObservation{Ordinal: 1, Bytes: source.Bytes, SHA256: source.SHA256}) {
		t.Fatalf("protected check: %+v %v stdout=%q stderr=%q", r, err, r.Stdout, r.Stderr)
	}
	if _, err := os.Lstat(r.WorkingDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ordinary write escaped cleanup: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseCheck(ctx, root, id); err != nil {
		t.Fatal(err)
	}
	// An unverified source must fail before creation, not just before resume.
	id = uuid.NewV7()
	root = testCheckRoot(t, colony, id)
	e, err = OpenCheck(ctx, colony, root, id)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	source.SHA256 = sha256.Sum256([]byte("different"))
	request.Started = func(int) { t.Error("created child with mismatched input") }
	request.Deadline = testRequest(t).Deadline
	r, err = e.Run(ctx, request)
	if !errors.Is(err, ErrCheckIntegrity) || r.RootPID != 0 || !r.ResumedUTC.IsZero() || r.WorkIntegrity == "verified" {
		t.Fatalf("mismatched pin: %+v %v", r, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseCheck(ctx, root, id); err != nil {
		t.Fatal(err)
	}
}

func checkSupervisor(t *testing.T, root, mode, target string) {
	id, err := uuid.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(os.Stdin)
	if err := testSupervisorBarrier(reader, supervisorFrame{Phase: "supervisor-ready"}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if mode == "check-proof" {
		r, err := RecoverCheck(ctx, root, id, uuid.UUID{})
		if err != nil || r.State != Closed || !r.ResourcesReusable {
			t.Fatalf("recovery: %+v %v", r, err)
		}
		t.Fatal(testSupervisorBarrier(reader, supervisorFrame{Phase: r.Proof, Receipt: Receipt{RunID: r.RunID}}))
	}
	e, err := OpenCheck(ctx, filepath.Dir(filepath.Dir(root)), root, id)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.observe = func(phase string, r *nativeRun) {
		if phase == "resumed" {
			pid, err := descendantPID(r)
			if err == nil {
				err = testSupervisorBarrier(reader, supervisorFrame{Phase: "held", RootPID: r.pi.ProcessId, PIDs: []uint32{pid}, Fence: r.fence, Receipt: r.receipt})
			}
			if err != nil {
				t.Error(err)
			}
			cancel()
		}
	}
	request := testRequest(t, "command-hold")
	request.WorkSeeds = []InputFile{{Path: "s/held.txt", Protected: true, Data: []byte("held")}}
	request.Directory = TreePath{Tree: "work", Path: "s"}
	r, err := e.Run(ctx, request)
	t.Fatalf("host survived: %+v %v stdout=%q stderr=%q", r, err, r.Stdout, r.Stderr)
}

func TestContainedLandingRecovery(t *testing.T) {
	ctx, colony, id := context.Background(), t.TempDir(), uuid.NewV7()
	root := testCheckRoot(t, colony, id)
	child := testStartSupervisor(t, root, "check", id.String())
	testReleaseSupervisor(t, child)
	frame := testReadSupervisor(t, child)
	if frame.Phase != "held" || len(frame.PIDs) != 1 || frame.Receipt.RootID != id {
		t.Fatalf("missing descendant: %+v", frame)
	}
	job, err := openNamedJob(checkJobName(id.String()), jobQuery)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if job != 0 {
			windows.CloseHandle(job)
		}
	}()
	testStopSupervisor(t, child)
	if r, err := RecoverCheck(ctx, root, id, uuid.NewV7()); err == nil || r.State != Quarantined || r.ResourcesReusable {
		t.Fatalf("unrelated run accepted: %+v %v", r, err)
	}
	if a, err := jobAccounting(job); err != nil || a.Active < 2 {
		t.Fatalf("lost still-live check after mismatch: %+v %v", a, err)
	}
	// Crash after native cleanup but before Core records the result. Drop
	// the last Job reference: a re-probe would now report name_absent.
	recovery := testStartSupervisor(t, root, "check-proof", id.String())
	testReleaseSupervisor(t, recovery)
	proof := testReadSupervisor(t, recovery)
	if proof.Phase != "retained_job" || proof.Receipt.RunID != frame.Receipt.RunID {
		t.Fatalf("wrong recovery result: %+v", proof)
	}
	testStopSupervisor(t, recovery)
	if a, err := jobAccounting(job); err != nil || a.Active != 0 {
		t.Fatalf("tree survived recovery: %+v %v", a, err)
	}
	if err := windows.CloseHandle(job); err != nil {
		t.Fatal(err)
	}
	job = 0
	r, err := RecoverCheck(ctx, root, id, frame.Receipt.RunID)
	if err != nil || !r.ResourcesReusable || r.State != Closed || r.Proof != "retained_job" || r.RunID != frame.Receipt.RunID {
		t.Fatalf("lost actual proof across second crash: %+v %v", r, err)
	}
	if _, err := os.Lstat(frame.Receipt.WorkingDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copy not removed: %v", err)
	}
	for range 2 {
		if err := ReleaseCheck(ctx, root, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("check root not released: %v", err)
	}
	if r, err := RecoverCheck(ctx, root, id, frame.Receipt.RunID); err == nil || r.State != Quarantined || r.Proof != "" {
		t.Fatalf("lost fence became process proof: %+v %v", r, err)
	}
}

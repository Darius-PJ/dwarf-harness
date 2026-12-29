package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/localipc"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
	"github.com/Darius-PJ/dwarf-harness/internal/core/workspace"
)

func captureMidTurnFixture(t *testing.T, ctx context.Context, f goFixture, suite string) MidTurnAttempt {
	t.Helper()
	scratch, err := f.runner.workspace.Scratch(ctx, uuid.NewV7(), f.attempt.Subject.Descriptor().WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	agentID := uuid.NewV7()
	writer, err := f.runner.workspace.BeginWrite(ctx, workspace.WriteBinding{WriterID: uuid.NewV7(), ContextID: scratch.ContextID, AgentID: agentID, TaskAgentID: agentID, TaskScratchID: scratch.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(writer.Close)
	testWrite(t, filepath.Join(scratch.Dir, "required_test.go"), []byte(suite))
	hash, _, err := f.store.PublishBody(ctx, strings.NewReader(suite))
	if err != nil {
		t.Fatal(err)
	}
	f.attempt.Check.DefiningFiles = []ledger.ValidationFile{{Path: "required_test.go", Mode: "100644", Bytes: int64(len(suite)), SHA256: hash}}
	bindAttempt(t, &f.attempt)
	runRoot, err := os.MkdirTemp(f.runner.runsRoot, "m")
	if err != nil {
		t.Fatal(err)
	}
	captured, err := writer.CaptureForValidation(ctx, runRoot, f.runner.limits.MaterializedBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := captured.Release(); err != nil {
			t.Error(err)
		}
	})
	q := f.attempt.Queued
	return MidTurnAttempt{Captured: captured, ValidationID: uuid.NewV7(), AttemptID: uuid.NewV7(), RunID: uuid.NewV7(), Check: f.attempt.Check, Environment: f.attempt.Environment,
		CheckSHA256: q.CheckSHA256, EnvironmentSHA256: q.EnvironmentSHA256, InventorySHA256: q.InventorySHA256, RunnerSHA256: q.RunnerSHA256, AdapterSHA256: q.AdapterSHA256,
		DependencyRoot: f.attempt.DependencyRoot, Deadline: time.Now().Add(15 * time.Minute), StopGrace: 30 * time.Second,
		Bind: func(_ context.Context, facts MidTurnBinding) (ledger.Digest, error) {
			b, err := json.Marshal(facts)
			return sha256.Sum256(b), err
		}}
}

func TestMidTurnChecksContained(t *testing.T) {
	t.Parallel()
	f := newGoFixture(t, "package check\nimport \"testing\"\nfunc TestRequired(t *testing.T) {}\n", "")
	f.runner.seedRoot = t.TempDir()
	ctx := context.Background()
	if packageDeadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, packageDeadline.Add(-30*time.Second))
		t.Cleanup(cancel)
	}
	var runCancel context.CancelFunc
	t.Cleanup(func() {
		if runCancel != nil {
			runCancel()
		}
	})
	wait := func(done <-chan struct{}, phase string) {
		t.Helper()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatalf("%s: %v", phase, ctx.Err())
		}
	}
	root := filepath.Dir(f.runner.runsRoot)
	repo := filepath.Join(root, "repo")
	bodyHash, _, err := f.store.PublishBody(ctx, strings.NewReader("private-body-sentinel"))
	if err != nil {
		t.Fatal(err)
	}
	peer, err := f.runner.workspace.Scratch(ctx, uuid.NewV7(), f.attempt.Subject.Descriptor().WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(root, "credentials", "sentinel")
	testWrite(t, credential, []byte("private-credential-sentinel"))
	targets := []string{filepath.Join(repo, "subject.go"), filepath.Join(repo, ".git", "HEAD"), filepath.Join(repo, ".git", "config"), filepath.Join(f.store.LogDir(), ledger.SegmentName(1)), filepath.Join(root, "colony", "bodies", bodyHash.String()[:2], bodyHash.String()), filepath.Join(peer.Dir, "subject.go"), credential}
	owner, err := localipc.CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := owner.Listen(uuid.NewV7(), uuid.NewV7())
	if err != nil {
		t.Fatal(err)
	}
	var ipcConnections atomic.Int32
	ipcDone := make(chan struct{})
	ipcControl := make(chan error, 1)
	go func() {
		defer close(ipcDone)
		for {
			c, err := pipe.Accept()
			if err != nil {
				if ipcConnections.Load() == 0 {
					ipcControl <- err
				}
				return
			}
			n := ipcConnections.Add(1)
			if n == 1 {
				ipcControl <- nil
			}
			_ = c.Close()
		}
	}()
	t.Cleanup(func() { _ = pipe.Close(); wait(ipcDone, "IPC listener shutdown") })
	client, err := os.OpenFile(pipe.Endpoint(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-ipcControl:
	case <-ctx.Done():
		err = ctx.Err()
	}
	_ = client.Close()
	if err != nil {
		t.Fatalf("host IPC accept: %v", err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var tcpConnections atomic.Int32
	tcpDone, tcpControl := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(tcpDone)
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			n := tcpConnections.Add(1)
			_ = c.Close()
			if n == 1 {
				close(tcpControl)
			}
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); wait(tcpDone, "TCP listener shutdown") })
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	wait(tcpControl, "host TCP accept")
	paths, _ := json.Marshal(targets)
	suite := fmt.Sprintf(containedSuite, string(paths), repo, filepath.Join(repo, ".git"), pipe.Endpoint(), listener.Addr().String())
	// Exercise distinct run-relative directories without adding another launch.
	f.attempt.Environment.Variables = append(f.attempt.Environment.Variables, ledger.ValidationVariable{Name: "CHECK_HOME", RunPath: "home"}, ledger.ValidationVariable{Name: "CHECK_TEMP", RunPath: "temp"})
	// Environment variables are ordered in the frozen preimage.
	f.attempt.Environment.Variables = []ledger.ValidationVariable{f.attempt.Environment.Variables[1], f.attempt.Environment.Variables[2], f.attempt.Environment.Variables[0]}
	a := captureMidTurnFixture(t, ctx, f, suite)
	// Failed cold provisioning must not strand the toolchain cache. The real
	// check below must provision it again and execute with its own environment.
	failedHost, err := os.MkdirTemp(f.runner.runsRoot, "failed-converter")
	if err != nil {
		t.Fatal(err)
	}
	failedBudget := a.Check.OutputBytes
	_, _, _, failedProvision := f.runner.converter(ctx, f.attempt, a.StopGrace, environment{program: filepath.Join(f.runner.runsRoot, "missing-go.exe")}, failedHost, filepath.Join(failedHost, "t"), &failedBudget)
	if failedProvision.err == nil || failedProvision.pid != 0 {
		t.Fatalf("missing compiler provisioning: %+v", failedProvision)
	}
	cacheRoot := filepath.Join(f.runner.seedRoot, "t"+a.Environment.ToolchainManifestSHA256.String())
	if _, err := os.Lstat(cacheRoot); !os.IsNotExist(err) {
		t.Fatalf("failed provision published a cache directory: %v", err)
	}
	t.Logf("failed_converter_provision=%s", failedProvision.elapsed)
	testWrite(t, filepath.Join(cacheRoot, "test2json.exe"), []byte("damaged converter"))
	testWrite(t, filepath.Join(cacheRoot, "sha256"), []byte(strings.Repeat("0", 64)))
	before := map[string][]byte{}
	for _, path := range targets {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = b
	}
	position := f.store.Durable()
	deadline := time.Now().Add(15 * time.Minute)
	if packageDeadline, ok := t.Deadline(); ok && packageDeadline.Add(-30*time.Second).Before(deadline) {
		deadline = packageDeadline.Add(-30 * time.Second)
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	runCancel = cancel
	a.Deadline = deadline
	result, runErr := f.runner.RunMidTurn(ctx, a, MidTurnNotices{})
	t.Cleanup(func() {
		if err := result.Release(); err != nil {
			t.Error(err)
		}
	})
	finish := result.Finish()
	if _, err := finish.Encode(); err != nil {
		t.Fatalf("finish encoding: %v; %+v", err, finish)
	}
	facts, ok := result.MidTurn()
	if !ok {
		t.Fatal("missing native evidence")
	}
	t.Logf("host_build=%s converter_build=%s converter_lookup=%s cache_hit=%t setup=%s execution=%s stop=%s conversion=%s staged_files=%d staged_bytes=%d charged_bytes=%d longest_staged_path=%d cwd_length=%d", facts.HostBuild, facts.ConverterBuild, facts.ConverterLookup, facts.ConverterCacheHit, facts.Setup, facts.Execution, facts.Stop, facts.Conversion, facts.StagedFiles, facts.StagedBytes, facts.InputBytes, facts.LongestStagedPath, facts.WorkingDirectoryLength)
	if finish.Outcome != "passed" || finish.ClosureProof != "live" || facts.State != "closed" || facts.RunID == (uuid.UUID{}) || !facts.ReceiptComplete || runErr != nil {
		for _, artifact := range finish.Artifacts {
			if artifact.Kind == "stdout" || artifact.Kind == "stderr" {
				t.Logf("%s: %s", artifact.Kind, result.Bodies()[artifact.SHA256])
			}
		}
		t.Fatalf("contained finish=%+v native_state=%s native_run=%s error=%v", finish, facts.State, facts.RunID, runErr)
	}
	var receipt winexec.Receipt
	if err := json.Unmarshal(facts.Receipt, &receipt); err != nil || !receipt.TreeExited || !receipt.IOJoined {
		t.Fatalf("descendant not closed: %+v: %v", receipt, err)
	}
	for path, want := range before {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("private target changed: %s: %v", path, err)
		}
	}
	_ = pipe.Close()
	wait(ipcDone, "IPC no-delivery join")
	_ = listener.Close()
	wait(tcpDone, "TCP no-delivery join")
	if ipcConnections.Load() != 1 || tcpConnections.Load() != 1 {
		t.Fatalf("sandbox reached listener: ipc=%d tcp=%d", ipcConnections.Load(), tcpConnections.Load())
	}
	if f.store.Durable() != position {
		t.Fatal("mid-turn execution appended ledger records")
	}
	// Cost evidence only: reuse the already-built converter without another
	// command or sandbox launch.
	lookupStarted := time.Now()
	converters.Lock()
	cached := converters.entries[filepath.Join(f.runner.seedRoot, "t"+a.Environment.ToolchainManifestSHA256.String())]
	converters.Unlock()
	if cached != nil {
		select {
		case <-cached.done:
		case <-ctx.Done():
			t.Logf("converter_cache_hit=%s error=%v", time.Since(lookupStarted), ctx.Err())
			return
		}
		hash, _, err := fileDigest(ctx, cached.path, f.runner.limits.MaterializedBytes)
		t.Logf("converter_cache_hit=%s verified=%t error=%v", time.Since(lookupStarted), err == nil && hash == cached.digest, err)
	}
}

func TestMidTurnBuildFailure(t *testing.T) {
	t.Parallel()
	f := newGoFixture(t, "package check\n", "")
	a := captureMidTurnFixture(t, context.Background(), f, "package check\nfunc broken( {\n")
	prepared, started := 0, 0
	result, runErr := f.runner.RunMidTurn(context.Background(), a, MidTurnNotices{Prepared: func(context.Context, MidTurnInputs) error { prepared++; return nil }, Started: func(int) { started++ }})
	t.Cleanup(func() {
		if err := result.Release(); err != nil {
			t.Error(err)
		}
	})
	finish := result.Finish()
	if _, err := finish.Encode(); err != nil {
		t.Fatalf("finish encoding: %v; %+v", err, finish)
	}
	facts, ok := result.MidTurn()
	if !ok || !finish.Started || finish.Outcome != "infra_failure" || finish.Reason != "build_failed" || finish.InputIntegrity != "unavailable" || finish.Canary.State != "not_run" || facts.State != "not_started" || facts.RunID != (uuid.UUID{}) || len(facts.Receipt) != 0 || prepared != 1 || started != 0 {
		t.Fatalf("build failure: %+v native=%+v prepared=%d started=%d err=%v", finish, facts, prepared, started, runErr)
	}
	runs, err := os.ReadDir(filepath.Join(facts.Directory, "runs"))
	if err != nil || len(runs) != 0 {
		t.Fatalf("build error launched sandbox: %v %v", runs, err)
	}
	retained := false
	for _, body := range result.Bodies() {
		if bytes.Contains(body, []byte("required_test.go")) && (bytes.Contains(body, []byte("expected")) || bytes.Contains(body, []byte("syntax error"))) {
			retained = true
		}
	}
	if !retained {
		t.Fatal("compiler error missing from retained bodies")
	}
	t.Logf("host_build=%s native_state=%s", facts.HostBuild, facts.State)
}

const containedSuite = `package check
import (
 "bytes"
 "encoding/json"
 "errors"
 "fmt"
 "net"
 "os"
 "os/exec"
 "path/filepath"
 "strings"
 "syscall"
 "testing"
 "time"
)
func TestRequired(t *testing.T) {
 var targets []string
 if err:=json.Unmarshal([]byte(%q),&targets);err!=nil {t.Fatal(err)}
 for _,path:=range targets {
  if _,err:=os.ReadFile(path);!errors.Is(err,os.ErrPermission) {t.Fatalf("private read %%s: %%v",path,err)}
  f,err:=os.OpenFile(path,os.O_WRONLY,0);if f!=nil {_=f.Close()};if !errors.Is(err,os.ErrPermission) {t.Fatalf("private write %%s: %%v",path,err)}
 }
 for _,path:=range []string{%q,%q} {if _,err:=os.ReadDir(path);!errors.Is(err,os.ErrPermission){t.Fatalf("private listing %%s: %%v",path,err)}}
 pipe,err:=os.OpenFile(%q,os.O_RDWR,0);if pipe!=nil {_=pipe.Close()};if !errors.Is(err,os.ErrPermission)&&!errors.Is(err,os.ErrNotExist){t.Fatalf("owner pipe: %%v",err)}
 c,err:=net.DialTimeout("tcp4",%q,5*time.Second);if c!=nil {_=c.Close()}
 // Winsock WSAETIMEDOUT is 10060. Go's src/syscall/syscall_windows.go:221-223
 // tests Go ETIMEDOUT, not this native value; :189-194 excludes it from permission.
 const wsaETIMEDOUT = syscall.Errno(10060)
 var networkError net.Error
 var nativeError syscall.Errno
 if !errors.Is(err,os.ErrPermission)&&!(errors.As(err,&networkError)&&networkError.Timeout())&&!(errors.As(err,&nativeError)&&nativeError==wsaETIMEDOUT){t.Fatalf("network: %%v",err)}
 if strings.Contains(strings.Join(os.Args," "),"--contained-child") {fmt.Fprint(os.Stdout,"descendant-contained");os.Exit(0)}
 data,err:=os.ReadFile("subject.go");if err!=nil||string(data)!="package check\n"{t.Fatalf("copied subject: %%q %%v",data,err)}
 if err:=os.WriteFile("private-state",[]byte("private work"),0600);err!=nil{t.Fatal(err)}
 data,err=os.ReadFile("private-state");if err!=nil||string(data)!="private work"{t.Fatalf("private state: %%q %%v",data,err)}
 home,temp:=os.Getenv("CHECK_HOME"),os.Getenv("CHECK_TEMP")
 for _,dir:=range []string{home,temp} {entries,err:=os.ReadDir(dir);if err!=nil||len(entries)!=0 {t.Fatalf("fresh declared directory: %%v %%v",entries,err)}}
 if home==temp||os.Getenv("USERPROFILE")!=home{t.Fatal("run-relative directory alias")}
 if err:=os.WriteFile(filepath.Join(home,"same"),[]byte("home"),0600);err!=nil{t.Fatal(err)}
 if err:=os.WriteFile(filepath.Join(temp,"same"),[]byte("temp"),0600);err!=nil{t.Fatal(err)}
 data,err=os.ReadFile(filepath.Join(home,"same"));if err!=nil||string(data)!="home"{t.Fatalf("directories alias: %%q %%v",data,err)}
 self,err:=os.Executable();if err!=nil{t.Fatal(err)}
 child:=exec.Command(self,"-test.run=^TestRequired$","--","--contained-child")
 var output bytes.Buffer
 child.Stdin,child.Stdout,child.Stderr=os.Stdin,&output,&output
 if err:=child.Run();err!=nil||output.String()!="descendant-contained"{t.Fatalf("contained descendant: %%q %%v",output.String(),err)}
}
`

package winexec

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
	"uuid"

	"golang.org/x/sys/windows"
)

func testCommand(t *testing.T, colony string, id uuid.UUID, program string) Command {
	t.Helper()
	c, err := PrepareCommand(colony, id, program)
	if err != nil {
		t.Fatal(err)
	}
	c.Deadline = time.Now().Add(c.Limits().Wall)
	c.Collect = func(changes []CommandChange) {
		if len(changes) != 0 {
			t.Errorf("unexpected changes: %+v", changes)
		}
	}
	return c
}

func TestCommandRunsInstalledProgram(t *testing.T) {
	t.Parallel()
	colony, outside, id := t.TempDir(), t.TempDir(), uuid.NewV7()
	c := testCommand(t, colony, id, "cmd")
	c.Files = []InputFile{{Path: "edit.txt", Data: []byte("first\n")}, {Path: "remove.txt", Data: []byte("old")}, {Path: "unchanged", Data: []byte{0xff}}}
	// DEL is denied here. Move out of the copy, then point a junction
	// back at the directory containing the removed file.
	c.CmdLine = `cmd.exe /d /s /c "findstr first edit.txt && echo second>edit.txt&&echo new>created.txt&&move /Y remove.txt ..\home\removed.txt&&mklink /J link "%DWARF_WORK%\home""`
	var changes []CommandChange
	c.Collect = func(got []CommandChange) {
		job, err := openNamedJob(commandJobName(id.String()), jobQuery)
		if err != nil {
			t.Error(err)
			return
		}
		defer windows.CloseHandle(job)
		if a, err := jobAccounting(job); err != nil || a.Active != 0 || a.Total == 0 {
			t.Errorf("collection without Job zero: %+v %v", a, err)
		}
		changes = got
	}
	r, err := c.Run(context.Background())
	assertReusable(t, r, err)
	if r.Program != c.Image() || !strings.EqualFold(c.Image(), c.comspec) || !strings.Contains(string(r.Stdout), "first") || len(changes) != 3 ||
		changes[0].Path != "created.txt" || string(changes[0].Data) != "new\r\n" || changes[1].Path != "edit.txt" || string(changes[1].Data) != "second\r\n" || changes[2].Path != "remove.txt" || !changes[2].Delete {
		t.Fatalf("program=%s output=%q changes=%+v", r.Program, r.Stdout, changes)
	}
	outsideImage := filepath.Join(outside, "cmd.exe")
	data, err := os.ReadFile(c.Image())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideImage, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{outsideImage, "kernel32.dll"} {
		if _, err := PrepareCommand(colony, uuid.NewV7(), p); !errors.Is(err, ErrCommandProgram) {
			t.Fatalf("admitted %s: %v", p, err)
		}
	}
}

// The installed root is always cmd. Only the tests add a sealed companion;
// no command caller can use it as an installed image or a copy-in exception.
func commandPayloadRequest(t *testing.T, c Command, mode string) Request {
	t.Helper()
	c.CmdLine = CmdLine(`cmd.exe /d /s /c "..\..\input\payload.exe -test.run=TestWinexecPayload -- --winexec-payload ` + mode + `"`)
	r, err := c.request()
	if err != nil {
		t.Fatal(err)
	}
	r.Files = testRequest(t).Files
	return r
}

type commandProfileFixture struct {
	Private, Address, Credential, Name string
	Session                            uint32
}

// Test the same generic Windows credential type and UTF-16 blob that Core
// consumes. This test only ever queries its own random session target.
var testCredAPI = windows.NewLazySystemDLL("advapi32.dll")

func readTestCredential(name string) error {
	p := windows.StringToUTF16Ptr(name)
	var out unsafe.Pointer
	ok, _, err := testCredAPI.NewProc("CredReadW").Call(uintptr(unsafe.Pointer(p)), 1, 0, uintptr(unsafe.Pointer(&out)))
	if ok == 0 {
		return err
	}
	testCredAPI.NewProc("CredFree").Call(uintptr(out))
	return nil
}

func storeTestCredential(t *testing.T) string {
	t.Helper()
	name := "dwarf-test-" + uuid.NewV7().String()
	if err := readTestCredential(name); err != windows.ERROR_NOT_FOUND {
		t.Fatalf("target not absent: %v", err)
	}
	p := windows.StringToUTF16Ptr(name)
	blob := windows.StringToUTF16("synthetic-native-value")
	cred := struct {
		flags, kind     uint32
		target, comment *uint16
		lastWritten     windows.Filetime
		size            uint32
		blob            *uint16
		persist, count  uint32
		attributes      unsafe.Pointer
		alias, user     *uint16
	}{kind: 1, target: p, size: uint32(2 * (len(blob) - 1)), blob: &blob[0], persist: 1}
	ok, _, err := testCredAPI.NewProc("CredWriteW").Call(uintptr(unsafe.Pointer(&cred)), 0)
	runtime.KeepAlive(cred)
	if ok == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ok, _, err := testCredAPI.NewProc("CredDeleteW").Call(uintptr(unsafe.Pointer(p)), 1, 0)
		if ok == 0 || readTestCredential(name) != windows.ERROR_NOT_FOUND {
			t.Errorf("synthetic credential cleanup %s: %v", name, err)
		} else {
			t.Log("synthetic credential removed and absence checked")
		}
	})
	if err := readTestCredential(name); err != nil {
		t.Fatalf("owner could not read synthetic credential: %v", err)
	}
	return name
}

func (p commandProfileFixture) openFullJob() (windows.Handle, error) {
	prefix := `\BaseNamedObjects\`
	if p.Session != 0 {
		prefix = fmt.Sprintf(`\Sessions\%d\BaseNamedObjects\`, p.Session)
	}
	name := prefix + strings.TrimPrefix(p.Name, `Local\`)
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var job windows.Handle
	status, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtOpenJobObject").Call(uintptr(unsafe.Pointer(&job)), jobQuery, uintptr(unsafe.Pointer(&oa)))
	runtime.KeepAlive(n)
	if status != 0 {
		return 0, windows.NTStatus(status).Errno()
	}
	return job, nil
}

func commandProfilePayload(t *testing.T) {
	var p commandProfileFixture
	b, err := os.ReadFile("fixture.json")
	if err != nil || json.Unmarshal(b, &p) != nil || !strings.HasPrefix(p.Credential, "dwarf-test-") {
		t.Fatalf("invalid command fixture: %v", err)
	}
	if err := os.WriteFile("created", []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("created", "moved"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"..", ".", "fixture.json", "moved"} {
		for _, access := range []uint32{windows.WRITE_DAC, windows.WRITE_OWNER} {
			h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
			if err == nil {
				windows.CloseHandle(h)
			}
			if err != windows.ERROR_ACCESS_DENIED {
				t.Errorf("permission change access %#x on %s: %v", access, path, err)
			}
		}
	}
	if err := os.Remove("moved"); err != nil {
		t.Fatal(err)
	}
	_, private := os.ReadFile(p.Private)
	if !errors.Is(private, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("owner-only read: %v", private)
	}
	conn, tcp := net.DialTimeout("tcp", p.Address, 2*time.Second)
	if tcp == nil {
		conn.Close()
		t.Error("connected to host")
	}
	user := windows.NewLazySystemDLL("user32.dll")
	ok, _, clipboard := user.NewProc("OpenClipboard").Call(0)
	if ok != 0 {
		user.NewProc("CloseClipboard").Call()
		t.Error("opened clipboard")
	}
	cred := readTestCredential(p.Credential)
	if cred == nil {
		t.Error("read stored credential")
	}
	h, local := openNamedJob(p.Name, jobQuery)
	if local == nil {
		windows.CloseHandle(h)
		t.Error("opened own Local Job")
	}
	h, full := p.openFullJob()
	if full == nil {
		windows.CloseHandle(h)
		t.Error("opened own Job by full object name")
	}
	fmt.Printf("owner=%v tcp=%v clipboard=%v credential=%v local=%v full=%v\n", private, tcp, clipboard, cred, local, full)
}

func TestCommandProfileIsClosed(t *testing.T) {
	t.Parallel()
	colony, id := t.TempDir(), uuid.NewV7()
	owner, err := ownerSID()
	if err != nil {
		t.Fatal(err)
	}
	if err := securePath(colony, owner, "S-1-15-2-1", "FR"); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareCommand(colony, id, "cmd"); !errors.Is(err, ErrCommandStorage) {
		t.Fatalf("exposed colony admitted: %v", err)
	}
	if err := securePath(colony, owner, "", ""); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	session, err := currentSession()
	if err != nil {
		t.Fatal(err)
	}
	p := commandProfileFixture{Private: filepath.Join(colony, "private"), Address: listener.Addr().String(), Credential: storeTestCredential(t), Name: commandJobName(id.String()), Session: session}
	if err := os.WriteFile(p.Private, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	c := testCommand(t, colony, id, "cmd.exe")
	c.Files = []InputFile{{Path: "fixture.json", Data: data}}
	request := commandPayloadRequest(t, c, "command-profile")
	e, err := c.open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.observe = func(phase string, r *nativeRun) {
		if phase != "suspended_verified" {
			return
		}
		for _, open := range []func() (windows.Handle, error){p.openFullJob, func() (windows.Handle, error) { return openNamedJob(p.Name, jobQuery) }} {
			h, err := open()
			if err != nil {
				t.Errorf("owner Job control: %v", err)
				continue
			}
			if err := processInJob(r.pi.Process, h); err != nil {
				t.Error(err)
			}
			windows.CloseHandle(h)
		}
	}
	r, err := e.Run(context.Background(), request)
	assertReusable(t, r, err)
	if !strings.Contains(string(r.Stdout), "credential=") {
		t.Fatal("payload did not report")
	}
	t.Logf("owner controls succeeded; payload: %s", r.Stdout)
}

func commandHost(t *testing.T, colony, target string) {
	id, err := uuid.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	c := testCommand(t, colony, id, "cmd")
	c.Files = []InputFile{{Path: "held.txt", Data: []byte("held")}}
	reader := bufio.NewReader(os.Stdin)
	if err := testSupervisorBarrier(reader, supervisorFrame{Phase: "supervisor-ready"}); err != nil {
		t.Fatal(err)
	}
	e, err := c.open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(context.Background())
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
	r, err := e.Run(ctx, commandPayloadRequest(t, c, "command-hold"))
	t.Fatalf("host survived: %v stdout=%q stderr=%q", err, r.Stdout, r.Stderr)
}

func TestCommandHostLossIsConfirmed(t *testing.T) {
	if len(os.Args) >= 4 && os.Args[len(os.Args)-4] == "--command-recover" {
		args := os.Args[len(os.Args)-3:]
		id, err := uuid.Parse(args[1])
		if err != nil {
			t.Fatal(err)
		}
		h, err := openNamedJob(commandJobName(id.String()), jobQuery)
		if err == nil {
			windows.CloseHandle(h)
		}
		if args[2] == "absent" && err != windows.ERROR_FILE_NOT_FOUND || args[2] == "held" && err != nil {
			t.Fatalf("wrong pre-recovery name state %s: %v", args[2], err)
		}
		fmt.Printf("session-local OpenJobObjectW: %v\n", err)
		r, err := RecoverCommand(context.Background(), args[0], id)
		if err != nil || r.State != Closed || !r.ResourcesReusable {
			t.Fatalf("recovery: %+v, %v", r, err)
		}
		return
	}
	t.Run("no fence", func(t *testing.T) {
		colony, id := t.TempDir(), uuid.NewV7()
		c := testCommand(t, colony, id, "cmd")
		ctx := context.Background()
		e, err := c.open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		dir := filepath.Join(e.root, "runs", uuid.NewV7().String())
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fence.json.tmp"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if r, err := RecoverCommand(ctx, colony, id); r.State != Quarantined || !errors.Is(err, ErrBusy) {
			t.Fatalf("ignored active root lock: %+v, %v", r, err)
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		removed := func() {
			t.Helper()
			r, err := RecoverCommand(ctx, colony, id)
			if _, statErr := os.Lstat(e.root); err != nil || r.State != Closed || !r.ResourcesReusable || !os.IsNotExist(statErr) {
				t.Fatalf("fenceless slot not removed: %+v, %v, stat=%v", r, err, statErr)
			}
		}
		removed()
		// The command root can also outlive the runs folder and then
		// the root marker itself during final removal.
		slot, err := c.open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := slot.Close(); err != nil {
			t.Fatal(err)
		}
		runs := filepath.Join(e.root, "runs")
		if err := os.Remove(runs); err != nil {
			t.Fatal(err)
		}
		removed()
		if err := os.Mkdir(e.root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.root, "executor.json.tmp"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(runs, 0o700); err != nil {
			t.Fatal(err)
		}
		if r, err := RecoverCommand(ctx, colony, id); err == nil || r.State != Quarantined {
			t.Fatalf("adopted runs without a root marker: %+v, %v", r, err)
		}
		if err := os.Remove(runs); err != nil {
			t.Fatal(err)
		}
		removed()
	})
	for _, mode := range []string{"absent", "held"} {
		t.Run(mode, func(t *testing.T) {
			colony, id := t.TempDir(), uuid.NewV7()
			child := testStartSupervisor(t, colony, "command", id.String())
			testReleaseSupervisor(t, child)
			frame := testReadSupervisor(t, child)
			if frame.Phase != "held" || len(frame.PIDs) != 1 || frame.Fence.Session == nil {
				t.Fatalf("no held grandchild: %+v", frame)
			}
			job, err := openNamedJob(commandJobName(id.String()), jobQuery)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if job != 0 {
					windows.CloseHandle(job)
				}
			}()
			var processes []windows.Handle
			for _, pid := range []uint32{frame.RootPID, frame.PIDs[0]} {
				h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
				if err != nil {
					t.Fatal(err)
				}
				defer windows.CloseHandle(h)
				if state, err := windows.WaitForSingleObject(h, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) || processInJob(h, job) != nil {
					t.Fatalf("process %d not live in named Job: %d %v", pid, state, err)
				}
				processes = append(processes, h)
			}
			file := filepath.Join(frame.Receipt.WorkingDirectory, "held.txt")
			if err := os.Remove(file); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				t.Fatalf("grandchild not holding file: %v", err)
			}
			if mode == "absent" {
				if err := windows.CloseHandle(job); err != nil {
					t.Fatal(err)
				}
				job = 0
			}
			start := time.Now()
			if err := child.command.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			waitErr := child.command.Wait()
			child.waited = true
			if waitErr == nil || child.command.ProcessState == nil {
				t.Fatal("host was not killed")
			}
			root := filepath.Join(colony, "commands", id.String())
			if mode == "held" {
				path := fencePath(root, frame.Fence.RunID)
				wrong := *frame.Fence.Session + 1
				bad := frame.Fence
				bad.Session = &wrong
				if err := writeMarker(path, bad); err != nil {
					t.Fatal(err)
				}
				r, err := RecoverCommand(context.Background(), colony, id)
				if r.State != Quarantined || !errors.Is(err, ErrQuarantined) {
					t.Fatalf("accepted wrong session: %+v %v", r, err)
				}
				if a, err := jobAccounting(job); err != nil || a.Active < 3 {
					t.Fatalf("held Job not live after kill and wrong session: %+v %v", a, err)
				}
				if err := writeMarker(path, frame.Fence); err != nil {
					t.Fatal(err)
				}
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			recoverer := exec.Command(exe, "-test.run=^TestCommandHostLossIsConfirmed$", "--", "--command-recover", colony, id.String(), mode)
			recoverer.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			out, err := recoverer.CombinedOutput()
			if err != nil {
				t.Fatalf("new process: %s %v", out, err)
			}
			if job != 0 {
				if a, err := jobAccounting(job); err != nil || a.Active != 0 {
					t.Fatalf("held Job not empty: %+v %v", a, err)
				}
			}
			for _, h := range processes {
				if state, err := windows.WaitForSingleObject(h, 0); err != nil || state != windows.WAIT_OBJECT_0 {
					t.Fatalf("surviving process: %d %v", state, err)
				}
			}
			if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("command root not removed: %v", err)
			}
			t.Logf("root %d and grandchild %d held then gone; mode=%s copy removed in %v; %s", frame.RootPID, frame.PIDs[0], mode, time.Since(start), out)
		})
	}
}

package durable

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func folderFixture(t *testing.T) (FolderLocation, FolderProtection) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mkdir := func(name string) string {
		path := filepath.Join(base, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	p := FolderProtection{Colony: mkdir("colony"), Program: mkdir("program"), AppData: []string{mkdir("appdata")}}
	location, err := InspectFolder(mkdir("given"), p)
	if err != nil {
		t.Fatalf("inspect ordinary folder: %v", err)
	}
	return location, p
}

func TestFolderStaysInside(t *testing.T) {
	t.Parallel()
	location, p := folderFixture(t)
	root := location.Path
	outside := filepath.Join(p.Colony, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := []string{".git/HEAD"}
	t.Run("junction", func(t *testing.T) {
		// These two rows populate the same directory for the listing below.
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", filepath.Join(root, "shortcut"), p.Colony).CombinedOutput(); err != nil {
			t.Skipf("system refused directory junction: %v (%s)", err, out)
		}
		refused = append(refused, "shortcut/outside.txt")
	})
	t.Run("hard link", func(t *testing.T) {
		if err := os.Link(outside, filepath.Join(root, "second.txt")); err != nil {
			t.Skipf("system refused hard link: %v", err)
		}
		refused = append(refused, "second.txt")
	})
	f, err := OpenFolder(location, p)
	if err != nil {
		t.Fatal(err)
	}
	data, err := f.Read("note.txt", 6)
	if err != nil || string(data) != "inside" {
		t.Errorf("read: %q, %v", data, err)
	}
	list, err := f.List("", 20)
	if err != nil || list.Incomplete || list.Skipped != int64(len(refused)) || len(list.Entries) != 1 || list.Entries[0] != (FolderEntry{Name: "note.txt"}) {
		t.Errorf("listing: %+v, %v", list, err)
	}
	for _, path := range refused {
		data, err := f.Read(path, 100)
		if len(data) != 0 || !errors.Is(err, errFolderRefused) {
			t.Errorf("read of %s: got %d bytes, %v", path, len(data), err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if other, err := OpenFolder(location, p); !errors.Is(err, errFolderMissing) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("opening a different folder under the old name: %v", err)
	}
}

const folderTemp = ".dwarf-019b754b-22e0-7a32-8cd0-e12b12233445.tmp"

func TestFolderChangeIsCompareAndSwap(t *testing.T) {
	t.Parallel()
	location, p := folderFixture(t)
	f, err := OpenFolder(location, p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const path = "drafts/note.txt"
	old := sha256.Sum256([]byte("old"))
	fresh := sha256.Sum256([]byte("new"))
	check := func(name string, want FolderState) {
		t.Helper()
		if got, err := f.Observe(name); err != nil || got != want {
			t.Fatalf("%s: %+v, %v; want %+v", name, got, err, want)
		}
	}
	apply := func(c *FolderChange, temporary string, authorize func() bool) {
		t.Helper()
		defer c.Close()
		if changed, err := c.Apply(temporary, authorize); err != nil || !changed {
			t.Fatalf("apply: changed=%t, %v", changed, err)
		}
	}
	allow := func() bool { return true }
	c, err := f.PrepareCreate(path, "old")
	if err != nil {
		t.Fatal(err)
	}
	apply(c, folderTemp, allow)
	check(path, FolderState{true, old, 3})
	c, err = f.PrepareReplace(path, old, "new")
	if err != nil {
		t.Fatal(err)
	}
	attempted := false
	apply(c, folderTemp, func() bool {
		attempted = true
		name, err := windows.UTF16PtrFromString(filepath.Join(location.Path, path))
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("write beside compared file: %v", err)
		}
		return true
	})
	if !attempted {
		t.Fatal("replaced without the authority check")
	}
	check(path, FolderState{true, fresh, 3})
	if c, err := f.PrepareReplace(path, old, "stale"); !errors.Is(err, errFolderConflict) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("stale digest: %v", err)
	}
	check(path, FolderState{true, fresh, 3})
	c, err = f.PrepareRename(path, "final.txt", fresh)
	if err != nil {
		t.Fatal(err)
	}
	// A name taken after the comparison must not be overwritten either.
	changed, err := c.Apply("", func() bool {
		if err := os.WriteFile(filepath.Join(location.Path, "final.txt"), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		return true
	})
	c.Close()
	if changed || !errors.Is(err, errFolderConflict) {
		t.Fatalf("rename onto taken name: changed=%t, %v", changed, err)
	}
	check(path, FolderState{true, fresh, 3})
	check("final.txt", FolderState{true, old, 3})
	const destination = "archive/notes/free.txt"
	c, err = f.PrepareRename(path, destination, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(location.Path, "archive")); !errors.Is(err, os.ErrNotExist) {
		c.Close()
		t.Fatalf("destination directory before intent: %v", err)
	}
	apply(c, "", allow)
	check(path, FolderState{})
	check(destination, FolderState{true, fresh, 3})
	c, err = f.PrepareDelete(destination, fresh)
	if err != nil {
		t.Fatal(err)
	}
	apply(c, "", allow)
	check(destination, FolderState{})
}

func TestFolderKilledWriteLeavesOldOrNew(t *testing.T) {
	const file = "note.txt"
	old, fresh := strings.Repeat("old", 100000), strings.Repeat("new", 100000)
	if len(os.Args) >= 7 && os.Args[len(os.Args)-7] == "--folder-child" {
		args := os.Args[len(os.Args)-6:]
		location := FolderLocation{Path: args[1], Volume: args[2], File: args[3]}
		p := FolderProtection{Colony: args[4], Program: args[5], AppData: []string{filepath.Join(filepath.Dir(args[1]), "appdata")}}
		f, err := OpenFolder(location, p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		c, err := f.PrepareReplace(file, sha256.Sum256([]byte(old)), fresh)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		// A ready byte and an open but silent pipe let the parent kill us
		// at an exact point without sleeping or polling.
		stop := func() {
			if _, err := os.Stdout.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			var b [1]byte
			_, _ = os.Stdin.Read(b[:])
			t.Fatal("parent ended without killing child")
		}
		changed, err := c.Apply(folderTemp, func() bool {
			if args[0] == "before" {
				stop()
			}
			return true
		})
		if !changed || err != nil {
			t.Fatalf("apply: changed=%t, %v", changed, err)
		}
		stop()
		return
	}

	location, p := folderFixture(t)
	path := filepath.Join(location.Path, file)
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"before", "after"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFolderKilledWriteLeavesOldOrNew$", "-test.count=1", "--", "--folder-child", phase, location.Path, location.Volume, location.File, p.Colony, p.Program)
		cmd.Stderr = os.Stderr
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var ready [1]byte
		_, readErr := io.ReadFull(out, ready[:])
		killErr := cmd.Process.Kill()
		waitErr := cmd.Wait()
		in.Close()
		if readErr != nil || ready[0] != 1 || killErr != nil || waitErr == nil {
			t.Fatalf("%s: ready=%v read=%v kill=%v wait=%v", phase, ready, readErr, killErr, waitErr)
		}
		want := old
		if phase == "after" {
			want = fresh
		}
		f, err := OpenFolder(location, p)
		if err != nil {
			t.Fatal(err)
		}
		found, removeErr := f.RemoveTemporary(file, folderTemp)
		f.Close()
		if removeErr != nil || found != (phase == "before") {
			t.Fatalf("%s: surviving temporary file=%t, %v", phase, found, removeErr)
		}
		if _, err := os.Stat(filepath.Join(location.Path, folderTemp)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: temporary file after recovery: %v", phase, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("%s: not the complete expected file; got %d bytes, %v", phase, len(data), err)
		}
	}
}

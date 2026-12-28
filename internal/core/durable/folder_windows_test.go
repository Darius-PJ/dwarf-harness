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
	// Inspect the shared fixture before the given directory is moved.
	t.Run("protected colony", func(t *testing.T) {
		inside := filepath.Join(p.Colony, "history")
		if err := os.Mkdir(inside, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectFolder(inside, p); !errors.Is(err, errFolderDenied) {
			t.Fatalf("give inside colony: %v", err)
		}
	})
	t.Run("repository-shaped folder", func(t *testing.T) {
		repo := root + "-bare"
		for _, dir := range []string{"objects", "refs"} {
			if err := os.MkdirAll(filepath.Join(repo, dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(repo, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectFolder(repo, p); !errors.Is(err, errFolderDenied) {
			t.Fatalf("give repository data: %v", err)
		}
	})
	t.Run("missing repository", func(t *testing.T) {
		protected := p
		protected.Repositories = []string{root + "-gone"}
		if got, err := InspectFolder(root, protected); err != nil || got != location {
			t.Fatalf("ordinary give beside a missing repository: %+v, %v", got, err)
		}
		protected.Repositories = append(protected.Repositories, root)
		if _, err := InspectFolder(root, protected); !errors.Is(err, errFolderDenied) {
			t.Fatalf("give an existing repository listed after a missing one: %v", err)
		}
	})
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
	if err != nil || list.Incomplete || list.Skipped != int64(len(refused)) || len(list.Entries) != 1 || list.Entries[0] != (FolderEntry{Name: "note.txt", Bytes: 6}) {
		t.Errorf("listing: %+v, %v", list, err)
	}
	for _, path := range refused {
		data, err := f.Read(path, 100)
		if len(data) != 0 || !errors.Is(err, errFolderRefused) {
			t.Errorf("read of %s: got %d bytes, %v", path, len(data), err)
		}
	}
	t.Run("binary command input", func(t *testing.T) {
		const body = "\x00\xff"
		if err := os.WriteFile(filepath.Join(root, "input.bin"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if data, err := f.ReadCommandFile("input.bin", 2); err != nil || string(data) != body {
			t.Fatalf("command copy: %x, %v", data, err)
		}
		if data, err := f.ReadCommandFile("input.bin", 1); len(data) != 0 || !errors.Is(err, errFolderTooLarge) {
			t.Fatalf("oversize copy: %x, %v", data, err)
		}
		if data, err := f.Read("input.bin", 2); len(data) != 0 || !errors.Is(err, errFolderNotText) {
			t.Fatalf("binary text disclosure: %x, %v", data, err)
		}
	})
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
	check := func(t *testing.T, name string, want FolderState) {
		t.Helper()
		if got, err := f.Observe(name); err != nil || got != want {
			t.Fatalf("%s: %+v, %v; want %+v", name, got, err, want)
		}
	}
	apply := func(t *testing.T, c *FolderChange, temporary string, authorize func() bool) {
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
	apply(t, c, folderTemp, allow)
	check(t, path, FolderState{true, old, 3})
	t.Run("create onto taken name", func(t *testing.T) {
		c, err := f.PrepareCreate(path, "new")
		if c != nil {
			c.Close()
		}
		if !errors.Is(err, errFolderConflict) {
			t.Fatalf("create over existing file: %v", err)
		}
		check(t, path, FolderState{true, old, 3})
	})
	t.Run("authority revoked", func(t *testing.T) {
		c, err := f.PrepareReplace(path, old, "new")
		if err != nil {
			t.Fatal(err)
		}
		called := false
		changed, err := c.Apply(folderTemp, func() bool {
			called = true
			return false
		})
		c.Close()
		if !called || changed || err != nil {
			t.Fatalf("refused change: called=%t, changed=%t, %v", called, changed, err)
		}
		check(t, path, FolderState{true, old, 3})
		if _, err := os.Stat(filepath.Join(location.Path, "drafts", folderTemp)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary file after refusal: %v", err)
		}
	})
	c, err = f.PrepareReplace(path, old, "new")
	if err != nil {
		t.Fatal(err)
	}
	attempted := false
	apply(t, c, folderTemp, func() bool {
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
	check(t, path, FolderState{true, fresh, 3})
	if c, err := f.PrepareReplace(path, old, "stale"); !errors.Is(err, errFolderConflict) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("stale digest: %v", err)
	}
	check(t, path, FolderState{true, fresh, 3})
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
	check(t, path, FolderState{true, fresh, 3})
	check(t, "final.txt", FolderState{true, old, 3})
	const destination = "archive/notes/free.txt"
	c, err = f.PrepareRename(path, destination, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(location.Path, "archive")); !errors.Is(err, os.ErrNotExist) {
		c.Close()
		t.Fatalf("destination directory before intent: %v", err)
	}
	apply(t, c, "", allow)
	check(t, path, FolderState{})
	check(t, destination, FolderState{true, fresh, 3})
	c, err = f.PrepareDelete(destination, fresh)
	if err != nil {
		t.Fatal(err)
	}
	apply(t, c, "", allow)
	check(t, destination, FolderState{})

	t.Run("one-character name", func(t *testing.T) {
		// Exercise both ways to install a single UTF-16 unit, independently.
		create, err := f.PrepareCreate("a", "new")
		if err != nil {
			t.Fatal(err)
		}
		changed, err := create.Apply(folderTemp, allow)
		create.Close()
		if !changed || err != nil {
			t.Errorf("create a: changed=%t, %v", changed, err)
		}
		move, err := f.PrepareRename("final.txt", "drafts/a", old)
		if err != nil {
			t.Fatal(err)
		}
		changed, err = move.Apply("", allow)
		move.Close()
		if !changed || err != nil {
			t.Errorf("rename to drafts/a: changed=%t, %v", changed, err)
		}
		check(t, "a", FolderState{true, fresh, 3})
		check(t, "drafts/a", FolderState{true, old, 3})
		check(t, "final.txt", FolderState{})
	})
	t.Run("empty file", func(t *testing.T) {
		const name = "empty.txt"
		empty := sha256.Sum256(nil)
		c, err := f.PrepareCreate(name, "")
		if err != nil {
			t.Fatal(err)
		}
		apply(t, c, folderTemp, allow)
		check(t, name, FolderState{true, empty, 0})
		c, err = f.PrepareReplace(name, empty, "new")
		if err != nil {
			t.Fatal(err)
		}
		apply(t, c, folderTemp, allow)
		check(t, name, FolderState{true, fresh, 3})
		c, err = f.PrepareReplace(name, fresh, "")
		if err != nil {
			t.Fatal(err)
		}
		apply(t, c, folderTemp, allow)
		check(t, name, FolderState{true, empty, 0})
		c, err = f.PrepareDelete(name, empty)
		if err != nil {
			t.Fatal(err)
		}
		apply(t, c, "", allow)
		check(t, name, FolderState{})
	})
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

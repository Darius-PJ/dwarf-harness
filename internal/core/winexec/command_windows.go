package winexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"
	"uuid"

	"golang.org/x/sys/windows"
)

type commandTarget struct {
	colony, image, path, comspec string
	id                           uuid.UUID
}

// PrepareCommand checks storage and selects the image before Core records
// its request. It neither creates the command root nor starts a process.
func PrepareCommand(colony string, id uuid.UUID, program string) (Command, error) {
	if !canonicalID(id.String()) {
		return Command{}, ErrInvalid
	}
	if err := checkCommandStorage(colony); err != nil {
		return Command{}, err
	}
	dirs, roots, err := commandDirectories()
	if err != nil {
		return Command{}, errors.Join(ErrCommandProgram, err)
	}
	program = filepath.FromSlash(program)
	if program == "" || !utf8.ValidString(program) {
		return Command{}, ErrCommandProgram
	}
	if filepath.Ext(program) == "" {
		program += ".exe"
	}
	if !strings.EqualFold(filepath.Ext(program), ".exe") {
		return Command{}, ErrCommandProgram
	}
	c := Command{commandTarget: commandTarget{
		colony: colony, id: id, path: strings.Join(dirs, ";"), comspec: filepath.Join(dirs[0], "cmd.exe"),
	}}
	search := dirs
	if canonicalDrivePath(program) {
		search = []string{""}
	} else if !filepath.IsLocal(program) || filepath.Base(program) != program || strings.ContainsAny(program, `:\`) {
		return Command{}, ErrCommandProgram
	}
	for _, dir := range search {
		candidate := filepath.Join(dir, program)
		if !underCommandRoots(candidate, roots) {
			return Command{}, ErrCommandProgram
		}
		h, final, err := commandPath(candidate, false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Command{}, errors.Join(ErrCommandProgram, err)
		}
		if err := closeOwnedHandle("CloseHandle.image", h); err != nil {
			return Command{}, err
		}
		if !underCommandRoots(final, roots) || !strings.EqualFold(filepath.Ext(final), ".exe") {
			return Command{}, ErrCommandProgram
		}
		c.image = final
		return c, nil
	}
	return Command{}, ErrCommandProgram
}

func underCommandRoots(path string, roots []string) bool {
	for _, root := range roots {
		if len(path) >= len(root) && strings.EqualFold(path[:len(root)], root) && (len(path) == len(root) || path[len(root)] == '\\') {
			return true
		}
	}
	return false
}

func commandDirectories() ([]string, []string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, nil, err
	}
	win, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return nil, nil, err
	}
	roots := []string{win}
	for _, folder := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86} {
		root, err := windows.KnownFolderPath(folder, 0)
		if err != nil {
			return nil, nil, err
		}
		roots = append(roots, root)
	}
	dirs := []string{system, win, filepath.Join(system, `WindowsPowerShell\v1.0`)}
	for _, path := range filepath.SplitList(os.Getenv("PATH")) {
		path = filepath.Clean(path)
		if !canonicalDrivePath(path) || !underCommandRoots(path, roots) || strings.Contains(path, ";") {
			continue
		}
		h, final, err := commandPath(path, true)
		if err != nil {
			continue
		}
		if err := closeOwnedHandle("CloseHandle.PATH", h); err != nil {
			return nil, nil, err
		}
		if underCommandRoots(final, roots) && !strings.Contains(final, ";") && !slices.ContainsFunc(dirs, func(d string) bool { return strings.EqualFold(d, final) }) {
			dirs = append(dirs, final)
		}
	}
	return dirs, roots, nil
}

// Resolve the final handle name, not the spelling of a PATH entry or a
// junction. Executables stay pinned against writes and deletion at launch.
func commandPath(path string, directory bool) (windows.Handle, string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, "", err
	}
	access := uint32(windows.GENERIC_READ)
	flags, share := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT), uint32(windows.FILE_SHARE_READ)
	if directory {
		access = windows.FILE_READ_ATTRIBUTES
		flags, share = windows.FILE_FLAG_BACKUP_SEMANTICS, share|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, "", err
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(h, &info)
	if err != nil || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return 0, "", errors.Join(ErrCommandProgram, err, windows.CloseHandle(h))
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || n >= uint32(len(buf)) {
		return 0, "", errors.Join(ErrCommandProgram, err, windows.CloseHandle(h))
	}
	final := strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
	if !canonicalDrivePath(final) {
		return 0, "", errors.Join(ErrCommandProgram, windows.CloseHandle(h))
	}
	return h, final, nil
}

func (c Command) pinImage() (windows.Handle, error) {
	h, final, err := commandPath(c.image, false)
	if err != nil {
		return 0, errors.Join(ErrCommandProgram, err)
	}
	if final != c.image {
		return 0, errors.Join(ErrCommandProgram, closeOwnedHandle("CloseHandle.image", h))
	}
	return h, nil
}

func (c Command) request() (Request, error) {
	limits := c.Limits()
	if !canonicalID(c.id.String()) || c.image == "" || c.Deadline.IsZero() || limits.Wall < time.Second || limits.Wall > 120*time.Second || c.Collect == nil {
		return Request{}, ErrInvalid
	}
	if c.CmdLine != "" && (len(c.Args) != 0 || !strings.EqualFold(c.image, c.comspec) || strings.ContainsAny(string(c.CmdLine), "\r\n")) {
		return Request{}, ErrInvalid
	}
	home := TreePath{Tree: "work", Path: "home"}
	ext := ".COM;.EXE;.BAT;.CMD"
	r := Request{Program: c.image, Args: c.Args, Deadline: c.Deadline, Limits: limits, command: &c,
		Directory: TreePath{Tree: "work", Path: "c"},
		Variables: []Variable{{Name: "PATH", Value: &c.path}, {Name: "PATHEXT", Value: &ext}, {Name: "ComSpec", Value: &c.comspec},
			{Name: "USERPROFILE", Path: &home}, {Name: "HOME", Path: &home}, {Name: "APPDATA", Path: &home}},
		WorkSeeds: []InputFile{{Path: "c", Directory: true}, {Path: "home", Directory: true}, {Path: "temp", Directory: true}}}
	var total uint64
	var files int
	for _, f := range c.Files {
		if !validInputPath(f.Path) {
			return Request{}, ErrInvalid
		}
		if !f.Directory {
			size := uint64(len(f.Data))
			if f.Source != nil {
				size = f.Source.Bytes
			}
			files++
			if size > CommandFileBytes || files > CommandInputFiles || total+size > CommandInputBytes {
				return Request{}, ErrCommandInput
			}
			total += size
		}
		f.Path = "c/" + f.Path
		r.WorkSeeds = append(r.WorkSeeds, f)
	}
	return r, nil
}

func (c Command) open(ctx context.Context) (*Executor, error) {
	if err := checkCommandStorage(c.colony); err != nil {
		return nil, err
	}
	parent := filepath.Join(c.colony, "commands")
	if err := os.Mkdir(parent, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	return openExecutor(ctx, filepath.Join(parent, c.id.String()), nil, &namedSlot{id: c.id})
}

// Run creates a fresh one-command slot. Like Executor.Run it neither retries
// a launch nor converts a nonzero natural exit to a stop.
func (c Command) Run(ctx context.Context) (Receipt, error) {
	r, err := c.request()
	if err != nil {
		return Receipt{}, err
	}
	e, err := c.open(ctx)
	if err != nil {
		return Receipt{}, err
	}
	receipt, runErr := e.Run(ctx, r)
	closeErr := e.Close()
	if closeErr == nil && (receipt.ResourcesReusable || receipt.State == NotAdmitted) {
		closeErr = removeCommandRoot(e.root)
	}
	if closeErr != nil {
		receipt.ResourcesReusable = false
	}
	return receipt, errors.Join(runErr, closeErr)
}

// A crash before a marker rename, or after its final unlink, can leave
// only the temporary file and (for the root marker) the slot lock. Never
// infer closure from a missing marker alongside a copy or other contents.
func commandRemnants(dir string, allowed ...string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.Join(ErrQuarantined, err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !slices.Contains(allowed, entry.Name()) {
			return ErrQuarantined
		}
	}
	return nil
}

// Only the empty slot and its three known entries remain after cleanup.
// Never recursively delete a directory for which we have no fence.
func removeCommandRoot(root string) error {
	for _, path := range []string{"runs", "lock", "executor.json", ""} {
		if err := os.Remove(filepath.Join(root, path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrCleanupPending, err)
		}
	}
	return nil
}

// RecoverCommand never starts or collects a command. The caller must hold
// the colony's exclusive recovery authority for the recorded command ID.
func RecoverCommand(ctx context.Context, colony string, id uuid.UUID) (Recovery, error) {
	result := Recovery{RootID: id, State: Quarantined}
	if !canonicalID(id.String()) || ctx == nil {
		return result, ErrInvalid
	}
	root := filepath.Join(colony, "commands", id.String())
	if err := checkLocalRoot(colony); err != nil {
		return result, err
	}
	if err := checkLocalRoot(filepath.Dir(root)); err != nil {
		return result, err
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		result.State, result.ResourcesReusable = Closed, true
		return result, nil
	}
	e, err := openExecutor(ctx, root, &id, &namedSlot{id: id})
	if err != nil {
		if errors.Is(err, ErrCleanupPending) && !errors.Is(err, ErrQuarantined) {
			result.State = Closed
		}
		return result, err
	}
	result.State = Closed
	if err = e.Close(); err == nil {
		err = removeCommandRoot(e.root)
	}
	result.ResourcesReusable = err == nil
	return result, err
}

// Called only under the executor-root lock after checking the named fence
// against the expected slot identity. Local names are session-relative.
func confirmNamedJob(ctx context.Context, path string, f *runFence) error {
	session, err := currentSession()
	if err != nil || f.Session == nil || *f.Session != session {
		return errors.Join(ErrQuarantined, err)
	}
	job, err := openNamedJob(f.JobName, jobQuery|jobTerminate)
	switch err {
	case windows.ERROR_FILE_NOT_FOUND:
		f.Proof = "named_job_absent"
	case nil:
		err = endCommandJob(ctx, job)
		if err := errors.Join(err, closeOwnedHandle("CloseHandle.recovery", job)); err != nil {
			return err
		}
		f.Proof = "named_job_empty"
	default:
		return nativeError("OpenJobObjectW", err)
	}
	f.State = "closed"
	if err := unlink(ctx, path+".tmp"); err != nil {
		return err
	}
	return writeMarker(path, *f)
}

func endCommandJob(ctx context.Context, job windows.Handle) error {
	if err := windows.TerminateJobObject(job, 1); err != nil {
		return nativeError("TerminateJobObject", err)
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		a, err := jobAccounting(job)
		if err != nil || a.Active == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// The command may replace any entry below work with a junction. Open one
// component relative to an already checked directory, without backup intent,
// delete sharing, link traversal, cloud recall or a path-based second open.
func copyChild(parent windows.Handle, name string) (*os.File, windows.ByHandleFileInformation, error) {
	return openChild(parent, name, 0)
}

func openChild(parent windows.Handle, name string, extraAccess uint32) (*os.File, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	n, err := windows.NewNTUnicodeString(name)
	if err != nil || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/:`) {
		return nil, info, ErrInvalid
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: n}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, windows.FILE_READ_ATTRIBUTES|windows.FILE_READ_DATA|windows.SYNCHRONIZE|extraAccess, &oa, &status, nil, 0,
		windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_NO_RECALL|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return nil, info, err
	}
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, info, errors.Join(err, windows.CloseHandle(h))
	}
	return os.NewFile(uintptr(h), name), info, nil
}

func singleStream(h windows.Handle) (bool, error) {
	var stream struct {
		next, length     uint32
		size, allocation int64
		name             [8]uint16
	}
	err := windows.GetFileInformationByHandleEx(h, windows.FileStreamInfo, (*byte)(unsafe.Pointer(&stream)), uint32(unsafe.Sizeof(stream)))
	if err == windows.ERROR_MORE_DATA || err == windows.ERROR_INSUFFICIENT_BUFFER {
		return false, nil
	}
	return stream.next == 0 && stream.length == 14 && windows.UTF16ToString(stream.name[:7]) == "::$DATA", err
}

type commandWalk struct {
	ctx       context.Context
	remaining map[string]InputFile
	skipped   map[string]bool
	changes   []CommandChange
	entries   int
	bytes     uint64
}

func (w *commandWalk) add(change CommandChange, size uint64) error {
	name := strings.ToUpper(change.Path)
	if before, ok := w.remaining[name]; ok {
		if before.Source != nil {
			size += before.Source.Bytes
		} else {
			size += uint64(len(before.Data))
		}
		delete(w.remaining, name)
	}
	if len(w.changes) >= commandReturnFiles || size > commandReturnBytes-w.bytes {
		return ErrCommandReturn
	}
	w.bytes += size
	w.changes = append(w.changes, change)
	return nil
}

// A skipped subtree is not evidence of deletion, even if it replaced an
// ordinary copied directory. New links themselves are not candidates.
func (w *commandWalk) refuse(path string) error {
	if path == "" {
		return ErrInvalidRoot
	}
	w.skipped[strings.ToUpper(path)] = true
	return nil
}

func (w *commandWalk) missing(name, path string) error {
	if len(w.skipped) != 0 {
		for {
			if w.skipped[name] {
				return w.add(CommandChange{Path: path, Cause: "path_refused"}, 0)
			}
			i := strings.LastIndexByte(name, '/')
			if i < 0 {
				break
			}
			name = name[:i]
		}
	}
	return w.add(CommandChange{Path: path, Delete: true}, 0)
}

func (w *commandWalk) visit(parent windows.Handle, name, path string) (err error) {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	f, info, err := copyChild(parent, name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_RECALL_ON_OPEN|windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS) != 0 {
		return w.refuse(path)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		prefix := path
		if prefix != "" {
			prefix += "/"
		}
		for {
			names, readErr := f.Readdirnames(128)
			for _, child := range names {
				w.entries++
				if w.entries > commandWalkEntries {
					return ErrCommandReturn
				}
				if err := w.visit(windows.Handle(f.Fd()), child, prefix+child); err != nil {
					return err
				}
			}
			if readErr == io.EOF {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	if path == "" {
		return ErrInvalidRoot
	}
	one, err := singleStream(windows.Handle(f.Fd()))
	if err != nil {
		return err
	}
	if info.NumberOfLinks != 1 || !one {
		return w.refuse(path)
	}
	nameKey := strings.ToUpper(path)
	before, copied := w.remaining[nameKey]
	if copied {
		// A change of case alone must not become a create and a delete
		// of the same Windows file. Keep the original authorized spelling.
		path = before.Path
	}
	size := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
	if size > CommandFileBytes {
		return w.add(CommandChange{Path: path, Cause: "too_large"}, size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(f, data); err != nil {
		return err
	}
	if copied && (before.Source == nil && bytes.Equal(before.Data, data) || before.Source != nil && before.Source.SHA256 == sha256.Sum256(data)) {
		delete(w.remaining, nameKey)
		return nil
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return w.add(CommandChange{Path: path, Cause: "not_text"}, size)
	}
	return w.add(CommandChange{Path: path, Data: data}, size)
}

func (c Command) collect(directory string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandCollectionTime)
	defer cancel()
	w := commandWalk{ctx: ctx, remaining: make(map[string]InputFile, len(c.Files)), skipped: make(map[string]bool)}
	for _, file := range c.Files {
		if !file.Directory {
			name := strings.ToUpper(file.Path)
			if _, exists := w.remaining[name]; exists {
				return ErrInvalid
			}
			w.remaining[name] = file
		}
	}
	work, err := openDirectory(filepath.Dir(directory), false)
	if err != nil {
		return err
	}
	err = w.visit(work.Handle, "c", "")
	if err := errors.Join(err, closeOwnedHandle("CloseHandle.work", work.Handle)); err != nil {
		return err
	}
	for name, before := range w.remaining {
		if err := w.missing(name, before.Path); err != nil {
			return err
		}
	}
	slices.SortFunc(w.changes, func(a, b CommandChange) int { return strings.Compare(a.Path, b.Path) })
	if err := ctx.Err(); err != nil {
		return err
	}
	c.Collect(w.changes)
	return nil
}

package durable

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
	"unsafe"
	"uuid"

	"golang.org/x/sys/windows"
)

var (
	errFolderInvalid  = &FolderError{Cause: "folder_path_invalid"}
	errFolderDenied   = &FolderError{Cause: "folder_not_allowed"}
	errFolderMissing  = &FolderError{Cause: "folder_missing"}
	errFolderAbsent   = &FolderError{Cause: "folder_file_absent"}
	errFolderRefused  = &FolderError{Cause: "folder_path_refused"}
	errFolderOffline  = &FolderError{Cause: "folder_not_local"}
	errFolderNotText  = &FolderError{Cause: "folder_not_text"}
	errFolderTooLarge = &FolderError{Cause: "folder_not_text", TooLarge: true}
	errFolderSpecial  = &FolderError{Cause: "folder_file_special"}
	errFolderInUse    = &FolderError{Cause: "folder_in_use"}
	errFolderConflict = &FolderError{Cause: "folder_conflict"}
	errFolderFailed   = &FolderError{Cause: "folder_failed"}
)

const (
	shareDirectory = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	shareAll       = shareDirectory | windows.FILE_SHARE_DELETE
	dirAccess      = windows.FILE_READ_ATTRIBUTES | windows.FILE_TRAVERSE
	fileAddFile    = 0x2 // FILE_ADD_FILE on a directory
	addAccess      = dirAccess | windows.FILE_LIST_DIRECTORY | fileAddFile
	volumeGUID     = 1 // VOLUME_NAME_GUID for GetFinalPathNameByHandle
)

// Folder owns the directory handle for one call. Keep it open until all
// work (including any prepared change) is closed. Do not share across calls.
type Folder struct {
	root      windows.Handle
	protected map[fileID]bool
}

// FILE_ID_INFO, including the full 64-bit volume serial.
type fileID struct {
	volume uint64
	file   [16]byte
}

func identity(h windows.Handle) (fileID, error) {
	var id fileID
	if windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))) != nil || id.file == [16]byte{} {
		return fileID{}, errFolderFailed
	}
	return id, nil
}

func folderIO(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		err = status.Errno()
	}
	switch err {
	case nil:
		return nil
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND:
		return errFolderAbsent
	case windows.ERROR_ALREADY_EXISTS, windows.ERROR_FILE_EXISTS:
		return errFolderConflict
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_WRITE_PROTECT:
		return errFolderInUse
	case windows.ERROR_FILE_OFFLINE, windows.ERROR_CLOUD_FILE_PROVIDER_NOT_RUNNING, windows.ERROR_CLOUD_FILE_NETWORK_UNAVAILABLE:
		return errFolderOffline
	case windows.ERROR_DIRECTORY, windows.ERROR_INVALID_NAME, windows.ERROR_FILENAME_EXCED_RANGE, windows.ERROR_CANT_ACCESS_FILE:
		return errFolderRefused
	default:
		return errFolderFailed
	}
}

// ntOpen takes one component relative to a checked parent, or an absolute
// NT name for the start of a walk. An empty component reopens the parent.
// Never use backup intent, even for directories.
func ntOpen(parent windows.Handle, name string, access, share, disposition, options uint32) (windows.Handle, error) {
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, errFolderRefused
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	// FILE_DIRECTORY_FILE rejects FILE_OPEN_NO_RECALL. Directory-only
	// opens request metadata and traversal, never a listing before check.
	if options&windows.FILE_DIRECTORY_FILE == 0 {
		options |= windows.FILE_OPEN_NO_RECALL
	}
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &oa, &status, nil, 0, share, disposition,
		options|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return 0, folderIO(err)
	}
	return h, nil
}

func openChild(parent windows.Handle, name string, access, share uint32) (windows.Handle, error) {
	return ntOpen(parent, name, access|windows.FILE_READ_ATTRIBUTES, share, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT)
}

func absoluteDir(path string, options uint32) (windows.Handle, error) {
	if !filepath.IsAbs(path) || !utf8.ValidString(path) {
		return 0, errFolderInvalid
	}
	p, err := extendedPath(path)
	if err != nil {
		return 0, errFolderInvalid
	}
	name := `\??\` + windows.UTF16PtrToString(p)[4:]
	return ntOpen(0, name, dirAccess, shareAll, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|options)
}

func finalName(h windows.Handle, flags uint32) (string, error) {
	b := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &b[0], uint32(len(b)), flags)
		if err != nil || n == 0 || n > 32768 {
			return "", errFolderRefused
		}
		if n < uint32(len(b)) {
			return windows.UTF16ToString(b[:n]), nil
		}
		b = make([]uint16, n+1)
	}
}

func temporaryName(name string) bool {
	const prefix, suffix = ".dwarf-", ".tmp"
	if len(name) != len(prefix)+36+len(suffix) || !strings.EqualFold(name[:len(prefix)], prefix) || !strings.EqualFold(name[len(name)-len(suffix):], suffix) {
		return false
	}
	_, err := uuid.Parse(name[len(prefix) : len(prefix)+36])
	return err == nil
}

func validPart(name string) bool {
	if !filepath.IsLocal(name) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || !utf8.ValidString(name) ||
		strings.ContainsAny(name, `<>:"/\|?*`) || strings.EqualFold(name, ".git") || temporaryName(name) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			return false
		}
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	return !(len(base) == 4 && (base[:3] == "COM" || base[:3] == "LPT") && base[3] >= '0' && base[3] <= '9')
}

// checkHandle runs before reading data or enumerating children. Cloud tags
// 0x9000001a through 0x9000f01a vary only in bits 12..15.
func checkHandle(h windows.Handle, name string) (windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return info, folderIO(err)
	}
	a := info.FileAttributes
	if a&(windows.FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_RECALL_ON_OPEN|windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS) != 0 {
		return info, errFolderOffline
	}
	if a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		var tag struct{ attributes, tag uint32 }
		if windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))) != nil || tag.tag&^0xf000 != 0x9000001a {
			return info, errFolderRefused
		}
	}
	if a&windows.FILE_ATTRIBUTE_DEVICE != 0 || a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 && info.NumberOfLinks != 1 {
		return info, errFolderRefused
	}
	if name != "" {
		path, err := finalName(h, 0)
		if err != nil || !strings.EqualFold(filepath.Base(path), name) {
			return info, errFolderRefused
		}
	}
	return info, nil
}

// A bare repository need not be called .git. Probe only the metadata of
// the three markers, never the contents of a possible repository or link.
func checkGit(dir windows.Handle) error {
	for _, marker := range []string{"HEAD", "objects", "refs"} {
		h, err := openChild(dir, marker, 0, shareAll)
		if err == errFolderAbsent {
			return nil
		}
		if err != nil {
			return err
		}
		var info windows.ByHandleFileInformation
		err = windows.GetFileInformationByHandle(h, &info)
		if windows.CloseHandle(h) != nil || err != nil {
			return errFolderFailed
		}
		if (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != (marker != "HEAD") {
			return nil
		}
	}
	return errFolderRefused
}

// FolderAppData returns the current account's Local, LocalLow and Roaming
// directories. Do not substitute environment variables or omit a failed one.
func FolderAppData() ([]string, error) {
	var paths []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_LocalAppData, windows.FOLDERID_LocalAppDataLow, windows.FOLDERID_RoamingAppData} {
		path, err := windows.KnownFolderPath(id, 0)
		if err != nil || path == "" {
			return nil, errFolderDenied
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// The identities exclude entry even through a different spelling. Compare
// the normalized volume paths of opened handles for the converse rule: the
// given folder must not contain any of these places, except repositories.
func protection(p FolderProtection, root windows.Handle) (map[fileID]bool, error) {
	if p.Colony == "" || p.Program == "" || len(p.AppData) == 0 {
		return nil, errFolderDenied
	}
	base, err := finalName(root, volumeGUID)
	if err != nil {
		return nil, errFolderUnsupported
	}
	base = strings.ToUpper(base) + `\`
	blocked := make(map[fileID]bool)
	for _, group := range []struct {
		paths      []string
		denyBelow  bool
		repository bool
	}{
		{paths: []string{p.Colony}, denyBelow: true},
		{paths: p.AppData, denyBelow: true},
		{paths: []string{p.Program}},
		{paths: p.Repositories, denyBelow: true, repository: true},
	} {
		for _, path := range group.paths {
			// Resolve trusted locations as the host sees them, including any
			// redirection. No caller-supplied child is opened this way.
			h, err := absoluteDir(path, 0)
			// A missing repository has no identity to protect. Check it
			// again on the next open; all other failures still refuse.
			if group.repository && err == errFolderAbsent {
				continue
			}
			if err != nil {
				return nil, errFolderDenied
			}
			id, err := identity(h)
			if err == nil && !group.repository {
				var full string
				full, err = finalName(h, volumeGUID)
				if strings.HasPrefix(strings.ToUpper(full)+`\`, base) {
					err = errFolderDenied
				}
			}
			if windows.CloseHandle(h) != nil || err != nil {
				return nil, errFolderDenied
			}
			blocked[id] = blocked[id] || group.denyBelow
		}
	}
	return blocked, nil
}

func localNTFS(h windows.Handle) bool {
	var fs [32]uint16
	if windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))) != nil || windows.UTF16ToString(fs[:]) != "NTFS" {
		return false
	}
	// SMB does not expose a local volume GUID, even through a drive letter.
	full, err := finalName(h, volumeGUID)
	return err == nil && strings.HasPrefix(full, `\\?\Volume{`)
}

// resolveGive accepts Windows spellings (including a short name or SUBST)
// but not a junction on the way. The resulting real path is walked again
// from its own volume root before it can be recorded.
func resolveGive(path string) (FolderLocation, error) {
	if !filepath.IsAbs(path) || !utf8.ValidString(path) || strings.IndexByte(path, 0) >= 0 {
		return FolderLocation{}, errFolderInvalid
	}
	path = filepath.Clean(path)
	volume := filepath.VolumeName(path)
	h, err := absoluteDir(volume+`\`, windows.FILE_OPEN_REPARSE_POINT)
	if err != nil {
		return FolderLocation{}, errFolderInvalid
	}
	defer func() { windows.CloseHandle(h) }()
	if !localNTFS(h) {
		return FolderLocation{}, errFolderUnsupported
	}
	if _, err := checkHandle(h, ""); err != nil {
		return FolderLocation{}, errFolderDenied
	}
	rel := strings.TrimPrefix(path[len(volume):], `\`)
	if rel != "" {
		for _, part := range strings.Split(rel, `\`) {
			if !validPart(part) {
				return FolderLocation{}, errFolderDenied
			}
			next, err := ntOpen(h, part, dirAccess, shareAll, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT)
			if err != nil {
				return FolderLocation{}, errFolderInvalid
			}
			windows.CloseHandle(h)
			h = next
			if _, err := checkHandle(h, ""); err != nil {
				return FolderLocation{}, errFolderDenied
			}
		}
	}
	full, err := finalName(h, 0)
	if err != nil || !strings.HasPrefix(full, `\\?\`) || len(full) < 7 || full[5:7] != `:\` {
		return FolderLocation{}, errFolderUnsupported
	}
	path = strings.ToUpper(full[4:5]) + full[5:]
	id, err := identity(h)
	if err != nil || len(path) <= 3 || len(path) > FolderPathBytes {
		return FolderLocation{}, errFolderDenied
	}
	return FolderLocation{path, fmt.Sprintf("%016x", id.volume), fmt.Sprintf("%x", id.file)}, nil
}

// InspectFolder resolves a give and checks all exclusions without writing.
func InspectFolder(path string, p FolderProtection) (FolderLocation, error) {
	location, err := resolveGive(path)
	if err != nil {
		return FolderLocation{}, err
	}
	f, err := OpenFolder(location, p)
	if err != nil {
		return FolderLocation{}, errFolderDenied
	}
	if err := f.Close(); err != nil {
		return FolderLocation{}, errFolderDenied
	}
	return location, nil
}

// OpenFolder re-establishes the grant from the drive root for this call.
// Ancestors above it need not remain open. No child is reached via the
// absolute path, including after an ancestor has moved.
func OpenFolder(location FolderLocation, p FolderProtection) (*Folder, error) {
	path := location.Path
	if len(path) <= 3 || len(path) > FolderPathBytes || path[0] < 'A' || path[0] > 'Z' || path[1:3] != `:\` {
		return nil, errFolderMissing
	}
	h, err := absoluteDir(path[:3], windows.FILE_OPEN_REPARSE_POINT)
	if err != nil {
		return nil, errFolderMissing
	}
	defer func() {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}()
	if !localNTFS(h) {
		return nil, errFolderMissing
	}
	var ancestors []fileID
	parts := strings.Split(path[3:], `\`)
	for i := 0; ; i++ {
		name := ""
		if i > 0 {
			name = parts[i-1]
		}
		id, err := identity(h)
		if err != nil {
			return nil, err
		}
		if i == len(parts) && (fmt.Sprintf("%016x", id.volume) != location.Volume || fmt.Sprintf("%x", id.file) != location.File) {
			return nil, errFolderMissing
		}
		info, err := checkHandle(h, name)
		if err != nil {
			return nil, err
		}
		if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return nil, errFolderMissing
		}
		if err := checkGit(h); err != nil {
			return nil, err
		}
		ancestors = append(ancestors, id)
		if i == len(parts) {
			break
		}
		if !validPart(parts[i]) {
			return nil, errFolderRefused
		}
		share := uint32(shareAll)
		if i == len(parts)-1 {
			share = shareDirectory
		}
		next, err := openChild(h, parts[i], dirAccess, share)
		if err == errFolderAbsent {
			return nil, errFolderMissing
		}
		if err != nil {
			return nil, err
		}
		windows.CloseHandle(h)
		h = next
	}
	blocked, err := protection(p, h)
	if err != nil {
		return nil, errFolderRefused
	}
	for i, id := range ancestors {
		if below, found := blocked[id]; found && (below || i == len(ancestors)-1) {
			return nil, errFolderRefused
		}
	}
	f := &Folder{root: h, protected: blocked}
	h = 0
	return f, nil
}

// Close releases the given directory.
func (f *Folder) Close() error {
	h := f.root
	f.root = 0
	return folderIO(windows.CloseHandle(h))
}

// Paths inside the folder are slash-separated. Never clean an untrusted
// path: doing so would hide a forbidden component or an absolute path.
func components(path string) ([]string, error) {
	if len(path) > FolderPathBytes {
		return nil, errFolderRefused
	}
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if !validPart(part) {
			return nil, errFolderRefused
		}
	}
	return parts, nil
}

// A walk retains every directory below the grant without delete sharing.
// The grant itself belongs to Folder, not to a walk.
type folderWalk struct {
	f    *Folder
	dirs []windows.Handle
}

func (w *folderWalk) close() error {
	var err error
	for i := len(w.dirs) - 1; i >= 0; i-- {
		if windows.CloseHandle(w.dirs[i]) != nil {
			err = errFolderFailed
		}
	}
	w.dirs = nil
	return err
}

func (f *Folder) checkDirectory(h windows.Handle) error {
	id, err := identity(h)
	if err != nil {
		return err
	}
	if _, found := f.protected[id]; found {
		return errFolderRefused
	}
	return checkGit(h)
}

func (w *folderWalk) descend(parent windows.Handle, part string, create bool) (windows.Handle, error) {
	disposition := uint32(windows.FILE_OPEN)
	if create {
		disposition = windows.FILE_OPEN_IF
	}
	h, err := ntOpen(parent, part, dirAccess, shareDirectory, disposition, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT)
	if err != nil {
		return 0, err
	}
	w.dirs = append(w.dirs, h)
	if _, err := checkHandle(h, part); err != nil {
		return 0, err
	}
	if err := w.f.checkDirectory(h); err != nil {
		return 0, err
	}
	return h, nil
}

// Stop at the first missing directory. A create or rename can keep that
// destination suffix and make the directories after the caller's intent.
func (w *folderWalk) walk(parts []string) (windows.Handle, []string, error) {
	dir := w.f.root
	for i, part := range parts {
		next, err := w.descend(dir, part, false)
		if err != nil {
			return dir, parts[i:], err
		}
		dir = next
	}
	return dir, nil, nil
}

func checkedFile(h windows.Handle, name string) (windows.ByHandleFileInformation, error) {
	info, err := checkHandle(h, name)
	if err == nil && info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		err = errFolderRefused
	}
	return info, err
}

func readFolderBytes(h windows.Handle, info windows.ByHandleFileInformation, limit int64, text bool) ([]byte, error) {
	size := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
	if limit < 0 || size > uint64(limit) || size >= 1<<32-1 {
		return nil, errFolderTooLarge
	}
	buf := make([]byte, size+1)
	var n uint32
	if err := windows.ReadFile(h, buf, &n, nil); err != nil {
		return nil, folderIO(err)
	}
	if uint64(n) != size {
		return nil, errFolderInUse
	}
	if text && (!utf8.Valid(buf[:n]) || strings.IndexByte(string(buf[:n]), 0) >= 0) {
		return nil, errFolderNotText
	}
	return buf[:n], nil
}

// Read returns complete NUL-free UTF-8 text or no bytes. The caller supplies the
// smaller of its remaining budgets. It must not disclose bytes on error.
func (f *Folder) Read(path string, limit int64) ([]byte, error) {
	return f.read(path, limit, true)
}

// ReadCommandFile accepts binary input for a command's private copy. It
// applies the same rooted handle, sharing, stream and size checks as Read.
func (f *Folder) ReadCommandFile(path string, limit int64) ([]byte, error) {
	return f.read(path, limit, false)
}

func (f *Folder) read(path string, limit int64, text bool) ([]byte, error) {
	parts, err := components(path)
	if err != nil {
		return nil, err
	}
	w := folderWalk{f: f}
	defer w.close()
	dir, _, err := w.walk(parts[:len(parts)-1])
	if err != nil {
		return nil, err
	}
	name := parts[len(parts)-1]
	h, err := openChild(dir, name, windows.FILE_READ_DATA, shareAll)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	info, err := checkedFile(h, name)
	if err != nil {
		return nil, err
	}
	return readFolderBytes(h, info, limit, text)
}

// Observe is also usable after a process restart. Only actual absence
// returns a zero state without error.
func (f *Folder) Observe(path string) (FolderState, error) {
	data, err := f.Read(path, FolderChangeBytes)
	if err == errFolderAbsent {
		return FolderState{}, nil
	}
	if err != nil {
		return FolderState{}, err
	}
	return FolderState{true, sha256.Sum256(data), int64(len(data))}, nil
}

// List reads one bounded window (empty path means the given directory).
// Treat the listing as names only; re-open each child to decide eligibility.
func (f *Folder) List(path string, limit int64) (FolderListing, error) {
	return f.list(path, min(max(0, limit), FolderSearchEntries))
}

// ListCommandFiles allows for directories and skipped entries in addition
// to the files copied. The command's separate file and byte caps still apply.
func (f *Folder) ListCommandFiles(path string) (FolderListing, error) {
	return f.list(path, 8192)
}

func (f *Folder) list(path string, limit int64) (FolderListing, error) {
	var parts []string
	var err error
	if path != "" {
		if parts, err = components(path); err != nil {
			return FolderListing{}, err
		}
	}
	w := folderWalk{f: f}
	defer w.close()
	dir, _, err := w.walk(parts)
	if err != nil {
		return FolderListing{}, err
	}
	h, err := openChild(dir, "", windows.FILE_LIST_DIRECTORY, shareDirectory)
	if err != nil {
		return FolderListing{}, err
	}
	file := os.NewFile(uintptr(h), "")
	names, err := file.Readdirnames(int(limit) + 1)
	closeErr := file.Close()
	if err != nil && err != io.EOF || closeErr != nil {
		return FolderListing{}, errFolderFailed
	}
	var result FolderListing
	if int64(len(names)) > limit {
		result.Incomplete = true
		names = names[:limit]
	}
	prefix := 0
	if path != "" {
		prefix = len(path) + 1
	}
	for _, name := range names {
		if !validPart(name) || prefix+len(name) > FolderPathBytes {
			result.Skipped++
			continue
		}
		child, err := openChild(dir, name, 0, shareDirectory)
		if err != nil {
			result.Skipped++
			continue
		}
		info, err := checkHandle(child, name)
		isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
		if err == nil && isDir {
			err = f.checkDirectory(child)
		}
		if windows.CloseHandle(child) != nil || err != nil {
			result.Skipped++
			continue
		}
		entry := FolderEntry{Name: name, IsDir: isDir}
		if !isDir {
			entry.Bytes = int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
		}
		result.Entries = append(result.Entries, entry)
	}
	return result, nil
}

type folderOp int

const (
	createFile folderOp = iota + 1
	replaceFile
	renameFile
	deleteFile
)

// FolderChange holds the checked parents and, except for a create, the
// compared file. Before is the complete earlier content for the caller to
// keep before recording its intent. Close even when abandoning a change.
type FolderChange struct {
	Before []byte
	folderWalk
	op      folderOp
	dir     windows.Handle // source parent, or nearest existing parent for create
	to      windows.Handle // nearest existing destination parent for rename
	source  windows.Handle
	name    string
	newName string
	missing []string
	text    string
}

// PrepareCreate checks absence, but makes no directories or temporary file.
func (f *Folder) PrepareCreate(path, text string) (*FolderChange, error) {
	return f.prepare(createFile, path, "", [32]byte{}, text)
}

// PrepareReplace holds the compared file against writers until Apply or Close.
func (f *Folder) PrepareReplace(path string, expected [32]byte, text string) (*FolderChange, error) {
	return f.prepare(replaceFile, path, "", expected, text)
}

// PrepareRename holds the source against writers and deletion. The new name
// must be free; Apply creates any missing destination directories.
func (f *Folder) PrepareRename(path, newPath string, expected [32]byte) (*FolderChange, error) {
	return f.prepare(renameFile, path, newPath, expected, "")
}

// PrepareDelete holds the compared file for deletion through that same handle.
func (f *Folder) PrepareDelete(path string, expected [32]byte) (*FolderChange, error) {
	return f.prepare(deleteFile, path, "", expected, "")
}

func (w *folderWalk) writable(dir windows.Handle) (windows.Handle, error) {
	h, err := openChild(dir, "", addAccess, shareDirectory)
	if err != nil {
		return 0, err
	}
	w.dirs = append(w.dirs, h)
	return h, nil
}

func (w *folderWalk) parent(path string, allowMissing bool) (windows.Handle, string, []string, error) {
	parts, err := components(path)
	if err != nil {
		return 0, "", nil, err
	}
	dir, missing, err := w.walk(parts[:len(parts)-1])
	if err != nil && !(allowMissing && err == errFolderAbsent) {
		if err == errFolderAbsent {
			err = errFolderConflict
		}
		return 0, "", nil, err
	}
	h, err := w.writable(dir)
	return h, parts[len(parts)-1], missing, err
}

func requireAbsent(dir windows.Handle, name string) error {
	h, err := openChild(dir, name, 0, shareAll)
	if err == errFolderAbsent {
		return nil
	}
	if err != nil {
		return err
	}
	windows.CloseHandle(h)
	return errFolderConflict
}

func (f *Folder) prepare(op folderOp, path, newPath string, expected [32]byte, text string) (*FolderChange, error) {
	if len(text) > FolderChangeBytes {
		return nil, errFolderTooLarge
	}
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return nil, errFolderNotText
	}
	c := &FolderChange{folderWalk: folderWalk{f: f}, op: op, text: text}
	var err error
	c.dir, c.name, c.missing, err = c.parent(path, op == createFile)
	if err == nil && op != createFile {
		err = c.compare(expected)
	}
	if err == nil && op == createFile && len(c.missing) == 0 {
		err = requireAbsent(c.dir, c.name)
	}
	if err == nil && op == renameFile {
		c.to, c.newName, c.missing, err = c.parent(newPath, true)
		if err == nil && len(c.missing) == 0 {
			err = requireAbsent(c.to, c.newName)
		}
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *FolderChange) compare(expected [32]byte) error {
	access, share := uint32(windows.GENERIC_READ|windows.DELETE), uint32(windows.FILE_SHARE_READ)
	if c.op == replaceFile {
		access, share = windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE
	}
	h, err := openChild(c.dir, c.name, access, share)
	if err == errFolderAbsent {
		return errFolderConflict
	}
	if err != nil {
		return err
	}
	c.source = h
	info, err := checkedFile(h, c.name)
	if err != nil {
		return err
	}
	if err := ordinaryFile(h, info.FileAttributes); err != nil {
		return err
	}
	if c.op == deleteFile {
		if err := inheritedOnly(h); err != nil {
			return err
		}
	}
	data, err := readFolderBytes(h, info, FolderChangeBytes, true)
	if err != nil {
		return err
	}
	if sha256.Sum256(data) != expected {
		return errFolderConflict
	}
	c.Before = data
	return nil
}

func ordinaryFile(h windows.Handle, attributes uint32) error {
	if attributes&(windows.FILE_ATTRIBUTE_READONLY|windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM|windows.FILE_ATTRIBUTE_ENCRYPTED) != 0 {
		return errFolderSpecial
	}
	// FILE_STREAM_INFO with room for the unnamed data stream. More data,
	// another entry or even one different stream makes a rewrite lossy.
	var stream struct {
		next, length     uint32
		size, allocation int64
		name             [8]uint16
	}
	err := windows.GetFileInformationByHandleEx(h, windows.FileStreamInfo, (*byte)(unsafe.Pointer(&stream)), uint32(unsafe.Sizeof(stream)))
	if err == windows.ERROR_MORE_DATA || err == windows.ERROR_INSUFFICIENT_BUFFER {
		return errFolderSpecial
	}
	if err != nil {
		return folderIO(err)
	}
	if stream.next != 0 || stream.length != 14 || windows.UTF16ToString(stream.name[:7]) != "::$DATA" {
		return errFolderSpecial
	}
	return nil
}

// A delete has no temporary file to compare permissions with. Restore would
// inherit from the directory; it cannot reconstruct a protected or explicit
// DACL. A rename, by contrast, keeps the file and its permissions.
func inheritedOnly(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return folderIO(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED != 0 {
		return errFolderSpecial
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return errFolderSpecial
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil || ace.Header.AceFlags&windows.INHERITED_ACE == 0 {
			return errFolderSpecial
		}
	}
	return nil
}

func sameDACL(old, fresh windows.Handle) error {
	a, err := windows.GetSecurityInfo(old, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return folderIO(err)
	}
	b, err := windows.GetSecurityInfo(fresh, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return folderIO(err)
	}
	if dacl := a.String(); dacl == "" || dacl != b.String() {
		return errFolderSpecial
	}
	return nil
}

func removeHandle(h windows.Handle) error {
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS)
	var status windows.IO_STATUS_BLOCK
	return folderIO(windows.NtSetInformationFile(h, &status, (*byte)(unsafe.Pointer(&flags)), 4, windows.FileDispositionInformationEx))
}

func renameHandle(h, parent windows.Handle, name string, replace bool) error {
	const fileRenameInformationEx = 65
	// FILE_RENAME_INFORMATION_EX ends in a variable-length UTF-16 leaf.
	// Let Go lay out RootDirectory at the platform's handle alignment.
	var rename struct {
		flags  uint32
		parent windows.Handle
		length uint32
		name   [255]uint16
	}
	u, err := windows.UTF16FromString(name)
	if err != nil || len(u)-1 > len(rename.name) {
		return errFolderRefused
	}
	rename.flags = windows.FILE_RENAME_POSIX_SEMANTICS
	if replace {
		rename.flags |= windows.FILE_RENAME_REPLACE_IF_EXISTS
	}
	rename.parent = parent
	rename.length = uint32(2 * copy(rename.name[:], u[:len(u)-1]))
	// One UTF-16 unit plus the header is shorter than the fixed structure.
	// The buffer size includes its padding; length counts only the leaf.
	size := uint32(unsafe.Sizeof(rename))
	var status windows.IO_STATUS_BLOCK
	return folderIO(windows.NtSetInformationFile(h, &status, (*byte)(unsafe.Pointer(&rename)), size, fileRenameInformationEx))
}

// Replace has to share delete. A deleted handle can still read OLD even
// when its link count is zero and a different file has taken the name.
// This is the last check; Windows offers no compare-and-rename by target ID.
func (c *FolderChange) stillNamed() error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(c.source, &info); err != nil {
		return folderIO(err)
	}
	if info.NumberOfLinks != 1 {
		return errFolderConflict
	}
	old, err := identity(c.source)
	if err != nil {
		return err
	}
	h, err := openChild(c.dir, c.name, 0, shareAll)
	if err == errFolderAbsent {
		return errFolderConflict
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	now, err := identity(h)
	if err != nil {
		return err
	}
	if old != now {
		return errFolderConflict
	}
	return nil
}

func (c *FolderChange) writeTemporary(h windows.Handle, name string) error {
	info, err := checkedFile(h, name)
	if err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_ENCRYPTED != 0 {
		return errFolderSpecial
	}
	if c.op == replaceFile {
		if err := sameDACL(c.source, h); err != nil {
			return err
		}
	}
	var n uint32
	if err := windows.WriteFile(h, []byte(c.text), &n, nil); err != nil {
		return folderIO(err)
	}
	if int(n) != len(c.text) {
		return errFolderFailed
	}
	return folderIO(windows.FlushFileBuffers(h))
}

// Apply consumes a prepared change. Call only after recording the intent.
// Pass the leaf ".dwarf-<uuid>.tmp" for a write, "" for rename or delete.
// authorize runs once when ready to change the name; false stops the change
// (false, nil). A false result never changes the target, but created parents
// may remain and a cleanup error can leave the named temporary file. A true
// result means the namespace call succeeded even if closing or flushing then
// failed. Observe the names before recording a result; never retry Apply.
func (c *FolderChange) Apply(temporary string, authorize func() bool) (changed bool, err error) {
	if c.op == 0 || authorize == nil {
		return false, errFolderFailed
	}
	var temp windows.Handle
	defer func() {
		if temp != 0 {
			if !changed {
				err = errors.Join(err, removeHandle(temp))
			}
			err = errors.Join(err, folderIO(windows.CloseHandle(temp)))
		}
		if c.source != 0 {
			err = errors.Join(err, folderIO(windows.CloseHandle(c.source)))
			c.source = 0
		}
		if changed {
			err = errors.Join(err, folderIO(windows.FlushFileBuffers(c.dir)))
			if c.to != 0 {
				err = errors.Join(err, folderIO(windows.FlushFileBuffers(c.to)))
			}
		}
		c.op = 0
	}()
	write := c.op == createFile || c.op == replaceFile
	if write && !temporaryName(temporary) {
		return false, errFolderRefused
	}
	if len(c.missing) != 0 {
		parent := &c.dir
		if c.op == renameFile {
			parent = &c.to
		}
		for _, part := range c.missing {
			*parent, err = c.descend(*parent, part, true)
			if err != nil {
				return false, err
			}
		}
		*parent, err = c.writable(*parent)
		if err != nil {
			return false, err
		}
	}
	if write {
		temp, err = ntOpen(c.dir, temporary, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, 0, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT)
		if err != nil {
			return false, err
		}
		if err := c.writeTemporary(temp, temporary); err != nil {
			return false, err
		}
	}
	if !authorize() {
		return false, nil
	}
	switch c.op {
	case createFile, replaceFile:
		if c.op == replaceFile {
			if err := c.stillNamed(); err != nil {
				return false, err
			}
		}
		err = renameHandle(temp, c.dir, c.name, c.op == replaceFile)
	case renameFile:
		err = renameHandle(c.source, c.to, c.newName, false)
	case deleteFile:
		err = removeHandle(c.source)
	}
	return err == nil, err
}

// Close abandons an unapplied change or releases the parents after Apply.
func (c *FolderChange) Close() error {
	var err error
	if c.source != 0 {
		err = folderIO(windows.CloseHandle(c.source))
		c.source = 0
	}
	c.op = 0
	return errors.Join(err, c.folderWalk.close())
}

// RemoveTemporary checks just the intent's temporary leaf beside path.
// It reports whether the file was found; absence, including a parent never
// created before a crash, is not an error. It never opens the target.
func (f *Folder) RemoveTemporary(path, temporary string) (bool, error) {
	parts, err := components(path)
	if err != nil || !temporaryName(temporary) {
		return false, errFolderRefused
	}
	w := folderWalk{f: f}
	defer w.close()
	dir, _, err := w.walk(parts[:len(parts)-1])
	if err == errFolderAbsent {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	h, err := openChild(dir, temporary, windows.DELETE, windows.FILE_SHARE_READ)
	if err == errFolderAbsent {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = checkedFile(h, temporary)
	if err == nil {
		err = removeHandle(h)
	}
	return true, errors.Join(err, folderIO(windows.CloseHandle(h)))
}

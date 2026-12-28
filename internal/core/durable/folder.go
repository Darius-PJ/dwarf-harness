package durable

// Limits for work inside a given folder. The caller can impose smaller read
// and search budgets and accounts for them across a recursive search.
const (
	FolderPathBytes     = 1024
	FolderChangeBytes   = 1 << 20
	FolderSearchEntries = 4096
	FolderSearchBytes   = 4 << 20
)

// FolderLocation is the resolved long path and the native volume and file
// identifiers (16 and 32 lower-case hex digits) recorded at give time.
type FolderLocation struct {
	Path, Volume, File string
}

// FolderProtection names directories, not files. Supply the colony, the
// running program's directory, FolderAppData's result and the common Git
// directories of all registered repositories on every inspection and open.
type FolderProtection struct {
	Colony, Program       string
	AppData, Repositories []string
}

// FolderError is safe to disclose: it never contains system error text,
// absolute paths or file data. Unsupported distinguishes an unsupported
// platform or volume from a protected folder; TooLarge distinguishes a
// size refusal from an encoding refusal.
type FolderError struct {
	Cause       string
	Unsupported bool
	TooLarge    bool
}

func (e *FolderError) Error() string { return e.Cause }

var errFolderUnsupported = &FolderError{Cause: "folder_not_allowed", Unsupported: true}

// FolderListing accounts for the names examined in one directory. Skipped
// names count against the limit but are not disclosed in Entries.
type FolderListing struct {
	Entries    []FolderEntry
	Skipped    int64
	Incomplete bool
}

// FolderEntry describes one checked child, not a path or an open handle.
type FolderEntry struct {
	Name  string
	IsDir bool
	Bytes int64 // File size at listing time; limit a subsequent read independently.
}

// FolderState distinguishes a missing name from an empty file.
type FolderState struct {
	Present bool
	SHA256  [32]byte
	Bytes   int64
}

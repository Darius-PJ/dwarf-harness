// Package durable is Core's adapter for file locking, directory durability
// and handle-relative operations in a given folder.
//
// LockFile takes an exclusive, nonblocking lock that the operating system
// releases when its holder closes it or dies. SyncDir flushes a directory's
// entries, so that a file created or renamed in it survives a crash once the
// call returns. Rename replaces its target atomically and then flushes the
// target's directory. Callers flush their own file data with os.File.Sync.
//
// Windows uses LockFileEx on the file's first byte, FlushFileBuffers on a
// directory handle opened with FILE_FLAG_BACKUP_SEMANTICS, and MoveFileEx
// with MOVEFILE_REPLACE_EXISTING and MOVEFILE_WRITE_THROUGH. Linux and macOS
// use flock, fsync of the directory (F_FULLFSYNC on macOS) and rename(2).
//
// On Windows, SyncDir and Rename make their paths absolute and pass them in
// the extended-length \\?\ form, so neither is limited to MAX_PATH. LockFile
// opens its file through package os, which handles long paths itself.
//
// Folder access requires local NTFS on Windows. Unlike SyncDir and Rename,
// these operations use no backup intent. Each call opens the recorded
// directory by identity and walks from there without following links.
// A write flushes a new sibling before one atomic rename. Replacing an
// existing file excludes in-place writers but cannot exclude an external
// delete or replacement between the final identity check and the rename.
//
// Nothing falls back silently. There is no power-loss guarantee: durability
// relies on the file system and device honouring their flushes. Only
// Windows on NTFS has been exercised (B3).
package durable

import (
	"errors"
	"os"
)

// ErrLocked reports that another holder has the lock.
var ErrLocked = errors.New("durable: file is locked by another holder")

// Lock is an exclusive lock on a file, held from LockFile until Close or
// the holder's death.
type Lock struct {
	f *os.File
}

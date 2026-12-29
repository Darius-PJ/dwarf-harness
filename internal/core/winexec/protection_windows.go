package winexec

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
)

// Every edge, including the run and work directories, is held open without
// write or delete sharing. Keep the parent handle for the post-Job name check.
type protectedName struct {
	parent  windows.Handle
	file    *os.File
	info    windows.ByHandleFileInformation
	ordinal int // -1 for a directory
}

type protectedWork []protectedName

// An unproved tree may still be using its inputs. Do not let a finalizer
// release their handles, or this host recover the slot, before restart.
var heldCheckInputs sync.Map

func checkFile(h windows.Handle, info windows.ByHandleFileInformation, directory bool) error {
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_RECALL_ON_OPEN|windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS|windows.FILE_ATTRIBUTE_DEVICE) != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		return ErrCheckIntegrity
	}
	if !directory {
		one, err := singleStream(h)
		if err != nil || !one || info.NumberOfLinks != 1 {
			return errors.Join(ErrCheckIntegrity, err)
		}
	}
	return nil
}

func (r *nativeRun) protectWork(ctx context.Context) error {
	// The parent grants Modify, not DELETE_CHILD. Restrict each judged
	// file itself to read/execute, including accesses to alternate streams.
	sd, err := securityDescriptor(r.executor.owner, r.receipt.ProfileSID, "FRFX")
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return errors.Join(ErrCheckIntegrity, err)
	}
	type edge struct {
		parent windows.Handle
		name   string
	}
	dirs := make(map[edge]windows.Handle)
	pin := func(parent windows.Handle, name string, ordinal int) (windows.Handle, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		key := edge{parent, name}
		var extra uint32
		if ordinal < 0 {
			if h := dirs[key]; h != 0 {
				return h, nil
			}
		} else {
			extra = windows.READ_CONTROL | windows.WRITE_DAC
		}
		file, info, err := openChild(parent, name, extra)
		if err != nil {
			return 0, err
		}
		r.protected = append(r.protected, protectedName{parent, file, info, ordinal})
		h := windows.Handle(file.Fd())
		if err := checkFile(h, info, ordinal < 0); err != nil {
			return 0, err
		}
		if ordinal < 0 {
			dirs[key] = h
		} else if err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
			return 0, nativeError("SetSecurityInfo.check", err)
		}
		return h, nil
	}
	run, err := pin(r.executor.runsHandle, r.fence.RunID, -1)
	if err != nil {
		return err
	}
	work, err := pin(run, "work", -1)
	if err != nil {
		return err
	}
	for i, seed := range r.request.WorkSeeds {
		if !seed.Protected {
			continue
		}
		parent, path := work, seed.Path
		for {
			name, rest, more := strings.Cut(path, "/")
			if !more {
				if _, err := pin(parent, name, i); err != nil {
					return err
				}
				break
			}
			parent, err = pin(parent, name, -1)
			if err != nil {
				return err
			}
			path = rest
		}
	}
	return ctx.Err()
}

func (r *nativeRun) finishCheck() {
	deadline := r.stopAt.Add(r.request.Limits.StopGrace)
	if r.port != 0 {
		if r.receipt.TreeExited {
			r.check(r.drainCheckPort(deadline))
		}
		r.check(closeOwnedHandle("CloseHandle.port", r.port))
		r.port = 0
	}
	if r.receipt.CheckLimit != "" {
		r.check(ErrCheckLimit)
	}
	if r.created {
		joined := !r.ioStarted
		if r.pipes != nil {
			done, _, _ := r.pipes.snapshot()
			joined = done == 3
		}
		// Suspended cancellation closes the pipes without starting pumps.
		// This proves I/O closure, not complete output or a resumed test.
		r.receipt.IOJoined = joined
		if !r.receipt.TreeExited || !joined {
			heldCheckInputs.Store(r.receipt.RootID, r.protected)
			r.receipt.RestartRequired = true
			r.check(ErrQuarantined)
			return
		}
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		err := r.verifyWork(ctx)
		cancel()
		if err != nil && !errors.Is(err, ErrCheckIntegrity) {
			err = errors.Join(ErrCheckIntegrity, err)
		}
		r.check(err)
	}
	for _, p := range r.protected {
		if err := p.file.Close(); err != nil {
			r.check(errors.Join(ErrQuarantined, err))
		}
	}
	r.protected = nil
}

func (r *nativeRun) verifyWork(ctx context.Context) error {
	buf := make([]byte, 64<<10)
	for _, p := range r.protected {
		if err := ctx.Err(); err != nil {
			return err
		}
		file, info, err := copyChild(p.parent, p.file.Name())
		if err != nil {
			return err
		}
		err = checkFile(windows.Handle(file.Fd()), info, p.ordinal < 0)
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		if info.VolumeSerialNumber != p.info.VolumeSerialNumber || info.FileIndexHigh != p.info.FileIndexHigh || info.FileIndexLow != p.info.FileIndexLow {
			r.receipt.WorkIntegrity = "changed"
			return ErrCheckIntegrity
		}
		if p.ordinal < 0 {
			continue
		}
		seed := r.request.WorkSeeds[p.ordinal]
		var size uint64
		var want [32]byte
		if seed.Source != nil {
			size, want = seed.Source.Bytes, seed.Source.SHA256
		} else {
			size, want = uint64(len(seed.Data)), sha256.Sum256(seed.Data)
		}
		actual := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
		if actual != size {
			r.receipt.WorkIntegrity = "changed"
			return ErrCheckIntegrity
		}
		digest := sha256.New()
		for left := actual; left > 0; {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := io.ReadFull(p.file, buf[:min(left, uint64(len(buf)))])
			if err != nil {
				return err
			}
			digest.Write(buf[:n])
			left -= uint64(n)
		}
		if n, err := p.file.Read(buf[:1]); n != 0 || err != io.EOF {
			return errors.Join(ErrCheckIntegrity, err)
		}
		observed := SeedObservation{Ordinal: p.ordinal, Bytes: actual, SHA256: [32]byte(digest.Sum(nil))}
		r.receipt.Observations = append(r.receipt.Observations, observed)
		if observed.SHA256 != want {
			r.receipt.WorkIntegrity = "changed"
			return ErrCheckIntegrity
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.receipt.WorkIntegrity = "verified"
	return nil
}

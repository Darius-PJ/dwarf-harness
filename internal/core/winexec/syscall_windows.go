package winexec

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	userenv            = windows.NewLazySystemDLL("userenv.dll")
	createProfileProc  = userenv.NewProc("CreateAppContainerProfile")
	deriveProfileProc  = userenv.NewProc("DeriveAppContainerSidFromAppContainerName")
	deleteProfileProc  = userenv.NewProc("DeleteAppContainerProfile")
	profileFolderProc  = userenv.NewProc("GetAppContainerFolderPath")
	inJobProc          = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")
	createNamedJobProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateJobObjectW")
	openJobProc        = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenJobObjectW")
)

// The x/sys CreateJobObject wrapper discards ERROR_ALREADY_EXISTS on
// success. A colliding handle must never be configured, used or terminated.
func createNamedJob(owner, name string) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + owner + ")")
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	h, _, err := createNamedJobProc.Call(uintptr(unsafe.Pointer(&sa)), uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(sd)
	if h == 0 {
		return 0, nativeError("CreateJobObjectW", err)
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		return 0, errors.Join(ErrBusy, closeOwnedHandle("CloseHandle.collision", windows.Handle(h)))
	}
	return windows.Handle(h), nil
}

const (
	jobQuery     = 0x0004
	jobTerminate = 0x0008
)

func openNamedJob(name string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	h, _, err := openJobProc.Call(uintptr(access), 0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		return 0, err
	}
	return windows.Handle(h), nil
}

func currentSession() (uint32, error) {
	var session uint32
	err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
	return session, nativeError("ProcessIdToSessionId", err)
}

type securityCapabilities struct {
	SID             *windows.SID
	Capabilities    *windows.SIDAndAttributes
	Count, Reserved uint32
}
type jobBasicAccounting struct {
	User, Kernel, PeriodUser, PeriodKernel int64
	Faults, Total, Active, Terminated      uint32
}
type jobBasicAndIO struct {
	Basic jobBasicAccounting
	IO    windows.IO_COUNTERS
}
type jobCPURate struct{ Flags, Rate uint32 }

func nativeError(stage string, err error) error {
	if err == nil {
		return nil
	}
	var code syscall.Errno
	if errors.As(err, &code) {
		return &NativeError{Stage: stage, Code: uint32(code), Err: err}
	}
	return fmt.Errorf("winexec: %s: %w", stage, err)
}
func callHRESULT(p *windows.LazyProc, args ...uintptr) error {
	if err := p.Find(); err != nil {
		return errors.Join(ErrUnsupported, nativeError(p.Name, err))
	}
	r, _, _ := p.Call(args...)
	if int32(r) < 0 {
		return &NativeError{Stage: p.Name, Code: uint32(r), HRESULT: true, Err: syscall.Errno(uint32(r))}
	}
	return nil
}
func nativeAvailable() error {
	for _, p := range []*windows.LazyProc{createProfileProc, deleteProfileProc, profileFolderProc, inJobProc} {
		if err := p.Find(); err != nil {
			return errors.Join(ErrUnsupported, nativeError(p.Name, err))
		}
	}
	return nil
}
func closeOwnedHandle(stage string, handle windows.Handle) error {
	if err := windows.CloseHandle(handle); err != nil {
		return errors.Join(ErrQuarantined, nativeError(stage, err))
	}
	return nil
}
func createProfile(name string) (*windows.SID, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	sid := new(*windows.SID)
	var pin runtime.Pinner
	pin.Pin(sid)
	defer pin.Unpin()
	err = callHRESULT(createProfileProc, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(p)), 0, 0, uintptr(unsafe.Pointer(sid)))
	runtime.KeepAlive(p)
	runtime.KeepAlive(sid)
	if err != nil {
		return nil, err
	}
	if *sid == nil {
		return nil, fmt.Errorf("%w: missing created SID", ErrQuarantined)
	}
	return *sid, nil
}

// Resolve a previously bound profile by its recorded moniker without
// creating it. A crash can leave a closed fence after successful deletion.
func checkProfilePath(f runFence) (string, error) {
	name, err := windows.UTF16PtrFromString(f.ProfileName)
	if err != nil {
		return "", err
	}
	sid := new(*windows.SID)
	var pin runtime.Pinner
	pin.Pin(sid)
	defer pin.Unpin()
	err = callHRESULT(deriveProfileProc, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(sid)))
	runtime.KeepAlive(name)
	if err != nil || *sid == nil {
		return "", errors.Join(ErrInvalidRoot, err)
	}
	path, err := profileFolder(*sid)
	if freeErr := windows.FreeSid(*sid); freeErr != nil {
		return "", errors.Join(err, freeErr)
	}
	var native *NativeError
	if errors.As(err, &native) && native.HRESULT && native.Code == 0x80070002 {
		// Neither the registration nor the recorded directory remains.
		if _, statErr := os.Lstat(f.ProfilePath); errors.Is(statErr, os.ErrNotExist) {
			return "", nil
		}
	}
	if err != nil {
		return "", err
	}
	return path, checkLocalRoot(path)
}

func deleteProfile(name string) error {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	err = callHRESULT(deleteProfileProc, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	return err
}
func profileFolder(sid *windows.SID) (string, error) {
	p, err := windows.UTF16PtrFromString(sid.String())
	if err != nil {
		return "", err
	}
	result := new(*uint16)
	var pin runtime.Pinner
	pin.Pin(result)
	defer pin.Unpin()
	err = callHRESULT(profileFolderProc, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(result)))
	runtime.KeepAlive(p)
	runtime.KeepAlive(result)
	if *result != nil {
		defer windows.CoTaskMemFree(unsafe.Pointer(*result))
	}
	if err != nil {
		return "", err
	}
	if *result == nil {
		return "", ErrUnsupported
	}
	return windows.UTF16PtrToString(*result), nil
}
func processInJob(process, job windows.Handle) error {
	if err := inJobProc.Find(); err != nil {
		return errors.Join(ErrUnsupported, nativeError("IsProcessInJob", err))
	}
	var member int32
	r, _, err := inJobProc.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&member)))
	if r == 0 {
		return nativeError("IsProcessInJob", err)
	}
	if member == 0 {
		return fmt.Errorf("%w: process is not in the retained Job", ErrUnsupported)
	}
	return nil
}
func tokenInformation(token windows.Token, class uint32) ([]byte, error) {
	var n uint32
	err := windows.GetTokenInformation(token, class, nil, 0, &n)
	if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		if err == nil {
			return nil, ErrUnsupported
		}
		return nil, nativeError("GetTokenInformation.size", err)
	}
	if n == 0 || n > 65536 {
		return nil, ErrUnsupported
	}
	b := make([]byte, n)
	if err := windows.GetTokenInformation(token, class, &b[0], n, &n); err != nil {
		return nil, nativeError("GetTokenInformation", err)
	}
	if n > uint32(len(b)) {
		return nil, ErrUnsupported
	}
	return b[:n], nil
}

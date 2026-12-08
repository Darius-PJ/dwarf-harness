package winexec

import (
	"fmt"
	"io"
	"io/fs"
	"math"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"
)

// InputFile supplies an authorized regular file. Source streams host-owned input
// without retaining it in memory; Data and Source are mutually exclusive.
// The caller must not mutate either representation until Run returns.
type InputFile struct {
	Path   string
	Data   []byte
	Source *FileSource
	// Directory is an empty directory seed, allowed only in WorkSeeds, with
	// neither Data nor Source. It contributes its path, not content bytes.
	Directory bool
}

// FileSource is verified while staging, before any child is created. Open is a
// prompt host-owned opener, not a callback into model code.
type FileSource struct {
	Open   func() (io.ReadCloser, error)
	Bytes  uint64
	SHA256 [32]byte
}

// TreePath selects a relative path within an executor-owned tree.
type TreePath struct{ Tree, Path string }

// Variable is exactly one literal or tree-relative value, without expansion.
type Variable struct {
	Name  string
	Value *string
	Path  *TreePath
}

// Recovery reports containment only, never execution or adapter results.
type Recovery struct {
	RootID            uuid.UUID
	State             RunState
	ResourcesReusable bool
}

// Limits has no unlimited defaults. UserCPU is aggregate user-mode CPU, in exact
// multiples of 100ns. JobCommitBytes bounds native Job commitment, not RAM or disk.
// InputBytes charges UTF-8 program, arguments and file paths, file data and stdin.
// OutputBytes is the shared stdout/stderr retention limit. StopGrace independently
// bounds positive closure, pipe completion and cleanup after stopping.
type Limits struct {
	Wall           time.Duration
	UserCPU        time.Duration
	CPUPercent     uint32
	JobCommitBytes uint64
	Processes      uint32
	InputBytes     uint64
	OutputBytes    uint64
	StopGrace      time.Duration
}

// Request contains Core-assembled authorized inputs, never model launch controls.
// Program exactly names one .exe in Files. Deadline and every limit are required.
type Request struct {
	Program   string
	Args      []string
	Files     []InputFile
	WorkSeeds []InputFile
	Directory TreePath
	Variables []Variable
	// Started is synchronous after creation while the child is suspended. It
	// must return promptly, not panic, block, call back into Executor or publish
	// an outcome. Its PID is evidence only.
	Started  func(int)
	Stdin    []byte
	Limits   Limits
	Deadline time.Time
}

// Usage retains exact native counters; memory peaks are the Job's reported
// counters, not a physical-RAM measurement. CPU counters are in 100ns units.
type Usage struct {
	User100ns, Kernel100ns                     uint64
	PeakJobMemoryBytes, PeakProcessMemoryBytes uint64
	ReadBytes, WriteBytes, OtherBytes          uint64
	TotalProcesses                             uint32
}

type RunState uint8

const (
	NotAdmitted RunState = iota
	Closed
	Quarantined
)

type Outcome uint8

const (
	NotStarted Outcome = iota
	Exited
	Canceled
	TimedOut
	OutputExceeded
	Shutdown
	NativeFailure
)

type OutputState uint8

const (
	Unpublishable OutputState = iota
	CompleteSealed
)

// Receipt contains host-private diagnostics, not validation or publication
// authority. Closed describes native closure; ResourcesReusable additionally
// requires durable proof and cleanup. CompleteSealed describes bounded complete
// stdio, independently of a nonzero native exit. Scratch/profile storage has no
// hard disk quota and is never exported as an artifact.
// CompleteSealed does not claim that the child consumed every stdin byte.
type Receipt struct {
	RootID, RunID             uuid.UUID
	RootPID                   int
	Program, WorkingDirectory string
	Args, Environment         []string
	ProfileSID                string
	State                     RunState
	Outcome                   Outcome
	ExitCode                  uint32
	ExitCodeKnown             bool
	RootExited, TreeExited    bool
	ResourcesReusable         bool
	OutputState               OutputState
	// IOJoined and OutputComplete describe the pumps before cleanup. They do
	// not confer CompleteSealed publication authority or resource reuse.
	IOJoined, OutputComplete          bool
	Stdout, Stderr                    []byte
	InputBytes                        uint64
	CreatedUTC, ResumedUTC, ClosedUTC time.Time
	Setup, Execution, Stop            time.Duration
	Usage                             Usage
	UsageKnown                        bool
}

func validateRequest(r Request) (uint64, error) {
	l := r.Limits
	if l.Wall <= 0 || l.UserCPU <= 0 || l.UserCPU%(100*time.Nanosecond) != 0 || l.CPUPercent < 1 || l.CPUPercent > 100 || l.JobCommitBytes == 0 || l.JobCommitBytes > uint64(^uintptr(0)) || l.Processes == 0 || l.InputBytes == 0 || l.OutputBytes == 0 || l.OutputBytes > uint64(math.MaxInt) || l.StopGrace <= 0 || r.Deadline.IsZero() {
		return 0, fmt.Errorf("%w: finite limits and deadline required", ErrInvalid)
	}
	validText := func(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }
	var total uint64
	charge := func(n uint64) bool {
		if n > math.MaxUint64-total {
			return false
		}
		total += n
		return total <= l.InputBytes
	}
	if !validInputPath(r.Program) || !strings.HasSuffix(strings.ToLower(r.Program), ".exe") || !charge(uint64(len(r.Program))+1) || !charge(uint64(len(r.Stdin))) {
		return 0, ErrInvalid
	}
	for _, a := range r.Args {
		if !validText(a) || !charge(uint64(len(a))+1) {
			return 0, ErrInvalid
		}
	}
	programs := 0
	for tree, files := range [][]InputFile{r.Files, r.WorkSeeds} {
		paths := make(map[string]struct{})
		directories := make(map[string]string)
		for _, f := range files {
			if f.Directory && (tree != 1 || f.Data != nil || f.Source != nil) {
				return 0, ErrInvalid
			}
			size := uint64(len(f.Data))
			if f.Source != nil {
				if f.Data != nil || f.Source.Open == nil || f.Source.Bytes > math.MaxInt64 || f.Source.SHA256 == ([32]byte{}) {
					return 0, ErrInvalid
				}
				size = f.Source.Bytes
			}
			if !validInputPath(f.Path) || !charge(uint64(len(f.Path))+1) || !charge(size) {
				return 0, ErrInvalid
			}
			key := asciiLower(f.Path)
			if _, exists := paths[key]; exists {
				return 0, fmt.Errorf("%w: duplicate input path", ErrInvalid)
			}
			paths[key] = struct{}{}
			prefix := ""
			for _, part := range strings.Split(f.Path, "/") {
				if prefix != "" {
					prefix += "/"
				}
				prefix += part
				key := asciiLower(prefix)
				if previous, ok := directories[key]; ok && previous != prefix {
					return 0, ErrInvalid
				}
				directories[key] = prefix
			}
		}
	}
	for _, f := range r.Files {
		if f.Path == r.Program {
			programs++
		}
	}
	if r.Directory != (TreePath{}) {
		if !validTreePath(r.Directory) || !charge(uint64(len(r.Directory.Tree)+len(r.Directory.Path))+2) {
			return 0, ErrInvalid
		}
	}
	names := map[string]bool{}
	for _, v := range r.Variables {
		key := asciiLower(v.Name)
		if !validVariableName(v.Name) || names[key] || (v.Value == nil) == (v.Path == nil) || !charge(uint64(len(v.Name))+1) {
			return 0, ErrInvalid
		}
		names[key] = true
		switch key {
		case "dwarf_work", "localappdata", "temp", "tmp":
			return 0, ErrInvalid
		case "systemroot", "windir":
			if v.Value == nil {
				return 0, ErrInvalid
			}
		}
		if v.Value != nil {
			if !validText(*v.Value) || !charge(uint64(len(*v.Value))+1) {
				return 0, ErrInvalid
			}
		} else if !validTreePath(*v.Path) || !charge(uint64(len(v.Path.Tree)+len(v.Path.Path))+2) {
			return 0, ErrInvalid
		}
	}
	if programs != 1 {
		return 0, fmt.Errorf("%w: Program must name exactly one input", ErrInvalid)
	}
	return total, nil
}

func validInputPath(path string) bool {
	if path == "." || !utf8.ValidString(path) || !fs.ValidPath(path) || strings.ContainsAny(path, "\\:\x00") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

// ChargedInput validates the request and returns its complete admission charge,
// including paths, argv, variables and stdin as well as file contents.
func ChargedInput(r Request) (uint64, error) { return validateRequest(r) }

func validTreePath(p TreePath) bool {
	return (p.Tree == "input" || p.Tree == "work") && (p.Path == "." || validInputPath(p.Path))
}

func asciiLower(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}, s)
}

func validVariableName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

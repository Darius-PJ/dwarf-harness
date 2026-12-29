// Package winexec runs one authorized Windows executable in a fresh regular
// AppContainer, with zero capabilities, three explicitly inherited standard
// handles, and an atomically assigned non-breakaway Job before initial resume.
// It is a Core-internal OS adapter, not a registered contract, scheduler, C3
// integration, C4 validator, publication channel, or A2 qualification claim.
//
// Each dedicated local root is one OS-locked physical slot. Run returns one
// host-private bounded receipt. A synchronized root exit plus native Job-zero,
// completed I/O ownership, durable closure and safe cleanup are all necessary
// for reuse; a successful kill request or root exit alone never suffices.
// Unknown resources leave a persistent unconfirmed fence. Explicit reopening
// through Open may clean only validated closed fences; it never replays a request
// or clears quarantine. Open bounds recovery cleanup to five seconds or its caller's
// earlier deadline. Close forbids admission and releases the root lock last.
// Close adds ErrCloseFailed for a new handle or lock release failure, not for a
// retained Run error such as cleanup pending or quarantine.
// Identity reads the locked executor-root identity. OpenExisting is a recovery-
// only entrance: it requires the existing root and expected identity before any
// creation, performs the same bounded closed-fence cleanup, then closes. It
// returns no Executor and cannot admit a process or clear an unconfirmed fence.
//
// Authorized input is copied into a sealed readable/executable tree. Work and
// the identity-bound native profile are private writable low-integrity trees.
// There is no scratch/profile hard disk quota and neither tree is exported.
// Duplicate and ASCII-case-colliding input paths are rejected before admission;
// native exclusive creation remains authoritative for other Windows aliases.
// InputFile may instead stream through FileSource: staging checks the declared
// length, EOF and SHA-256 while copying, without retaining the whole input in RAM.
// WorkSeeds uses the same path checks and streaming rules, but stages writable
// files before launch. Its explicit Directory entry creates an empty directory;
// it carries neither bytes nor a source and is forbidden in the sealed tree.
// Executor.Run never returns work or profile files.
//
// OpenCheck checks colony storage before claiming one fresh v<UUID>/n.
// Run still uses the staged executable, not command resolution or collection.
// Its distinct named Job has the command UI restrictions. Limit notices are
// best effort, not accounting or closure proof. Protected work seeds retain
// read handles on files and containing names from before child creation
// through Job-zero and joined I/O. Only those names are rechecked under the
// stop deadline. Observations refer to original seed ordinals. Other work
// stays writable and is discarded. This does not authenticate test events.
// For checks only, a lone ErrProcessExit identifies a natural nonzero exit;
// the caller must still verify resume, closure, output, integrity and cleanup.
//
// Close releases the root lock, not the closed check fence. Under Core's
// exclusive authority RecoverCheck can confirm the recorded session-local
// Job like RecoverCommand, preserving the actual proof for another restart.
// An unbound profile is reported, never adopted. RestartRequired means the
// current host still holds pins and cannot release the slot. ReleaseCheck
// retires the proof only after Core has durably reconciled that specific run.
// Neither operation needs permission to start a new check.
//
// PrepareCommand instead checks colony storage permissions and resolves the
// installed executable under Windows or Program Files. Command.Run starts it
// in place, with a filtered system PATH, private home and temporary directories,
// and an authorized writable copy. Its container gets Modify, not permission
// or ownership changes, on work. Its Job adds all eight UI limits and a
// protected session-local name. On natural exit (even nonzero), after Job
// zero, complete I/O and durable closure, Collect gets bounded, untrusted
// candidates from the copy in memory, before cleanup. It gets no partial
// list on a failed walk. Core alone decides whether to apply or disclose them.
// RecoverCommand requires Core's exclusive command slot. With the root locked
// and the recorded session matched it may confirm an interrupted command by
// terminating the named Job and observing zero, or by exact name absence.
// With no fence, only empty slots and known interrupted marker writes may
// be removed. Recovery never launches, collects or applies anything.
//
// WorkSeeds and Variables are Core-assembled backend inputs, not model controls.
// Directory and path-valued Variables are relative to the owned input/work tree.
// Literals are explicit, never inherited. Existing calls retain their sealed-
// input working directory and fixed environment. USERPROFILE can name owned
// work; SystemRoot/WINDIR declarations must equal the native values. Reserved
// native variables cannot be overridden. Started reports the suspended root PID
// once, before resume. Receipt records the actual argv, directory and environment.
// ChargedInput preserves argv, path, variable, stdin and file-content charging;
// callers comparing materialized capacity must include that metadata overhead.
// IOJoined and OutputComplete describe sealed pumps before cleanup, not resource
// reusability or output-publication authority; CompleteSealed is unchanged.
// Job memory limits native commitment, not physical RAM. Usage memory peaks are
// the reported native counters, not a claim of physical RAM or commitment.
// The time limit is aggregate user-mode CPU, separately from the hard CPU-rate
// cap and monotonic wall budget. Once stopping starts, StopGrace independently
// bounds proof, I/O completion and cleanup, including after a natural root exit;
// later cancellation or the wall deadline cannot consume that grace again.
// Cleanup retries sharing violations and access denials on owned paths. A
// persistent denial, including a DACL denying delete or a mapping outliving the
// Job, consumes the remaining StopGrace or Open's five-second recovery cap.
// Cleanup-pending prevents reuse and retains the closed fence until owned
// contents and the profile are removed. Failed closed-fence writes and final
// run-directory removal retain their existing quarantine behavior.
// A kernel API itself is not preempted by these between-operation deadlines.
//
// The child's environment reveals the host's LocalAppData path, hence the
// user name. It is required by AppContainer launch and is not a grant beyond
// the owned profile folder. The token holds ALL APPLICATION PACKAGES
// (S-1-15-2-1); any object granting it is reachable. Core's protected objects
// must never grant it.
//
// Windows may rewrite LocalAppData and TEMP/TMP into the owned profile. The
// environment otherwise contains native system paths, DWARF_WORK and explicitly
// declared Variables. No ambient credentials, PATH, home or caller-selected
// handles are inherited. The root has its own windowless console, whose host
// runs inside the Job under the run's AppContainer token.
// LPAC was rejected on the qualified host because its zero-capability Winsock
// initialization failed with 10107 and broke the Go payload's ordinary file I/O.
// There is no runtime LPAC fallback, capability expansion, or network exemption.
//
// This is process-crash resource fencing on the exercised Windows filesystem,
// not a new power-loss guarantee. Unsupported platforms refuse without effects.
package winexec

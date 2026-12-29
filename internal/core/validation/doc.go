// Package validation implements C4's synchronous Windows validation engine.
// It consumes frozen F4-17/F4-18 values, exact workspace subjects and host bodies;
// it appends no records, grants no authority and cannot promote a workspace.
// New, Run and RunMidTurn refuse unsupported systems before effects. The two
// entrances have distinct admission and evidence, but one execution backend.
//
// # Admission and lifetime
//
// A caller supplies the explicit nested workspace.ValidationCapacity and reserves
// the job's lane and aggregate resources before Run. The engine enforces its
// per-job materialization, output and process limits, checks CPU/memory requests
// against that profile, and never supplies a production capacity default. Memory
// and CPU are reservations for the host stages. The native Job enforces sandbox
// limits; gitprocess owns each host process tree.
//
// Attempt.Subject is an opaque value resolved by the same workspace Service.
// Its descriptor must equal the queued subject. Export verifies source currency,
// copies the exact tree under pinned C2 conversion inputs into a history-free
// private directory, re-normalizes its contents, then removes the private Git
// area. No workspace ref or hold survives export. Mutable scratch contents and
// its index never supply validation bytes.
//
// Prepared receives detached manifests and attempt_started inputs after export,
// overlay and environment preparation. The caller durably publishes those inputs
// and launch intent before returning nil; its callback may refuse launch.
// Started reports the suspended sandbox root PID. Only a verified resume proves
// sandbox execution. In a recovered gate finish Started can instead record a
// process run with positive closure proof: the PID and exit are unknown, as is
// sandbox execution. A restart cannot reconstruct a passing check.
// A Result is opaque and synchronous. Finish, Inputs and Bodies return copies;
// the result is evidence, never a reusable pass capability. The caller performs source,
// activation, deadline and attempt-binding guards before terminal bookkeeping.
// Release removes only the originally owned run-root identity, after the caller's
// durable terminal bookkeeping and proven native closure. Unconfirmed closure
// retains the run root/fences for recovery and Release refuses.
//
// # Go environment and overlay
//
// The full toolchain and dependency manifests are verified against real regular
// files: every listed file is read and hashed and the path sets must match, not
// merely a sampled executable or lock file. A Go environment's two roots are
// verified this way once per process for each root and manifest digest. The
// engine keeps, for every file, the size, last-write time, mode and file identity
// that an Lstat returned before the file was hashed. Before each later attempt
// it walks the root again and compares the path set and those values. When all
// are equal it reads no file content; on any difference, or without a record,
// it repeats the full verification, replaces the record on success and refuses
// as before on a mismatch. The record is process memory only, so a new process
// starts with a full verification. A change that keeps a file's size, last-write
// time and identity is not seen until the next full verification; like the rest
// of this route, the record is no defence against a same-user process that hides
// its writes. Dependency files are still rehashed on every attempt while they
// are copied. A Python interpreter is verified in full before each attempt.
//
// The executable is absolute, inside the pinned toolchain, hashed and
// build-version checked. OS/arch must match the host;
// declared Windows loader values must equal the host values. Manifest visitors
// are provisional until LoadFileManifest verifies the bounded body's digest.
// Unsupported configuration is unavailable, never silently repaired/downloaded.
// Local or quoted replacement targets in go.mod, go.work in the working
// directory, undeclared go.sum, missing dependency inputs and unsupported host
// values refuse before launch. A valid unquoted module/version replacement can
// use only the already pinned dependency cache.
//
// Every attempt has fresh home, temporary, Go temporary, module cache, GOPATH and
// build-cache directories, and no attempt is given a directory that another
// attempt can write. Dependency inputs are copied and rehashed into that fresh
// module cache. On the landing route the fresh build cache is filled from a
// build-cache seed before launch, as the module cache is filled from the
// dependency root.
//
// Before either Go route can start a seed or suite build, the materialization
// walk indexes regular files in the private subject after overlay. It checks
// every lowercase .s file except names starting with dot or underscore, across
// all tags and architectures, including vendor and nested modules. With cgo
// off, .S and .sx are not assembler roots. Only files reached by an include
// are checked as headers, whatever their suffix. An include must name a simple
// basename in the original package directory, an exact verified pkg/include
// header, or the compiler's private go_asm.h. Own files take precedence.
// All conditional arms are checked; directives in macro replacements and
// unsupported directive syntax are refused. checks_host_include_denied is an
// unlaunched infra_failure; the runner's stderr diagnostic identifies only
// the copied source and physical line, not the target or its contents.
//
// This rule covers the project copy, not the owner-pinned module cache or its
// archives. The dependency manifest and copy digests above still apply: Go
// can check a cached zip hash against go.sum without rehashing extracted files.
// The rule does not protect against same-user changes to private copies.
//
// The child environment is constructed from nothing, sorted by variable name,
// with only the frozen allowlist and fixed Go controls:
// CGO_ENABLED=0, GOENV=off, GOTOOLCHAIN=local, GOFLAGS empty, GOWORK=off,
// GOPROXY=off, GOSUMDB=off and GOVCS=*:off. Parent PATH, GOFLAGS, credentials and
// proxy settings are not inherited. These settings disable dependency acquisition;
// the compiler is still a host process consuming project-controlled input.
// The sandbox does not prove honesty of the in-process test protocol or prevent
// nonce reading, forged events or a same-user race on host files.
//
// The build-cache seed is the build cache the pinned go command leaves after it
// tests a generated package holding one empty test, with this route's own
// arguments and controls: the standard-library closure of testing and of Go's
// generated test main. A check that imports anything else compiles it into its
// own cache, as before. A seed is named by the SHA-256 of its recipe: the
// toolchain manifest digest, the toolchain root, OS and architecture, the seed
// arguments, the fixed Go controls and the generated files. It lives at
// Config.SeedRoot/g<key>; an empty SeedRoot means RunsRoot. The first landing
// attempt that finds no seed builds one inside its own run root under a separate
// host Owner, after Prepared, bounded by the shared deadline and process
// limit. The build's output is discarded and is no part of the attempt's
// artifacts or output budget. After positive closure and exit 0 the engine lists
// every cache file with its size and SHA-256, writes that manifest beside the
// cache and renames the directory to its final name. Other attempts in the
// process wait for that build, and a publisher that finds the name taken uses
// the published seed. Every attempt copies the listed files into its fresh
// cache and rehashes each one against the manifest, whose rows the process keeps
// from its first use. The copy is not charged to the materialization budget:
// it replaces cache bytes the child wrote uncharged before.
//
// The seed only saves work. A failed or interrupted build publishes nothing and
// is not remembered; that attempt, and any attempt waiting on it, runs with an
// empty cache. A seed with a malformed manifest, a missing file or a file that
// differs is never used: the attempt empties its cache and runs cold, and the
// engine removes the seed so that a later attempt builds a new one. A seed that
// cannot be read is left in place and the attempt runs cold. Only an unconfirmed
// closure of the seed build ends the attempt, as incomplete/recovery_pending,
// like any launched stage. Nothing removes the seed of an older toolchain;
// deleting a seed directory is always safe. A seed's manifest detects damage,
// not a same-user process that rewrites the seed and its manifest together. The
// mid-turn host build uses the same seed, under the rules given with that backend.
//
// Defining bodies overwrite subject copies and the generated canary is added
// only at its reserved path. Pins are read-only and hashed before launch (again
// after Prepared) and after positive closure. A changed/missing/unreadable pin
// cannot pass. The template body is reread after closure as well. Windows does
// not expose Git's executable bit; manifest modes remain the declared Git modes.
//
// # Go events and outcomes
//
// The pinned host Go command compiles only. The sandbox suite runs with
// -test.run=^(<sorted regexp-quoted top-level inventory names plus canary>)$
// and the remaining wall time. The host converts its sealed output, below.
// There is one explicit package and one expected import path. All inventoried
// subtest parents must be present. An emitted test/example/subtest outside the
// inventory is invalid output, including an unlisted child of a selected parent;
// unrelated top-level tests do not run. Fuzz targets and wider package selection
// are unsupported in v1.
//
// The streaming reducer rejects malformed/duplicate/unknown JSON members,
// truncated lines, unknown actions, duplicate or missing transitions, unexpected
// packages/nodes and inconsistent parent transitions. Test-event members are
// Time, Action, Package, Test, Elapsed, Output, OutputType, FailedBuild, Key,
// Value and Path. OutputType is allowed only on output, with the closed values
// empty, frame, error and error-continue; error text never substitutes for a fail
// terminal. attr (Key/Value) and artifacts (Path) are informational only while
// their inventoried test is running. Artifact paths are not opened or collected.
// Build events admit only ImportPath, Action and Output; build-fail plus any
// executed test is inconsistent. Unknown actions and other values fail closed.
// A bounded shared stdout/stderr budget reserves manifest/integrity metadata
// first. Overflow cancels the job, retains only the bounded prefix and cannot
// pass. Closure seals collection so even an unjoined writer cannot mutate an
// already returned result.
//
// The canary logs its exact binding and suite PID from TestDwarfCanaryV1, then
// deliberately calls testing.Errorf. Exactly one bound marker in that test's
// output, one run and one fail terminal are required. A missing, ambiguous,
// unbound or unexpectedly passed canary sets runner_suspect. This detects
// accidental bypass and protocol disagreement, not adversarial suite forgery.
//
// Precedence is cancellation/deadline; native closure; integrity; malformed or
// overflowing output; cached output; build failure before execution; no execution;
// canary; package/required terminals; native exit reconciliation; required skip;
// required failure; pass. Non-executing TestMain exit 0 is no_status. A complete
// pass requires every required node passed, the expected canary failure, package
// fail and native exit 1, live tree/root/I/O closure and verified pins. A failing
// required assertion is failed only after those same prerequisites; other
// problems are not relabeled as assertion failure. Summary assumes its caller
// has already grouped identical comparison identities: pass+fail is flaky,
// unknown/interrupted inputs otherwise inconclusive, and homogeneous passes or
// failures retain their respective result.
//
// # Python unittest execution
//
// The closed adapter pairs are go-test-json/1 and python-unittest/1. As a
// producer rule, a Go check requires an environment without a python member,
// and a Python check requires one with that member. Setup, admission and both
// runner entry points refuse mismatches before effects. Capacity uses the
// selected environment's ValidationCPUUnits, not an absent gomaxprocs value.
//
// Python's order is preflight and adapter digest; template equality; full
// interpreter manifest and executable hash verification (no Go buildinfo);
// empty dependency manifest verification, without reading a dependency directory;
// subject export; lock-file verification before overlay; nonce and canary
// generation; defining-file overlay; materialization budget; pin verification;
// manifest; Prepared; pin recheck; one sandbox launch and closure; protected
// input and template recheck; frame reduction and reconciliation. The original
// interpreter folder is only a verified copy source. A changed lock is lock_changed;
// missing/differing interpreter files or nonempty dependencies are
// environment_unavailable; unavailable template/defining bytes are
// definition_unavailable. These prelaunch refusals are infra_failure with
// started false, closure not_started and canary not_run.
//
// The staged interpreter receives -I -S -B -u and relative driver and plan
// paths. The executor supplies the private temp and resolves the requested
// environment against the fresh work tree, as described below.
// No PATH or PYTHON* variable is passed and no Go controls are synthesized.
// Defining paths are subject-relative; lock paths, import roots and inventory
// file names are working-directory-relative. Import roots retain declared order.
// UnittestNode supplies each file/module/class/method split.
//
// The original embedded standard-library driver duplicates stdout to a private
// non-inheritable descriptor and redirects descriptor 1 to stderr before loading
// unittest or subject code. Immediately after reading the plan it resolves each
// relative import root, inventory file, bytecode-cache and canary path against
// the directory of the plan's absolute path, using abspath, dirname, isabs, join
// and normpath only, never realpath. Absolute values remain exactly as supplied.
// Resolution precedes the start frame; the per-name file check stays per name.
// It reports sys.implementation.name and the exact
// sys.version string, compared byte for byte with toolchain_version both inside
// the driver and by the host, together with PID and isolated/no-site/no-bytecode
// flags. Exercised support is official Windows 64-bit embeddable CPython 3.15.2.
// It sets a fresh bytecode-cache prefix before adding import roots first in
// sys.path. Every inventory name independently checks the imported module's
// normalized absolute file path and the TestCase class's own module/qualified
// name. A load error stops all tests. No discovery or load_tests hook is used.
//
// Driver, plan and JSON-line frames are not frozen. Frames carry version 1,
// consecutive seq, nonce and event; events are start, refused, load_error, loaded,
// test_start, result, test_stop, fixture, driver_error and end. Loaded lists
// inventory names in order. Frames contain no paths, tracebacks or exception
// messages except the canary result's message; ordinary output and tracebacks
// go to stderr. The suite runs inventoried tests followed by the private canary;
// callback overrides call unittest.TestResult first. End reports tests stopped,
// base testsRun/failure/error/skip/expected-failure/unexpected-success counts,
// and code. os._exit preserves code 1 for a completed run, 2 for load errors,
// 3 for runtime refusal and 4 for an exception outside a test.
//
// Within a started/stopped required node, any failure, error, sub_failure,
// sub_error or unexpected_success is failed; otherwise skip or expected_failure
// is skipped; otherwise exactly one success is passed. Passing subtests
// (sub_success) may accompany that success. A success alongside a failing or
// skipped result, or no terminal result, is invalid. Unstarted nodes are missing;
// started but unstopped nodes are unfinished.
//
// The canary is DwarfCanaryV1.test_dwarf_canary_v1 in the outside-subject module.
// It deliberately fails with DWARF_UNITTEST_CANARY_V1:<nonce>:<pid>. Exactly one
// start, one failure result with that exact message, and one stop bind it to
// both the start-frame PID and the native root. Its start follows the stop of
// every required node that started, and no required node starts after it;
// never-started nodes do not obstruct this binding. A marker elsewhere, extra
// result or error is ambiguous; a wrong marker nonce/PID is unbound. A success,
// skip or expected failure is passed; no start is missing. Those four states set
// runner_suspect. Before entry to the test loop the canary is not_run.
//
// First-match precedence is:
//  1. Deadline (timeout), or cancellation/stop with its existing reason.
//  2. Unproven native closure (recovery_pending).
//  3. Changed/missing/unreadable defining pins or template (integrity reasons).
//  4. Output budget exceeded (output_truncated).
//  5. Malformed frames, identity/order/name errors or counter disagreement
//     (invalid_output).
//  6. Refused or mismatched runtime declaration (runtime_mismatch).
//  7. Load error (unittest_load_error).
//  8. Driver error (unittest_runner_error).
//  9. No required start and no fixture frame (no_execution).
//  10. Canary other than expected_failed (its canary_ reason).
//  11. A class/module fixture callback outside a test (unittest_fixture_error).
//  12. Missing/unfinished required node or absent end (terminal_missing).
//  13. Unknown native exit, disagreement with end code, or code not 1
//     (exit_mismatch).
//  14. Any required skip (skipped/required_skipped).
//  15. Any required failure (failed/required_failed).
//  16. All required nodes passed (passed/required_passed).
//
// Steps 6-8 are infra_failure/not_run if no test started, incomplete otherwise.
// Steps 2-5 and 10-13 are incomplete when a required node started, no_status
// otherwise. A fixture can therefore yield no_status with missing nodes and a
// bound canary, but never masks a suspect canary. Step 9 is no_status.
// Passing additionally requires R+1 tests run/stopped, one failure (the canary),
// and zero errors, skips, expected failures and unexpected successes. Counters
// are cross-checked against callbacks, not used instead of named results.
// Integrity remains the FileManifest of defining-file pins only; the stored
// template is reread too. The outside-subject driver, plan and generated canary
// are separately protected controls. Candidate code still runs in the interpreter and a
// targeted in-process forgery remains outside this accidental-failure detector.
//
// # Exact digest preimages
//
// All JSON below is compact encoding/json output of typed structs in the stated
// field order, UTF-8, with no final LF. UUIDs use lowercase canonical text;
// digests and nonce use lowercase hexadecimal. Check, environment and inventory
// hashes use only CheckPreimage, EnvironmentPreimage and InventoryPreimage;
// capacity_profile_sha256 remains opaque to this engine.
//
// adapter_sha256 = SHA-256 of {"schema":1,"runner_sha256":R,
// "adapter":"go-test-json","adapter_version":1,"template_sha256":T}.
// R is the current host executable's raw SHA-256; T is SHA-256 of the template
// returned by CanaryTemplate("go-test-json", 1). AdapterDigest takes R and the
// check's adapter pair; unknown pairs return ErrUnsupportedValidation.
//
// For python-unittest/1 the adapter preimage is
// {"schema":1,"runner_sha256":R,"adapter":"python-unittest","adapter_version":1,
// "template_sha256":T,"driver_sha256":D}, in that order. T and D hash the exact
// embedded LF template and driver bytes. Its nonce preimage has the same fields
// as Go's below, with protocol "unittest-fail-v1". The template's literal
// <nonce> is replaced by the 64 hexadecimal digits N, with no other substitution;
// canary_sha256 hashes that generated module. Its marker_sha256 hashes exactly
// DWARF_UNITTEST_CANARY_V1:<N>:<positive canonical decimal PID>, without an LF.
//
// nonce_sha256 = SHA-256 of {"protocol":"go-fail-v1","attempt_id":A,
// "run_id":U,"binding_sha256":B,"template_sha256":T,"nonce":N}.
// N is 32 cryptographically random bytes encoded as 64 hex digits, generated
// only after source export succeeds. CanaryTemplate's first substitution is
// the pinned package name; its second is strconv.Quote of this compact binding.
// canary_sha256 hashes the exact substituted Go source bytes, including its LF.
//
// marker_sha256 = SHA-256 of the UTF-8 bytes
// DWARF_CANARY_V1:<compact nonce-binding JSON>:<positive canonical decimal PID>.
// The testing log's indentation, dwarf_canary_v1_test.go:<line>: prefix and
// final LF are excluded. The marker must occur once in the canary's output;
// the binding must byte-equal this attempt's JSON, not merely decode similarly.
//
// concrete_environment_sha256 = SHA-256 of
// {"schema":1,"variables":[{"name":K,"value":V},...]}.
// Go hashes its host build environment, sorted by case-sensitive name,
// including actual absolute run paths. Python instead hashes
// its request variables in the manifest's work-tree form below, with the same
// schema, member order and name ordering. It cannot hash sandbox absolute paths,
// which the executor allocates only after Prepared. The executor's fixed
// environment block is not part of either the request-variable digest or list.
//
// # Manifest artifact and retained bytes
//
// The planned launch block is compact typed JSON, no LF, in this field order:
// schema (1), argv, working_directory, environment, then plan for Python.
// For Go it describes the host build, using absolute paths. Python records
// the planned sandbox request. Gate runs with a native receipt use an envelope
// with planned (that block) and native (the actual sandbox launch, including
// absolute paths, rewritten environment and limits). Mid-turn retains the
// actual launch separately as native_receipt. A cut-off block is incomplete.
// Artifacts have unique kinds in lexical order. The caller publishes detached
// Bodies and the MaterializedManifest and OverlayManifest in Inputs before
// referring to them. Python's overlay and integrity artifacts contain only
// defining files, never the outside-subject canary.
//
// The Python plan records nonce, toolchain_version, import_roots, inventory,
// bytecode_cache and canary. Inventory entries give name, file, module, class,
// method. The Python request uses relative names:
// argv starts with "py/<executable path below toolchain_root>", then -I -S -B -u,
// then the driver and plan relative to the working directory. Clean
// "s/<working_directory>" has one "../" per element, followed by "r/driver.py"
// or "r/plan.json"; for "." these are "../r/driver.py" and "../r/plan.json".
// working_directory is "work:" plus that cleaned s path. Environment entries
// remain name/value pairs sorted by name: literals are unchanged, USERPROFILE
// is "work:state/home", and each declared run_path is "work:state/<run_path>".
// The "work:" prefix denotes the request's TreePath, not a literal child value.
// The executor supplies its fixed variables separately. The plan is exactly
// the staged JSON: roots "../s/<working_directory>/<root>", inventory files
// "../s/<working_directory>/<file>", bytecode_cache "../state/bytecode", canary
// the generated file's name. These relative paths are cleaned and use forward
// slashes. For working_directory "suite" and root ".", for example, argv ends
// "../../r/driver.py", "../../r/plan.json"; cwd is "work:s/suite", import root
// "../s/suite", and a file test_required.py becomes "../s/suite/test_required.py".
// Its nonce and toolchain_version are unchanged. Native absolute paths and the
// resulting child environment appear in the host-private native receipt.
//
// # Shared host build and contained execution
//
// RunMidTurn consumes an opaque workspace.CapturedScratch, not a proposal or a
// live scratch path. It shares the gate's pin verification, overlay, environment,
// canary, inventory selection, reducer and outcome precedence. A closed switch
// supports go-test-json/1 and python-unittest/1; any other pair returns
// ErrAdapterUnsupported before effects. It appends no records. Its caller owns
// lane admission and durable start/finish. Both recipes use the defined backend
// token windows-host-build-appcontainer-run-v1. The token does not imply a host
// build: Python has none. Its native pass proof and closure over every launched
// stage are the same rules; there is no new token or gitprocess fallback.
//
// The mid-turn caller's Bind function receives the queued root identity, runner
// and adapter digests, materialized-manifest digest, wall and stop grace before
// canary generation. Prepared receives the resulting binding and detached inputs
// before any process. Started describes the suspended sandbox PID before resume.
// For Go, Finish.Started is already true if the host build started. A compiler failure
// uses the existing infra_failure/build_failed path with canary not_run and
// native state not_started. No sandbox process exists in that case.
//
// Go's fresh host source/dependency/state copy builds with the pinned cmd/go:
// test -c -vet=off -json -p=1 -o <host>/suite.exe <package>. Before that build the
// fresh build cache is filled from the build-cache seed described above: the
// same seed, under the same name, that the landing route uses, since test -c
// compiles the standard library exactly as test does. The seed step runs only
// after Prepared has returned and the pins have been rechecked, so every process
// of a check follows its Prepared notice. An attempt that finds no seed builds
// one under the host Owner root h/g, staged inside its own host area and bounded
// by the run's deadline less its stop grace and by the check's wall time and
// process limit; the build's output is discarded. A missing, failed, damaged or
// unreadable seed is handled as on the landing route: the build runs with an
// empty cache and the result is the same. A seed build that is not positively
// closed ends the attempt incomplete/recovery_pending with unconfirmed proof
// and that build's process facts, like any other launched stage. The suite
// build's Owner must close positively before the sandbox can launch.
//
// A test2json binary is built from that same pinned toolchain with a host Owner
// in the attempt's private host area. After positive build closure and exit 0,
// the binary is hashed and its sha256 sidecar written; only then is the complete
// directory renamed to Config.SeedRoot/t<toolchain-manifest-digest>, where an
// empty SeedRoot means RunsRoot. A publisher that finds the name taken discards
// its own build and uses the published entry. Failed provisioning is not cached:
// a later caller or live waiter uses its own attempt to try again. A retained
// entry must be regular and match its SHA-256 before every execution. An entry
// found invalid when it is looked up is removed and built again, once, by that
// attempt. An entry that fails the check made just before conversion ends that
// attempt incomplete/invalid_output and is removed, so that the next attempt
// builds a new one. An entry that cannot be read is left in place. Deleting a
// converter directory is always safe.
//
// For Go, only suite.exe is sealed input. The verified source copy, including defining
// files, canary and testdata, streams into writable work/s. The child runs at its
// package directory with -test.v=test2json, the same -test.run selection,
// -test.timeout, -test.count=1 and -test.paniconexit0. No Go executable, toolchain
// or dependency cache is staged. Each declared run-relative variable names its
// own empty work/state/{home,temp,gocache,gopath,gomodcache,gotmp} directory; no
// sentinel file or alias to work is used. USERPROFILE names declared home, or
// work itself when no home is declared. Literals and equal-native loader values
// stay unchanged. No host home, PATH or ambient credential is inherited.
//
// Python verifies the placed interpreter and empty dependency manifest before
// creating its run root. The host exports a subject or copies CapturedScratch
// and obtains its binding before generating the canary. Lock files on the copy
// are verified before the defining-file overlay; materialization budget, pins
// and manifest follow. No driver, plan, canary or state folder is written under
// the host area. Every interpreter manifest row streams through a FileSource as
// sealed input "py/<row path>", with its byte count and SHA-256 verified again
// while staging. Program names the staged executable itself, with no wrapper.
// The subject after overlay streams into work/s. Only r/driver.py, r/plan.json,
// r/<canary file> and empty state/home, state/temp and state/bytecode directories
// join those work seeds. No other files are staged. The canary stays outside the
// subject and its overlay manifest. The child runs at work/s/<working_directory>.
//
// Python's request contains USERPROFILE at work/state/home and the declared
// literal or work/state/<run_path> variables, ordered by name. No PATH, PYTHON*
// or Go control is added. TMP and TEMP are the executor's, and Windows points
// them at the container's own temp. state/temp exists only for a declared temp
// run_path. LOCALAPPDATA and DWARF_WORK, like TMP and TEMP, are executor-reserved;
// a declaration of a reserved name is refused before any process.
//
// Python charges the complete staged request and counts files plus directory
// seeds before Prepared. Then come Prepared, pin recheck, overlay artifact,
// one executor.Run and closure. Finish.Started follows the receipt's root PID;
// no process means a prelaunch refusal with canary not_run and closure
// not_started, unless cancellation or deadline preserves the not-started return.
// The native state remains the receipt's. There is no host Owner, build,
// converter or conversion; all Python statements, including startup, execute
// inside the AppContainer. Each check gets its own sealed interpreter copy.
//
// The bound wall is recorded before preparation. Native wall is reduced again
// at launch to leave StopGrace before the deadline, never exceeding that binding.
// UserCPU is native wall times ValidationCPUUnits (GOMAXPROCS for Go, cpu_units
// for Python); CPUPercent is the corresponding fraction of NumCPU, rounded down
// and clamped to [1,100]. Job commitment is the declared memory reservation;
// the process limit is the check's. ChargedInput includes Go's binary and source,
// or Python's interpreter, subject and three run files, plus the executor's
// unchanged argv/path/environment overhead. It must fit per_job.materialized_bytes,
// and staged files plus directory seeds must fit the profile's file count.
// ErrNativeCapacity is a refusal before native admission, not a fallback;
// Python's charge is known before Prepared, while Go's check follows its build.
// Only an observed Job notification supports a specific native cutoff reason.
// Notifications are best effort. Peaks and cumulative process counts do not
// establish a denial. CPU enforcement can overshoot. Neither check route has
// network access or a fallback to the host. Implicit child streams opening
// NUL, real-path resolution and long Windows paths can fail on both routes.
//
// # Streams, facts and retention
//
// DiagnosticText derives ordered Go diagnostics through the existing event
// decoder and required results, or Python stderr in stream order, from detached
// bodies without changing runner or gate outcomes.
// The owner's pager and event check recognize Python finishes by the recorded
// canary template digest: diagnostic shows stderr in stream order and events
// shows the driver's records.
//
// For Go, successful build JSON is diagnostic stdout, never fed to the test reducer.
// Failed-build JSON alone supplies that attempt's package start/terminal.
// Otherwise cached test2json -p <inventory-import-path> -t converts native stdout
// under a host Owner; only that converted stream reaches the reducer.
// test2json supplies exactly one package start and terminal. No synthetic test
// or package pass is invented. A crash, incomplete conversion, truncated output,
// missing canary or missing required terminal remains nonpassing under the shared
// precedence; cancellation/deadline wins. Native stderr is diagnostic only.
//
// Python feeds receipt.Stdout unchanged to newUnittestReducer and reconciles
// with reconcileUnittest after closure. Its artifacts are overlay, integrity,
// events (that exact stdout), stderr (the exact stderr) and manifest; no stdout
// artifact or conversion exists. Stderr is ordinary output, including any
// interpreter startup diagnostic: nothing is filtered, matched or stripped.
// It consumes the output budget like every byte. An incomplete stream or native
// receipt reaches reconciliation as output_truncated; stop and integrity retain
// their existing precedence. The canary PID must equal both the start frame and
// the native root PID. HostBuild, ConverterBuild, ConverterLookup and Conversion
// remain zero; native timing and staging figures are recorded as for Go.
//
// The aggregate output budget covers retained host/native stdout, stderr,
// events, metadata and the native receipt; overflow retains a bounded prefix
// with incomplete evidence. Both entrances require exact observations for
// the protected work-seed ordinals, in addition to the host and stored-template
// rechecks. Native handles pin the files and containing names through Job-zero
// and I/O closure. Verification uses actual sizes and digests; incomplete
// observations cannot pass. No other work or profile files are collected.
//
// MidTurn returns validation-owned facts, never a winexec type. Receipt is an
// unfrozen, host-private encoding/json diagnostic: native Receipt fields plus
// Limits, with Stdout/Stderr omitted as bytes (null); the byte streams are retained
// only as artifacts. ReceiptComplete says whether its entire encoding fit.
// Exit facts describe the sandbox if launched, otherwise the host build. Closure
// proof is the conjunction over stages actually launched: Go's seed build,
// suite build, converter build, sandbox and conversion, or Python's sandbox
// alone. An unconfirmed stage, failed close or pending native cleanup prevents
// a pass and retains the reservation. A positive closure is not a reuse grant.
//
// CheckLayout places v<full queued UUID> under RunsRoot for a gate attempt or
// under the recorded capture root for mid-turn work. Its h directory contains
// separate Owners b (candidate build), g (seed), t (converter build) and j
// (conversion). OpenCheck binds n to that same full UUID after Prepared and
// before any host or sandbox stage. Native process runs have distinct UUIDs.
// Seed, builds, staging, sandbox execution, conversion and reduction share
// one work deadline after the pin recheck. Closure alone uses stop grace
// (five seconds at the gate, configured at mid-turn).
//
// ReleaseCheck retires the native slot only after durable bookkeeping.
// Recovery checks every Owner and the native slot, even for pending cleanup
// after a durable finish. A retained Job proved empty or exact name absence
// in the recorded session can establish closure, never a successful test.
// A later cleanup does not rewrite a historical mid-turn quarantine. Only
// legacy recovery uses the old short layouts and RecoverMidTurn. An old
// host-run gate pass is not evidence for a new landing intent.
package validation

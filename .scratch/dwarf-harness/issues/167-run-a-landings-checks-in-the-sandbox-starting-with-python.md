# 167: Run a landing's checks in the sandbox, starting with Python

Status: resolved
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C4 landing checks in C10's executor (D206, D217)
Blocked by: None (can start immediately)

## What to build

Run the checks of a landing in the sandbox, starting with Python. Today a landing's checks run code an agent may have written under the owner's own account, with his files, his stored keys and the network in reach. The checks an agent runs during a turn (ticket [152](152-run-the-declared-checks-during-a-turn.md)) already run in a sandbox without network, and so do the commands of ticket [164](164-let-an-agent-run-commands-inside-a-sandbox.md). After this ticket a landing's Python checks run in that sandbox on a private copy of the change, and pass and fail, the limits and the evidence mean what they mean today. The Go toolchain can't run in the sandbox yet, because the sandbox denies its child processes the null device; the ticket finds out whether that can be solved, and until it is, Go checks run as today and the terminal says so. It ends with a table of every other program the host starts and whether it can be sandboxed, from which the owner picks the next tickets.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The goal and its order are the owner's (D217), and building it needs no further approval from him; the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer. Nothing it builds or runs needs administrator rights.
- By the owner's decision a landing's checks are sandboxed before an agent that edits a Git project gets web access (D217).
- Uses ticket [17](17-run-admissible-required-go-checks-on-exact-candidates.md)'s runner, ticket [18](18-validate-python-candidates-with-reconciled-test-evidence.md)'s Python checks and ticket [20](20-publish-only-the-validated-cumulative-prefix.md)'s gate as built, and ticket [45](45-run-and-positively-close-a-restricted-windows-process-tree.md)'s executor as tickets 152 and 164 use it: no second runner, executor or check list. It makes no claim beyond what that executor has proven; qualification stays with ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md).
- During a turn, ticket 152 builds a Go check's test binary on the host and runs only that binary in the sandbox. A Python test that needs the null device, the network, a host tool, a file outside the copy or real-path resolution, or a path near Windows' length limit, can fail there although it passes at a landing today (the `validation` package's documentation). Any change to what the sandbox allows is ruled in the design, shown by this ticket's own runs, and holds for ticket 152's checks and ticket 164's commands too.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).

## Scope boundaries

- A landing's checks only. Git, the host's builds and the other programs it starts keep running as they do; the table at the end covers them.
- Left to the design: which checks the sandbox takes, how a repository's own files reach the copy, and what a check that writes files means.
- On Linux and macOS nothing changes: the checks runner refuses there before anything starts, as ticket 152's tool and ticket 164's commands refuse with a stated reason (D138).
- A mid-turn run still counts toward no landing (D185), and what a workspace declares doesn't change.

## Acceptance criteria

- [x] On Windows a landing's Python checks run in the sandbox, on a private copy of the exact content being landed, without network. The runner gives a check no access to the owner's private files, the colony's storage or other agents' work outside the run's own folders, and passes it no stored credential. The evidence and the documentation state what the executor still leaves readable, such as files open to all application packages; this ticket claims no stronger isolation. Proof: in the built program, code that a Python test imported was refused a file outside the project, one of the colony's records and the project's own copy of the changed file, and couldn't connect to a program listening on this computer or to an address on the internet; the listener saw no connection. Run directly on the computer, the read and connection probes succeeded for all three files and both addresses. Each check runs on its own copy of the exact change, exported without history, and gets no credential, PATH or home folder from the host (the `validation` and `winexec` package documentation). Core grants access to the run's own inputs, work and profile, not to other agents' folders. Windows can still allow reads of files open to all application packages, including in other work. Before launch Core checks the colony root's permissions, not every folder beneath it, as for ticket [164](164-let-an-agent-run-commands-inside-a-sandbox.md)'s commands. This run didn't try another agent's files. The README's "What happens at a landing" and the `winexec` documentation say what a test can still reach: files open to all application packages, the Windows user name in a folder path, and a disk with no quota. Ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md) qualifies the sandbox; this ticket claims nothing more.
- [x] Pass and fail keep their meaning: a landing passes only when every declared check passes, and a check that fails, is cut off or can't complete refuses it with its output, as today. The same declared tests run within the same limits, and the landing's evidence keeps every fact it records today and also says whether each check ran in the sandbox. When the recorded evidence shows that the sandbox caused a failure, the landing says so; otherwise it says that the cause is unknown. The documentation lists the failures of this kind that real runs have shown. Proof: in the built program a passing Python check moved `main`; a failing one refused the landing with its test named and its output readable through `/output @N diagnostic`; a test that tried to print about 8 MB was stopped for excess output and refused it with "The check produced too much output."; and a failed Go build refused it with no test run. Each check keeps its declared tests and configured limits; criterion 4 says how they are enforced. Core writes `backend` on each new F4-17 landing, hook, explicit or reproduction request and `execution` on each corresponding attempt finish (F4-167, D221). The finish records whether the candidate Go build and sandboxed test program ran, or that the answer is unknown. A request alone does not prove execution. Every earlier fact and byte is kept. A pass needs the sandbox's own proof that the test program ran and closed. A cause that trusted launch and limit facts establish, such as too much output, is named; otherwise the result says "The evidence doesn’t show whether the sandbox caused this failure." The README's "What can go wrong and how to fix it" lists them: ordinary Go builds couldn't open `NUL` in the sandbox (tickets 152 and 164), and a child program without explicit streams may try to open it, as ticket 152's run showed; it lists real-path, long-path, missing-program and outside-file failures beside them as possible ones, and says that Python's start-up messages count toward the output limit.
- [x] No check falls back to an unsandboxed run silently. When the sandbox can't run a Python check, the landing says why, with a cause the owner can act on. Proof: S3 removed the route that ran a check's tests on the host, and its reviewer found no way to land without a sandbox pass and no fallback to the host. When the sandbox can't run a check, the landing is refused with what happened and what to do; S4b's controlled presentation scenarios show, for example, "The sandbox couldn’t start this check. Check the runtime installation and the length of the project’s paths." and "The project files and programs this check needs are more than DwarfHarness may copy. Include fewer files, or review the space allowed for one check."
- [x] Time, memory, processes and output are bounded as today. Cancelling the landing, reaching a limit or losing the host ends every process a check started. Proof: in the built program a test tried to print about 8 MB and was stopped for excess output. After `/land cancel` and again after killing the host, the marked Python child disappeared from the process query within the driver's 20-second wait and `main` did not move. After restart the window reported an interruption, the run folder was empty and a fresh landing later passed. After preparation and the pin recheck, cache preparation, builds, staging, execution, conversion and reduction share one work deadline. Closure has separate stop grace. Windows enforces the sandbox's Job limits; CPU and memory are reservations for host stages. Limit notifications are best effort and CPU enforcement can overshoot (`validation` package documentation). The sandboxed test and its children share a named Windows Job. Core tracks host stages separately. On restart it reconciles the old attempt without rerunning it. If it cannot establish ownership, closure or cleanup, recovery stays pending and capacity can remain reserved. S3's reviewer found an ordinary landing time-out closing normally. `TestContainedLandingRecovery` (`internal/core/winexec`) observed at least two active processes in the retained Windows Job before successful recovery, zero afterwards, and the same closure proof after a second crash.
- [x] The ticket finds out, from real runs, whether the Go toolchain can build and run a check in the sandbox without weakening it and without administrator rights, and its evidence records each way tried and what it showed. If one works, the ruling says whether Go checks join the sandbox in this ticket. Until they do, Go checks run as today, and the terminal says so at each landing that runs one. Proof: the brief and the ruling read the real runs of tickets 152 and 164 and had them not repeated. In ticket 152's, Go copied into the sandbox stopped at its first child because it couldn't open `NUL`, while a build on the host with only the test program in the sandbox passed twice. In ticket 164's probe, ordinary builds and tests failed on `NUL` with real pipes, settings and an extra handle; mapping the device per tool built only a tiny library, into a file that keeps data; a network capability didn't help and opened the network; and the low-integrity tokens that built were online. None kept the sandbox offline and whole, so the ruling put Go's tests in the sandbox and left its builds and output conversion under the owner's account. In the built program Go's start-up code couldn't read the private file or the colony record and couldn't connect to the local listener. The window prints the policy once, before it first submits a landing, an explicit check or a reproduction. It says "Go builds and output conversion still run under your account." Disclosed finishes report what the record establishes, including uncertainty.
- [x] The README and the warnings shown where a right is given, which now say that landing checks run under the owner's account, say exactly which checks still do. Proof: the README's sections on giving tools, reading websites, searching, ordinary folders, commands and task lists, the `/tools` confirmations for all public websites and service rights, and its notices for giving search, folder-change rights and commands now say "Python tests and Go test binaries run in an offline sandbox. Git, Go builds and Go output conversion still run under your account." The README's "What happens at a landing" says the same and what a test can still reach. S4's reviewer found no broader claim in them.
- [x] The ticket ends with one table for the owner of every other program the host starts: Git, the Go builds behind hooks and mid-turn checks, the Go package helper and any other the code shows. For each it says what the program may touch, whether it handles anything an agent wrote, and whether it can run in the sandbox. Further tickets are his to pick from it. Proof: the table at the end of the Answer, the brief's census as the ruling corrected it; the evidence keeps its record with every source.
- [x] The built program shows it on Windows: a passing and a failing Python landing in the sandbox, a check that tries to read a file outside its copy or to reach the network and is denied, and a Go landing with the terminal's notice. Proof: the run described in the Answer.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: in the built program a failed test's result said that the evidence doesn't show whether the sandbox caused it and how to read the output, and too much output, a failed Go build, a cancelled landing and an interrupted one each said what happened and what to do next. S4b's controlled presentation scenarios showed further examples, among them a sandbox that couldn't start the check, a check too large to copy and a host stopped before it recorded whether the tests ran. Every new cause has a sentence and a next step in the terminal's table (`internal/core/terminal/causes.go`), such as "A protected check file changed or couldn’t be verified. Restore the check inputs and try again.", and a refused assembler include says to use a simple header name in the same package or a pinned Go header.

## Answer

The owner lands a change as before, with `/land`. On Windows each check now gets its own private copy of the exact change, and its tests run in the offline sandbox that agents' commands (ticket [164](164-let-an-agent-run-commands-inside-a-sandbox.md)) and mid-turn checks (ticket [152](152-run-the-declared-checks-during-a-turn.md)) already use: Python tests wholly, Go tests after Go has built them under the owner's account. Files the tests create or change don't go back into the project, and nothing is run again outside the sandbox. Checks a hook starts, checks the owner requests and reproductions of a failure take the same route; checks an agent runs during a turn still count toward no landing (D185). The window prints the policy once, before it first submits a landing, an explicit check or a reproduction. Disclosed finishes report what the record establishes, including uncertainty.

The excerpts come from the built program's run on a test colony with the agents Scout and Builder, where a stand-in for the model provider answers each `Script …` message with fixed tool calls. The colony was set up for a Python project with one check, `unit`; later in the run a Go check, `go`, was added beside it. The first landing:

```text
>>> /land
Scout, Work: Asking to land this change. To cancel: /land cancel Scout/Work
DwarfHarness: Recording a check request upgrades this colony. Older builds won’t open it. Keep a backup made with the host stopped if you need to go back.
DwarfHarness: Your tests run in an offline sandbox. Go builds and output conversion still run under your account.
DwarfHarness: Tests that need the network, another program or files outside the copy can stop a landing. See ‘Landing a change’ in the README.
Scout, Work: landing the change; running the required checks
Scout, Work: LANDED: main now has this change.
Scout, Work:   Tests ran in the offline sandbox.
```

Afterwards a copy of the colony no longer opened in the program built from 988d9d2, which changed no record in it:

```text
DwarfHarness: Couldn't finish starting the host. Check the colony's files and run the doctor command with the host stopped before trying again.
```

Scout then changed `greeting.py` so that, when the test imported it, it tried to read a file outside the project, one of the colony's records and the project's own copy of `greeting.py`, to connect to a program listening on this computer and to an address on the internet, and to rewrite its own test. Run directly on the computer, the read and connection probes succeeded for all three files and both addresses:

```text
READ a private file | READ the colony's records | READ the project's own folder | CONNECTED to this computer | CONNECTED to the internet
```

In the sandbox it managed none of it, and the listener saw no connection. The test reported what it found, and `main` didn't move:

```text
>>> /land
Scout, Work: Asking to land this change. To cancel: /land cancel Scout/Work
…
Scout, Work: NOT LANDED: a required test failed: dwarf_starter/test_starter.py StarterTest.test_greeting_is_text (check unit)
Scout, Work:   Tests ran in the offline sandbox.
Scout, Work:   The evidence doesn’t show whether the sandbox caused this failure. Read the check output with /diagnostic on, then /output @13 diagnostic.
Scout, Work:   After fixing the problem: /land Scout/Work
>>> /diagnostic on
DwarfHarness: Diagnostic mode is on for this connection; guarded local detail may be shown.
>>> /output @13 diagnostic
…
Scout, Work output: AssertionError: PROBE DENIED a private file (PermissionError) | DENIED the colony's records (PermissionError) | DENIED the project's own folder (PermissionError
Scout, Work output: ) | NO CONNECTION to this computer (TimeoutError) | NO CONNECTION to the internet (PermissionError) | COULD NOT CHANGE the test (PermissionError)
…
```

Builder's change returned 41 where its test expects 42 and tried to rewrite that test to pass; the test the check names still failed it, and the landing was refused:

```text
Builder, Work: NOT LANDED: a required test failed: dwarf_starter/test_starter.py StarterTest.test_answer_is_42 (check unit)
Builder, Work:   Tests ran in the offline sandbox.
```

`/land cancel` during a test that had started a child program refused the landing at once and said that the check was still stopping and to wait before landing again. The host was then killed during a second such test. After `/land cancel` and again after killing the host, the marked Python child disappeared from the process query within the driver's 20-second wait and `main` did not move. After restart the window reported an interruption:

```text
DwarfHarness: 1 check run was interrupted when the last host stopped. It didn't pass; run it again if still wanted.
Scout, Work: NOT LANDED: the landing was interrupted. Land it again if still wanted.
```

The run folder was empty. The next test tried to print about 8 MB and was stopped for excess output: "The check produced too much output. Reduce its output or review its output limit." A fresh landing later passed.

Then a Go change that doesn't compile. Here the Go check ran first. Compilation failed, so neither its test program nor the following Python check ran:

```text
>>> /land
…
Scout, Work: NOT LANDED: the Go build failed.
Scout, Work:   Go builds run under your account; no test ran.
Scout, Work:   Check unit didn't run.
Scout, Work:   Fix the Go build before running this check again. Read the check output with /diagnostic on, then /output @14 diagnostic.
Scout, Work:   After fixing the problem: /land Scout/Work
>>> /diagnostic on
DwarfHarness: Diagnostic mode is on for this connection; guarded local detail may be shown.
>>> /output @14 diagnostic
…
Scout, Work output: # example.invalid/dwarfgo [example.invalid/dwarfgo.test]
Scout, Work output: .\number.go:3:28: cannot use "no" (untyped string constant) as int value in return statement
```

Go's start-up code couldn't read the private file or the colony record and couldn't connect to the local listener (`PROBE | DENIED a private file | DENIED the colony records | NO CONNECTION`). A correct change then landed with both checks:

```text
Scout, Work: LANDED: main now has this change.
Scout, Work:   go: Go built the tests under your account; they ran in the offline sandbox.
Scout, Work:   unit: Tests ran in the offline sandbox.
```

Later windows and `/timeline` report the same execution locations; sealed results omit them.

For each check Core exports the exact change into a private folder without history and puts the check's approved definition over it. It protects the files the check is judged by, the check's defining files and the runner's own files, against change or replacement while the test runs, and verifies them afterwards. Python runs wholly in the sandbox with the pinned interpreter. For Go, the pinned Go builds the test program on the copy under the owner's account with downloads off, only that program runs in the sandbox, and Go's converter turns its output into results under his account. Before compiling the project copy, Core checks eligible `.s` files and the headers they include. It permits simple ASCII names for same-package headers, verified Go headers and the compiler's private `go_asm.h`. It refuses unsupported includes before invoking the assembler. This check does not cover the owner-pinned module cache or its archives. A pass needs the sandbox's proof that the test program ran and every process of it ended, a result for every declared test, and the protected files unchanged. Before every check, Core refuses a colony root that Windows lets every app read; it doesn't check every folder beneath it. The sandboxed test and its children share a named Windows Job. Core tracks host stages separately. On restart it reconciles the old attempt without rerunning it. If it cannot establish ownership, closure or cleanup, recovery stays pending and capacity can remain reserved. Core writes `backend` on each new F4-17 landing, hook, explicit or reproduction request and `execution` on each corresponding attempt finish (F4-167, D221). The finish records whether the candidate Go build and sandboxed test program ran, or that the answer is unknown. A request alone does not prove execution. The launcher draft became `DraftVersion` 7, with `check_upgrade` in the session list's health, new check causes and the location of a disclosed check result. The code is in [`internal/core/validation`](../../../internal/core/validation/doc.go), [`internal/core/winexec/check_windows.go`](../../../internal/core/winexec/check_windows.go), [`internal/core/agents/validation_runtime.go`](../../../internal/core/agents/validation_runtime.go) and [`internal/core/terminal/check_execution.go`](../../../internal/core/terminal/check_execution.go); the [README](../../../README.md#landing-a-change) describes what happens at a landing and what can go wrong.

On Windows every landing check's tests now run in the sandbox. D217's order, a landing's checks sandboxed before an agent that edits a Git project gets web access, is therefore met for a project whose checks are all Python checks; for a Go check, Go still compiles the agent's code under the owner's account. The program doesn't enforce the order: the owner decides project by project (D219).

In the run a landing with the Python check alone took 10.1 to 13.3 s from `/land` to its result, and the three with the Go check took 40.0, 39.1 and 22.9 s. In one measurement on the same program, four landings of a Python project with 1,000 extra tracked files of 64 bytes took 23.0, 20.7, 19.9 and 19.9 s; the host's peak memory went from 42 to 49 MB, and nothing was left in the run folder.

The proof ran the program built from b96bb61 on Windows, in ordinary windows against a real host, with the rig's test-only change that lets it reach a stand-in for the model provider; no real provider was called. The driver added the Go check through the setup commands with a definition it wrote, and created by hand one empty dependency folder that setup doesn't make. All 20 checks passed in 402 s: before the first landing the older program and this one both opened the colony; a passing Python check landed and said that its tests ran offline in the sandbox, after which the older program refused a copy and changed no record while this one opened it; outside the sandbox the read and connection probes succeeded for all three files and both addresses, and inside it read none, connected nowhere, couldn't change its test and didn't move `main`; the wrong answer was refused by its own test; after `/land cancel` and again after killing the host, the marked Python child disappeared from the process query within the driver's 20-second wait and `main` did not move; after restart the window reported an interruption and the run folder was empty; the test that tried to print about 8 MB was stopped for excess output; a fresh landing later passed; Go files landed under the Python check; a Go change that didn't compile was refused with no test run; Go's start-up code couldn't read the private file or the colony record and couldn't connect to the local listener; both checks passed and the change landed; and the driver's ordinary-line scan found no UUID.

Limits:

- Git, Go's builds and Go's output converter still run under the owner's account. The compiler reads the agent's code and the converter its tests' output, so a flaw in either could let crafted code act with his files and the network. S1 closed one way the assembler could read his files and pass them to the agent.
- A test in the sandbox can still read files Windows opens to every app, sees the owner's Windows user name in a folder path, and can fill the disk: the input copy has size and file-count limits, but writes to work and profile have no disk quota. Before each check the colony's own folder is checked, not every folder inside it.
- The sandbox isn't qualified against hostile programs; that is ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md)'s.
- Only the files a check is judged by are protected. Code under test runs in the same process as its tests and can change how they behave, so a pass shows that the declared tests passed as they ran, not that the code is honest. Other files in the copy may change during the run; none goes back.
- A test that needs the network, a program from the computer, the null device, a file outside the copy, a real-path lookup or a path near Windows' length limit can now stop a landing. A child program started without explicit input, output and error streams may try to open the null device. Python's start-up messages, such as one about the interpreter's real location, count toward the output limit. A required check can't be skipped; adapt the project or its approved limits.
- There is no fallback: when the sandbox can't run a check, the landing is refused with its cause, and nothing runs outside the sandbox instead.
- When no usable cache seed is available, Go may build and run an empty harness test under the owner's account. It can also build its output converter there. These are cached separately, so a first Go check can be slower. After preparation and the pin recheck, cache preparation, builds, staging, execution, conversion and reduction share one work deadline. Closure has separate stop grace.
- On Linux and macOS checks still refuse to start (D138).
- The first new-format F4-17 request prevents builds that don't understand F4-167 from opening the colony, even if no test starts. An automatic check, a resumed landing, an explicit check or a reproduction can record it before `/land`. A mid-turn check alone isn't this upgrade, and neither is giving a right. The tested older build suggested checking the files, though nothing was damaged. Keep a backup made with the host stopped.
- After confirmed recovery, an unfinished landing is reported as interrupted. The record may not establish whether its tests ran: "The program stopped before it recorded whether the tests ran." It isn't run again. If recovery cannot establish ownership, closure or cleanup, it stays pending and capacity can remain reserved. An interrupted check can leave a sandbox profile that DwarfHarness can't prove is its own; it leaves it there, and it blocks nothing.
- A disclosed pre-F4-167 landing check has no sandbox evidence: "This check is from an older version, which didn't use the sandbox." Its pass cannot support a new landing intent.
- A window and a host with different launcher draft versions refuse each other at the handshake; this build's is 7. This does not check build identity.

The programs the harness starts, from which the owner picks further tickets (criterion 7). This is the brief's census as the ruling corrected it; its record with every source is in the evidence.

Rows 1–6 and 8 run under your account, as would 9 and 10 if enabled, so each could read or change anything you can and reach the internet. Row 7 includes a Windows console helper that runs inside the sandbox with a sandboxed program. The launcher starts the background host, which coordinates checks, agents and commands. Go's empty warm-up test runs when preparing a cache seed; its output converter is built separately when missing or invalid. Both can be rebuilt, not necessarily just once per Go version. The compiler reads project code whenever a landing or mid-turn Go check reaches compilation. The fourth column says what the harness points it at, not everything it could reach.

| # | Program | What it's for | What it's pointed at | Reads what an agent wrote? | Could it run in the sandbox? | I'd recommend |
|---|---|---|---|---|---|---|
| 1 | Git, checking | Checks Git's version and how your project is set up: when you register a project, run the health check or start the harness | Your project's Git store, read only | No: it reads branch and folder names, not file contents | No: Git can't start in the sandbox, and a workaround let only the version check through | Leave it |
| 2 | Git, working | Takes in an agent's changes, gives a check the exact files it judges, combines work and moves your main branch when work lands | Your project's Git store and the harness's own work folders | Yes: the agent's files and their names | No: ticket 164 tried several ways, and the only sandboxes that ran Git were online and could read more of your files | Keep it. Git's automatic scripts and your personal Git settings are already switched off for this work |
| 3 | Go, warm-up test | Once per Go version, runs a tiny empty test the harness writes itself, so later Go checks start faster | The Go installation and a private cache folder | No: it contains no project code | No: Go's build tool stops in the sandbox because it needs Windows' "empty file" device, which the sandbox can't open | Leave it |
| 4 | Go, building a check's tests | At each Go check, compiles the agent's code and tests into one test program. It never runs that code | A private copy of the project, the Go installation and private caches, with downloads switched off | Yes: all the code it compiles | No: the same block as row 3. A workaround built only a tiny one-file library, and the looser sandboxes that built more were online | Keep it for now. Moving it would take a research ticket (see below) |
| 5 | Go, building the result translator | Once per Go version, builds Go's own tool that turns test output into results | The Go installation and a private cache folder | No | No: the same block as row 3 | Leave it |
| 6 | Go result translator | After each Go test run, turns the test program's raw output into results | The output text only | Yes: output from tests an agent wrote | Unknown: never tried. It is one small program, so it probably could | A small ticket to try it in the sandbox |
| 7 | Windows' console helper, and Go's usage-statistics helper | Windows adds a hidden console helper to text programs, and Go may try to start a helper that records its own usage numbers | Only what the program it came with is pointed at | No | The console helper already runs inside the sandbox with sandboxed programs. Go's helper fails to start there | Nothing to do |
| 8 | The harness's background program | Runs your agents, holds your keys and settings, writes records, talks to AI providers and starts every other row | Your colony folder, settings, stored keys and the internet | Yes: agents' replies and requests, checked before use | No: it is what sets up the sandbox, and it needs your keys and the internet | Keep it. Splitting off a smaller trusted part is a large design for later |
| 9 | Code-map helper for Go | Maps which files depend on which, for a later feature. The program never starts it today | A temporary copy of project files, and the Go installation | Yes: source files | Partly tested: its Go version check worked in the sandbox, but its main step has never been tried | Decide when that feature is scheduled |
| 10 | Code-map helpers for Python and TypeScript, using Python and Node.js | The same job for Python and TypeScript projects. Never started today | A temporary copy of project files | Yes: source files | Python ran a small script in the sandbox. Node.js ran only as a copied 92.5-megabyte program with two extra settings. Neither helper has been tried | The same as row 9 |
| 11 | An agent's commands (ticket 164) | Programs an agent runs, such as the command prompt or Python | A private copy of the folder it works in | Yes | Already in the sandbox, with no internet | Nothing. Giving them the internet is still your decision |
| 12 | The checks' tests | Runs Python tests, and the Go test program from row 4 | Private copies of the project | Yes: the tests themselves | In the sandbox with no internet and no fallback to your account (landings from this ticket on) | Nothing to change. Like row 11, they can still read files Windows opens to every app, see your Windows user name in a folder path and fill the disk, since there's no size cap |

Row 4 matters most for your safety. At every Go landing, and whenever you allow agents to run checks during their turns, Go's compiler reads code an agent wrote while running as you, so a flaw in the compiler could let crafted code act with your files and the internet (this ticket has already closed one way it could read your other files). A ticket for row 4 would mean agent-written Go code is no longer compiled with your rights, but it would be research that might end without a result: the runs for tickets 152 and 164 found no working way, and the one full attempt spent about a minute copying Go into the sandbox before it failed.

The design, the reviews and the runs' evidence are in `c4-evidence/ticket-167-evidence.md`.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 34, 35, 62, 63.
- Implementation decisions: 1, 2, 3, 4, 11, 12, 13, 21.
- Testing decisions: 1, 2, 9, 16, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C4 and C10
- Core design §§3.3,13.4,13.9
- Decision log D138/D185/D203/D206/D217

## Comments

2026-12-28 — Published by the owner's decision (D217): as many of the harness's operations as possible run in a sandbox, a landing's checks first, starting with Python, and they are sandboxed before an agent that edits a Git project gets web access. He approved this work when the project manager proposed it (D219). The sandboxed commands of ticket [164](164-let-an-agent-run-commands-inside-a-sandbox.md) that this ticket builds on are on `main`, so it waits for no ticket. Release tier: Release 2, ahead of ticket 54. This freezes no contract and grants no containment, release or study approval.

2026-12-29 — Designed and claimed. Reading ticket 152's path, DesignerT167 first found that the pinned Go assembler opened any file an assembly file's `#include` named, on the host, and quoted its words in the build's error, which reaches the agent; S1 closed that alone, before the ruling on the rest. CoderT167S1 was stopped by its provider's filter before any change, and a fresh retry, CoderT167S1b, built S1. DesignerT167 then wrote the brief. A temporary GPT-6.3 Astra reviewer (StandInRulingT167), standing in for the build advisor while Fable's weekly window was held (D152 item 4, D160, D220), approved it with changes and no owner gate (D117): Python tests and Go test programs in the existing offline sandbox through one backend, Go builds and output conversion on the host, no retry outside the sandbox; the files a check is judged by protected during the run and verified after it; a killed host's check recovered through a named Windows job; F4-167's two members frozen before their writer; the notices before a request; four slices. The project manager amended it: S1 starts only from assembly files the build could assemble; S2 in two halves, the format and the native part; launcher draft 7 after ticket [168](168-show-the-timeline-in-ordinary-words-with-the-details-one-flag-away.md)'s 6; and, for S4, the policy notice once per window, where tests ran on each result's own line, and one plain timeline entry per landing.

2026-12-29 — S1, e0ad1ab: before compiling the project copy, Core checks eligible `.s` files and the headers they include. It permits simple ASCII names for same-package headers, verified Go headers and the compiler's private `go_asm.h`. It refuses unsupported includes before invoking the assembler. This check does not cover the owner-pinned module cache or its archives. Built by CoderT167S1b; 144 real assembly files were accepted. StandInT167S1 rejected it for one point: a permitted name could change its spelling inside the assembler, through two Unicode characters it turns into `.` and `/` at the end of a file without a newline. S1-2, 7daacab, accepts only ASCII names and directives that end with a newline, and the same reviewer approved it. S2a, 865dd70 (F4-167: `backend` on a check's request and `execution` on its attempt's finish): built by CoderT167S2a. StandInT167S2a, reviewing it with its freeze, rejected it once because the format accepted a claimed run without closure and a pass whose exit code or canary contradicted the sandbox's own, then approved the correction, and the project manager froze F4-167 (D221). `main` moved 47ce0ec → 83bb39d after check 307 (run 52466507774) succeeded on Windows, Linux and macOS (D153).

2026-12-29 — S2b, 6554484 (the executor's check mode: the files a check is judged by held against change and replacement from before the test starts until it has closed, then verified; a killed host's check found and ended through its named Windows job): built by CoderT167S2b and approved by StandInT167S2b with no finding. S3, a570bf3 (the cutover: every landing, explicit, hook and reproduction check through the one backend, the host test route removed, recovery, the notices and launcher draft 7): built by CoderT167S3. StandInT167S3 found no way to land without a sandbox pass but rejected it for five points: a cancellation before the test's streams started could strand a landing; recovery could remove a folder it hadn't shown to be its own; a mid-turn time-out was recorded as a cancellation; a result could report its files verified before they were checked; and one output stream above 64 MiB could leave a landing unfinished until a restart. S3b, fb7a7a3, fixed them; the re-review found two narrow cases left in recovery's ownership check, and S3c, 89fd9a9, fixed those, approved by the same reviewer with no finding. Check 313 (run 52494524637) on 89fd9a9 succeeded on Windows and Linux; macOS got no runner, so it wasn't used for landing.

2026-12-29 — S4, 56a95f5 (what the owner sees: where each check ran, in the live window, later windows, `/timeline`, `/cause` and the agent's result; the grant warnings, the README and the owner's table): built by CoderT167S4. StandInT167S4 rejected it for five points. The project manager overruled one, output references on a sealed result, which ticket 168 settled and which disclose nothing. The other four: a missing test result was told as a test that didn't run; a failed Go build lost where it ran; a released landing's history lost its unlaunched checks; and advice could point to a `/cause` with nothing behind it. S4b, b96bb61, fixed them with two points from the built program's runs, and the same reviewer approved it with no finding and withdrew the fifth. S4c, by the project manager: the search warning names what still runs under the owner's account; found by the close review. S2b to S4c landed with ticket 168's S2g and S2h after check 315 (run 52516206436) on b96bb61 succeeded on Windows, Linux and macOS (D153). Fable audits every stand-in approval after its reset (D160).

2026-12-29 — The proof in the built program passed all 20 of its checks on Windows (see the Answer). An earlier run passed 19 of 20, its Go probe leaving no diagnostic, and the run on S4 16 of 20, because its successful landings said "this change went into main"; S4b restored "main now has this change". The one measurement, four Python landings of a project with 1,000 extra tracked files, is in the Answer.

2026-12-29 — Close review: the same temporary reviewer first refused it, because the warning at a search grant did not say what still runs under the owner's account (fixed as S4c), then approved it after corrections to sentences that claimed more than was shown; the advisor audits it later (D160).

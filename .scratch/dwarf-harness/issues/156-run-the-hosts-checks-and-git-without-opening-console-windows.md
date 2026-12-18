# 156: Run the host's checks and Git without opening console windows

Status: ready-for-agent
Type: task
Published: 2026-12-18
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: Release 1 fix to C7's detached colony host and the console programs it starts (D138, D182, D202)
Blocked by: None (can start immediately)

## What to build

Let the colony host run its checks, builds and Git without opening windows. Each colony's host runs detached, with no console of its own, so that closing the terminal that started it never stops it (ticket [30](30-start-or-attach-to-one-authenticated-detached-colony-host.md)). The host runs the Go toolchain, a Python check's interpreter and Git, all console programs, through `gitprocess`: for the checks of a landing or a turn, including their builds, the build-cache seeds and the output converter, and for every Git call of the workspaces. Windows gives a console program started by a process with no console a new, visible console window, titled with the program's path, so each of these runs opens a window while it works. The Windows executor of ticket [45](45-run-and-positively-close-a-restricted-windows-process-tree.md) starts its sandbox root with no console as well, so a console program that a check's tests start may open a window the same way. In real use every landing check, mid-turn check and Git call of the host opens one; the tests that start a host and ticket [155](155-give-a-tasks-context-the-scratch-its-agents-file-tools-need.md)'s end-to-end proof showed them. This ticket makes the host's checks, builds and Git calls open no visible window, and leaves their outputs and outcomes, the sandbox and the host's lifetime as they are. The design chooses the mechanism and which of `gitprocess`, the executor `winexec` and the host's start in `localipc` change.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until Release 1's exit test passes (D182). Later containment, per-kind release and study approvals remain independent gates.

- Testing-only harness workloads until Release 1's exit test passes (D182).
- Joins Release 1 by the owner's decision, as an exception to the intake rule (D186, D202).
- A design brief and a ruling come before code (D117). The design names every process start it changes, and why each other one stays.
- Every Go and Git child the host starts stays under `gitprocess`'s Job and closure proof (D168), and every sandboxed process under the executor's; no second process-start path.
- Facts the design weighs for criterion 3:
  - Ticket 45's ruling chose to start the sandbox root with no console at all, because the console host that a hidden console brings had not been verified under an AppContainer token and a child that uses only pipes does not need one (`c10-evidence/ticket-45-design-ruling.md`, finding F3; B30). A design that gives the root a console of any kind reverses that choice, establishes how its console host behaves under the AppContainer, and is reviewed as a sandbox change. The ruling also allows the root one start only: no request field, environment variable or build tag selects its console mode, so the executor's matrices exercise the path the product uses (its note 11).
  - In ticket 16's native Job-limit probe (`c3-evidence/ticket-16-evidence.md`), a Job limited to one process admitted a console program given a hidden console together with a second process, taken to be its console host, and that process still appeared in the Job's new-process notices and its cumulative process count. Ticket 144's probe saw a process taken to be a console host in a Job's process list during its rundown (`c10-evidence/ticket-144-design-brief.md`). Neither probe ran under the sandbox's AppContainer.
  - Core reads these counts: `gitprocess` records each Git child's cumulative process count with its closure proof, `validation` gives a check that does not pass the reason `checks_native_limit` when the sandbox's cumulative count reaches the process limit, and both the executor's and `gitprocess`'s positive close wait for their Job to empty.
- `gitprocess` starts every Git child of the workspaces, and ticket [16](16-prove-concurrent-private-runtime-restart-and-child-shutdown.md)'s redesign cut each child's fixed cost to keep the hosted Windows check within its limits (D127, D171). Ticket 16's ruling kept each child's Windows start at parity with Go's standard process start, with the console inherited (`c3-evidence/ticket-16-design-ruling.md`, amendment 12). The design states where its change departs from that parity and what it adds to each child's start, both when the starting process has a console and when it has none.
- No contract, record or protocol change: every frozen record, codec and golden, the launcher protocol and the format of `gitprocess`'s fence and root-identity files stay as they are.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).
- No C6, C8, C9 or GUI dependency.

## Scope boundaries

- Windows only (D138); Linux and macOS start their processes as before.
- Release 1's other behaviour is unchanged: which programs the host runs, when, and with which arguments, environment, limits and settings.
- The Undercurrent graph helper, which runs ticket [61](61-turn-bounded-artifact-and-usage-evidence-into-atomic-causal-graphs.md)'s Go dependency analysis, starts through Go's standard process start, and Release 1 does not use it. A host with no console that starts it may open a window the same way; the Undercurrent layer handles that when its graph work first runs in a host, and this ticket changes nothing there.
- Process starts that only tests make, such as the executor's own test helpers, are outside the criteria and stay as they are.

## Acceptance criteria

- [ ] No visible window in real use. With a colony's host started from the terminal and left running, a landing check, a mid-turn check run, a build-cache seed build, the output converter's build and the host's Git calls open no visible window, including for a landing check and a mid-turn check whose tests start a console program of their own. The proof starts with no seed or converter built, so that both are built, and runs through the real program on Windows in a way a reviewer can check: for example by watching, throughout a landing and a mid-turn run with real checks, for visible top-level console windows that belong to the colony's processes. The same watch, run on the program as it was before this ticket, reports the windows; a watch that cannot see them proves nothing. The model's side of a turn may come from a deterministic test provider through a build that differs from the program only in its provider dependency, as in ticket [155](155-give-a-tasks-context-the-scratch-its-agents-file-tools-need.md)'s proof; the host's start from the terminal and every process the host starts are the program's own. A test or a throwaway driver is the design's choice.
- [ ] Outputs and outcomes unchanged. Every check's captured output, exit status, recorded outcome and reason, cancellation and timeout behaviour, and every Git call's output and result, stay as before. Existing tests pass unchanged, with one exception: where a hidden console host joins a Job, a test's expected value for that Job's cumulative process count may rise by the console hosts added, and the design names each such test and value with the reason. The exception changes no limit a test sets and no refusal, outcome, reason or closure a test expects.
- [ ] Sandbox and Job accounting unchanged. The sandbox's process limits, Job accounting, user-time limits and positive-close proof behave as before, as do `gitprocess`'s Job limit and closure proof; the one difference allowed is the cumulative count that criterion 2 names. No console host this ticket adds takes one of the processes a check or a Git call may run, and none gives a check the reason `checks_native_limit`. The design weighs the console host Windows creates for a program given a hidden console, and the facts the gates above name. If it changes how the sandbox root is created, a native run under the AppContainer shows under which token and in which Job the root's console host runs and that the sandboxed tree reaches nothing it could not reach before, the executor's existing adversarial and crash matrices still pass, and the change is reviewed as a sandbox change.
- [ ] The host still outlives its terminal. Closing the terminal that started the host leaves the host running and answering, and `--shutdown` still stops it, as ticket [30](30-start-or-attach-to-one-authenticated-detached-colony-host.md) proved. If the design changes how the host is started, the proof closes the console window of the terminal that started it, not only that terminal's process.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 34, 52, 62, 63.
- Implementation decisions: 2, 13, 17, 21.
- Testing decisions: 2, 9, 16.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C4, C7 and C10
- Core design §3.1, §3.3, §13.7 and §13.9
- Decision log D39/D138/D168/D182/D186/D202 and B30

## Comments

2026-12-18 — Published by the owner's decision. During ticket [155](155-give-a-tasks-context-the-scratch-its-agents-file-tools-need.md)'s end-to-end proof and the tests that start a host, console windows kept opening for the Go toolchain the host starts. The project manager traced them to the host's detached start: a console program started by a process with no console gets a new, visible window, so in real use every landing check, mid-turn check and Git call of the host opens one. The fix meets none of Release 1's intake conditions (D186); he proposed this small ticket for Release 1, and the owner chose it, so that the windows are fixed through the ticket workflow (D202). Release tier: Release 1. This grants no implementation, contract-freeze or release approval; the start and authority gates above stand.

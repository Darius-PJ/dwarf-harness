# 167: Run a landing's checks in the sandbox, starting with Python

Status: ready-for-agent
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

- [ ] On Windows a landing's Python checks run in the sandbox, on a private copy of the exact content being landed, without network. The runner gives a check no access to the owner's private files, the colony's storage or other agents' work outside the run's own folders, and passes it no stored credential. The evidence and the documentation state what the executor still leaves readable, such as files open to all application packages; this ticket claims no stronger isolation.
- [ ] Pass and fail keep their meaning: a landing passes only when every declared check passes, and a check that fails, is cut off or can't complete refuses it with its output, as today. The same declared tests run within the same limits, and the landing's evidence keeps every fact it records today and also says whether each check ran in the sandbox. When the recorded evidence shows that the sandbox caused a failure, the landing says so; otherwise it says that the cause is unknown. The documentation lists the failures of this kind that real runs have shown.
- [ ] No check falls back to an unsandboxed run silently. When the sandbox can't run a Python check, the landing says why, with a cause the owner can act on.
- [ ] Time, memory, processes and output are bounded as today. Cancelling the landing, reaching a limit or losing the host ends every process a check started.
- [ ] The ticket finds out, from real runs, whether the Go toolchain can build and run a check in the sandbox without weakening it and without administrator rights, and its evidence records each way tried and what it showed. If one works, the ruling says whether Go checks join the sandbox in this ticket. Until they do, Go checks run as today, and the terminal says so at each landing that runs one.
- [ ] The README and the warnings shown where a right is given, which now say that landing checks run under the owner's account, say exactly which checks still do.
- [ ] The ticket ends with one table for the owner of every other program the host starts: Git, the Go builds behind hooks and mid-turn checks, the Go package helper and any other the code shows. For each it says what the program may touch, whether it handles anything an agent wrote, and whether it can run in the sandbox. Further tickets are his to pick from it.
- [ ] The built program shows it on Windows: a passing and a failing Python landing in the sandbox, a check that tries to read a file outside its copy or to reach the network and is denied, and a Go landing with the terminal's notice.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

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

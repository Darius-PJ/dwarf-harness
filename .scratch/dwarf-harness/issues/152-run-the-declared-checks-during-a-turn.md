# 152: Run the declared checks during a turn

Status: ready-for-agent
Type: task
Published: 2026-11-27
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C4 validation runner as one mid-turn agent tool, through C10's Windows executor, for Release 1 (D182, D185, D186)
Blocked by: 17, 45

## What to build

Give agents one tool that runs their workspace's declared checks on the agent's own scratch during a turn and returns the results inside that turn, so that an agent can find and fix a failing check before it submits work. The run goes through ticket [17](17-run-admissible-required-go-checks-on-exact-candidates.md)'s runner and ticket [45](45-run-and-positively-close-a-restricted-windows-process-tree.md)'s Windows executor. It lands nothing and grants no new authority: only the landing gate's fresh run counts toward a landing (D185).

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until Release 1's exit test passes (D182). Later containment, per-kind release and study approvals remain independent gates.

- Testing-only harness workloads until Release 1's exit test passes (D182); any A2 claim additionally needs actual per-profile C10 qualification.
- Uses ticket 17's runner, ticket 45's executor and the workspace's declared checks as built; no second runner, executor or check list.
- A design brief and a ruling come before code (D117). The ruling states the per-turn bounds and how landings stay first on the runner's lanes; a new Core operation or record family is frozen under D125 before code that writes it reaches `main`.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).
- No C6, C7, C8, C9 or GUI dependency.

## Scope boundaries

- Windows only (D138): on other systems the tool is unavailable and says so.
- Known limit, not a criterion: ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md)'s A2 qualification of the Windows executor stays On trigger (D182), so a mid-turn run claims no A2 assurance.
- Ticket [151](151-see-and-troubleshoot-from-the-terminal.md)'s timeline shows each run; whichever of the two tickets lands second makes it so.

## Acceptance criteria

- [ ] During a turn, an agent calls one tool that runs its workspace's declared checks against the current content of that context's own scratch, through ticket 17's runner and ticket 45's Windows executor. The turn receives each check's outcome and bounded output before it continues.
- [ ] Only declared checks run: the tool takes no command, shell text, path or environment from the model, and any argument only names declared checks of that workspace. Another context's scratch, canonical main and other workspaces are out of its reach.
- [ ] A mid-turn run lands nothing and grants nothing. Its pass counts toward no landing, approval or check change, the landing gate's fresh run alone counts, and the tool gives the agent no process, shell or network capability.
- [ ] Each turn's mid-turn runs are bounded in number and total time, and a landing's validation is admitted ahead of any waiting mid-turn run, so landings come first on the runner's lanes under the owner's declared workload (D185): about five agents, at most three paid model exchanges at once, one or two repositories. A turn at its bound gets a refusal that names the bound.
- [ ] Every run is recorded with its turn, its context, the scratch content it ran on, its checks, their outcomes and its timing, and the record survives restart. An interrupted run is recorded as interrupted and is never rerun automatically.
- [ ] Results reach the model only as a tool result within the existing output rules of ticket [15](15-run-bounded-context-bound-model-and-tool-turns.md)'s turn loop: the context's turn limits bound the result's size, and no output reaches the model any other way.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 7, 34, 35, 62, 63.
- Implementation decisions: 1, 2, 3, 4, 10, 11, 13, 21.
- Testing decisions: 1, 2, 9, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C4 and C10
- Decision log D138/D182/D185

## Comments

2026-11-27 — Published by the owner's decision. Under the release tiers (D182) he chose to have agents run their declared checks during a turn as a Release 1 ticket (D185), and he approved its publication (D186). Release tier: Release 1. This grants no implementation, contract-freeze or release approval; the start and authority gates above stand.

2026-12-13 — Ticket [18](18-validate-python-candidates-with-reconciled-test-evidence.md) is resolved. Its slice S2b added the Python mid-turn recipe that this ticket's design ruling (amendment 6) left to the second of the two tickets to land, after the project manager's probe PR2 passed: a mid-turn `python-unittest/1` check runs in ticket [45](45-run-and-positively-close-a-restricted-windows-process-tree.md)'s unchanged AppContainer from a sealed copy of the approved interpreter, with ticket 18's reconciliation, and its staged bytes are charged against `per_job.materialized_bytes` before the start record (`checks_native_capacity`). F4-152's backend token is reused, so no contract changed. A mid-turn Python pass is weaker than the landing gate's, because the pinned tests, canary, plan and bytecode folder sit in the writable work tree; only the gate decides. Ticket 18's reviews leave these items here: S3 must map a capacity refusal and the other refusals before the start record (`lock_changed`, `definition_unavailable` and the executor's refusal of an invalid request), which arrive with the native root ID already set, and take a `launch_failed` ending's native state, run ID and resource state from the facts, not from whether it started; a Python attempt leaves no host Owner roots, so restart reconciliation rests on the native root's fence alone, and a pre-admission estimate adds the interpreter's bytes and files, three run files and three folders. In S4, a Python check's output is its stderr, which begins with CPython's start-up line naming the sandbox's absolute path. The `per_job.materialized_bytes` sentence of this ticket's capacity question is still to be asked with its values: below about 28 MB over the largest workspace copy, every Python mid-turn check is refused. `TestMidTurnChecksContained`'s five-minute deadline includes fixture setup and has failed under concurrent test load before the native launch; start it after the fixture or drop it at this ticket's close or the next test trim (D181).

2026-12-14 — Ticket [20](20-publish-only-the-validated-cumulative-prefix.md) is resolved. Its slice S3b changed the validation engine this ticket's mid-turn Go route shares: Go toolchain and dependency folders are verified in full once per host process and compared by file record afterwards, with a full rehash on any difference, so a change that keeps a file's size, last-write time, mode and identity goes unseen until the next full verification (ticket 20's amendment 22). Its build-cache seed serves only the landing route, and the mid-turn host build stays cold. Ticket 20 leaves these items here: a later slice may let the mid-turn host build use, and if wanted build, the seed, with its own recovery for the process Owner that builds it, which would also cover the landing route's transient `seed-*` folder; this ticket's per-launch figure (its amendment 14) should be measured again after S3b; and whether the converter cache's refuse-forever rule for an invalid entry should follow the seed's remove-and-rebuild is still to decide. An agent's next turn shows only its landings' coarse states, so these mid-turn checks stay its own way to see a failing check. New real-check tests in `internal/core/agents` take D198's name prefixes (`TestPromotion`, `TestValidation`, `TestMidTurn`), so they run in the check's real-check half, and each half counts against D127's 25-minute line.

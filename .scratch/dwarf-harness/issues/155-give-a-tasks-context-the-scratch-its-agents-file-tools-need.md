# 155: Give a task's context the scratch its agent's file tools need

Status: ready-for-agent
Type: task
Published: 2026-12-18
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: Release 1 fix to C3's scoped file tools over C2's dedicated scratch (D182, D186, D200)
Blocked by: None (can start immediately)

## What to build

Let an agent read, write and land files on a colony set up from the terminal. A task's context works in its own scratch, a private worktree of the repository that C2 creates for a context and workspace when a caller first asks for one. An agent's file tools work only in an open scratch of its task's context, and nothing the `dwarf-harness` program runs ever asks for a new one: the file tools look for a scratch that already exists and refuse the call when there is none. So on a fresh colony every file-tool call is refused, reads included, nothing can be landed, and a mid-turn check has no scratch to run on; the smokes of tickets [20](20-publish-only-the-validated-cumulative-prefix.md) and [152](152-run-the-declared-checks-during-a-turn.md) planted their scratches. Release 1's exit test therefore cannot land one passing change or see a failing change refused with its output. This ticket gives a task's context its scratch by the time its agent first uses the file tools, through C2's existing scratch creation. The design decides when and where the scratch is created: at the first file use, when the task is claimed or bound to the context, or elsewhere.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until Release 1's exit test passes (D182). Later containment, per-kind release and study approvals remain independent gates.

- Testing-only harness workloads until Release 1's exit test passes (D182); a scratch created here holds only test work until then.
- A design brief and a ruling come before code (D117). The design chooses when and where the scratch is created and names every caller it changes. Core design §3.5 and the contract register place creation at a context's first use of a workspace, and B31 records that the private-state service creates no scratch: the design states its reading of both, and this ticket's close corrects the design document and the register if the choice departs from them. A new Core operation or record family is frozen under D125 before code that writes it reaches `main`.
- Uses C2's existing scratch creation and temporaries as built; no second scratch store, worktree pool or permissive fallback.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).
- No C6, C7, C8, C9 or GUI dependency.

## Scope boundaries

- Only the task's own context receives the task's dedicated scratch; another context of the same agent keeps getting a temporary (D23). Whether such a context's write to a task whose own context has no scratch yet creates the task's scratch, or stays refused until that context has one, is the design's to settle; either way the other context never receives the dedicated scratch.
- A context with no task binding, such as an agent's general-work context, is outside this ticket's criteria, because the exit test gives each agent a task. The design says whether such a context holding a workspace file grant gets its own scratch by the same rule or stays refused, and builds nothing for it that the task case does not need (D186).
- The landing gate, ticket 152's mid-turn checks, the temporaries and their merge-back are unchanged; they act on the scratch once it exists.
- Windows first (D138); code that is not Windows-specific stays portable. Landing itself runs only on Windows (ticket 20).

## Acceptance criteria

- [ ] On a fresh colony set up only through the terminal's setup commands, with the agent's workspace file grant issued through `grant issue`, which no setup test has issued yet, an agent working a task reads, searches and writes files in its task context from its first turn, and that context then requests a landing, which is accepted and carries what the agent wrote. The context's first file call works whether it is a read, a search or a write. Proof runs the setup through the program's own command entry and the turn and the landing through the Core operations the terminal sends for them; the model's side of the turn may come from a deterministic test provider, but the proof itself creates no scratch, grant, task or binding, whether through a test seam or by calling C2's scratch creation directly: each exists only because a setup command or the product's own handling of the turn made it.
- [ ] Only the task's own context receives the task's dedicated scratch. Once the task's dedicated scratch exists, another context of the same agent that writes the task still gets a temporary, as before (D23); another agent, or a context with no authority over the task, gets no scratch for it. The temporaries and their merge-back behave as before.
- [ ] A scratch's creation is recorded once and survives a restart: after a restart the context works on in the same scratch and nothing is created again. Concurrent first uses create one scratch, and a creation interrupted by a host stop leaves at most one recorded scratch for that context and workspace at the next start, and the context's next file use then works.
- [ ] A refused first use creates nothing: a file-tool call refused for authority (no current grant, a target outside it, another agent's task) or because the workspace is not ready leaves no scratch, worktree, branch or scratch record behind.
- [ ] When this ticket closes, ticket [20](20-publish-only-the-validated-cumulative-prefix.md)'s Limits sentence that says the first real landing follows a real turn is corrected to say how a scratch is now created.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 3, 7, 23, 25, 26, 27, 30.
- Implementation decisions: 2, 6, 7, 10, 11.
- Testing decisions: 1, 2, 4, 8, 9.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C2 and C3
- Core design §3.5 and §13.5
- Decision log D23/D182/D186/D200

## Comments

2026-12-18 — Published by the owner's decision. Preparing Release 1's exit test, the project manager found that no production path creates a context's dedicated scratch, so the exit test cannot land a change. He proposed this ticket for Release 1 under the intake rule, because it blocks the exit test (D186), and the owner approved publishing it as proposed, with no blocker added to ticket 34 (D200). Release tier: Release 1. This grants no implementation, contract-freeze or release approval; the start and authority gates above stand.

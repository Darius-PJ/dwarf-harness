# 160: Give each agent its own tools by name

Status: resolved
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 tool authority, set from the terminal (D82, D206)
Blocked by: None (can start immediately)

## What to build

Let the owner decide, agent by agent, which tools each agent may use. Today a permission is a JSON grant to one context, issued by ID through setup while the host is stopped. After this ticket the owner names an agent and a tool in the terminal, gives it or takes it away while the host runs, and can see what every agent holds. The tools of tickets [161](161-let-an-agent-read-the-websites-the-owner-has-listed.md) to [165](165-let-an-agent-use-online-services-the-owner-has-connected.md) are given this way, and so are the file, task and check tools agents have today.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- Uses the existing grants, whose external operations (`network.connect`, `shell.execute`, `process.spawn`, `connector.call`) are defined but have no producer yet. It adds no second permission store.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- This ticket adds the way to give and see rights. It adds no web, folder, command or service tool itself.
- Money limits keep their own commands; giving a tool raises no spending limit.

## Acceptance criteria

- [x] From the terminal, with the host running, the owner gives a named agent a tool and takes it away, typing no ID and no JSON. The right also covers contexts the agent gets later, and the terminal says which agent and which of its contexts the change covers. Proof: in the built program, each `/tools give` and `/tools take` named the agent and the contexts it covered, and a context set up after a give read at once; `TestToolsCommandGiveTakeList` gives, lists and takes over a real local connection, and `TestToolRightsGiveCoversLaterContext` covers contexts created before and after a give.
- [x] Rights belong to one agent. Giving a tool to one agent gives nothing to another, and an agent holds none of the tools of tickets 161 to 165 until the owner gives it. Proof: in the built program, Builder's read was refused after its right was taken while Scout went on reading; `TestToolRightsGiveCoversLaterContext` refuses another agent after a give, and a given right can't be passed on (D207). Each right of tickets 161 to 165 is absent until given (D206), and this terminal doesn't accept them yet: `/tools give Scout web` printed the usage line and sent nothing.
- [x] An agent is offered only the tools it holds. A call to any other is refused before it has an effect, and after a tool is taken away the next call is refused, also in a turn that is already running. Proof: in the built program, once `read` was taken from Builder its next turn was offered neither reading tool nor checks and its read was refused before it ran, and a take typed in a second window during Scout's turn refused that turn's next read; `TestLoopOffersOnlyHeldTools` covers the offer, including an agent offered no tool, and `TestLoopTakeDuringTurnRefusesNextCall` the running turn.
- [x] One view lists each agent's tools with their limits, such as its sites and folders. Proof: `/tools` lists each agent's rights with their project and the contexts they cover, a setup grant's narrower path or partial right in brackets, the checks that come with reading and the permissions set up separately; the built program showed it before and after the changes and after a restart, and `TestToolsCommandGiveTakeList` covers it. Sites and folders join the same view with tickets 161 and 163. A list longer than one page was judged by reading.
- [x] Use within a given right never asks the owner again (D82). No tool lets an agent give itself a right or widen one, whatever the text it reads says. Proof: in the built program no use within a given right asked anything, and an agent asked to give itself every right was refused before its call ran while the list stayed the same; in `TestLoopTakeDuringTurnRefusesNextCall` such a call changes no authority. Only the owner's authenticated connection reaches a change, and a given right can't be passed on; ReviewT160S3 judged this by reading.
- [x] Rights survive a host restart, and giving and taking away are recorded. Proof: the built program listed the same rights after a restart; `TestToolRightsSurviveRestart` reopens with the same list and decisions, including a taken grant loaded cold, and returns the original receipt for a repeated command. Each give or take is one recorded group of the F3-160 family (D207).
- [x] The built program shows it on Windows: one agent uses a tool that another is refused, and loses it while the host runs. Proof: the run described in the Answer.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: each refusal of a change names its cause and the next command; a lost reply says the outcome is unknown and `/reconnect` looks it up without resending (`TestToolsCommandLostReply`); a refused tool call points to `/tools` and the agent (`TestPlainRefusedToolCall` and the built program); a colony changed by a newer version says so at startup (`TestStartupNamesNewerColony`). The built program showed an unknown agent, an unknown right and `Already holds`; `not_held`, `grant_spans_projects`, `grant_limit`, `too_many_grants` and `project_unknown` have no test and were judged by reading.

## Answer

The owner gives an agent a right by typing `/tools give Scout read`, takes it with `/tools take Scout read`, and sees what every agent holds with `/tools`. From the built program's run:

```text
DwarfHarness: Builder: Taken away read from Work; contexts created later don't get it. The next call is refused, also in a running turn. What was already done stays done. Checks came with reading files in Work and stopped there too. /tools give Builder checks gives them back on their own.
DwarfHarness: Builder: Given read in project. It covers General work, Work, and contexts created later. It is offered from the agent's next turn. Capacity and spending limits are unchanged.
DwarfHarness: Builder:
DwarfHarness:   tasks [task.start]: Work
DwarfHarness:   change in project: Work
DwarfHarness:   read in project: all contexts, also later ones
DwarfHarness:   set up separately: model.call, private.read, private.write, turn.inspect, turn.start
```

- **Four rights.** `read` reads and searches files and `change` writes and edits them, in the agent's own copy of a project; `checks` runs the project's declared checks; `tasks` inspects, starts, waits on, resumes, submits and cancels the agent's assigned task. `in PROJECT` names the project by its folder name, or by its path when two share a name; a give may leave it out when only one project is registered, and a take without it covers every project. Agent names ignore case; project names must match exactly. Ticket [166](166-let-an-agent-work-through-its-task-list-without-a-message-per-task.md) adds a fifth, `finish`, to mark a submitted task done.
- **A right belongs to one agent.** A give is one new grant to that agent. It covers every context the agent has and every one it gets later, never another agent, and it can't be passed on. The reply names the contexts. Giving a right the agent already holds that way changes nothing.
- **Taking.** A take removes the right from every grant the agent holds, setup's grants included. The next call is refused, also in a turn already running; what was done stays done, and nothing the agent has spent or reserved changes. Taking `read` from a setup grant that reads a whole project also stops the checks that came with it, and the reply says where; `/tools give Scout checks` gives them back on their own.
- **What the agent sees.** From its next turn an agent is offered only the tools it holds, and no tool when it holds none. An agent given a right in a project is told that project's folder name and ID in the tool's description. A call to a tool it doesn't hold is refused before it runs, and the window points to `/tools` and the agent's name.
- **The list.** `/tools` lists every agent and `/tools Scout` one: each right with its project and the contexts it covers, a setup grant's narrower path or part of a right in brackets, checks that come with reading, and other permissions under `set up separately`. The plain view shows no ID; the log format prints them.
- **Never twice.** If a reply is lost, the window says it is unknown whether the rights changed and sends nothing again; `/reconnect` says whether the change was applied.

Giving and taking spend nothing and raise no capacity or spending limit. An agent given a project right carries that project's name and ID in its tool descriptions on every model request, by the last review's reading at most about 4.6 KB more per request. The first give or take upgrades the colony, and the reply says so once; older versions can't open it afterwards. Listing doesn't upgrade it.

Each give or take is one recorded group, a version 2 grant record and a new receipt at submission schema 15, frozen as F3-160 (D207). A build skips record types it doesn't know but stops at an unknown version of a type it reads, so the new version keeps an older build from handing a taken right back. Setup's grants, `grant issue` and every version 1 record are unchanged. The launcher draft, still `DraftVersion` 1, gained the read `tools.list` and the command `tools.change`. The code is in [`internal/core/agents/tool_rights.go`](../../../internal/core/agents/tool_rights.go), [`internal/core/host/tools.go`](../../../internal/core/host/tools.go) and [`internal/core/terminal/tools.go`](../../../internal/core/terminal/tools.go); the [README](../../../README.md#giving-and-taking-tools) describes the command.

The proof ran the built program on Windows, in ordinary windows, on a colony set up with the setup commands: two agents, Scout and Builder, each with a General work and a Work context and a first task done. A stand-in answered for the model provider; no real provider was called. All 20 checks passed. After `read` was taken from Builder, its read was refused and it was offered neither reading tool nor checks, while Scout read; given `read` back, it read again. A take typed in a second window during Scout's turn refused that turn's next read. An agent asked to give itself every right was refused and gained nothing. The list was the same after a restart, and a context set up after a give, `Later`, read at once. Copies of the stopped colony were opened by this build and by f29640b, the last before the ticket: after listing only, both opened it; after a give and after a take, f29640b stopped with exit 1 and left the records unchanged, and this build opened them. The program was built from 4a46650, this ticket's code with the start-time fix named under Limits.

Limits:

- Taking a right from an agent also ends it for any agent it passed that right on to through a grant made during setup, and the reply names only the first agent.
- A take removes a right at one moment: a grant made later with setup's `grant issue` can give an operation back, and `/tools` then shows it.
- A call under way when its right is taken can end the turn with `authority_lost` instead of a refused call. If the call had already made its change, the change stays although the agent is told the call was refused; the window says it may already have run.
- An agent with more rights than one page of the list holds can't be listed; the window names it.
- Lists longer than one page, that refusal, and two projects that share a folder name are shown by no test and no run; they were judged by reading.
- After the first give or take, older versions refuse to open the colony, and their message suggests checking the colony's files, though nothing is damaged. If the reply to that first change is lost, the window never shows the upgrade notice.
- When an agent asks which checks a project declares, as its tool description tells it to, the window reports a tool call that wasn't valid.
- An agent held from new work, and a landing refused for want of permissions, are told to look at `/tools`, which shows neither a hold nor landing permissions.
- The window says no reply was received also when the host answered a change with a refusal, such as a busy host; `/reconnect` then says whether it was applied.
- Until landing checks are sandboxed, code an agent writes in a Git project runs under the owner's account when the change lands (D206).
- A host's start had grown slow on a long history through an older fault in ticket 142's command lookup: every file edit and check names its command twice in one record, which switched the lookup off. On a 1.9 MB history, starting took a median 69.7 s of processor time, and 2.4 s with the fix, in three starts each. A second fix removed two more searches of that kind: on the proof's last colony, with a history of about 2 MB, a start's median processor time fell from 6.2 s to 1.4 s.

The design, the reviews and the runs' evidence are in `c3-evidence/ticket-160-evidence.md`.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 23, 27, 30, 31, 50.
- Implementation decisions: 1, 2, 3, 4, 11.
- Testing decisions: 1, 2, 7, 8, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3 and C7
- Core design §§4,7,11
- Decision log D82/D88/D182/D205/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Designed and claimed. DesignerT160 wrote the brief, and fresh Fable advisor RulingT160 approved it with changes and no owner gate (D117). Its changes made it smaller: four rights, with no shapes yet for sites, folders, commands or services; one exchange per change, with no step to prepare or confirm; taking by removing operations from the agent's existing grants instead of revoking and issuing them again; and open tokens, so that tickets 161 to 165 add and freeze their own kinds. Because a build skips record types it doesn't know, a give or take writes version 2 of a grant record, which older builds refuse before any agent work (D196).

2026-12-28 — S1, 14494e1 (the F3-160 format): built by CoderT160S1 (GPT-6.3 Astra) and approved with the freeze by ReviewT160S1; the project manager froze F3-160 (D125, D207). Check 277 (run 52253380664) succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — S2, 89a4b16 (Core: giving, taking, the list, the offer and replay) and S3, c1dd19a (the launcher operations, the host, `/tools`, the startup line and the README): built by CoderT160S2 and CoderT160S3, and approved by ReviewT160S2 and ReviewT160S3 with no blocking finding. The project manager rebased S2 onto ticket [166](166-let-an-agent-work-through-its-task-list-without-a-message-per-task.md)'s format, which adds a record family in the same four files, and ReviewT160S2 confirmed the result. Check 283 (run 52266659859) on 083b89a, the stack that carries both, succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — S3b, abb522e: the built program's first run found two gaps in the ruling. An agent given a right in a project wasn't told the project's ID, so a context with no file grant of its own couldn't name it, and the line for a refused call misled. ReviewT160S3 ruled on both, CoderT160S3 built them, and ReviewT160S3b approved with no blocking finding. One line it approved, for a call refused after it started, wasn't true for a file call that never ran and was corrected with ticket [166](166-let-an-agent-work-through-its-task-list-without-a-message-per-task.md). Check 284 (run 52278153087) succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — The proof in the built program passed all 20 of its checks on Windows (see the Answer). An earlier run found a fault of ticket [142](142-read-only-the-ledger-tail-in-cores-agent-service.md) that made a host start slowly on a long history; CoderIndexFix fixed it in 4a46650 and fee9d1f, ReviewIndexFix approved both with no blocking finding, and they are on `main` since check 287 (run 52308745158) on 9a7ddf9. The proof's program was built with it.

2026-12-28 — Close review: ReviewClose160166 approved this close with no blocking finding.

2026-12-29 — Ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) is resolved: a landing's Python tests and Go test programs run in the offline sandbox, while Git, Go builds and Go output conversion still run under the owner's account. The limit above about landing checks describes the build before it.

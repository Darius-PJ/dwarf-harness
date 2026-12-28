# 166: Let an agent work through its task list without a message per task

Status: resolved
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 scheduling of assigned work (D22, D82, D206)
Blocked by: None (can start immediately)

## What to build

Let an agent work through the tasks assigned to it without a message for each one. Today a turn starts only from the owner's message, and then the agent waits. After this ticket the owner lets a named agent continue, and Core starts its next turn while its current task is unfinished or its next one is ready. It stops when the list is done, when a decision is needed or at a limit. It works the same whoever assigned the tasks: the owner now, and an agent's Orchestrator once that role exists.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- The one Core scheduler starts these turns, under the existing limits per agent and per context (D22). It adds no second loop and no polling turn.
- A finished landing or check still starts no turn by itself (D63); only assigned work does.
- Reaching a limit the owner set for continuing is a normal stop, not service loss (D97, D98).
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- The Orchestrator role belongs to ticket [153](153-enforce-the-corps-grand-and-diplomat-role-matrix-without-context-leakage.md) and its layer; this ticket neither waits for it nor builds it.
- Work an agent starts on its own idea stays with tickets [79](79-coalesce-idle-changes-into-bounded-ordinary-paid-sensing-turns.md) and [80](80-start-notify-close-and-recover-scoped-moods-without-another-approval-hop.md).

## Acceptance criteria

- [x] With continuing on, an agent finishes one assigned task and starts the next ready one in order, and goes on with an unfinished one, with no message from the owner between them. Proof: in the built program, one `/continue on` finished Work, Long (in two turns) and Write in that order with no message between them; `TestTaskListRunsThreeTasks` covers three tasks in order, one assigned by another agent and one dependent task started by Core.
- [x] It stops, and the terminal names the reason, when no task is ready, when the agent needs an answer or a decision, when a task fails or makes no progress, and when a limit on turns, time or money is reached. A stopped agent spends nothing. Proof: in the built program, the list stopped with its reason and next command for an answer, for a decision, after two turns without progress, at the turn limit and at the money limit; after a stop, status, a new window and `/reconnect` sent no model call, and after `/continue stop` no request went out. `TestTaskListStopsForAnswer`, `TestTaskListNoProgress`, `TestTaskListMoneyLimit` and `TestTaskListTurnAndTimeLimits` cover these and the time limit; the stops for a failed task and no ready task take the same path with their own reasons and were judged by reading.
- [x] The owner sets those limits when he turns continuing on. Without limits it does not start, and an agent cannot raise them. Proof: in the built program, `/continue on Scout 8 30m` without a money limit sent nothing, and each `on` repeated the three limits from Core's record. The limits come only from the owner's `on`, which only the owner's connection can send (`TestTaskListOwnerOnly`), and replay refuses limits changed within a run (ReviewT166S1, by reading).
- [x] The owner turns continuing on and off for a named agent, can stop it at once, and can see which task it is on, what is left and what it has spent. Proof: in the built program, `on`; `off`, after which the turn finished and no other started; `stop`, after which the turn was cancelled and no later request went out; and `/continue status` with the current task, turns and time left, money spent, reserved and left, and the unfinished tasks. `TestTaskListOffAndStop` and `TestContinueCommand` cover them.
- [x] A message from the owner is taken before the next task. Proof: in the built program, a message typed during a list turn was kept, sent once when the turn ended, and the list then went on by itself; `TestTaskListOwnerMessageFirst` and `TestContinueKeepsOneMessage` cover it.
- [x] After the host was killed, no interrupted turn runs again by itself. The terminal shows the list as paused, and one command continues it. Proof: in the built program, after the host was killed during a list turn, a new window and `/reconnect` showed the list paused and nothing was sent; one `/continue resume` went on with a new turn. `TestTaskListRestartStaysPaused` also shows that the old `on` command arms nothing and that held money is unchanged.
- [x] Tasks assigned under a grant by another agent are taken in the same way as the owner's, so an Orchestrator needs no change here. The documentation says that an agent allowed to assign tasks can steer what another agent does with its rights. Proof: `TestTaskListRunsThreeTasks` takes a task assigned by another agent under its grant like the others, and the README's section on working through assigned tasks says that such an agent can steer what another does with its rights. The built program didn't show it.
- [x] The built program shows it on Windows: three tasks done after one command, a stop for a decision, a stop at a money limit, and a killed host. Proof: the runs described in the Answer: the third showed the three tasks, the money limit and the killed host, and the fourth the stop for a decision.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: each stop names its reason and the next command, and a turn ended at the task boundary or the money limit never reads as failed (`TestContinueStopIsNotFailure`); missing rights at `on` name the command that gives each (the built program); a definite refusal says that nothing changed, and only an unknown outcome gets the unknown line (`TestContinueStopIsNotFailure`). One gap is in the Limits: a completion refused for an open review reads as not available.

## Answer

The owner turns continuing on for an agent with one command and three limits: turns, time and money. From the built program's run, with two rights missing:

```text
>>> /continue on Scout 8 30m $4
Scout, all contexts: Nothing started for Scout; it needs:
Scout, all contexts:   the right to start and submit its tasks: /tools give Scout tasks
Scout, all contexts:   the right to mark its submitted tasks done: /tools give Scout finish
Scout, all contexts: Nothing was given.
```

After `/tools give Scout tasks`, `/tools give Scout finish` and `/tools give Scout change`:

```text
>>> /continue on Scout 12 30m $4
Scout, all contexts: Continuing is on for Scout: at most 12 turns, no new turn after 09:37 (30m), at most $4.00 for its list turns. Existing rights and spending ceilings still apply. /continue off Scout lets the current turn finish and starts no other; /continue stop Scout stops now.
Scout, Work: Scout started a turn on Work (turn 1 of 12).
Scout, Work: submitted task work
Scout, Work: Turn ended at the task boundary; no further model call was needed. There is no final answer.
Scout, Work: Scout marked Work done. That is the agent's word, not a check result or a landing.
Scout, Long: Scout started a turn on Long (turn 2 of 12).
```

A task that needs him pauses the list:

```text
Scout, Ask: Scout started a turn on Ask (turn 5 of 12).
Scout, Ask: paused task work
Scout, Ask: Turn ended at the task boundary; no further model call was needed. There is no final answer.
Scout, General work: Continuing for Scout paused: Ask needs an answer from you. Send it in Scout/Ask (/context Scout/Ask, then your message), then /continue resume Scout.
```

He answers in the task's context and resumes the list:

```text
>>> /context Scout/Ask
DwarfHarness: You're now talking to Scout, Ask. Type a message, or /help.
>>> Finish Ask: use the second option.
Scout, Ask: started
Scout, Ask: read the task status
Scout, Ask: submitted task work
Scout, Ask: Turn ended at the task boundary; no further model call was needed. There is no final answer.
>>> /continue resume Scout
Scout, all contexts: Continuing is on again for Scout with what was left: 7 turns, 29m 32s, $3.99895. No interrupted turn is run again by itself.
Scout, Ask: Scout marked Ask done. That is the agent's word, not a check result or a landing.
Scout, Slow1: Scout started a turn on Slow1 (turn 6 of 12).
```

- **Turning on.** `/continue on Scout 8 30m $2.50` takes all three limits, in any order, and without them sends nothing. Before it starts, Core checks the settings and rights of every listed task and names what is missing, each with the command that gives it; nothing is given. If `/tools` hasn't upgraded the colony yet, the first `on` says that it does.
- **Working through the list.** The agent takes its assigned tasks in `/tasks` order, each in its own work context, whoever assigned them. Core starts a ready task, gives an unfinished one another turn, and ends a turn at the task boundary once the task is submitted or waits. With the right `finish`, a submitted task is marked done; that is the agent's word.
- **Stops.** The list stops, naming the reason and the next command, when its tasks are done or none is ready; when a task needs an answer, a decision, a review or a landed dependency; when a task or turn fails or is cancelled; after two turns without a changed file, handoff or submission; and at the turn, time or money limit. A stopped list starts no turn and sends nothing.
- **The owner first.** A message typed during a list turn is kept by the window and sent once when that turn ends; the list then goes on by itself. An answer in a waiting task's context resumes that task.
- **Off, stop, resume, status.** `off` lets the current turn finish and starts no other; `stop` cancels it now; `resume` goes on with what was left; `/continue status` shows the current task, turns and time left, money spent, reserved and left, and the unfinished tasks. After a killed host the list is paused, nothing runs again by itself, and one `/continue resume` goes on.

Only list turns count against the money limit; his own messages spend under the existing spending ceilings, which still apply to list turns too. Each call counts at its full maximum until it settles, and a call that might not fit is never sent: with a limit of $0.001 the proof's list sent none. The time limit stops new turns only. Turning continuing on or off and looking at it spend nothing.

Each change of a list is one recorded group, a new `runtime.task_list_changed` record and version 2 of `runtime.command_receipt` at submission schema 16, frozen as F3-166 (D208). A turn ended at the task boundary or the money limit is recorded with the new outcome `yielded` in the existing turn records, only for an agent whose list has been on. The right `finish`, with the one operation `task.complete`, joins F3-160 (D210). Older versions can't open a colony after its first `on`, or after the first give or take of `finish`; a colony where continuing was never on still opens. The launcher draft, still `DraftVersion` 1, gained `task_list.set`, `task_list.status` and three events. The code is in [`internal/core/agents/task_list_runtime.go`](../../../internal/core/agents/task_list_runtime.go) and [`internal/core/terminal/continue.go`](../../../internal/core/terminal/continue.go); the [README](../../../README.md#working-through-assigned-tasks) describes the command.

The proof ran the built program on Windows, in ordinary windows, with a stand-in for the model provider; no real provider was called. Scout had eight tasks, each in its own work context. All 24 checks passed in the third run: three tasks done after one command, one of them in two turns; a stop for an answer, the answer and one resume; a message kept during a list turn and sent once when it ended, the list then going on by itself; `stop`, after which no request went out, and `off`; a killed host, after which the list was paused and nothing was sent across status, a new window and `/reconnect`, and one resume went on with a new turn; a stop after two turns without progress; the turn limit; a money limit too small for one call, which sent nothing; a 5-second run that ended by standing still; and f29640b, the last version before the ticket, which opened a copy where continuing was never on and refused, unchanged, one where it had been; that copy also held `/tools` changes, which alone make f29640b refuse, and an older reader's refusal of the list record itself is shown by `TestTaskListOldReaderRefuses`. A fourth run on the same program (all 27 checks passed) also showed the stop for a decision: a task the agent put on hold paused the list with its own reason, and his message in the task's context and one resume went on. The program was built from 9a7ddf9, which also carries ticket 163's first slices and both start-time fixes.

Limits:

- Once continuing has been on for an agent, every turn of that agent, his own messages' included, ends at the task boundary as soon as its task is submitted or waits, with no final answer.
- `finish` is a fifth right. With it, the agent's own word marks a submitted task done: no check, review or landing confirms it, though a review asked for first must still pass. If the agent tries to mark a task done while a review is open, the window says the call wasn't available rather than that the review is pending.
- `/spend` and `/timeline` still show IDs and raw fields.
- The first `/continue on` makes older versions refuse to open the colony, as the first `/tools` change does, and the first give or take of `finish` does the same for versions without `finish`; their message suggests checking the colony's files, though nothing is damaged.
- A window built before this ticket loses its connection at the first list event; use one build for the host and its windows.
- A new task still needs its own work context, made with the setup commands while the host is stopped, so a running list can't be handed one more task. A task whose working copy is older than its dependency's landed change pauses the list until it is assigned to a fresh work context, which takes the same commands.
- A task the agent itself puts on wait for a review or a dependency can't be released while the host runs.
- An answer typed into a waiting task's context resumes and starts that task even if the message is then refused.
- A call cut off by `/continue stop` or a killed host keeps its full maximum reserved, $0.236644 a call in the proof, until its outcome is known. `/spend` shows it, and the run's status counts it against that run's money limit; a new `/continue on` starts without it.
- A second window shows Core's stops and turn starts, but not another window's `on`, `off`, `stop` or `resume`.

The design, the reviews and the runs' evidence are in `c3-evidence/ticket-166-evidence.md`.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 18, 23, 26, 27, 28, 32, 33.
- Implementation decisions: 1, 2, 3, 4, 7, 10, 11, 12.
- Testing decisions: 1, 2, 8, 17, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3
- Core design §§7,13.5
- Decision log D22/D63/D82/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Designed and claimed. DesignerT166 wrote the brief, and fresh Fable advisor RulingT166 approved it with changes and no owner gate (D117). Its changes made it smaller: six operations and two states for the new record; no queue for the owner's messages, no completion step inside the turn, no new version of the turn records and no Git query; the list goes on by itself after the owner's message; two turns without progress stop it; and an answer in a waiting task's context resumes that task. The project manager added that the window keeps one message refused during a list turn and sends it once when the turn ends. The ruling found that filling a list stays tedious and named the smallest separate ticket: one setup command that creates the context, the task and its rights.

2026-12-28 — S1, c6cc7e5 (the F3-166 format and replay): built by CoderT166S1 and approved with the freeze by ReviewT166S1; the project manager froze F3-166 (D125, D208). Check 278 (run 52255929592) succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — S2, 083b89a (Core: the scheduler, the limits, the task boundary, the owner's message and his answer): built by CoderT166S2 on ticket [160](160-give-each-agent-its-own-tools-by-name.md)'s S3 and approved by ReviewT166S2 with no blocking finding. Check 283 (run 52266659859) succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — S3, 90697e3 (the launcher operations and events, the host, `/continue` and the README): built by CoderT166S3 and approved by ReviewT166S3 with no blocking finding. A window built before it loses its connection at the first list event, as the launcher draft's rule says, and the draft's version stays 1. S3f, 076b995 (the right `finish`): ticket 160's clarification gave completing a task its own right; CoderT166F built it, ReviewT166F approved it with the freeze, and the project manager froze it (D125, D210). It also made the line for a call refused after it started true for a call that never ran. Check 286 (run 52298366251) on the stack with both ended without a macOS runner and counted as no pass.

2026-12-28 — S3g, 9a7ddf9: the built program's first run passed 20 of its 23 checks, two misses being the driver's. It showed 31 lines for missing rights, with setup advice for a right `/tools` gives, and old task-boundary lines when a window opened after a restart. CoderT166S3 grouped missing rights under the command that gives each, kept old endings quiet, settled the kept message on `resume`, `off` and a lost connection, and told definite refusals and turns needing recovery from unknown outcomes. ReviewClose160166 approved it with no blocking finding. Check 287 (run 52308745158) on 9a7ddf9 succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — The proof in the built program passed all 24 of its checks on Windows in its third run, and a fourth run showed the stop for a decision (see the Answer).

2026-12-28 — Close review: ReviewClose160166 approved S3g and this close with no blocking finding. One note goes into the next code slice: for the short moment in which a list turn is starting, `/continue stop`, `off` and `status` can say that recovery is needed when nothing is.

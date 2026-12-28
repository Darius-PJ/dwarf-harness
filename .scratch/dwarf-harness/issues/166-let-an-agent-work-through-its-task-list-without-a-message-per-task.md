# 166: Let an agent work through its task list without a message per task

Status: ready-for-agent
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

- [ ] With continuing on, an agent finishes one assigned task and starts the next ready one in order, and goes on with an unfinished one, with no message from the owner between them.
- [ ] It stops, and the terminal names the reason, when no task is ready, when the agent needs an answer or a decision, when a task fails or makes no progress, and when a limit on turns, time or money is reached. A stopped agent spends nothing.
- [ ] The owner sets those limits when he turns continuing on. Without limits it does not start, and an agent cannot raise them.
- [ ] The owner turns continuing on and off for a named agent, can stop it at once, and can see which task it is on, what is left and what it has spent.
- [ ] A message from the owner is taken before the next task.
- [ ] After the host was killed, no interrupted turn runs again by itself. The terminal shows the list as paused, and one command continues it.
- [ ] Tasks assigned under a grant by another agent are taken in the same way as the owner's, so an Orchestrator needs no change here. The documentation says that an agent allowed to assign tasks can steer what another agent does with its rights.
- [ ] The built program shows it on Windows: three tasks done after one command, a stop for a decision, a stop at a money limit, and a killed host.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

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

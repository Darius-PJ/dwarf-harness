# 160: Give each agent its own tools by name

Status: ready-for-agent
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

- [ ] From the terminal, with the host running, the owner gives a named agent a tool and takes it away, typing no ID and no JSON. The right also covers contexts the agent gets later, and the terminal says which agent and which of its contexts the change covers.
- [ ] Rights belong to one agent. Giving a tool to one agent gives nothing to another, and an agent holds none of the tools of tickets 161 to 165 until the owner gives it.
- [ ] An agent is offered only the tools it holds. A call to any other is refused before it has an effect, and after a tool is taken away the next call is refused, also in a turn that is already running.
- [ ] One view lists each agent's tools with their limits, such as its sites and folders.
- [ ] Use within a given right never asks the owner again (D82). No tool lets an agent give itself a right or widen one, whatever the text it reads says.
- [ ] Rights survive a host restart, and giving and taking away are recorded.
- [ ] The built program shows it on Windows: one agent uses a tool that another is refused, and loses it while the host runs.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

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

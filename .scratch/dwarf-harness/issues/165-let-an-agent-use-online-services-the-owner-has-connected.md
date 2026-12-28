# 165: Let an agent use online services the owner has connected

Status: ready-for-agent
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 connector effect (D82, D206)
Blocked by: 160, 161

## What to build

Let an agent use online services such as a mailbox, a calendar or an issue tracker. The owner connects a service once. He then gives each agent the actions it may take there, and reading is given apart from changing.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- The brief decides whether the common connector protocol of other harnesses (MCP) is the way in, and how a connector's own process is contained. If it chooses connector programs that run on this computer, this ticket also waits for ticket [164](164-let-an-agent-run-commands-inside-a-sandbox.md).
- Connecting a service needs the owner's account; building the capability does not.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- No service is connected by default, and none is chosen for the owner.

## Acceptance criteria

- [ ] The owner connects a service, sees the actions it offers and gives a named agent some of them. An agent is refused every other action before anything is sent.
- [ ] Actions that read and actions that send, post, change or delete are given separately, and the terminal shows which kind each is before the owner gives it. A service's own label is not trusted: an action of unknown kind counts as changing.
- [ ] The service's credential stays in the operating system's credential store. No agent, message, record or export shows it.
- [ ] An action runs once. If its outcome is unknown, the terminal says so and nothing repeats it.
- [ ] What a service returns is marked as untrusted content. Every action is recorded with its agent, service, target and result.
- [ ] The built program shows a read, a change, a refused action and an unknown outcome on Windows, against a stand-in service.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 16, 27, 30, 62.
- Implementation decisions: 1, 2, 3, 4, 11, 12.
- Testing decisions: 1, 2, 8, 16, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3
- Core design §§7,11,13.9
- Decision log D82/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Ticket [160](160-give-each-agent-its-own-tools-by-name.md) is resolved; this ticket still waits for 161. Its rights join F3-160 by addition and are frozen with this ticket under D207's conditions, with reading actions and changing actions given separately and an action of unknown kind counted as changing. Their first give closes the colony to builds without them, and the README must say so.

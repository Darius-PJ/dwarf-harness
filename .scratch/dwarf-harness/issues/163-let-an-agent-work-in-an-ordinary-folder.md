# 163: Let an agent work in an ordinary folder

Status: ready-for-agent
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 file tools outside Git (D82, D206)
Blocked by: 160

## What to build

Let an agent work in an ordinary folder. Today every project must be a Git repository, and a change counts only after it has landed through required tests, so notes, documents and data in a plain folder are out of reach. After this ticket the owner gives a named agent a folder, to read or to change, and the agent works on the files directly. Nothing waits for a test or for the owner's approval.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- Git projects keep their rule: `main` moves only through a landing that passes the required checks (D48, D73).
- Uses the scoped file tools' path, size and expected-content rules instead of a second set.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- Text files. Reading and writing office documents, PDFs and images is later work.
- It does not turn the folder into a repository and puts no file of its own in it.

## Acceptance criteria

- [ ] The owner gives a named agent a folder from the terminal, to read or to change, and takes it away again. The folder needs no Git, and nothing is added to it.
- [ ] The agent lists, searches and reads files there and, with the right to change, creates, edits, renames and deletes them. The change is in the folder at once, without a test or an approval.
- [ ] A write is refused when the file changed after the agent read it, so neither the owner's edit nor another agent's is overwritten unseen.
- [ ] The agent cannot leave the folder by a relative path, a link or a junction. A folder that holds or lies inside the colony's own storage is refused, and a repository's own Git data inside a given folder stays out of reach.
- [ ] Each change is recorded. The owner can see which files an agent changed and put back what a file held before, also after a deletion, up to a stated limit on what is kept. He is told when an earlier state is no longer kept. Putting a file back is refused when the file has changed since, as any other write is.
- [ ] A host that is killed during a write leaves the old file or the new one, never a half-written one, and says afterwards which it was.
- [ ] The documentation names files that run by themselves, such as a shell profile, as a risk of giving an agent the right to change a folder.
- [ ] The built program shows it on Windows in a folder that is not a repository, with two agents, one of which may only read.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 25, 27, 30, 62.
- Implementation decisions: 1, 2, 3, 4, 11.
- Testing decisions: 1, 2, 4, 8, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3
- Core design §§2,7,13.5
- Decision log D48/D73/D82/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Ticket [160](160-give-each-agent-its-own-tools-by-name.md) is resolved, so nothing blocks this ticket. `/tools` accepts only the rights in the launcher draft's list and checks them before sending, so the folder rights reach it once this ticket adds them there.

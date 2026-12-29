# 164: Let an agent run commands inside a sandbox

Status: ready-for-agent
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 process effect in C10's executor (D82, D206)
Blocked by: 160, 161, 163

## What to build

Let an agent run commands, as other coding harnesses do, in its working copy or in a folder it was given. The command runs in the sandbox that already contains the checks an agent runs during a turn, so it reaches the files the agent may use and none of the owner's other files, the colony's storage or his stored keys. It has no network unless the owner gives it.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- Builds on ticket [45](45-run-and-positively-close-a-restricted-windows-process-tree.md)'s executor and its limits, and makes no claim beyond what that executor has proven; qualification stays with ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md). That sandbox takes a copied input, returns no files and denies child processes the null device, which stopped the Go toolchain in ticket [152](152-run-the-declared-checks-during-a-turn.md). The brief starts from runs of the tools agents need; any change to what the sandbox allows is ruled in the design and shown by this ticket's own runs.
- D206 replaces the specification's bar on a general command tool for agents that the owner gives one. It stays out of the default tools.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- No command runs outside the sandbox, and none runs as the owner.

## Acceptance criteria

- [ ] An agent that holds the command tool runs a command in its working copy or a given folder and receives the exit code and bounded output. An agent without it is refused before any process starts.
- [ ] The command can read and change only what the agent's file rights allow. The colony's storage, credentials, other agents' files and the rest of the owner's files are unreachable.
- [ ] What a command changes or deletes in a given folder is recorded and can be put back as ticket [163](163-let-an-agent-work-in-an-ordinary-folder.md) provides. If the design cannot do that, the terminal says so before the owner gives commands on that folder.
- [ ] It has no network by default. The owner gives network to an agent's commands separately, and they then reach only that agent's sites. If the design cannot hold a command to a site list, network for commands needs all websites allowed, with the same warning, and the terminal says so.
- [ ] Time, memory, processes and output are bounded. Cancelling the turn, reaching a limit or losing the host ends every process the command started.
- [ ] Output is marked as untrusted content, and each command is recorded with its result.
- [ ] The documentation lists the common tools that do and do not work in the sandbox, from real runs, and says that the sandbox is not yet qualified against hostile programs (ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md)).
- [ ] The built program shows a useful command, a denied file, a denied site and a cancelled command on Windows.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 27, 30, 62, 63.
- Implementation decisions: 1, 2, 3, 4, 11, 12, 20.
- Testing decisions: 1, 2, 8, 16, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3 and C10
- Core design §§3.3,11,13.9
- Decision log D82/D87/D138/D203/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Ticket [160](160-give-each-agent-its-own-tools-by-name.md) is resolved; this ticket still waits for 161 and 163. Its rights join F3-160 by addition and are frozen with this ticket under D207's conditions, with running commands and their network access as separate rights. Their first give closes the colony to builds without them, and the README must say so.

2026-12-28 — Ticket [163](163-let-an-agent-work-in-an-ordinary-folder.md) is resolved; this ticket still waits for 161. A change through the file tools in a given folder is one recorded intent and one final result naming each file's content before and after by digest, the earlier content is kept in the colony up to 64 MiB, and `/restore @N` puts it back while the file still holds what the change left. A command's own writes pass none of this, so the criterion on putting them back needs this ticket's own design, or the terminal says before the give that they can't be put back.

2026-12-28 — Consolidation cross-link: Ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) runs a landing's Python checks in the sandbox this ticket's commands use, and looks for a way to give the Go toolchain the null device there. A change it makes to what the sandbox allows holds for commands too. It adds no blocker or criterion to this ticket.

2026-12-28 — Commands without network are on `main` with check 296 (run 52371314913) on af7fcb3, which succeeded on Windows, Linux and macOS: S1, c65529c (the F3-164 format, frozen as D212), S2, ac8fd0f, and S2b, 30cac30 (an installed program in the sandbox on a private copy), S3, 55bebc2 (Core), S4, 87c4bb1 (the owner's commands), and S4b, af7fcb3 (six truer sentences). CoderT164S1 to CoderT164S4 built them. Fresh Fable advisors approved S1 to S4; a temporary reviewer (StandInT164S4b) approved S4b while the advisor was unavailable, and the advisor audits it later. The proof in the built program passed 39 of 40 checks, the miss being the driver's, and its follow-up all 6.

2026-12-28 — Open: S5, network for commands. It needs a weaker sandbox, so the owner decides on its terms first. The one probe the ruling asked for before it is done: none of three smaller tokens keeps Git working, so the token of the first probe stays. In it an owner-only file, a pipe with the host's permission list and a stored test key were refused, while files open to all users or to the current sign-in session were readable; the warning has to say so.

2026-12-28 — Ticket [161](161-let-an-agent-read-the-websites-the-owner-has-listed.md) is resolved, so 161 no longer blocks this ticket; network for commands still waits for the owner (D217).

2026-12-29 — Ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) is resolved. A landing's Python tests and Go test programs run in the sandbox this ticket's commands use, through a check mode of the same executor with its own named Windows job and the same colony-folder check. It found no way to give the Go toolchain the null device without weakening the sandbox, and widened nothing the sandbox allows for commands.

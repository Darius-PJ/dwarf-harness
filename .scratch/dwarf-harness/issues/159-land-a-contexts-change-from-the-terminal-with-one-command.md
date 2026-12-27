# 159: Land a context's change from the terminal with one command

Status: ready-for-agent
Type: task
Published: 2026-12-26
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: Release 2 comfort on C2's promotion and C7's views (D182, D205)
Blocked by: 158

## What to build

Let the owner ask for a landing with `/land` instead of typing a JSON command. Today a landing request needs a new command ID, the context's ID and revision, the workspace's ID and, after the first landing, the previous request's ID, which goes in one field if that request succeeded or is pending and in another if it failed. Nothing a window reads when it opens holds the workspace's ID before a first landing; the owner has to look it up in `/timeline`. After this ticket, `/land` requests the selected context's change, `/land Scout/Work` names another, and `/land cancel` withdraws a landing that is still running. Core still captures the change, runs every required check and alone decides whether `main` moves.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The brief decides whether the host or the terminal works out the workspace and the previous request, and fixes a grammar in which `/land cancel` cannot be read as an agent's name.
- Uses the existing request, status and cancel operations with their authority, expected-revision, idempotency and capacity rules. It adds no second way to move `main`, and no grant, check or gate changes.
- If the design adds a field to the launcher protocol, it does so before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests the freeze, or as an additive change with the owner's sign-off.
- No change to a recorded event or a frozen record or codec. If the design finds that one is needed, it stops and asks the owner.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).
- No C5, C6, C8, C9 or GUI dependency.

## Scope boundaries

- Only the owner's terminal gains the command. An agent still cannot land its own change.
- It does not show the change itself or ask for a second confirmation; the required checks decide. `/send` stays for scripts and for landing choices this command does not offer.
- One landing at a time per context through this command. Queuing a second checkpoint behind a running landing, or landing while the agent still works, stays with `/send`.

## Acceptance criteria

- [ ] `/land` in a context with a change to land admits one request for that context's workspace, and the terminal then shows its progress and result by name. The owner types no ID and no JSON.
- [ ] It works for a first landing, for a later one after an accepted or no-change landing, and for a new try after any failed one (refused, in conflict, cancelled or interrupted), also after the window was reopened or the host restarted, and also when the context's most recent request was made through `/send` and is not the one that ended last.
- [ ] The command requests exactly the context it names or, without a name, the selected one, and says which before the result. An unknown or ambiguous name, a context with nothing it can land from, and a context with scratch in more than one workspace are refused with the choices or the reason. Nothing is sent, and the terminal never guesses.
- [ ] While that context has a landing running, `/land` shows it and sends nothing. While the context has a turn running, `/land` says the agent is still working and sends nothing.
- [ ] If the context or its latest landing changed between reading and requesting, the command is refused and the owner decides again. The terminal does not retry.
- [ ] If the connection is lost before the answer, the terminal says the outcome is unknown. After reconnecting, it shows whether the original request was admitted before a new one can be sent, so one command never lands twice.
- [ ] `/land cancel` asks to cancel the context's running landing and says which context before the result. If more than one landing is running there, queued through `/send`, it cancels none and says how to cancel each. It reports honestly when that is too late or nothing is running, and never claims that `main` stayed put when it moved.
- [ ] An accepted landing says that `main` moved. A landing with nothing new says so and that `main` did not move. A refused one says that it did not and gives the reason Core has released: for a failed check, the check, its failing tests and the next step; where Core withholds the details, that they are withheld. A landing whose result Core has not confirmed says so and claims neither.
- [ ] The built program shows it on Windows against a real host and repository: a first landing, a second one, a refusal followed by a fixed retry, and a cancellation.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 6, 7, 10, 13, 15, 16, 50.
- Implementation decisions: 1, 2, 3, 4, 7, 8, 13, 17.
- Testing decisions: 1, 2, 7, 9, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C2, C4 and C7
- Core design §§4.2,13.2,13.7
- Decision log D53/D57/D59/D182/D204/D205

## Comments

2026-12-26 — Published by the owner's decision. It was split from ticket [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md), whose names and wording it uses, because it adds a command rather than changing messages. It builds on ticket [20](20-publish-only-the-validated-cumulative-prefix.md). Release tier: Release 2, scheduled from Release 1 use (D182). This grants no implementation, contract-freeze, release or study approval.

2026-12-27 — Ticket [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md) is resolved, so nothing blocks this ticket. For its design brief:

- Reuse 158's wording for an older landing's ending while another one runs (`another landing of this context ended: …`, `the landing from @N ended: …`) and its tracking of admitted requests.
- Small faults 158's last review left for this ticket, none of which misreports a landing:
  - a landing that dropped off the host's list is looked up by ID only once, so after a failed lookup its ending never shows and later endings keep that wording;
  - a landing read refused because the host is stopping still suggests `/reconnect`;
  - a failed check whose reason names a missing definition, runner or capacity gets a general sentence in `/cause` instead of its own next step;
  - a check event that arrives while a window opens can make an old success print again.
- Three messages still tell the owner to cancel a landing through `/send` with IDs from `/details` (a full check queue, changed required checks, a request already running). `/land cancel` should replace that advice.
- Two of 158's limits bear on the second and sixth criteria here: a window that opens shows only the latest ended landing of each context, and it stops following an admitted request when the host restarts.
- Until this ticket lands, the owner needs `/details` and `/timeline` to write a landing request by hand.

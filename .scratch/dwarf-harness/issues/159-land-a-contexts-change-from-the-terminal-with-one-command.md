# 159: Land a context's change from the terminal with one command

Status: resolved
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

- [x] `/land` in a context with a change to land admits one request for that context's workspace, and the terminal then shows its progress and result by name. The owner types no ID and no JSON. Proof: in the built program, `/land` and `/land Scout/Work` each sent one request and reported its progress and result by name; `TestLandRequestsOneLanding` and, through the real host on Windows, `TestPromotionLandFromTerminal`.
- [x] It works for a first landing, for a later one after an accepted or no-change landing, and for a new try after any failed one (refused, in conflict, cancelled or interrupted), also after the window was reopened or the host restarted, and also when the context's most recent request was made through `/send` and is not the one that ended last. Proof: the built program showed a first landing, a second one, one with nothing new, and new tries after a refusal, a cancellation and a killed host. `TestLandingTarget` reads the previous request from the working copy's own record after an admitted and after a failed request, so it doesn't matter how that request was sent; a newly opened window landed the fix of a request that another connection had made. The built program also landed after a landing with nothing new, after an interruption, after a conflict, and after a `/send` request that was the latest but not the last to end.
- [x] The command requests exactly the context it names or, without a name, the selected one, and says which before the result. An unknown or ambiguous name, a context with nothing it can land from, and a context with scratch in more than one workspace are refused with the choices or the reason. Nothing is sent, and the terminal never guesses. Proof: `TestLandRequestsOneLanding` keeps the named context when another one is selected; `TestLandRefusesWithoutSending` covers unknown and ambiguous names, no working copy and several workspaces.
- [x] While that context has a landing running, `/land` shows it and sends nothing. While the context has a turn running, `/land` says the agent is still working and sends nothing. Proof: in the built program, `/land` during a turn said the agent was still working and `main` stayed; `TestLandRefusesWithoutSending` covers the running landing. Core refuses the request again at admission while a turn runs (`TestPromotionLandGuard`); its refusal there while a landing runs has no test and was judged by reading.
- [x] If the context or its latest landing changed between reading and requesting, the command is refused and the owner decides again. The terminal does not retry. Proof: `TestPromotionLandGuard` refuses a request prepared before a turn that has since ended; `TestPromotionLandLookup` refuses one that names the wrong previous request; `TestLandRefusesWithoutSending` shows the refusal and that nothing is sent again.
- [x] If the connection is lost before the answer, the terminal says the outcome is unknown. After reconnecting, it shows whether the original request was admitted before a new one can be sent, so one command never lands twice. Proof: in the built program, the host was killed while a request was on its way: the window said that the outcome was unknown, reported after `/reconnect` that the request wasn't accepted, and the next `/land` landed the change once. `TestLandUnknownOutcome` and `TestPromotionLandLookup` cover the accepted and undecided cases, a restarted host included.
- [x] `/land cancel` asks to cancel the context's running landing and says which context before the result. If more than one landing is running there, queued through `/send`, it cancels none and says how to cancel each. It reports honestly when that is too late or nothing is running, and never claims that `main` stayed put when it moved. Proof: in the built program, `/land cancel` ended the one running landing; with two running it cancelled none, and the command printed for one cancelled only that one. Cancelling a landing that had ended said so and changed nothing. `TestLandCancel` covers too late and none running.
- [x] An accepted landing says that `main` moved. A landing with nothing new says so and that `main` did not move. A refused one says that it did not and gives the reason Core has released: for a failed check, the check, its failing tests and the next step; where Core withholds the details, that they are withheld. A landing whose result Core has not confirmed says so and claims neither. Proof: the built program's transcript and `TestPlainLandingOutcome`, `TestLandCancel` and `TestPromotionLandFromTerminal`, which names the failed test and its check.
- [x] The built program shows it on Windows against a real host and repository: a first landing, a second one, a refusal followed by a fixed retry, and a cancellation. Proof: the run described in the Answer.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: Core's three new refusals (the agent is working, a landing is running, the context changed) each say what happened and name the next command; a lookup that fails says why and what to do.

## Answer

The owner lands an agent's change by typing `/land`, or `/land Scout/Work` from anywhere:

```text
Scout, Work: Asking to land this change. To cancel: /land cancel Scout/Work
Scout, Work: landing the change; running the required checks
Scout, Work: LANDED: main now has this change.
```

- **The host works out the details.** A new read, `promotion.prepare`, returns the context's workspace and the latest request made from its working copy. The window then sends the same request that `/send` uses, once.
- **Never while the agent works.** The request carries a flag, `require_idle`: Core refuses it while the context has an unfinished turn or a running landing, and refuses it if a turn has ended since the read. The flag is no part of any recorded command.
- **Never twice.** If the answer is lost, the window doesn't send the request again. After `/reconnect` it asks whether the request was accepted, and until it knows, `/land` in that context only looks.
- **Refusals lead on.** A refused landing names the failed test and its check, the command that shows the output, and the `/land` command for the fixed change.
- **Cancelling.** `/land cancel` asks to stop the running landing and shows its result if that is too late. With several running it cancels none and prints a command for each.
- **Four faults of ticket [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md) are repaired:** a landing that had dropped off the host's list is looked up again at the next `/reconnect` or landing command after a failed read, a deliberate stop no longer suggests `/reconnect`, `/cause` names the repair for a missing definition or runner and for a check that exceeds capacity, and an old success no longer prints again while a window opens.

`/send` is unchanged and the log format's earlier lines keep their bytes; `/land` works in both formats. No recorded event, digest, frozen record or frozen codec changed; the launcher draft, still `DraftVersion` 1, gained the read and the flag. The code is in [`internal/core/terminal/land.go`](../../../internal/core/terminal/land.go) and [`internal/core/agents/landing_prepare.go`](../../../internal/core/agents/landing_prepare.go); the [README](../../../README.md#landing-a-change) describes the command.

The proof ran the built program on Windows against a real host and a disposable copy of a repository: the landings were typed as `/land` in one plain window while a second connection used the log format. That connection sent through `/send` the two requests that ran at once, because `/land` never queues a second one. `main` gained exactly the landings the window reported. Besides the cases above, a request without room for another check was refused with the reason. The build differed from an ordinary build of its commit only in trusting a loopback stand-in for the provider; no state was planted, and no real provider was called.

Limits:

- A context with working copies in several workspaces still needs `/send`.
- Closing the window forgets an unanswered request. A new window shows a landing that is still running and the latest one that ended, except one that landed without a problem: about that it says nothing. Silence there can mean that the request landed or that it was never accepted; `/timeline` shows what happened.
- An unanswered request can stay undecided, and block `/land` for its context in that window, while the old host's work hangs, after a write whose outcome the host itself doesn't know, or while the context isn't enabled. Restarting the host settles the first two, and a new window is never blocked.
- `/reconnect` typed on a working connection can answer once that the request is still being decided; the command it prints settles it.
- If the connection is lost just after a request was accepted, the window can say that a command was not sent, meaning its own next read. After `/reconnect` it shows the landing.
- If an unanswered request's landing has already ended when the window first sees it, its result can be marked as another landing's.
- A turn that waits for recovery also reads as the agent still working, and so does a turn recorded by a newer build in a form this build cannot read.
- `/land` does not look at how the last turn ended. After a cancelled or failed turn it asks to land whatever is in the working copy, and the required checks decide.
- In the log format, the line of an ended landing whose check is still stopping can repeat until the check has stopped.

The design, the reviews and the runs' evidence are in `c4-evidence/ticket-159-evidence.md`.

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

2026-12-27 — Designed and claimed. DesignerT159 wrote the brief, and fresh Fable advisor RulingT159 approved it with changes and no owner gate (D117). Its main changes made it smaller: one flag instead of a search of the history, because a context's revision already rises when a turn ends; a read that waits for nothing; and a lookup that needs only the old connection's ID.

2026-12-27 — S1, 7a8ff7b (the read, the guard and the lookup): built by CoderT159S1 (GPT-6.3 Astra) and approved by ReviewT159S1. Check 273 (run 52082050806) succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-27 — S2, 3965606 (the command, the repairs and the documents): built by CoderT159S2. The project manager ran the built program twice before the review ended; the first run's colony had room for one check only, so two landings could not run at once, and the second run passed every check, and a third covered cases that the reviews had judged by reading. ReviewT159S2 approved S2, and S1 and S2 together, with no blocking finding. Check 274 (run 52085877394) succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-27 — Close review (fresh Fable 5.2, D160, at D181's standard): the advisor read each criterion's proof against the named tests and the first two runs' transcripts, the Answer and Limits against the code at 3965606, the ruling's limits and the slice reviews' notes, the comment on ticket 54, the roadmap, contract-register and README lines, and the evidence record's figures against the raw run files. It ran nothing, and approved the close once the corrections it listed were applied; they are, and the third run replaced four of its "judged by reading" cases.

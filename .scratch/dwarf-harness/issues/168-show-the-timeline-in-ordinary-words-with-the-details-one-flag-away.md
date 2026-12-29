# 168: Show the timeline in ordinary words, with the details one flag away

Status: resolved
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: Release 2 comfort on C3's terminal and C7's views (D205, D217)
Blocked by: None (can start immediately)

## What to build

Make `/timeline` read like the rest of the terminal. Today one question to an agent gives about 60 timeline rows, nearly all of them raw record names with long IDs, and a first `/timeline` starts at the colony's first record. After this ticket `/timeline` shows only what a person would want to know happened, in the words the live window already uses: messages and answers, tools, files, commands, searches, service actions, money, refusals, unknown outcomes, landings and rights. Bookkeeping records are counted, not shown, and agents, contexts, files and sites are named, never given as IDs. A detail flag shows every row as today, and `/more`, `/cause`, `/output` and `/restore` keep working with the numbers the plain view shows.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The brief lists each kind of record the timeline shows today with its plain row, or the reason it is counted instead.
- The owner decided that `/timeline` speaks in ordinary words and shows IDs and raw facts only with a detail flag (D217), as the rest of the terminal names agents instead of showing IDs (D205).
- A plain row uses the live window's words wherever the live window has a line for the same event, as tickets [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md), [162](162-let-an-agent-search-the-web-within-its-listed-sites.md), [163](163-let-an-agent-work-in-an-ordinary-folder.md), [164](164-let-an-agent-run-commands-inside-a-sandbox.md) and [165](165-let-an-agent-use-online-services-the-owner-has-connected.md) give it.
- Attribution stays bound to the record's own agent, context and turn, never to the current selection.
- Nothing that ordinary mode withholds today is shown: sealed check evidence stays sealed, and the design states which names of files, sites, folders and services a plain row shows, as the live window does.
- No change to a recorded event, a frozen record or codec, or the `ledger-export` format. If the design finds that one is needed, it stops and asks the owner.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).
- No C6, C8, C9 or GUI dependency.

## Scope boundaries

- `/timeline` only. `/output`, `/cause`, `/spend`, `/tasks`, `/storage` and `/export` keep their content, and replies to `/send` stay technical.
- Left to the design: the flag's spelling, which fits the existing `/details`; where the first page starts; and how rows are grouped. Reading a long history faster stays ticket [149](149-keep-a-ledger-readers-checked-position-across-reads.md)'s.
- A record the plain view has no words for, such as one a later ticket adds, stays visible as a plain notice that this version can't summarize it, with a way to ask for its details. It is never counted away silently. IDs, record names and internal states stay behind the detail flag, and what is withheld today stays withheld.
- The log format's `/timeline` is unchanged.

## Acceptance criteria

- [x] By default `/timeline` shows only what a person would want to know happened: messages, answers, tool calls, files, commands, searches, service actions, money, refusals, unknown outcomes, landings and rights given or taken, each in the live window's words. Bookkeeping records are counted on each page, not shown, and the count says how to see them. Proof: in the built program, after one question in which Scout created a file and ran a command in a given folder, the first page showed newest first the turn's end with its model calls and a pointer to the recorded answer, each model call's cost, the command's end and its request and the file's creation in the live window's words, the start and "You wrote a message.", and before them the three rights given; its foot counted 337 routine records and said that `/timeline details` shows them. The colony held no search, web read or service action; those rows use the live window's sentences, and S2's example pages showed a service action's request and unknown outcome in them.
- [x] No plain row shows a UUID, a short ID, a sequence or receipt number, a record name or an internal state name. Agents and contexts are named, and two contexts of one agent with one title are told apart as the live window tells them apart. Proof: in the built program no line of the first plain page, of the plain pages after the landing and the restart, or of all agents' plain history from its start held a UUID, a record name, a sequence or a state field. Rows named their agent and context, such as Scout, Work or Builder, General work, and owner events without an agent began with `DwarfHarness:`. The durable command and change numbers that the live window prints, `Command @672` and `change @635`, stay in the sentences by the project manager's decision, so that `/changes`, `/restore` and `/output` take them as before. Names and titles are those recorded at the time, and two contexts of one agent with one title are told apart as in the live window; the built program's colony had no such pair.
- [x] Refusals, held money, unknown outcomes, cut-off work and withheld content each get a row of their own, never only a count (D205). Proof: in the built program the refused landing, unknown hold and cut-off turn had their own entries. Eight withheld check records shared one notice, and the working-copy entry said its paths were withheld. The landing's entry said what failed, where its output is and what to do. A refusal whose details the credential check withholds keeps its refusal (`TestPlainVetoedRefusal`), and an unknown hold whose amount falls on the next page keeps its warning (`TestTimelinePageBoundary`).
- [x] With the detail flag, `/timeline` shows every row as it does today, with its IDs and record names, and `/details` on a plain row shows the IDs behind it as for any other message. Proof: in the built program `/timeline details` showed Scout's technical rows newest first, from the newest record to the first, with their IDs, record names and states, routine records included, and `/details @17` printed the agent, session, context, turn, command, tool and folder IDs behind the plain row of the file's creation. On copies of the same colony, the driver captured 840 `[timeline]` lines from 83bb39d's ordinary `/timeline` and 870 from f060923's `/timeline details`. Every `(sequence, subrow, kind)` key it extracted from the former appeared in the latter. These line counts include non-event output such as query footers. The detail comparison did not compare every field or multiplicity.
- [x] `/more` continues the plain view, and every number it shows works with `/cause`, `/output` and `/restore` wherever a number from today's rows does. Selecting an agent, all agents or a time range works in both views. Proof: in the built program `/more` took Scout's plain view, its detailed view and all agents' plain view to "Beginning of this selection." `/final @12` opened the recorded answer, `/changes @672` listed the command's file, `/output @14` opened the command's output, `/cause @546` and `/output @546 diagnostic` gave the refused landing's cause and failing test, and `/cause @10` the held money's cause. `/restore @17` on the file's row put nothing back and named `/changes`, and the file stayed; `TestTimelineRestoreAmbiguityRefuses` checks that unambiguous durable numbers queue the intended restore and conflicting or forgotten timeline numbers queue none. The executable demonstrated refusal and an unchanged file, not a successful restoration. The selected agent, all agents and a time range gave their own plain pages, and all agents their detailed pages; `TestInspectionSelectionAndRefusals` keeps the selected agent and a time range for `/timeline details` and `/more`, and the inspection tests cover selections, dates, equal times, split records and records appended during a read (`internal/core/inspection/timeline_test.go`).
- [x] The log format's `/timeline` and `/export` are unchanged. Proof: on copies of the same colony, all 841 `[timeline]` lines in each Log capture, 83bb39d's and this build's, matched in order after the driver removed prefixes and normalized `@` numbers. No slice changed the export code, and its tests pass unchanged; `/export` evidence is unchanged code and package tests, not an executable byte comparison.
- [x] The built program shows it on Windows against a real host: after one question to an agent, `/timeline` in plain words and with the detail flag; and a refused landing, held money and withheld output in the plain view, each followed up by its number with `/cause` or `/output`. Proof: the run described in the Answer.
- [x] Existing tests of behavior keep passing, through the detail flag or the log format where they read today's rows. A test that only pins incidental wording is removed, not pinned again. Proof: the changed packages passed their focused runs on the coders' slices, and the landing checks named below passed on Windows, Linux and macOS. Tests that read today's rows read them through the log format or `/timeline details`; assertions that pinned the old footer, record kind or command hint were replaced with checks of the references the owner follows, and no test was deleted.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: in the built program `/restore` on a window number put nothing back and said to use the number in `/changes`, and a withheld check's output said how to read it. S2's example pages printed the others, each saying what happened and what to do: a history view no longer available, a history needing more linked records than this build checks, a host that can't show the view and an unavailable credential check; `TestInspectionSelectionAndRefusals` shows a selection or form the window can't read refused with a pointer to `/help`, without echoing it. A number the window no longer has and an event this build can't summarize each have their own sentence with the next step.

## Answer

In an ordinary window the owner types `/timeline`, or `/timeline details` for the technical rows, optionally with a message number or a selection in JSON, and `/more` for older events. The excerpts come from the built program's run on a test colony with the agents Scout and Builder, where a stand-in for the model provider answers each `Script …` message with fixed tool calls. Scout has been given a folder named Notes and commands; one question creates a file and runs a command:

```text
>>> Script work
Scout, Work: started
Scout, Work: created "new.txt" in Notes (change @635)
Scout, Work: Command @672 started in Notes, without network: echo hello & echo x>made.txt & exit /b 4 (limit 120 s).
Scout, Work: Command @672 ended with exit code 4. It changed one file in Notes. Type /changes @672 to see which.
Scout, Work says: SYNTHETIC: script work done.
Scout, Work: finished in 2s, 3 model calls, $0.00045
>>> /timeline
Dec 29 04:04:58 @12 Scout, Work: finished, 3 model calls. Costs: /spend.
  An answer was recorded. See /final @12.
Dec 29 04:04:58 @13 Scout, Work: A model call cost $0.00015.
Dec 29 04:04:57 @14 Scout, Work: Command @672 ended with exit code 4. It changed one file in Notes. Type /changes @672 to see which.
Dec 29 04:04:57 @15 Scout, Work: Command @672 was requested in Notes, without network: echo hello & echo x>made.txt & exit /b 4 (limit 120 s).
Dec 29 04:04:56 @16 Scout, Work: A model call cost $0.00015.
Dec 29 04:04:56 @17 Scout, Work: created "new.txt" in Notes (change @635).
Dec 29 04:04:56 @18 Scout, Work: A model call cost $0.00015.
Dec 29 04:04:55 @19 Scout, Work: started
Dec 29 04:04:55 @20 Scout, Work: You wrote a message.
Dec 29 04:04:51 @21 Scout, General work: Given commands.
Dec 29 04:04:50 @22 Scout, General work: Given change folder "Notes".
Dec 29 04:04:49 @23 Scout, General work: Given read folder "Notes".
Dec 29 04:04:39 @24 Scout, Work: finished, 4 model calls. Costs: /spend.
  An answer was recorded. See /final @24.
Dec 29 04:04:38 @25 Scout, Work: 1 file changed in the working copy.
  Local paths are withheld.
…
DwarfHarness: 337 routine records are hidden. /timeline details shows them.
DwarfHarness: Older events: /more.
```

The numbers lead on:

```text
>>> /final @12
Scout, Work: Recorded answer for turn @6:
Scout, Work says: SYNTHETIC: script work done.
>>> /changes @672
DwarfHarness: @676  Scout  Notes  created "made.txt"
DwarfHarness: Kept copies: 0 bytes of 64 MiB. /restore @N puts back what change @N replaced.
>>> /restore @17
DwarfHarness: @17 is a message in this window, not a change. To put something back, use the number in "/changes".
>>> /details @17
DwarfHarness: Details for @17 (recorded history):
DwarfHarness: agent_id=01a2c109-cd1f-7631-a450-8dd6f3a85a50 session_id=… context_id=… turn=… command=… tool=… folder_id=… change=635 …
```

The same history with the flag, newest first:

```text
>>> /timeline details
Dec 29 04:04:58 @80 DwarfHarness: [timeline] sequence=717 subrow=0 agent=01a2c109-cd1f-7631-a450-8dd6f3a85a50 context=01a2c109-d299-74a3-89ba-ad7af3e94156 turn=01a2c10b-a2d0-707a-b7c6-59bb52ed0731 kind=runtime.continuation_receipt status=recorded …
```

A refused landing in Builder's context, its timeline and the follow-ups:

```text
>>> /land
Builder, Work: Asking to land this change. To cancel: /land cancel Builder/Work
Builder, Work: landing the change; running the required checks
Builder, Work: NOT LANDED: a required test failed: dwarf_starter/test_starter.py StarterTest.test_answer_is_42 (check unit)
Builder, Work:   For the test's output: /diagnostic on, then /output @545 diagnostic
Builder, Work:   After fixing the change: /land Builder/Work
>>> /timeline
Dec 29 04:05:39 @546 Builder, Work: NOT LANDED: a required test failed: "dwarf_starter/test_starter.py::StarterTest.test_answer_is_42" (check unit).
  Check output is withheld here (diagnostic, events, stderr). To read what can be shown: /diagnostic on, then /output @546 diagnostic.
  Fix the change before asking to land it again.
Dec 29 04:05:38 @547 Builder, Work: Check details were released. That alone doesn't land a change.
Dec 29 04:05:37 @548 DwarfHarness: Check details are withheld (8 records). To read what can be shown: /diagnostic on, then /output @548 diagnostic.
Dec 29 04:05:32 @549 Builder, Work: The change was submitted for landing. It hadn't landed yet.
Dec 29 04:05:31 @550 Builder, Work: You asked to land this change.
Dec 29 04:04:48 @551 Builder, Work: finished, 3 model calls. Costs: /spend.
  An answer was recorded. See /final @551.
…
>>> /output @546 diagnostic
Builder, Work: [timeline] sequence=742 … availability=withheld_local_content withheld_local_content; next: Output isn't shown in ordinary mode. To read what can be shown: /diagnostic on, then /output @563 diagnostic.
>>> /diagnostic on
DwarfHarness: Diagnostic mode is on for this connection; guarded local detail may be shown.
>>> /output @546 diagnostic
…
Builder, Work output: AssertionError: 41 != 42
…
>>> /diagnostic off
DwarfHarness: Diagnostic mode is off for this connection.
>>> /cause @546
…
Builder, Work: cause class=refused code=required_check_failed evidence=recorded sequence=752 run=…; A required check failed. Fix the change. For output: /diagnostic on, then /output @570 diagnostic.
```

Scout was then sent a message, and the host was killed while its model call was under way. After a restart, in a new window:

```text
>>> /timeline
Dec 29 04:05:57 @9 Scout, Work: cut off; can't resume; no recorded answer (1 model call). Send that work again if still wanted. Costs: /spend.
Dec 29 04:05:57 @10 Scout, Work: A model call's outcome is unknown, so $0.236644 stays reserved. See /spend.
  No answer was recorded: the provider couldn't be reached, or the host stopped before the answer came. The message wasn't resent. Check the connection before sending it again.
Dec 29 04:05:52 @11 Scout, Work: started
Dec 29 04:05:52 @12 Scout, Work: You wrote a message.
Dec 29 04:04:58 @13 Scout, Work: finished, 3 model calls. Costs: /spend.
  An answer was recorded. See /final @13.
…
DwarfHarness: 277 routine records are hidden. /timeline details shows them.
DwarfHarness: Older events: /more.
>>> /spend
…
Scout, all contexts: spend kind=hold currency=USD settled_micros=0 held_micros=236644 attempts=1 … state=unknown …
…
>>> /cause @10
Scout, Work: cause class=refused code=unreachable evidence=recorded sequence=797 turn=…; No answer was recorded: the provider couldn't be reached, or the host stopped before the answer came. The message wasn't resent. Check the connection before sending it again.
```

- **Reading.** `/timeline` shows the selected agent's recorded events, or the whole colony's when none is selected, newest first. Each entry shows its local time when known, a window message number and the names available at the time. Parts of one event on that page can share a number; a continuation on another page gets a new one. `@N` selects that message's agent; JSON takes `agent_id`, a UUID or `"all"`, and `from` and `until`. Routine records, such as a reservation with a recorded result or a tool report that repeats a command's or folder change's own end, are counted at the foot of the page. `/more` goes back until "Beginning of this selection."
- **Numbers.** Use the leading `@N` for `/details` and, when the entry has the corresponding subject, `/cause`, `/final` or `/output`. In this example `/changes @672` listed the command's files and `/output @14` read its output. A number inside a sentence, `Command @672` or `change @635`, is the durable number the live window prints. Use a durable change number from `/changes` for `/restore`. A conflicting or forgotten plain timeline number can block a restore; open a fresh window and check `/changes` there.
- **Details.** `/timeline details` shows every technical row as before, newest first, with IDs, record names and states, routine records included. `--terminal-format=log` keeps the earlier `/timeline`, oldest first. `/output`, `/cause`, `/spend`, `/tasks`, `/storage`, `/export` and replies to `/send` keep their content.

The live window's lines stay as they were, except that a command's end in a given folder, and its recovery after a restart, now point to `/changes @N`, the command's own number, for its files.

The host reads the history forward to one fixed point, as before, keeps only the newest page of events and sends each with the facts recorded at the time: the agent's name and the context's title then, a tool call's scope or site, an amount, a right, a service's provider and cause, never today's settings. The terminal turns them into sentences with the live window's own functions. No recorded event, frozen codec or export changed. The launcher draft became `DraftVersion` 6 with `view` on `inspect.timeline`, `view` and `counted` on inspection pages and `facts` on plain timeline rows. The code is in [`internal/core/inspection/recent.go`](../../../internal/core/inspection/recent.go), [`internal/core/inspection/history.go`](../../../internal/core/inspection/history.go), [`internal/core/agents/inspection_timeline.go`](../../../internal/core/agents/inspection_timeline.go) and [`internal/core/terminal/timeline_display.go`](../../../internal/core/terminal/timeline_display.go); the [README](../../../README.md#owner-inspection) describes the commands.

The proof ran the program built from f060923 on Windows, in ordinary windows against a real host, with the rig's test-only change that lets it reach a stand-in for the model provider; no real provider was called. All 29 checks passed in 260 s: after one question the first page told it newest first, with no identifier, record name or state name, the routine records counted with the way to see them, and nothing twice; `/details` on a plain row showed its IDs; the answer's number opened the answer, and `/changes @672` listed the command's file and `/output @14` opened its output; `/restore` on a window number put nothing back and named `/changes`; `/more` reached the beginning, and no known event was left without words; the flag showed the raw rows with their IDs; a time range showed only that question; the refused landing was one entry saying what failed, where its output is and what to do, and the withheld check records stood in one entry; its output stayed withheld in ordinary mode and opened with the failing test after `/diagnostic on`; `/cause` explained the refusal; after the host was killed during a paid call, the money still held had its own entry, the cut-off turn one entry and nothing more, and the restart showed no key change; the amount was the one `/spend` holds, and `/cause` named the host stopping as a possible cause; all agents' whole history showed no raw name and had words for every event; on copies of the same colony, all 841 `[timeline]` lines in each Log capture matched in order after the driver removed prefixes and normalized `@` numbers; the driver captured 840 `[timeline]` lines from 83bb39d's ordinary `/timeline` and 870 from f060923's `/timeline details`, and every `(sequence, subrow, kind)` key it extracted from the former appeared in the latter; and the driver's ordinary-line scan found no UUID. These line counts include non-event output such as query footers. The detail comparison did not compare every field or multiplicity. S2g and S2h came after the executable proof. In a separate read of four recorded synthetic colonies, all four selections reached the beginning. None of the 553 dated entry headings matched by the driver contained "can't summarize".

Limits:

- Old messages and answers aren't shown again. A message reads "You wrote a message." and a finished turn "An answer was recorded."; `/final @N` prints that answer where its context is still available.
- The parts of one event can stand apart where a page ends. In the run, all agents' history showed a file's creation as the last entry of one page and "asked to create "new.txt" in Notes (change @635). This doesn't confirm a change." first on the next, and seven rights given together as 6 at the foot of one page and 1 at the top of the next.
- The working-copy summary withholds its changed paths in ordinary mode: "1 file changed in the working copy. Local paths are withheld." Separate tool entries can name relative files.
- A killed host and an unreachable provider leave the same record, so the held money's entry and `/cause` name both causes and can't say which it was.
- `/cause`, `/output` and `/spend` still print technical fields: classes, codes, sequence numbers and IDs.
- Every page reads the history from its start to the same fixed point, even with a selection, so paging back through a long history is slow; reading it faster is ticket [149](149-keep-a-ledger-readers-checked-position-across-reads.md)'s.
- The page shows local times, but a date in a selection means midnight UTC; for a local hour, give the time with its UTC offset.
- Message numbers belong to the window. Another window runs `/timeline` for its own, and a number the window no longer has is refused.
- Bare `/output @N` can prefer a command to a check or landing. For check diagnostics use `/diagnostic on`, then `/output @N diagnostic`. A grouped notice about withheld checks selects the newest direct output reference, otherwise the landing where available.
- A record this build has no words for, such as one a later version adds, appears as "This build can't summarize this event." with the way to its details.
- Ticket 168 introduced launcher draft 6; ticket 167 raised the combined build to draft 7. A window and host with different draft versions refuse each other at the handshake. This does not check build identity.

The design, the reviews and the run's evidence are in `c3-evidence/ticket-168-evidence.md`.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 26, 31, 51, 69, 70, 166.
- Implementation decisions: 1, 2, 3, 4, 6, 10, 12, 17, 24, 64.
- Testing decisions: 1, 2, 4, 7, 11, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3 and C7
- Core design §§4–5,13.7
- Decision log D182/D205/D217

## Comments

2026-12-28 — Published by the owner's decision (D217): `/timeline` speaks in ordinary words, and IDs and raw facts appear only when he adds a detail flag. He approved this work when the project manager proposed it (D219). It builds on tickets [151](151-see-and-troubleshoot-from-the-terminal.md) and [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md). Release tier: Release 2, ahead of ticket 54. This freezes no contract and grants no release or study approval.

2026-12-29 — Designed and claimed. DesignerT168 wrote the brief. A temporary GPT-6.3 Astra reviewer (StandInRulingT168), standing in for the build advisor while Fable's weekly window was held (D152 item 4, D160, D220), approved it with changes and no owner gate (D117): Core sends each event's facts as recorded and the terminal the words, through the live window's own sentence functions; the existing checked reader, newest first, with routine records counted and refusals, held money, unknown outcomes, cut-off work and withheld content always shown; no change to a recorded event, frozen codec or export; the launcher draft raised to 6; two slices. The project manager amended it before code: `/restore` keeps the durable numbers the live sentences print and refuses a window number, with no new folder query. After reading S2's pages he added what a newcomer should see: nothing twice, one entry per record, local time, the owner's own actions in plain words and a shorter footer.

2026-12-29 — S1, 363e09e (recent history with plain facts in Core and the host, launcher draft 6): built by CoderT168S1 and rejected by StandInT168S1 for five points: a missing private object could drop a command's cleanup warning, a service observation lost the difference between a refusal and its clearing, an unsafe claimed service target could reach history, a credential check lost during a read could disclose more of a sealed check than its coarse row, and the draft accepted contradictory notices; S1b, a2d2e39, fixed them and was approved. S2, 27bc6ff, and S2b, a34bae4 (the terminal's words), built by CoderT168S2, were rejected by StandInT168S2 for six points: a withheld refusal lost the refusal, a recovered folder change lost its cut-off warning, a successful change lost its file names, a command's files pointed to the wrong list, a service observation's `/cause` chose the wrong subject, and a sealed check could open another check's output. S2c, 8988340, fixed them, and the re-review found three regressions; S2d, 472a22c, fixed those, gave known settings records their own sentences and fixed seven points from the first run in the built program, and the reviewer found three smaller points. S2e to S2h, by the project manager: ae113f0 fixed those three, shortened the footer and counted a host start's binding of the same key; f060923 lets that binding retire its own last version, so a restart shows no key change; 9af198f counts a stopping turn's bookkeeping steps; ca05bdd directs the owner to `/services` when a service name is missing. StandInT168S2 approved S2e to S2g without findings, and so was S2h. Checks 308 to 311 on earlier tips were cancelled by the next push; check 312 (run 52485710139) on f060923 passed on Windows and Linux, but GitHub gave the macOS job no machine, so it didn't count (D153); check 313 (run 52494524637), with ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md)'s sandbox on top, ended the same way. All of it landed with ticket 167's stack after check 315 (run 52516206436) on b96bb61 succeeded on Windows, Linux and macOS (D153). Fable audits every stand-in approval after its reset (D160).

2026-12-29 — The proof in the built program passed all 29 of its checks on Windows in its fourth run (see the Answer). S2g and S2h came after the executable proof. In a separate read of four recorded synthetic colonies, all four selections reached the beginning. None of the 553 dated entry headings matched by the driver contained "can't summarize".

2026-12-29 — Close review: approved by a temporary GPT-6.3 Astra reviewer (StandInCloses167168), standing in for the build advisor while it was unavailable, after corrections to sentences that claimed more than was shown; the advisor audits it later (D160).

# 158: Show names and plain messages in the terminal and keep IDs one command away

Status: resolved
Type: task
Published: 2026-12-26
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: Release 2 comfort on C3's terminal and C7's views (D182, D205)
Blocked by: 157

## What to build

Make the terminal read like a conversation with named agents instead of a log. Today every line starts with short agent, context and turn IDs, many lines carry full UUIDs, healthy states are reported each time a window opens, an answer prints twice, and a tool call does not name the file it touched. The agents' names never reach the terminal, and most commands need a UUID. After this ticket, the ordinary view names the agent and its context, says what the agent did and to which file or check, prints the answer once, and ends a turn with its time, model calls and cost. Trouble is said in plain words: what happened, what it means for the work and the money, and what to type next. The IDs and record numbers stay recorded, and `/details` shows them on request.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The brief lists every line the terminal prints today with its new wording, or the reason to drop it from the ordinary view.
- The owner decided that names replace the short IDs on every line (D205).
- The host sends the agents' names through the launcher protocol while it is still a draft, so ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md), which requests that protocol's freeze, waits for this one.
- Attribution stays bound to the event's own agent, context and turn, never to the current selection.
- No change to a recorded event, a frozen record or codec, or the `ledger-export` format. If the design finds that one is needed, it stops and asks the owner.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).
- No C6, C8, C9 or GUI dependency.

## Scope boundaries

- Landing a change with one command is ticket [159](159-land-a-contexts-change-from-the-terminal-with-one-command.md). Until it lands, `/send` with the full IDs stays the way to request or cancel a landing.
- `/timeline`, `/output`, `/export`, `/spend` and the other inspection commands keep their content. Their rows keep their IDs and also name the agent and context. `/timeline` stays the detailed record view.
- The setup commands' output is unchanged, except the lines a host prints when it starts or a window opens.
- Lines added and removed by an edit are not recorded today and are not required.
- No colour, full-screen view, spinner or line editing.
- `/details` shows identities and record numbers only. Withheld content still needs `/diagnostic`, with its own guards.

## Acceptance criteria

- [x] Every line about an agent's work starts with the agent's name and its context's title, also with several agents working at once. If two contexts of one agent share a title, the terminal tells them apart and says how to select each. No line of the ordinary view shows a UUID, a short ID, a sequence number, a receipt number or an internal state name, except in `/details`, in the inspection commands (`/timeline`, `/output`, `/cause`, `/spend`, `/tasks`, `/storage`, `/export`) and in replies to `/send`. Proof: in the built program, the only lines with an ID were `/details`, inspection rows and replies to `/send`. `TestPlainInterleavedAgents` keeps each speaker's name when the selection changes, and `TestTerminalNameSelection` offers two contexts with one title as `Work (1)` and `Work (2)`.
- [x] Opening a window on a healthy colony prints the agents, their contexts, the current selection and how to get help, and no line that only says something is normal. Everything that is not normal is still shown at once: running turns, unfinished or failed landings, cut-off turns, held money, outages, an agent or context held from starting work, integrity issues, recovery still pending, quarantined or disabled checks and a credential scope with other active versions. A state this window could not read is reported as unknown, never left out as normal. Proof: a healthy opening on a running host is five lines in the built program and in `TestPlainOpeningAndLateHold`, which also reports a held amount at reconnection. After a killed host, the built program reported the unclean stop, the cut-off turn and the exact amount held. `TestLauncherSessionList` reads the names and holds from a real host. The other states and the unknown ones were judged in review.
- [x] A tool call prints one line that says what was done and to which file or check, and whether it failed and why. An ordinary answer prints once. If the recorded answer differs from the live text, or the live text was incomplete in this window, the recorded answer prints in full and says so. Text shown live from a turn that then fails, is cancelled or is cut off is said not to be a recorded answer. Proof: `TestPlainSpeechToolAndAnswer`, `TestPlainRecordedAnswer`, `TestPlainDeniedToolAndReference` and `TestPlainCancelledSpeech`.
- [x] A finished turn prints its time, its model calls and its cost. A time or cost this window cannot know in full, for example because it opened mid-turn or a call's result is unknown, is said to be incomplete or unknown, never shown as a total. Proof: `TestPlainIncompleteCost`; in the built program, a window opened in the middle of a turn marked its time and cost as incomplete.
- [x] A refusal, failure, cancellation, cut-off turn, outage, held reservation, unknown outcome, quarantine or withheld content is never hidden or softened. Each says what happened, what it means for the work and any money held, and a next step. A command it suggests works exactly as typed: it needs no ID, no earlier command and no mode the message did not name, and it acts on what that message is about even after other messages have arrived. Every reply to a command typed without an ID names the agent, the context and the turn, landing or check it is about. Proof: `TestPlainLandingOutcome`, `TestPlainLandingFromAnotherWindow`, `TestPlainFailedLandingOutput`, `TestPlainLandingCheckChoices` and `TestPlainOutageServiceCommand`. In the built program, the output command a refused landing suggested worked as typed after two agents had spoken and in a window opened later, and `/cause` with the same number explained the refusal.
- [x] `/context` accepts an agent and context by name, as setup already does. `/status`, `/final` and `/cancel` without an argument act on the selected context's running turn, or for `/status` and `/final` its latest one, and `/cancel` never picks a finished turn. `/service` accepts an agent's name too. Full IDs still work everywhere they do today. A word that is both a name and an ID counts as fitting more than one thing. A name that fits nothing, or more than one thing, is refused with the choices listed, and nothing is sent. Proof: `TestTerminalNameSelection`, and `TestTerminalCancelAtSelection` against a real host; the built program cancelled one agent's turn by name while another agent was selected.
- [x] `/details` shows the agent, context, turn, request and record numbers behind the last message and says which message that is; `/details on` adds them to every message in that window until `/details off`. The IDs shown can be used in `/timeline`, `/cause` and `/export`. Between them, `/details` and `/timeline` give every ID and revision a `/send` command needs, a landing's included. Proof: in the built program, a landing typed by hand from `/details` and `/timeline` alone was admitted; `TestPlainDeniedToolAndReference` shows a message's original IDs after the selection changed.
- [x] A start-up option gives scripts today's lines, unchanged apart from the approved `/output` fix of ticket 157. The choice belongs to one window and changes nothing the host records or any other window shows. Proof: `TestTerminalFormatRefusedBeforeWork`, `TestDefaultTerminalOpening` and `TestLogQueuedTimelineConnectionLoss`; the program's tests ask for the option, and the host and agent tests set the log format. One script drove the program before and after this ticket: 58 of the 60 kinds of line it had received came back, the other two belong to `/timeline`, which its new version no longer asks for, and the only new one was a known line with another outcome.
- [x] Names, titles, paths and model text are escaped as they are today, and none of them can break a line or start a new one that looks like the terminal's own. What an agent wrote, its answer and its live text, is always marked as the agent's words, so that no model text can read as the terminal's own report of an edit, a check, a landing, a refusal, money or an ending. Proof: `TestPlainSpeechToolAndAnswer`: an answer that contains a false `DwarfHarness: LANDED` line is marked as the agent's words on every line. A line that the console itself wraps is a limit below.
- [x] The built program shows it on Windows against a real host: two agents working, a refused landing, a killed host and a provider that cannot be reached, each message shown without an ID (replies to `/send` excepted) and with a next step that works as typed. Proof: the run described in the Answer.
- [x] Existing tests of behavior keep passing, through the log-format option where they read its lines. A test that only pins incidental wording is removed, not pinned again. Proof: existing tests pass in check 271, reading today's lines through the log format. Four tests that only pinned wording were removed: `TestPromotionCauseRows`, `TestCatchUpCauses`, `TestInspectionPromotionAuthorityAndStartupAdvice` and `TestValidationCauseLines`.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: a wrong format option names the option and both values and stops before any work; a name, number or ID that fits nothing or several things lists the choices or points to `/help`; an output lookup that finds nothing readable says why.

## Answer

The terminal now reads like a conversation with named agents. A refused landing used to end with lines of short IDs, full UUIDs and state names; now it says:

```text
Builder, Work: NOT LANDED: a required test failed: dwarf_starter/test_starter.py StarterTest.test_answer_is_42
Builder, Work:   Fix the change and land it again. For the test's output: /diagnostic on, then /output @16
```

- **Names.** The host sends each agent's name with its session list, and every line about an agent's work starts with the agent's name and its context's title. Commands take those names; IDs still work.
- **Numbers instead of IDs.** A message that suggests a command names itself, such as `@16`, and that number keeps its meaning after other messages arrive, for the last 256 messages of the window. `/details` shows the IDs, record numbers and revisions behind a message, and a fresh command ID for `/send`.
- **Quiet when healthy.** Opening a window on a healthy colony with two agents, its host already running, prints 5 lines and no ID; it printed 21 lines and 17 UUIDs before. Whatever is not normal still prints at once.
- **Landings.** An open window follows every landing of its contexts, also one requested elsewhere, and never prints an older landing's result as the running one's. The limits name the endings it can miss.
- **Scripts.** `--terminal-format=log` keeps the earlier lines for a window, a host start and `--shutdown`. Plain is the default, also through a pipe, so a script that reads the earlier lines must now ask for them. Setup commands refuse the option.
- **The launcher draft.** Its session list gained required members: the agent's name, and counts and amounts for held money and stuck checks. The draft stays `DraftVersion` 1, and a host and a terminal must come from the same build. No recorded event, frozen record or export format changed.

The code is in [`internal/core/terminal`](../../../internal/core/terminal/doc.go) and [`contract/launcher`](../../../contract/launcher/doc.go); the [README](../../../README.md#terminal-conversation) describes the commands.

The proof ran the built program on Windows against a real host and a disposable copy of a repository, with one plain window open from the first turn to the end while a script drove its own log-format window. Two agents worked at once and one was cancelled by name; a landing was accepted and one was refused by a failing Python test; the host was killed in the middle of an answer and restarted; and the provider went out of reach and came back. The commands suggested after the refused landing, the lost connection and the held money were typed as printed. A second scripted run typed the exit test's steps one command at a time and reopened the window in the middle of a turn. The build differed from an ordinary build of its commit only in trusting a loopback stand-in for the provider; no state was planted, and no real provider was called.

Limits:

- A long line that the console wraps has no label on its second row. An agent can therefore write text whose wrapped row looks like a new message, the terminal's own included, for example a false `LANDED`. The README describes the wrapping.
- A window that starts the host itself first prints the host's start. `Recovering the colony; interrupted work won't restart.` is part of every start, also when nothing was interrupted.
- A message number such as `@16` works for the last 256 messages of its window and not after the window closes. Each inspection row counts as one, so a long `/timeline` uses them up. The terminal then says that the message isn't available and sends nothing.
- When a window opens, it shows only the latest ended landing of each context, and a landing that had nothing new to land shows at every opening.
- A window that opens in the middle of a run of checks can show a later pass without saying that an earlier check failed; `/timeline` shows every result.
- A landing that dropped off the host's list is looked up once. If that lookup fails, this window does not show its ending, and later endings of that context are marked as another landing's. When a sealed landing ends, the notice that check details are withheld can still print beside its result. While a sealed landing runs or waits for recovery, that notice for another check of the same context is not shown, and after a gap in updates the latest notice can print again. `/output @N` on a sealed landing can also list the attempts of an earlier check run of the same request.
- While a host that was told to stop hangs, an open window says nothing until the connection ends.
- After a host restart, a quick success of a landing requested before the restart is not announced.
- Inspection rows, `/send` replies and `/help inspect` stay technical, with their IDs.

The design, the reviews and the run's evidence are in `c3-evidence/ticket-158-evidence.md`.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 26, 31, 50, 51, 69, 166.
- Implementation decisions: 1, 2, 3, 4, 10, 12, 17, 24, 64.
- Testing decisions: 1, 2, 7, 11, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3 and C7
- Core design §§4–5,13.7
- Decision log D49/D182/D204/D205

## Comments

2026-12-26 — Published by the owner's decision. In Release 1's exit test, 200 of the 320 lines the test script received held a full UUID, and opening a window printed 21 lines holding 17 full UUIDs. None of nine other coding harnesses, read in source, was found showing turn or event IDs in its ordinary view, apart from one rare Codex error message. It waits for ticket [157](157-show-a-python-checks-output-through-the-owners-output-view.md), so that the output command a refused landing suggests works for Python checks. It builds on tickets [31](31-catch-up-two-terminal-views-while-keeping-live-text-ephemeral.md) and [151](151-see-and-troubleshoot-from-the-terminal.md). Release tier: Release 2, first in line, scheduled from Release 1 use (D182). This grants no implementation, contract-freeze, release or study approval.

2026-12-26 — Ticket [157](157-show-a-python-checks-output-through-the-owners-output-view.md) is resolved, so nothing blocks this ticket. For its design brief: the advice for `unsupported_body` says that no raw fallback is available, although a Python check's `stderr` can still be chosen when its `events` is refused; on Windows each line of a traceback shows a trailing `\r`; and the brief should state which rule a tool line's file name follows, since ordinary inspection rows withhold changed paths.

2026-12-26 — Designed and claimed. DesignerT158 wrote the brief, revised once before the ruling, and fresh Fable advisor RulingT158 approved it with changes and no owner gate (D117). Its main changes: no new cache in Core, a bounded search from a landing to its failed check's output, recorded failed landings always say NOT LANDED, and values the model chose are quoted.

2026-12-26 — S1, 09459e8 (names, commands by name and the launcher draft): built by CoderT158S1 (GPT-6.3 Astra) and approved by ReviewT158S1. Check 266 (run 52050046918) passed on Linux and Windows; its macOS job never got a runner.

2026-12-26 — S2, 70d9c1b (the conversation view): built by CoderT158S2 and approved by ReviewT158S2. Check 267 (run 52055487071) passed on Linux and Windows; on macOS the race tests of `internal/core/agents` hit their 30-minute limit with no failing test named.

2026-12-27 — S3, 2086746 (checks, landings and saved output): built by CoderT158S3. ReviewT158S3 rejected it for one finding, a wrong label on one log line after a lost connection; S4 fixed it. Check 268 (run 52059671768) passed on all three systems.

2026-12-27 — S4, 1a3ee20 (the option, the default, the start-up lines and the documents): built by CoderT158S4. The project manager's run of the built program found that an older landing's result could read as the running one's, which S3's review had missed; ReviewT158S4 rejected S4 for it. 97960f2 and 69fe332 fixed that and what else the runs showed, and made one new test release its provider when it fails, since it could otherwise have waited forever, a possible cause of check 267's macOS result. ReviewT158S4b approved both and S1 to S4 together. Check 271 (run 52067690537) succeeded on Windows, Linux and macOS at attempt 1, and `main` moved once, to 69fe332 (D153).

2026-12-27 — Close review (fresh Fable 5.2, D160, at D181's standard): the advisor read each criterion's proof against the named tests and the built program's window transcripts, the Answer and Limits against the code at 69fe332 and the slice reviews' notes, the comments on tickets 54 and 159, the roadmap, architecture and contract-register lines, and the evidence record's figures against the raw run files. It ran nothing, and approved the close once the corrections it listed were applied; they are.

2026-12-28 — Consolidation cross-link: Ticket [168](168-show-the-timeline-in-ordinary-words-with-the-details-one-flag-away.md) gives `/timeline`, which this ticket left as the detailed record view, the live window's plain words by default, with IDs and record names behind a detail flag (D217). It adds no blocker or criterion to this ticket.

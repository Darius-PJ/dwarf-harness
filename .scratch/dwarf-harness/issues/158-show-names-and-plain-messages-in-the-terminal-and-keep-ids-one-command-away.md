# 158: Show names and plain messages in the terminal and keep IDs one command away

Status: ready-for-agent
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

- [ ] Every line about an agent's work starts with the agent's name and its context's title, also with several agents working at once. If two contexts of one agent share a title, the terminal tells them apart and says how to select each. No line of the ordinary view shows a UUID, a short ID, a sequence number, a receipt number or an internal state name, except in `/details`, in the inspection commands (`/timeline`, `/output`, `/cause`, `/spend`, `/tasks`, `/storage`, `/export`) and in replies to `/send`.
- [ ] Opening a window on a healthy colony prints the agents, their contexts, the current selection and how to get help, and no line that only says something is normal. Everything that is not normal is still shown at once: running turns, unfinished or failed landings, cut-off turns, held money, outages, an agent or context held from starting work, integrity issues, recovery still pending, quarantined or disabled checks and a credential scope with other active versions. A state this window could not read is reported as unknown, never left out as normal.
- [ ] A tool call prints one line that says what was done and to which file or check, and whether it failed and why. An ordinary answer prints once. If the recorded answer differs from the live text, or the live text was incomplete in this window, the recorded answer prints in full and says so. Text shown live from a turn that then fails, is cancelled or is cut off is said not to be a recorded answer.
- [ ] A finished turn prints its time, its model calls and its cost. A time or cost this window cannot know in full, for example because it opened mid-turn or a call's result is unknown, is said to be incomplete or unknown, never shown as a total.
- [ ] A refusal, failure, cancellation, cut-off turn, outage, held reservation, unknown outcome, quarantine or withheld content is never hidden or softened. Each says what happened, what it means for the work and any money held, and a next step. A command it suggests works exactly as typed: it needs no ID, no earlier command and no mode the message did not name, and it acts on what that message is about even after other messages have arrived. Every reply to a command typed without an ID names the agent, the context and the turn, landing or check it is about.
- [ ] `/context` accepts an agent and context by name, as setup already does. `/status`, `/final` and `/cancel` without an argument act on the selected context's running turn, or for `/status` and `/final` its latest one, and `/cancel` never picks a finished turn. `/service` accepts an agent's name too. Full IDs still work everywhere they do today. A word that is both a name and an ID counts as fitting more than one thing. A name that fits nothing, or more than one thing, is refused with the choices listed, and nothing is sent.
- [ ] `/details` shows the agent, context, turn, request and record numbers behind the last message and says which message that is; `/details on` adds them to every message in that window until `/details off`. The IDs shown can be used in `/timeline`, `/cause` and `/export`. Between them, `/details` and `/timeline` give every ID and revision a `/send` command needs, a landing's included.
- [ ] A start-up option gives scripts today's lines, unchanged apart from the approved `/output` fix of ticket 157. The choice belongs to one window and changes nothing the host records or any other window shows.
- [ ] Names, titles, paths and model text are escaped as they are today, and none of them can break a line or start a new one that looks like the terminal's own. What an agent wrote, its answer and its live text, is always marked as the agent's words, so that no model text can read as the terminal's own report of an edit, a check, a landing, a refusal, money or an ending.
- [ ] The built program shows it on Windows against a real host: two agents working, a refused landing, a killed host and a provider that cannot be reached, each message shown without an ID (replies to `/send` excepted) and with a next step that works as typed.
- [ ] Existing tests of behavior keep passing, through the log-format option where they read its lines. A test that only pins incidental wording is removed, not pinned again.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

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

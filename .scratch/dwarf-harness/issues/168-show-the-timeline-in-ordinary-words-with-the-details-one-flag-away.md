# 168: Show the timeline in ordinary words, with the details one flag away

Status: ready-for-agent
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

- [ ] By default `/timeline` shows only what a person would want to know happened: messages, answers, tool calls, files, commands, searches, service actions, money, refusals, unknown outcomes, landings and rights given or taken, each in the live window's words. Bookkeeping records are counted on each page, not shown, and the count says how to see them.
- [ ] No plain row shows a UUID, a short ID, a sequence or receipt number, a record name or an internal state name. Agents and contexts are named, and two contexts of one agent with one title are told apart as the live window tells them apart.
- [ ] Refusals, held money, unknown outcomes, cut-off work and withheld content each get a row of their own, never only a count (D205).
- [ ] With the detail flag, `/timeline` shows every row as it does today, with its IDs and record names, and `/details` on a plain row shows the IDs behind it as for any other message.
- [ ] `/more` continues the plain view, and every number it shows works with `/cause`, `/output` and `/restore` wherever a number from today's rows does. Selecting an agent, all agents or a time range works in both views.
- [ ] The log format's `/timeline` and `/export` are unchanged.
- [ ] The built program shows it on Windows against a real host: after one question to an agent, `/timeline` in plain words and with the detail flag; and a refused landing, held money and withheld output in the plain view, each followed up by its number with `/cause` or `/output`.
- [ ] Existing tests of behavior keep passing, through the detail flag or the log format where they read today's rows. A test that only pins incidental wording is removed, not pinned again.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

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

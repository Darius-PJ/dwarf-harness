# 54: Attach one native GUI to a live Core and recover its own view safely

Status: ready-for-agent
Type: task
Published: 2026-10-06
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: GUI-A/GUI-B plus security/accessibility foundations at first surface
Blocked by: 31, 158

## What to build

Attach/reopen a real native client with independent recovery, durable receipts and no duplicate Core.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until Release 1's exit test passes (D182). Later containment, per-kind release and study approvals remain independent gates.

- C7's launcher-protocol, provisional until now, is owner-frozen with producer-ready golden samples before this client consumes it (D182); Fyne v2.8.1 in isolated gui/ module and pinned native toolchain.
- Actual native application/Core runtime available; no browser or mock-view acceptance.
- GUI-A/B may start after C7 launcher capability (ticket [31](31-catch-up-two-terminal-views-while-keeping-live-text-ephemeral.md)) and ticket [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md) (D205); no C9 backend capability (tickets [35](35-execute-a-pinned-branching-workflow-with-nonblocking-joins-and-bounded-review-escape.md), [36](36-load-and-update-shared-format-skills-lazily-through-core.md)) or whole-C9 prerequisite.

## Acceptance criteria

- [ ] A real Fyne native window starts/attaches through authenticated detached-host readiness, negotiates protocol and reuses one GUI instance per colony. Close/crash/reopen or a second invocation cannot stop Core or duplicate a session/turn.
- [ ] The view uses its own authorized durable snapshot/through_seq recovery and separate ephemeral live-text snapshot/high-water stream. Actual host restart distinguishes missing live text from durable history; disconnect clears transient/private buffers when authority cannot be re-established.
- [ ] Commands carry immutable UUIDv7 keys and expected revisions. Same-command retry shows the existing durable receipt; changed commands use new identities, and busy/unavailable/denied/stale/interrupted/disconnected are real Core states, not optimistic success or automatic replay.
- [ ] The client only uses frozen contracts and authenticated typed commands; no direct colony/Git/context/artifact/keychain access, provider calls or credentials. Displaying the same events causes no model call.
- [ ] All model/tool/skill/story text is inert native text from the first surface: no HTML, generated controls, remote resources or shell links. A link requires a separately typed authorized safe-URI action.
- [ ] Initial transcripts/live buffers are bounded and keyboard usable with meaningful control names, visible focus, non-color status and stable selection. Security, bounded rendering and usable native controls are not deferred to polish.
- [ ] Before the client consumes it, request the owner's D40 freeze of C7's `launcher-protocol` as tickets [30](30-start-or-attach-to-one-authenticated-detached-colony-host.md) and [31](31-catch-up-two-terminal-views-while-keeping-live-text-ephemeral.md) built it, with producer-ready golden samples; the client builds only against the frozen version (moved from ticket 31's gates, D182).
- [ ] With a terminal view and the app attached, competing approval/start/cancel commands execute once or return the real stale/busy result in every view. Turn cancellation targets the shared turn and never implicitly withdraws its promotions; promotion cancellation remains request-specific (moved from ticket 31, D182).
- [ ] Every failure this ticket introduces reaches the terminal or the app with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 119, 120, 122, 123, 128.
- Implementation decisions: 1, 2, 3, 4, 17, 52, 53, 54, 55.
- Testing decisions: 1, 2, 7, 15, 20.

Canonical sections (resolved through the parent specification’s reading map):
- GUI roadmap GUI-A/GUI-B, interaction/reconnect contract
- Core design §§6,13.7

## Comments

2026-10-06 — The owner approved publishing the 86 tickets in the breakdown review. This adopts the decomposition for local publication only; it does not grant any separate implementation, contract-freeze, release or study approval.

2026-10-08 — Consolidation cross-link: GUI-F fortress work starts from this client with ticket [107](107-compose-layered-dwarves-and-tiles-from-bounded-passive-asset-packs.md) (asset pipeline) and ticket [123](123-qualify-a-reusable-native-terminal-within-the-effort-allowance-or-choose-the-external-fallback.md) (native-terminal qualification). These extensions add no blocker or criterion to this ticket.

2026-11-27 — Release tier rework (D182, D186): Release 2. Before the app consumes the launcher protocol, this ticket requests its owner freeze, with producer-ready golden samples. It also takes ticket [31](31-catch-up-two-terminal-views-while-keeping-live-text-ephemeral.md)'s former criterion 4 on competing commands from several open views, now a terminal and the app. The transparency criterion is added. This grants no implementation, contract-freeze or release approval.

2026-12-07 — Ticket [30](30-start-or-attach-to-one-authenticated-detached-colony-host.md) is resolved. The launcher-protocol draft it leaves in `contract/launcher`, `DraftVersion` 1, also carries ticket [17](17-run-admissible-required-go-checks-on-exact-candidates.md)'s validation commands for terminal views: the `validation.request`, `validation.status` and `validation.cancel` operations, the `validation.request_ended` and `validation.hook_refused` events, an optional refusal detail on responses (`Response.refusal`), a validation member in the startup summary (`StartupSummary.validation`), and the paging rule that a view waits only on a page that did not advance. Ticket 17's S4 adds `validation.reproduce`'s row when it lands. The freeze that criterion 7 requests covers them with the rest of the draft. The criteria and blockers are unchanged.

2026-12-11 — Ticket [31](31-catch-up-two-terminal-views-while-keeping-live-text-ephemeral.md) is resolved. The draft, still `DraftVersion` 1, now also carries the `session.snapshot` operation (whole-row `SnapshotPart` responses at one `through_seq`) and the `cursor_gap` and `reattach_required` codes, the latter now the only text-stream end that asks a view to reattach; the freeze that criterion 7 requests covers them. Ticket 31 added no `session.close`, so a closed view's wait tokens, pending waits and text subscriptions stay until its connection closes; this ticket adds the operation if the app needs it. Two known issues from ticket 31 fall to this ticket's several-view work: a view whose concurrent requests exceed the host's response reserve while its streams are backed up is still disconnected (a terminal recovers with `/reconnect`), and a connection holding 64 or more standing requests, waits and streams gets no stream output at all, without being closed, far beyond D185's declared workload. The criteria and blockers are unchanged.

2026-12-18 — Ticket [151](151-see-and-troubleshoot-from-the-terminal.md) is resolved. The draft, still `DraftVersion` 1, now also carries ten owner inspection operations on the authenticated owner connection, outside the Session command union and bound by no F7-30 record: `inspect.timeline`, `inspect.output`, `inspect.cause`, `inspect.spend`, `inspect.tasks`, `inspect.storage`, `inspect.export`, `inspect.next`, `inspect.close` and `inspect.diagnostic`, with their closed page rows, the export page's chunks and the codec's check that refuses local paths and text in an ordinary page. It also carries optional scope, route, credential-scope and operation members on `Response.refusal` and an optional `live_in_host` member on a checks cause. The freeze that criterion 7 requests covers them with the rest of the draft. The export file's format, `ledger-export`, is a separate Draft in `contract/ledgerexport`. The criteria and blockers are unchanged.

2026-12-26 — By the owner's decision this ticket now also waits for ticket [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md), which adds the agents' names to the launcher protocol before this ticket requests its freeze. Its blocker was 31; they are now 31 and 158. The freeze that criterion 7 requests covers that addition with the rest of the draft. No criterion changes.

2026-12-27 — Ticket [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md) is resolved, so nothing blocks this ticket. The draft, still `DraftVersion` 1, now requires on each `session.list` row the agent's registered name, the count and total of model calls whose outcome is unknown and whose money is still held, and the count of checks quarantined since this host started; and on the list itself a `health` member with the same figures for contexts the view cannot list, the check runs whose recovery is pending and a fault in recording checks. The freeze that criterion 7 requests covers these. These figures can change without a new ledger record, so a view reads the list again to refresh them, and `health` covers the whole list and is never summed over pages. The additions are required members and the version stayed 1, so a host and a view from different builds both announce version 1 and then fail on `session.list`; the freeze should settle how the version tells them apart. Names never replace the ID binding. The rule for a valid agent name is written twice, in `contract/launcher`'s codec and in `internal/core/agents`; the freeze should fix one as the source.

2026-12-27 — Ticket [159](159-land-a-contexts-change-from-the-terminal-with-one-command.md) is resolved. The draft, still `DraftVersion` 1, now also carries the session read `promotion.prepare` (a context's revision, whether it has a working copy in none, one or several workspaces, the workspace and the previous request a landing would name, whether a turn or a landing is running there, and what became of one earlier unanswered request) and an optional `require_idle` member on `promotion.request`, which is outside the recorded command. The freeze that criterion 7 requests covers both.

2026-12-28 — Ticket [160](160-give-each-agent-its-own-tools-by-name.md) is resolved. The draft, still `DraftVersion` 1, now also carries two owner operations: the read `tools.list` (each agent's rights with their projects and the contexts they cover, the permissions set up separately, pages by agent at one ledger height, and what became of one earlier unanswered change) and the command `tools.change` (give or take one right of one agent, optionally in one project, answered with a typed outcome, the contexts it covers, the checks it stopped and whether it upgraded the colony; a repeated command returns the original receipt). The freeze that criterion 7 requests covers both. Two points for the freeze: an agent with more rights than one frame holds can't be listed (`agent_too_large`), and an attempt with a zero connection ID would read as not applied, which the codec could refuse. Ticket [166](166-let-an-agent-work-through-its-task-list-without-a-message-per-task.md) is resolved too. The draft now also carries the owner operations `task_list.set` (turn an agent's list on with its three limits, or off, stop or resume it; the first `on` in a colony not yet upgraded is refused until the window has shown the upgrade sentence; a repeated command returns the original receipt) and `task_list.status` (the run's state, current task, turns, deadline, money and unfinished tasks), and the events `turn.yielded`, `task.completed` and `continue.changed`. The freeze covers them too. A window built before 166 loses its connection at the first of these events, because a client refuses an event type it doesn't know; the freeze should settle how the version tells such builds apart.

2026-12-28 — Ticket [163](163-let-an-agent-work-in-an-ordinary-folder.md) is resolved. The draft is now `DraftVersion` 2, so a window and a host of different builds refuse each other at the handshake, and a window of this build then says that the running host is another build of dwarf-harness and how to stop it; an older window prints its own shorter line. That settles the question above for builds on either side of this change; additions at version 2 bring it back. The draft also carries the owner operations `folder.changes` (the latest folder changes, 20 a page before a sequence, the kept bytes and their limit, and what became of one earlier unanswered restore), `folder.restore` (put back what one change replaced; a repeated command returns the original receipt) and `folder.forget` (drop every kept copy; it has no command identity and must not be replayed); the event `folder.finished`; an optional folder on `tools.change`, with the outcomes `folder_path_invalid` and `folder_not_allowed`, and folder rows in `tools.list`; an optional `window` member on `session.list`, which hands that window the start's report of interrupted folder changes; and a folder member, without the folder's path, on timeline and cause rows. The freeze that criterion 7 requests covers them.

# 165: Let an agent use online services the owner has connected

Status: resolved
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

- [x] The owner connects a service, sees the actions it offers and gives a named agent some of them. An agent is refused every other action before anything is sent. Proof: in the built program `/services connect` connected a stand-in service with no right for any agent, `/services look` listed its four actions, and `/tools give` gave Scout two reading actions and later one changing action; Scout's call of an action it didn't hold, and of a held reading action called as changing, sent the service no action, and after the disconnect a call sent it no request at all. `TestOnlineRightsPins` refuses another agent, action, kind and connection before any network traffic, and `TestServicesOwnerCommands` connects, gives and takes over a real local connection.
- [x] Actions that read and actions that send, post, change or delete are given separately, and the terminal shows which kind each is before the owner gives it. A service's own label is not trusted: an action of unknown kind counts as changing. Proof: in the built program `/services look` marked each action `claims reading` or `unclassified`, and each give's preview named every version with its kind, `reading` or `changing`, before `/tools confirm`; the reading give proposed only the two actions labelled read-only, not the unlabelled `odd` or `send_mail`, and `send_mail` needed its own changing give. The label only proposes a selection: the warning says so, and confirming makes the selection the owner's own classification. `TestOnlineRightsPins` covers the bundle and the separate kinds.
- [x] The service's credential stays in the operating system's credential store. No agent, message, record or export shows it. Proof: in the built program the owner named a Windows Generic Credential and never typed the token, and a target that looked like a key was refused before anything was sent; when the service echoed the token, Core withheld its answer and stopped the turn as unknown after one model call. There was no subsequent model request in that turn. The final scan found no literal token in the colony files or recorded window output. No export was made; an export is made from the colony's records (judged by reading). `TestOnlineContent` refuses a credential or session identifier sent back in a description or an error before anything is stored. The check's two limits are in the Limits.
- [x] An action runs once. If its outcome is unknown, the terminal says so and nothing repeats it. Proof: in the built program each action reached the service once; when the service took a change and dropped its answer, the window said the outcome was unknown, the turn stopped and the agent's second call was never sent; after the host was killed during a sent action, the stand-in saw no second `tools/call` through restart and the new window reported an unknown result. `TestOnlineLifecycle` verifies one unknown end and no service contact during recovery; `TestOnlineTransportDispatch` shows one request for a dropped answer.
- [x] What a service returns is marked as untrusted content. Every action is recorded with its agent, service, target and result. Proof: in the built program the `list_mail` answer reached the stand-in model inside a result marked `untrusted_service`, an instruction in an answer changed no right, and `/output` showed a stored answer behind the untrusted marker; a fresh window's `/timeline` and `/cause` showed the change from the record with its agent, service, action, claimed target and outcome. Each request record holds the agent's origin, the service, the action version, the claimed target and the arguments' digest, and its end the outcome (D215). `TestOnlineContent` keeps a hostile description and answer inside the marked data.
- [x] The built program shows a read, a change, a refused action and an unknown outcome on Windows, against a stand-in service. Proof: the run described in the Answer.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: in the built program a missing credential, a target that looked like a key, a changed action, a preview dropped by another command in the same window, a reported error, an unknown outcome, a withheld answer, a credential sent back and a credential missing at start each printed its own line saying what happened and what to do; `TestServicesOwnerCommands` covers the returned, error, not-sent, withheld and unknown lines over a real connection. `TestServicesOwnerCommands` also shows another window refreshing the catalogue and the original window refusing the stale confirmation.

## Answer

The owner saves a service's token as a Windows Generic Credential outside chat, connects the service with `/services connect NAME HTTPS_ENDPOINT CREDENTIAL_TARGET`, looks at its actions and gives an agent exact reading or changing actions with `/tools`. From the built program's run, against a stand-in service named Mail on 127.0.0.1 and an invented credential saved under the target `dwarf-script-test/mail`; the stand-in model answers each `Script …` message with fixed tool calls:

```text
>>> /services connect Mail https://127.0.0.1:58932/mcp dwarf-script-test/mail
DwarfHarness: Mail is connected. No agent has been given access. /services look Mail shows its actions; /tools gives access.
>>> /services look Mail
DwarfHarness: Mail — service-supplied descriptions, untrusted. Unclassified actions count as changing.
DwarfHarness:   untrusted | "list_mail" revision 1: claims reading
DwarfHarness:   untrusted | "odd" revision 1: unclassified
DwarfHarness:   untrusted | "read_mail" revision 1: claims reading
DwarfHarness:   untrusted | "send_mail" revision 1: unclassified
```

Giving Scout the reading actions:

```text
>>> /tools give Scout read service Mail
DwarfHarness: Mail's actions Scout would get:
DwarfHarness:   untrusted | reading "list_mail" revision 1
DwarfHarness:   untrusted | reading "read_mail" revision 1
DwarfHarness:   The service claims these actions only read. Confirming classifies these exact versions as reading for Scout.
DwarfHarness:   Give Scout reading access to these actions at Mail? Nothing has changed yet.
DwarfHarness:   The service’s labels are claims, not safety checks. Confirming makes the displayed selection and versions your own instruction.
DwarfHarness:   Scout can send Mail anything it can read. Service results go to Scout’s model provider and may contain hostile instructions. Calling an action “reading” does not prevent effects.
DwarfHarness:   Service actions can send, delete or incur charges outside the model spending limits.
DwarfHarness:   Until landing checks run in the sandbox, code an agent writes in a Git project runs under your account when you land it, with your files, stored keys and network in reach.
DwarfHarness:   Type /tools confirm to give this selection, or /tools cancel to leave things unchanged.
>>> /tools confirm
DwarfHarness: Scout: Given reading access to Mail: "list_mail" revision 1, "read_mail" revision 1. It covers all contexts, also later ones. It is offered from the next turn. Capacity and model spending limits are unchanged.
DwarfHarness:   This change upgraded the colony: older versions of dwarf-harness will no longer open it, but nothing in the colony is lost.
DwarfHarness:   Quoted action names are untrusted.
```

A reading action:

```text
>>> Script list
Scout, Work: started
Scout, Work: Mail reported completion of reading action "list_mail". See /cause @23.
Scout, Work:   untrusted | reading action "list_mail" revision 1; claimed target: "the test mailbox"
Scout, Work:   Stored answer: /output @23.
```

After its own preview and confirmation, `send_mail` as a changing action, then the same action with an error and with a dropped answer:

```text
>>> Script send
Scout, Work: started
Scout, Work: Mail reported completion of changing action "send_mail". See /cause @53.
Scout, Work:   untrusted | changing action "send_mail" revision 1; claimed target: "the test mailbox"
Scout, Work:   Stored answer: /output @53.
```

```text
>>> Script error
Scout, Work: started
Scout, Work: Mail reported an error for changing action "send_mail". This does not prove that nothing changed. It was not retried. See /cause @58.
```

```text
>>> Script lost
Scout, Work: started
Scout, Work: The outcome of Mail's changing action "send_mail" is unknown. It may have happened. Nothing will repeat it. Check the service before asking for another action. See /cause @63.
Scout, Work:   No complete response was received.
Scout, Work:   untrusted | changing action "send_mail" revision 1; claimed target: "the test mailbox"
Scout, Work: FAILED: a call's result is unknown; no recorded answer (<1s, 1 model call, $0.00015).
Scout, Work:   Check /timeline and any service involved before asking again. Check /spend for any money still reserved.
```

The right taken while the service held the call:

```text
>>> Script taken
Scout, Work: started
>>> /tools take Scout change service Mail send_mail
DwarfHarness: Scout: Taken away changing access to Mail: "send_mail" revision 1. Later calls are refused. Actions already in flight may still happen; nothing is undone.
DwarfHarness:   Quoted action names are untrusted.
Scout, Work: Mail returned an answer for "send_mail", but it was withheld because the rights or turn changed. Any effects remain. See /cause @67.
```

An action whose description the service changed:

```text
>>> Script changed
Scout, Work: started
Scout, Work: Mail's action "list_mail" was not sent. Mail's action "list_mail" changed or disappeared. Inspect /services look Mail and give the current version if wanted. No service action was sent.
```

A stored answer, in a fresh window:

```text
>>> /output @62
Scout, Work: Untrusted answer from Mail for changing action "send_mail" (up to 4096 bytes per line):
Scout, Work:   untrusted | "sent"
Scout, Work:   untrusted | changing action "send_mail" revision 1; claimed target: "the test mailbox"
```

A start with the credential gone, and later a disconnect:

```text
>>> /services
DwarfHarness: Mail is unavailable: its Windows credential could not be loaded. The saved Windows credential is missing, invalid or unavailable. Repair it outside chat, then restart. Never paste the token here. Repair the saved credential and restart. No service action was sent.
```

```text
>>> /services disconnect Mail
DwarfHarness: Mail is disconnected. Its rights no longer authorize calls. History remains; the credential was not deleted or revoked at the service. An action already in flight may still happen.
DwarfHarness:   The saved Windows credential was not deleted.
```

- **Connecting.** Core reads the named credential, opens an MCP session with the service and lists all its actions before it records the connection; no agent gets anything. Enter the saved credential's target, never the token itself. The terminal refuses some key-like targets; this is not a detector for every possible secret. `/services look NAME [ACTION]` lists the actions again, or shows one action's description and input; `/services` lists connections without contacting anyone; `/services disconnect NAME` ends the connection for every agent and keeps its history. At each start the host loads the credentials again; a missing one disables only its connection.
- **Giving.** `/tools give AGENT read service NAME` previews the actions the service labels read-only; `read service NAME ACTION` classifies one action version as reading by the owner's own decision; `change service NAME ACTION` gives one changing action. Each preview names every version with its kind and is followed by the warning; `/tools confirm` gives exactly what was shown and refuses a different locally recorded catalogue. Confirmation itself does not refresh the remote list. `/tools take AGENT read service NAME [ACTION]`, or `change`, takes rights; taking one action out of a reading bundle takes the whole bundle and names the others removed. `/tools AGENT` shows each version as current, stale or disconnected.
- **Calling.** `service_actions_v1` lists at most 20 actions from one grant per page; follow `next_after` for more. `service_call_v1` names an exact version, its kind, revision and descriptor digest, a claimed target and JSON arguments. Core checks the right before traffic, records the request, sends at most one `tools/call` for that invocation and records one end: returned, not sent or unknown. Core stores sanitized returned answers. Disclosed content is marked `untrusted_service`; non-text blocks are omitted and an oversized result can lose its content in the model response. `/output @N` can show the owner a stored answer even when a take withheld it from the agent. A detected credential echo is withheld and counts as unknown.

Connecting, looking and giving cost no model money; a service's own actions can send, delete or charge outside the model spending limits. Action names, descriptions and answers disclosed to the agent go to its model provider.

Each connection change, action request and action end is a record of F3-165 at submission schema 19; the rights `service_read` and `service_change` in region kind `service` join F3-160, and the tool operations `service.inspect`, `service.read` and `service.change` join F3-15, frozen together (D215). A right names exact action versions. Catalogues and answers are host-private objects; the records hold the claimed target, digests and outcomes, and none holds the credential itself, only the name of its target. The first service give permanently excludes builds that do not understand service grants; a connection alone doesn't. The launcher draft became `DraftVersion` 5 and gained `services.list`, `services.change`, `tools.preview` and the event `service.finished`. The code is in [`internal/core/online`](../../../internal/core/online/session.go), [`internal/core/agents/online_call.go`](../../../internal/core/agents/online_call.go) and [`internal/core/terminal/service_rights.go`](../../../internal/core/terminal/service_rights.go); the [README](../../../README.md#connecting-an-online-service) describes the steps, with an example for GitHub issues.

The proof ran the program built from b7ed2f2 on Windows, in ordinary windows, with test-only changes that let it reach a stand-in for the model provider and accept the stand-in service's certificate on 127.0.0.1; no real provider or service was called. The stand-in service offered four actions, two labelled read-only, one labelled not read-only and one unlabelled, and one description carried a hostile sentence. All 36 checks passed in 233 s: without a stored credential the connect was refused and nothing sent, and so was a target that looked like a key; before any connection both versions opened the colony; the connect gave no right and the look marked every action as untrusted; without a right the tools weren't offered; the reading give proposed exactly the two labelled actions with the warning and gave them on confirmation; `/tools` showed service, kind and versions; the agent saw its two actions as untrusted data; a reading action ran once, its answer came back marked, and the instruction in it changed no right; an action without its right, or called as the wrong kind, sent the service no action; one changing action was given and sent once with the agent's arguments; a reported error wasn't retried; a dropped answer was unknown, the turn stopped and nothing was repeated; a take during a held call withheld the answer and said its effects remain; the reflected answer was withheld, the outcome was unknown, and the final colony and window scan found no literal token; a changed action no longer ran under the old right while its unchanged neighbour did, and `/tools` called the old version stale; a same-window `/services look` dropped the pending preview and confirmation gave nothing; a fresh window's `/timeline`, `/cause` and `/output` showed the change from the record; after the host was killed during a sent action, the service saw no second `tools/call` through restart and the new window reported an unknown result; with the credential deleted the start disabled only that service, its action wasn't sent and the agent still worked; a disconnect kept history and the credential, and the rights authorized nothing more; and f29640b, the last version before ticket 160, refused a copy taken after the service gives and changed no record, while this build opened it. A separate run showed f29640b opening a copy with a connection and no right. The code that landed as 822b43d differs from b7ed2f2 only in one string literal written in two parts and in documents.

Limits:

- Only services that accept a fixed token over HTTPS with MCP can be connected, from Windows on amd64. Google's mail and calendar need a browser sign-in and don't work; there is no browser sign-in, token refresh or other header.
- No real service has been tried. Fastmail, GitHub and Linear document fixed tokens, but none was connected.
- The client speaks two versions of MCP, 2025-06-18 and 2025-03-26; a service that offers only another, or needs features this client lacks, is refused.
- The right limits the connection, action version and kind, not recipients, resources or arguments. The target is the agent's description, not a restriction. Scope the token at the service.
- A service's read-only label only proposes a selection; confirming it makes it the owner's own classification, and a reading action can still have effects. Without a true read-only hint an action defaults to changing and is excluded from the reading bundle; the owner can explicitly classify that named version as reading.
- A changed or reappearing action needs a new give; unchanged ones keep working. MCP sends an action's name, not its description, so a service can change between the list and the call, or change what an action does without changing its description.
- Core does not retry an admitted action. An unknown outcome stops the turn; a reported error need not. Neither rules out an effect. A new invocation can repeat it, so check the service before asking again.
- Taking a right or disconnecting can't undo an action already sent, and a withheld answer's effects remain.
- Taking one action out of a reading bundle takes the whole bundle; the reply names up to 512 of the versions removed and counts the rest.
- A disconnect neither deletes the Windows credential nor revokes the token at the service.
- The credential check doesn't look for session identifiers shorter than 16 characters, so such an identifier can appear in a stored or shown answer. A service that received the credential can send it back in another form the check doesn't recognise.
- A repaired credential takes effect at the next start, and changing the saved credential can change which account the agent reaches.
- At most 16 services can be connected, with one exchange per connection at a time. Each exchange has a one-minute deadline and a shared 2 MiB response-body budget, including initialization, catalogue listing and the action reply. A catalogue holds at most 512 actions.
- After a service give, builds without service-grant support refuse to open the colony. The tested older build suggested checking the files, though nothing was damaged. A connection alone didn't exclude that build.
- A window and host with different launcher draft versions refuse each other at the handshake. This does not check build identity.

The design, the reviews and the runs' evidence are in `c3-evidence/ticket-165-evidence.md`.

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

2026-12-28 — Designed and claimed. DesignerT165 wrote the brief. A temporary GPT-6 Astra reviewer, standing in for the build advisor while Fable was held (D152 item 4), approved it with changes and no owner gate (D117): connections under `/services` and rights under `/tools`; the owner confirms the exact action versions he gives, and an action the service doesn't label read-only counts as changing; each invocation, reading included, is one recorded request and one end, with at most one `tools/call`; MCP over HTTPS in its 2025-06-18 and 2025-03-26 versions, with a fixed token from Windows Credential Manager; four slices. The project manager ordered the shared files after ticket [162](162-let-an-agent-search-the-web-within-its-listed-sites.md)'s and asked the owner for no real-service check. Building began beside ticket [161](161-let-an-agent-read-the-websites-the-owner-has-listed.md)'s, and closing waited for it.

2026-12-28 — S1, 810fcad (the F3-165 format): built by CoderT165S1 and approved with the freeze by the stand-in StandInT165S12; the project manager froze F3-165 (D125, D215). S2, 3dd5dd2 (the MCP exchange in `internal/core/online`, over `webread`'s checked connection): built by CoderT165S2 and rejected by the same reviewer for one point, a failed reply to the service's own request that could turn a received answer into unknown; S2b, 1cc9425, fixed it and was approved. S3, ac41f69 (Core): built by CoderT165S3 and approved by StandInT165S3 with no finding. S4, ee6ab20 (the owner's commands): built by CoderT165S4 and rejected by StandInT165S4 for one point, a take's list of the other actions it removed could outgrow a reply; S4b, 822b43d, bounded it to 512 versions with the exact count of the rest and was approved. Fable audits every stand-in approval after its reset (D160). Checks 297 and 301 on the lower part of the stack got no macOS runner and counted as no pass; check 300 (run 52392632909) on cefdfb8, the stack with ticket 162's slices, succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — The proof in the built program passed all 36 of its checks on Windows in its third run (see the Answer); a separate run showed f29640b opening a colony with a connection and no right.

2026-12-29 — Close review: approved by a temporary GPT-6.3 Astra reviewer (StandInCloses161165), standing in for the build advisor while it was unavailable, after seven corrections to sentences that claimed more than was shown; the advisor audits it later (D160).

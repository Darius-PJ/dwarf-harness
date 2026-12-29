# 162: Let an agent search the web within its listed sites

Status: ready-for-agent
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 network effect (D82, D206)
Blocked by: 161

## What to build

Let an agent search the web, so that it can find a page and not only read one whose address it knows. The site list of ticket [161](161-let-an-agent-read-the-websites-the-owner-has-listed.md) governs the results: an agent with listed sites finds pages on those, and an agent with all websites allowed searches everything.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- The brief compares the search the configured model providers offer with a separate search service. A choice that needs a new account or key waits for the owner. A provider's own search changes what the paid route sends and prices, which the specification's implementation decision 23 holds to text requests; that choice needs its decision entry before code, and must still let Core mark the results and keep them to the agent's sites.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- No crawling and no stored index.

## Acceptance criteria

- [ ] An agent that holds the search tool receives titles, addresses and short extracts, and can open a result with the web tool.
- [ ] Results come only from sites the agent may read. With a list so narrow that nothing matches, the agent is told so and nothing outside the list is shown.
- [ ] A search that costs money is reserved before it is sent and settled afterwards, under the agent's existing spending limits, and `/spend` shows it.
- [ ] Titles and extracts are marked as untrusted content in the same way as pages.
- [ ] The built program shows a search and the opening of a result on Windows, against a stand-in provider.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 27, 30, 32, 33.
- Implementation decisions: 1, 2, 3, 11, 12, 23.
- Testing decisions: 1, 2, 8, 11, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3
- Core design §§7,11
- Routing design §§8.3,9.4
- Decision log D82/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Ticket [160](160-give-each-agent-its-own-tools-by-name.md) is resolved; this ticket still waits for 161. A right or operation it adds joins F3-160 by addition and is frozen with this ticket under D207's conditions. Its first give closes the colony to builds without it, and the README must say so.

2026-12-28 — Ticket [161](161-let-an-agent-read-the-websites-the-owner-has-listed.md) is resolved, so nothing blocks this ticket. An agent reads a result's page with 161's `web_read_v1`, only on a site it may read, and HTML pages come as plain text.

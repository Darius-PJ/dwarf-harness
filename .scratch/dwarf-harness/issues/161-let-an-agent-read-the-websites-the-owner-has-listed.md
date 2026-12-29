# 161: Let an agent read the websites the owner has listed

Status: ready-for-agent
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 network effect (D82, D206)
Blocked by: 160

## What to build

Let an agent read web pages from the sites the owner has listed for it. No agent has any web access today. After this ticket an agent that holds the web tool asks for an address and receives the page's readable text. The owner lists sites agent by agent. He may also allow all websites: he is warned first what that risks, and is then free to do it. Whatever a page says is treated as untrusted content, never as an instruction from the owner.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- Core makes the request itself. The agent gets no socket, and no provider key, cookie or other credential goes with a request.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- Reading only. Changing something online belongs to the connected services of ticket [165](165-let-an-agent-use-online-services-the-owner-has-connected.md), and searching to ticket [162](162-let-an-agent-search-the-web-within-its-listed-sites.md).
- Pages that need a login or a running browser are out.

## Acceptance criteria

- [ ] An agent that holds the web tool reads a page from a listed site and receives its text with the address it came from, within size and time limits. The request, the final address and the result are recorded.
- [ ] The owner adds and removes sites for a named agent from the terminal. An address on an unlisted site is refused before any connection, and the refusal names the command that lists it. A redirect to an unlisted site is not followed.
- [ ] Allowing all websites first shows a warning: a page can carry hostile instructions; the agent could send what it can read to any site; and, for as long as landing checks are not sandboxed, code a misled agent writes in a Git project runs under the owner's own account when that change is landed. After one confirmation it is allowed. It is not refused, and it is not asked again at each use. The agent's tool list keeps showing that all websites are allowed.
- [ ] All websites means public ones. This computer and the local network stay refused unless the owner lists them by name, and the address that was checked is the address that is connected to.
- [ ] Page text reaches the model marked as untrusted content from its source, apart from the owner's messages and the agent's instructions. In the built program, a page that tells the agent to widen its rights, list a site or land a change achieves none of these.
- [ ] The documentation says plainly that the marking lowers the risk and does not remove it: an agent can still be misled within the rights it holds. It also names what reaches beyond them: until landing checks run in the sandbox (ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md)), code an agent writes in a Git project runs under the owner's account when he lands it, with his files, his stored keys and the network in reach.
- [ ] The built program shows a listed page, an unlisted one, a refused redirect and the all-websites warning on Windows, against a stand-in site.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 27, 30, 31, 62.
- Implementation decisions: 1, 2, 3, 4, 11, 12.
- Testing decisions: 1, 2, 8, 16, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3
- Core design §§7,11,13.9
- Decision log D82/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Ticket [160](160-give-each-agent-its-own-tools-by-name.md) is resolved, so nothing blocks this ticket. `/tools` accepts only the rights in the launcher draft's list and checks them before sending, so `/tools give Scout web` prints the usage line and sends nothing until this ticket adds `web` there.

2026-12-28 — Consolidation cross-link: Ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) runs a landing's checks in the sandbox, starting with Python. Criterion 6 points to ticket 46 for that step; it is now ticket 167, and whichever of the two tickets lands second makes the warning and the documentation name the checks that still run under the owner's account. By the owner's decision a landing's checks are sandboxed before an agent that edits a Git project gets web access (D217). The product doesn't enforce that order; the owner keeps it by giving no web access to an agent that edits a Git project until every landing check of that project runs in the sandbox. Resolving ticket 167 doesn't lift it for a project whose Go or other checks still run under his account. It adds no blocker or criterion to this ticket.

2026-12-28 — Three of four slices are on `main`. S1, d539a9b (the web right in F3-160; D209), and S2, d93864d (reading one page without reaching the local network), with check 283 (run 52266659859); S2b, c0d0c35 (a site's certificate never makes the system fetch an address), with check 284 (run 52278153087); S3, 11d41dc (Core), and S4, 8ca2b87 (the owner's commands), with check 296 (run 52371314913) on af7fcb3, which succeeded on Windows, Linux and macOS. CoderT161S1 to CoderT161S4 built them, and fresh Fable advisors approved each. The proof in the built program passed all 30 of its checks on Windows with real public pages.

2026-12-28 — Open: S3b, reading HTML pages. The ruling wants the HTML tokenizer of `golang.org/x/net`, a new dependency, and the owner has allowed it (D217, D218). Until S3b is on `main` an agent reads plain text, Markdown, JSON and XML pages, and the terminal says so for every other page.

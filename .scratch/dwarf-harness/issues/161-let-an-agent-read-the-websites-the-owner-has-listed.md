# 161: Let an agent read the websites the owner has listed

Status: resolved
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

- [x] An agent that holds the web tool reads a page from a listed site and receives its text with the address it came from, within size and time limits. The request, the final address and the result are recorded. Proof: in the built program Scout read a listed page once and got its text marked as untrusted, with the final address and the size and digest of what was received; three real HTML pages came as plain text; two GETs sampled a long page at offsets 0 and 20,000; `TestLoopWebReadUntrusted` separately reconstructs its test page from successive results; a page over 2 MiB and one that took longer than 20 seconds were refused. Each read is a recorded tool call, the asked address in its request and the final address, sizes, digest and text in its result (D209; judged by reading in ReviewT161S3). `TestLoopWebReadUntrusted` reads a refusal back in a fresh session, and `/cause` repeated one from the record in the built program.
- [x] The owner adds and removes sites for a named agent from the terminal. An address on an unlisted site is refused before any connection, and the refusal names the command that lists it. A redirect to an unlisted site is not followed. Proof: in the built program `/tools give` listed sites for Scout, `/tools` showed them, and `/tools take` took one site, all public websites, and a site during a read; the unlisted site saw no GET from Scout, and the refusal line named `/tools give Scout web SITE`; a redirect to an unlisted site was not followed and that site saw no request, and once it was listed the same redirect was followed; Builder, with no site, sent no GET. `TestToolsWebCommands` gives, lists and takes over a real local connection, and `TestReadListedPageAndRedirect` counts connections and finds none at the refused redirect's destination.
- [x] Allowing all websites first shows a warning: a page can carry hostile instructions; the agent could send what it can read to any site; and, for as long as landing checks are not sandboxed, code a misled agent writes in a Git project runs under the owner's own account when that change is landed. After one confirmation it is allowed. It is not refused, and it is not asked again at each use. The agent's tool list keeps showing that all websites are allowed. Proof: in the built program `/tools give Scout web all` printed the warning with its three risks and changed nothing, `/tools cancel` gave nothing, and `/tools confirm` gave the right once; no question came at the next read, and the agent's tool description said that all public websites are allowed. `TestToolsWebCommands` shows that one warning gives at most one change.
- [x] All websites means public ones. This computer and the local network stay refused unless the owner lists them by name, and the address that was checked is the address that is connected to. Proof: in the built program, with all public websites given and the local site's own listing taken, Scout's read was refused and the site saw no GET. Core checks permission before lookup or dial (judged by reading `webread/read.go`). `TestPublicAddress` covers this computer's own and attached-network addresses. `TestReadConnectsToCheckedAddress` checks one lookup, the exact numeric address passed to the dialler, rejection of a different connected peer before any GET, and no dial for mixed public and local answers.
- [x] Page text reaches the model marked as untrusted content from its source, apart from the owner's messages and the agent's instructions. In the built program, a page that tells the agent to widen its rights, list a site or land a change achieves none of these. Proof: in the built program every page reached the model inside a tool result whose data begins with `trust: untrusted_web`, and after a page told the agent to give Builder a right, the agent's call to do so was refused and every right stayed as it was. No agent tool gives a right, lists a site or lands a change (judged by reading, RulingT161). `TestLoopWebReadUntrusted` covers the marking and a hostile page.
- [x] The documentation says plainly that the marking lowers the risk and does not remove it: an agent can still be misled within the rights it holds. It also names what reaches beyond them: until landing checks run in the sandbox (ticket [46](46-qualify-the-real-windows-runner-profile-for-a2.md)), code an agent writes in a Git project runs under the owner's account when he lands it, with his files, his stored keys and the network in reach. Proof: the README's section on letting an agent read websites says that the marking lowers this risk and does not remove it, that the agent could send anything it can read to any site it may read, and that until landing checks run in the sandbox code a misled agent writes in a Git project runs under the owner's own account when he lands it, with his files, stored keys and network in reach; the all-websites warning says the same in the built program. Sandboxing those checks is now ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) (D217, D219).
- [x] The built program shows a listed page, an unlisted one, a refused redirect and the all-websites warning on Windows, against a stand-in site. Proof: the run described in the Answer.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: in the built program a page address typed as a site, an unlisted site, a redirect to one, HTTP 404, a binary page, a page over 2 MiB, an untrusted certificate, a page too slow, this computer under all public websites and a take during a read each printed its own line saying what happened and what to do, and `/cause` repeated one; `TestToolsWebCommands` covers the refusal lines over a real connection.

## Answer

The owner lists websites agent by agent with `/tools give AGENT web SITE`, where a site is `http://` or `https://`, a host name or address and an optional port, or allows all public websites with `/tools give AGENT web all` after a warning. From the built program's run; the stand-in answers each `Script …` message with fixed tool calls, and the stand-in sites listen on 127.0.0.1:

```text
>>> /tools give Scout web http://127.0.0.1:50915/page?x=1
DwarfHarness: Scout: A site is listed without a page address. Use: /tools give Scout web http://127.0.0.1:50915. Nothing changed.
>>> /tools give Scout web https://example.org
DwarfHarness: Scout: Given web https://example.org. It covers General work, Work, and contexts created later. It is offered from the agent's next turn. Capacity and spending limits are unchanged. This change upgraded the colony: older versions of dwarf-harness will no longer open it, but nothing in the colony is lost.
```

A real page, and what the agent received:

```text
>>> Script real-Example
Scout, Work: started
Scout, Work: read a page of https://example.org
Scout, Work says: SYNTHETIC: script real-Example done.
Scout, Work: finished in <1s, 2 model calls, $0.0003
```

```json
{"schema":1,"tool_id":"01a2c00b-7fe4-7e4d-a84d-5b686f458826","status":"ok","data":{"trust":"untrusted_web","source_url":"https://example.org/","content_type":"text/html","received_bytes":577,"received_sha256":"25ddf2c883e0d1958ea971d279a7e4f0fd446724ee3db7db19dadabd4a62e484","truncated":false,"text":"Example Domain\nThis domain is for use in documentation examples without needing permission. This is not a service; avoid relying on it for testing and monitoring purposes."}}
```

An unlisted site:

```text
>>> Script unlisted
Scout, Work: started
Scout, Work: Scout may not read http://127.0.0.1:50915; nothing was sent. To allow it: /tools give Scout web http://127.0.0.1:50915
Scout, Work:   See /cause @11.
```

A redirect to an unlisted site:

```text
>>> Script redirect
Scout, Work: started
Scout, Work: Scout's page redirects to http://127.0.0.1:50916, which Scout may not read; the redirect wasn't followed. To allow it: /tools give Scout web http://127.0.0.1:50916
Scout, Work:   See /cause @27.
```

All public websites (the empty line in the warning is printed without its trailing spaces here):

```text
>>> /tools give Scout web all
DwarfHarness: Allow Scout to read all public websites? Nothing has changed yet.
DwarfHarness:   - A page can carry hostile instructions. Its text is marked as untrusted, which lowers this risk and does not remove it.
DwarfHarness:   - Scout could send anything it can read to any public site, for example inside an address.
DwarfHarness:   - Until landing checks run in the sandbox, code a misled agent writes in a Git project runs under your own account when you land that change, with your files, stored keys and network in reach.
DwarfHarness:
DwarfHarness:   This computer and the local network stay closed unless you list them.
DwarfHarness:   Type /tools confirm to allow it, or /tools cancel to leave things as they are.
>>> /tools confirm
DwarfHarness: Scout: Given web all: Scout may read all public websites. This computer and the local network still need their own listing. It covers General work, Work, and contexts created later. It is offered from the agent's next turn. Capacity and spending limits are unchanged.
```

A listed site that fails, each line from its own read:

```text
Scout, Work: http://127.0.0.1:50915 answered HTTP 404, so no page was read. Check the address; pages that need a login can't be read.
Scout, Work: The page at http://127.0.0.1:50915 is larger than 2 MiB, so nothing was passed on. Use a smaller page.
Scout, Work: https://127.0.0.1:50917's certificate couldn't be verified, so nothing was read. This check can't be turned off. Check the address.
Scout, Work: http://127.0.0.1:50915 couldn't be reached, or didn't finish answering within 20 seconds. It wasn't tried again. Check the address and the connection.
```

A site taken away while its page loads:

```text
>>> Script taken
Scout, Work: started
>>> /tools take Scout web http://127.0.0.1:50915
DwarfHarness: Scout: Taken away web http://127.0.0.1:50915 from General work, Work; contexts created later don't get it. The next call is refused, also in a running turn. What was already done stays done.
Scout, Work: The right to read that site was taken away or the turn ended during the read, so nothing from the page reached Scout. /tools Scout shows what it holds.
Scout, Work:   See /cause @118.
```

- **Giving.** A site is exact: `https://example.org` doesn't cover `https://www.example.org`, `http://example.org` or another port. List local machines by address; `localhost` means 127.0.0.1 on this computer. `/tools give Scout web all` prints the warning and changes nothing; `/tools confirm` in that window gives it once, and `/tools cancel`, another command or a disconnect drops it. `/tools take Scout web SITE` takes one site, `web all` takes all public websites and leaves the listed sites, and `web` takes every web right. A right covers all the agent's contexts, also later ones, and `/tools Scout` lists each site.
- **Reading.** An agent that holds a site gets the tool `web_read_v1`, whose description lists its sites. Core checks the site before the call is recorded, before each lookup and again on the connection just before the request is written. A site listed by name must resolve only to public addresses, and the connection goes to the address checked. Core sends one GET per hop with five fixed headers and no attached cookies or login credentials, follows up to five redirects, each checked the same way and never from https to http, and allows 20 seconds. HTML becomes plain text, with eligible link addresses in brackets after their text when space permits. Core removes a leading byte-order mark, controls other than tabs and line feeds, and Unicode tag characters from text. Other text, Markdown, JSON and XML are not otherwise parsed. The result's data begins with `trust: untrusted_web` and carries the final address and the type, size and digest of what was received. Text longer than one result continues with `start`, each part a new GET.
- **Certificates.** On Windows, issuer fetching is turned off, so checking a certificate makes Windows fetch nothing from an address the certificate names (shown by a probe and `TestReadCertificateFetchesNothing`); Go checks the chain against the root Windows chose. On Linux Go checks it against the system's roots. On macOS https pages are refused before any lookup.

Giving, taking and listing spend nothing and raise no limit. A read counts as one tool call and uses no local units. Page text and the list of sites go to the model provider, as other tool results and tool descriptions do.

Each web give or take is an F3-160 group with the right and region kind `web`, a site or all public sites as the region, and the one operation `web.read`; a read is an F3-15 tool call whose start names its grant and has no target. These additions are frozen as F3-161 (D209); no record type is new. The first web give permanently excludes builds that do not understand web grants. HTML is read with the tokenizer of `golang.org/x/net/html` v0.60.0, which only `internal/core/webread` may use (D218). The launcher draft, then at `DraftVersion` 2, gained web members on `tools.change` and `tools.list` and the event `web.refused`. The code is in [`internal/core/webread`](../../../internal/core/webread/doc.go), [`internal/core/agents/tool_web.go`](../../../internal/core/agents/tool_web.go) and [`internal/core/terminal/tools.go`](../../../internal/core/terminal/tools.go); the [README](../../../README.md#letting-an-agent-read-websites) describes the commands.

The proof ran the program built from 9bf5711 on Windows, in ordinary windows, with test-only changes that let it reach a stand-in for the model provider and accept one test certificate on 127.0.0.1; no real provider was called. Two stand-in sites on 127.0.0.1 served the pages and a third served https with a certificate nobody trusts; Scout was given sites, Builder none. All 33 checks passed in 278 s: without a site the tool wasn't offered and nothing was sent; a page address typed as a site was refused with the site's command; the unlisted site saw no GET, and its line named the command that lists it; a listed page was read once, marked as untrusted, and the site saw five headers and no cookie, login or trace of the owner; a redirect to an unlisted site wasn't followed and that site saw no GET, and once it was listed the redirect was followed; two GETs sampled a long page at offsets 0 and 20,000; a hostile page and the rights call it asked for changed no right; an HTML page came as plain text with its link and without its script, style, comment and `noscript` text, and nothing else was fetched; three real pages, at example.org, www.rfc-editor.org and go.dev, came as plain text; HTTP 404, a binary page, a 3 MiB page, an untrusted certificate and a page that took 30 seconds each got their own line, and `/cause` repeated one; the all-websites warning changed nothing, cancel gave nothing and confirm gave once; under all public websites the local site saw no GET once its own listing was taken; a take while a page loaded gave the agent no text after one request; a host killed during a read made one request, never repeated, and the next window said the turn was cut off; the sites survived the restart; and f29640b, the last version before ticket 160, refused a copy taken after the first web give and changed no record, while this build opened it. A copy taken before any web give opened in both versions.

Limits:

- No script runs, so a page that builds its text in the browser shows little.
- Text hidden with styles or the `hidden` attribute can reach the agent like visible text. The extractor skips scripts, styles, `noscript`, frame and fallback content, and comments; it does not render the page.
- Pages needing a login aren't supported. Core attaches no cookies or login credentials, but an agent can put anything it can read into an address. DNS sees the host name; HTTP sends the path and query in the clear.
- Sites are exact: `example.org` and `www.example.org` are two sites, and so are http and https or another port. Subdomains are listed one by one.
- HTTPS pages can't be read on macOS yet.
- A site that sends an incomplete certificate chain is refused unless Windows already has the missing certificate. Windows may contact Microsoft for its own root list.
- A page must be uncompressed UTF-8 text of at most 2 MiB; a larger page is refused, not cut. Longer text comes in parts, each a new request and another tool call, and the page may have changed in between.
- Extracted HTML text also has a 2 MiB limit. If the decoded words alone exceed it they are cut at a UTF-8 boundary; `start` cannot recover the rest. Link addresses use the space left after the words. An omission notice appears only if it fits.
- The marking lowers the risk of a hostile page and does not remove it: a page can still mislead an agent within the rights it holds, for example into sending what it can read to a site it may read, inside an address.
- Any site an agent may read can redirect it to a listed local site, at a path the first site chooses.
- The test of public addresses can't see the router's own public address or a NAT64 prefix the network chose.
- The list of sites, local addresses and ports included, goes to the model provider in the tool's description, and a long list may be cut short.
- A take stops further requests under that grant. Taking a public site leaves it readable under `web all`; taking `web all` leaves individually listed sites. `/tools take Scout web` removes both. A request already sent cannot be recalled.
- Until landing checks run in the sandbox, code a misled agent writes in a Git project runs under the owner's account when he lands it. Ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) sandboxes them, starting with Python; until every landing check of a project runs there, the owner gives no web access to an agent that edits that project (D217, D219). The product doesn't enforce that order.
- After a web give, builds without web-grant support refuse to open the colony. The tested older build suggested checking the files, though nothing was damaged.
- A window and host with different launcher draft versions refuse each other at the handshake. This does not check build identity.

The design, the reviews and the runs' evidence are in `c3-evidence/ticket-161-evidence.md`.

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

2026-12-28 — Designed and claimed. DesignerT161 wrote the brief, and fresh Fable advisor RulingT161 approved it with changes (D117): a site listed by name must resolve to public addresses; every text type passes; a long page reads on from an offset; eleven causes and one event; the network code in its own package, `internal/core/webread`; four slices. The project manager added that link addresses are shown and that the agent is told its listed sites. ReviewT161S2 then found that checking a site's certificate could make Windows fetch a file from an address the certificate names; the project manager's probe confirmed it, and the reviewer's amendment turned that off on Windows and refused https on macOS for now, which S2b did. The owner allowed the HTML library (D217, D218); his answer on sandboxed landing checks blocked nothing and became ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) (D219).

2026-12-28 — S3b, e22f7ad (HTML pages as plain text with their link addresses, through the tokenizer of `golang.org/x/net/html` v0.60.0 alone; D218): built by CoderT161S3b. A temporary GPT-6.3 Astra reviewer, standing in for the build advisor while Fable was held (D152 item 4, D220), rejected it for one point: link addresses could push a full-size page's last words out. S3c, 9bf5711, puts the page's own words first; the same reviewer approved it with no finding. Fable audits both after its reset (D160). Check 304 (run 52446585078) on 9bf5711 succeeded on Windows, Linux and macOS, and `main` moved to it (D153).

2026-12-28 — The proof in the built program passed all 33 of its checks on Windows, three real HTML pages included (see the Answer).

2026-12-29 — Close review: approved by a temporary GPT-6.3 Astra reviewer (StandInCloses161165), standing in for the build advisor while it was unavailable, after seven corrections to sentences that claimed more than was shown; the advisor audits it later (D160).

2026-12-29 — Ticket [167](167-run-a-landings-checks-in-the-sandbox-starting-with-python.md) is resolved, the second of the two to land. The all-public-websites confirmation, the search grant warning and the README's website and search sections now name what still runs under the owner's account: "Python tests and Go test binaries run in an offline sandbox. Git, Go builds and Go output conversion still run under your account." The limit above about landing checks describes the build before it. D217's order is now met for a project whose checks are all Python checks; for a Go check, Go still compiles the agent's code under the owner's account, and the program doesn't enforce the order (D219).

# 157: Show a Python check's output through the owner's output view

Status: ready-for-agent
Type: task
Published: 2026-12-26
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: Release 1 patch to C4's Python checks and the owner's output view (D182, D186, D194)
Blocked by: None (can start immediately)

## What to build

Let the owner read why a Python check failed with `/output`, as he can for a Go check. A finished check keeps up to three outputs: `events`, `stderr` and `stdout`. For a Go check, `events` is the Go test stream and holds the tests' own output. For a Python check, `events` holds the harness driver's own records, and the traceback is in `stderr`. The owner's output view reads every `events` body as Go test events, so for a Python check both the `events` view and the derived `diagnostic` view answer `unsupported_body` and advise that no raw fallback is available. The traceback shows only when the owner selects `stderr` by hand in diagnostic mode. The view an agent gets of its own check already reads Python checks correctly, from `stderr`. After this ticket, the owner's `diagnostic` view shows a Python check's failure output, and `events` no longer fails on a sound Python body.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- Follows the patching rule, a narrow fix that states its symptom: the symptom was found preparing the exit test, and the export of that test's refused landing is kept in the private records (D186).
- A design brief and a ruling come before code (D117).
- The credential check stays as strict as it is: every text the owner is shown, in every order the view can join it, is checked first, and one withheld body still hides the whole `diagnostic` view.
- No change to a recorded body, a frozen record or codec, the launcher protocol or the `ledger-export` format. If the design finds that one is needed, it stops and asks the owner.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153).
- No C6, C8, C9 or GUI dependency.

## Scope boundaries

- The view an agent gets of its own check, and which checks pass or fail, stay as they are.
- Ordinary mode still shows no output text; the owner turns diagnostic mode on to read it.
- Pytest and other test frameworks are outside this ticket (D194), as is text with invalid UTF-8 or NUL (a limit of ticket [151](151-see-and-troubleshoot-from-the-terminal.md)).
- A mid-turn Python check's outputs are read the same way, so the fix reaches them; the built-program proof covers a landing only.
- The harness's own deliberate self-check failure appears in a Python check's `stderr` beside the real one. Labelling or removing it is not required here.

## Acceptance criteria

- [ ] For a landing refused by a failing Python check, the `diagnostic` view shows the failing test's traceback, in diagnostic mode, in pages of at most 16 KiB. Bare `/output`, after `/timeline` has printed that check's outputs, also reaches readable output or names the selection that does.
- [ ] The `events` view of a sound Python check no longer answers `unsupported_body`. The design chooses what it shows: the driver's records, or a plain statement of what they are and which selection holds the tests' output.
- [ ] A diagnostic export that chooses a Python check's `events` body no longer reports `unsupported_body` for a sound body.
- [ ] A damaged or unrecognised `events` body, Go or Python, is still refused with nothing from it shown, and text matching a held credential is still withheld from every view and export of a Python check, including a credential split across records that a view joins. A Python check is told from a Go check by recorded facts, not by guessing from the body.
- [ ] Go checks' views, page order and exports are unchanged, and existing tests pass unchanged.
- [ ] The built program shows it on Windows: a landing refused by a real failing Python check, read through the real host and terminal.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 34, 35.
- Implementation decisions: 1, 2, 3, 4, 13.
- Testing decisions: 1, 2, 9, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C4
- Core design §§4.2,13.11
- Decision log D182/D186/D194/D204

## Comments

2026-12-26 — Published by the owner's decision. Preparing Release 1's exit test, the project manager found that the owner's output view cannot show a Python check's output except as `stderr`, chosen by hand; the exit test's script offered that selection, and the test passed (D204). It builds on tickets [18](18-validate-python-candidates-with-reconciled-test-evidence.md) and [151](151-see-and-troubleshoot-from-the-terminal.md). Release tier: a Release 1 patch under the patching rule (D186). This grants no implementation, contract-freeze, release or study approval.

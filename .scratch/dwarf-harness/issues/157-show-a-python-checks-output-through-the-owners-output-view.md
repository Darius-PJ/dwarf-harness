# 157: Show a Python check's output through the owner's output view

Status: resolved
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

- [x] For a landing refused by a failing Python check, the `diagnostic` view shows the failing test's traceback, in diagnostic mode, in pages of at most 16 KiB. Bare `/output`, after `/timeline` has printed that check's outputs, also reaches readable output or names the selection that does. Proof: in the built program, after `/timeline` and `/diagnostic on`, bare `/output` shows the failing test's traceback; `TestPythonDiagnosticPages` pages a `stderr` longer than 16 KiB within the limit and without splitting a character.
- [x] The `events` view of a sound Python check no longer answers `unsupported_body`. The design chooses what it shows: the driver's records, or a plain statement of what they are and which selection holds the tests' output. Proof: the design chose the driver's records as recorded; `TestPythonOutput` and the built program show them.
- [x] A diagnostic export that chooses a Python check's `events` body no longer reports `unsupported_body` for a sound body. Proof: `TestExportPythonEvents`, and the built program's export, whose body matches the recorded digest.
- [x] A damaged or unrecognised `events` body, Go or Python, is still refused with nothing from it shown, and text matching a held credential is still withheld from every view and export of a Python check, including a credential split across records that a view joins. A Python check is told from a Go check by recorded facts, not by guessing from the body. Proof: `TestPythonOutput` refuses a damaged record in both views and, when a credential match is in `events`, withholds the whole `diagnostic` view and names `events`; `TestPythonDiagnosticPages` checks that the credential check receives exactly the `events` text shown, and that Python records under a Go check's recorded template are refused. No Python view joins text decoded from two records, and the export runs the same two checks.
- [x] Go checks' views, page order and exports are unchanged, and existing tests pass unchanged. Proof: the Go branches keep their statements, and every existing test keeps its inputs and assertions and passes in check 264.
- [x] The built program shows it on Windows: a landing refused by a real failing Python check, read through the real host and terminal. Proof: the paired run described in the Answer.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: it introduces none; a refused body keeps its existing availability code and advice.

## Answer

The owner can now read why a Python check failed with `/output`, as for a Go check. The change is in [`internal/core/validation`](../../../internal/core/validation/doc.go)'s output pager and event check, which the terminal's output view and the export both use.

- A finished check is recognised as Python by a fact its own record already holds, the digest of its self-check template. Every other check takes the Go path, which is unchanged. A wrong match can only refuse a body, never show unchecked text.
- The `diagnostic` view of a Python check is its `stderr` in stream order, where the test driver sends every traceback and everything a test prints. Its `events` view shows the driver's records as recorded, and a diagnostic export includes them.
- Everything shown still passes the credential check whole first. A withheld, missing or damaged `events` still hides the whole `diagnostic` view, as for Go. Checks an agent runs during a turn read the same way.

The proof ran the program before and after this ticket through the same steps: a real host and terminal on Windows, a disposable repository, and a landing refused by a failing Python check. Each build differed from an ordinary build of its commit only in trusting a loopback stand-in for the provider, which the run's provider profile named; no state was planted. Before, bare `/output`, `events`, the export and the owner's `diagnostic` view of a check an agent ran during a turn all answered `unsupported_body`. After, all four show their output, and ordinary mode still withholds it.

Limits:

- A refused Python `events` also hides `diagnostic`, though `stderr` chosen by hand still shows. The advice printed with `unsupported_body` still says that no raw fallback is available; ticket [158](158-show-names-and-plain-messages-in-the-terminal-and-keep-ids-one-command-away.md) rewrites the terminal's messages.
- The harness's deliberate self-check failure appears in a Python check's `stderr` whenever its tests ran, a passed check's included, after any real failures and unlabelled. In the proof, the `stderr` of a check an agent ran during a turn also began with the interpreter's own warning that it could not find its real location; that check passed. On Windows each line of a traceback ends with a visible `\r`, as `stderr` chosen by hand showed before.
- A later version of the Python self-check template must keep recognising this one, or older results become unreadable again.
- The `diagnostic` row's byte count covers `events` and `stderr`, though only `stderr` is shown.

The design, the reviews and the run's evidence are in `c4-evidence/ticket-157-evidence.md`.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 34, 35.
- Implementation decisions: 1, 2, 3, 4, 13.
- Testing decisions: 1, 2, 9, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C4
- Core design §§4.2,13.4
- Decision log D182/D186/D194/D204

## Comments

2026-12-26 — Published by the owner's decision. Preparing Release 1's exit test, the project manager found that the owner's output view cannot show a Python check's output except as `stderr`, chosen by hand; the exit test's script offered that selection, and the test passed (D204). It builds on tickets [18](18-validate-python-candidates-with-reconciled-test-evidence.md) and [151](151-see-and-troubleshoot-from-the-terminal.md). Release tier: a Release 1 patch under the patching rule (D186). This grants no implementation, contract-freeze, release or study approval.

2026-12-26 — Designed and claimed. The project manager wrote a short brief, and fresh Fable advisor RulingT157 accepted it with four changes and no owner gate (D117). The main change makes the event check decode every Python record whatever view is asked for, so that a damaged one always hides the `diagnostic` view.

2026-12-26 — S1, d1a70ab: CoderT157S1 (GPT-6.3 Astra) built the whole change in one slice, with three tests that failed on the base. Fresh Fable advisor ReviewT157S1 approved it with no blocking finding, and check 264 (run 52007635949) succeeded on Windows, Linux and macOS at attempt 1. `main` moved to it on 2026-12-26 (D153).

2026-12-26 — Closed with the seven criteria's evidence above. The close review (fresh Fable 5.2, D160, at D181's standard) approved these close documents with no blocking finding and eleven wording notes, all applied: every named test exists at d1a70ab and proves its claim, the built-program proof's figures match its raw output and meet the ruling's conditions, and the Limits hold every known issue a user would meet. It ran nothing and did not judge check 264.

# 05: Create private scratch and capture exact eligible trees

Status: resolved
Type: task
Published: 2026-10-06
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C2
Blocked by: 03

## What to build

Register isolated scratch, pin normalization and exclusion inputs, and capture host-observed immutable content or immediately refuse busy/unsupported work without a queued snapshot.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until every C4 end-to-end, adversarial and declared-workload gate passes. Later containment, per-kind release and study approvals remain independent gates.

- C0 completed; relevant owner-frozen consumed ledger/producer families before implementation.
- Explicit integrated D52 boundary approval; no inferred approval from ticket publication.
- Testing-only harness workloads until whole C4; any A2 claim additionally needs actual per-profile C10 qualification.

## Acceptance criteria

- [x] Canonical main is never checked out; scratch belongs to one bound context/workspace and cleanup cannot discard unrepresented edits.
- [x] Capture full Git-canonical eligible contents against the trusted baseline: tracked edits/deletions stay included, new files use captured scratch ignores and pinned reviewed host exclusions.
- [x] Reserve before capture; contention returns immediate busy without snapshot/wait/retry/writer interruption; missing validator is unavailable.
- [x] Refuse unsupported conversions/filters, special files, collisions, lossy normalization and cap exhaustion; later scratch/index/config edits cannot alter captured bytes.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 7, 8, 9, 11.
- Implementation decisions: 1, 2, 3, 4, 7.
- Testing decisions: 1, 2, 9, 18, 20.

Canonical sections: Core roadmap C2; its cited controlling Core design and latest decision amendments.

## Answer

Ticket 05's share of C2 is built, reviewed and on `main`, and C2 stays In progress. Core's package `internal/core/workspace` registers a Git workspace when the owner approves its capture inputs: its Git version and object format, seven Git settings such as `core.autocrlf`, and his local and global ignore and attribute files, which Core pins as bodies and only he can update. `main` is never checked out. Each bound context gets one private scratch per workspace, a linked worktree on its own branch cut from `main`, and no scratch's name is reused. A capture is reserved first and answers busy at once, with no snapshot, wait, retry or interrupted writer, when its scratch or the capture-byte budget is taken. It reads every eligible file, has Git build the tree under the pinned inputs and checks that tree against the bytes it read; it refuses unsupported file kinds, filters and conversions, path collisions, lossy normalization and exhausted caps, and a sealed tree cannot change afterwards. Closing a scratch first observes it and refuses while any edit is unrepresented; the removal never follows a junction or symlink and is retried until it completes. A promotion request answers unavailable, because C2 has no validator, and records nothing. The service writes the four F2-05 records the owner froze (D115), checks their rules when it appends and when it opens a log, and, each time it opens, removes what a crash left behind, keeping any branch whose base it cannot prove. B23 records the Git, scratch and capture mechanics and B24 the service and its records, both from the design the owner approved as ruled at OG-A; Core Appendix A.11 records the capture costs. All of this is verified on Windows; the Linux and macOS rows first run in C3's CI. Tickets 06–09 add the four-checkpoint queue, request deduplication and the merge train, temporary scratches, finalization and recovery, and policy activation; accepted promotion waits for C4.

## Comments

2026-10-06 — The owner approved publishing the 86 tickets in the breakdown review. This adopts the decomposition for local publication only; it does not grant any separate implementation, contract-freeze, release or study approval.

2026-10-12 — Claimed for the staged build by the project manager, on the owner's instruction of 2026-10-12 to take the next tickets once this was adjusted, each pausing for his approval before work moved on. The owner answered the D52 approval request the same day; the decision entry recording it lands in its own commit. A runner maps the requirements and a designer drafts the brief. C2's F2 event families are proposed and frozen by the owner before C2 producer implementation, and no code starts before the owner approves the design.

2026-10-12 — The owner's D52 approval is recorded. The approval request (question tool) pointed to the packet at `.scratch/dwarf-harness/c2-evidence/d52-c2-approval-packet.md`, and he approved it. D112 approves the C2 promotion boundary, Core roadmap C2 and Core design §§13.2–13.3 at 9bbfd8a, with only the owner reviewing and approving a workspace's pinned exclusions. C2 is Ready, and this ticket's D52 start gate is met. C2's F2 event families must still be frozen by the owner under D40 before C2's producer implementation.

2026-10-12 — The owner answered both design gates. At OG-A, the approval of the design before any code, he approved it as ruled; at OG-B, how C2's F2 event families are frozen, he chose freezing in parts. F2 is frozen in parts, ticket by ticket, each part before the code that writes it; this ticket's record-free slice S1 may reach `main` after review and before any F2 freeze. Core design line 844 and `ROADMAP-CORE.md` line 220 are clarified to "before C2 producer implementation" in a separate documents commit with a decision entry. The brief and the advisor's ruling are at `.scratch/dwarf-harness/c2-evidence/` (this commit); the ruling wins where they differ. S1 is built on branch `build/05-workspace`. Ticket 05's four `workspace.*` record types reach `main` only with the owner's F2-05 freeze, a later question.

2026-10-12 — OG5, the freeze request for F2-05, was sent as one question-tool request pointing to the packet at `.scratch/dwarf-harness/c2-evidence/f2-05-freeze-packet.md`. It asks the owner to freeze this ticket's four `workspace.*` record types at version 1, by addition to `ledger-format`, at commit d4e3032 on branch `build/05-f2`: S2 (31103d8) and the fix-up that the build advisor's review asked for. The packet's results, `go doc` excerpt and digests were taken at d4e3032; the golden's SHA-256 is 843663a168e472adf4656fdba4ffa6db770e588feec0020bb10e20bf14def437. S2 stays off `main`, and S3 waits, until the owner answers and his decision entry is recorded (D113).

2026-10-12 — In OG5 the owner approved the freeze as presented. D115 freezes F2-05, this ticket's four `workspace.*` record types, by addition to `ledger-format` version 1, at d4e3032. S2 reached `main` as bce48a0, whose `contract/ledger` is byte-identical to d4e3032's, with the documents commit that records the freeze and drops the "proposed" wording. Two lines inside D112's approved range change: `ROADMAP-CORE.md` C2's proposed scratch lifecycle events record the adoption, and C2's status line records the freeze; neither changes a mechanism. S3, the workspace service that writes these records, may start.

2026-10-12 — S1, this ticket's record-free slice, reached `main` as S1a 9e8fd48 and S1b e40ffcb, with the documents commit that records it. It is the package `internal/core/workspace`: the Git runner, the owner's pinned capture inputs, private scratch worktrees and their removal, exact capture, reservations and the capture-cost harness. The build advisor reviewed S1a at 2d427a3 and S1b at f2942bd, each on evidence collected in a separate worktree of its commit. B23 records the design as the owner approved it at OG-A and as built, with the build advisor's later rulings on S1: Core runs Git through the `git` program, version 2.42 or later; the design probes' Git facts; the inference behind the case rule; and the retention refs that settle D56's and D77's object retention for sealed trees and scratch anchors. Core Appendix A.11 records the capture costs, measured once on 2026-10-12 at f2942bd, whose package e40ffcb carries unchanged, with no threshold. C2 is In progress, on the status board and in the Core roadmap in one commit. C2's Status in `ROADMAP-CORE.md` lies inside the range D112 approved: a status-line edit is not a change to D112's approved mechanism text, D112 itself edited that line, and no mechanism changes, so the edit does not wait for the owner. The owner approved the merge. S3, the workspace service that writes F2-05's records, is being built on top of S1.

2026-10-12 — S3, the workspace service that writes F2-05's records, reached `main` as 760c24d with its review fix-up 047432d, above the documentation fix 21da058, with the documents commit that records them. This ticket is resolved: its slices S1–S4 are on `main` (the design brief, §6). The build advisor reviewed S3 at 760c24d, and his review required the fix-up: Open no longer deletes capture refs, which only their owners release, so the trees that ticket 06 admits keep their retention, and Open's Git calls no longer grow with closed scratches. He reviewed the fix-up's diff before it was committed and approved both on evidence collected in a separate worktree, on code identical to 047432d's. B24 records the service as built, with his rulings R1–R3, assistant-originated clarifications within the frozen record rules: Open never reads a superseded input revision's bodies; a current revision that the store cannot supply, or whose version is unknown, makes its workspace unavailable without failing Open, while one that contradicts its record fails Open; only an orphan scratch's anchor proves its base; and no two workspaces share a directory name. It also amends B23 item 6 for the changes to S1's removal that the project manager authorized. On Windows, these tests show each criterion met: `main` never checked out, `TestInspectRefuses`, `TestCreateNeverChecksOutMain`, `TestCreationRechecksMain` and `TestRegisterRefusals`; one bound context and workspace, `TestScratchOnePerPair`, `TestScratchNamesNeverReused`, `TestCloseScratchAuthority` and `TestRequestPromotionBinding`; cleanup that keeps unrepresented edits, `TestCloseScratchRefusesUnrepresentedEdits`, `TestOpenReconciles` and `TestCloseRemovalPending`; full eligible contents under captured ignores and pinned exclusions, `TestCaptureEligibility`, `TestCaptureCanonicalContent`, `TestCaptureIgnoresScratchIndexAndHead`, `TestCaptureReadsEveryFile`, `TestControlledEnvironmentIgnoresHostGit`, `TestInspectImportsHostInputs` and `TestUpdateInputsCompareAndSwap`; reservation before capture and immediate busy, `TestExclusiveIsImmediateBusy`, `TestWriterWaitsForCapture`, `TestPoolIsAtomic`, `TestReservationReleasedOnEveryPath`, `TestRequestPromotionBusyBeforeUnavailable` and `TestCloseScratchBusy`; the missing validator, `TestRequestPromotionIsUnavailable`; refusals, `TestCaptureRefusals`, `TestCaptureCaps`, `TestCaptureDetectsChangeDuringCapture` and the Windows rows such as `TestCaptureRefusesJunction`; and immutability, `TestSealIsImmutable` and `TestTamperedMaterializationIsRewritten`. The Linux and macOS rows, among them FIFOs, sockets and executable modes, are compiled and vetted only and first run in C3's CI. C2 stays In progress; tickets 06–09 remain. The owner approved the merge. Work now holds after this ticket, as he asked in the same request.

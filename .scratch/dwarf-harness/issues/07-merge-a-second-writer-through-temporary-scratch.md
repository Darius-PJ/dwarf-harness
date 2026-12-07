# 07: Merge a second writer through temporary scratch

Status: resolved
Type: task
Published: 2026-10-06
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C2
Blocked by: 05

## What to build

Create temporary scratch on first conflicting writer access, record provenance and merge back clean changes or expose a real conflict without overwriting task work.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until every C4 end-to-end, adversarial and declared-workload gate passes. Later containment, per-kind release and study approvals remain independent gates.

- C0 completed; relevant owner-frozen consumed ledger/producer families before implementation.
- Explicit integrated D52 boundary approval; no inferred approval from ticket publication.
- Testing-only harness workloads until whole C4; any A2 claim additionally needs actual per-profile C10 qualification.

## Acceptance criteria

- [x] Second same-agent writer starts from latest committed task scratch on first write and cannot write the occupied task tree.
- [x] Observed changes retain authoring context and parent scratch; merge-back fast-forwards or uses explicit-base Git integration.
- [x] Conflicts remain work, task turn receives notice, and capture excludes merge-back only during its protected window.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 25.
- Implementation decisions: 1, 2, 3, 4, 7, 10.
- Testing decisions: 1, 2, 8, 9, 20.

Canonical sections: Core roadmap C2; its cited controlling Core design and latest decision amendments.

## Answer

Ticket 07's share of C2 is built, reviewed and on `main`, and C2 stays In progress. In `internal/core/workspace`, a writer is a typed handle that binds a context to a task's scratch. The task's own context writes its dedicated scratch; another context of the same agent gets a temporary scratch forked from the task's latest committed tip, never from `main` or the task's uncommitted files. Core commits each observation of a scratch on its private branch and records the paths it changed and the context that wrote them, in F2-07's records as the owner froze them (D119). A temporary's work returns by merge-back: a fast-forward when the task has not moved since the fork, otherwise Git's merge with the fork as the explicit base. A conflict changes neither scratch and stays work, and each outcome is a durable notice the task's context reads. A merge-back waits for the task's turn and for a capture's protected window, not for a live request. An admission records the observation and the merge-backs it carries. C2's product still admits nothing until C4, and C3 authenticates callers and delivers notices into turns; canonical acceptance (ticket 08) and policy activation (09) remain. B26 records the build, including its amendments of ticket 05's writer call and closure; Core Appendix A.13 records the costs of observations, temporaries, leases and merge-backs. All of this is verified on Windows; the Linux and macOS rows first run in C3's CI.

## Comments

2026-10-06 — The owner approved publishing the 86 tickets in the breakdown review. This adopts the decomposition for local publication only; it does not grant any separate implementation, contract-freeze, release or study approval.

2026-10-13 — Claimed for the build by the project manager after ticket 06 closed (`main` f0d4878). The frontier was tickets 07, 08 and 59. Tickets 07 and 08 both change `internal/core/workspace` and are built one at a time; 07 goes first, having been on the frontier since ticket 05, and ticket 59, in the Undercurrent's own package, runs alongside.

2026-10-13 — The build advisor ruled on the design brief and approved it with changes: it modified four of the brief's 21 choices and made thirteen findings, two of them major, an `abandoned` closure for an observed but unmerged temporary and an explicit resume of an open temporary. Under D117 the ruling ended the design step without a question to the owner; its one owner gate is OG-F7, the freeze of F2-07, asked once S2 is built and reviewed. The ruling wins where it and the brief differ.

2026-10-13 — S1, the record-free mechanics, reached `main` as 2c53572, above f86e88b, ticket 59's blockers under its own advisor's ruling. It holds worktree creation at an explicit base, the observation reservation, the sole mutation writer, trusted names in the capture engine, the deterministic commit for observations and merge-backs, and materialization with its retry recipe, and writes no record. The build advisor approved it with two minor findings, carried to S3; all nine check steps passed on 2c53572, and it reached `main` as a routine slice merge (D116 item 5).

2026-10-13 — The owner approved OG-F7, the freeze request for F2-07, as presented; the request pointed to the packet `c2-evidence/f2-07-freeze-packet.md` and its evidence `c2-evidence/f2-07-freeze-evidence.md`. D119 freezes F2-07, the records `workspace.scratch_changed` and `workspace.scratch_merge_back` with three additions to frozen types, by addition to `ledger-format` version 1, at b23d8f7; the golden's SHA-256 is 96de91f92432040683157279432512810c2dd27d36012695be46dd1eccac88c5. The same answer is D41's sign-off for S2. S2 reached `main` as b23d8f7, followed by the freeze record 2fa3b79, which changes only comments in `contract/ledger` and records the freeze in `CONTRACTS.md`, in Undercurrent §15.1 and in the packet's answer line. The build advisor approved S2 and, with UC-5 added and two nits applied, the freeze documents; all nine check steps passed on 2fa3b79, and `main` moved to it by fast-forward. S3, the code that writes these records, may start (D113).

2026-10-13 — S3a, the typed writers, observations and temporary scratches, reached `main` as c1c1a25, above a3247da, D120's record of the owner's answers to the art questions of tickets 108 and 137, which rode with it. It replaces `BeginWrite(ctx, scratchID)` with the typed `Writer` and blocks closure and admission while a private branch has moved, two changes to ticket 05's behaviour that B26 records. The build advisor approved both commits with four minor findings and nits, carried to S3b; all nine check steps passed on c1c1a25, and it reached `main` as a routine slice merge. The package's tests took 295 s and 363 s in the check's tests and race steps; the advisor held S3b to 420 s under the race detector, run alone, and sent any excess to the owner.

2026-10-13 — S3b, merge-back, its retry, the task's notices and admission provenance, reached `main` as b6d2cf4, above 8f986a5 (D121) and e240daa (D122). With its slowest matrices made cheaper, the package took 516 s under the race detector run alone, above the 420 s. The build advisor recommended a 20-minute limit for the check's test steps, and the owner set it, with a report to him above 15 minutes, recorded as D122. The build advisor's three rulings during S3b, on what an admission retains, for how long, and on the gap between a merge-back and its source's closure, are in B26. The build advisor approved S3b, D121 and D122, with five minor findings and nits left to a fix-up; all nine check steps passed on b6d2cf4, the package taking 362 s and 460 s, and it reached `main` as a routine slice merge. The owner then paused the build after this slice.

2026-10-15 — The fix-up 1ebb83b, from S3b's review, reached `main` together with this documents commit. It makes a lease read a flag in the projection instead of running Git, takes the inputs lock in `MergeBack` only once the task is held, makes a merge-back wait on a change signal while a temporary of its task is being created, adds a replay row for an admission made while the task's merge-back is unresolved, and states the package's lock invariant in `doc.go`. Its review: the build advisor approved 1ebb83b on 2026-10-15, on its diff, the coder's V1, race and V5 runs and the full check on its tree, with one minor finding carried to ticket 08 (a failed tip repair's cause is not kept for the lease's refusal). All nine check steps passed on 1ebb83b's tree; the package's times there are B26's baseline for tickets 08 and 09. This ticket is resolved: S1, S2, S3a, S3b and the fix-up are on `main` (the ruling's slicing). The design brief (`c2-evidence/ticket-07-design-brief.md`) and the build advisor's ruling (`c2-evidence/ticket-07-design-ruling.md`), which wins where they differ, are added in this commit, with the Git probes they cite, `c2-evidence/ticket-07-git-probes.md` and `c2-evidence/ticket-07-git-retry-probe.md`, the classification probe behind S1's capture change, `c2-evidence/ticket-07-git-classify-probe.md`, and the evidence (`c2-evidence/ticket-07-evidence.md`) of every slice. B26 records the build: the choices later tickets build on, its amendments of B23 item 6 and B24 items 1, 5 and 7, the build advisor's rulings during S3b, the lock invariant, the cost of a lease and the test-cost baseline. Core Appendix A.13 records the costs of observations, temporaries, leases and merge-backs, measured once on 2026-10-15 at 1ebb83b; the raw lines are `c2-evidence/ticket-07-capture-workload.jsonl`. On Windows, these tests show each criterion met: a second writer forking the latest committed task scratch on first write, `TestSecondWriterForksLatestCommittedTask`, `TestTemporaryCoexistsWithDedicated` and `TestInterruptedWriterResumesTemporary`; no write to the occupied task tree, `TestSecondWriterForksLatestCommittedTask` and `TestWriterBindingAndContextExclusion`, at C2's write path, where callers state their binding until C3 authenticates them (the ruling, P1–P2); observed changes keeping their authoring context and parent scratch, `TestObservedCommitIgnoresMutableIndex`, `TestPrivateObservationEligibility`, `TestMergeBackDurableNoticeAndProvenance`, `TestOpenFailsClosedOnF2_07RuleBreak` and F2-07's `TestF2_07PayloadsRoundTrip`, `TestF2_07PayloadsRefuse` and `TestGoldenF2_07`; a fast-forward or an explicit-base merge, `TestMergeBackFastForwardAndExplicitBase`; conflicts remaining work, `TestMergeBackConflictsRemainWork`, `TestMergeBackPreservesUnrepresentedFiles` and `TestTemporaryClosureRepresentation`; the task's notice, `TestMergeBackDurableNoticeAndProvenance` and `TestScratchNoticesScopedAndReplayable`, a durable notice the task's context reads, which C3 delivers into its next turn (the ruling, P16; D63); and a capture excluding merge-back only in its protected window, `TestMergeBackWaitsForProtectedWindow` and `TestMergeBackWaitsForTaskTurn`. `TestMergeBackPreparedRecovery`, `TestMergeBackLockedFileRecovery` and the Windows materialization tests `TestMaterializeLockedModifiedFile`, `TestMaterializeLockedDeletedFile` and `TestMaterializePinnedCRLF` show a failed write resumed by an explicit retry; `TestOpenFailsClosedOnF2_07MergeBackRuleBreak` and `TestFrozenWorkspaceGoldensReplay` show that Open refuses a log that breaks F2-07's rules and replays the frozen goldens. The Linux and macOS rows are compiled and vetted only and first run in C3's CI. The note on C2's scratch lifecycle events in `ROADMAP-CORE.md` now records F2-07's adoption of the *Scratch changed paths* and *Temporary scratch merged back* events (D119), while *Scratch base advanced* stays proposed; the ruling leaves that edit to this commit. The `temporary_merged_back` closure's actor, an agent with the temporary's context, matches the frozen F2-07 text, so no owner question arises.

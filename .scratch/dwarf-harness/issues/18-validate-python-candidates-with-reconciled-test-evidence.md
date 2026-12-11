# 18: Validate Python candidates with reconciled test evidence

Status: ready-for-agent
Type: task
Published: 2026-10-06
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C4
Blocked by: 17

## What to build

Run real pinned pytest/JUnit with trusted collection and terminal reconciliation through the same required-check gate; reject empty, partial or forged-success outcomes.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until Release 1's exit test passes (D182). Later containment, per-kind release and study approvals remain independent gates.

- C0 completed; relevant owner-frozen consumed ledger/producer families before implementation.
- Explicit integrated D52 boundary approval; no inferred approval from ticket publication.
- Completed U1.L and owner-frozen law-format; no U1.E dependency.
- Testing-only harness workloads until Release 1's exit test passes (D182); any A2 claim additionally needs actual per-profile C10 qualification.

## Acceptance criteria

- [ ] Real pytest/JUnit execution uses trusted collection, run binding and full terminal reconciliation under the same exact-subject gate.
- [ ] Collection/usage/internal errors, empty or skip-only suites, truncation, mismatched exits and wrong canaries cannot pass.
- [ ] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182).

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 34, 35.
- Implementation decisions: 1, 2, 3, 4, 13.
- Testing decisions: 1, 2, 9, 17, 20.

Canonical sections: Core roadmap C4; its cited controlling Core design and latest decision amendments.

## Comments

2026-10-06 — The owner approved publishing the 86 tickets in the breakdown review. This adopts the decomposition for local publication only; it does not grant any separate implementation, contract-freeze, release or study approval.

2026-11-27 — Release tier rework (D182, D184, D186): Release 1, because the owner's first repository is Python (D184). Slimmed: criteria 3 and 4, the adversarial and control fixtures and the runnable V6 fixtures, are dropped. They move with ticket [17](17-run-admissible-required-go-checks-on-exact-candidates.md)'s to tickets [22](22-qualify-the-real-promotion-path-against-the-finite-v6-suite.md) and [46](46-qualify-the-real-windows-runner-profile-for-a2.md), both On trigger. The transparency criterion is added. This grants no implementation, contract-freeze or release approval.

2026-12-11 — The owner's answers (D194): Release 1's Python checks use only the standard library's `unittest`, on one owner-approved official CPython release, with nothing else fetched, and the first repository uses that release whatever version it declares. The criteria therefore read "unittest" where they say "pytest/JUnit": criterion 1 is real `unittest` execution with trusted loading, run binding and full terminal reconciliation under the same exact-subject gate, and criterion 2's collection, usage and internal errors are the test load, fixture and driver errors. Pytest suites wait for a later ticket. S1's configuration variants, the `python-unittest/1` adapter and the schema-2 Python environment, are F4-18 (D195). The first workspace's exact check list, environment and capacity values still wait for the owner. This grants no implementation, release or activation approval.

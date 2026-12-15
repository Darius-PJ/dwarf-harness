# 21: Refresh live validation safely after requirement changes

Status: ready-for-agent
Type: task
Published: 2026-10-06
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C4
Blocked by: 20

## What to build

Apply safe shared policy/check/environment cutover; retain original submissions, stop superseded children positively, and require fresh bound evidence before later finalization.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until Release 1's exit test passes (D182). Later containment, per-kind release and study approvals remain independent gates.

- C0 completed; relevant owner-frozen consumed ledger/producer families before implementation.
- Explicit integrated D52 boundary approval; no inferred approval from ticket publication.
- Completed U1.L and owner-frozen law-format; no U1.E dependency.
- Testing-only harness workloads until Release 1's exit test passes (D182); any A2 claim additionally needs actual per-profile C10 qualification.

## Acceptance criteria

- [ ] Exercise live immediate/scheduled shared-policy activation and check/environment cutover with held intents and unresolved finalization.
- [ ] Stop superseded children and prove exit before replacement/resource reuse; blocked cleanup cannot authorize old evidence.
- [ ] Keep original request/submission while refreshing attempts, rebuild changed predecessors and preserve historical outcomes.
- [ ] Prove overdue restart, CAS races, clock rollback, stale authority/manifest and receipt replay without automatic execution.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 19, 20, 21, 22, 63.
- Implementation decisions: 1, 2, 3, 4, 8, 9, 13.
- Testing decisions: 1, 2, 9, 10, 20.

Canonical sections: Core roadmap C4; its cited controlling Core design and latest decision amendments.

## Comments

2026-10-06 — The owner approved publishing the 86 tickets in the breakdown review. This adopts the decomposition for local publication only; it does not grant any separate implementation, contract-freeze, release or study approval.

2026-11-27 — Release tier (D182): On trigger. Schedule it when the owner must change required checks while work is in flight; first, let pending work land and then change the checks. This changes no criterion or blocker.

2026-12-14 — Ticket [20](20-publish-only-the-validated-cumulative-prefix.md) is resolved and leaves this ticket two things. Its promotion gate holds a landing whose run was checked under requirements that have since changed (phase `requirements_refresh_required`, cause `requirements_changed`, nothing appended), and such a held leader blocks its workspace's later landings until the owner cancels it; the terminal's next step for that cause tells him to cancel, because this build has no refresh. No product entrance can change the active requirements while a landing is live (setup's `checks apply` needs the host stopped, and a host start interrupts live requests), so the hold has no end-to-end test: its mapping rests on workspace's `TestPromotionGate` row for a superseded activation and on the terminal's cause rows. When this ticket builds the refresh, it owes that end-to-end proof and a new next step for `requirements_changed`.

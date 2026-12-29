# Roadmaps: index, dependencies and working rules

**Status:** each step's status is on the [status board](#status-board), and each contract's in [`CONTRACTS.md`](CONTRACTS.md). This index is the entry point for anyone, human or agent, assigned a roadmap step. It holds the step format, cross-roadmap dependencies, status board and rules for parallel work (D19, D41). The roadmaps order work; they do not approve designs that source documents mark as proposals.

## Start here

| Order | Read | For |
|---|---|---|
| 1 | This file | Which roadmap owns your step, what it waits for, how to integrate |
| 2 | `CURRENT-RULES.md` | The rules in force and the open items awaiting the owner, one line each with its entries in `DECISIONS.md`; open an entry only for its reasoning (D161) |
| 3 | `CONTRACTS.md` | The interfaces between roadmaps, and which are frozen |
| 4 | The roadmap holding your step | Goal, deliverables, decided items, open questions, stop point |
| 5 | The design sections your step cites | `DESIGN-CORE-AND-LAUNCHERS.md`, `DESIGN-ROUTING-LAYER.md`, `DESIGN-UNDERCURRENT.md`, `RESEARCH-ADMISSIBLE-VALIDATION.md`, `FIELD-PHILOSOPHY.md` |

`superceeded-Design.md`, `recipes/` and the legacy code stay in the archive folder `../dwarfharness/`, outside this repository. Do not read `superceeded-Design.md` or `recipes/`. The `OMP-*.md` files in `docs/` study a different harness and are reference only.

**Path A and the real-work gate (D52, amended by D182).** Keep C2 workspace mechanics → C3 agent runtime → C4 validated promotion. The owner approved the integrated Core C2 specification on 2026-10-12 (D112); C2's own F2 family must be frozen under D40 in parts, each part before the code that writes it (D113). C2/C3 refuse unavailable validation, with no bypass or fake acceptance. All harness agents and otherwise-unblocked layer work remain testing-only until [Release 1's exit test](#release-tiers) passes, which needs C4's landing path (tickets 17, 18 and 20) but not all of C4 (D182). C4 proves genuine accepted/refused promotions on test workspaces; real colony assignments and delivery begin only after that exit test. It passed, and the owner recorded the pass on 2026-12-26 (D204), so sentences in these documents and in tickets that keep work testing-only until then no longer hold work back. C10 and later layer-release gates are unchanged.

**Promotion lifecycle (D53–D59, amended by D77; B5).** Core-owned durable requests may outlive their originating turn, retaining its context for results. D77 allows bounded parallel cumulative candidates (`M+A`, `M+A+B`, …) but publishes only the successful request-order prefix. Original submissions, derived generations, predecessors and attempts remain separately bound. A failed/withdrawn/cancelled local parent terminates its dependent suffix as `dependency_failed`; a removed foreign train predecessor rebuilds surviving submissions and reruns the full gate. One complete durable finalizer remains serialized: bound validation → durable intent → guarded Git update with durability → durable ledger acceptance → slot release. A ref movement, passing validation or intent alone is not acceptance. Preserve D55's no automatic post-crash execution restart, D58 authoritative same-ID dedup/mismatch error, D63 passive next-natural-turn results, D65 exact owner policy authorization, and D68 confirmed child exit.

**Capture, admission and results (D60, D62–D63, D70, D77; B4).** Original submissions include tracked changes/deletions and non-ignored new files; the mutable agent index is not authority. B4 amends D62 to a FIFO of at most four independently identified checkpoints per declared code-working context/workspace, with workspace slots scaling to four times declared pairs; this is a calibration envelope, not a colony cap. Admission precedes extra capture. D70 remains immediate capture-or-busy: no queued capture, waiting or writer interruption. Busy is neither a checkpoint nor delivered work. Keep local-parent failure distinct from foreign train-predecessor removal; do not silently rebase local descendants. Durable results remain available to the original context's next natural turn; completion does not trigger a model turn.

**Activation and freshness (D64–D69, amended by D77; B5).** Only the colony owner authorizes each exact policy version; Core records and executes immediate or one-off scheduled activation, where the time is not-before eligibility. Hold new intents, resolve already-intended finalizations durably, then switch the one colony-wide policy version across affected workspaces. An unresolved effect delays that shared switch. Fresh validation uses the same original request and immutable submission; only a still-current derived candidate may be reused. Confirm superseded child exit before replacement; adopted check/environment changes also use controlled cutover. Preserve scoped owner authorization and do not add automatic restart, recurring scheduling or post-crash execution retry.

**Capture and gate outcomes (D70–D73, amended by D77; B5–B6).** Immediate exclusive host-managed capture or busy; successful capture excludes writers/merge-back only while capturing. A derived tree identical to its actual durably accepted predecessor is terminal no-change, not a speculative-predecessor shortcut. C4 runs every declared per-workspace required check for each non-no-op candidate, regardless of changed paths; this is not every repository test and has no initial path/graph exclusion. Missing, empty or invalid gates are unavailable, and human approval cannot replace passing required evidence. Real acceptance remains testing-only until Release 1's exit test passes (D182).

**Capture content and rule inputs (D74–D76; B4).** Candidate content uses Git-compatible canonical representation under recorded normalization settings, distinct from raw on-disk hashes; B1 does not force LF for other repositories. At a root, the Core-recorded scratch anchor is the trusted tracked-path eligibility baseline; a successor uses its immutable latest admitted local parent's sealed tree, distinct from its delta base even when tree IDs match. A foreign speculative predecessor and mutable agent index are never authority. Imported/reviewed local/global exclusions are explicit workspace inputs; captured scratch `.gitignore` edits govern that submission's new files but cannot hide tracked changes.

**Performance feasibility (D78, amended by D185; B15).** Correctness does not prove intended workload capacity. Evaluate every-change arrivals, steady/burst accepted throughput and latency, resource contention, speculative rework, checks and recovery; refusals move backlog to callers. Preserve the 12/20-agent workload example as an assumption, not observed arrivals; it is Release 3's target, and Release 1 and 2 gates use the owner's declared workload: about five agents, at most three paid model exchanges at once, one or two repositories (D185). Four validation lanes remain a planning calibration, distinct from B4's four-checkpoint admission envelope. Freeze needs explicit assumptions and a measurement plan; actual concurrent resource costs are measured at the implementation gate. Infeasible declared workload fails; do not silently shrink it.

**Authority and model-call efficiency (D79).** Preserve the social/environmental vision on modest laptops with as few model calls as necessary. [Core roadmap §1.1](ROADMAP-CORE.md#11-authority-and-model-call-efficiency-guidance-d79) records literature-grounded starting guidance: local deterministic enforcement, context-scoped authority, safe revocation and no new approval bureaucracy. These are implementation directions, not frozen APIs, selected open policies or measured performance.

**D52 approval and dependency boundary.** B2–B15 record selected technical choices, while Core C2 remains the authoritative mechanism specification. The owner approved the integrated C2 boundary on 2026-10-12 (D112); C1 must freeze the relevant producer-ready families under D40. Neither this index nor a proposed event shape grants approval. C3 waits for C2 Done and the remote with CI; C4 can only claim validated promotion after its real gate. D78 performance evidence is required at its implementation gate, against the owner's declared workload for Release 1 and 2 gates and D78's scenarios as Release 3's target (D185), not an invented pre-build design choice. Any mechanism genuinely absent from the integrated source stays an open design item.

**Fortress pre-alpha boundary (D89–D96).** D96 authorizes consolidation, not exhaustive design closure or implementation. Shared creation/Purpose alignment, Corp Creeds, founding mythology and Incumbent/Aspirant succession are Core/terminal requirements as well as native GUI interactions. C3 owns generic first-action/continuation/ordinary-work guards; C8 integrates the required new-leader alignment with the actual pinned C9 **backend** skill/workflow capability. This adds no backward C3 dependency on C8 or GUI. D97–D102 specify the ordinary service-loss and officer-recovery procedure (Core §13.11): C3 owns the generic service-loss state, R1 the grouped outage prompt, C8 the outage Corps operation, owner stand-in and office handover, and C7 their projections. Exact attenuation, producer schemas, native terminal qualification and real art/accessibility/durability/resource gates remain open at their owning steps.

## The roadmaps

| Roadmap | File | Steps | Scope |
|---|---|---|---|
| Core | `ROADMAP-CORE.md` | C0–C10 | Repository and check command; ledger; workspaces; the agent runtime; validation; check governance; broker, colony host and launchers; later Corps and recipes; the isolation track |
| Router | `ROADMAP-ROUTER.md` | R0–R5 | Routing §14 phases 0–5 |
| Undercurrent | `ROADMAP-UNDERCURRENT.md` | U1–U10 | The field layer, from the standalone engine to the usefulness evaluation |
| GUI | `ROADMAP-GUI.md` | GUI parity, C9 GUI acceptance; GUI-F fortress/RPG acceptance | Native Fyne v2.8.1 display client with D89–D96's fortress, RPG creation/inspection and durable current presentation/build plans; bounded per-run cosmetic undo; launcher-contract-only; packaging/accessibility/performance remain gates |

## Step format

Every step records the following (D19):

| Field | Meaning |
|---|---|
| Goal | What the step is for |
| Delivers | What exists when it is done |
| Waits for | Steps or frozen contracts, in any roadmap, that must be done first |
| Stop point | Where an agent stops if a dependency is not ready, and what it may finish before then |
| Unblocks | Steps that wait for this one |
| Decided | Owner decisions and adopted proposals the step implements, with their sources |
| Open questions | What the step must answer before or while it is built |
| Exit criterion | The observable result that marks the step done |
| Status | One of the values below |

**Status values:** *Not ready: design open* (a design decision is missing); *Waiting* (a dependency is not done); *Ready*; *In progress*; *Blocked: reason* (stopped at the stop point); *Done*.

## Dependency graph

```mermaid
flowchart TD
  subgraph Core
    C0[C0 Repository, toolchain, check] --> C1[C1 Ledger and body store]
    C1 -->|ledger-format and ledger-appender frozen| C2[C2 Workspace and promotion mechanics, temporary scratch]
    C2 --> C3[C3 Agent runtime]
    C3 --> C4[C4 Validation runner and promotion gate]
    C4 --> C5[C5 Check registry and governance]
    C3 --> C6[C6 Broker, role graph, boards]
    C3 --> C7[C7 Colony host, local IPC, launcher protocol]
    C6 --> C8[C8 Corps, Purpose, alignment, succession, Griot]
    C4 --> C9Backend[C9 backend capability]
    C5 --> C9Backend
    C6 --> C9Backend
    C9Backend -->|pinned first-action alignment capability| C8
    C9Backend --> C9Complete[whole C9 completion]
    C5 -.->|Corps-authority gate| C6
    C2 --> C10[C10 Isolation boundary, A2]
  end
  subgraph GUIroadmap[GUI roadmap]
    GUI[GUI parity]
    GUIFortress[GUI-F Fortress, RPG and resumable building]
  end
  C7 --> GUI
  C9Backend --> GUI
  GUI --> C9Complete
  C3 -->|actual tasks and runtime eligibility| GUIFortress
  C7 -->|corresponding frozen presentation and shared-view additions| GUIFortress
  C6 -->|actual relationships, memory and handoff evidence| GUIFortress
  C8 -->|actual creation, alignment and lifecycle capabilities| GUIFortress
  C9Backend -->|pinned alignment execution| GUIFortress
  subgraph Router
    R0[R0 Shadow mode] --> R1[R1 Per-turn settings, provider awareness, R11]
    R1 --> R2[R2 Effort ladder] --> R3[R3 Cache planner] --> R4[R4 Priced model changes] --> R5[R5 Optional modules]
  end
  subgraph Undercurrent
    U1L[U1.L law-format] --> U1E[U1.E engine/replay] --> U2[U2 Synthetic ledgers, simulation, adversarial suite]
    U3[U3 Coupling graph]
    U4[U4 Promotion-pipeline kinds]
    U5[U5 Resource pressure]
    U6[U6 Perception and shadow rendering]
    U7[U7 Acceptance gate, first release]
    U8[U8 Idle sensing, strange moods]
    U9[U9 Remaining kinds, ambient channel]
    U10[U10 Usefulness evaluation]
  end
  C3 --> R0
  C1 -->|ledger-format, ledger-reader and ledger-appender frozen| R1
  C1 -->|ledger-format and ledger-reader frozen| U1L
  C1 -->|ledger-appender frozen| U3
  C2 --> U3
  C4 -.->|validated-promotion gate| U3
  U1L -->|law-format frozen| C4
  C2 --> U4
  C4 --> U4
  C5 --> U4
  U1E --> U4
  U3 --> U4
  U3 -.->|graph foundation| U5
  R1 --> U5
  U1E --> U5
  C4 -.->|runner queue node| U5
  U4 --> U6
  U5 --> U6
  R1 --> U6
  U2 -.->|stages for the released kinds| U7
  U6 --> U7
  R1 --> U7
  C10 -.->|only if the V6 floor needs A2| U7
  C3 -.->|A1 suite| U2
  C4 -.->|A1 suite| U2
  C5 -.->|governance cases| U2
  C6 -.->|governance cases| U2
  C10 -.->|A2 measurements| U2
  C10 -.->|external helper compartment| R5
  U7 --> U8
  C6 --> U8
  U7 --> U9
  U7 --> U10
```

Notes on the edges:

- **Q28 and R1 headroom (B10/B13).** `router-headroom/v1` is R1 adapter/capability-versioned; it has no `law-format` dependency. R1's typed observations retain true provider/account/model/region/metric scope and expiry; the field consumes only currently authorized coarse band/freshness and applies its own law projection/normalization, without budget authority. C3's D25 active-context note enters R1's `context-module` once, with no duplicate fixed tail.
- **Dotted edges are partial or conditional.** U2's validation-level cases are staged by capability: the A1 suite needs real agents and the runner (C3, C4); the governance cases need the registry and Corps membership (C5, C6); the A2 measurements need the boundary (C10); no step delivers A3, so A3 rates are reported as not measured. U7 waits only for the U2 stages that cover the kinds it releases, and its gate report names the assurance levels not measured. C6's Corps-authority gate needs C5's retirement flow; the rest of C6 does not. U3's accepted-promotion integration waits for C4; U5 needs only U3's completed graph foundation. U5's runner-queue node needs C4's queue events; its other resources do not.
- **C10 and affordance.** Under the V6 starting configuration, affordance requires assurance A2 (validation §4.9.1), so agent-visible affordance needs C10 whatever floor the adversarial suite sets. Whichever U step first releases affordance waits for C10.
- **R5 external helpers.** R4 still precedes R5. External plugins/native helpers additionally require a supported, qualified C10 compartment and a complete finite host limit profile; they receive only their authorized immutable input and bounded result channel. Missing or unenforceable isolation/limits keeps the extension disabled. First-party in-process Go stages remain trusted Core code, not isolated plugins.
- **Law and validation parameters (D47, amended by B2/B6).** U1.L owns the strict law-format, including D47's versioned validation policy; C4 starts after C3, U1.L and owner-frozen `law-format`, and may satisfy that dependency without U1.E. U2/U4/U5 wait on the actual engine capability where required. C5 follows C4, except ticket 25, which the release tiers start after ticket 20 (D182).
- **Promotion producer and graph consumers (D52).** C2 completion proves workspace mechanics and refusal without a real validator, not accepted promotion. C4 owns the end-to-end validated-promotion gate, including the exact promoted tree and recorded delta. U3's graph foundation starts after C2 and the frozen appender; its real accepted-promotion integration waits for C4, and both stages must pass for U3 to be Done. U4 waits for full U3. U5 can consume the completed foundation while U3 is blocked on promotion integration. C4 starts with its declared per-workspace check list and never waits for U3; this avoids a dependency cycle.
- **Ledger and view streams (D49, D50).** C1 owns the `ledger-appender` contract and the core-owned appender serializes durable writes and assigns colony sequence numbers; consumers build against the contract only after it is frozen. The contract is available only to core, router and the graph service. Durable view cursors use the colony sequence. Live model-text deltas use a separate ephemeral per-turn channel; attach atomically returns a current-text snapshot with its delta high-water index and continues without a gap. The stream is not replayed from the ledger.
- **Event emitters (B2).** Core C2 owns the single policy-activation manifest/transition and its event; U1.L defines law meaning, C4 owns required-check evidence, and C1 owns event encoding. Other assigned emitters: post-promotion interference checks and scratch lifecycle to C2; culprit attribution and revert-or-repair to C4; graph deltas to U3 through the Core-owned appender. C6 delivers the Orchestrator instruction set U8 needs for interruption criteria, together with V3's review criteria.
- **Canonical workspace ref (D48).** Each workspace's `main` is canonical and never checked out; owner and agent work uses branches, and normal promotions move `main` only through the core's validation-gated compare-and-swap path. Direct ref movement bypasses the gate and is unsupported; D46's full-check requirement for this repository remains in force.
- **C5 and Corps.** C5's exit criterion is owner-only: a retirement by the owner takes effect and replays, and repairer exclusion/quarantine mechanics are exercised with owner-issued events. C6 delivers explicit Corps membership and parent-link records with the role graph and owns the Corps-authority gate (V3; validation §4.6.1): a retirement by an eligible agent in the owning Corps takes effect, the repairing context and its clone lineage are refused under D86, and the Orchestrator can overturn. Other contexts of the same agent are not excluded by default. C6 waits for C5 for that gate only; routing §13's role drill is also at C6.
- **C9, C8 alignment and GUI phases (B8/B11; D91–D96).** C9's backend capability waits for C4/C5/C6, except where the release tiers start its tickets earlier (D182): ticket 34 after ticket 20, ticket 35 after tickets 34 and 153, ticket 36 after ticket 16, and ticket 97 after tickets 35 and 36. Its actual pinned skill/workflow execution is also a prerequisite for C8's mandatory first-action `grill-with-docs` alignment; neither whole C9 nor GUI parity is that prerequisite. C3 delivers generic guards/continuation before their C8 integration and does not wait backward on C8. The GUI roadmap waits on C7, selected Fyne v2.8.1 and C9 backend capability—not whole-step C9. Existing GUI-E parity then completes the remaining C9 GUI gate: `C9 backend capability → GUI parity → whole C9 completion`. GUI-F is separate, never a new prerequisite for GUI-E or whole C9. The native client still must pass its keyboard, non-color status, independent-cursor, reconnect/live-text, bounded-rendering and operational-projection scenarios.
- **C6, C7 and the router.** Core §9 phase 2 orders the broker before shared live attachment; neither strictly needs the other. R0, C6 and C7 retain their C3 dependency, not a new hard wait for C4. Until Release 1's exit test passes, they exercise test workloads only (D52, D182); runtime readiness is not readiness for real colony delivery.
- **C8/C9 design status.** B8 and D89–D102 record selected birth/role/memory/Griot, shared Purpose/alignment/succession, ordinary service-loss and typed workflow baselines, with explicit remaining producer work. C8's alignment requires C9 backend capability; whole C9 still includes GUI-E parity. Neither component completion nor a schema implies that the Core §13.11 service-loss procedure is implemented or that exact attenuation has been qualified.
- **The GUI roadmap.** `ROADMAP-GUI.md` owns native display-client parity, Fyne integration, launcher-protocol consumption, packaging and accessibility/performance gates. The [fortress GUI design](../.scratch/fortress-gui/spec.md) and separate GUI-F acceptance cover original modular art, nine-region directional relationships, administrator inspection, task stockpiles/representative runners, native-terminal reuse/fallback, staged creation/alignment, construction standards and previewed rearrangement. GUI-F consumes actual C3/C6/C8/C9-backend capabilities plus corresponding C7 owner-frozen additions; C7 base never waits for later producers or GUI. Current layout/drafts/build TODOs persist through Core's bounded replaceable presentation mechanism, while undo/history is bounded per GUI run and operational history remains append-only. Actual optional external-helper cases additionally need R5/C10 qualification, not a blanket gate on opening GUI. GUI-E parity remains independently deliverable; full fortress release must also pass GUI-F and native accessibility/packaging/workload gates.

## Status board

| Step | Title | Waits for | Status |
|---|---|---|---|
| C0 | Repository, toolchain, check command, decision log | Nothing; every owner input has arrived (D43–D46) | Done |
| C1 | Action ledger and body store | C0 | Done |
| C2 | Workspaces, observation, promotion, temporary scratch | C1; frozen `ledger-format`/`ledger-appender`; explicit D52 owner approval of integrated Core C2 boundary | Done |
| C3 | Agent runtime | C2; remote with CI (D42, D145, D153), green on Windows (D133) | Done (2026-11-25; tickets 10–16, 89–91, 139–143, 145, 147 and 148; exit check 141 (run 45687027863) on e855e6e green on Windows, Linux and macOS; 150 resolved 2026-12-07, colony setup, checking and inspection from the terminal with `startup set` and `doctor`, latest check 168 (run 47762060519) on c0687ae green on Windows, Linux and macOS; 155 resolved 2026-12-18, a task context's scratch at its first file call and setup's `task start`, landing check 253 (run 50384340968) on 3f43bf2 green on Windows, Linux and macOS; 160 resolved 2026-12-28, each agent's file, check and task tools given and taken by name with `/tools` while the host runs, last landing check 284 (run 52278153087) on abb522e green on Windows, Linux and macOS; 166 resolved 2026-12-28, an agent working through its assigned tasks with `/continue` within the owner's turn, time and money limits, and the right `finish`, last landing check 287 (run 52308745158) on 9a7ddf9 green on Windows, Linux and macOS; 163 resolved 2026-12-28, an agent reading or changing an ordinary folder the owner gives it, each change recorded and put back with `/restore`, last landing check 291 (run 52341069217) on 52fb6ae green on Windows, Linux and macOS; 161 resolved 2026-12-29, an agent reading web pages as untrusted text from the sites the owner lists for it, or from all public websites after a warning, last landing check 304 (run 52446585078) on 9bf5711 green on Windows, Linux and macOS; 165 resolved 2026-12-29, an agent using the exact actions the owner gives it at an online service he connects, each invocation recorded and sent at most once, last landing check 300 (run 52392632909) on cefdfb8 green on Windows, Linux and macOS; 146 and 149 open On trigger, D182) |
| C4 | Validation runner and promotion gate | C3; U1.L and frozen `law-format` (D47); approved D52 boundary | In progress (2026-12-16: tickets 17, 18, 20 and 152 resolved, a Windows runner for declared required Go checks and standard-library `unittest` Python checks on exact subjects, with F4-17 evidence, F4-18's Python variants and bounded reproduction, a promotion gate that lands passing changes one at a time in submission order with F2-20 records, driven from the terminal, and agents' sandboxed mid-turn runs of their declared checks, recorded in F4-152 and counted toward no landing; latest check 236 (49905943345) green on Windows, Linux and macOS; 157 resolved 2026-12-26, a Python check's output readable in the owner's output view, landing check 264 (run 52007635949) on d1a70ab green on Windows, Linux and macOS; no Release 1 ticket remains; 167 resolved 2026-12-29, every landing check's tests in the offline sandbox, Python wholly and Go after a build under the owner's account, with F4-167 evidence, last landing check 315 (run 52516206436) on b96bb61 green on Windows, Linux and macOS; ticket 19 for Release 2) |
| C5 | Check registry and governance | C4 (ticket 25 after ticket 20, D182) | Waiting |
| C6 | Broker, role graph and Corps boards | C3; C5 for the Corps-authority gate | Waiting |
| C7 | Colony host, local IPC and launcher protocol | C3 | Done (2026-12-11; tickets 30 and 31: one authenticated detached host per colony with terminal views over local IPC and the provisional launcher-protocol draft, catching up from authorized snapshots and their own cursors and reconnecting with /reconnect; exit check 200 (run 48004531203) on 0735868 green on Windows, Linux and macOS; the protocol's freeze and the several-view command proof are ticket 54's in Release 2, D182; 156 resolved 2026-12-19, no visible console windows from the host's checks, builds and Git calls or a check's own console programs, landing check 257 (run 50420884128) on 9fdcf46 green on Windows, Linux and macOS; 158 resolved 2026-12-27, a terminal that names agents and speaks plainly, with IDs on request and a log format for scripts, landing check 271 (run 52067690537) on 69fe332 green on Windows, Linux and macOS; 159 resolved 2026-12-27, landing and cancelling a landing from the terminal with `/land`, landing check 274 (run 52085877394) on 3965606 green on Windows, Linux and macOS; 168 resolved 2026-12-29, `/timeline` in the live window's words, newest first, with the technical rows behind `/timeline details` and launcher draft 6, last landing check 315 (run 52516206436) on b96bb61 green on Windows, Linux and macOS) |
| C8 | Corps, Grand chains, clones, shared Purpose/alignment, succession, Griot publication | C6; C3 runtime guards/continuation and service-loss state; actual pinned C9 backend skill/workflow capability for first-action alignment, not whole C9/GUI | Waiting |
| C9 | Recipes, workflows and skills; whole-step includes GUI gate | C4, C5, C6 (tickets 34–36 and 97 earlier, D182); C7 + Fyne + C9 backend capability for GUI parity | Waiting |
| GUI | Native GUI launcher and C9 parity | C7; selected Fyne v2.8.1; C9 backend capability | Waiting |
| GUI-F | Fortress/RPG creation, inspection and resumable cosmetic building | GUI-A/B; actual C3/C6/C8/C9-backend capabilities; corresponding owner-frozen C7 additions; native acceptance gates | Waiting |
| C10 | Isolation boundary and assurance A2 | C2 | In progress (ticket 45, Windows executor, 2026-10-18; C3 integration and A2 qualification wait for C3 and ticket 46; the Linux and macOS executors and qualifications, tickets 47–51, follow the first release, D138; ticket 144 is resolved: the executor's race-step tests passed twenty consecutive hosted full-matrix runs of their final commit) |
| R0 | Shadow mode | C3 | Waiting |
| R1 | Safe per-turn settings, provider awareness, R11 events | R0 (ticket 39 earlier, D182); C1's frozen `ledger-format`, `ledger-reader` and `ledger-appender` (D40, D50) | Waiting |
| R2 | Effort ladder | R1 | Waiting |
| R3 | Cache planner active | R2 | Waiting |
| R4 | Priced model changes | R3 | Waiting |
| R5 | Optional modules | R4; qualified C10 profile before enabling external plugins/helpers | Waiting |
| U1 | Law and engine capabilities | C1 contracts frozen; U1.L `law-format` before U1.E engine/replay | In progress |
| U2 | Synthetic ledgers, simulation, adversarial suite | U1.E for field simulation; validation cases: C3/C4 (A1), C5/C6 (governance), C10 (A2) | Waiting |
| U3 | Coupling graph service | Foundation: C2 and frozen `ledger-appender` (C1, D50); accepted-promotion integration: C4 (D52) | In progress (foundation partial: ticket 61 S1–S5 landed, F-U3-61 frozen D130; ticket 139 supplies the registration producer for F3-139 (D154); the producer freezes 61's remaining criteria and ticket 62 waited for are in place, F3-15 (D165) and F4-17 (D189); promotion integration: C4) |
| U4 | Promotion-pipeline field kinds | C2, C4, C5, U1.E, U3 | Waiting |
| U5 | Resource pressure | R1, U1.E, U3's completed graph foundation; C4 for the runner-queue node | Waiting |
| U6 | Perception, disclosure, shadow rendering | U4, U5, R1 | Waiting |
| U7 | Acceptance gate and first agent-visible release | U2 (the stages for the kinds released), U6, R1; C10 if the V6 floor needs A2 | Waiting |
| U8 | Idle sensing and strange moods | U7, C6 | Waiting |
| U9 | Remaining kinds and the ambient channel | U7 | Waiting |
| U10 | Usefulness evaluation | U7 | Waiting |

A step's status is stated only here and in the step's `**Status.**` line where its roadmap has one, and both change in the same commit; a contract's version and status are stated only in the table of `CONTRACTS.md`. Other documents point to these places instead of stating a status (D116).

## Release tiers

The owner adopted release tiers (D182) and settled their open questions (D184, D185), and the tickets were reworked to match (D186). Each open ticket names its tier in one comment; a step's status stays on the [status board](#status-board).

**Sorting rules.**
- **Release 1** holds only what is needed to run real work on one of the owner's repositories, to see what happened, or to troubleshoot it.
- **Release 2** holds what makes daily use easier once Release 1 works: collaboration between agents, a desktop view, skills, recipes, moving a context to another provider, and agents that read the web, work in ordinary folders, run commands, use online services and continue through a task list (D206), with a landing's checks moved into the sandbox before agents that edit a Git project get the web (D217).
- **Release 3** holds the experimental layers, each behind its own go/no-go once use of Releases 1 and 2 shows whether persistent agents pay off.
- **On trigger** holds scale, performance, hardening and qualification work. Each ticket names the symptom that schedules it and, where one exists, a cheaper first response.
- **Park** holds research with no near-term use: the design stays and nothing is built.
- A blocker that stands in for "step done" is rewired to what the ticket actually uses. The safety floor and D138's portable code stay, and nothing already built is undone.

**Release 1, the usable core on Windows and the terminal:** 91 (done), 17 (done), 18 (done), 20 (done), 30 (done), 31 (done), 150 (done), 151 (done), 152 (done), 155 (done) and 156 (done). Its exit test runs on one of the owner's repositories: set up a colony, add two agents, give each a task, close the terminal and reattach, land one passing change, see a failing change refused with its output, read the spend, recover from a killed host and from a provider outage, and explain one refusal from the terminal alone. Real work on his repositories starts when it passes (D182, amending D52): the owner runs the exit test, and his recorded pass ends the testing-only rule. **Passed:** he ran it on 2026-12-23, on a copy of one repository with a small unittest check added, and recorded the pass on 2026-12-26 (D204). Release 1 and 2 gates use his declared workload: about five agents, at most three paid model exchanges at once, one or two repositories. D78's 12- and 20-agent scenarios are Release 3's target (D185).

**Release 2, collaboration and comfort,** scheduled from what Release 1 use shows: 19, 25, 26, 27, 34, 36, 39, 54, 55, 93 and 158 to 168. Tickets 158, plain terminal messages, and 159, landing with one command, went first and are done (2026-12-27); 54 waited for 158 only and no longer waits (D205). Tickets 160 to 166 widen what agents can do, each right given agent by agent (D206). Tickets 160, giving and taking each agent's tools by name, 163, working in an ordinary folder, and 166, working through a task list without a message per task, are done (2026-12-28), and so are 161, reading the websites the owner lists, and 165, using online services the owner connects (2026-12-29); 162, searching the web, and 164, running commands in a sandbox, remain open. Tickets 168, `/timeline` in ordinary words, and 167, a landing's checks in the sandbox, went ahead of 54 and are done (2026-12-29). On Windows every landing check's tests now run in the offline sandbox, while Go builds still run under the owner's account, so D217's order, a landing's checks sandboxed before an agent that edits a Git project gets web access, is met for a project whose checks are all Python checks; the program doesn't enforce it, and the owner decides project by project (D219). The owner reviews the harness himself after Release 2, in place of the usefulness trial (D184).

**Release 3, each layer behind its own go/no-go:**
- the teams layer (teams, leaders, succession and workflows): 29, 32, 33, 35, 92, 94, 95, 97–102, 104–106, 130–135 and 153;
- the Undercurrent layer: 59–67 and 71–80;
- the desktop and fortress layer (desktop parity and the fortress): 56, 57, 96, 107–114, 116–129 and 136.

A go on a layer also schedules the On-trigger and Park tickets, and tickets of another layer, that it waits on, unless they are rewired first.

**On trigger:** 21–24, 28, 37, 38, 40–44, 46, 58, 146, 149 and 154. **Park:** 52, 53, 81–86, 103, 115 and 137. **Later (D138):** the Linux and macOS tickets 47–51 and 68–70.

**Intake during Release 1.** A new ticket joins Release 1 only if it blocks the exit test or fixes a money, credential or data-loss defect or a permission or sandbox bypass. Anything else goes On trigger with its symptom (D186).

**Patching what real use shows.** When something misbehaves, export the ledger slice with ticket 151 and keep it in the private records. Open a fix ticket that states the symptom, and fix narrowly. An On-trigger ticket moves up when its symptom appears (D186). Release 1 patches: 157 (done).

## Where the earlier single roadmap's steps went

| Old step | New step |
|---|---|
| 0 Repository, layout, decision log | C0 |
| 1 Action ledger and body store | C1 |
| 2 Workspaces and promotion | C2 |
| — (new, D19) | C3 Agent runtime |
| 3 Validation runner and promotion gate | C4 |
| 4 Check registry and governance | C5 |
| 5 Coupling graph service | U3 |
| 6 Router phases 0 and 1 | R0, R1 |
| 7 Undercurrent engine | U1 |
| 8 Synthetic ledgers, simulation, adversarial suite | U2 |
| 9 Promotion-pipeline field kinds | U4 |
| 10 Resource pressure | U5 |
| 11 Perception, disclosure, shadow rendering | U6 |
| 12 Acceptance gate | U7 |
| 13 Idle sensing and strange moods | U8 |
| 14 Remaining kinds and the ambient channel | U9 |
| 15 Isolation boundary, A2 | C10 |
| 16 Usefulness evaluation | U10 |

## Working across roadmaps

These rules implement D41, D42, D78, D79, D116, D152 and D153; the existing repository working rules remain in force.

1. **Assignment.** The owner assigns one agent per step, or per part of a step where the roadmap splits it.
2. **Isolation.** Each agent works in its own git worktree and branch.
3. **Integration.** Commit on your own branch whenever the tests you touched pass, using D152's focused coder checks. Rebase onto `main`, push the work branch, and require a successful `Check result` on that exact commit before fast-forwarding and pushing `main` (D153). Code branches run the full three-OS check, race included. Markdown-only changes since the merge base with `main` skip that matrix but still require the document check: links resolve and files are LF (D128). A rebase or fix-up creates a new commit that needs its own CI result. `main` only moves forward.
4. **Owner sign-off first** for changes that touch a frozen contract, an owner decision or a new dependency.
5. **When blocked,** stop at the step's stop point, set its status to *Blocked* with the reason here and in the roadmap, and report. Never write a stub, placeholder or fake of what the step waits for. Tests may use stand-in data only against a frozen contract.
6. **Decisions.** A build decision that revises a [PROPOSAL] or [INFERENCE] is recorded in the ticket's ruling and evidence; a new standing rule gets a short entry in `DECISIONS.md` and its line in `CURRENT-RULES.md` (D161). Anything a document marks as awaiting the owner goes back to the owner.
7. **Contracts.** Read `CONTRACTS.md` before consuming another roadmap's interface. Build only against frozen contracts.
8. **Performance feasibility (D78).** Architecture choices affecting concurrency, queues, validation, capture or storage must include a workload/capacity argument and verification plan before the affected boundary is frozen. State actual arrival rates and resource limits, steady/burst accepted throughput and latency, contention, rework and recovery costs; distinguish assumptions/models from measurements. A safe design that cannot sustain the intended work is not ready merely because backpressure refuses excess submissions. Revisit the choice without weakening correctness; measure the actual path at its implementation gate.
9. **Model-call and laptop efficiency (D79).** Prefer deterministic local administration and accounting over added model calls or services. Include social, helper, compaction and retry work in calls, tokens, cost and latency per successful outcome; measure whole-process CPU/RAM, disk, idle work and contention on stated modest hardware. Lower call counts do not justify dropping intended behavior, privacy, validation or durability. Literature-grounded proposals remain revisable through rule 6, and owner-gated choices remain with the owner.
10. **Documents once per ticket (D116).** A ticket's documents land in one commit when the ticket closes: the ticket file with its claim, status and comments; its design brief and ruling; the owner's answers; measurements; and status and contract-register changes. A ticket adds no build record: its `## Answer` and evidence say what it built (D161). A slice that changes a contract or needs the owner's decision does not wait for the ticket's close: the documents that record that decision (its entry in `DECISIONS.md` and the register change) reach `main` with the slice (D41, D113); the ticket's other documents still land once, when it closes.

## Consolidation comment

### 2026-10-07 — D96 pre-alpha fortress alignment

D96 authorizes this D89–D95 consolidation. The index now distinguishes C8's C9-backend first-action dependency, independent GUI-E parity and separate GUI-F producers, and records bounded presentation persistence without weakening operational history. Existing statuses, six Not-started contracts, D52's pending approval and unrun gates remain unchanged. Conditional edges retain their capability-specific meaning; this update neither closes the open attenuation/recovery/native-qualification work nor regenerates implementation tickets.

### 2026-10-08 — Ordinary service-loss procedure (D97–D102)

D97–D102 specify the ordinary service-loss and officer-recovery procedure that D96 left open (Core §13.11). The index now names its owners: C3's generic service-loss state, R1's grouped outage prompt, C8's outage Corps operation, owner stand-in and office handover, and C7's projections. Statuses, the six Not-started contracts, D52's pending approval and unrun gates are unchanged.

### 2026-10-20 — A Windows first release with portable code (D138)

D138 makes Windows the only host the first release needs. The following work follows the release:
- C10's Linux and macOS executors and qualifications (tickets 47–51);
- U2's A2 measurements on those hosts (tickets 68–70);
- GUI-E's macOS and Linux packages;
- the Linux and macOS parts of tickets 58, 123 and 129.

The code stays portable. The three-OS CI (D133) and the five-target static steps (D137) keep checking it, and C3's exit still needs all three CI jobs green. No other status or gate changes.

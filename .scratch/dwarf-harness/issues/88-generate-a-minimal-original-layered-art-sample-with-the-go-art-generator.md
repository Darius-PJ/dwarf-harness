# 88: Generate a minimal original layered art sample with the Go art generator

Status: resolved
Type: task
Published: 2026-10-08
Spec: [DwarfHarness system specification](../spec.md); feature: [fortress GUI specification](../../fortress-gui/spec.md)
Roadmap capability: GUI-F asset-pipeline input (B16 as amended by D103–D105; fortress spec §6)
Blocked by: 01

## What to build

Write the Go art generator, a development program kept in the repository, and use it to produce a small original layered sample with its frame metadata, proving registration, anchors, provenance and reproducible output before the importer is built. The owner reviews the generated map and character sprites before the generator code is approved.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Harness workloads remain testing-only until every C4 end-to-end, adversarial and declared-workload gate passes. Later containment, per-kind release and study approvals remain independent gates.

- The generator builds with the pinned toolchain and check command from ticket [01](01-prove-the-portable-toolchain-and-integration-check.md). It uses the Go standard library and, once each has its D29 record, any Go module from outside it that assists sprite generation (D105). It lives with the project's development tools, outside Core, the terminal and the GUI module, and needs no image editor or editor licence (D103).
- It is a development tool: it never ships in the GUI, never runs on a user's computer and makes no model call.
- All art comes from version-controlled code, pixel maps, palettes and seeds that agents write; no image-generation model, pre-existing character kit, copied Dwarf Fortress asset or third-party sprite is used, and neither the owner nor users draw or edit pixels.
- Review rounds may study open-source pixel-art and sprite-generation projects for technique and style (D104). None of their art is copied, and reused code follows the dependency rules (D29) and its source licence.

## Acceptance criteria

- [x] The generator deterministically produces a small dwarf part set as separate transparent layers covering every baseline slot (back accessory, body, shoes, legwear, torso clothing, hair/beard, headwear, front accessory), including a hat that occludes hair, skin/hair/clothing palette masks and the reserved overworld role overlay, on 16-pixel overworld and 64-pixel RPG grids.
- [x] The 64-pixel sprites are animation-ready in two views (D108): every part and the assembled dwarves exist straight on, as the still roster frame, and in three-quarter profile with an idle loop and representative role action loops. At least two example Corps show an emblem on a field of their colour, and every view and frame registers with the other layers.
- [x] Every part, variant and frame takes its shape from a pixel map kept in the repository: a text grid in which each character is one pixel. Code rules supply only colors, palette masks, combinations of variants and small seeded texture in rock and floor tiles, so a review comment changes only the parts it names.
- [x] The sample also contains a few rock, floor, wall and door tiles, one station, one stockpile, one rail segment, a dog, and a horse with wheelbarrow, each with a bounded set of motion frames.
- [x] The generator writes transparent untrimmed per-layer PNG frames, or an atlas with explicit source rectangles and offsets, plus JSON metadata giving each frame's rectangle, anchor and layer slot; re-running it with the same inputs, pinned toolchain and module versions reproduces the same files or a documented, explained difference.
- [x] The output's registration, anchors and offsets are inspected and recorded, together with the toolchain version and generator command, as evidence for the importer freeze.
- [x] Licence and provenance records identify the art as original project work produced by the recorded generator version, module versions, inputs and seeds.
- [x] The generator writes two contact sheets, each at 1x and at an integer zoom. The map sheet shows the 16-pixel tiles, props, animals and overworld dwarves in every role, plus a small sample room built from the tiles; the character sheet shows every 64-pixel part, variant, view and frame, plus assembled example dwarves in both views with their Corps markers.
- [x] The owner reviews both contact sheets, and agents turn his comments into changes to pixel maps or rules before they run the generator again. The generator code is approved only after he approves both sheets, and his approval is recorded under Comments.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 142, 143.
- Implementation decisions: 1, 2, 3, 4, 5, 58.
- Testing decisions: 1, 2, 3, 15, 20, 21.
- Fortress acceptance: FG09.

Canonical sections (resolved through the parent specification’s reading map):
- Fortress GUI spec §6 steps 1–3 and §12
- GUI roadmap fortress and RPG layer
- Decision log B16, D29, D45, D90, D91, D103, D104, D105, D108

## Answer

The Go art generator is built and approved. It lives with the project's development tools, builds with the pinned toolchain and check command, uses only the standard library and makes no model call (D103, D105). From hand-written pixel maps, a palette, colour choices, outfits, a room, animation timings, an example roster and seeds (D104), it renders an original layered sample: 16-pixel map sprites with role markers, tiles, props and animals; 64-pixel character parts in a straight-on still and a three-quarter view with an idle loop and worker and diplomat action loops (D108, D109); two example Corps, each shown as an emblem on a pennant of its colour; untrimmed per-layer frame strips with a draft manifest and a licence and provenance record; and two contact sheets at 1x and 4x with eight loop previews. Its output is byte-reproducible. The owner approved both sheets after three review rounds, and the build advisor approved the code; the assistant decisions of rounds 2 and 3 are recorded in B19. The approvals, digests and the importer-freeze record are under Comments.

## Comments

2026-10-08 — Published from the [fortress GUI specification](../../fortress-gui/spec.md) after the owner approved publishing tickets 87–129 in the consolidated breakdown review. These tickets join 01–86 in this tracker so one team works a single frontier. This adopts the decomposition for local publication only; it does not grant any separate implementation, contract-freeze, release or study approval.

2026-10-08 — The owner chose agent-scripted art (ready-for-agent) over human-authored art for this ticket and ticket [108](108-generate-the-complete-original-default-fortress-art-pack.md).

2026-10-08 — D103 rework: the owner approved a Go art generator in place of Aseprite (D103) and kept replacement packs. Retitled from “Generate a minimal original layered art sample through a pinned Aseprite CLI”; the criteria now name the generator instead of Aseprite's batch CLI and source documents. The ticket now waits for ticket [01](01-prove-the-portable-toolchain-and-integration-check.md), because the generator is project Go code that needs the pinned toolchain and the check command. This grants no separate implementation, contract-freeze or release approval.

2026-10-08 — D104 rework: the owner adopted the two proposed controls and widened the review (D104). Shapes now come from pixel maps, the generator writes contact sheets of the map and the character sprites, and the generator code is approved only after he approves both. Review rounds may learn from open-source projects without copying their art. Number and blockers are unchanged; this grants no separate implementation, contract-freeze or release approval.

2026-10-08 — D105 rework: the generator may now use Go modules from outside the standard library that assist sprite generation, each with its D29 record and a pinned version (D105); reproducibility and provenance now include module versions. Ticket [137](137-improve-the-generated-map-and-character-sprites-before-the-native-gui-exists.md) continues the review rounds after this ticket, before the native GUI exists. Number and blockers are unchanged; this grants no separate implementation, contract-freeze or release approval.

2026-10-09 — Claimed for wave 2 of the staged build. A designer drafts the implementation brief for the advisor's ruling; the coder then works on its own branch and worktree (D41).

2026-10-09 — Owner review, round 1. Reviewed sheets (sample at commit 1d7a91d; `contentSha256` fe44f979b28b99c4c53086db35fbbda44141ebe1e1f4efe947c23a8a6199e46a; generator `sourceSha256` 3d752ec15e5df03eecb1b725735a833c242cc9ceb355ae9adc666f983fd6bafa; toolchain go1.27.2; command `GOTOOLCHAIN=local CGO_ENABLED=0 go run ./tools/artgen`): map-1x f163d5369da2f3e9baddfd4b04d7726f52bc3006437de60c4a6fffb451551b8d, map-4x c2131423deb2fae1d56eb38833b026862137d02aaa3d20704bc0f11d8375aeb9, character-1x 5414479828d4e1dbf48ebb021bc48660fb4a1df35d4480cb0796c68bce3c26cf, character-4x 435038a723eac96c4694d8d5a2540f68389e6df130e045601a73fd91baf53984. The owner approved the map sheet only, noting for the ArtGen coder that the RPG character sheet needs animation-ready sprites: straight-on in the roster screen and an animated three-quarter view on each character's page showing its Corps and role; he kept the black hair unchanged and chose Deep as the default skin. The map sheet is approved; the character sheet is not yet. Round 2 makes the palette's default skin deep, which changes only the bare-body cells of the map sheet, and the owner confirms those cells together with the new character sheet.

2026-10-09 — The build advisor approved the generator code at commit 1d7a91d (code, tests, determinism, provenance, scope). Under D104 and D105 the code counts as approved only after the owner approves both sheets.

2026-10-09 — D108 rework: the owner asked for animation-ready character sprites in two views with Corps emblems and colours (D108). A new criterion covers them, and the character-sheet criterion now names views and Corps markers. Number and blockers are unchanged; this grants no separate implementation, contract-freeze or release approval.

2026-10-09 — Owner clarification (D109): the 64-pixel sprites carry no role trim, badge or crest; the page's role action loop and the roster's role text show the role, and the 16-pixel map sprites keep their role markers. Number and blockers are unchanged.

2026-10-09 — Owner review, round 2. Reviewed sheets (sample at commit c5ef178; `contentSha256` 7d21cdab34684db1b331c187746b96c8f800170813407c5b0569c1757c5bd60e; generator `sourceSha256` 68fb3804bf0af9ad12806a6ee938b93b2318b5e345fe6b2e5ac804a91de59726): map-1x b516ad3c81cba1ec545bf8b788f1df396f9d46eaf2e5d787a1b521fa7ec609ce, map-4x 01d663dc312e18fb340d254f83ca4bfc8fbdc1e564b8740918ef31b0afed1971, character-1x 65f1ef61526167c3875faad7ee0f4d287f97045431e0e939eb069e4a9bbcdd8b, character-4x 875ed7c6249a6e8ee08d7131b631c3b972adb1ad03f02ff2d38a76531d7c6879. Round 2 added the straight-on still and the three-quarter view with idle, worker and diplomat loops, two example Corps on pennants and eight loop previews, and deepened the default skin as he asked in round 1, which changed only the skin pixels of four cells in the map sheet's parts section. The owner confirmed the map sheet with the deep default skin and approved the character sheet, and asked for the pick, which hung from the belt during actions, to be stowed on the pack and for the diplomat to bow lower, bending at the waist.

2026-10-09 — Owner review, round 3. His two round-2 requests changed art data only (sample at commit 01ee6d4; `contentSha256` bf35fb2515ddf5d3761dd9d51080b13a4a03c8b9714aa8b045b9c0a2d7270a31; generator unchanged): the pick lies stowed across the pack in the five action frames, and the diplomat's bow frame bends from the waist in ten layers, so in that frame only the pennant pole crosses the hat brim. New digests: character-1x 66accfd0230784d1df55a711b52266855c1bf1214f9fadd8ae883099640d5cca, character-4x 649b0b5b019f42617915a0fba90110c7605abe6e2e60411b0b5f6bbf6c3a3826, and the miner's work, the scribe's bow and the carter's bow previews; the map sheets and their index, the four idle previews and the smith's work preview are byte-identical to round 2. The owner approved the stowed pick and the bow.

2026-10-09 — Approval record. The owner has approved both sheets, and the approved sample is commit 9ce39dd on the build branch. Its review fixes changed the style guide, one map's comment and the generator code, and no pixel: every image and preview, the sheet index and the draft manifest are byte-identical to 01ee6d4. Only the provenance record changed, a pixel-identical difference recorded here with both digest sets: c0b2086bdd8a609497d980c9b2d17686482ca0e689ca3bda93eb2ce3596eca09 to cc56978f15f8bf8f2ec9d9d7345cefb545ace6baf249d4b9bccdefe1e6c34dc2, with generator `sourceSha256` 68fb3804bf0af9ad12806a6ee938b93b2318b5e345fe6b2e5ac804a91de59726 to 82ba059fc79b3c027309663184af6c75ac75b37715b8cee68352386991ccfebd. Approved sheets: map-1x b516ad3c81cba1ec545bf8b788f1df396f9d46eaf2e5d787a1b521fa7ec609ce, map-4x 01d663dc312e18fb340d254f83ca4bfc8fbdc1e564b8740918ef31b0afed1971, character-1x 66accfd0230784d1df55a711b52266855c1bf1214f9fadd8ae883099640d5cca, character-4x 649b0b5b019f42617915a0fba90110c7605abe6e2e60411b0b5f6bbf6c3a3826. Approved previews: page-carter-act_diplomat 5f248e1c76a02439b6e51adb78d4691c8959332df47273959097bb627cf9e6ee, page-carter-idle 0ec3bd569cd5348a65603ae23f030fe88f13038b020f6fcce3e07447f3a857c8, page-miner-act_worker ea0034c231c41bcd34ff544205921219c949b2e8dfc91b64080a112ae9847f11, page-miner-idle c4c901a1678a092f4bc0f52d1157cba20fbc697fcc0538bd368c577948b79712, page-scribe-act_diplomat cef53b2142bc184c4124a613fb2dcf80bcd3e80119e605ea31d57b1137a0e96a, page-scribe-idle b9fb2c3d4970cb3317a26a9fa2aa1c5aab6353914390d0c4e9e6a706f4687fc6, page-smith-act_worker a7a4768679932153bd4883654166b439fed4f6db0bbabe68f14dc6c566703a62, page-smith-idle d4596666b222b60d9e2f55fb1ba81a370f0214145e15992a54bd9cd869ba1ae0. Provenance: `contentSha256` bf35fb2515ddf5d3761dd9d51080b13a4a03c8b9714aa8b045b9c0a2d7270a31; generator `sourceSha256` 82ba059fc79b3c027309663184af6c75ac75b37715b8cee68352386991ccfebd; toolchain go1.27.2; command `GOTOOLCHAIN=local CGO_ENABLED=0 go run ./tools/artgen`. The commit that reaches `main` is recorded with the merge.

2026-10-09 — Importer-freeze record (criterion 6), from the committed sample at 01ee6d4:

1. Sprites. `sample.json` lists 34 sprites, 57 images and 166 frames, all untrimmed.
   - overworld, 16×16, anchor (8,16), `idle` 2 (18 images): parts `back_accessory.pack`, `body.stout`, `shoes.boots`, `legwear.trousers`, `torso_clothing.tunic`, `torso_clothing.vest`, `hair_beard.braided`, `hair_beard.topknot`, `headwear.hat`, `front_accessory.pick`; `overlay.trim`; the 7 `badge.<role>`.
   - overworld, 16×16, (8,16), `idle` 1 (6): `tile.rock_a`, `tile.rock_b`, `tile.floor_a`, `tile.floor_b`, `tile.wall_top`, `tile.wall_face`.
   - overworld exceptions, 16×16, (8,16) unless stated: `tile.door` closed 1 + open 1; `tile.workbench` idle 1 + working 2; `tile.rail_ew` link 1 + traffic 2; `tile.stockpile` ready 1 + blocked 1; `animal.dog` idle 2 + running 2; `animal.horse_wheelbarrow` 32×16, anchor (24,16), rest 1 + walk 2.
   - front, 64×64, (32,64), `still` 1 (13): the 10 parts, `banner.pennant`, `emblem.crescent`, `emblem.mountain`.
   - three_quarter, 64×64, (32,64), `idle` 2 + `act_worker` 3 + `act_diplomat` 2 (13): the same 13 sprites. Exception: `tool.worker`, `act_worker` 3 only.
2. Strips. All 166 frame rectangles are [k×w, 0, w, h] (k = frame index along the strip, w×h = canvas); `sample.json` has no offset or trim field. All 57 PNGs are 8-bit indexed and non-interlaced, sized frames×w by h (overworld parts 32×16, horse 96×16, front 64×64, three_quarter 448×64, `tool.worker` 192×64). No exceptions.
3. Map sheet. `sheets/map-4x.png` (1296×1376) is `map-1x.png` ×4, pixel for pixel: tiles 16 cells, animals 7, parts 36 (18 layers × idle 0/1), roles 14, roles-varied 14, roles-gray 14, room 10×8 cells.
   - Registered: all 18 overworld layers go from idle 0 to idle 1 by one rule, rows 0–11 one pixel lower and rows 12–15 fixed (STYLE.md:72–74); no layer is offset against another.
   - Hat over topknot: the scribe's hat leaves no bun (row 0 blank); the smith's topknot shows it (4 px). Trim (8-px sash) and badge (top right; T, +, ring, X, Grand ones with a crest row) lie over every layer: 736 badge and 224 trim pixels in the 28 composites show the badge and role colours.
   - Tests: `TestHatOccludesHair` (render_test.go:47); `TestRoleMarkersReadable` (render_test.go:162); `TestEachLayerDrawsItsOwnFrame` (render_test.go:202), `TestMetadataDescribesImages` (output_test.go:141) and `TestInconsistentArtIsRejected` (input_test.go:718) for one canvas, anchor and frame list per view; `TestSheetsIndexEveryFrame` (sheet_test.go:87). No test asserts the idle 0 → idle 1 shift itself.
4. Horse and wheelbarrow. `animal.horse_wheelbarrow` is 32×16 with anchor (24,16), the bottom centre of its east cell. `room.txt:24`, `place 7 5 animal.horse_wheelbarrow rest 0`, puts its origin at room (96,80): columns 6–7 of row 5. The wheelbarrow (strip x 1–15) is in column 6, the cell west of the home cell (7,5); the horse (x 16–30) is in the home cell. The room on the map sheet shows exactly this; 258 sheet pixels equal the strip's.
5. Category gap. P7 (art-brief.md:812): “FS:136 lists rock, floor, door, station, rail and decor, but FS:134 names stockpile tiles, and walls fit none of the six.” Chosen, (a) (:814): “Record `wall` and `stockpile` as draft categories and flag the gap for ticket 107.” Ticket 107 decides the frozen set (:821). In the sample `wall` is `tile.wall_top` and `tile.wall_face`, `stockpile` is `tile.stockpile`, `decor` is unused. (Current spec lines: FS:138 and FS:136.)
6. Toolchain. `go version go1.27.2 windows/amd64`; `provenance.toolchain` `go1.27.2` (go.mod:5 `toolchain go1.27.2`); command `GOTOOLCHAIN=local CGO_ENABLED=0 go run ./tools/artgen`; `modules` `[]`; `sourceSha256` 68fb3804bf0af9ad12806a6ee938b93b2318b5e345fe6b2e5ac804a91de59726; commit 01ee6d4 on `build/88-art-generator`.
7. Views (`sample.json` `views`; durations from `animations.txt:5-7`); layers in draw order, slots = back_accessory, body, shoes, legwear, torso_clothing, hair_beard, headwear, front_accessory:
   - overworld: 16×16, (8,16), facing `front`; slots, overlay, badge; `idle` 2.
   - front: 64×64, (32,64), facing `front`; slots, banner, emblem; `still` 1.
   - three_quarter: 64×64, (32,64), facing `three_quarter_right`; slots, banner, emblem, tool; `idle` 2 (900, 600 ms), `act_worker` 3 (300, 300, 200), `act_diplomat` 2 (700, 900).
8. States (`three_quarter.states`). `idle` → `idle`; `working`/worker → `act_worker` with `tool.worker`; `working`/diplomat → `act_diplomat`, no tool. Orchestrator, griot, grand_orchestrator, grand_griot and grand_diplomat have no action loop.
9. Tools. `tool.worker` is the only tool (three_quarter only; none in front); the diplomat's state names none. `TestRoleToolOnlyDuringItsAction` (render_test.go:252): a role's composite differs from the role-less one only in that role's `act_<role>` frames, and only if its tool exists. The pick is the part `front_accessory.pick`, not a tool: held in idle 0/1, stowed across the pack in all 5 action frames (STYLE.md:98–101).
10. Corps marker. It is drawn after the 8 slots in front and three_quarter (render.go:109–150), so above every slot in all 8 RPG frames (`TestCorpsMarkerDrawnOverSlots`, render_test.go:335). Rule `checkEmblems` (validate.go:451–495) rejects an emblem pixel off the pennant's `B`/`b` field of the same view, animation and frame (test row “emblem off the pennant's field”, input_test.go:967); in the maps all 512 emblem pixels lie on it. The marker covers another layer only at the pack (front still, 38 px) and the hat brim in the bow (15 px), as STYLE.md:141–144 allows.
11. Character sheet. `sheets/character-4x.png` (1920×6704) is `character-1x.png` ×4: front 13 cells, three_quarter 14 rows (13 layers × 7 frames, tool × 3), corps 8, roster 4, roster-gray 4, page 18 (rows of 5, 5, 4, 4); rows level, 68-px pitch.
   - No layer jumps within a row: trousers and boots are identical in all 7 frames; idle 1 lowers pack, pennant, emblem, hair/beard, hat and torso 1 px with the legs fixed; raise and strike move pack, pennant, emblem, hair/beard and hat −1 and +1 px.
   - Bow (`act_diplomat` 1) against idle 0: head, beard and hat +7 px right and +7 down; pack +4/+4; pennant and emblem +2/+2; trousers and boots 0 (STYLE.md:121–124).
   - The front-still rows of STYLE.md:77–83 hold in the maps (crown 14, shoulder 30, arms 47, legs 48–55, feet 56–62, sole 63, hair/beard 13–46, bun 5, brim 16–20, pack 19–29). three_quarter idle 0 has the same rows, except the pick shaft's end (row 63; front still 58) and the pennant pole's end (row 38; front still 35).
12. Command 8. Step 1: exit 0 (`world/`, `outfits.txt`, `room.txt` identical to 1d7a91d). Step 2: only the mask comment, the three `skin.*` entries (4e2c1cff, 74462cff, 9e6a44ff) and the appended `corps.shadow 6a1a1eff`, `corps.base a8302cff`. Approved `map-1x.png` SHA-256 F163D5369DA2F3E9BADDFD4B04D7726F52BC3006437DE60C4A6FFFB451551B8D: equal. `mapdiff`, byte-identical to §6 step 6:
   ```
   map lines of index.tsv identical: true (102 lines)
   parts	body.stout idle 0	76 pixels
   parts	body.stout idle 1	70 pixels
   parts	front_accessory.pick idle 0	3 pixels
   parts	front_accessory.pick idle 1	3 pixels
   0 unexpected pixels
   ```
The nine tests cited above pass at 01ee6d4.

Commit 9ce39dd changes no sample file except the provenance record (generator `sourceSha256` 82ba059fc79b3c027309663184af6c75ac75b37715b8cee68352386991ccfebd), so this record holds for it. Two notes for ticket 107: no test asserts that a layer keeps its registration from frame to frame, so items 3 and 11 rest on row-by-row comparisons and on viewing the sheets; and no sample tool frame overlaps the pennant, so the tool's place above the Corps marker is proved with a test fixture only.

2026-10-09 — The build advisor approved rounds 2 and 3 of the generator code at commit 9ce39dd (code, tests, style rules, determinism and provenance), after review fixes that moved no pixel. With the owner's approval of both sheets, the generator code counts as approved under D104 and D105. The assistant decisions of rounds 2 and 3 are recorded in B19.

2026-10-09 — Effects on other tickets: tickets [107](107-compose-layered-dwarves-and-tiles-from-bounded-passive-asset-packs.md), [108](108-generate-the-complete-original-default-fortress-art-pack.md), [113](113-open-rpg-agent-and-corps-party-sheets-with-real-scoped-statistics.md), [117](117-randomize-once-and-customize-persisted-dwarf-appearance.md) and [137](137-improve-the-generated-map-and-character-sprites-before-the-native-gui-exists.md) gain cross-links from this closing, and the owner placed the choice of a new Corps's colour and emblem in ticket [125](125-draft-and-approve-a-new-corps-or-additions-on-one-rpg-creation-screen.md) (D110).

2026-10-09 — Merged: `main` moved by fast-forward to 184a0bc, after a rebase onto 756bb2c and a passing pre-merge check on that commit: all nine check steps, the generator's 17 tests, two byte-identical regenerations, and every sheet, preview and provenance digest equal to the approved ones. After the rebase, the approved sample commit 9ce39dd is 1725240. Ticket [137](137-improve-the-generated-map-and-character-sprites-before-the-native-gui-exists.md) can now start.

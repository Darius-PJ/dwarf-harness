# 163: Let an agent work in an ordinary folder

Status: resolved
Type: task
Published: 2026-12-28
Spec: [DwarfHarness system specification](../spec.md)
Roadmap capability: C3 file tools outside Git (D82, D206)
Blocked by: 160

## What to build

Let an agent work in an ordinary folder. Today every project must be a Git repository, and a change counts only after it has landed through required tests, so notes, documents and data in a plain folder are out of reach. After this ticket the owner gives a named agent a folder, to read or to change, and the agent works on the files directly. Nothing waits for a test or for the owner's approval.

## Start and authority gates

Publication and triage do not grant D52 approval, freeze a contract, advance roadmap status, or establish runtime, isolation, accessibility, capacity or usefulness evidence. Use the current roadmap gates and producer-owned specifications through the parent specification’s canonical reading map.

Respect the current status of all six contracts. Their owners may draft and build their own boundary as the roadmap permits; consumers and later producer families wait for the specifically required owner freezes. C1 completes with its F0 freeze request, not an assumed approval. No placeholder records, permissive substitutes, second authority stores or new contract boundaries are authorized.

Release 1's exit test has passed, so harness workloads are no longer held to testing (D182, D204). Later containment, per-kind release and study approvals remain independent gates.

- A design brief and a ruling come before code (D117). The capability itself needs no further approval from the owner (D206); the design still names every item the standing rules reserve to him, such as a breaking contract change, a new dependency, a key, an account, money or a change to his computer.
- Git projects keep their rule: `main` moves only through a landing that passes the required checks (D48, D73).
- Uses the scoped file tools' path, size and expected-content rules instead of a second set.
- Recorded events, frozen records and frozen codecs change only by addition. A new record family is frozen under D125 before code that writes it reaches `main`.
- Fields the design adds to the launcher protocol go in before ticket [54](54-attach-one-native-gui-to-a-live-core-and-recover-its-own-view-safely.md) requests its freeze, or as an additive change.
- Adds no new dependency without its D29 record.
- Each code slice's branch commit passes the three-OS CI (D133) before `main` moves to it (D153). Windows comes first; elsewhere the capability may refuse with a stated reason (D138).

## Scope boundaries

- Text files. Reading and writing office documents, PDFs and images is later work.
- It does not turn the folder into a repository and puts no file of its own in it.

## Acceptance criteria

- [x] The owner gives a named agent a folder from the terminal, to read or to change, and takes it away again. The folder needs no Git, and nothing is added to it. Proof: in the built program, `/tools give` gave Scout read and change and Builder read in a folder that is no repository, `/tools` listed them, and `/tools take` took Scout's change right; afterwards the folder held only its own files and what the agents had made. `TestFolderOwnerCommands` gives, lists and takes over a real local connection. A temporary file stands beside a file only while it is written, and after a killed write until the next start.
- [x] The agent lists, searches and reads files there and, with the right to change, creates, edits, renames and deletes them. The change is in the folder at once, without a test or an approval. Proof: in the built program, Scout listed, searched and read, then created a file in a new subfolder, edited, renamed and deleted, and the driver found each on disk before the next turn; `TestLoopFolderReadOnlyAgent` and `TestLoopFolderChange` cover them through the stand-in provider.
- [x] A write is refused when the file changed after the agent read it, so neither the owner's edit nor another agent's is overwritten unseen. Proof: in the built program, after an outside save Scout's write was refused and the file kept the outside edit, and `/cause` named the file and the reason; `TestFolderChangeIsCompareAndSwap` and `TestLoopFolderChange` cover it. The one instant between the last check and the change is in the Limits.
- [x] The agent cannot leave the folder by a relative path, a link or a junction. A folder that holds or lies inside the colony's own storage is refused, and a repository's own Git data inside a given folder stays out of reach. Proof: in the built program, paths out of the folder were refused as invalid or as not an ordinary file inside it, and nothing outside was read or written; gives of the colony, the folder holding it, AppData, the drive's top folder and the program's folder were refused. `TestFolderStaysInside` covers a junction to an outside file, `.git`, a hard link and a replaced folder.
- [x] Each change is recorded. The owner can see which files an agent changed and put back what a file held before, also after a deletion, up to a stated limit on what is kept. He is told when an earlier state is no longer kept. Putting a file back is refused when the file has changed since, as any other write is. Proof: in the built program, `/changes` listed every change with whether its earlier content was kept; `/restore` put back a deletion, a rename, an edit and a creation, needed nothing the second time, was refused over his own later edit and worked once he had moved his file away; after `/changes clear` it said the earlier content was no longer kept. The limit, 64 MiB or 4,096 copies, is stated at the give and in the README; `TestFolderRestore` lowers it and shows the oldest copy gone.
- [x] A host that is killed during a write leaves the old file or the new one, never a half-written one, and says afterwards which it was. Proof: in the built program, a host killed before the rename left the old file whole and the next window said so once; killed after it, the new file whole, said once; with his edit after the kill, the outcome was unknown and his file stayed. `TestFolderKilledWriteLeavesOldOrNew` kills a real process at both points, and `TestFolderRecoveryAfterStop` records each outcome once.
- [x] The documentation names files that run by themselves, such as a shell profile, as a risk of giving an agent the right to change a folder. Proof: the README's section on giving an agent an ordinary folder says so, and the give of `change` prints it as one of its three warnings (the built program).
- [x] The built program shows it on Windows in a folder that is not a repository, with two agents, one of which may only read. Proof: the run described in the Answer; Builder, with read only, read a file and was refused when it tried a change.
- [x] Every failure this ticket introduces reaches the terminal with a cause the owner can act on (D182). Proof: a refused give says what can't be given and what to give instead; each folder cause has its own line naming the file, the folder and what to do; a fresh window's `/cause` named the stale write's file and reason from the record; after a killed host the window said which file was in place (the built program). `TestFolderOwnerCommands` covers a bad path and a lost `/restore` reply.

## Answer

The owner gives an agent a folder by its path, `read` to list, search and read text files, `change` to create, rewrite, edit, rename and delete them. From the built program's run, with the folder's path shown here as `C:\Work\Notes`:

```text
>>> /tools give Scout change folder C:\Work\Notes
DwarfHarness: Scout: Given change folder "C:\Work\Notes". Scout can create, change, rename and delete text files in it. Changes go straight into the folder, without checks or your approval. Change does not include read.
DwarfHarness:   - What a file held before a change is kept in the colony, up to 64 MiB in all, so /restore can put it back. That includes files an agent deleted. /changes lists the changes; /changes clear drops the copies.
DwarfHarness:   - A file that another program runs by itself, such as a PowerShell profile or a startup script, is a risk: an agent that can change it can run code under your account.
DwarfHarness:   - Until landing checks run in the sandbox, code an agent writes in a Git project also runs under your account when you land it.
DwarfHarness:   Agents see it as "Notes", not where it is. It covers General work, Work, and contexts created later. It is offered from the agent's next turn. Capacity and spending limits are unchanged.
```

An edit; the stand-in answers each `Script …` message with fixed tool calls:

```text
>>> Script edit
Scout, Work: started
Scout, Work: read "2026/new.txt" in Notes
Scout, Work: edited "2026/new.txt" in Notes (change @932; /restore @932 puts the earlier content back)
```

A write refused after the file was saved outside:

```text
>>> Script stale
Scout, Work: started
Scout, Work: read "plan.txt" in Notes
Scout, Work: Scout didn't change "plan.txt" in Notes: the file isn't what Scout last read, the new name is taken, or the text to replace wasn't there exactly once. Nothing was overwritten; Scout has to read it again. See /cause @45.
```

The changes, and one put back:

```text
>>> /changes
DwarfHarness: @1188  Scout  Notes  deleted "old.txt"  earlier content kept
DwarfHarness: @1060  Scout  Notes  renamed "2026/new.txt" to "moved.txt"
DwarfHarness: @932  Scout  Notes  edited "2026/new.txt"  earlier content kept
DwarfHarness: @804  Scout  Notes  created "2026/new.txt"
DwarfHarness: Kept copies: 27 bytes of 64 MiB. /restore @N puts back what change @N replaced.
>>> /restore @1188
DwarfHarness: Put back: "old.txt" in Notes is as it was before change @1188. This is change @1670; /restore @1670 undoes it.
```

The first window after a host killed just after a rename:

```text
DwarfHarness: The last host didn't shut down cleanly. Work that was running then was cut off and won't restart. Check /spend for any money still reserved.
DwarfHarness: 2 turns were cut off and can't resume. Check /timeline before sending that work again.
DwarfHarness: Scout's change to "big.txt" in Notes was cut off when the host stopped. The new file is in place (change @2092).
```

Killed just before the rename, it said instead: `Scout's change to "big.txt" in Notes was cut off when the host stopped. The old file is in place; nothing was changed.`

- **Giving.** `/tools give Scout read folder PATH` or `change folder PATH` takes the full path of an existing folder. Core records the folder's real path and its identity on the disk; a folder later moved or replaced is refused until it is given again. The agent is told the folder's name and an ID, never where it is. `/tools take Scout change folder [PATH]` takes the right, in every folder when the path is left out, also when the folder is gone.
- **What can't be given.** A drive's top folder; the colony or an AppData folder, a folder inside one of them, or a folder that holds one; the program's folder or a folder that holds it; a repository's Git data or a folder inside it; a folder reached through a link or junction; and an online-only folder. A folder that holds a Git project can be given: only its Git data stays out of reach, so an agent with `change` there edits the project's checked-out files directly, without a landing.
- **Changing.** Each change goes into the folder at once, as one atomic rename or delete, after Core has compared the file with what the agent last read and kept what it held before. A write to a file that changed since is refused, and the file is left as it was. A write may create missing subfolders. Links, junctions, files with a second name and Git data inside the folder are out of reach.
- **Seeing and undoing.** `/changes` lists the latest 20 changes, newest first, with whether each one's earlier content is still kept; `/changes before @N` goes further back, and `/changes clear` drops the kept copies. `/restore @N` puts back what change @N replaced when the file still holds what the change left or its name is free. A restore needs no current right, is itself a change and can be undone.
- **A killed host.** At the next start Core looks at each interrupted change, records whether it went in, didn't or is unknown, removes its temporary file and retries nothing; the first window says which file is in place.

Giving, taking and listing spend nothing and raise no limit. Kept copies take up to 64 MiB in the colony. File names and contents an agent reads go to the model provider, as with project files.

Each folder give or take is an F3-160 group with the new rights `folder_read` and `folder_change` and the region kind `folder`; each change is a recorded intent and one final result, `runtime.folder_change_intended` and `runtime.folder_change_result` at submission schema 17, frozen as F3-163 (D211). The records hold paths, digests and sizes, never file contents. The first folder give closes the colony to older versions. The launcher draft became `DraftVersion` 2 and gained `folder.changes`, `folder.restore`, `folder.forget` and the event `folder.finished`; a window and a host of different builds now refuse each other at the handshake. The code is in [`internal/core/durable/folder_windows.go`](../../../internal/core/durable/folder_windows.go), [`internal/core/agents/folder_changes.go`](../../../internal/core/agents/folder_changes.go) and [`internal/core/terminal/changes.go`](../../../internal/core/terminal/changes.go); the [README](../../../README.md#giving-an-agent-an-ordinary-folder) describes the commands.

The proof ran the program built from 7b67dbc on Windows, in ordinary windows, with a stand-in for the model provider; no real provider was called. The folder was no repository; Scout was given read and change, Builder read only. All 39 checks passed in 340 s: gives of the colony, the folder holding it, AppData, the drive's top folder and the program's folder were refused, and so was a path that isn't a full one; Scout listed, searched and read, then created a file in a new subfolder, edited, renamed and deleted, each found on disk; a stale write was refused and the outside edit stayed; paths out of the folder were refused; Builder read and was refused a change; each kind of change was put back, a restore over the owner's later edit was refused and worked once he had moved his file away, and `/changes clear` dropped the copies and left the files; a take during a turn stopped the next change and kept the done one; a host killed before the rename, after it, and after it with an outside edit following left the old file, the new one and the outside edit, each said once; a fresh window's `/cause` named the stale write from the record; and f29640b, the last version before ticket 160, refused a copy taken after the first folder give and changed no record, while this build opened it. A copy taken before any folder give opened in both versions.

Limits:

- Only folders on a local NTFS drive on Windows can be given; on other systems the give is refused.
- A refused give lists what can't be given without saying which applied. Another colony's folder isn't recognised as protected, so don't give one.
- An agent works only on UTF-8 text without NUL bytes, at most 1 MiB a file. It can change only a file it could read whole, which with the turn's result limit means files up to about 64 KiB. A file that is read-only, hidden, a system file or encrypted, or has extra streams or permissions of its own, can't be changed.
- Kept copies can hold what an agent deleted. They are no backup: the oldest go first past 64 MiB or 4,096 copies, and `/changes clear` drops them all.
- A change that went in but can't be read back at once, as in a folder another program syncs, ends `unknown` and stops the agent's turn. OneDrive folders were not tried; online-only files are refused, never downloaded.
- `/restore` leaves folders that an agent's change created, and an interrupted change can leave an empty folder. Agents can't remove folders.
- If another program deletes or replaces the same file in the very instant an agent's change goes in, that program's version can be lost; a program that writes the file in place is held off.
- A temporary file `.dwarf-….tmp` can remain beside a file after a killed write until the next start removes it, and rarely after a stopped write whose removal failed.
- When two given folders have the same name, agents see the second as `Notes (2)`, and the number can change when an older folder is given again.
- `/changes` and each start read every change ever made, so they take longer as changes accumulate.
- If the reply to a give is lost, `/reconnect` says only that it was applied, without the warnings or the upgrade notice.
- After the first folder give, older versions refuse to open the colony, and their message suggests checking the colony's files, though nothing is damaged.
- A window and its host must be the same build; otherwise the window is refused at once and told that the host is another build.

The design, the reviews and the runs' evidence are in `c3-evidence/ticket-163-evidence.md`.

## Verification boundary

Exercise the actual consumer-visible boundary and effects named above. Preserve deterministic regressions for plausible permission, amount, ordering, identity, recovery and evidence failures. Mocks, source-text assertions, historical design experiments and passing builds do not establish runtime, native-platform, isolation or empirical acceptance.

## Specification coverage

- User stories: 25, 27, 30, 62.
- Implementation decisions: 1, 2, 3, 4, 11.
- Testing decisions: 1, 2, 4, 8, 20.

Canonical sections (resolved through the parent specification’s reading map):
- Core roadmap C3
- Core design §§2,7,13.5
- Decision log D48/D73/D82/D206

## Comments

2026-12-28 — Published by the owner's decision (D206), which gives agents this capability agent by agent and holds neither its building nor its use within a given right for his approval. It is tested and improved once it is in place. Release tier: Release 2. This freezes no contract and grants no containment, release or study approval.

2026-12-28 — Ticket [160](160-give-each-agent-its-own-tools-by-name.md) is resolved, so nothing blocks this ticket. `/tools` accepts only the rights in the launcher draft's list and checks them before sending, so the folder rights reach it once this ticket adds them there.

2026-12-28 — Designed and claimed. DesignerT163 wrote the brief, and fresh Fable advisor RulingT163 approved it with changes and no owner gate (D117). Its changes made it smaller and safer: one recorded intent and one final result for each change, with no fence that an unknown outcome would hold; a named temporary file instead of one deleted on close, which could vanish after replacing the file; kept copies without records; a restore that never overwrites later work; and five slices, one more than usual, because the change path alone fills one. A probe of the Windows calls came first. The project manager added six amendments, among them a cause for a missing file and checks of a file's permissions.

2026-12-28 — S1, 6664a73 (the F3-163 format): built by CoderT163S1 and approved with the freeze by ReviewT163S1; the project manager froze F3-163 (D125, D211). S2, 278c6e8 (native folder access): built by CoderT163S2 and approved by ReviewT163S2; S2b, 3b586f6, corrected six small points, among them file names of one character. Check 286 on 278c6e8 ended without a macOS runner; check 287 (run 52308745158) on 9a7ddf9, the stack with ticket [166](166-let-an-agent-work-through-its-task-list-without-a-message-per-task.md)'s last slices, succeeded on Windows, Linux and macOS, and `main` moved to it (D153).

2026-12-28 — S3, a4c7ac0 (rights and reading in Core) and S4, 2a3a9d8 (changes, kept copies, restore and recovery): built by CoderT163S3 and CoderT163S4 and approved by ReviewT163S3 and ReviewT163S4 with no blocking finding. Check 289 (run 52321622992) on 2a3a9d8 ended without a macOS runner and counted as no pass.

2026-12-28 — S5, cf8d8d2 (the owner's commands): built by CoderT163S5 and approved by ReviewT163S5 with no blocking finding. It also carried two leftovers of ticket [166](166-let-an-agent-work-through-its-task-list-without-a-message-per-task.md): a starting list turn no longer reads as needing recovery, and `contract/ledger`'s documentation names D210, D211 and the writers. The built program's first run passed 37 of its 38 checks, the miss being the driver's. S5b, 7b67dbc: the launcher draft's version 2, readable sizes and truer wordings, built by CoderT163S5. ReviewClose163 approved it with no blocking finding. Check 291 (run 52341069217) on 52fb6ae succeeded on Windows, Linux and macOS at attempt 1, and `main` moved to it (D153).

2026-12-28 — The proof in the built program passed all 39 of its checks on Windows in its third run (see the Answer).

2026-12-28 — Close review: ReviewClose163 required one correction, applied: the list of what can't be given had wrongly named a folder that holds a Git project, which can be given.

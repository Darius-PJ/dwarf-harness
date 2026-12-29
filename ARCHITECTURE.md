# Architecture

This file describes DwarfHarness's components, the one-way import layers, the packages, the ledger and its contracts, and how the tests are organised. The design documents in `docs/` hold the full design, and each package's documentation states its exact behaviour. Statuses are not repeated here: each step's is on the [status board](docs/ROADMAPS.md#status-board), and each contract's version and status are in the [register](docs/CONTRACTS.md#register).

## Components

| Component | Role | In this repository |
|---|---|---|
| Core | One authoritative Core per colony. It owns durable history, execution authority, workspaces, validated promotion, tasks, grants, accounting and communication. | In part: the packages under `internal/core/` |
| Launchers | `dwarf-harness` is the colony's host process and terminal program. One host runs per active colony and is the sole writer of its ledger. The GUI, `dwarf-harness-GUI`, attaches to it as a display client and starts it first when no host is running. Views talk to the host through the launcher protocol. | In part: `cmd/dwarf-harness/` runs the detached host and a plain line terminal over the unfrozen `contract/launcher/` draft; the GUI does not exist |
| Undercurrent | The environmental field layer. It derives a bounded, deterministic field from authorized evidence and gives agents permission-scoped impressions, never hidden content or instructions. | In part: the law format (`contract/law`) and the coupling graph (`internal/undercurrent/graph`, with `helpers/go-analyzer`). The field engine does not exist. |
| Routing layer | The Router prepares and prices model requests without becoming a second authority. It starts in shadow mode, observing requests without changing them. | Not yet: `internal/router/` and `contract/module/` do not exist |
| Native GUI | A native Fyne v2.8.1 display client with the fortress and RPG views. It sends only typed commands through the launcher protocol and never reads colony files. It will live in a nested `gui/` module, whose build may use cgo. | Not yet: `gui/` does not exist. `tools/artgen` generates its art sample. |

## Import layers

Imports run one way: `cmd` → `internal/core` → `internal/router` and `internal/undercurrent` → `contract` (D45). Step 5 of `tools/check` enforces the full table, which [`tools/check/boundary.go`](tools/check/boundary.go) encodes. Every package may also import the standard library and its own tree.

| Tree | May also import |
|---|---|
| `contract/...` | Nothing else |
| `internal/undercurrent/...` | `contract/...` |
| `internal/router/...` | `contract/...`; `golang.org/x/...` |
| `internal/core/...` | `contract/...`, `internal/router/...`, `internal/undercurrent/...`; `golang.org/x/...` |
| `cmd/dwarf-harness` | `internal/core/...`, `contract/...` |
| `tools/...` | `golang.org/x/...`, `honnef.co/go/tools/...`, `golang.org/x/vuln/...`: the tools that `go.mod` pins |
| `helpers/go-analyzer` | `golang.org/x/tools/go/packages` only (D132) |
| `gui/...` | `contract/...` |

The step also enforces four further rules:

- Only `internal/core/...`, `internal/router/...` and `internal/undercurrent/graph/...` may import `contract/ledger/appender` (D50).
- Only `internal/core/webread` and its tests may import `golang.org/x/net/html`. No other `golang.org/x/net` package may be imported directly (D218).
- A package that is in no row of the table fails, and so does any file that uses cgo (D28).
- The module and its test variants are listed once for each supported target (windows/amd64, linux/amd64, linux/arm64, darwin/amd64, darwin/arm64), because build constraints change which files each target sees.

No test-only dependency is recorded yet.

## Package map

| Package | What it is |
|---|---|
| `cmd/dwarf-harness` | The terminal program (D45): it starts or attaches to the colony's detached Core host and serves a terminal view over local IPC; positional setup commands review and apply the owner's configuration operations. |
| `contract/launcher` | The draft, unfrozen wire protocol between the terminal program and a colony's detached host. |
| `contract/ledger` | The `ledger-format` and `ledger-reader` contract: the on-disk encoding of a colony's history, the rules that verify it, and the read-only Reader through which every consumer replays it. |
| `contract/ledger/appender` | The `ledger-appender` contract (D50): the restricted way a producer adds records to one colony's ledger. Core's writer is its only implementation. |
| `contract/ledgerexport` | The draft owner evidence format `dwarf-harness/ledger-export`, version 1: a header, the selected and support records with their source provenance and whole commits, body descriptors and chunks, and a required footer with counts and the SHA-256 of every preceding byte, with a strict decoder that refuses an unknown version, a changed line or a missing footer. Not a ledger, backup or replay input, and not frozen; a change to its emitted schema or disclosure policy needs a new version. |
| `contract/law` | Loads and identifies the shared field law and the local validation policy (D47), independently of field execution. |
| `internal/core/agents` | Core's identities, private state, scoped authority, tasks and work projections, and the services built on them: the turn loop, paid calls, service loss and restoration, validation requests, landings, mid-turn checks, task lists, given folders' rights, changes, kept copies, restore and recovery, web reads from listed sites, and online service connections, pinned action rights, requests and ends. The ledger selects state; directory contents and mutable Markdown never select a revision or confer authority. |
| `internal/core/credentials` | Resolves the owner's configured credential sources once into owned, bounded memory; sources are host configuration, never agent input. |
| `internal/core/durable` | Core's narrow adapter to the operating system's file locking and directory durability (B3), and on Windows NTFS to a given folder: it opens the folder by its recorded identity, walks inside it without following links, reads and lists within bounds, and makes each change as one atomic rename or delete after a last check. On other systems the folder operations refuse. |
| `internal/core/gitprocess` | Owns the workspace's Git child processes, each in its own Windows Job; not an agent execution capability. |
| `internal/core/graphfoundation` | The explicit Core-to-graph wiring boundary: its artifact reader reads Git objects through the workspace service, and its appender is the ledger store itself. |
| `internal/core/host` | Composes and owns one colony's detached Core, holding the ledger writer's claim before it publishes an owner-authenticated endpoint. Owner inspection queries, `tools.*`, `services.*`, `task_list.*`, `folder.*` and diagnostic mode belong to each connection, outside the Session command union; quiesce drains their readers before closing the Store. At start it recovers interrupted folder changes before the turn loop, and the first window that asks gets their report. |
| `internal/core/inspection` | Read-only owner inspection: the timeline, retained-output, cause, spend, task, storage and export queries behind the terminal's owner commands. The ledger queries read at one fixed durable height in bounded forward passes and pages; record rows keep recorded provenance and B5 sealing and pass one allow-listed projection, with Core's credential veto before any local detail or body text. It reads bodies without pinning them, takes private objects, money, task facts and the storage roots only through Core's owner adapter, walks storage read-only through `winexec`'s passive helpers, and has no appender, provider or check launcher. |
| `internal/core/launcherclient` | A Session and separate typed owner calls (inspection, `tools.*`, `services.*`, `task_list.*`, `folder.*`) over one authenticated owner-local connection to the host; bounded scan continuations do not depend on the event stream, and closing it detaches only. |
| `internal/core/ledgerstore` | Core's store for one colony's ledger (D50): the colony directory and its `colony.json`, the writer lock, the sequencer, the writer and recovery behind `appender.Appender`, the body store with its pins and explicit collection, and command identities. |
| `internal/core/localipc` | The owner-local native endpoints, peer checks, advisory discovery and detached spawning; only the colony claim holder may listen or publish. |
| `internal/core/online` | A bounded MCP tools exchange over `webread`'s verified HTTPS connections: fresh session, complete catalogue and at most one authorized call. It owns no grants, credential sources or ledger records. |
| `internal/core/providers` | Record-free Anthropic and OpenAI profiles, sealed requests, exact pricing, one-shot HTTPS transport and bounded response interpretation. |
| `internal/core/session` | Core's in-process Session seam (ticket 15): a closed command union with durable-sequence results, `Since`/`Wake` events carrying recorded identities, bounded live text and `FinalText` for a finished turn's durable answer. Closing a Session detaches its views; it neither cancels turns nor stops Core. |
| `internal/core/setup` | The owner's reviewed configuration operations and the F3-150 configuration fold; it grants no authority and never calls a provider. |
| `internal/core/terminal` | The terminal program's strict settings and command parsers and its line terminal over Core's Sessions, with a separate owner Inspector for `/timeline`, `/more`, `/output`, `/cause`, `/spend`, `/tasks`, `/storage`, `/export`, `/diagnostic on\|off\|status` and `/help inspect`. Ordinary output names the agent and context each message is bound to, and message numbers and `/details` lead back to the IDs; the log format prints short IDs for scripts. `/timeline` tells recorded history newest first in the same words, with the names recorded at the time and routine records counted, and `/timeline details` shows the technical rows; the log format keeps the earlier view. `/land` uses Core's prepared target and checks unanswered requests without replay; `/land cancel` names one landing. `/tools` gives, takes and lists an agent's rights by name and looks up a lost change without sending it again. `/continue` turns an agent's task list on within the owner's turn, time and money limits, turns it off, stops or resumes it and shows its status; a message refused during a list turn is kept and sent once when the turn ends. `/tools` also gives and takes a folder by its path, `/changes` lists folder changes and with `clear` drops kept copies, and `/restore @N` puts back what change @N replaced, looking a lost reply up without sending it again. `/tools` also gives and takes websites, with one confirmation for all public websites, and an online service's exact actions after a preview and a confirmation; `/services` connects, looks at, lists and disconnects online services. Inspection uses recorded provenance, never a current-turn guess. Provisional live text precedes the durable final answer; exiting detaches the view. It imports only `internal/core/session`, `internal/core/workspace`, `contract/...` and the standard library. |
| `internal/core/validation` | C4's synchronous Windows validation engine, with two entrances, the landing gate's run and the mid-turn run, and one backend: each check gets a private copy, Go builds the tests and converts their output on the host, and every project test runs in `winexec`'s sandbox, with no retry outside it. It appends no records, grants no authority and cannot promote a workspace. |
| `internal/core/webread` | Reads one untrusted web page for Core: it checks each hop's site through Core's callback before the lookup and again on the connection, connects only to the address it checked, refuses local answers for a name, verifies certificates without fetching from an address a certificate names, and turns HTML into plain text with the `golang.org/x/net/html` tokenizer. Its `Exchange` makes one authenticated HTTPS request on the same path for `internal/core/online`. It owns no grants or ledger records. |
| `internal/core/winexec` | Runs one authorized Windows executable in a fresh AppContainer with zero capabilities and in a non-breakaway Job. A Core-internal OS adapter; on other platforms it refuses without effects. |
| `internal/core/workspace` | Core's registered Git workspaces, bound private scratches, exact capture, bounded checkpoints and integration generations. It writes the F2-05 to F2-09 records through the colony store and accepts no promotion. |
| `internal/undercurrent/graph` | U3's artifact and module analysis, strict replay and explicitly driven durable worker. It depends on contracts, never on Core. |
| `tools/check` | The check (D42), run as `go run ./tools/check`. |
| `tools/artgen` | Renders the DwarfHarness art sample from text pixel maps. A development tool: it never ships and makes no model call. |
| `helpers/go-analyzer` | The separate, pinned Go dependency resolver (D132). The harness builds it; an analyzed repository or a test never does. |

Online service connections and rights are distinct. The owner names a
Windows credential target with `/services`; `/tools` previews the exact
action versions and returns that selection on confirmation. `agents`
checks the grant and refreshed catalogue before committing a request and
consuming its single send permit. A recorded end joins the tool result;
recovery closes an unmatched request as unknown without network traffic.
The launcher (since draft 5) carries the same receipt to the live window and
owner history. Only an owner inspection of the verified result can request
the stored sanitized answer independently of the agent's right to see it.

A sandboxed command needs both the agent's `commands` right and read access to
the chosen directory. Core admits one at a time per colony. `agents` records
the request; `winexec` runs on a private copy in a Windows AppContainer without
network capabilities, under a named Job. Only after confirmed closure can a
natural exit produce a return manifest. Core checks authority and the copied
content per file, applying changes to project scratch or recording individual
folder changes. The command end is the tool's receipt. Recovery reconciles
unfinished records and retained copies without running or returning work again.

The launcher uses the durable request sequence to group folder changes, list
their files, restore them individually or together, and select the agent's
untrusted output under the inspection credential guard. Live events and
history project the same owner notices; a group restore has per-file receipts,
not one atomic result.

## The ledger

Each colony has one durable history: one append-only log, written only through one Core-owned appender.

- **Records.** Each record is one line, `lowercase_hex(SHA-256(json)) TAB json LF`, where `json` is one compact UTF-8 JSON object. Its envelope carries the colony sequence, the commit's ID, the record's position in its commit and the commit's size, the previous record's hash, the event time, the colony ID, the record type and the type version. Readers check the bytes as stored and never re-marshal them.
- **Bodies.** A record names the bodies it references in the colony's body store in its optional `body_refs` key, a strictly ascending set of SHA-256 digests. That key holds the record's only body references.
- **Appending.** Callers hand drafts to the appender. The writer assigns sequence, hash, time, colony and commit, so a caller can neither write ledger files nor choose sequences. An append is acknowledged only after its commit is completely written and durably flushed; otherwise it fails with `ErrRefused`, `ErrPoisoned`, `ErrUncertain` or `ErrClosed`, each saying what became of the commit. `internal/core/ledgerstore` is the writer.
- **Durability.** `internal/core/durable` locks files and flushes directories. It makes no power-loss guarantee: it relies on the file system and the device honouring their flushes.

### Record contracts

A contract is a Go package under `contract/` that uses only the standard library, with golden samples for every version of every record or message type it defines, and an entry in the [register](docs/CONTRACTS.md#register). The register has seven:

| Contract | Package |
|---|---|
| `ledger-format`, `ledger-reader` | `contract/ledger` |
| `ledger-appender` | `contract/ledger/appender` |
| `law-format` | `contract/law` |
| `launcher-protocol` | `contract/launcher` |
| `ledger-export` | `contract/ledgerexport` |
| `context-module` | `contract/module`, not created yet |

For the contract packages, the package documentation is the format; see [`contract/ledger/doc.go`](contract/ledger/doc.go) and [`LEDGER-USER-NEEDS.md`](LEDGER-USER-NEEDS.md). The ledger's record catalogue grows in families: F0 holds the ledger's own records, F2 the workspace and promotion records, F3 the agent runtime's records and F-U3-61 the coupling graph's. Components use a family only after it is frozen, and consumers build only against frozen contracts. A frozen contract changes only by addition: new optional fields, new types, and new type versions with upgraders. A breaking change needs a decision entry that lists every step it affects.

## Tests

The specification's testing decisions shape the tests: they go through each producer's public boundary and assert behaviour, such as permissions, durable effects, state transitions, ordering, boundaries and recovery, not wiring. Where their effects are the subject, tests use real temporary stores, Git repositories and child processes. Time-dependent tests in `ledgerstore` and `workspace` use `testing/synctest`. The check runs every test with caching off (`-count=1`) and a 30-minute limit per package; `internal/core/agents` runs as two halves with that limit each (D198), and on hosted Windows the check runs as two jobs, the agents halves and everything else (D199).

- **Goldens.** `contract/ledger/testdata/` holds golden logs for the F0, F2, F3, F4, F7 and U3 families, `contract/law/testdata/` holds golden laws and validation policies, and `contract/ledgerexport/testdata/v1/` holds the draft export format's golden file. A test fails when an encoding differs from its stored golden. The ledger goldens are regenerated with `-update` only for an intended format change.
- **Fuzz targets.** Plain `go test` runs only their seed corpora; a fuzzing run uses `go test -fuzz`.

  | Package | What the fuzz targets cover |
  |---|---|
  | `contract/ledger` | Checking logs that are truncated, torn or corrupted; decoding each F2, F3 and U3 payload family |
  | `contract/law` | Loading field laws and validation policies |
  | `internal/core/agents` | Replay of each record group the agent service writes (private, scoped, review, paid, service, eligibility, registration, continuation and loop); loop inputs, transcripts and model tool arguments |
  | `internal/core/gitprocess` | Decoding the Git process fence and slots |
  | `internal/core/providers` | Provider profiles, request encoding, SSE streams, money and failure interpretation |
  | `internal/core/terminal` | Terminal settings and command JSON |
  | `internal/core/winexec` | Decoding the executor's persistent fence |
  | `internal/core/workspace` | Parsing Git's output and the capture inputs; CRLF streaming |
  | `internal/undercurrent/graph` | The SQL subset, graph-helper responses and replay prefixes |
  | `helpers/go-analyzer` | `go version` output and helper requests |

- **The race step.** Step 7 runs every test again with `-race`, `CGO_ENABLED=1` and `CC` set to the platform's C compiler: on Windows, the pinned clang that `DWARF_CC` names. A test can read the `race` build tag; `internal/core/graphfoundation` uses it to skip one production-scale test under the race detector, where a scaled test covers the same behaviour.
- **Windows-only tests.** Files named `*_windows_test.go` run only on Windows. They test the executor in `internal/core/winexec` and Windows behaviour in `cmd/dwarf-harness`, `agents`, `credentials`, `durable`, `gitprocess`, `graphfoundation`, `ledgerstore`, `localipc`, `validation`, `webread`, `workspace`, `internal/undercurrent/graph` and `helpers/go-analyzer`.
- **Native tools.** Tests that need the Go dependency resolver, installed Python, Node or TypeScript, or the approved Python interpreter for real Python validation rows skip, with their reason, when the variables naming those tools are unset. The check's tests step builds `helpers/go-analyzer` and sets its variables; the [README](README.md#building-and-checking) lists the others.

## Design documents

| Area | Documents |
|---|---|
| Order, dependencies and status | [`docs/ROADMAPS.md`](docs/ROADMAPS.md), [`docs/CONTRACTS.md`](docs/CONTRACTS.md) |
| Whole system | [`.scratch/dwarf-harness/spec.md`](.scratch/dwarf-harness/spec.md), [`GLOSSARY.md`](GLOSSARY.md) |
| Core and launchers | [`docs/DESIGN-CORE-AND-LAUNCHERS.md`](docs/DESIGN-CORE-AND-LAUNCHERS.md), [`docs/ROADMAP-CORE.md`](docs/ROADMAP-CORE.md) |
| Validation | [`docs/RESEARCH-ADMISSIBLE-VALIDATION.md`](docs/RESEARCH-ADMISSIBLE-VALIDATION.md) |
| Routing layer | [`docs/DESIGN-ROUTING-LAYER.md`](docs/DESIGN-ROUTING-LAYER.md), [`docs/ROADMAP-ROUTER.md`](docs/ROADMAP-ROUTER.md) |
| Undercurrent | [`docs/DESIGN-UNDERCURRENT.md`](docs/DESIGN-UNDERCURRENT.md), [`docs/FIELD-PHILOSOPHY.md`](docs/FIELD-PHILOSOPHY.md), [`docs/ROADMAP-UNDERCURRENT.md`](docs/ROADMAP-UNDERCURRENT.md) |
| Native GUI | [`docs/ROADMAP-GUI.md`](docs/ROADMAP-GUI.md), [`.scratch/fortress-gui/spec.md`](.scratch/fortress-gui/spec.md), [`tools/artgen/STYLE.md`](tools/artgen/STYLE.md) |

The design documents record requirements and proposals, not what is built. The package documentation describes the code as it is.

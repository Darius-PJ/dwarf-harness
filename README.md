# DwarfHarness

DwarfHarness is a persistent colony of agents, inspected and operated through terminal and fortress views. It runs locally and is written in Go.

One authoritative Core per colony owns durable history, execution authority, workspaces, validated promotion, tasks, grants, accounting and communication. The Router prepares and prices model requests without becoming a second authority. Undercurrent derives a bounded, deterministic environmental field from authorized evidence and gives agents permission-scoped impressions, never hidden content or instructions. A terminal program and a native GUI control and inspect the same Core through one launcher protocol; in the GUI's fortress, each agent is drawn as a dwarf.

The aim is a colony that can deliver real work without giving up private context, explicit authority, bounded spending or trustworthy evidence that work passed. Parallel work must not turn into a shared mind, an unbounded queue of model calls, or claims that work passed because a model said so.

[ARCHITECTURE.md](ARCHITECTURE.md) describes the components, the package layers and the tests. [GLOSSARY.md](GLOSSARY.md) defines the domain terms.

## Status

DwarfHarness is pre-release. Nothing has been released. The `dwarf-harness` host and terminal program can create and configure a colony through explicit owner review and approval; the native GUI does not exist. This repository holds the contract packages, part of Core and of Undercurrent, the terminal program, a Go dependency resolver and the development tools, each tested on its own.

Release 1's exit test passed on Windows, and the owner recorded the pass on 2026-12-26, so real work on his repositories may begin (see the [release tiers](docs/ROADMAPS.md#release-tiers)). The test ran on a copy of one of them, with a small standard-library unittest check added; pytest suites are not supported yet. Later containment and layer-release gates still apply. Each step's status is on the [status board](docs/ROADMAPS.md#status-board).

Setup and terminal turns are separate operations. Setup never starts a turn or sends a model request. The owner's Release 1 exit test ran turns on OpenAI through this program (17 model calls started; 15 answered, and the test cut off the other two on purpose). An earlier owner-authorized live drill ran one tool turn through Core's Session in a test driver (`gpt-6-luna`; two calls; one tool). Anthropic has run only against loopback. The program proves neither step C3's exit nor any capacity, latency or isolation figure.

The first release needs only Windows. The code stays portable, and the check also runs on Linux and macOS.

## Terminal conversation

`dwarf-harness --colony-dir C` opens a window on a managed colony, starting
its host if needed. Use `--attach` to connect without starting a host.
The window and host must be from **the same build**. Before switching builds,
let work finish, then type `/shutdown` in a connected window or run
`dwarf-harness --colony-dir C --shutdown` with the host's build. `/quit`
only closes the window. If the old program is gone and there's no connected
window, sign out of Windows or restart the computer. Don't delete the host's
claim or the colony.

For example, with two agents and two contexts each:

```text
DwarfHarness: Connected.
  Scout: General work, Work
  Builder: General work, Work
  You're talking to Scout, General work. Type a message, or /help.
  To switch: /context Scout/Work
```

`/help` lists the contexts enabled in your window:

```text
DwarfHarness: Help
  Type a message to send it to the agent you're talking to.
  /context Agent/Title   talk to another agent or context
  /status                what the current turn is doing, or the last one
  /final                 show the last recorded answer again
  /cancel                stop the running turn
  /land [Agent/Title]    land a context's change if its required checks pass
  /land cancel [Agent/Title]   ask to cancel a running landing
  /tools [Agent]         list rights, or /tools give|take Agent RIGHT [in PROJECT]
                         Rights: read, change, checks, tasks, finish, web, commands.
  /tools give Agent read|change folder PATH   give access to an ordinary folder
  /tools take Agent read|change folder [PATH]   omit PATH to take it in every folder
  /tools give Agent web SITE|all   list one site or ask for all public websites
  /tools give Agent search [using MODEL]   search the agent's listed sites
  /tools take Agent search         stop the agent searching the web
  /tools confirm | /tools cancel   answer the all-websites warning in this window
  /tools take Agent web [SITE|all]   omit SITE or all to take every web right
  /tools give|take Agent commands   run programs in a sandbox, without network
  /changes [Agent] [before @N]   list the latest 20 folder changes
  /changes @N [before @M]   files changed by command @N
  /restore @N   put back one change or a command's files
  /output @N   read command output or a stored service answer
  /changes clear         drop all kept copies without changing your files
  /continue on Agent 8 30m $2.50   work through assigned tasks within all three limits
  /continue off Agent    finish this turn only; /continue stop Agent cancels it
  /continue resume Agent   go on with what is left
  /continue status [Agent]   show the list and limits; /continue uses the selected agent
  /service Agent         whether an agent's model service is available
  /outages               current provider outages
  /spend                 money spent and money still reserved
  /details [@N]          IDs for a message; /details on adds IDs outside the timeline
  /timeline [details] [@N|JSON]   recent events, newest first; /more goes back further
  /timeline {"from":"2026-01-01","until":"2026-02-01"}   January in UTC for the selected agent
  /cause /output /tasks /storage /export   history and saved output; see /help inspect
  /send JSON             send a raw command
  /reconnect             connect again after the connection is lost
  /shutdown              stop the host; running work is stopped
  /quit                  leave this window; the host keeps running
  Contexts: Scout/General work, Scout/Work, Builder/General work, Builder/Work
```

Agent names ignore case. Copy the title after the slash exactly, spaces
included. Duplicate titles get numbers such as `Work (2)` for this window.
If a name, number or ID could mean more than one thing, nothing is sent.
Use a listed choice such as `/context @21`. Switching contexts changes where
you send the next message, not who gets credit for earlier work.

Bare `/service` checks the selected agent. `/status`, `/final` and `/cancel`
also take `Agent/Title`, a turn UUID or a reference to a turn message (`@N`).
Without a turn ID they use the running turn the window has seen in that
context. With none running, `/cancel` does nothing; `/status` and `/final`
look for the last ending. `/service` still accepts an agent UUID, and
`/context` still accepts an agent UUID and a context UUID separated by a space.

`/details` or `/details @N` shows the available IDs and revisions and gives
you a fresh `command_id` for `/send`. It sends no work. `/details on` adds
IDs automatically outside the timeline without making new command IDs;
`/details off` stops it.
References cover the last 256 messages in this window, not lines of text.
They survive `/reconnect`, not closing the window. They grant no permission
to read content.

`Scout, Work says:` marks agent text. `Scout, Work:` marks a report about
the work. A tool's path is what the agent requested, not proof of what
changed. In a narrow window, long lines wrap without a new label. Wrapped
agent text can look like the start of a new message. Widen the window to
check where the line begins. There is no color or separate screen.
Live text is not a recorded answer. If it ends
with the exact nonempty answer, the window doesn't repeat it. Otherwise
it shows the whole recorded answer; `/final` asks for it again.

Time and cost can be incomplete or unknown if you attach late, miss updates
or lack a call's price. A reservation is not a charge. Check `/spend` for
money still held. A broken connection doesn't cancel the host's work.
Queued commands aren't resent. A command already sent may have taken effect:
reconnect and check `/status` or `/timeline` before sending it again.

The default is `--terminal-format=plain`, even through a pipe. A script that
reads the technical lines with short IDs must request them explicitly:

```text
dwarf-harness --colony-dir C --attach --terminal-format=log
```

The choice applies to this invocation only. It also works with
`--host --no-terminal` and `--shutdown`, not with setup commands. A script
and a plain window can use the same host.

### Landing a change

When the agent has finished, type `/land` in its context, or name it from
anywhere: `/land Scout/General work`. The window asks to land the change,
then reports the result. Only `LANDED` confirms it moved to `main`. A failed
test names the check and shows how to read the output and ask again after a
fix. No working copy means there's nothing to land. With copies in several
workspaces, use `/send` to specify one.

To stop a landing, type `/land cancel` or `/land cancel Scout/General work`.
If several are running there, nothing is cancelled. Use the printed command
such as `/land cancel @17` to pick one. It still refers to that landing if
you switch contexts.

If the answer is lost, type `/reconnect`. This window checks the original
request; it never resends it. Until the answer is known, `/land` and
`/land cancel` for that context only check; `/land cancel @N` still cancels
the landing it names. Closing the window forgets the unanswered request.

#### What happens at a landing

On Windows, each check gets a private copy of the change. Python tests and
Go test binaries run in an offline sandbox. Files they create or change
don't go back into the project. There's no retry outside the sandbox.
The same rules apply to automatic checks, checks you request and attempts
to reproduce a failure. Checks during a turn don't count for landing.
On Linux and macOS checks can't start.

Git, Go builds (including the empty test Go runs to prepare its cache)
and Go output conversion still run under your account. The compiler
reads project files and the converter reads test output. The sandbox
isn't qualified against hostile programs. Tests can read files open to
all Windows app packages and may see your Windows user name. They can
also fill the disk. Keep the colony private. Before giving web access to
an agent that edits a project, make sure all that project's landing tests
run in the sandbox. Check each project separately. The program doesn't
enforce this order.

#### What can go wrong and how to fix it

Use `/timeline` to see what ran. For a check with recorded output, use
`/diagnostic on`, then `/output @N diagnostic` with the number shown.
A test failure alone doesn't tell you whether the sandbox caused it.

In Windows trials ordinary Go builds couldn't open `NUL` in the sandbox.
That's why Go builds outside it. A child program that leaves a stream
unspecified may also try to open `NUL`. Give it explicit input, output
and error streams. A test can fail if it needs to resolve a real path,
uses long Windows paths, calls an unavailable program or needs files or
a network service outside the copy. Keep paths short and include offline
test data.

Messages Python prints at startup count toward the output limit. The
first Go check can take longer while Go prepares its cache and output
converter. Adapt the project or review its approved limits. You can't
skip a required check at landing.

#### Before upgrading

Stop the host and back up the colony if you might need to go back.
Once a new build records its first check request, older builds can't
open the colony, even if the test never starts. An automatic check, a
resumed landing, an explicit check or a reproduction can do this before
you type `/land`. Giving a right isn't this upgrade.

### Giving and taking tools

Use these commands while the host is running:

```text
/tools
/tools Agent
/tools give Agent RIGHT [in PROJECT]
/tools take Agent RIGHT [in PROJECT]
```

`/tools` lists every registered agent. `/tools Scout` shows just Scout.
Agent names ignore case. Project names must match exactly. Each row says
which contexts have the right. Brackets show a narrower path or only part
of a right. `set up separately` lists other permissions; use `grant issue`
with the host stopped for finer grants.

- `read` lets the agent read and search files in its copy of the project.
- `change` lets it write and edit files. It doesn't give `read`.
- `checks` lets it run the project's configured checks.
- `tasks` lets it inspect, start, wait on, resume, submit and cancel assigned
  tasks.
- `finish` lets it mark its own submitted tasks as done. That is the agent's
  word, not a review; a review asked for first must still pass.
- `web` lets it read pages from sites you list, as described below.
- `search` lets it ask OpenAI to search those sites. It doesn't list any sites.
- `read service` and `change service` let it call specific actions at a
  connected online service. Neither right includes the other.
- `commands` lets it run programs without network access on a private copy
  of a directory it may read. Don't name a project for this right.

Don't name a project for `tasks` or `finish`. With `finish`, Scout can
close a task before anyone asks for a review. `/tools take Scout finish`
also removes the right to complete tasks from grants made during setup.
Scout can no longer decide a pending review it owns. If Scout requested
the review or must decide it, the task stays blocked until you replace
the review, cancel the task or reassign it.

For example, `/tools give Scout read in "Field notes"` covers the whole
project in all of Scout's contexts, including ones created later. Use the
repository's folder name, or its full path if names collide. Double quotes
are optional, even with spaces. You can omit the project when giving a
right if there's only one project. The tool is offered from the next turn.
An agent given a right in a project is told its folder name and project ID.
Capacity and spending limits don't change.

`/tools take Scout read` takes away reading and searching in **every**
project, even from finer grants. Add `in PROJECT` to limit the change to
one project. A single grant spanning several projects can't be split this
way. The next call is refused even during a turn; earlier work isn't undone.
If a call is already in progress, the turn may stop with `authority_lost`
instead of reporting a refused call.

If Scout passed the right on to another agent, that agent loses access
through Scout too, even though the reply mentions only Scout. A later
`grant issue` can give the operation back.

An older grant to read a whole project can also allow checks. The list
marks these as `comes with reading`. Taking `read` stops those checks
unless another grant allows them. A new `read` right doesn't give `checks`.

**The first change upgrades the colony.** Older versions of dwarf-harness
can no longer open it. Listing rights doesn't upgrade it. The first time
you give or take `finish`, versions that don't know `finish` can no longer
open the colony either. If an earlier `/tools` or `/continue` change
already upgraded the colony, there's no second warning for `finish`.

If a reply is lost, type `/reconnect` in the same window. It checks what
happened without sending the change again.

**Python tests and Go test binaries run in an offline sandbox. Git, Go
builds and Go output conversion still run under your account.**

### Letting an agent read websites

Start with one site. For example, `/tools give Scout web https://example.org`
allows every page at that exact site, not `https://www.example.org`,
`http://example.org` or `https://example.org:8443`. A site is `http://` or
`https://`, a host name or address, and an optional port. You can end it
with `/` but not a page name, query or fragment. The default ports are 80
for HTTP and 443 for HTTPS. Don't add `in PROJECT`: the right covers all
the agent's contexts, including future ones.

```text
/tools give Scout web https://example.org
/tools give Scout web all
/tools confirm
/tools Scout
/tools take Scout web https://example.org
/tools take Scout web all
/tools take Scout web
```

`web all` means **all public websites on any port**. The warning sends
nothing. Type `/tools confirm` in that window to give the right once, or
`/tools cancel` to leave things as they are. Another command, a message or
a disconnect drops the request. `confirm` and `cancel` are command words.

Listed sites and `all` are separate. Taking one site doesn't stop Scout
reading it as a public website while `all` is held. Taking `all` leaves
the listed sites. Taking `web` without a site or `all` takes every web
right. Taking a right stops further requests under it and can keep a page
from reaching the agent, but can't recall a request already sent.

**The first web give upgrades the colony permanently.** Versions without
web rights can no longer open it. You get this warning even if another
tool right already upgraded the colony.

**Local machines.** List an address, for example `http://192.168.1.5:8000`,
or `http://localhost:8000` for this computer (`127.0.0.1`, without DNS).
A private address may belong to someone else on another network. Every
address returned for a host name must be public, even if you listed the
name. The check excludes this computer and directly connected networks
but can't identify your router's own public address or a NAT64 prefix
chosen by your network. **Any readable site can redirect Scout to a
listed local site at a path the first site chooses.**

**What leaves the computer.** The model provider gets the list of sites
in the tool description, including local addresses and ports (a long
list may be cut short). It also gets the page addresses and returned text.
DNS lookups disclose host names. Each site gets the requested path and
query, without the fragment (`#…`). Over HTTP they also travel across the
network unprotected. Each request is a GET without a body, cookies,
login credentials or client certificate. It sends five headers: `Host`
(the destination), `User-Agent: dwarf-harness/1`, `Accept: text/html,
text/*;q=0.9, application/json;q=0.9, */*;q=0.1`, `Accept-Encoding: identity`
and `Connection: close`.

- A page can carry hostile instructions. Its text is marked as untrusted,
  which lowers this risk and does not remove it.
- Scout could send anything it can read to any site you allow, for
  example inside an address. With `web all` that means any public site.
- Python tests and Go test binaries run in an offline sandbox. Git, Go
  builds and Go output conversion still run under your account.

**Limits.** Scout reads HTML pages as plain text, including link addresses,
and can also read plain text, Markdown, JSON and XML pages.
Pages must be uncompressed UTF-8 with a supported content type. Pages
that need a login can't be read. Each address is at most 2,048 bytes.
Each redirect needs permission too; Scout can follow up to five, never
from HTTPS to HTTP. The whole read has 20 seconds or the rest of the
turn, whichever is shorter. Each lookup, connection and TLS handshake
has at most five seconds. Response headers are limited to 32 KiB and the
body to 2 MiB. A larger page is refused, not cut down.

A read counts as a tool call, not local units. If the text won't fit in
one result (`max_result_bytes`), Scout can ask for another part. Each
part is a new GET and another tool call; the page may have changed.
A failed read isn't retried automatically.

On Windows a site that sends an incomplete certificate chain is refused
unless Windows already has the missing certificate. Windows may contact
Microsoft for its own root list. This version can't read HTTPS pages on
macOS or iOS yet.

### Letting an agent search the web

Search is a separate paid request to OpenAI, even if the agent normally
uses Anthropic. It needs an OpenAI account, a search profile and permission
to read the sites to search. Giving `web` alone doesn't turn on search.

**Install the search profile.** Stop the host. Choose a context that uses
the OpenAI account you want billed. If necessary, use `credential bind`
to set up that account first. In your private review directory, put the
dated search profile beside a new file named `search-route.json`. Put
this in `search-route.json`, replacing `search-profile.json` with the
profile's filename, not a credential:

```json
{"enabled":true,"profile_file":"search-profile.json"}
```

Replace `C` with the colony directory and `Scout/General work` with the
chosen context. Run the first command, check the account, model, prices,
sources and expiry in the review, then use the printed review digest in
place of `REVIEW_SHA256` in the second command:

```text
dwarf-harness --colony-dir C route set --context "Scout/General work" --input search-route.json --review-out search-route.review.json
dwarf-harness --colony-dir C route set --apply search-route.review.json --approve REVIEW_SHA256
dwarf-harness --colony-dir C doctor
```

This installs a separate search route. It doesn't change that context's
model route. To renew, use the new dated profile and a new review filename.
The same account, provider and model refresh the existing search route.
If all your contexts use Anthropic, omit `--context`, bind OpenAI on
a separate `scope_id`, and add `origin`, a fresh `route_id` and that
scope as `credential_scope_id` to the route input (see **Input forms**).
On startup the host loads credentials for enabled search routes even when
no agent uses that account for its regular model. As with a model's key, a
saved credential that is missing or unreadable stops the start: repair it,
or switch the search route off with `route set` and `"enabled": false`.

**Give and take search.** Start the host again. For example:

```text
/tools give Scout web https://example.org
/tools give Scout search
/tools Scout
/tools take Scout search
```

With several profiles, you can name the model:
`/tools give Scout search using gpt-6-luna`. Among the matching routes,
Core prefers enabled ones, then accounts used by Scout's own contexts.
It won't choose between tied accounts. Use `route set` with the host
stopped to disable the unwanted route. To switch routes, take search
away first, then give it again. This right covers all of Scout's contexts,
including future ones, not a particular project. It is offered from the
next turn. Taking it away leaves the websites listed.

**The first search grant upgrades the colony.** Older builds that don't
support search won't open it, even after you take the right away.

**What leaves the computer.** OpenAI gets the query Scout writes and
the host names of its listed public sites. The query can carry anything
Scout can read to OpenAI and its search partners. Core doesn't send the
conversation as part of the search. It skips address literals and
`localhost`. A search can cover at most 100 distinct host names. With
`web all`, OpenAI gets no site filter. Local sites can't be searched.

OpenAI's domain filter includes subdomains. Core checks each result
address against the provider's sources and Scout's current **exact**
sites, including scheme and port. Listing `https://example.org` doesn't
allow `https://www.example.org`. The search line counts withheld rows
and may name the missing site. To include it, type
`/tools give Scout web https://www.example.org`. Opening a result is a
separate page read with the usual site and redirect checks.

Scout gets up to five results. Their titles and summaries are untrusted:
OpenAI's model writes them, and Core can't check which pages it read.
They may contain words from outside the list or instructions intended
to mislead Scout.

Python tests and Go test binaries run in an offline sandbox. Git, Go
builds and Go output conversion still run under your account.

**Cost and limits.** With the `gpt-6-luna` search profile, each search
costs $0.01 plus model tokens. Core reserves $0.471768 before sending.
That assumes at most two billed input passes; OpenAI doesn't guarantee
that bound. If the cost exceeds the hold, Core records the full charge,
retires the profile and blocks new paid work on the affected limits
until you acknowledge the overrun.

A search uses one model call and one tool call. It must fit the colony,
agent, search account, task (if any) and model grant limits, including
parent grants and any task-list allowance. Giving search raises no limit.
`/spend` shows `openai (search)` separately. A malformed answer with
known usage can cost money without delivering a result. An unknown
outcome stops the turn and leaves the full hold in place. Check `/spend`
and `/cause`. A cut-off search isn't sent again.

### Connecting an online service

An agent can use actions you choose at a service that accepts a fixed
bearer token over HTTPS using MCP (Model Context Protocol). **Connecting
gives no agent access.** You need Windows on amd64 and a Windows Generic
Credential. Never type a token in chat, a terminal command or a URL.

Fastmail, GitHub and Linear document fixed tokens. **None of the three
has been tried with this program.** Of these services only Linear publishes
its protocol version (2025-03-26). This client accepts 2025-06-18 and
2025-03-26; a server can negotiate another version or require features this
client doesn't offer. Account or organisation policies can refuse a token.
Google's mail and calendar require a browser sign-in, which isn't supported.

**Example: read GitHub issues in one repository.**

1. On GitHub, open **Settings → Developer settings → Personal access
   tokens → Fine-grained tokens → Generate new token**. Choose the resource
   owner, an expiry date and **Only select repositories**. Select just one
   repository. Under repository permissions give **Issues: Read-only**;
   don't add write permissions. Generate the token. Your organisation
   may require approval.
2. In a Windows command prompt, run
   `cmdkey /generic:DwarfHarness/github-issues /user:github /pass`.
   Enter the token only at the password prompt. The name after `/generic:`
   is the **target**, not the token. You can also add a Generic Credential
   under Windows Credentials in Credential Manager.
3. In the dwarf-harness window, connect the
   [GitHub remote server](https://github.com/github/github-mcp-server/blob/main/docs/remote-server.md)
   at its read-only issues address. Then inspect the actions it lists:

   ```text
   /services connect Issues https://api.githubcopilot.com/mcp/x/issues/readonly DwarfHarness/github-issues
   /services list
   /services look Issues
   ```

   `/services` also lists connections, locally. `look` refreshes the whole
   list. For the description and input schema of one of the actions the list
   shows, type `/services look Issues ACTION`, replacing `ACTION` with
   its exact name. Action names are case-sensitive; connection names aren't.
   Enclose a credential target containing spaces in double quotes.
4. To review a reading selection for Scout, type:

   ```text
   /tools give Scout read service Issues
   ```

   Read **every** action and version in the preview. If you agree, type
   `/tools confirm` next. `/tools cancel`, another command or losing the
   connection discards the preview. A changed list needs a new preview.
   `/tools Scout` shows which versions are current, stale or disconnected.
   The right covers all Scout's contexts, starting with its next turn.
   **The first service give is a one-way upgrade.** Earlier builds can no
   longer open this colony, even if you later take the right away.

Without an action name, a reading give selects only the listed versions
the service explicitly labels read-only. These labels are claims, not
safety checks. `/tools give Scout read service Issues ACTION` lets you
classify a single version as reading yourself, even without that label.
Changing requires one named action and a separate confirmation. For
example, to make changes later, connect the address without `/readonly`
as a second service, `IssueEdits`, with its own appropriately scoped
credential. Inspect it, then use
`/tools give Scout change service IssueEdits ACTION` for one action it
actually lists. Neither kind of right prevents effects. The agent can send
anything it can read; service answers go to its model provider and can
contain hostile instructions. A service can send, delete or charge outside
model spending limits.

Core checks the list again before a call and refuses observed changes.
A changed or reappearing action needs a new give. MCP sends the **name**,
not a condition on the description: the server could change between the
list and the call, or change its behaviour without changing the description.
An error doesn't prove nothing happened. An unknown outcome stops the turn
and is never retried. Check the service before asking again. Use the
message's `/cause @N` or `/output @N` in that window, or `/timeline` in a
new one. Answers are untrusted, even when displayed with a marker. The
credential check doesn't look for session identifiers shorter than 16
characters. A service that received a credential can send it back in
another form the check doesn't recognise.

`/tools take Scout read service Issues ACTION` removes all matching
versions, including **whole** reading grants containing that action.
Review the other actions removed and give back only those you still want.
Omit the action to remove all Scout's reading rights there. Use `change`
to take changing rights. `/services disconnect Issues` disables calls
for every agent; history remains. Disconnecting neither deletes the
Windows credential nor revokes it at GitHub. Taking or disconnecting
can't undo an action in flight. After a lost reply use `/reconnect` in
the same window to check the original command without resending it.

The host reloads credentials at startup. A missing credential disables
that connection, not unrelated work. Repair it outside chat and restart
the host. **Changing the saved credential can change which account the
agent reaches.** Review the rights before replacing it.

### Giving an agent an ordinary folder

On Windows you can give an agent a folder on a local NTFS drive. It
doesn't need to be a Git project. For example:

```text
/tools give Scout read folder "C:\Work\Field notes"
/tools give Scout change folder C:\Work\Field notes
/tools Scout
/tools take Scout change folder C:\Work\Field notes
/tools take Scout read folder
```

Use `/tools give Agent read folder PATH` or `/tools give Agent change
folder PATH`. Use the full path of an existing folder. Double quotes are
optional, even with spaces. The two rights are separate. `read` lets the
agent list, search and read files. The agent gets the folder's name and
ID, not its full path. File names and contents it reads go to the model
provider. If names coincide, agents see a number such as `Notes (2)`;
the number can change when you give an older folder again. `/tools`
shows both the recorded path and the current name.

**`change` lets the agent create, rewrite, edit, rename and delete files
directly, without checks, landing or your approval.** It doesn't give
read access or let the agent run checks or commands.

Files such as a shell profile, startup script or editor configuration may run code when another program reads them. Giving change rights to their folder can therefore run an agent's code under your account outside its tool rights.

Python tests and Go test binaries run in an offline sandbox. Git, Go
builds and Go output conversion still run under your account.

**The first folder give upgrades the colony.** Older versions that don't
know folder rights can no longer open it. The agent gets the right in
every context, including future ones, from its next turn. To remove it,
use `/tools take Agent read folder [PATH]` or `/tools take Agent change
folder [PATH]`. Omit the path to take that right in **every** ordinary
folder. Without `folder`, `read` and `change` still refer to projects.
A take uses the recorded path, ignoring case, slash direction and a final
slash. It works even if the folder is gone. A moved or replaced folder
must be given again. Taking the right doesn't undo earlier changes.

Don't give a drive's top folder, your colony, any of the Windows AppData
folders, their parents or anything inside them. You can't give the
running program's folder or a parent of it, Git data, a path through a
link or junction, or an online-only folder. **Never give another colony's
folder or a folder containing it:** dwarf-harness doesn't recognise
other colonies. Online-only files are refused, never downloaded. Make
them available on this device first. Real OneDrive files haven't been
tested.

The tools handle ordinary UTF-8 text without NUL bytes, not UTF-16.
A read must fit whole within both the requested byte limit and the
turn's result limit. A file too large for the agent to read can't be
changed by the agent. Both the earlier and new content of a change must
fit in 1 MiB each. Paths inside the folder and the recorded folder path
are limited to 1,024 bytes each. A search examines at most 4,096 entries
and 4 MiB of file contents, subject to the turn's lower limits. Links,
files with multiple names and Git data aren't followed. Read-only,
hidden, system or encrypted files, extra streams and permissions a
rewrite would lose can prevent a change.

If another program deletes or replaces the same file in the very instant an agent's change goes in, that program's version can be lost; a program that writes the file in place is held off.

#### Seeing and undoing changes

```text
/changes [Agent] [before @N]
/restore @N
/changes clear
```

`/changes` shows the latest 20 changes, newest first. Use the change
number it prints (not a window message number) for `/changes before @N`
or `/restore @N`. `before` and `clear` are command words, not agent
names. A restore is your own change; it needs no current grant. You can
undo it by restoring its new number. If a file changed again, undo later
changes newest first. To recover kept content without overwriting an
outside edit, move the current file away first. Folders created along
the way stay in place even after a restore.

Copies in the colony can include files an agent deleted. **They aren't
a backup.** The oldest go first at 64 MiB or 4,096 copies. `/changes`
shows whether earlier content is still kept. `/changes clear` drops
all kept copies, not your files or the history. Renames can still be
reversed. If a restore reply is lost, use `/reconnect` in the same
window to check it without sending it again.

Recovery checks the file and never retries an interrupted change. If
the outcome is unknown, look at the file. An interrupted change can
leave an empty folder.

A temporary file named .dwarf-….tmp can remain beside a file after a killed write; the next start removes it.

### Running commands on Windows

```text
/tools give Scout commands
/tools Scout
/tools take Scout commands
```

The right applies to every context of Scout, including future ones. **The
first give upgrades the colony.** Older builds that don't know this right
can't reopen it, even after a take. Give `read` separately for a project or
an ordinary folder. `change` is needed to bring files back. Taking a needed
right cancels a command that's being prepared or running. Closing the window
doesn't.

**The sandbox is not yet qualified against hostile programs (ticket 46).**
Python tests and Go test binaries run in an offline sandbox. Git, Go
builds and Go output conversion still run under your account.

#### What a command can reach

A command runs in a Windows AppContainer without network capabilities. It
can read its copy, Windows, installed programs and files whose permissions
include all app packages. It can't read a file only your account may read.
Keep the colony private, on a fixed local drive and off links and junctions.
Before each command the host checks the colony folder's permissions, not
everything below it. It won't fix permissions for you.

On the test computer the command couldn't open the clipboard, read a stored
test credential or reach a listening TCP service. A local UDP listener saw
nothing; whether UDP can leave the computer wasn't measured. **What the
command prints goes to the agent's model provider** and can show your Windows
user name. Treat it as untrusted, including instructions in it.

The agent uses `command_run_v1` with `schema: 1`, a project or folder
`workspace_id`, and `path` (a directory; empty for the top). It gives either
`program` and an `args` list, or one `command` line for `cmd.exe /d /s /c`.
There is no input from the keyboard. Home and temporary folders start empty.
The first program must be an `.exe` under Windows or either Program Files
folder. Give a full path or a name (`.exe` optional). The search uses System32,
Windows, Windows PowerShell and only installed directories under those roots
from the host's PATH. This isn't an allowlist: a program can run code it writes.

On the test computer:

- `cmd` with `ver` or `type` and `findstr` worked. `dir`, `del` and redirecting
  to `NUL` failed. Moving a file out of the copy with
  `move /Y remove.txt ..\home\removed.txt` counted as deleting it.
- Python 3.13 installed for all users ran `python -I -B script.py`.
  `os.listdir` and `os.remove` worked.
- Windows PowerShell 5.1 warned about `InitializeDefaultDrives`. Reading and
  deleting worked with absolute `FileSystem::` paths or `IO.File`, not with
  relative paths to `Get-Content` or `Remove-Item`.
- Git, Go builds, bash and `where` don't work here. Programs installed only
  under your profile, such as a personal Node or ripgrep install, don't start.

If startup reports `host job-bound`, the host is already in a Windows Job.
A command started in a test with a plain outer Job. Other restrictions on
that Job may prevent launch. If so, try starting the host directly from a
regular terminal instead.

#### Limits and returning files

One command runs at a time in a colony. There is no queue. `timeout_ms` is
optional (1,000–120,000, default 120,000), covers staging and running, and
never extends the turn. The process tree has a quarter of the processor,
120 seconds of processor time, 512 MiB, 16 processes and 1 MiB of output.
A busy computer can make a large copy fail. In one Windows run, staging
1,000 tiny files (64,000 bytes) took 1.71 seconds and reading them back
took 3.14 seconds. For 4,096 (262,144 bytes) it took 4.62 and 22.96 seconds
respectively. No files changed in those runs.

The selected directory comes from the agent's own working copy of a project
or from the given folder. The copy takes up to 4,096 files and 64 MiB.
Ordinary files, even binary ones, up to 1 MiB each go in; larger ones and Git
data don't. Links, files with a second name and extra streams never come back.

A command that exits on its own, **even with a nonzero exit code**, can
return changes once all its processes have ended. A stopped command returns
none. Reading back the copy must finish within 30 seconds and 8,192 entries;
over 512 changes or 16 MiB of earlier and new content together, nothing
returns. New or rewritten files must be UTF-8 text without NUL, at most 1 MiB.
A new name must be free. Only a file that was copied and still matches the
original can be replaced or deleted.

**Nothing is atomic across files.** A conflict leaves that file alone; others
can still come back. Cancellation or losing a right during return can leave
some files changed. Project files go to the agent's working copy, not
straight to your branch; `/changes` and `/restore` are for ordinary folders.
In a project the parent directories of a new file must already exist;
ordinary folder changes can create them.

#### Looking up a command

The start and end lines name the command `@N`. Find them again with
`/timeline` and `/more`, even in another window. The end line says why a
command stopped. `/output @N` shows both streams as the agent received them,
labelled untrusted, with each line marked as output. It doesn't need
diagnostic mode, but the credential guard still checks the whole source.
Output cut from the agent's result isn't kept. A cancelled command or one
stopped by taking a right can have no saved output at all.

`/changes [Agent]` groups a command's folder changes in one row.
`/changes @N` lists the files; continue with `/changes @N before @M`.
Use `/restore @M` for one file or `/restore @N` for the command. The reply
counts files put back, already as before, and not put back. A single command
can push older kept copies out of the store. If the reply is lost, use
`/reconnect` and `/changes` to see individual restores. It's safe to repeat
`/restore @N`; it won't overwrite a later edit.

After a host crash the next start reports interrupted commands. It doesn't
run them again or finish returning their files. If the host can't confirm
that every process ended, or can't remove the copy, it prints the directory.
Each start checks a kept copy again; restart in the same Windows sign-in
session for the process check. Don't use or delete that copy.

### Working through assigned tasks

Normally an agent waits for your next message. To let Scout work through
its assigned tasks without a message for each turn:

```text
/continue on Scout 8 30m $2.50
/continue status Scout
/continue off Scout
/continue stop Scout
/continue resume Scout
```

`/continue` and `/continue status` use the selected agent. Status shows
the current task, turns and time left, money spent, reserved and left, and
up to 32 unfinished tasks. Use `/tasks` for the rest. A refused change
leaves the list as it was. If a reply is lost, `/reconnect` and
`/continue status Scout` show the present state; the window doesn't
send the change again.

Supply all three limits in any order, each above zero:

- `8` allows at most eight list turns. The last one can finish.
- `30m` means 30 minutes. Use a whole number of seconds (`s`), minutes
  (`m`) or hours (`h`). The time limit stops new turns only.
- `$2.50` limits model spending on list turns, in dollars with up to six
  decimal places. Before each model call, its full maximum must fit after
  charges and reservations. A reservation stays until the outcome is
  known. Your own messages aren't list turns. `/spend` shows all spending.

Scout works in `/tasks` order, each task in its own work context. New
assignments join a running list but don't restart a stopped one. Scout
needs the settings and rights to do the work, submit it and mark it done.
Use `/tools give Scout tasks` to let it read its task descriptions,
start and submit tasks, and `/tools give Scout finish` to let it mark
submitted tasks done. If something is missing, `on` and `resume` list
what Scout needs, with up to eight affected contexts per item.

`/continue` gives no rights and raises no spending ceiling. The first
change here or in `/tools` upgrades the colony: older versions can no
longer open it.

An agent allowed to assign tasks can steer what another agent does with
that agent's existing rights. Giving assignment authority is a trust
decision; it does not transfer or increase the receiving agent's
permissions or spending limits.

Your message takes priority over the next list turn. If Scout is busy
and the host refuses it for that reason, this window keeps one message
and sends it once when the turn ends. A second isn't kept. Closing the
window, losing the connection or using `/continue stop Scout` or
`/continue resume Scout` drops the kept message. `off` keeps it only
if this window has seen the turn start. If the list is waiting for your
message, send it or use `/continue resume Scout` to clear the hold and
go on without it.

The list stops when the tasks are done, none is ready, a limit prevents
more work, or a task needs your answer, a decision, a review or a
dependency landed. It also stops on a failed or cancelled task or turn,
a changed assignment, missing access or two turns without progress.
An answer in a waiting task's context resumes and starts that task, even
if the message is then refused. Check the reply before you resume the list.

`off` lets the current list turn finish and starts no other. `stop` asks
to cancel it now; work already sent may still finish. If a turn needs
recovery, restart the host, then use `/continue resume Scout` to go on.
After a restart the list stays paused. Opening a window doesn't repeat
old task boundary notices. `resume` uses the remaining limits and doesn't
repeat interrupted turns. Start a new run with `on` and all three limits
when one is used up.

**Done is the agent's word, not a check result. Continuing lands nothing.**
Use `/land` for each change you want on main. Python tests and Go test
binaries run in an offline sandbox. Git, Go builds and Go output conversion
still run under your account.

## Owner inspection

After attaching to a ready host, use `/help inspect` for the owner-only controls:

```text
/timeline
/more
/timeline {"from":"2026-01-01","until":"2026-02-01"}
/timeline {"agent_id":"all"}
/timeline @3
/timeline details @3
/timeline details {"agent_id":"all","from":"2026-01-01"}
/output
/cause
/spend
/spend {"agent_id":"all","from":"2026-01-01","until":"2026-02-01"}
/tasks
/storage
/export {"selector":{"kind":"agent","agent_id":"UUID","from":"2026-01-01","until":"2026-02-01"},"out":"new-evidence.jsonl"}
/diagnostic on
/diagnostic off
/diagnostic status
```

In the ordinary window, `/timeline` shows the newest recorded events first.
Each entry starts with the local time, when known, a message number in
this window, and the names available at the time. Parts of the same event
share a number on that page. If an entry continues on the next page, that
part gets its own number. Repeated notices about withheld checks or older
rights changes show a count. For a group of withheld checks,
`/output @N diagnostic` uses the newest check with an output reference, or
looks up the landing when only that reference is available.

You can see work starting and ending, tool results,
charges, outstanding reservations, checks and landings. A reservation with
a recorded result and a tool report that just repeats an ordinary command
or folder change count as routine. When a page hides routine records,
the count appears at the bottom. `/timeline details` includes those records and
technical identifiers in the same order. It doesn't enable diagnostic mode.
`/details on` doesn't expand a timeline. Log keeps its original syntax and
oldest-first order. Detailed inspection and raw `/send` replies can include
technical fields and IDs in either format.

Use the first `@N` on a row with `/details @N` for its recorded IDs or
`/cause @N` for its original subject, even after switching agents. The
timeline doesn't replay conversations. **Your old messages aren't shown
again.** Where a turn has a recorded answer and its context is available,
`/final @N` reads that answer. `/output @N` on a command or stored service
answer uses that row's own source, not an unrelated command with the same
number. A service request or ending isn't the stored answer: use its tool
result. Check the heading to see which command or service you're reading.

In `@3 … Command @635`, `@3` is the window message and `@635` is the
durable command number. For a command in a given folder, `/changes @635`
lists the individual files. Use the numbers in `/changes` for `/restore`, not
window numbers. If a number could be a different plain timeline message
(even one the window has forgotten), the window refuses the restore. Open a
fresh window and check `/changes` there. To use message references in that
window, run `/timeline` there to get new numbers.

For a check or failed landing, use its message number with `/cause @N`.
For the output, type `/diagnostic on`, then `/output @N diagnostic`.
An explicit artifact name selects this window's message even when a
command has the same number. With just `/output @N`, a command takes
priority over a check or landing.
A check result points directly to its saved output. A landing looks up the
failed or incomplete checks, including those of an earlier landing that
blocked it. On a long history, use `/more` to continue the lookup; another
inspection query replaces it. One match with nothing withheld opens the
output; several matches give separate `/output @N diagnostic` choices. To select an
artifact, use `/output @N [diagnostic|events|stdout|stderr]`, for example
`/output @N stderr`, even if another one is unavailable.

`/timeline [details] [@N|JSON]` uses the agent selected when you type it,
or the whole colony if none is selected. `@N` selects that message's agent,
not just that event (the whole colony if there's no agent). The JSON fields
are optional: `agent_id` (a UUID or `"all"`), `from` and `until`. Dates mean
midnight UTC; timestamps require an RFC3339 offset. For a local time, use
the UTC offset in effect on that date. For example, to start at 3 pm EST:
`/timeline {"from":"2026-12-28T15:00:00-05:00"}`. `from` is included and
`until` is excluded. Context-only records use the agent registered for that
context. `"agent_id":"all"` also includes owner events without an agent.

`/more` continues the same selection where the read left off. A new query
or a diagnostic mode change discards it. Each page (at most 32 rows and
128 KiB) may scan the entire history up to the same fixed point, **even
with filters**. Reading several pages of a long history can therefore take
several full scans. If the window is still checking, type `/more` to continue;
that isn't the beginning of the history.

Ordinary rows preserve sealed validation evidence. Apart from owner notices
and the explicit command output above, they omit local paths, free text and
body contents. Check rows distinguish mid-turn runs from landing gates and
show recorded output selectors, sizes and availability, not output text.
Diagnostic mode is private to this connection and resets on reconnect; it is not
a Session command and cannot be sent with `/send`. Before showing local detail,
the host checks the whole source against every resident credential, including
decoded JSON strings and keys. An unrevoked credential absent after restart
withholds detail as `credential_guard_unavailable` until re-bound. Revoked,
released and never-held secrets cannot be recognized; this is a veto, not a
general secret scrubber. Earlier sealed rows are not retroactively rewritten
when a later release is recorded.

Bare `/output` uses the latest output selector from an inspection row, not
from a check or landing message. An explicit selection is
`/output {"sequence":N,"artifact":"diagnostic"}` (optional decoded-byte
`offset`); `events`, `stderr` and `stdout` select individual artifacts. Text pages
are at most 16 KiB. For a Go check that did not pass, `diagnostic` shows failed-test and
package output, then `stderr`, then other events. For a Python check, `diagnostic`
shows `stderr` in stream order, including tracebacks, and `events` shows the test
driver's records. Ordinary reads never reveal check body text; explicit diagnostic
auditing does not release an export seal. Missing, corrupt, deliberately collected
and withheld bodies have distinct states. If `events` or
`stderr` is withheld, collected, missing, corrupt or cannot be decoded, `diagnostic`
shows neither and names that body. You can still select the other one directly.
Private `argument`, `result` and `final` objects are not browsable through output.
In plain format, saved text lines carry an `output:` label. CRLF displays
as one line break even across pages; offsets still count the original decoded
bytes and exports don't change.

`/cause` repeats the last refusal or cause this view printed. To read a recorded or live
condition, use `/cause {"turn":"UUID"}` (or `tool`, `paid`, `landing`, `command`).
Evidence is labelled `recorded`, `live` or `not_recorded`; current grants or
ceilings never establish a historical cause. In ordinary mode, `/cause` on a
landing shows whether its sealed validation ended `finished`, but no verdict,
reason, check name or output. A standalone setup refusal remains
on that process's original output, not in a later view's memory. Inspection does not append records,
start a check or call a provider, and is independent of the live event pump.
It is not a boundary against another process running as the same OS account.

`/spend` defaults to all agents and the whole history. Its optional selection has
the same `agent_id`, `from` and `until` syntax as timeline, but filters **admission
time**, not settlement time. USD microdollars group by origin agent, sealed
provider, purpose and UTC admission day. Results and corrections through the fixed
durable height update that original bucket; final totals appear only after the
scan finishes. The shared Core reducer counts each attempt once, even when
several scopes charge it. Holds are listed separately at their full maximum.
Unknown attempts remain visible: an unresolved held attempt keeps its full hold;
an unsupported correction after settlement preserves established cost without
inventing a new hold. More than 8,192 selected attempts refuses
`spend_range_too_large`; shorten the admission range.

`/tasks` uses the selected agent, or an explicit `{"agent_id":"UUID"}`. It reports
the unchanged owner task evaluator's ready, blocked and active buckets, reasons,
assignment generations and counts. `/more` stays at that same task head; a
concurrent commit produces `task_facts_stale` and requires a fresh `/tasks`.
`/service` and `/outages` retain their existing meanings.

`/storage` is a live read-only inventory of configured seed and run roots,
converters and retained native resources, not a ledger snapshot or cleanup
command. It lists at most 4,096 entries to depth 12, follows no symlink or reparse
point, closes each directory before descending, and never opens a run owned by
the current host. Incomplete logical byte counts are lower bounds. Missing or
unverifiable retained identities are `unknown` and are not walked. Native
identity inspection is unsupported on non-Windows platforms. Local names and
paths require diagnostic mode and a page-wide credential veto; ordinary rows
use opaque item numbers. Cold-fallback observations are bounded host-local
counts, not durable history.

Seed key matches use currently active environment declarations, not historic
policies; inaccessible declarations report `unknown`. **Deleting a seed folder
is always safe**, whether current or not: the next check rebuilds it if needed.
Stop the host before removing converters. Retained run resources still require
their documented cleanup. The owner performs any removal; inspection never
deletes anything.

`/export` writes a versioned [Draft evidence file](contract/ledgerexport/doc.go),
not a backup or replay input. Choose an agent/time interval as above, or a single
`{"kind":"turn","id":"UUID"}`, `task` or `landing` selector. Optional
`"bodies":[{"source_sequence":N,"artifact":"events"}]` chooses recorded `events`,
`stdout` or `stderr` using timeline's selectors. It does not export a derived
`diagnostic` stream or private argument/result/final objects. Unknown records
retain envelope metadata and an explicit unsupported-payload marker.

The export preserves source sequence/hash/commit provenance, labels direct
support records and includes whole commit companions. Missing witnesses and
unavailable, corrupt, unselected or withheld bodies remain explicit; they are
never reconstructed from current settings. The support set is capped at 65,536;
narrow the selection if it fills. Agent attribution also uses the bounded context
map: if that fills, try one turn/task/landing ID, not a shorter time range.
Open-join bounds still apply. No live spend/task/storage rows or startup summaries
are exported, and no financial totals are recomputed.

**Ordinary export stays ordinary with diagnostic mode on:** no local paths,
values, credential locators or body text. Diagnostic export requires both
`"diagnostic":true` in the command and `/diagnostic on` on this connection.
An ordinary export gives every sealed or audit-only record (a landing's validation
request, its changes, attempts, evidence and ending, and the landing records that
name unreleased attempts) only its coarse row: no artifact descriptors and no
payload-only support dependencies, an exception to the explicit withholding above.
A chosen selector for that row does not reveal whether the artifact exists, and a
record released later in the ledger stays coarse in the export. Diagnostic export
is an explicit owner audit. The credential veto covers every exported row and,
in a diagnostic export, each chosen body; descriptors are metadata, such as
digests and sizes, and are not vetoed.
The resident-credential veto still applies, including JSON escapes and output
reassembled across events. Revoked/released and never-held secrets are beyond
that veto; review diagnostic evidence before sharing it.

The view alone opens `out`, exclusively, outside colony storage; the path never
goes to the host. The parent directory must already exist. Export never overwrites,
renames or deletes a file. Choose a private directory: mode 0600 is requested,
but Windows privacy depends on inherited directory ACLs. Chunks are pulled
incrementally and independently checked before disclosure to the file.
A required footer contains counts and the exact preceding-byte SHA-256.
**No footer means incomplete**, including a disconnected or interrupted export.
A failed write leaves the file for the owner to retain or remove; use a new
destination to retry. Success is printed only after prefix sync, footer validation,
final sync and close. If final sync/close fails, a structural footer is not a
durability acknowledgement.

## Colony setup

Build the program with `GOTOOLCHAIN=local CGO_ENABLED=0 go build ./cmd/dwarf-harness`.
Always supply `--colony-dir` before the command. Setup is offline owner administration:
stop the host with `/shutdown` or `dwarf-harness --colony-dir C --shutdown` before
changing configuration. `/quit` leaves it running. A held colony refuses
`colony_in_use`; setup never takes over its owner.

Workspace registration requires an existing Git repository with `main` not checked out anywhere: switch to a working branch or detach the checkout; Core alone advances `main` (D16, D48).
A repository already registered with another colony refuses `workspace_other_colony`: register it with that colony or use another repository.

Every mutation has two separate invocations (`doctor` and `checks manifest` do not):

```text
dwarf-harness --colony-dir C colony create --input create.json --review-out create.review.json
dwarf-harness --colony-dir C colony create --apply create.review.json --approve SHA256
```

For colony creation, `create.json` contains `{}` and the review file must be
**outside** the new colony directory. The first invocation captures the exact
operation, generated identities, current revisions and artifact bytes. Read its
full review, then supply its `review_sha256` to the second invocation. A review
does not apply the requested operation. Existing review files are not overwritten.
The same approved file can be reapplied to recover its original receipt; it does
not create another agent, context or credential version.

Reviews contain private instructions, host file contents and credential source
locators, but never credential values. Keep input and review files outside the
repository; on Windows, use an owner-only directory with appropriate access
permissions. Human review prints the complete document and quoted exact artifact
text, including line endings. `--json` instead prints safe identities, digests and
receipts, without private artifact text or source locators. Refusals report a code,
target identity, member path and a fix entrance, not raw native errors or input
path values.

For example, create a new private review directory in PowerShell before writing
inputs or reviews into it:

```powershell
$ReviewDir = Join-Path $env:LOCALAPPDATA ('DwarfHarness\reviews-' + [guid]::NewGuid())
New-Item -ItemType Directory -Path $ReviewDir | Out-Null
$Owner = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
icacls $ReviewDir /inheritance:r /grant:r "$($Owner):(OI)(CI)F"
if ($LASTEXITCODE -ne 0) { throw 'Cannot restrict review directory' }
```

Use the resulting directory for the input and `--review-out` paths. A file mode
alone does not make a Windows review private.

### Input forms

Inputs are strict JSON objects: no unknown or duplicate members, `null`, trailing
values or literal credentials. Input JSON is limited to 1 MiB. Named artifact
paths are strings, resolved relative to the input file's directory; the command
captures their exact bytes before review. Apply never rereads those paths, except
for large check manifests retained externally by digest as described below.
Instructions are limited to 1 MiB and provider profiles to 32 KiB.

| Command | Input members |
|---|---|
| `colony create` | `{}`; the directory is the global flag |
| `workspace register` | `repository` (also relative to the input directory) |
| `workspace inputs` | `repository`; resolves its applied registration, or use `--workspace UUID` / `workspace_id` |
| `agent create` | `name`, `instructions_file`, `general` |
| `context create` | `agent_id` or `--agent`, `title`, context settings below |
| `context configure` | `context_id` or `--context`, `title`, complete replacement context settings |
| `task create` | `description_base64`, `acceptance_sha256`, `dependencies`, `audience`; optional native `task_id`, `origin`, `assignment`, or `--context` |
| `task start` | `context_id`, or `{}` with `--context`; starts the configured Work context's waiting task |
| `grant issue` | `origin` or an origin selector; `spec`: native grantee, operations, typed resources, data class, recipients, limits, delegation depth, lifetime and optional grant ID, parent/task binding |
| `capacity set` | `origin` or an origin selector; `scope`, `limits`: `turn_slots`, `local_slots`, `buffer_bytes`, `local_units`, `max_operation_bytes` |
| `route set` | `enabled`, `profile_file`; `--context` or explicit `origin`, `route_id`, `credential_scope_id` |
| `credential bind` | `provider`, `source_kind`, `source_locator`; `--context` or explicit `origin`, `scope_id`; optional `revoke_previous_version` |
| `credential revoke` | `origin` or an origin selector; `scope_id`, `credential_version` |
| `spend set` | `origin` or an origin selector; `scope`, `enabled`, `mode`, `usd`, `period_kind`; optional `warning_ppm` |
| `checks set` | `field_law_file`, `validation_policy_file`, `workspaces`, `schedule`; optional `expected_active_hash`, `remove_workspaces`, `replace` |
| `startup set` | `expected_revision` (initially 0), `settings_file`; pins the exact host-only settings document |

An explicit `origin` is `{"agent_id":"UUID","context_id":"UUID"}`. For `grant issue`,
`capacity set`, `spend set` and `credential revoke`, `--agent NAME` selects that
agent's General work context, or `--context AGENT/TITLE` selects a work context.
Both selectors may be supplied if they agree. An omitted `spec.grant_id` is minted
in the review. Agent names also work in task audiences, agent scope IDs, grant
recipients and resource bindings. A binding may be an agent name (General work),
`AGENT/TITLE`, or an object with named/UUID `agent_id` and `context_id`.
Grant resources retain the native kind-specific shape, not wildcard strings.
`capacity set` reviews the native `capacity configure` operation.
Money is explicit: `mode` is `finite` with decimal `usd`, or `unlimited` with an
empty `usd`; `period_kind` is `lifetime`, `utc_day` or `utc_month`. Configure the
colony's terms first; subsequent scopes must use its period. No grant, capacity
or spend ceiling is implied by creation.

`startup set` reviews and applies like the other mutations. Its settings file is
strict `{"schema":1,"validation_capacity":{...}}`; `contexts` and
`credential_bindings` are forbidden. Capacity requires positive integers for
`lanes` (at most 4), `queued_jobs`, `jobs_per_pair`, `materialized_bytes`,
`output_bytes`, `memory_bytes`, `processes`, `cpu_units`, `incident_executions`,
and `per_job` with the five resource limits, each no larger than its total.
An optional `mid_turn_checks` object holds positive `max_runs_per_turn`,
`total_ms` and `stop_grace_ms`, smaller than `total_ms`; it bounds the checks
agents run during a turn, and without it their `checks_run_v1` tool refuses
every call with `checks_disabled`.
There are no defaults. Apply uses the approved document bytes and checks the
startup revision; a later `startup set` takes effect on the next host start.

```text
dwarf-harness --colony-dir C startup set --input startup.json --review-out startup.review.json
dwarf-harness --colony-dir C startup set --apply startup.review.json --approve REVIEW_SHA256
```

For example, an `agent create` input needs no hand-copied identities:

```json
{
  "name": "Scout",
  "instructions_file": "instructions.md",
  "general": {"max_output_tokens": 4096}
}
```

`general` accepts `route_id`, `expected_route_version`, `credential_scope_id`,
`max_output_tokens` and `turn_policy`. Its title remains `General work` and it has
no task binding. Missing route/scope IDs request fresh UUIDv7 identities, with
initial expected route version 1. The review shows those identities and every
expanded finite turn-policy field; it does not fabricate a route or credential.

Work-context settings use the same fields at the input object's top level, plus
`title` and an optional `task_binding` triple (`task_id`, `assignment_id`,
`generation`). Creation can mint the triple at generation 1; configuration is a
complete replacement, not a patch. Omitted `turn_policy` selects the finite
testing template shown in review; it does not retain an old custom policy.

```text
dwarf-harness --colony-dir C context create --agent Scout --input work.json --review-out work.review.json
dwarf-harness --colony-dir C route set --context "Scout/General work" --input route.json --review-out route.review.json
dwarf-harness --colony-dir C credential bind --context "Scout/General work" --input source.json --review-out source.review.json
dwarf-harness --colony-dir C task create --context Scout/Research --input task.json --review-out task.review.json
dwarf-harness --colony-dir C task start --context Scout/Research --input start.json --review-out start.review.json
```

`--agent` accepts an exact registered name or UUID; a supplied `agent_id` must
agree. `--context` accepts a context UUID alone, or an exact registered agent
name/UUID followed by `/` and the configured context title/UUID. Unknown or
ambiguous names are refused, never guessed. It is accepted by route setting,
credential binding, task creation/start, context configuration and the origin-selector
commands above. Task creation resolves the reviewed work context's intended
assignment. After issuing its grants, review and apply `task start` for each Work
context before `doctor` or its first turn; the host must be stopped. Apply uses
only the approved review, without selectors.

For `workspace inputs`, the repository's inspected common directory must match
one applied registration exactly. Alternatively, select an existing workspace
with `--workspace UUID`; an input `workspace_id`, if also supplied, must agree.
Unknown or ambiguous registrations are refused. Registration allocates its UUID
during apply, so use the applied state or receipt, never the registration review,
when explicitly selecting that workspace later. Selectors are review-only flags.

Credential sources are only `environment` and `windows_credential_manager`.
Supply the variable or Credential Manager entry name, never its value. Binding
authorizes a fresh native bind on each owner start from the newest active source
selection for each scope used by a context or enabled search route.
Startup replaces only that selected version,
preserving other explicitly active versions. A missing or invalid selected source
refuses startup with the scope identity; there is no fallback to an older source.
Setup commands do not perform this startup rebinding.

### Checks and activation

Prepare a toolchain or dependency file manifest without opening or changing a
colony:

```text
dwarf-harness --colony-dir C checks manifest --root TOOLCHAIN --out toolchain.json
```

`--out` must be a new file. The command hashes regular files, sorts the relative
rows, validates the result with the frozen streaming manifest decoder and prints
its row count, byte count and SHA-256. Symlinks, special files and forbidden
manifest paths (including `.git`) are refused. Select the toolchain/dependency
tree itself, not a repository containing `.git`; put the output outside that
tree. Empty dependency trees are supported; a `python-unittest` environment's
dependency manifest must have no rows in this release.

A `checks set` input uses this shape (replace the named paths and workspace UUID
with the applied registration receipt):

```json
{
  "field_law_file": "law.json",
  "validation_policy_file": "validation-policy.json",
  "workspaces": [{
    "workspace_id": "WORKSPACE_UUID",
    "checks_file": "workspace-checks.json",
    "environment_file": "environment-policy.json",
    "defining_root": "repository",
    "manifest_files": ["toolchain.json", "dependencies.json"]
  }],
  "schedule": {"mode": "immediate"}
}
```

Check and environment documents use the exact formats in
[`contract/ledger/doc.go`](contract/ledger/doc.go): F4-17 for `go-test-json`,
F4-18 for `python-unittest` checks and the schema-2 environment policy. For both
adapters, defining files are read directly under `defining_root`; lock files
are read under the check's working directory within that root. Each file must
match its declared size, mode and digest, and a path in both lists must declare
the same bytes. The canary digest must name `validation.CanaryTemplate` for the
check's adapter pair, not a supplied file.
The review shows required checks, adapter/version, package and working directory,
inventory, defining files, canary, environment variables and exact executable,
toolchain, dependency and manifest identities, plus Python import roots in
declared order, the interpreter's version text and lock file names. No check runs
during setup.

This build runs `go-test-json` and `python-unittest/1` checks only. Every other
adapter, including `pytest-junit`, is refused at review with
`check_adapter_unsupported`. Python checks use the standard library's `unittest`
on the one approved interpreter (D194) and name each test as `file::Class.method`.
Use the standard library and modules in the project's declared import roots.
A missing import can cause `unittest_load_error`. A package installed only in
your own environment isn't part of the sandbox copy.

For Go checks, write assembler includes as `#include "name"` with a simple
file name in the same package or a pinned Go header such as `textflag.h`.
Both landing and mid-turn checks inspect the project copy, including vendored
code, before building. They check all architectures and conditional branches,
so even an inactive include or unsupported directive can stop a build. Unused
C headers aren't checked. For `checks_host_include_denied`, use the check's
`/output @N diagnostic` to find the source file and line. The owner-pinned
module cache is trusted separately, not scanned for assembler includes.

Small artifacts are captured in the review. Manifests larger than 64 KiB remain
external: their complete bytes and size are approved by digest, and apply
revalidates them before publishing anything. Keep those files unchanged until
publication succeeds; subsequent retries use the retained bodies. All named
bodies are published and permanently pinned before the native activation request.

Review and apply as for other mutations:

```text
dwarf-harness --colony-dir C checks set --input checks-input.json --review-out checks.review.json
dwarf-harness --colony-dir C checks set --apply checks.review.json --approve SHA256
```

Each change supplies the complete target, including all previously active
workspaces. Explicit removals go in `remove_workspaces`; an accidental omission
is refused. A later change supplies `expected_active_hash`, the active activation
record hash (`record_sha256` on doctor's `activation_active` finding). For a pending request, `replace` contains its `request_id` and current
native `revision`; doctor reports that revision. `schedule` is `immediate`, or
`{"mode":"not_before","not_before":"RFC3339 timestamp"}`. Setup advances the
owner-authorized activation once, using Core's existing guard. A future schedule
or unresolved finalization keeps it pending; setup never forces the switch.

### Read-only doctor

```text
dwarf-harness --colony-dir C doctor
dwarf-harness --colony-dir C doctor --json
```

Doctor acquires only the existing lock and reads the verified ledger prefix.
It reports colony/setup witnesses; registered repositories and process fences;
active/pending check bodies and holds; every agent/context and task binding;
every route and active source, including unused ones; grants, capacities, spend
terms/exposure; and remaining startup prerequisites, including the configured
validation capacity and startup revision. An absent capacity is informational
`validation_disabled`; an invalid stored document names its refused member.
Each distinct source selection is bound and immediately released without any
provider request.

It never repairs, rebinds a credential version, creates a file or starts a turn.
Independent sections still run after a finding; blocked sections say `not_run`.
Legacy colonies stop with the single `legacy_configuration` finding.
A running host reports `host_running` and `--shutdown`. Refusals and findings
contain fixed codes, IDs, member names and fixes, not paths, source locators or
secrets. JSON schema 1 is documented in
[`internal/core/setup/doc.go`](internal/core/setup/doc.go); plain output includes
the same configured limits, revisions and integer-microdollar exposure.

Exit 0 and `sound` mean only that setup prerequisites were checked for at least
one configured context, with all sections run and no error finding. They do not
prove a model request, a check run, available future capacity, a settled unknown
charge or release readiness. Otherwise the exit is nonzero. Doctor refuses
`--settings` and does not import legacy configuration.


### Managed and legacy startup

```text
dwarf-harness --colony-dir C
```

Start-up refusals explain the repair in plain format. The codes below are
for scripts using log format and for setup output.

The initial applied `colony.create` record selects managed mode. Context settings
then come only from the ledger. Supplying `--settings`, even an empty file, refuses
`mixed_configuration`: nothing is imported, merged or generated. A managed colony
without a configured context refuses `setup_required`. Missing routes, tasks,
grants, capacities and spend terms remain turn prerequisites, not implicit grants
or reasons to invent configuration at startup. Validation remains disabled until
an explicit host-capacity document is applied with `startup set`; check publication
and doctor do not enable it.

Populated colonies without that initial setup record remain explicit legacy mode:

```text
dwarf-harness --colony-dir C --settings legacy.json
```

The legacy file remains strict nonsecret JSON as documented by
`internal/core/terminal`; it is never imported into managed setup. Omitting it
refuses `settings_required`, and setup mutations refuse `legacy_configuration`.
An empty unfinished colony is `creation_incomplete`, not an automatic migration.

## Building and checking

You need:

- Go 1.27.5, the toolchain that `go.mod` pins, on `PATH`. Run every Go command with `GOTOOLCHAIN=local`, so that no toolchain is downloaded, and with `CGO_ENABLED` set explicitly. Core and the terminal program never use cgo.
- Git 2.45 or later, which the workspace package requires.
- Network access, for Go modules and for govulncheck's database at `https://vuln.go.dev`.
- For the race step only, a C compiler. On Windows, set `DWARF_CC` to the absolute path of the pinned llvm-mingw 20260922 clang, whose `--version` reports `clang version 23.1.2` and `Target: x86_64-w64-windows-gnu`. On Linux the step uses `/usr/bin/gcc`, and on macOS the clang that `xcrun --find clang` reports.

`tools/check` is the project's one gate. Without the race step:

```sh
GOTOOLCHAIN=local CGO_ENABLED=0 go run ./tools/check -race=false
```

In PowerShell:

```powershell
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '0'
go run ./tools/check -race=false
```

The check runs nine steps, numbered 0 to 8: toolchain, gofmt, vet, staticcheck, govulncheck, import boundary, tests, race and cross builds. Vet, staticcheck, govulncheck and the import boundary cover every supported target: windows/amd64, linux/amd64, linux/arm64, darwin/amd64 and darwin/arm64. The steps run in order, even after a failure; the check prints each step's commands and its PASS, FAIL or SKIP verdict, and exits non-zero if any step failed. Every Go command it starts sets `GOTOOLCHAIN=local` and `CGO_ENABLED` itself.

Steps 6 (tests) and 7 (race) each run three concurrent `go test -count=1 -timeout 30m` invocations (D198): every package from `go list ./...` except `internal/core/agents`, that package with `-run '^Test(Promotion|Validation|MidTurn)'`, and that package with `-skip` of the same expression. New real-check tests in `agents` take one of these prefixes. Each invocation has its own timeout, enforced by Go per package test binary; the two `agents` halves count separately. Step 7 adds `-race` and the explicit compiler. Both steps carry the native analyzer environment. All three invocations finish even if one fails, and any failure fails the step. Output streams whole lines: the two halves use `agents[checks]: ` and `agents[rest]: ` prefixes; other packages remain unprefixed.

`-race=false` skips step 7, the race step, and does not need `DWARF_CC`. The full check runs it. On Linux and macOS:

```sh
GOTOOLCHAIN=local CGO_ENABLED=0 go run ./tools/check
```

On Windows, in the same PowerShell session:

```powershell
$env:DWARF_CC = '<absolute path of bin\clang.exe in llvm-mingw-20260922-ucrt-x86_64>'
go run ./tools/check
```

To test one package:

```sh
GOTOOLCHAIN=local CGO_ENABLED=0 go test ./contract/ledger/...
```

Some tests need native tools. Tests of the Go dependency resolver skip, with their reason, unless `DWARF_GRAPH_GO_HELPER`, `DWARF_GRAPH_GO` and `DWARF_GRAPH_GOROOT` are set; the check's tests step builds `helpers/go-analyzer` and sets them itself. Tests of installed language tools skip unless `DWARF_GRAPH_PYTHON` (Python 3.13.15), `DWARF_GRAPH_NODE` (Node v24.18.0) and `DWARF_GRAPH_TYPESCRIPT` (the `lib/typescript.js` of TypeScript 6.0.3) hold absolute paths. The real Python validation fixture rows skip unless `DWARF_HARNESS_PYTHON_FIXTURE` names the approved interpreter folder.

The workflow [`.github/workflows/check.yml`](.github/workflows/check.yml) runs the full check on Windows, Linux and macOS runners, with Go archives and, on Windows, the llvm-mingw compiler verified against pinned SHA-256 digests. It runs on every push to a work branch (`build/`, `docs/` or `fix/`) and on manual dispatch. On Windows the check runs as two jobs, the `internal/core/agents` package's two halves and everything else (D199). A push reports a pass without running the full check when nothing but Markdown files has changed since the branch's merge base with `main`; manual dispatch always runs the full check. A ruleset on `main` accepts only commits whose `Check result` job has passed.

## Repository map

| Path | Contents |
|---|---|
| `contract/` | Standard-library-only contract packages: the ledger format and reader, the ledger appender, the law format, the draft launcher wire protocol and the draft ledger export format |
| `cmd/dwarf-harness/` | The terminal program: it starts or attaches to the colony's detached Core host, serves a plain line terminal over local IPC and runs the owner's setup commands |
| `internal/core/` | Core: agents, workspaces, validation, the ledger store, the detached host and its local IPC, providers and credentials, setup, durability, Git processes, the Windows executor and the graph wiring |
| `internal/core/inspection/` | Owner-only bounded timeline, retained-output, cause, spend, task, storage and export reads; guarded source-bound bodies and objects, no appender |
| `internal/core/session/` | Core's in-process Session seam: typed commands, durable-sequence results, events, live text and the durable final answer |
| `internal/core/terminal/` | The terminal program's settings, commands and labelled live and final display |
| `internal/undercurrent/` | Undercurrent's coupling graph service |
| `helpers/go-analyzer/` | The separately built Go dependency resolver that the coupling graph uses |
| `tools/check/` | The check |
| `tools/artgen/` | The generator of the fortress art sample, from text pixel maps |
| `docs/` | Designs, roadmaps, the contract register and research |
| `.scratch/dwarf-harness/` | The consolidated specification (`spec.md`) and the tickets (`issues/`) |
| `.scratch/fortress-gui/` | The fortress GUI's feature specification and research |
| `GLOSSARY.md` | Domain terms |
| `LEDGER-USER-NEEDS.md` | Who uses the three ledger contracts, and for what |
| `ARCHITECTURE.md` | Components, layers, packages, ledger and tests |
| `SECURITY.md` | How to report a vulnerability |

## Documentation

- [`docs/ROADMAPS.md`](docs/ROADMAPS.md) is the entry point: the reading order, the dependencies between steps, the status board and the working rules.
- [`docs/CONTRACTS.md`](docs/CONTRACTS.md) is the register of the interfaces between roadmaps, with each contract's version and status.
- The designs: [`DESIGN-CORE-AND-LAUNCHERS.md`](docs/DESIGN-CORE-AND-LAUNCHERS.md), [`DESIGN-ROUTING-LAYER.md`](docs/DESIGN-ROUTING-LAYER.md), [`DESIGN-UNDERCURRENT.md`](docs/DESIGN-UNDERCURRENT.md), [`RESEARCH-ADMISSIBLE-VALIDATION.md`](docs/RESEARCH-ADMISSIBLE-VALIDATION.md) and [`FIELD-PHILOSOPHY.md`](docs/FIELD-PHILOSOPHY.md). They record requirements and proposals, not what is built.
- The roadmaps: [`ROADMAP-CORE.md`](docs/ROADMAP-CORE.md), [`ROADMAP-ROUTER.md`](docs/ROADMAP-ROUTER.md), [`ROADMAP-UNDERCURRENT.md`](docs/ROADMAP-UNDERCURRENT.md) and [`ROADMAP-GUI.md`](docs/ROADMAP-GUI.md).
- Each package's documentation, its package comment, usually in `doc.go`, states what the package does. For the contract packages, the package documentation is the format.
- Most other files in `docs/` are research behind the design.

## Private records

Documents and code comments cite decisions by D-number, such as D45, and build decisions by B-number, such as B3. They also name `docs/DECISIONS.md`, `docs/CURRENT-RULES.md` and evidence files such as `c3-evidence/ticket-13-evidence.md` in plain text. These are the project's private records, which are not published.

## Support and contributions

The project offers no support and does not accept outside contributions for now. To report a vulnerability, follow [SECURITY.md](SECURITY.md).

## Licence

DwarfHarness is licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).

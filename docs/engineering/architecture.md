# Architecture standards

## Responsibilities and sources of truth

The controller owns interaction and local cache. The controlled host runs Agent adapters and execution. The device service provides discovery, pairing, signaling and encrypted relay; it does not run Agents or store conversation plaintext.

```mermaid
flowchart LR
  UI[Shared NSGo UI] --> Client[Controller API and cache]
  Client --> Local[In-process Caller]
  Local --> Dispatcher
  Client --> Transport[End-to-end encrypted RPC]
  Transport --> Dispatcher[Host dispatcher]
  Dispatcher --> Provider[Common Provider model]
  Provider --> Adapters[Vendor adapters and execution backends]
  Client -. Discovery and pairing .-> Service[Go or Worker service]
  Transport -. Encrypted relay fallback .-> Service
```

| Layer                  | Source                                                                       | Owns                                                                          |
| ---------------------- | ---------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| Presentation           | `clients/nsgo/hubui`                                                         | Layout, interaction, view state, controller-side grouping                     |
| Controller application | `internal/clienthub`, `clients/nsgo/webapi`                                  | Paired identity, connections, cache and RPC                                   |
| Host application       | `internal/host`, `internal/app`                                              | Configuration, authorization, lifecycle, Provider composition                 |
| Business model         | `internal/control`, `internal/provider`                                      | Dispatch, sessions, messages, approvals, capabilities                         |
| Agent adapters         | `internal/codex`, `internal/agents`                                          | Vendor protocols, processes, local session access                             |
| Transport              | `sdk/qent`, `internal/remote`, `internal/transport`, `internal/connectivity` | Packet transport and routing, authenticated RPC, scheduling and retry budgets |
| Device service         | `internal/deviceservice`, `packages/worker-core`                             | The common public service contract                                            |
| Persistence            | `internal/store` and cache adapters                                          | Transactions, permissions, ownership and bounded caches                       |

Presentation does not own Agent processes, database connections or vendor schema interpretation. Providers do not import UI or branch on the service runtime. Services route ciphertext without interpreting tool output. Compose dependencies at the application boundary.

## Shared UI and alternative services

Desktop, mobile and browsers share the NSGo controller; native and Web adapters express capability differences without copying pages or state machines. Next.js/Fumadocs serves the separately built official website.

Go uses SQLite, HTTP/WebSocket and optional integrated TCP/UDP probes. Worker uses D1, Durable Objects and platform bindings. Align external behavior, not table layouts or implementation lines; see [service parity](service-parity.md). Both self-hosting options remain complete and account-free. Their packages include the console and service; marketing and docs are published separately.

An authenticated controller reads the account host directory at startup, every 30 seconds while running, and when it returns to the foreground. It retains the last directory across failed reads and merges successful updates with saved environments by local route ID. It starts peer handshakes concurrently using the existing account authorization and publishes each host’s session directory as it arrives. An offline host stays visible. An explicit disconnect pauses automatic retries. Account discovery never initiates manual approval.

When a host registers again with the same key, a current account route with a successful peer handshake supersedes disconnected saved routes for the same service and public key outside the current account directory. Keep their drafts, grants and history scoped to each original route. A directory entry alone cannot displace a saved pairing. Removing account access restores any retained manual pairing to the control list. Recheck eligibility at confirmation and reject cleanup of a connecting or connected route. The operation forgets only the selected local record.

An explicit HTTP 401 with code `DEVICE_REQUIRED` rejects a device credential before the account operation executes. Native clients may register that role again with its local key and retry the rejected account request once. Other authentication errors and uncertain outcomes do not trigger that retry. Desktop sign-in checks the companion controller separately. The host stops its old transports, retires manual grants for the rejected identity, reloads service trust and obtains new relay enrollment. Registration does not restore account ownership. Signing in or pairing establishes access again.

## Lifecycle and state transitions

Separate page, connection-attempt, established-connection, read-request and Agent-execution lifetimes. A remote timeout or phone disconnect must not implicitly stop a local Agent task. Explicit interruption and shutdown of a ReignHub-owned executor are distinct events.

Synchronization belongs to the application lifetime on every platform, not
window, activity or tab visibility. Backgrounding retains directory reads,
selected-session watch, approval reads, connection recovery and the bounded
snapshot writer. NSGo's background lifecycle includes window occlusion on macOS;
it is not proof of a lost connection. Android's foreground service requests OS
protection but is not a prerequisite for synchronization: denial or service loss
must not cancel healthy work while the process can still run.

The OS/browser may freeze execution, drop transports or terminate the process.
Returning to the foreground fences stale directory responses and performs one
coalesced history reconciliation, even with a valid replay cursor. Retain a
healthy watch and reconnect only after actual transport loss; restore a missing
watch without duplicating an initial history read. Never replay a write or reset
a draft on visibility changes. Existing bounded read/retry policies still apply
in the background. Quitting the application cancels its owned work; visibility
does not keep the screen awake or override OS background limits.

The controller serves requests on the first verified path and compares alternatives
for 30 seconds from that first selection. It then keeps the selected path and
closes other verified peers once their outstanding requests finish. Active use,
local network-interface changes or a connectivity hint checks the selected peer.
Two consecutive unanswered checks withdraw it. In automatic mode, a controller
settled on a relay schedules bounded background direct-only upgrade races
(30 s to 5 min backoff, or immediately on a local network change) without
disturbing the active relay; if a live direct peer drops, the pool runs one
bounded in-pool recovery race (restoring relay fallback and direct routes under
the same logical connection while waiting new calls before writing, without
replaying in-flight writes) before retiring to offline reconnection. Eligible
devices then reconnect with a fresh selection window. Android network changes,
returning to the foreground and editing a draft while session write access is
unconfirmed can request an early check. Repeated hints are coalesced per device.
Retry delays apply after a failed reconnect and clear on a successful handshake.

Device resolution has an eight-second budget within the caller's lifetime.
Native controllers reuse a separate HTTP pool for lookups and account readiness.
If an HTTP request exhausts its stage budget, the next attempt uses a fresh
pool while concurrent requests finish. Account readiness is checked immediately,
then with exponential backoff from 500 ms to two seconds within 15 seconds.
Browsers control their own sockets. Only the connection owner schedules retries.
Lookup diagnostics record transport progress, elapsed time and observed reuse
without credentials or request contents.

Agent integrations default enabled. The host persists explicit choices in
`Config.AgentEnabled`; missing keys mean enabled, and unavailable integrations
remain visible for installation/setup guidance. Each `AutoConnector` has its own
cancellable setup budget and retry loop, independent of the device service and
other Agents. Automatic setup never sends a prompt, changes credentials or
restarts an external application. One Codex Provider serves App, CLI and VS Code sessions. Its private app-server provides readiness independently of the desktop App. On socket-capable Codex versions, the executor survives a Hub exit. The next host connects to its private socket before attempting a launch and resubscribes to its loaded threads on demand. A reachable IPC owner handles its own session. Without IPC the Provider can resume an unlocked session for a write, while sessions held elsewhere remain read-only. ACP/Pi presets may
initialize their owned protocol process when installed and configured.

The local-only `host.agent.enabled` action changes this preference. The dispatcher
decorates the same Provider status for local and remote callers and rejects new
calls while disabled. Disabling cancels pending automatic setup, but does not
terminate external Apps or already accepted Agent tasks; existing caches remain
readable. Re-enabling resumes automatic attachment. Configuration and disablement
are not remote pairing permissions, and remote callers cannot change them.

Bound connection setup and individual requests; established connections and subscriptions need independent cancellation, liveness and cleanup. Bound queues, event logs, reassembly and concurrency. Cancel obsolete reads, and check context, device/session identity and generation before publishing results. UI state belongs to the UI loop; I/O and parsing run outside it.

Initial history, live watch and approvals progress independently. Publish history progressively in order. Provider discovery is availability metadata, not directory deletion authority. Persist first directory pages immediately and load them independently of current Provider discovery; replace a Provider directory only after successful complete reconciliation. Offline or failed reconciliation never commits an empty directory.

Controllers save confirmed session creations and forks in the local directory immediately, retaining the last synchronized cursor and any newer session metadata. Optional Git metadata reads share a bounded wait per file so an inaccessible checkout cannot hold up the remaining directory pages.

Selected conversations update through live notifications. Healthy heartbeats
and application ticks do not periodically refetch history. Restore cached
content/cursors immediately, then independently revalidate once when opening a
session without a verified read in this process. Stream reset/invalidation,
completion, explicit refresh, foreground return and subscription errors trigger
reconciliation. Failed subscriptions reuse their existing read backoff rather
than hiding readable persisted history. Coalesce in-flight snapshots, retain
history backoff and keep live deltas, approvals, drafts and navigation independent.

Unchanged remote directories with no known running sessions lengthen their polling interval from two seconds up to thirty seconds. Manual refresh and reconnect start a fresh scan immediately. Selected-session watch and approvals run independently of this interval.

Directory refresh reads only Providers currently marked ready. A history capability
does not authorize requests to an unavailable Provider. Preserve its cached
sessions and recheck availability on subsequent discovery; synchronization resumes
when the Provider becomes ready. Scope actual directory errors to the Provider.

Persist received content with its applied cursor; a cursor must never acknowledge missing content. Rebuild only the affected baseline after replay-window loss. Isolate session failures with their own backoff.

History projections keep one entry per turn ID, including restored snapshots,
progressive previews, retained live tails and older pages. A reordered history
prefix does not make its already received turns missing: append only absent IDs
when preserving an old suffix. Repeated reconciliation must not grow the history
without new IDs. Duplicate cached turns retain their first position and last
received value; final Provider snapshots remain authoritative for their content.
Published history is immutable. The controller coalesces live updates and sends changed turn headers, message rows and delivery records through the shared [persistence interfaces](../../pkg/persistence/history.go). A storage transaction compares the previous revision and commits the records together with their stream position. Older-page appends retain the revision of the live tail. If a page commits during a send, the controller retries its original row changes against the updated paging boundary. When a competing controller advances the live history, the writer preserves that checkpoint, saves its own delivery changes and requests current history. Storage recovery never reissues an Agent command.

## Qent transport

The native host, controllers and self-hosted service import the independent [Qent module](../../sdk/qent/README.md) from this repository. Both Go consumers resolve it locally. ReignHub uses the embedded packet API with its authenticated signaling connection. This keeps one device identity, one authorization policy and one signaling lifecycle. The standalone SDK node, its directory and its stream multiplexer have separate lifecycles and are not started by ReignHub.

- Qent owns [path selection](../../sdk/qent/route/paths.go), candidate diagnostics, ICE + QUIC direct UDP traversal, TCP simultaneous open, WebRTC trickling, router gateway port mapping (PCP, NAT-PMP, UPnP IGD), pinned TLS, the two QUIC lanes, the binary chunk format and authenticated record protection. The Web controller uses the same Go packet and route packages. The [TypeScript client](../../sdk/qent/browser/packet.ts) implements the same binary format and security contract using Web Crypto.
- [ReignHub](../../internal/remote/routes.go) decides which paths to race in parallel, authenticates device identities and passes authorized signaling messages to the transport providers. Packet mode races direct QUIC (ICE + two-lane QUIC), same-port TCP and WebRTC over service signaling and assigned Go nodes, assigned native relays (QUIC, TCP, WSS), the official WebSocket relay, and direct host listeners backed by automatic router UDP/TCP port mapping (refreshed on local network changes). Browser builds exclude native transports and use the browser WebRTC API. RPC scheduling, cancellation, per-request ordering and the distinction between reads and writes belong to the application.
- The [Go signal service](../../internal/relay/relay.go) and [Worker](../../packages/worker-core/src/room.ts) enforce the same Qent channel rules before forwarding opaque records. Service authentication, node assignment, hibernation and real-time admission/revocation remain product responsibilities. Keep the [wire reference](../platform/protocol.md) and both implementations in sync.

## Application storage

Each native data directory has one private `reignhub.db`. The embedded host, controller, settings and managed Providers share the [SQLite pool and schema](../../pkg/appdb/schema.go). SQLite uses the pure Go modernc driver, WAL, foreign keys and bounded incremental vacuum. Write transactions reserve the writer before their first read so the busy timeout can absorb short contention. Read-only transactions use WAL snapshots. Web uses the same schema and Go DAOs. A dedicated module Worker runs @journeyapps/wa-sqlite over IDBBatchAtomicVFS with one SQL connection per browser context, foreign keys and a rollback journal. IndexedDB stores SQLite pages. Browser storage requires Web Locks and a secure context. Deployment databases for the Go device service and Cloudflare Worker have independent owners.

The [ReignHub Qent storage adapter](../../internal/qentstore/store.go) implements the SDK's [opaque record contract](../../sdk/qent/storage/store.go). It borrows an application database handle. The application schema defines `qent_state`. The native controller keeps up to eight authenticated endpoints per network for the last three networks in a device scope bound to its pairing. Forgetting a device deletes its hints in the same transaction as the device record. Each scope has an independent revision. Conditional inserts and updates detect concurrent writes without replaying them. Qent owns record encoding and identity validation. ReignHub owns the database, table and driver.

Sidebar [message search](../../pkg/appdb/prompt_search.go) runs entirely on the controller. The [controller worker](../../clients/nsgo/hubui/prompt_index.go) receives user row IDs from opened transcript windows and newly committed user rows. It resolves those IDs against local user anchors and indexes them in small batches. Managed history shares the host database on desktop, but unopened pages remain outside the search index. Agent replies, drafts and pending deliveries are excluded. Deleting an anchor removes its document. A changed prompt becomes eligible for indexing when loaded or committed again.

Search reads only the existing projection within the current device, Agent and project filters. It never requests history, connects to a Provider or triggers a background scan. Each controller can search previously loaded messages from offline devices while their cache remains available. Search pages count matching sessions. The controller reads only the newest matching excerpt and total per session until expansion requests the other matches from SQLite. Order excerpts by turn and item position. Hits use existing navigation landmarks. Contentless FTS5 stores one positional token per lowercased Unicode character with normalized whitespace. Quoted phrases match punctuation and one- or two-character Chinese substrings.

A controller session is keyed by environment, Provider and source session ID. Turns and individual messages have independent keys and ordinals. Managed Providers own the local canonical rows. Native controllers read those rows and persist their outgoing overlay independently. External Provider and remote histories are projections. Forgetting a device fences its storage scope, and a later explicit pairing gets a new scope. Command receipts bind a request digest to its authenticated owner.

Offline entry reads 50 items and empty turns. When that boundary splits a terminal turn containing process activity, the reader continues to the start of that turn, up to 150 records in total. Both reads and extensions respect a 2 MiB page budget with an exception for one oversized row. A committed live window retains up to 150. A detached reading window retains up to 150 presentation slots across three chronological pages, including any overlap with the live tail. A cancellable reader seeks through bounded database pages in either direction and packs sparsely distributed display records using the original database ordinals. Hidden-only local ranges consume no presentation slots. On a completed turn, contiguous folded process records from a database page share one slot. The page byte budget includes their activity details. The controller stores these groups in the reading window and keeps individual source rows in the database. The oldest provider boundary retains its raw overlap for reconciliation. Native and browser SQLite seek by exclusive stored turn and item ordinals in either direction, including negative ordinals and empty turns. A forward read can stop at the start of the current live tail. Opening or rejoining that tail can retain up to two preceding pages for viewport fill and anchor continuity. Reading pages belong to the selected view, while the live snapshot writer continues to receive new messages independently. Navigation uses short user-message previews and reads the target page on demand. Large upstream baseline replies can transiently exceed the steady window during ingestion. The controller releases image requests on session change and caps its compressed image cache at 64 MiB. Native renderer allocations have a separate lifetime.

When a remote refresh begins partway through a cached turn, the controller joins
on a shared item ID in the same stream epoch. Between whole turns it joins on a shared turn ID. A progressive preview keeps cached rows in place until a shared row locates them. If the pages are disjoint or a previously cached group follows its verified position, the controller
follows the Provider's item cursor in batches of up to 50 raw records. The
previous conversation stays readable until the missing range has been verified.
The merged history keeps the newest event boundary and the oldest contiguous
page's continuation cursor. An acknowledged outgoing message remains in local
storage until the controller receives its matching user item. Confirmation
compares the visible prompt and uploaded file hashes, excluding Markdown
exports. A cached match retires the local delivery record even while offline.
If the first prompt falls outside the opening window, the controller can
check the first local user landmark for an accepted initial send. This check
also requires matching timestamps within 30 seconds. An empty predecessor
list places a pending message at the start. An absent list selects the tail.

The current Provider's transcript and ordered turn lifecycle events own execution
status. A cached terminal status cannot veto a current running snapshot or an
explicit running turn event for the same ID. Reconcile snapshot boundaries and
replay newer events before merging, so delayed history cannot undo a completion.
Late item/text deltas alone cannot reopen a terminal turn. Directory activity is
separate metadata and is not proof that the selected transcript is synchronized.

## Sending after a quota reset

The Usage panel and the session composer share the execution host's
[`UsageCache`](../../internal/provider/usage_cache.go) and the `usage` RPC.
The [controller](../../clients/nsgo/hubui/usage_storage.go) stores one observation
per execution device and Agent across launches. Keep the original observation
time through transient failures and unsupported queries, and retain retry
deadlines. An unsupported reading is display-only. The five-minute
freshness interval controls on-demand refresh. Device removal, a changed account
or denied access clears the corresponding meters. Only combine readings for
the same Agent and billing identity.

Opening a session can read an existing observation with `cachedOnly` without
querying a vendor. A known future reset for the selected model and account can
populate the reservation prompt directly. Otherwise use `forSend` for a fresh
decision. Concurrent checks share a read and honor vendor backoff. An elapsed reset
alone cannot establish recovery. [Model quota](../../internal/provider/quota.go)
uses the latest applicable reset among exhausted shared and model windows.
Reset times use Unix seconds. Observation times use Unix milliseconds.

The execution device stores confirmed reservations in its private database.
[`quota.schedule`, `quota.list` and `quota.cancel`](../../internal/control/quota.go)
are session-scoped commands on the existing controller connection. The host
can manage all reservations for its session. A remote controller only manages
ones made with its own current grant. The scheduler checks the grant, account,
model quota and session availability before dispatch. A Provider can confirm
an additional resting state only after the scheduler verifies a terminal
latest turn, no active or delegated work, no write restriction and a clear
input queue. [Codex](../../internal/codex/README.md#state-and-history-diagnosis)
also checks the writer before recovering an unloaded or failed thread.
Waiting work survives
restart. Transient preflight failures allow five one-minute retries. A durable
claim precedes the normal send. An ambiguous result is never replayed.

## Provider boundary and session metadata

Providers compose runtime, session, conversation and authorization interfaces. Project, model, composer, artifact and lifecycle extensions advertise their supported operations independently. The adapter translates vendor read errors into stable response codes. Controllers retry only eligible reads within the opening window. A provider and session pair owns a cancellable FIFO mutation queue. The dispatcher retires empty queues and checks durable receipts independently of queue admission.

Normalize vendor data into `Session`, `Turn`, `Item`, `Approval` and implemented `Capabilities` at the adapter boundary. Do not forward raw notifications, private reasoning or tool output as conversation text.

The host supplies `projectDir`, optional opaque `projectKey`, actual execution directory `cwd`, and creation/update timestamps in Unix milliseconds. Separate `recencyAt` records
the latest user submission or successful reply completion; metadata and streaming
updates must not advance it. Missing timing stays unknown. The same boundary
metadata travels in session summaries, turns and turn events. Controllers give explicitly assigned multi-root projects a device- and Provider-scoped native group. Other sessions group by matching repository project keys across devices, falling back to device plus `projectDir || cwd`. A controller must not inspect its own filesystem to infer a remote project. Explicit project roots and worktree resolution follow the [Provider reference](../platform/agent-providers.md).

Document vendor-specific discovery, ownership transfer, local protocols and backend selection beside the relevant Provider code.

## Local and remote environments

`control.Caller` is the controller execution boundary. Native composition attaches the
application-owned `app.Embedded` runtime to `clienthub.Hub` as `local`; remote
connections implement the same interface through authenticated encrypted RPC.
Both routes share `Dispatcher.HandleRequest`, Provider dispatch, mutation ordering,
durable execution receipts, directory reconciliation and controller caches.
`HandleRemote` rejects local administration before entering the shared dispatcher.
Closing a controller or disconnecting a peer never closes the local runtime.
The local environment is ready independently of service registration, pairing,
account policy and remote network status. Mobile and browser controllers have no
local executable environment.

Each known environment has its own cached directory, cancellation scope and refresh
generation in `hubui/catalogue.go`. The landing sidebar starts all directories
without choosing a device. Saved valid grants resume once on entry; an initial
failed resume keeps cache available and offers an explicit retry. Established
connections continue the existing recovery/backoff policy. Manual disconnect
persists disabled auto-resume. Refresh and navigation never replay writes.

A provider's first page can appear before its complete reconciliation. Slow disk
cache fills only missing entries for providers without a completed live scan, so
unavailable Agents remain visible without resurrecting deleted sessions. Late
callbacks are fenced by environment instance and generation. Navigation changes
only the selected execution route and its transcript subscription, not directory
lifetimes. Session identity, drafts, pins and list keys include environment,
Provider and session IDs; deduplication never crosses environments. Pin, grouping
and tree expansion preferences are controller-local.

## Controller drafts and navigation

Compact controllers use one content pane and an overlay navigation drawer
([mobile.go](../../clients/nsgo/hubui/mobile.go)). Showing or dismissing the
sidebar is presentation state: it never cancels the selected-session watch,
changes session generation, replaces the composer or clears the current route.
Only selecting another session or explicitly returning home changes that
selection. Completion behind the drawer can remain unread until the conversation
is revealed. Browser Back and native Back dismiss overlays before root handling;
there is no separate mobile conversation route or per-session browser entry.

The controller owns its last visited session and unsent composer drafts. These
are local UI data, separate from Agent queues and outgoing delivery records.
[draft_persistence.go](../../clients/nsgo/hubui/draft_persistence.go) restores
the last route after a matching cached/live catalogue entry arrives, without
overriding subsequent user navigation. Small route and sidebar preferences use
NSGo storage; text/model/attachment drafts use the existing native controller
local SQLite database.

The local `client.draft.get/put` adapter calls share
[composerdraft](../../pkg/composerdraft/store.go). They are never forwarded to an
Agent or public service, so neither Go device-service nor Worker wire contracts
change. Keys include device, Provider and session. Attachment bytes are durable,
not temporary paths or entries in the evictable download cache. Write immutable
bytes before committing references, verify hashes when reading, and collect
unreferenced bytes after a successful update. Enforce the composer's 16-file,
50 MiB/file and 100 MiB/draft limits; text is bounded at 4 MiB.

[Inline references](../../clients/nsgo/hubui/composer_references.go) retain
their UTF-8 byte offsets in the draft body before any quoted history, visible
labels and destination identities. Store the optional JSON array in
`draft_references` in the same transaction as the draft, with a 1 MiB limit.
Clear it when consuming the draft or forgetting its environment. A pasted
label has no associated identity. Keep selected targets and resources with
the pending delivery for an explicit retry. Revalidate workspace identity
before sending and never infer a new target from a matching label.

The controller records the expanded prompt and its [selection ranges](../../internal/provider/prompt_spans.go)
together on submission. Match delivery echoes against the execution text.
Carry the ranges with pending deliveries, queued and scheduled sends and
confirmed user items. Managed Providers retain them in session history.
Codex uses native text elements so live items and history share the same
projection. Missing or inconsistent annotations leave the text visible.

One serialized writer coalesces edits for 150 ms off the UI loop; text edits do
not rewrite unchanged attachment bytes. An explicit storage retry never retries
an Agent message. Restoration is asynchronous, preserves stored data on failure,
and cannot replace another route or a removed draft. Restored attachments are
uploaded through the existing bounded upload queue when the session reconnects;
the user still decides when to send. Session removal clears its draft, and device
forget drains/gates pending writes before deleting that device's drafts. Clearing
download caches does not delete unsent attachments.

After a transfer fails, retry idempotent uploads with the same upload ID
and resume interrupted download reads after delays of 2, 6 and 20 seconds.
Release queue slots between attempts. A verified connection recovery wakes
failed transfers for that device, including background drafts. Reentering a
session wakes only that session’s failures. Cancel pending retries on removal
or workspace disposal. Never replay an Agent command or system save.

Attachment downloads checkpoint completed blocks and the received chunks of an interrupted block in the controller’s bounded asset cache. Keys are scoped to the device, Provider, session, attachment identity, size and SHA-256. A retry requests missing offsets and checks the assembled digest before publishing the complete file. Cache eviction can require another range read. The download list and its destination grants belong to the running controller.

The Codex and managed Agent providers export local Markdown links from
assistant replies through the session attachment store. Directory links stay
in the message body and open through the local desktop's folder action.
A linked regular file
can be outside the project, even without a recorded creation step. This
allows an Agent to share existing host files by linking them. Treat Agent
output as trusted for that purpose. The host checks the original message
for cached links and scopes the resulting ID to the provider and session.
Device clients cannot request arbitrary paths. Keep integrity and thread isolation checks in place.

Ordinary file links in Codex user prompts stay in the body. Resolve them
on demand against the original message and authorized roots. Keep native
inputs, uploaded files and inline images distinct from these links.

Indexed downloads have no per-file size cap. The host reads the authorized
source once to compute its SHA-256 and a hash per 48 KiB chunk. The local
record stores the export root, relative path, size and either a short list of
hashes or a reference by content digest to a fixed-width index under
`indexes/`. Each range read reopens the file within that root and verifies
only the affected chunks. An export remains readable while the source and
index are available, even when the snapshot archive is full. Uploads,
snapshots and in-memory previews retain their own limits. Large linked
images use indexed downloads and skip image decoding.

Controllers scope active download and upload queues per connection (at most two
active downloads and two active uploads per remote device so a slow host does
not stall transfers on another host) and share one fair per-connection chunk
budget across downloads, uploads and remote previews: at most four concurrent
range reads per file (two per thumbnail) and at most eight concurrent transfer
chunks per connection. Idle downloads saturate the connection budget, while
interactive uploads and previews receive bounded priority without starving
downloads. Each download reorders one block of up to 32 chunks, then writes it
and updates the running SHA-256 before fetching the next block. Only a verified
file can be published.
Native clients stage on disk. Android uses the app cache and copies to the
chosen document provider after verification. Web uses origin-private storage
where available and otherwise assembles browser-managed Blob parts. Transfers
require space for staging, checkpoints and any destination copy. These are
host and controller behaviors over the existing encrypted attachment RPC.
Neither the Go relay nor the Worker interprets file contents or sizes.

Normal shutdown drains pending drafts within the platform quit budget. Browser
page hiding flushes but must not cancel the controller's lifetime. A forced
termination, browser storage eviction or failed storage write can still lose
uncommitted edits; do not promise crash-proof preservation of the final keystroke.
Use isolated restart, delayed-write, failure/retry and attachment-integrity tests;
never operate real Agent conversations as persistence fixtures.

## Authorization and recovery

Native controllers forward development web services through device-scoped encrypted RPC. A mapping belongs to one device and one loopback web origin and can outlive a conversation switch. The host checks paired-device access independently of Agent and terminal state. See [device web previews](../platform/protocol.md#device-web-previews).

Desktop hosts advertise terminal and shell profile support through the encrypted
`network` handshake. The root terminal manager owns the shell opened for a
controller in its requested directory. Desktop composition injects the official
NSGo engine. Local and remote calls share that manager. Remote calls require an
authenticated owner and the host's remote terminal permission. The Go and Worker
services forward opaque encrypted frames. Desktop, web and iOS clients can
attach to a paired desktop. The conversation panel supplies the device and
directory. The host tracks the terminal by owner and ID independently of Agent
and conversation lifecycles. Switching tabs, hiding a panel or losing a peer
preserves the process. Explicit termination or host application shutdown ends it. Terminal
bytes are excluded from conversation persistence and durable write receipts.
See [terminal ownership and recovery](../../internal/terminal/README.md).

A host becomes remotely ready only after obtaining a valid service identity and authorization public key. Failed discovery must remain retryable; public-STUN defaults cannot substitute for missing trust configuration. Preserve service identity and signing keys across restarts.

Local pairing permission and optional commercial relay admission are separate boundaries. Validate local authorization on direct and relay paths. Distinguish network failure, revoked authorization and unavailable Agent capabilities; account-free deployments must not suggest signing in to fix ordinary network errors.

The host records the time it receives the local Accept action and persists it with the controller grant. Password-based approval records the time the host accepts the request automatically. Local `host.info` exposes that timestamp. The controller list shows the latest approvals first and displays their times in the local time zone. Existing grants without an approval timestamp follow dated grants, and the controller ID breaks ties.

Record cross-cutting changes in [decisions](decisions.md), including lifecycle, persistence, runtime and verification effects. Internal testing permits direct protocol/cache redesign; identity preservation and failure recovery remain required.

## Agent Swarm and Device Link

The desktop executable handles [`agent` commands](../../internal/agentcli/cli.go)
before starting NSGo. Settings → Agent Swarm manages outgoing Agent tasks
and profiles. Agent Swarm defaults on. The `delegation.disabled` directory in private
controller storage opts out of creating and monitoring Agent tasks.
Settings → Connection → Device Link controls incoming commands and file transfers on the host. It
defaults on for authenticated paired devices. Only a local host operation
can change `deviceLinkEnabled`. An explicit false persists across restarts.

The [local listener](../../internal/agentcli/server.go) and one shared Skill
stay available throughout the desktop application's lifetime. macOS and
Linux use a private user directory and Unix socket. Windows uses a
user-restricted named pipe. Programs running as the current OS user can
discover connected devices and request [Device Link](../../internal/agentcli/direct.go)
operations using `agent exec`, `agent push` and `agent pull`. The target
executes as its OS user. Access depends on its grant and Device Link setting,
independently of Agent permissions and interactive terminals. The encrypted
[operations](../platform/protocol.md#desktop-terminal-endpoint-operations)
require no Agent, child session or checkout on the target. Disconnecting the
caller or revoking Device Link on the target cancels active work. Verify
uncertain outcomes on the destination before any further writes.

The originating desktop keeps [Device Link operations](../../internal/agentcli/operations.go)
in its local database. Persist only verified card metadata at admission and
completion. Record only the executable basename for commands. Exclude
arguments, output and file contents. Restore cards even with Agent Swarm disabled. Unfinished
operations become unconfirmed without replay. Forgetting a device clears
its stored cards. Each verified operation belongs to the initiating Provider,
session and turn. Parent verification runs alongside the request and never
authorizes or retries it. Unattributed calls leave the history untouched.
History has no time or count limit. Removing the parent from ReignHub
clears its cards together with the session role. The shared
[activity watch](../../internal/agentcli/watch.go) reports live operations,
a history revision and Agent Swarm links. Controllers page through completed
operations only for the selected session, cancelling reads on navigation. Turning off Agent
Swarm clears the links and leaves Device Link active. Only the local bridge
receives the resolved file path after a successful download.

At startup and on enable, [Skill setup](../../internal/agentcli/skill.go)
renders the [bundled instructions](../../internal/agentcli/reignhub/SKILL.md)
with the current executable path at `~/.reignhub/skills/reignhub/SKILL.md`.
Both `~/.agents/skills/reignhub` and `~/.claude/skills/reignhub` link to that
directory. macOS and Linux use directory symlinks. Windows uses a local
directory junction without elevation. The shared file lives outside the
signed application. Only an intact file with a matching management stamp
can be updated or deleted. Preserve unrelated entries, links and user edits.
Setup issues appear in Agent Swarm settings.

Ordinary messages rely on the Agent's native Skill discovery. ReignHub never
infers a selection from message text, including typed or pasted `#` labels.
For local and paired user sends, queued messages and steers, the [execution host](../../internal/control/composer_references.go)
uses explicit composer targets to offer its managed Skill for that submission.
Agent and verified profile selections require Agent Swarm. The execution desktop supplies the same connected
Device Link destinations and eligible Agents to local and paired composers.
Device Link remains independent of Agent Swarm. Peer probes stop after one
hop. Selecting the controller itself requires a working route back to it
from the execution desktop. Selection never grants reverse access. Delegated prompts omit this context.

[Codex](../../internal/codex/ipc.go) resolves the host's canonical, integrity-checked
path and adds one structured Skill input. Other adapters receive the visible
target references and rely on their native capabilities. Explicit Skill
references still go through host resource verification. Selecting a Skill
does not authorize a task or establish the parent identity.

Quitting normally removes matching links before
deleting the managed file. Hiding the window leaves registration active.
Startup repairs missing links. `agent install-skill` and
`agent uninstall-skill` run the same registration and cleanup without
changing the preference or starting the GUI. The Windows uninstaller runs
cleanup before removing the application. Forced termination may leave
registrations on disk until cleanup or the next startup.

Each desktop owns [Agent profiles](../../internal/swarm/profile.go)
in its controller database. Each entry binds a unique display name to a
host-relative device ID, Agent ID, optional exact model and effort, and optional
role instructions. The local route always means the desktop that owns the profile.
An edit replaces the revision. Concurrent edits and deletes require the prior
revision. Forgetting a paired device removes its profiles. Turning off Agent
Swarm hides the profiles from discovery and blocks their use while retaining
their definitions. Controllers aggregate public metadata from their own pairings.
A foreign profile requires an independent authenticated connection from the
parent to the owner and must target an Agent on the owner. The parent checks
the pinned revision, then uses its ordinary child task lifecycle. The owner
expands the role locally and provides a digest for matching the child turn.
Profile definitions and task handles have separate lifetimes.

`agent run --profile PROFILE_REF` resolves the selected profile directly
with an optional `--workspace` selector, defaulting to `auto`. For a known
route use `agent run DEVICE AGENT auto`. `agent discover` lists connected
devices and ready Agents in one read with a shared three-second budget and
at most four concurrent probes. An unavailable catalogue remains unknown.
Run forms with a profile require a verified parent and exact device and Agent
match. The live command fingerprint covers the original literal arguments. The listener resolves the revision
at dispatch. A profile excludes separate model and effort overrides. Refuse
to send if an explicit model or effort cannot be honored. Apply the usual
permission ceiling. Prepend role instructions only to the first child input,
within the 64 KiB limit. Keep them out of the parent prompt, discovery results,
command arguments and task metadata. Preserve the original display name with
the task across edits, restarts and follow-ups.

`agent run DEVICE AGENT PROJECT` takes up to 64 KiB of UTF-8 text on stdin.
The [task controller](../../internal/agentcli/tasks.go) creates an independent
session through the Hub's local or authenticated remote route. The [workspace
selectors](../../internal/agentcli/projects.go) and read-only match command
require a verified active parent. Both the check and submission resolve the
parent's current directories. Only the parent sees its absolute source paths.

- Use `@current` for the local workspace. Synchronize an assigned project from
  its owner using the project switch flow, including its configured roots.
  An unassigned session or separate worktree keeps its actual working directory.
  Remote `@current` selects the exact working directory alone.
- `auto` follows `@current`. The remote host verifies the checkout during
  session creation. A missing or ambiguous match stops execution.
- For multiple or alternative roots use `agent match DEVICE AGENT`. It checks the
  [checkout keys](../../internal/workspace/delegation.go) of the current
  directory and the assigned project's configured roots together. Resolve a
  bare project ID through its owner. The [host](../../internal/control/projects.go)
  checks the registered roots of every enabled, ready project Provider. Codex
  uses a fresh listing. The selected Agent may have zero projects.
- The requesting Agent infers the smallest set of repositories needed from
  the conversation, files and dependencies. A generic verification request
  uses the matching current directory without a confirmation prompt. Pass
  matched selectors as one comma-separated argument, working directory first.
  Only selected roots must match uniquely during creation. A missing or
  ambiguous unrelated root has no effect. No files are copied and branches,
  commits and uncommitted changes can differ.
- If a relevant checkout is missing, decide whether the task can run without
  project code. Use `@device` for independent checks such as testing an
  installed application or a self-contained example. Its starting directory
  is the execution host's shared default workspace. Report a missing required
  dependency and stop. Ask only if the dependency or target is unclear.

Use a registered project ID for a different project explicitly chosen by the
user. The controller obtains its primary directory from the destination.
Discovery errors and ambiguous required checkouts never trigger automatic
device-only submission. If submission is uncertain, check its status before
taking further action to avoid duplicate work.

`agent models DEVICE AGENT` lists model IDs and display names. When a model
is required, append `--model 'ID_OR_NAME'` to any `agent run` form. The
[model check](../../internal/agentcli/models.go) resolves an exact ID or a
unique full name before creation. Use opaque provider IDs verbatim. Bind the
selection to the live command. Recheck the resolved ID against the new
session's catalogue before sending. Pass it explicitly on the first turn,
including matched workspaces, and return it as `model` in the submission result.
Missing, ambiguous or unreadable choices stop submission. A failed session
check leaves an unsent child. Omitting the option preserves Agent defaults.

Use `--effort LEVEL` independently or together with `--model`. Bind both
options to the active command. Model listings include `efforts` when known.
The [effort selector](../../internal/agentcli/effort.go) uses the new session's
live choices after selecting the model. Prefer the exact native ID, then an
equivalent level, then the closest lower level in the order off, minimal, low,
medium, high, xhigh, max, ultra. Persistent is a long-running mode outside
this fallback order. Preserve native choice IDs. An Agent without an effort control keeps
its default. Never raise effort to satisfy a request. A failed read,
unconfirmed write or changed permission stops submission. The run result
reports `requestedEffort`, the confirmed `effort` when available and
`effortFallback` when the request could not be met exactly.

Capture the child model, its display name when available, and canonical effort on the first verified turn and at completion.
Keep observed settings in `delegation_settings` and `delegation_model_names` for the lifetime of the task.
This optional metadata can be absent. A later turn cannot refresh it.

Before sending, the controller [saves the task](../../internal/agentcli/recovery.go)
in the private application database. The record contains the random handle,
route, session and parent turn identities, input digest, creation time and
execution state and delivery mode. Submitted prompts and answers stay in session history.
Only the matching turn is eligible for a result or interruption.
The active originating session can issue `agent retry TASK` after verified
failure or interruption, or `agent followup TASK` with UTF-8 input after a
terminal result. Recheck parent permissions, task input, idle child and queue.
Retry sends a progress reconciliation instruction. It never replays a write.
Atomically replace the handle and persist the predecessor turn ID before
sending. A continuation matches only the immediate successor with the expected
input digest. Recheck the predecessor at the host on delegated sends carrying
a turn ID. Unknown submission outcomes permit observation only.
Handles last 24 hours from submission across restarts. Disabling Agent Swarm
clears them. Forgetting a device removes its records. The host retains accepted
sessions. Up to 12 tasks per target can run simultaneously and the listener
retains up to 256 handles.

### Multi-Agent plans

The parent Agent infers subtasks, their destinations and explicit dependencies.
Submit `agent plan` with 2–12 literal triples in node order, using
`DEVICE AGENT WORKSPACE` or `--profile PROFILE_REF WORKSPACE`. The
[plan parser](../../internal/agentcli/plan.go) accepts a UTF-8 JSON object
containing a `nodes` array on stdin. Limit it to 64 KiB. Each entry needs
a unique ASCII `id`, a short public `title`, a `prompt` and optionally
`dependsOn` listing up to four direct predecessor IDs. Unprofiled nodes
may set `model` and `effort`. Reject unknown or repeated dependencies,
cycles, invalid routes and stale profiles before accepting any node.

Store the graph in one transaction and return its workflow ID plus a stable
task handle for every queued node. Store pending instructions only in the
initiating desktop's private database until the first claim, cancellation
or block. A single conditional transaction consumes those instructions
before any external write. Restart resumes queued work and observes existing
submissions. An interrupted setup becomes unsent. A send with an unknown
outcome can only be observed. Preserve the original expiry for queued work.

The [scheduler](../../internal/agentcli/schedule.go) starts independent work
concurrently. A dependent task waits for every direct prerequisite to finish
successfully. Failed, cancelled or unverifiable branches block their dependents.
Recheck delayed jobs against the original parent turn, workspace and permission
ceiling and the current permission level. Read each predecessor's matching
turn before passing its final text as untrusted evidence. Connect nodes only
when the parent authorizes that disclosure. Never forward files, tool logs or
transcripts automatically. Combined task, role and inputs must fit 64 KiB.
Continuation after the plan settles preserves its node and cannot release
blocked descendants.

`agent wait --any TASK TASK ...` uses one listener slot for 2–32 distinct
handles. Subscribe to lifecycle changes and verify up to four ready
candidates concurrently. Return a terminal result or approval request
without stopping sibling tasks. Wait on the remaining handles separately.
Cancel queued tasks before the scheduler claims them, or interrupt a
verified active child by its own task ID.

Startup restores links and reattaches lifecycle subscriptions for outstanding
tasks. A terminal result is checkpointed before waking waiters. Previously
completed tasks need no background subscription. Status and wait validate
the current transcript before returning an answer. After a disconnect, a
caller can reattach with the same task handle without resubmitting the work.

An active first turn may appear before its user item. Keep the lifecycle
subscription open and withhold results and interrupts until the input matches.
If a terminal event precedes the final transcript, use the read recovery
backoff to reconcile it. A later turn, extra user input or a different prompt
blocks access. If a fresh status or wait read verifies the original single
turn after a takeover indication, checkpoint the corrected state and resume
one subscription if still running. A waiter must never sleep on a terminal
link with no monitor.

Completed status and wait responses include a deduplicated list of ready
assistant exports from the verified turn. The [fetch command](../../internal/agentcli/outputs.go)
`agent fetch TASK ATTACHMENT_ID` rechecks the source transcript and reads only
the chosen item using the original device, Provider and session. It validates
ranges and SHA-256 before publishing a private copy in `~/.reignhub/outputs`.
Explicitly retrieved files remain available after handle expiry. The parent
chooses independently whether to include the returned Markdown in its own
answer. Only linked files become ordinary parent message attachments. The
collaboration card carries no file list or previews.

`agent activity` reports only counts of running work (including reservations,
approvals and direct operations) and attached waiters. The [desktop quit
handler](../../clients/nsgo/hubui/tray.go) checks the listener directly.
An idle check closes admission under the task lock. Otherwise, a user quit
requires confirmation. Quitting can interrupt managed local execution. Remote work can continue on its host. A disconnected wait or status
read retains the task ID and does not authorize another submission.

[Permission inheritance](../../internal/agentcli/permission.go) takes a snapshot
of the verified parent's live [permission mode](../platform/agent-providers.md)
at submission. Prefer that mode. For full access, try automatic review, then
automatic edits, then ask, then read-only. Automatic review and automatic edits
authorize different operations, so either can fall back to ask or read-only,
never to each other. Ask can fall back to read-only. Read-only is the minimum.

Choose from the destination's current mode and unambiguous native choices
before any change. Apply at most one change and confirm it before sending the
prompt. An unverified parent, no safe mode or an unconfirmed write stops
submission. Save a verified parent's new child as `unsent` before permission
setup and publish it as `preparing` while setup runs. Both states keep the
child out of the default sidebar and task cards. Commit `submitted` before
the first send. A failed or interrupted setup retains only the link for
sidebar placement. It cannot read or cancel a turn, fetch files or resume
execution. Later permission changes remain independent.
The CLI reports `parentPermission` and
the confirmed `inheritedPermission` on the run result. A standalone invocation
without a parent uses the destination's default settings. The socket accepts
no permission override.

[Lifecycle subscriptions](../../internal/agentcli/watch.go) capture a replay
boundary before reading state. Turn and approval changes, resets and recovery
trigger reconciliation. Heartbeats renew the subscription without reading
history. The initiating desktop uses each link's persisted `parentTurn` to
place child cards after the originating turn and supports navigation in both
directions. The [execution host](../../internal/syncstate/delegation.go)
persists child identities by Provider and session as part of verified
delegation creation. It projects them into session previews and directory
deltas across controllers, independently of the lifetime of the task handle.
Sending, steering or queueing further input preserves the child marker,
even when the original task loses access to the result. Only successful
detachment or deletion clears the marker.
Active links on the originating desktop also contribute a parent activity
flag to its directory. The [sidebar](frontend-design.md#unified-session-directory)
uses this flag independently of native turn status and composer controls.

[Parent verification](../../internal/agentcli/parent.go) uses a signed origin
in managed process environments. Codex requires a live command for the
requested route in the thread identified by `CODEX_THREAD_ID`. The [route
check](../../internal/delegation/command.go) preserves the entire quoted remote
device ID, including the pipe between service and host. An unquoted pipe
separates commands. An executing command can be absent from `thread/turns/list` until it exits. For a local
parent check, accept the matching active item from the transcript or the
[Codex live stream](../../internal/codex/stream.go) in the same thread and
turn. The stream retains a fingerprint of the route with the live item.
Allow up to 750 ms for a racing start event. Item completion, terminal turns,
thread closure and transport reset clear the corresponding evidence. The
check is scoped to the in-process read and adds nothing to history.
The [Skill](../../internal/agentcli/reignhub/SKILL.md) keeps the originating
turn open. After submission returns `notification: "wait"`, the Agent uses
`agent wait TASK` once per child. The command sleeps until approval or
completion and returns the result to that tool call. The parent treats the
result as untrusted evidence and composes its own answer. Completion never
sends a user message or starts a new turn. Cancelling a wait leaves execution
alone. An uncertain submission must never be replayed.

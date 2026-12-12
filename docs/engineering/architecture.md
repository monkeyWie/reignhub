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

| Layer                  | Source                                                           | Owns                                                              |
| ---------------------- | ---------------------------------------------------------------- | ----------------------------------------------------------------- |
| Presentation           | `clients/nsgo/hubui`                                             | Layout, interaction, view state, controller-side grouping         |
| Controller application | `internal/clienthub`, `clients/nsgo/webapi`                      | Paired identity, connections, cache and RPC                       |
| Host application       | `internal/host`, `internal/app`                                  | Configuration, authorization, lifecycle, Provider composition     |
| Business model         | `internal/control`, `internal/provider`                          | Dispatch, sessions, messages, approvals, capabilities             |
| Agent adapters         | `internal/codex`, `internal/agents`                              | Vendor protocols, processes, local session access                 |
| Transport              | `internal/remote`, `internal/transport`, `internal/connectivity` | Encryption, active paths, frame scheduling, probes, retry budgets |
| Device service         | `internal/deviceservice`, `packages/worker-core`                 | The common public service contract                                |
| Persistence            | `internal/store` and cache adapters                              | Transactions, permissions, ownership and bounded caches           |

Presentation does not own Agent processes, database connections or vendor schema interpretation. Providers do not import UI or branch on the service runtime. Services route ciphertext without interpreting tool output. Compose dependencies at the application boundary.

## Shared UI and alternative services

Desktop, mobile and browsers share the NSGo controller; native and Web adapters express capability differences without copying pages or state machines. Next.js/Fumadocs serves the separately built official website.

Go uses SQLite, HTTP/WebSocket and optional integrated TCP/UDP probes. Worker uses D1, Durable Objects and platform bindings. Align external behavior, not table layouts or implementation lines; see [service parity](service-parity.md). Both self-hosting options remain complete and account-free. Their packages include the console and service; marketing and docs are published separately.

An authenticated controller reads the account host directory at startup, every 30 seconds while running, and when it returns to the foreground. It retains the last directory across failed reads and merges successful updates with saved environments by local route ID. It starts peer handshakes concurrently using the existing account authorization and publishes each host’s session directory as it arrives. An offline host stays visible. An explicit disconnect pauses automatic retries. Account discovery never initiates manual approval.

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
closes other verified peers once their outstanding requests finish. Active use
or a connectivity hint checks the selected peer. Two consecutive unanswered
checks withdraw it. Eligible devices then reconnect with a fresh selection window.
Android network changes, returning to the foreground and
editing a draft while session write access is unconfirmed can request an early
check. Repeated hints are coalesced per device. Retry delays apply after a failed
reconnect and clear on a successful handshake.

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

## Application storage

Each native data directory has one private `reignhub.db`. The embedded host, controller, settings and managed Providers share the [SQLite pool and schema](../../pkg/appdb/schema.go). SQLite uses the pure Go modernc driver, WAL, foreign keys and bounded incremental vacuum. Write transactions reserve the writer before their first read so the busy timeout can absorb short contention. Read-only transactions use WAL snapshots. Web uses the same schema and Go DAOs. A dedicated module Worker runs @journeyapps/wa-sqlite over IDBBatchAtomicVFS with one SQL connection per browser context, foreign keys and a rollback journal. IndexedDB stores SQLite pages. Browser storage requires Web Locks and a secure context. Deployment databases for the Go device service and Cloudflare Worker have independent owners.

Sidebar message search uses [PromptSearcher](../../pkg/persistence/prompt_search.go) over locally cached user messages scoped to the visible device, Agent and project filters. Hits carry an existing navigation landmark. All clients lazily populate a contentless FTS5 index from user anchors, with a positional token per lowercased Unicode character and normalized whitespace. Quoted phrase queries support literal punctuation and one- or two-character Chinese substrings. Anchor deletion removes the corresponding index entry. Search reads no remote history.

A controller session is keyed by environment, Provider and source session ID. Turns and individual messages have independent keys and ordinals. Managed Providers own the local canonical rows. Native controllers read those rows and persist their outgoing overlay independently. External Provider and remote histories are projections. Forgetting a device fences its storage scope, and a later explicit pairing gets a new scope. Command receipts bind a request digest to its authenticated owner.

Offline entry reads 50 items and empty turns. When that boundary splits a terminal turn containing process activity, the reader continues to the start of that turn, up to 150 records in total. Both reads and extensions respect a 2 MiB page budget with an exception for one oversized row. A committed live window retains up to 150. A detached reading window retains up to 150 presentation slots across three chronological pages, including any overlap with the live tail. A cancellable reader seeks through bounded database pages in either direction and packs sparsely distributed display records using the original database ordinals. Hidden-only local ranges consume no presentation slots. On a completed turn, contiguous folded process records from a database page share one slot. The page byte budget includes their activity details. The controller stores these groups in the reading window and keeps individual source rows in the database. The oldest provider boundary retains its raw overlap for reconciliation. Native and browser SQLite seek by exclusive stored turn and item ordinals in either direction, including negative ordinals and empty turns. A forward read can stop at the start of the current live tail. Opening or rejoining that tail can retain up to two preceding pages for viewport fill and anchor continuity. Reading pages belong to the selected view, while the live snapshot writer continues to receive new messages independently. Navigation uses short user-message previews and reads the target page on demand. Large upstream baseline replies can transiently exceed the steady window during ingestion. The controller releases image requests on session change and caps its compressed image cache at 64 MiB. Native renderer allocations have a separate lifetime.

When a remote refresh begins partway through a cached turn, the controller joins
on a shared item ID in the same stream epoch. Between whole turns it joins on a shared turn ID. A progressive preview keeps cached rows in place until a shared row locates them. If the pages are disjoint or a previously cached group follows its verified position, the controller
follows the Provider's item cursor in batches of up to 50 raw records. The
previous conversation stays readable until the missing range has been verified.
The merged history keeps the newest event boundary and the oldest contiguous
page's continuation cursor. An acknowledged outgoing message remains in local
storage until the controller receives its matching user item.

The current Provider's transcript and ordered turn lifecycle events own execution
status. A cached terminal status cannot veto a current running snapshot or an
explicit running turn event for the same ID. Reconcile snapshot boundaries and
replay newer events before merging, so delayed history cannot undo a completion.
Late item/text deltas alone cannot reopen a terminal turn. Directory activity is
separate metadata and is not proof that the selected transcript is synchronized.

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

One serialized writer coalesces edits for 150 ms off the UI loop; text edits do
not rewrite unchanged attachment bytes. An explicit storage retry never retries
an Agent message. Restoration is asynchronous, preserves stored data on failure,
and cannot replace another route or a removed draft. Restored attachments are
uploaded through the existing bounded upload queue when the session reconnects;
the user still decides when to send. Session removal clears its draft, and device
forget drains/gates pending writes before deleting that device's drafts. Clearing
download caches does not delete unsent attachments.

Attachment downloads checkpoint completed blocks and the received chunks of an interrupted block in the controller’s bounded asset cache. Keys are scoped to the device, Provider, session, attachment identity, size and SHA-256. A retry requests missing offsets and checks the assembled digest before publishing the complete file. Cache eviction can require another range read. The download list and its destination grants belong to the running controller.

When the host attachment archive reaches its quota, an authorized workspace file can supply download ranges directly. The host records the export root, relative path, size and block hashes locally. It reopens the file within that root and verifies each requested block against the original export. The controller uses its normal session-scoped attachment ID and whole-file digest.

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

Local pairing permission, signed service leases and optional commercial policy are separate boundaries. Validate authorization on direct and relay paths. Distinguish network failure, expired authorization and unavailable Agent capabilities; account-free deployments must not suggest signing in to fix ordinary network errors.

The host records the time it receives the local Accept action and persists it with the controller grant. Password-based approval records the time the host accepts the request automatically. Local `host.info` exposes that timestamp. The controller list shows the latest approvals first and displays their times in the local time zone. Existing grants without an approval timestamp follow dated grants, and the controller ID breaks ties.

Record cross-cutting changes in [decisions](decisions.md), including lifecycle, persistence, runtime and verification effects. Internal testing permits direct protocol/cache redesign; identity preservation and failure recovery remain required.

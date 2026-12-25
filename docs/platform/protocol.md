# Current connection protocol

The control service accepts connection requests only under `/p2p/v1/`. Update the host, controller and control service together.

| Endpoint                   | Purpose                                                                        |
| -------------------------- | ------------------------------------------------------------------------------ |
| `/p2p/v1/config`           | Service identity, STUN/TCP discovery and login capability                      |
| `/p2p/v1/devices/register` | Register a public key and device kind; return a credential and connection code |
| `/p2p/v1/devices/profile`  | Update name and coarsened last-seen                                            |
| `/p2p/v1/devices/resolve`  | Resolve connection code; online state is authoritative socket state            |
| `/p2p/v1/pairings/request` | Submit an encrypted pairing intent                                             |
| `/p2p/v1/devices/status`   | Read availability for authorized hosts in one batch                            |
| `/p2p/v1/host/directory`   | Host reads pending intents and account-authorized controllers                  |
| `/p2p/v1/pairings/result`  | Controller reads its own result                                                |
| `/p2p/v1/pairings/respond` | Host consents or denies; encrypted reply contains pairing key                  |
| `/p2p/v1/pairings/revoke`  | Host revokes the pairing and closes controller links                           |
| `/p2p/v1/routes`           | Authenticated role-bound route enrollment and relay node discovery             |
| `/p2p/v1/signal`           | WebSocket handshake and signaling only                                         |
| `/p2p/v1/node`             | Independent binary WebSocket rendezvous at the assigned Go node                |
| `/p2p/v1/relay`            | Authorized write-side ingress for encrypted business frames                    |

JSON HTTP endpoints use POST (config also accepts GET). Identity tokens are opaque random bearer credentials. Browser WebSocket authentication uses subprotocols `reign.p2p.v1` and `auth.<base64url(token)>`. Tokens are never placed in query strings.

The signal welcome assigns a peer, protocol `1`, `allowRelay` and the current `routePlan`. `allowRelay` permits the WebSocket data path. A sender attaches an authorized WebSocket relay socket with its signal peer. WebSocket business frames arriving on that relay are delivered to the recipient's signal socket, keeping a single read stream and peer namespace. Native relay connections carry data in both directions.

After committing a pairing request, the service sends a server-originated `directory-changed` frame with no peer ID on the host signal socket. The host reconciles pending pairings and account access on connection and on notification. The notification carries no pairing payload. A single reader coalesces notifications and fetches both lists in one authenticated request. A failed read retries with bounded backoff. A healthy idle host makes no periodic HTTP request to the directory endpoint. While signaling is disconnected, the host also checks the HTTP directory every 30 seconds so existing independent paths can observe revocations. The host expires pending approvals locally at the service deadline.

The account service wakes the host when an account binding needs acknowledgment and pushes removals immediately. Idle signaling sockets hibernate without periodic client renewal frames: `reign:ping`/`reign:pong` auto-responses bypass Durable Object JavaScript, and the room transparently re-checks live ownership, pairing and directory revision before forwarding signaling after an idle interval, disconnecting revoked peers immediately. Online presence follows the host signal socket, and the service coarsens stored last-seen updates to five minutes.

The Worker includes the host's role-bound `routePlan` in welcome responses; hosts also refresh `/p2p/v1/routes` every six hours in steady operation to pick up relay topology changes. Cached node enrollments do not expire on the client or host, so paired native devices can continue connecting through assigned relay nodes when signaling is unreachable.

The room injects authenticated controller identity into forwarded frames. Caller-supplied identity is ignored. Signal sockets accept only hello and signal; business frames cannot be moved onto that free ingress. Signal size and rate are bounded.

The encrypted `network` response includes the host's optional `platform`
(Go OS name). Native and browser controllers retain it with the verified
pairing for offline display. Older hosts may omit this field.

Pairing uses X25519, HKDF-SHA256 salt `reign/pairing`, AES-256-GCM with per-message random nonce and domain-separated context. A PSK-authenticated hello exchanges fresh nonces; session keys bind PSK, peer and both nonces. Data has directional counter nonces, authenticated context, replay protection and bounded 4,096-byte chunk reassembly. Mutations are never transparently retried after uncertain delivery.

The host checks its local device key at handshake, RPC dispatch and before returning results. Changes to relay entitlements affect only relay forwarding and are enforced in real time by the service and managed relay control socket.

The hosted account service advertises login methods in the browser account response and in authenticated device status. Email codes create a verified account or sign in an existing one. Email/password signs in existing credentials. OAuth providers link to the same verified email identity. Native devices post to `/api/account/device-email/{send,verify,password}` or start a `/api/account/device-login/start` request naming a configured social provider. The system browser signs in and asks the user to confirm the device code. The initiating device polls with its original credential and request ID. Browser sessions stay in the browser. Self-hosted services are account-free.

An account-enabled control may return an opaque `accountBinding` from authenticated device resolution. The controller requests `accountAccess: true` during resolution. The authenticated host directory response lists its account-authorized controllers and their public keys. Each endpoint derives its connection key locally from X25519 and HKDF with context `reignhub/account/link/<binding>`. The host acknowledges installation before the first handshake. The control pushes removals to the host and a successful directory read reconciles missed notifications. Hosts retain account keys in memory and restore them only after reconciling membership. Manual pairing remains independently revocable. A host isolated from control applies remote revocation when it next receives a notification or reconciliation.

The encrypted hello negotiates `native` and `quic`. A native UDP traversal attempt uses ICE over UDP4/UDP6 (parallel STUN probing with mDNS disabled and optional PCP/NAT-PMP/UPnP IGD port mapping) carrying mutually pinned TLS 1.3 QUIC with two Qent lanes (control/interactive on lane 0 and bulk on lane 1). Signaling works over both the control service (`channel: "QUIC"`) and any assigned Go relay node, and an established `P2P · QUIC` session stays alive independently of signaling or relay disconnection.

Web supports WebRTC direct connections and authorized WebSocket relay. It uses the browser's ICE implementation. Native QUIC, TCP simultaneous open, pinned connections to known/port-mapped host listeners and WebRTC remain independent candidates.

A paired native controller races saved direct addresses, its assigned Go relay nodes (QUIC, TCP, WSS and node-signaled P2P) and online signaling (service-signaled P2P and WebSocket relay) in parallel during the initial connection phase. It verifies the pairing secret and completes an encrypted network RPC. An authenticated `peer.select` request binds the chosen peer to an increasing generation in the logical connection carried by the hello. New requests use the selected peer. Pending replies drain on the original peer. Relay-only mode omits direct candidates. The controller can change this preference during approval or transport setup. Only transport selection restarts, and a previously verified pool built for a different mode cannot be resumed. Browsers race the control WebSocket relay, the assigned Go WSS relay and WebRTC negotiation through either reachable service. Paired browsers store their own enrollment in local SQLite. The first selected peer serves requests immediately and starts a 30-second selection window. Healthy P2P peers always take precedence over relays during that window (`P2P · QUIC` is preferred over `P2P · WebRTC` when latency is comparable); among relays, native binary relays (`Relay · QUIC` > `Relay · TCP` > `Relay · WSS`) are preferred over `Relay · WebSocket` when latency is comparable, while any peer in the same class with a sustained latency advantage (>20% and >12 ms) wins. At the deadline the controller retires every alternative and closes its peer after outstanding requests finish. While the selection window is open a healthy standby can take over after two failed health probes. After the window closes, active use, local network-interface changes and explicit connectivity hints check the retained peer. In automatic mode, a pool settled on a relay runs bounded background direct-only upgrade races (30 s to 5 min backoff, or immediately on a network change) to promote back to P2P without disturbing the active relay; if the active direct peer is lost, the pool runs one bounded in-pool recovery race before retiring to offline reconnection. A lost connection can start a fresh selection window on reconnect. Controller diagnostics read this pool and existing directory observations locally. Displaying connection status adds no service endpoint, wire fields or network probes.

Go and Worker accept authenticated `POST /p2p/v1/routes` with the target host ID. The reply includes pinned node enrollments and membership keys bound to service namespace, optional `controlUrl`, host, device and role. Only control and node hold the parent credential. Self-hosted enrollments carry an empty `controlUrl` and operate fully standalone offline. Commercial SaaS enrollments cryptographically bind `controlUrl` into the membership key so the node enforces live entitlements, concurrency quotas and revocations over its backend control socket while client and host enrollments remain cached without expiring. Access still requires the current host pairing secret on every connection. The host checks local authorization at dispatch and before sending results. Local revocation disconnects the controller and persists its pairing generation for conditional notification when control returns.

The Go node listens for QUIC and TLS/TCP using Qent ALPN `qent-packet/1`. The WSS node subprotocol and WebRTC data channel label are `qent.packet.v1`. A host registers once per assigned node; registrations expire server-side after 75 s of read inactivity (hosts ping every 20 s). New admissions prove possession against a fresh node challenge. The node delivers controller invitations to that registration and pairs each controller with an independently authenticated host leg. TCP, QUIC and WebSocket legs can be mixed. The Go listener accepts binary WebSocket records at `/p2p/v1/node` with subprotocol `qent.packet.v1`. A browser-origin socket can present only a controller role. On WSS the client verifies an Ed25519 signature covering its fresh challenge with the enrolled node pin before sending its membership proof. A reverse proxy may terminate public TLS. The service WebSocket bearer credential is scoped to its own origin. The node forwards opaque records. The host independently verifies the controller’s device key.

Discovery may include two `alternates` in addition to the primary node. Both endpoints receive the same bounded set, and the host registers on each. The Worker can prefer a node using the host request's Cloudflare location and configured node coordinates or region. Go can prefer a node sharing the host's network prefix. Stable rendezvous hashing orders the other candidates without an external IP lookup. Proximity is a hint and does not measure latency.

Managed nodes read the membership-bound `controlUrl` from the authenticated enrollment request. Each node authenticates a shared WSS connection to `/api/relay/control` with its node key (kept warm for 15 minutes when idle). Before forwarding business data it acquires a holder for the host and controller. The operator checks live entitlement, pairing access, node assignment and distinct concurrent pairs across transports, and pushes admission deadlines and revocations in real time. Standby or close releases the holder. Loss of the control socket or revocation immediately stops forwarding. Private self-hosted nodes carry no `controlUrl` and require only local enrollment.

Probe and setup traffic is bounded to 64 KiB per minute per candidate before admission. Route probe chunks use record type 3 on independent links or the `probe` flag on WebSocket frames. A controller can demote a relay with record 4 or a `standby` frame.

Encrypted ICE and TCP candidate signals may include an optional public `mappingServer` (host and port) for a server-reflexive candidate. An authenticated TCP dialer may report its selected advertised destination with a `tcp-selected` signal. The recipient resolves it against its own advertised candidates. Older peers can omit this diagnostic information. Services forward these signals as opaque frames.

Native peers prepare the configured node transports in parallel through the membership challenge. The host submits one registration or invitation acceptance proof at a time. A candidate becomes usable when the node acknowledges admission. A stalled confirmation yields to another prepared transport within the setup budget. A lone candidate keeps the full budget. Controller attempts through alternate transports use distinct peer IDs so late invitations cannot claim another attempt.

The host advertises a persistent listener in encrypted pairing and native hello messages, including any active router-mapped external UDP/TCP endpoints maintained via PCP, NAT-PMP or UPnP IGD (refreshed when local interfaces change). The controller retains up to eight addresses for each of three recent local networks. Reachable saved addresses support a fresh connection after both devices restart. A changed NAT mapping can require new candidates exchanged through a reachable node or signaling service.

Native records contain a one-byte lane, a big-endian uint16 body length and at most 32 KiB of payload. QUIC opens two bidirectional streams in order, each prefixed by its one-byte lane index. Lane 0 carries control and ordinary messages, lane 1 carries bulk data. TLS/TCP multiplexes both record types on one stream. Application payloads retain their authenticated device-to-device chunk framing. Progressive transcript responses between negotiated native peers carry a per-request sequence starting at 1, including the final success. The receiving inbox withholds out-of-order fragments within its existing byte and count limits.

### Connection establishment and presence

One logical dial uses one authenticated service signal socket. The optional signal frame `channel` is `QUIC`, `TCP` or `WebRTC`. The default channel carries the relay peer. Each candidate has its own encryption context and request inbox. The service supplies the authenticated role's `routePlan` on welcome; plans never cross to the opposite role. Independent route retrieval remains available during service signal loss.

A controller with a manual pairing can wait on `/p2p/v1/signal?role=client&watch=1&id=<host>`. The service checks access at admission and before the one-shot `online:<host>` notification. Heartbeats use `reign:ping` and `reign:pong`. Account directory members use the account watch. A negative presence observation permits cached independent routes and suppresses automatic service dialing until a wake or reconciliation.

The discovery configuration includes an opaque `policyVersion`. Go control configuration accepts `disablePublicStun` and Worker accepts `DISABLE_PUBLIC_STUN`. Configured probe servers remain available independently. External relay entries accept an optional `region` of up to 32 ASCII letters, digits, underscores or hyphens. Both roles use a deterministic host rotation with distinct regions preferred, bounded by the service limit and three nodes.

## Encrypted RPC version 1

The encrypted hello contains `rpc: 1`. Both endpoints require this version;
there is no fallback to older framing. The service welcome carries protocol 1
because the service forwards opaque encrypted frames and does not parse RPCs.

Remote responses carry a per-request sequence starting at one, including single-frame results and errors. A controller delivers consecutive responses in sequence across path changes.

Qent protects each record with AES-GCM. The handshake uses random nonces
and the authenticated session binds both peers' fresh nonces. The associated
data includes the peer, direction and record kind. Receivers reject duplicates
and retain a bounded 4,096-record window for out-of-order delivery.

Signaling accepts `hello` and `signal` on the shared socket, either unnamed
or scoped to `QUIC`, `TCP` or `WebRTC`. The relay carries encrypted `chunk`
records. Authorization, renewal and standby messages belong to the service.
WebSocket JSON envelopes carry the ciphertext in base64. The encrypted payload
uses the [Qent binary format](../../sdk/qent/packet/frame/binary.go).

Each chunk starts with a 13-byte header. All integers use network byte order.

| Offset | Bytes | Field                                  |
| ------ | ----- | -------------------------------------- |
| 0      | 1     | Encoding, 0 for identity or 1 for gzip |
| 1      | 2     | Zero-based fragment index              |
| 3      | 2     | Fragment count                         |
| 5      | 4     | Uncompressed transfer size             |
| 9      | 2     | Request ID length                      |
| 11     | 2     | Transfer ID length                     |

Both UTF-8 identifiers follow in header order, each 1–256 bytes, followed
by the raw fragment. Requests and responses both require the RPC ID. Payloads
are limited to 16 MiB before and after decompression, with at most 4,096 fragments
of 4,096 bytes each. Payloads of at least 1 KiB use gzip at the fastest setting
only when it saves at least 12.5%. Compression happens before encryption.

Per-connection bounded frame queues schedule four priority tiers with
anti-starvation and two-level fair round-robin (subsystem group, then RPC flow):

1. `Critical` for heartbeats, liveness probes (`network`, `peer.select`) and
   read cancellations (`request.cancel`);
2. `Interactive` for terminal lifecycle/input (`terminal.open`, `terminal.openProfile`,
   `terminal.attach` up to 32 KiB, `terminal.input`, `terminal.resize`,
   `terminal.detach`, `terminal.close`, `terminal.closeStatus`, `terminal.profiles`),
   message mutations (`send`, `steer`, `queue.*`, `create`, `session.*`, `project.*`,
   `directory.*`), approvals (`decide`), interrupts (`interrupt`) and composer
   configuration (`composer.configure`);
3. `Normal` for ordinary metadata queries, live `watch` and
   `host.agentActivity.watch` replies, small interactive `terminal.read` echo within
   its per-peer burst budget, and small `transcript`/`preview`/`attachment.read`
   requests;
4. `Bulk` for `transcript` responses, `attachment.read` responses, `attachment.write`,
   `deviceLink.fileBlock`, `preview.request`/`preview.read`/`preview.write`
   payloads, oversized `terminal.attach` snapshots (>256 KiB) and demoted terminal
   floods.
   Within `Bulk`, independent flow groups (`history`, `preview`, `terminal`,
   `transfer`) rotate fairly so parallel attachment transfers cannot drown session
   switches, port previews or terminal output. Parallel range responses for the
   same attachment share one per-file flow and serialize each multi-chunk
   response contiguously on the host so individual range RPCs finish without
   N-way 4 KiB interleaving while distinct files, other groups and higher
   priorities still rotate and preempt at every 4 KiB chunk boundary. Each
   transfer queues one 4 KiB frame at a time; anti-starvation caps ensure
   `Interactive`, `Normal` and `Bulk` all make bounded progress under continuous
   higher-tier load. On QUIC, `Critical`/`Interactive`/`Normal` use lane 0 while
   `Bulk` uses lane 1. On WebRTC DataChannels, `Bulk` frames adaptively defer
   above 512 KiB (waking at 256 KiB via `OnBufferedAmountLow`) during pure bulk
   transfers and tighten to 128 KiB (waking at 64 KiB) while `Critical` or
   `Interactive` traffic is active or higher-priority frames are queued, while
   higher priorities still write up to 512 KiB, preventing bulk bufferbloat
   without throttling idle downloads. Per-RPC bounded receive inboxes preserve response
   order without letting one slow transcript consumer block the shared socket
   reader. Single-chunk (`n == 1`) packets bypass the multi-chunk reassembly table
   so control, cancel and interactive acknowledgements are never dropped under
   heavy transfer backlogs; multi-chunk reassembly is bounded per peer to 128
   assemblies and 20 MiB enforced per incoming chunk and cleared on disconnect.

The host enforces workload-isolated, bounded admission lanes per peer and across
the host instead of sharing one small ordinary request pool or 32-entry pending
read table: probes (8/peer, 64/host), terminal control (16/peer, 64/host),
terminal reads (16/peer, 64/host), interactive mutations (64/peer, 32/provider,
256/host), lightweight queries (64/peer, 16/provider, 256/host), persistent
watches (512/peer, 2,048/host), history snapshots (16/peer, 8/provider, 32/host),
attachment transfers (16/peer, 32/host), port previews (48/peer, 96/host) and
Device Link operations (16/peer, 32/host). Per-provider caps on history, query
and interactive lanes isolate a slow or wedged Agent from healthy Agents,
navigation and terminals. Same-session mutations continue to serialize FIFO in
the dispatcher with durable command receipts. `request.cancel` executes inline
without consuming an admission slot, cancels only tracked reads/watches (never
writes) and discards partial assemblies immediately. Persistent subscriptions
deduplicate per peer by session and purpose (selected-session `watch`,
`lifecycle: true`, per-`turn`, and `host.agentActivity.watch`); immediate
`watch` probes (`probe: true`) run in the query lane and never cancel an active
subscription. Superseding a duplicate watch cancels the prior host work and
sends an immediate reply on the peer context so the replaced caller does not
wait for the 30-second read-idle timer. Host attachment reads run concurrently
without serializing on the store's upload/archive write mutex.

A read is cancelled after 30 seconds without its own response-fragment progress.
Other requests and socket heartbeats do not extend that budget. Progressing
transfers have no fixed total timeout. Explicit setup deadlines are absolute.
Saturated host admission lanes return `HOST_BUSY` immediately via a bounded
reply path; they never block the socket read loop or silently drop requests.
Commands are never automatically replayed after an uncertain result. A host response with
`code: "WRITE_OUTCOME_UNKNOWN"` means execution may already have completed, even
when its `error` describes an Agent/UI exception. Controllers preserve this code
through local JSON bridges, reconcile the resulting history and do not expose a
write retry while the outcome is unknown. Go and Worker services forward this
encrypted response unchanged and require no service API changes.

`session.rename` carries the target provider and session plus the new title in `text`. A host advertising `capabilities.sessionRename` accepts a trimmed title of 1–200 Unicode characters without control characters. Catalogue entries may include a credential-free clone address in `gitInfo.remoteUrl`. Both services forward these fields inside the encrypted device channel.

`session.fork` is an encrypted endpoint mutation with `provider` and the source `session`. A host advertising `capabilities.sessionFork` returns the new session with a distinct ID. The source retains its writer. The device services forward the encrypted request and response.

`session.detach` and `session.delete` are non-cancellable mutations with `provider` and `session`. Success returns a null result. Both require `capabilities.sessionDetach` and use the host's authorization and receipt boundary. The default `session.detach` removes the entry only from the execution device's ReignHub directory. `session.delete` also deletes the original through the Agent and requires `capabilities.sessionDelete` and explicit user selection. Busy and unsupported sessions are rejected. An ambiguous completion returns `WRITE_OUTCOME_UNKNOWN`. Controllers reconcile the directory without replaying the write. The encrypted payload remains opaque to both service runtimes.

Directory reconciliation transfers session metadata deltas. For an opening
`transcript` request, `recentTurns` is an optional hint from 1 to 30 for
turn-paginated sources. The remote controller requests the latest four turns.
Remote controllers additionally request `historyItems: 50` on open and continuation. Codex honors a limit of 1–100 records, counting empty turns as a record. A partial first turn is identified by `partialTurn`. An opaque continuation preserves the source, session, turn and last owed item, allowing older parts of the same turn to be fetched on scroll. The default without the hint remains turn-based. A cached remote page can be revalidated with its existing snapshot revision. Managed Providers use their row and byte budgets.

A regular `watch` returns events for the selected session. The optional `turn`
field requests only that turn's lifecycle events with ID, session ID, turn ID,
kind and status. The mutually exclusive `lifecycle: true` option subscribes
to all turn and approval changes for that session, projecting the same fields.
It has a separate subscription slot so opening a session preserves the task
subscription. All modes preserve epoch, cursor, resets and heartbeats.
Built-in Providers hold the long poll through unrelated traffic. On Android a
background task uses this scoped watch and reconciles on reset or heartbeat
with `turn.status`. Codex requests turn headers for that read. Plain user
messages do not trigger a history snapshot.
Session summaries and immediate watch probes can carry `writeAccess` with the
values `writable`, `readOnly` or `unknown`. A live directory row with an
omitted value uses the Provider's normal write route. A successful empty
probe supplies no writer confirmation. Only observations from the current
host connection authorize the composer. A lock or removal supersedes a
previous probe. The typed `SESSION_READ_ONLY` rejection means the host
refused the mutation before submission. Rechecking access uses a read probe.
A `TURN_CHANGED` rejection means the requested follow-up never reached its target turn. The controller refreshes history and preserves the submitted draft for an explicit send.
History is reread for initial loading, replay-epoch gaps, explicit older pages,
and attachment import events that require an authoritative snapshot.

Progressive history follows source turn/item order. A long item's text is sent
in UTF-8-safe parts of at most 2,048 bytes; `textOffset` is the original UTF-8
byte offset. Receivers append verified contiguous/overlapping text, publish
immutable prefixes and remove `textOffset` from assembled snapshots. They
never wait for a whole long item to render its first prefix. Compression is
also applied to these smaller responses when useful. Codex tool activities
retain their typed metadata without forwarding raw stdout/native tool JSON
that the controller does not render.

Session summaries, transcript turns/fragments and `kind: "turn"` watch events
may carry `recencyAt`, a Unix-millisecond integer for the latest recorded user
submission or successful Agent reply completion. Omitted/zero means unknown.
User items also retain their recorded `timestampMs`. Controllers take the newest
known boundary per device/Provider/session and never advance it for text deltas,
tool updates, metadata edits, reads or reconnection. `updatedAt` retains its
existing content/metadata meaning and is not the Recent ordering key. Failure
or interruption does not fabricate successful completion. These fields remain
encrypted endpoint metadata; both service runtimes forward them opaquely.

Turns in transcript snapshots/fragments and `kind: "turn"` watch events may carry
`durationMs`: a nonnegative integer of Provider-recorded elapsed milliseconds,
including zero for a recorded subsecond turn. Omitted or null means unknown;
clients must not substitute message receipt time. Fragment assembly and caching
preserve it. A later turn event may correct duration without changing status.
This optional endpoint metadata remains encrypted and opaque to both Go relay
and Worker room; service routes, grants and storage need no changes.

Failed turns and their `turn` watch events may include an optional
`failureCode`. The host maps recognized causes to presentation codes before
transmission. Upstream error bodies may contain credentials. Both relays
forward the encrypted endpoint payload opaquely. A status-only failed turn
still produces feedback on controllers.

Initial/reset catch-up journals watch events until the ordered history is
complete, so small later user messages cannot overtake missing assistant
replies. Once a baseline exists, live watch events remain independent of
background snapshot refreshes. Assistant commentary is retained in completed
history, in its source order; completion does not hide prior visible replies.

Transcript snapshots optionally include `queue: { state, messages }`; a `queue`
watch event carries the same object without a turn ID. `state` is `ready` or
`unknown`. Ready lists replace the queue in source order, including an empty
list; unknown state retains prior messages as stale. Omission means no queue
projection is provided. Each entry has its own `id`, `text`, normalized `status`
(`queued`, `preparing`, `paused`, `uncertain`) and optional attachment previews
(`name`, `kind`). Previews are not download resources. Queued messages are not
turns and do not advance execution status or recency. Initial progressive
metadata carries the queue once; subsequent text fragments may omit it.
Assemblers preserve it, cache content with its watch cursor, and replay newer
queue events over a delayed history snapshot.

Hosts advertising `queueInput` accept `queue.add` with the active `turn`, text
and optional session-scoped attachment IDs. A changed turn rejects the write.
`queue.remove` addresses one waiting entry by `params.id`. `queue.resume` requires
the current paused head ID in `params.id` and resumes FIFO dispatch. These
commands use the session mutation receipts. A native `steer` affects the active
turn. Queue entries start separate turns on the same session. The Go relay and
Worker room continue forwarding opaque encrypted frames without a public API change.

### Composer references

These cancellable reads use the existing encrypted controller connection.
The Go service and Worker relay opaque frames. Neither service receives a
file catalogue, paired-device list or skill configuration in plaintext.

- `composer.files` accepts `options.cwd` and a query in `text` (up to 512
  bytes). It returns `items` with a slash-separated relative `path` and an
  optional `directory` flag. Files precede directories. When files fill the
  result limit, an exact directory match retains the last slot.
  The host skips symlinks and follows nested
  `.gitignore` rules. Search is limited to 64 results, 50,000 entries, 4,096
  directories and two seconds. `truncated` signals a partial result.
- `composer.targets` returns an array of `device`, `label`, optional `agent`
  and `name`, and an optional `offline` flag. A device-only row represents
  a connected Device Link target. Both local and paired requests use the execution
  desktop's connected targets and grants. `local` denotes that desktop. Device Link
  discovery stays independent of Agent Swarm. For each eligible peer the desktop
  uses `composer.agents`, a read-only query returning only that peer's own available
  Agents when Swarm is enabled. It never expands the peer's directory.
  Both routes can also list the execution host's saved Agent profiles first.
  These rows carry `profile` (ID and revision separated by a dot, each 32
  lowercase hex characters), `name` (profile name), `device`, `label`,
  `agent` and optional `agentName`, `model`, `modelName` and `effort`.
  A fixed destination is relative to the host running the parent.
  Discovery omits role instructions and unrelated paired devices.
  Profile management is local to the desktop bridge.
- `composer.profiles` returns only the owner's public profile rows. A host
  with Agent Swarm disabled returns an empty list. `composer.profileRoutes`
  intersects requested owner keys in `params` with the parent's connected
  pairings. An owner key is lowercase SHA-256 hex over the service URL without
  trailing slashes, a NUL byte and the device public key. A foreign selection
  appends a dot and this key to the profile reference and uses the key as
  `device`. Keys confer no permissions.
- `composer.profileCheck` resolves the owner's local `childProfile` reference
  and returns its public target and a digest of the expanded task. Only an
  owner-local destination is eligible. A delegated first `send` passes the
  unqualified `childProfile` to the owner, which checks the revision again and
  applies the role locally. Continuations omit this field.
- `composer.resources` accepts `options.cwd` and an optional session. Each
  resource has `kind` (`skill`, `mcp` or `tool`), `name`, and optionally a
  skill `path` or tool `server`. See [Provider discovery](agent-providers.md#composer-resources).

For `send`, `steer` and `queue.add`, optional `targets` and `resources` arrays
hold at most 64 selections in total. The host checks selected profiles
against its current projections and rejects changed, removed or offline
entries. Resource submissions include
`options.cwd`. The host checks the actual session directory and a fresh
catalogue before accepting a resource. Visible message text identifies
selected paths, collaboration routes and tools. File references copy no
data. Choosing a target grants no authority and leaves task creation and
device authorization with the existing execution paths.

For a prompt with selected targets, `promptSpans` records up to 256 ordered,
nonoverlapping occurrences in `text`. Each entry has a UTF-8 byte `start`,
exclusive `end` and the original picker `label`. Include file occurrences
in mixed prompts to preserve the draft when copying. The host validates
each expansion and checks collaboration routes against `targets`.
`quota.schedule` preserves the same fields. Transcript and stream user items
carry these annotations for presentation. Clients keep unannotated text
literal and use the expanded input for delivery matching and retries.

### Composer settings

When an Agent advertises `composerSettings`, the controller can read the
selected session's controls with `composer.settings` and an optional model ID.
With an empty session and `options.cwd`, this read returns the workspace's
available draft permission choices. It creates no saved conversation. A draft
applies its explicit permission through `composer.configure` after creation and
requires a matching fresh read before uploading or sending.
Each control has an ID, label, choices and an optional selected choice. A choice
marked `fullAccess: true` requires explicit controller confirmation before selection
is sent to the host.
`composer.configure` sends the selected control, value and model in `params`.
It uses the same per-session command ordering and receipts as other writes.
A `composerSettings` watch event invalidates the control choices.

## Desktop terminal endpoint operations

The encrypted `network` response advertises device-level `terminal` and
`terminalProfiles` support. A controller opens a terminal on the selected host
by providing an existing absolute directory in `params.cwd`. It sends the
directory only on open. The authenticated transport identifies the owner.
Subsequent calls address the shell by its random 256-bit `id`, with an
`attachment` token for receiver operations. Params may also include the `after`
output sequence, `inputSeq`, base64 `data` bytes and a `size` with integer
`cols`, `rows`, `cellWidth` and `cellHeight`. Pixel dimensions may be zero.

Each tab retains its host and working directory until the shell ends.

- `terminal.open` reserves the ID, validates the host directory and starts the
  user's shell. Repeating the request for an existing ID and owner attaches to it.
- Hosts advertising `terminalProfiles` accept `terminal.profiles` with no params
  and return an array of `{id, name}` for the authorized host. This cancellable
  read bypasses caches.
- `terminal.openProfile` takes the same params as open plus a required
  `profile` ID. For a new process the host resolves that ID against its
  current installations. An unknown or removed profile fails explicitly.
  Controllers use `terminal.open` for the default shell.
- `terminal.attach` creates a fresh attachment and returns a reset screen.
- `terminal.read` acknowledges `after` and waits up to 15 seconds for a change.
  It is cancellable, but not cacheable or conditionally hashed.
- `terminal.input` accepts exactly the next input sequence; duplicates are
  rejected. Controllers never automatically replay input.
- `terminal.resize`, `terminal.detach` and `terminal.close` resize, detach the
  reader, and explicitly terminate respectively. Detach does not stop a shell.
- `terminal.closeStatus` is a cancellable, uncached check of an accepted close.
  It returns null once the current host confirms termination for the same scope
  and ID. It cannot initiate termination or confirm an ID from a previous host
  process.

Both open methods, attach and read return `{id, attachment, sequence, data?, size, exited, exitCode}`.
`data` contains official NSGo Mirror VT bytes. Input, resize, detach and close return null.
Exit code is meaningful only when exited. Sequence acknowledgement retains
lost frames; an attachment change requires a reset, never a delta from an old
receiver. `TERMINAL_UNSUPPORTED`, `TERMINAL_DENIED`, `TERMINAL_GONE` and
`TERMINAL_DETACHED` distinguish unavailable capability, local host consent,
missing process and a replaced attachment. The host checks the authenticated controller identity
on every terminal operation. Existing grants apply on direct and relay paths.
Local-only `host.terminal.enabled` persists additional consent.
`TERMINAL_CLOSING` indicates that cleanup is underway. A close can return
`TERMINAL_CLOSE_UNCONFIRMED` when its wait expires while cleanup continues. The
controller can check `terminal.closeStatus` after an uncertain response.

The encrypted handshake advertises `deviceLink` support independently of
`terminal`. Controllers require that capability before submitting commands
or files. The host checks authenticated peer identity and Device Link access
before dispatch and again before returning successful results. Device Link
defaults on for paired devices. Only local `host.deviceLink.enabled` can change
this incoming permission. The originating computer has no outbound switch.
`DEVICE_LINK_DENIED` indicates a missing identity or denied host access.
`DEVICE_LINK_UNSUPPORTED` indicates missing support. These calls omit Agent and
session fields and create no PTY. A checksum mismatch returns
`DEVICE_LINK_CHECKSUM`. An existing or inaccessible destination returns
`DEVICE_LINK_DESTINATION`. A command that timed out or was cancelled after
dispatch may have run and returns `WRITE_OUTCOME_UNKNOWN`.

- `deviceLink.exec` accepts a fresh `id`, an `argv` array and optional `cwd`.
  It returns `{exitCode, stdout, stderr, truncated?}`. The host reserves the
  ID before starting the command. Cancellation uses the in-flight request ID.
- `deviceLink.fileOpen` takes `path` and, for a destination, `write: true` and
  the expected byte `size`. It returns a new owner-scoped `id` and `size`.
- `deviceLink.fileBlock` takes the handle and next byte `offset`. A write sends
  base64 `data` and a read returns it. Each block is 256 KiB or the remaining
  bytes in the final block.
- `deviceLink.fileFinish` closes the handle and returns the hexadecimal `sha256`.
  For a write it requires the source `sha256` and publishes the verified file
  only if the destination is still absent. `deviceLink.fileAbort` discards the
  unfinished transfer by ID.

Never replay a command or a file write after a lost response. Command output
and file contents stay out of durable receipts and read caches.

Terminal control and terminal reads each have 16 independent admission slots per
peer (64 per host), isolated from downloads, watches and Agent reads. Terminal
open/attach (up to 32 KiB), input, resize, detach and close use `Interactive`
transport priority; small interactive `terminal.read` echo (up to 16 KiB within
a 64 KiB burst / 64 KiB/s per-peer pacer) uses `Normal` priority, while
oversized frames and sustained terminal floods automatically demote to `Bulk`
(leaving `terminal.input` immediately deliverable for Ctrl+C).
Terminal payloads bypass durable mutation receipts. Both Go relay and Worker
room already forward these endpoint operations opaquely; no public service
route, grant schema, storage or RPC framing version changes are required.
See [ownership, limits and recovery](../../internal/terminal/README.md).

## Device web previews

Desktop hosts advertise `webPreview` in the encrypted `network` handshake. A paired native controller can forward an HTTP or HTTPS origin on `localhost`, `127.0.0.1` or `[::1]`. The host pins connections to numeric loopback and validates TLS for HTTPS. With automatic forwarding disabled, the host owner can share individual origins for the current app run. Only local callers can change either setting. Existing installations initially inherit their remote terminal access preference.

`preview.list` returns explicitly shared origins. `preview.check` checks permission for an origin. `preview.request` carries the URL, HTTP method, headers and up to 512 KiB of request body. It returns response headers, status and a stream ID bound to the authenticated device. `preview.read` transfers bounded response chunks and marks the end of the stream. `preview.write` carries WebSocket data after a successful upgrade. `preview.close` cancels upstream I/O. Idle streams expire. The Go service and Cloudflare Worker deliver these operations as existing encrypted frames.

A mapping listens only on the controller's loopback interface. It prefers the source port and chooses an available port on collision. A manually chosen local port must be available. The ports panel, WebView, system browser and local HTTP clients can use the same address for the lifetime of the mapping. Opening a page preserves its path, query and fragment. On Android, forwarded services use a device- and source-specific hostname under `.localhost` so that browser storage stays isolated when a port is reused. The listener reserves the port on both available loopback families for this hostname. Local clients can also use localhost or a numeric loopback address on the mapped port. For HTML, CSS, JavaScript and SVG responses with an identity encoding, the controller translates literal absolute resource paths under the source origin to the mapped origin as the response streams. Binary assets and partial responses retain their original bytes. The proxy preserves the browser's actual Origin for server checks. Applications with an origin allowlist can copy the mapped origin from the ports panel. Event streams and WebSocket upgrades use the same device connection. Closing a mapping stops its listener and active requests.

## Project and folder selection

An Agent advertising `capabilities.projectList` accepts a read-only `projects`
request and returns its registered project names and roots. Controllers also use
project roots in the device's session catalogue. A project choice identifies
one device, Agent and host path. Providers advertising `capabilities.projectCreate` accept an optional native `options.projectId` on `create`. The host reads the selected project’s current roots and validates the chosen path before starting a session.

A Provider advertising `projectManage` accepts `project.save` with an optional existing project ID, an optional name, and absolute directories in `roots`, primary first. A read-only `project.read` takes its ID and returns the current definition before editing. An edit targets the owning Provider. The host validates directory membership, existence and uniqueness. A `project.sync` request to a destination Provider references the source by `params.provider` and `params.id` on the same host. It reads the current source definition and returns the destination project, reusing the mirror for the same source identity. Both operations use the host mutation receipts. A mirrored project carries its source in `origin` for edits and grouping.

Remote delegation uses a read-only `project.match` and a separate
`session.createMatched` mutation. Both take a creation-capable Provider,
no creation options and `params.keys`, an ordered array of 1 to 257 distinct
checkout keys. This accommodates the parent working directory and up to 256
configured roots. Each key is `git:<origin digest>:<relative path>` using the
normalized Git origin digest for grouping. The path is relative to the working
tree with slash separators and `.` at its root. The source host omits paths
without a verifiable origin. No raw URL or source absolute path is sent.

The destination has ten seconds per request to check the project lists of
enabled, ready Providers offering `projectList`. It resolves links and checks
the origin and relative path at or below a registered root. Repeated references
to one directory count once. The read returns one status per key in order,
`matched`, `missing` or `ambiguous`, without returning destination paths.
A failed catalogue read returns `PROJECT_UNAVAILABLE`.

Creation rechecks just the submitted subset. A missing or ambiguous selected
root returns `PROJECT_MISSING` or `PROJECT_AMBIGUOUS` before opening a session.
The first directory is the working directory. Additional selected roots
belong to this session and do not register a project. The host checks the
returned working directory and all selected checkout keys. A mismatch here
returns `PROJECT_UNCONFIRMED`. A session may exist, so withhold the prompt and
never repeat creation automatically. Normal mutation receipts apply. The Go
relay and Worker forward these encrypted operations opaquely.

For a verified Agent Swarm parent, set `delegated: true` on `create` or
`session.createMatched` and the initial `send`. The execution host records
the child before acknowledging creation. A successful ordinary `send` or
`steer`, `queue.add`, detachment or deletion clears the marker. Session previews and
`sync` entries carry `delegated: true` for children and
`delegationRunning: true` for parents with outstanding tasks on the
originating desktop. Both flags default to false. They affect presentation
only and leave Provider status, turn IDs and access unchanged. Task handles,
parent routes and prompts are absent from these flags. The relay and Worker
forward the same opaque encrypted payloads.

Each controller subscribes once per connected desktop with the cancellable
`host.agentActivity.watch` read. An empty or outdated `revision` receives
a snapshot containing `revision`, `links`, live `operations` and `history`. This
cursor belongs to the listener. Conditional read caching is disabled for the
watch. A matching cursor waits for a change. After 20 seconds the remote
watch may return `heartbeat: true` with the same cursor. Renew without
replacing either list. Agent Swarm being off leaves `links` empty. Hosts
without a listener return an unavailable error.

A link may
include the original `profileName` and the `model` and `effort` reported by
the child session. Omit unknown values and keep requested overrides out of
these fields. Planned links include `workflow`, `node`, a public `title`,
zero-based `order` (default zero) and `dependsOn` listing direct predecessor
node IDs (default empty). Group by source host and workflow within a parent
turn. Publish the entire graph from admission, including `queued`, `preparing`,
`blocked`, `unsent` and `cancelled` nodes. An empty session ID has no navigation
target. The stream never carries pending instructions or dependency answers. The controller
adds the host identity to the parent route and resolves a host-local child
target against that device before rendering the card.

The opaque `history` value changes on listener restart and operation completion.
Read `deviceOperations.list` for the selected `provider` and `session` on
selection or history changes. The reply contains up to 64 finished
`operations` in descending order. Pass `next` as `cursor` until omitted.
The controller renders in ascending order and drops history on navigation.
Session removal clears only that provider and session's cards.

Each operation carries `id`, increasing `order`, `parentAgent`, `parentSession`,
`parentTurn`, `target`, optional `deviceName` and `platform`, `kind` (`exec`, `push`
or `pull`), `name`, `state`, `created` and optional `finished` in Unix milliseconds.
States are `running`, `completed`, `failed`, `cancelled` and `unconfirmed`.
Optional `failure` codes are `offline`, `unsupported`, `denied`, `checksum` and
`destination`. Transfers carry the destination filename, byte counts `done`
and `size` (zero by default) and the verified `sha256` on completion. Commands
carry the executable basename (up to 60 characters) and optional `exitCode`
and `truncated`. A nonzero exit code marks a failure. Keep full paths, arguments,
command output, raw errors and file contents out of the paired watch.

A creation-capable Agent supports host directory browsing.

`directory.list` accepts a creation-capable Agent, a
`params.path` and optional pagination `cursor`. An empty path opens the host
home directory. The result contains the absolute `path`, optional `parent`,
child `folders` with a name and absolute path, and optional `nextCursor`. With `params.complete`, a partial final path component returns matching children of its parent and sets `partialName`.
`directory.create` creates a single new child under an absolute `params.path`
using `params.name` and returns its name and path. Folder creation uses the
host's normal mutation receipts. The parameterless `directory.workspace`
mutation ensures `~/.reignhub/workspace` exists on the execution host and
returns its name and absolute path. All three operations use the current host user's
filesystem permissions. Remote calls travel over the paired encrypted channel.
Both service runtimes forward these operations opaquely.

## Session directory metadata

Session metadata includes `projectDir`, optional opaque `projectKey`, `cwd`,
`createdAt` and `updatedAt` (Unix milliseconds; zero creation means unknown).
Project identity is resolved on the owning host and shared by first pages,
complete delta reconciliation, creation and transcript snapshots. The controller
adds its environment ID locally for routing and grouping; it is not a Provider ID
or a caller-selected replacement for the authenticated remote host.

Optional `project` metadata includes `id`, `name`, primary `root` and associated
`roots` (absolute directory strings on the owning device). A true `projectAssigned` confirms native membership. Controllers group an assigned project with multiple distinct roots by device, Provider and project ID. Otherwise they use the repository key or the device and full project path. Optional `gitInfo`
contains `repository` (sanitized host/path, without credentials/query/fragment),
`branch` (actual execution checkout's local branch), or `commit` (full detached
HEAD object ID). Unknown values are omitted. Git details are display metadata. Older hosts omit them; clients
hide unavailable details and never inspect local paths for remote sessions.

Local controllers use the same request and receipt semantics through an in-process
Caller. Remote callers add authentication and encrypted transport and cannot use
local `host.*`/`client.*` administration. Go relay and Worker room still forward
opaque frames; no service route, grant, pairing or storage changes are required.

## Image links in cached messages

When a cached Markdown image link lacks attachment metadata, a controller can
request `attachment.resolve` with the owning provider, session, turn and
`params: {item, source}`. The response is the matching exported attachment or
`null` if the provider has no export. Read errors propagate to the caller.
Codex first checks the scoped archive, then reads the named turn through the
requested item and applies its normal export rules. File bytes use the existing
attachment read and checksum verification.

## Resumable attachment uploads

The controller generates a random 64-character hexadecimal upload ID before
`attachment.begin` and reuses that ID with the immutable filename, size and
SHA-256. Begin returns the existing acknowledged offset, or the completed
attachment. Reusing an ID with a different scope or metadata is rejected.
Writes at an already stored offset verify matching bytes rather than append
duplicates; finish returns the same confirmed attachment when repeated.
Only these idempotent operations may retry a lost acknowledgement. This does
not authorize replaying Agent messages or other writes.

Controllers queue uploads across drafts with at most two active transfers per
connection and share a per-connection eight-chunk fair transfer budget across
downloads, uploads and remote previews (with interactive preference for uploads
and previews and no starvation of downloads).
Each chunk starts at 4 KiB and adapts up to 48 KiB to observed acknowledgements.
Each attempt is bounded to 15 seconds, with at most three attempts per operation;
removal cancels work and makes a bounded best-effort abort. Progress measures
acknowledged bytes, stays below 100% until confirmation and does not bypass
content integrity validation. The host verifies the staged file against its declared
size and SHA-256, then renames it to the named session input and commits its
scope and per-range hashes. A retry can finish publishing an already-renamed
input after a restart. The Agent and its transcript echo use the same source.
Reads verify its ranges and reject changed bytes. Authorized workspace exports
also reference the source. Scoped inputs and workspace references remain usable
when the separate snapshot store for temporary Provider files is full.
The host derives image thumbnails on request for these references.

Services continue forwarding opaque encrypted frames: these RPC/cache changes
require no Go device-service or Worker public API changes. Native and browser
controllers implement the same upload and observation semantics in shared UI.

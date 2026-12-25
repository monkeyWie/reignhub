# Qent

Qent is an independent Go module for authenticated, multiplexed peer streams. It contains Go and browser clients, an embeddable Go signaling and relay service, and a Cloudflare Worker. A deployment needs no account system. The local module path is `github.com/monkeyWie/qent`. The packages are private to this checkout.

## Embed packet transports

Applications with authenticated signaling can use the packet API with their own identity and admission checks. This mode opens no extra directory connection. The embedding application supplies fresh session nonces, authenticates the peer, exchanges candidates and owns connection cancellation.

- Use `transport/webrtc.Provider.NewTrickle` for immediate SDP exchange and bounded queuing of early candidates. Use `transport/tailcat.Provider.ServePackets` for pinned QUIC over WireGuard with separate interactive and bulk streams. Use `transport/tcp.Provider.Start` with a `punch.TCPAgent` for simultaneous open. Authenticate every incoming TCP candidate before selecting it.
- [packet](packet) supplies native links, relay channel validation and network-scoped endpoint hints. [packet/secure](packet/secure) supplies authenticated records and replay protection. [packet/frame](packet/frame) encodes bounded transfers. [route](route) compares verified paths for 30 seconds, retains active calls while switching paths and checks the selected peer on demand.
- Pass an application-owned `storage.Store` to `packet.Hints`. Use one scope per peer and a separate binding for each pairing. A cache hit only prioritizes candidates. The caller still authenticates each new connection.
- [Browser packet support](browser/packet.ts) uses TypeScript and Web Crypto. [Worker channel validation](worker/packet.ts) can run inside an existing relay. The application owns access checks and rate limits.

## Run an isolated pair

From this directory use Go 1.27.5 or later.

```sh
go run ./examples/echo
```

The [example](examples/echo/main.go) starts a loopback relay and two ephemeral peers, exchanges their verified public keys and echoes bytes over a named service. All sockets close on exit. Each application controls who to pair with and what services to expose.

For a long-running local relay use `go run ./cmd/qentd -http 127.0.0.1:8080`. Supply `-cert` and `-key` for TLS. Optionally add `-stun 127.0.0.1:3478` for TCP and UDP Binding and `-native 127.0.0.1:8443` for native TLS/TCP and QUIC on the same port. Each peer needs access to a common endpoint. Use publicly trusted HTTPS or WSS outside isolated development networks.

## Embedding

An application can pass its own store and cancel the node's context on shutdown.

```go
node, err := qent.Open(ctx, qent.Config{
    Server: "https://mesh.example.org",
    Store: file.New("./device-state"),
    STUN: []string{"probe.example.org:3478"},
})
if err != nil { return err }
defer node.Close()
```

Exchange `node.ID()` using an authenticated channel. The ID is an unpadded base64url Ed25519 public key. Verify both IDs independently and call `node.Pair(ctx, verifiedID)` at **each end**. An ID alone confers no access. Wait for `<-node.Ready()` with a deadline before expecting incoming calls. It indicates first registration, or successful initialization for an offline node. The node retries signaling registration in the background. Set `DialOnly: true` for a controller that never accepts connections. This skips inbound registration, rejects listeners and marks the node ready after local initialization.

- Accept a service with `listener, err := node.Listen("chat")` and `listener.Accept()`. The result supports the standard library's `net.Listener` and `net.Conn` APIs. `conn.(*qent.Conn).Peer()` identifies the authenticated caller.
- Open a stream with `conn, err := node.Dial(ctx, peerID, "chat")`. Canceling a completed dial leaves the stream usable. Close the returned stream after use.
- Serve HTTP using `http.Serve(listener, handler)`. Call `node.HTTPClient(peerID, "web").Get("http://qent/path")` on the other peer. The service name and peer select the destination.
- Install `Config.Authorize` to restrict access per peer and service before accepting a stream. `Revoke(ctx, peerID)` persists the local revocation and closes its paths. Re-pairing requires explicit consent.
- `node.Stats(peerID)` returns the selected outgoing route. `conn.(*qent.Conn).Route()` returns that stream's actual path. Byte counts cover application data on all streams sharing that path. Latency is the initiating end's measured multiplexed ping time at setup.

### Storage

The zero-value configuration uses a fresh in-memory identity. A durable store is essential for reuse after restart. One active node owns each scope.

| Adapter                 | Ownership                                                                                            |
| ----------------------- | ---------------------------------------------------------------------------------------------------- |
| `storage.Memory`        | Ephemeral records, useful for isolated devices                                                       |
| `storage/file.New(dir)` | Private files with locking, revision checks and atomic replacement                                   |
| `storage.Store`         | Application-defined atomic compare-and-swap for opaque records                                       |
| `storage.KeyStore`      | Optional external Ed25519 signer. Without it the private seed is persisted in the chosen state store |

An application can provide its own [store](storage/store.go) via `Config.Store`. The application owns its storage schema, driver and connection lifetime. `Load` returns `(nil, 0, nil)` for an absent scope. `Commit` atomically creates a missing record at revision zero or updates a matching revision. Success increments the revision and returns `(true, nil)`. A revision conflict returns `(false, nil)` with the stored data unchanged. Storage failures return a non-nil error. The SDK reports identity and pairing conflicts as `storage.ErrConflict`. Use `qenttest.Store` with an isolated fixture to check the contract.

Keep the state directory or database private. The file adapter stores the seed unencrypted. Use an external signer when required. Pairing and identity share a single revision. Read failures and revision conflicts propagate to the application. Cached address hints occupy separate records and confer no trust.

### Network choices

| Mode         | Behavior                                                                                 |
| ------------ | ---------------------------------------------------------------------------------------- |
| `Auto`       | Race configured rendezvous endpoints and local hints. Upgrade through matching providers |
| `DirectOnly` | Permit encrypted negotiation via relay. Allow only direct paths for service data         |
| `RelayOnly`  | Disable local listeners, address dialing, direct providers and hybrid tunnels            |
| `LANOnly`    | Use local addresses with no service registration, external discovery or gateway mapping  |
| `TCPOnly`    | Filter endpoints and providers to TCP-capable physical transport only                    |

The default native providers are Tailcat for UDP, same-port TCP and WebRTC. Tailcat requires an operator DERP endpoint. Browser clients use WebRTC. Both support WebSocket relay. Additional endpoints use `relay.TLS` and `relay.QUIC` with trusted TLS settings. `Config.Endpoints` accepts custom authenticated rendezvous dialers. Use independent relay registrations for multiple regions. A shared logical connection accepts new streams on the current route while previously opened streams finish on their original path. No application write is replayed. A failed stream returns an error. Redial for a fresh stream.

`Config.Window` bounds setup and candidate selection to 30 seconds by default. Each provider runs once per race. Candidates stop when finished. The default selector prioritizes direct connections and switches between peers of equal class when the new measured RTT is over 20% lower. `Selector` compares the incumbent and challenger. Return 1 to select the challenger. `Observe` receives verified candidate results. Hooks must be concurrent-safe and return promptly. `Refresh(peerID)` retires a path for new calls, e.g. on a network-change event. The next dial starts a new race. Background throughput tests and transparent migration of an open byte stream are outside this contract.

Set `Bind` to a private TCP listener address for offline access. Configure `Discoverer` with `qent.Addresses{peerID: []string{"192.168.1.2:9000"}}` or provide your own discovery. A verified relay handshake can convey local listener hints for later use. First contact without any server requires a known address or a supplied discovery provider. Use a stable port when reusing an address across restarts.

`Config.STUN` accepts up to eight configured host and port pairs. No public probe list is hardcoded. Enable `PortMapping` to try PCP, NAT-PMP and UPnP IGD with default TCP. The TCP provider accepts a `traversal.Mapper` directly. Mapping targets only the transport socket. TCP releases the lease after establishment. Tailcat manages UDP mapping inside its own network stack. The gateway implementation uses a private IPv4 gateway. Carrier NAT beyond the gateway can still prevent direct connectivity.

### Provider selection

A nil `Config.Providers` loads the platform defaults. A non-nil array replaces the defaults. An empty array disables provider upgrades and local TCP shortcuts. The service can still carry encrypted application streams when both sides allow relay. `DirectOnly` excludes hybrid transports, including Tailcat. The optional `qent_minimal` build omits the default provider imports. Code can still opt into individual providers.

Both peers advertise available IDs and security settings inside the authenticated bootstrap. Each shared ID is tried at most once per race. IDs must be unique on a node. Protocol names describe the transport and can repeat. For example, an operator can run two UDP implementations alongside each other.

```go
cfg.Providers = []provider.Transport{
    tailcat.Provider{QUIC: true},
    tcp.Provider{STUN: []string{"probe.example.org:3478"}},
    webrtc.Provider{STUN: []string{"stun:probe.example.org:3478"}},
}
```

Tailcat uses an operator-controlled DERP endpoint. Set `Server.DERP`, the `qentd -derp host:port` advertisement or the Worker's `DERP` binding. These advertise an existing endpoint. To override it, configure `tailcat.Provider{Host: "derp.example.org", Port: 443, STUNPort: 3478}`. Without a configured endpoint, that provider sits out the race. No public DERP list is selected. A TLS handler is available in `server/derp`. Mount it at `/derp` and enforce admission and quotas separately from pairing. The upstream tunnel has a separate gateway mapper. Set `TS_DISABLE_PORTMAPPER=1` before process startup to disable it.

The tunnel can switch between direct UDP and DERP, so its route kind is always `hybrid`. The default stream inside WireGuard uses TCP. Set `QUIC: true` on both ends for a pinned QUIC stream inside WireGuard. Incompatible settings fail that candidate. For embedded nodes, `server/derp.Pair` serves a private instance on two authenticated packet legs. Bind the meeting lifetime to authorization and close it on revocation.

Custom [providers](provider/api.go) receive a private signaling stream and a unique attempt token. Return an ordered full-duplex connection whose lifetime is independent of setup cancellation. Release sockets on failure. Keep provider IDs and options immutable. Application-supplied implementations run as trusted code. The core requires an overlay for external providers, even if they already encrypt their transport. Leave `Features.Binding` false.

### End-to-end protection

The default `TransportSecurity` policy requires an authenticated path to the paired device. The stricter policy wins. If either peer configures `AlwaysEncrypt`, Qent adds an independent encrypted layer to all upgraded paths. There is no plaintext mode.

| Path                                                                | Default protection                                                                      |
| ------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| Go bootstrap, relays, local TCP, punched TCP and external providers | Mutual TLS 1.3 pinned to both device IDs                                                |
| WebRTC                                                              | DTLS with SDP fingerprints exchanged inside the protected bootstrap                     |
| Tailcat                                                             | WireGuard with ephemeral server identity and an allowlist containing the initiating key |
| Browser bootstrap, relay and required overlays                      | Web Crypto with mutual device signatures                                                |

A reused path must present internal binding evidence and complete a role-specific HMAC check for the current attempt. A claimed binding without evidence fails closed. `Route.Protection` reports `mtls`, `webcrypto` or `transport`. Endpoint TLS alone never qualifies for reuse.

The [browser handshake](browser/crypto.ts) and [Go responder](webcrypto.go) sign both device IDs, both ephemeral X25519 keys and the attempt token with Ed25519. HKDF-SHA256 derives separate directional AES-256-GCM keys. Records authenticate lengths and use implicit counters. A record error closes the channel. This application protocol needs independent cryptographic review before production use.

### Embedding in a controller and host

Keep account ownership, grants, business device IDs and command dispatch in the application. Use the application's authenticated pairing envelope to exchange Qent public IDs in both directions. Pin the mapping between business device and Qent ID. A hardware or application signer can implement `storage.KeyStore`. Use separate key material for distinct cryptographic purposes.

Assign one stable scope per device. Open named services such as `rpc`, `files` and `preview`. Read the authenticated caller from `conn.(*qent.Conn).Peer()`. Apply service rules in `Config.Authorize` and keep method checks and request receipts in the application dispatcher. An authorization update affecting active sessions requires explicit revocation or closing the affected streams. Keep streaming progress and its request on one ordered stream. Open separate streams for concurrent transfers to isolate flow control. An interrupted write has an unknown outcome and must never be replayed automatically. The [embedding test](embedding_test.go) covers controller registration, concurrent streams, revocation and scoped identity reuse.

## Browser and Worker

The [browser package](browser/index.ts) is pure TypeScript. Run `tsc -p browser` to emit ES modules and declarations in `browser/dist`. Serve the modules over HTTPS or localhost in a browser with Web Crypto support for Ed25519 and X25519. The browser initiates connections and can share one multiplexed session across concurrent streams.

```ts
import { open, indexedDBStore, webRTC } from "@qent/browser";

const store = await indexedDBStore("device");
const node = await open({
  server,
  store,
  providers: [webRTC({ stun: ["probe.example.org:3478"] })],
});
await node.pair(verifiedHostID);
const stream = await node.dial(verifiedHostID, "echo");
await stream.write(new TextEncoder().encode("hello"));
const bytes = await stream.read();
await stream.close();
await node.close();
store.close();
```

Use `mode: "auto"` for immediate relay access with a background WebRTC upgrade. Existing streams finish on the original path. The `"direct"` and `"relay"` modes restrict application traffic. Set `security: "always"` to force the overlay. An empty provider array disables direct upgrades. Custom [browser providers](browser/providers.ts) receive an abort signal for the attempt and channel lifetime. Stop pending work on abort. A dial accepts an optional third `AbortSignal` parameter for setup only. Writes are limited to 1 MiB per call. Reads return arbitrary byte chunks. Application framing belongs to the caller. A custom asynchronous [store](browser/store.ts) must support atomic revision checks. Protect IndexedDB as private identity storage.

The [Worker package](worker/index.ts) exports `createWorker()` and `QentRoom`. Bind `ROOMS` to its Durable Object class following [the local configuration](worker/wrangler.jsonc). Set `ALLOWED_ORIGINS` to comma-separated exact browser origins. Same-origin access is allowed. For optional service-side policy, override the Worker room’s protected `admit(host, peer)` hook or configure the Go server’s `Admit` callback. Device records live on endpoints. No D1 database is needed for the room service. Worker rooms support WebSocket signaling and relay. Deploy Go endpoints separately for STUN and native transports.

## Verification

The repository's pinned development tooling provides TypeScript and Wrangler. The Go SDK runs independently from this directory. Set `QENT_CHROME` to a local Chrome or Chromium binary to run the complete local suite.

```sh
go test ./...
QENT_CHROME="/path/to/chrome" ./verify.sh
```

[Contract helpers](qenttest/contract.go) exercise custom stores and transports. [Browser tests](browser_test.go) create an isolated browser profile and a loopback Go host. [Worker tests](worker/test.mts) start a temporary local Worker. Gateway tests use isolated protocol fixtures. These checks establish protocol behavior within their test networks. Public NAT behavior, power-management behavior, bandwidth shaping and infrastructure quotas require separate measurements.

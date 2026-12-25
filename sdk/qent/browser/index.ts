import { connect, type Network } from "./connect.js";
import { device, encode, decode, sign, verify } from "./crypto.js";
import { type Session } from "./mux.js";
import { utf } from "./wire.js";
import { type Store } from "./store.js";

export { webRTC, type Provider, type Attempt } from "./providers.js";
export type { Pipe, Reader, Bytes } from "./wire.js";
export { type Store, indexedDBStore } from "./store.js";
export interface Config extends Network {
  scope?: string;
  store?: Store;
}
export interface Connection {
  readonly provider: string;
  readonly protection: "webcrypto" | "transport";
  write(data: Uint8Array): Promise<number>;
  read(): Promise<Uint8Array>;
  close(): Promise<void>;
}
export interface Node {
  readonly id: string;
  pair(peer: string): Promise<void>;
  revoke(peer: string): Promise<void>;
  dial(
    peer: string,
    service: string,
    signal?: AbortSignal,
  ): Promise<Connection>;
  close(): Promise<void>;
}
type State = { id: string; secret: string; peers: string[] };

async function identity(store: Store | undefined, scope: string) {
  const stored = await store?.load(scope);
  let revision = stored?.revision ?? 0;
  async function save(state: State) {
    if (
      store &&
      !(await store.commit(scope, revision, utf(JSON.stringify(state))))
    )
      throw Error("Qent state conflict");
    revision++;
  }
  let state: State;
  if (stored) {
    state = JSON.parse(new TextDecoder().decode(stored.value));
    if (
      !Number.isSafeInteger(revision) ||
      revision < 1 ||
      !Array.isArray(state.peers) ||
      state.peers.includes(state.id)
    )
      throw Error("Invalid Qent identity");
    device(state.id);
    state.peers.forEach(device);
  } else {
    const pair = (await crypto.subtle.generateKey("Ed25519", true, [
      "sign",
      "verify",
    ])) as CryptoKeyPair;
    state = {
      id: encode(
        new Uint8Array(await crypto.subtle.exportKey("raw", pair.publicKey)),
      ),
      secret: encode(
        new Uint8Array(await crypto.subtle.exportKey("pkcs8", pair.privateKey)),
      ),
      peers: [],
    };
    await save(state);
  }
  const key = await crypto.subtle.importKey(
    "pkcs8",
    decode(state.secret),
    "Ed25519",
    false,
    ["sign"],
  );
  const proof = "qent/check/" + state.id;
  await verify(state.id, proof, await sign(key, proof));
  return {
    id: state.id,
    key,
    peers: new Set(state.peers),
    commit: (peers: Set<string>) => save({ ...state, peers: [...peers] }),
  };
}

type Pool = {
  life: AbortController;
  pending: Promise<Session>;
  active?: Session;
  waiters: number;
};
function until<T>(p: Promise<T>, signal: AbortSignal) {
  signal.throwIfAborted();
  return new Promise<T>((resolve, reject) => {
    const abort = () => reject(signal.reason);
    signal.addEventListener("abort", abort, { once: true });
    p.then(resolve, reject).finally(() =>
      signal.removeEventListener("abort", abort),
    );
  });
}
export async function open(options: Config): Promise<Node> {
  const cfg = {
    ...options,
    stun: options.stun?.slice(),
    providers: options.providers?.slice(),
  };
  if (
    !["auto", "direct", "relay"].includes(cfg.mode ?? "auto") ||
    !["transport", "always"].includes(cfg.security ?? "transport") ||
    (cfg.providers?.length ?? 0) > 16 ||
    cfg.providers?.some(
      (p) =>
        !p ||
        typeof p.connect !== "function" ||
        !/^[a-zA-Z0-9._-]{1,80}$/.test(p.id),
    ) ||
    new Set(cfg.providers?.map((p) => p.id)).size !==
      (cfg.providers?.length ?? 0) ||
    (cfg.stun?.length ?? 0) > 8
  )
    throw Error("Invalid Qent policy");
  const local = await identity(cfg.store, cfg.scope ?? "default");
  const pools = new Map<string, Pool>();
  let closed = false;
  function drop(peer: string) {
    const p = pools.get(peer);
    pools.delete(peer);
    p?.life.abort();
    p?.active?.close();
  }
  let changes = Promise.resolve();
  function change(peer: string, pair: boolean) {
    const pending = changes.then(async () => {
      if (closed || device(peer) === local.id) throw Error("Invalid peer");
      if (local.peers.has(peer) === pair) return;
      const next = new Set(local.peers);
      if (pair) next.add(peer);
      else next.delete(peer);
      await local.commit(next);
      local.peers = next;
      if (!pair) drop(peer);
    });
    changes = pending.catch(() => {});
    return pending;
  }
  function pool(peer: string) {
    const existing = pools.get(peer);
    if (existing && !existing.active?.closed) return existing;
    if (existing) drop(peer);
    const life = new AbortController();
    const timer = setTimeout(() => life.abort(), 20000);
    const p: Pool = {
      life,
      waiters: 0,
      pending: connect(cfg, local, peer, life.signal, (next) => {
        if (life.signal.aborted || pools.get(peer) !== p) {
          next.close();
          return;
        }
        p.active = next;
      })
        .then((s) => {
          if (life.signal.aborted) {
            s.close();
            throw Error("Qent connection canceled");
          }
          return (p.active ??= s);
        })
        .finally(() => clearTimeout(timer)),
    };
    pools.set(peer, p);
    return p;
  }
  return {
    id: local.id,
    pair: (peer) => change(peer, true),
    revoke: (peer) => change(peer, false),
    async close() {
      closed = true;
      for (const peer of pools.keys()) drop(peer);
      await changes;
    },
    async dial(peer, service, signal) {
      if (
        closed ||
        !local.peers.has(peer) ||
        !/^[a-zA-Z0-9._-]{1,80}$/.test(service)
      )
        throw Error("Unauthorized service or peer");
      signal?.throwIfAborted();
      const p = pool(peer);
      p.waiters++;
      try {
        const deadline = AbortSignal.any([
          p.life.signal,
          ...(signal ? [signal] : []),
          AbortSignal.timeout(30000),
        ]);
        if (!p.active) await until(p.pending, deadline);
        const session = p.active!;
        const r = await session.open({ op: "open", id: service }, deadline);
        let ended = false;
        function check() {
          if (ended || closed || p.life.signal.aborted)
            throw Error("Connection closed");
        }
        return {
          provider: session.provider,
          protection: session.protection,
          async read() {
            check();
            const b = await r.read();
            check();
            return b;
          },
          async write(b) {
            check();
            if (b.length > 1 << 20) throw Error("Write exceeds 1 MiB");
            await r.pipe.send(new Uint8Array(b));
            return b.length;
          },
          async close() {
            ended = true;
            r.pipe.close();
          },
        };
      } finally {
        if (--p.waiters === 0 && !p.active && pools.get(peer) === p) drop(peer);
      }
    },
  };
}

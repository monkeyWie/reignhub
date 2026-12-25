import {
  type Identity,
  device,
  encode,
  sign,
  protect,
  confirm,
} from "./crypto.js";
import { Reader, json, channel } from "./wire.js";
import { type Provider, canReuse, webRTC } from "./providers.js";
import { Session } from "./mux.js";

export interface Network {
  server: string;
  mode?: "auto" | "direct" | "relay";
  security?: "transport" | "always";
  stun?: string[];
  providers?: readonly Provider[];
}

async function upgrade(
  s: Session,
  local: Identity,
  peer: string,
  p: Provider,
  reuse: boolean,
  signal: AbortSignal,
) {
  const token = encode(crypto.getRandomValues(new Uint8Array(32)));
  const signaling = await s.open({ op: "upgrade", id: p.id, token }, signal);
  const abort = () => signaling.pipe.close();
  signal.addEventListener("abort", abort, { once: true });
  try {
    const wire = await p.connect({ signal, peer, token, signaling });
    try {
      signal.throwIfAborted();
      const pipe = reuse
        ? await confirm(wire, token)
        : await protect(new Reader(wire), local, peer, token);
      return new Session(pipe, p.id, reuse ? "transport" : "webcrypto");
    } catch (e) {
      wire.close();
      throw e;
    }
  } finally {
    signal.removeEventListener("abort", abort);
    abort();
  }
}

async function race(
  s: Session,
  local: Identity,
  peer: string,
  providers: Provider[],
  reuse: Record<string, boolean>,
  signal: AbortSignal,
) {
  const cancels = providers.map(() => new AbortController());
  const timer = setTimeout(() => cancels.forEach((c) => c.abort()), 10000);
  let winner = -1;
  try {
    const result = await Promise.any(
      providers.map(async (p, i) => {
        const life = AbortSignal.any([signal, cancels[i].signal]);
        const path = await upgrade(s, local, peer, p, reuse[p.id], life);
        if (life.aborted) {
          path.close();
          life.throwIfAborted();
        }
        return { path, i };
      }),
    );
    winner = result.i;
    return result.path;
  } finally {
    clearTimeout(timer);
    cancels.forEach((c, i) => {
      if (i !== winner) c.abort();
    });
  }
}
export async function connect(
  cfg: Network,
  local: Identity,
  host: string,
  signal: AbortSignal,
  promote: (next: Session) => void,
) {
  const u = new URL(cfg.server);
  if (!["ws:", "wss:", "http:", "https:"].includes(u.protocol))
    throw Error("Invalid Qent URL");
  u.protocol = u.protocol.replace("http", "ws");
  u.pathname = u.pathname.replace(/\/$/, "") + "/qent/" + host;
  const ws = new WebSocket(u);
  const raw = channel(ws, signal, () => ws.close());
  try {
    const r = new Reader(raw);
    const challenge = await r.line();
    if (challenge.op !== "challenge" || typeof challenge.token !== "string")
      throw Error("Invalid challenge");
    const message = [
      "qent/1",
      device(challenge.token),
      "dial",
      host,
      local.id,
      "",
    ].join("|");
    await raw.send(
      json({
        op: "dial",
        host,
        id: local.id,
        proof: encode(await sign(local.key, message)),
      }),
    );
    if ((await r.line()).op !== "ok")
      throw Error("Qent rendezvous denied or offline");
    await raw.send(Uint8Array.of(2));
    const secure = await protect(r, local, host, "bootstrap");
    const relay = cfg.mode !== "direct",
      reuse = cfg.security !== "always";

    const providers =
      cfg.mode === "relay"
        ? []
        : (cfg.providers ??
          (typeof RTCPeerConnection === "undefined"
            ? []
            : [webRTC({ stun: cfg.stun })]));
    const offered = Object.fromEntries(
      providers.map((p) => [p.id, reuse && canReuse(p)]),
    );
    await secure.send(
      json({ op: "routes", id: relay ? "relay" : "", paths: offered }),
    );
    const answer = await new Reader(secure).line();
    if (answer.op !== "routes") throw Error("Invalid Qent routes");
    const s = new Session(secure, "websocket", "webcrypto");
    const paths = answer.paths as Record<string, unknown> | undefined;
    const common = providers.filter((p) => typeof paths?.[p.id] === "boolean");
    const negotiated = Object.fromEntries(
      common.map((p) => [p.id, offered[p.id] && paths?.[p.id] === true]),
    );
    const allowRelay = relay && answer.id === "relay";
    if (common.length) {
      const candidate = race(s, local, host, common, negotiated, signal);
      if (!allowRelay) {
        const direct = await candidate;
        s.close();
        return direct;
      }
      // A slow ICE negotiation must never stall a usable application stream.
      candidate.then(
        (next) => {
          promote(next);
          s.drain();
        },
        () => {},
      );
    }
    if (!allowRelay || s.closed) throw Error("No permitted route");
    return s;
  } catch (e) {
    raw.close();
    throw e;
  }
}

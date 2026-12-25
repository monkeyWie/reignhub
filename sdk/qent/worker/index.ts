import { DurableObject } from "cloudflare:workers";
export interface Env {
  ROOMS: DurableObjectNamespace;
  ALLOWED_ORIGINS?: string;
  DERP?: string;
}
const text = new TextEncoder();
const idPattern = /^[a-zA-Z0-9_-]{43}$/;
function encode(b: Uint8Array) {
  return btoa(String.fromCharCode(...b))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");
}
function decode(s: string) {
  const b = Uint8Array.from(
    atob(s.replaceAll("-", "+").replaceAll("_", "/")),
    (c) => c.charCodeAt(0),
  );
  if (encode(b) !== s) throw Error("invalid encoding");
  return b;
}
function random() {
  return encode(crypto.getRandomValues(new Uint8Array(32)));
}
function pack(x: object) {
  return JSON.stringify(x) + "\n";
}
function send(ws: WebSocket, x: object) {
  if (state(ws).stage === "listen" || isWatcher(ws)) ws.send(pack(x));
  else ws.send(text.encode(pack(x)));
}
function isWatcher(ws: WebSocket) {
  const s = state(ws);
  return s.stage === "auth" && s.watch;
}
type SocketState =
  | {
      stage: "auth";
      challenge: string;
      host: string;
      until: number;
      watch: boolean;
    }
  | { stage: "listen" }
  | { stage: "dial"; token: string; until: number }
  | { stage: "connected"; token: string };
function state(ws: WebSocket): SocketState {
  return ws.deserializeAttachment();
}
function drop(ws: WebSocket) {
  try {
    ws.close(1000);
  } catch {}
}
export function createWorker() {
  return {
    async fetch(request: Request, env: Env): Promise<Response> {
      const u = new URL(request.url);
      const m = /^\/qent\/([\w-]{43})$/.exec(u.pathname);
      if (!m) return new Response(null, { status: 404 });
      const origin = request.headers.get("Origin");
      if (
        origin &&
        origin !== u.origin &&
        !env.ALLOWED_ORIGINS?.split(",").includes(origin)
      )
        return new Response(null, { status: 403 });
      if (request.headers.get("Upgrade")?.toLowerCase() !== "websocket")
        return new Response(null, { status: 426 });
      return env.ROOMS.get(env.ROOMS.idFromName(m[1])).fetch(request);
    },
  };
}
export default createWorker();
export class QentRoom extends DurableObject<Env> {
  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    ctx.setWebSocketAutoResponse(
      new WebSocketRequestResponsePair(
        pack({ op: "ping" }),
        pack({ op: "pong" }),
      ),
    );
  }
  // Optional application admission after device proof, before routing.
  protected admit(_host: string, _peer: string): boolean {
    return true;
  }
  async fetch(request: Request) {
    if (this.ctx.getWebSockets().length >= 256)
      return new Response(null, { status: 429 });
    const host = new URL(request.url).pathname.slice(6);
    const [client, ws] = Object.values(new WebSocketPair());
    const challenge = random();
    const watch =
      request.headers.get("Sec-WebSocket-Protocol") === "qent.watch";
    this.ctx.acceptWebSocket(ws);
    this.expire(ws, {
      stage: "auth",
      host,
      challenge,
      watch,
      until: Date.now() + 10000,
    });
    send(ws, { op: "challenge", token: challenge, derp: this.env.DERP });
    return new Response(null, {
      status: 101,
      webSocket: client,
      headers: watch ? { "Sec-WebSocket-Protocol": "qent.watch" } : {},
    });
  }
  private expire(ws: WebSocket, s: SocketState) {
    ws.serializeAttachment(s);
    // An alarm cleans up abandoned handshakes even while the room hibernates.
    this.ctx.waitUntil(
      this.ctx.storage.getAlarm().then(async (a) => {
        if (a === null) await this.ctx.storage.setAlarm(Date.now() + 11000);
      }),
    );
  }
  async alarm() {
    let pending = false;
    for (const w of this.ctx.getWebSockets()) {
      const s = state(w);
      if ("until" in s) {
        if (s.until <= Date.now()) drop(w);
        else pending = true;
      }
    }
    if (pending) await this.ctx.storage.setAlarm(Date.now() + 11000);
  }
  private partner(ws: WebSocket, token: string) {
    return this.ctx.getWebSockets().find((w) => {
      const s = state(w);
      return w !== ws && s.stage === "connected" && s.token === token;
    });
  }
  webSocketClose(ws: WebSocket) {
    const s = state(ws);
    if (s.stage === "connected") {
      const other = this.partner(ws, s.token);
      if (other) drop(other);
    }
    drop(ws);
  }
  webSocketError(ws: WebSocket) {
    this.webSocketClose(ws);
  }
  async webSocketMessage(ws: WebSocket, b: ArrayBuffer | string) {
    try {
      const s = state(ws);
      if (s.stage === "connected") {
        if (typeof b === "string" || b.byteLength > 65536) return drop(ws);
        const dest = this.partner(ws, s.token);
        if (!dest) return drop(ws);
        dest.send(b);
        return;
      }
      if ((typeof b === "string" ? b.length : b.byteLength) > 1024)
        return drop(ws);
      const raw = typeof b === "string" ? b : new TextDecoder().decode(b);
      if (s.stage === "listen" && raw === pack({ op: "ping" })) {
        send(ws, { op: "pong" });
        return;
      }
      const msg: unknown = JSON.parse(raw);
      if (
        s.stage === "listen" &&
        msg &&
        typeof msg === "object" &&
        "op" in msg &&
        msg.op === "reject" &&
        "token" in msg
      ) {
        for (const w of this.ctx.getWebSockets()) {
          const x = state(w);
          if (x.stage === "dial" && x.token === msg.token) {
            send(w, { op: "denied" });
            drop(w);
            break;
          }
        }
        return;
      }
      if (s.stage !== "auth" || s.until < Date.now()) return drop(ws);
      if (
        !msg ||
        typeof msg !== "object" ||
        !("id" in msg) ||
        !("op" in msg) ||
        !("proof" in msg) ||
        !("host" in msg)
      )
        return drop(ws);
      const { id, op, host, proof } = msg;
      const token = "token" in msg ? msg.token : "";
      if (
        typeof id !== "string" ||
        !idPattern.test(id) ||
        host !== s.host ||
        typeof proof !== "string" ||
        typeof op !== "string" ||
        typeof token !== "string"
      )
        return drop(ws);
      if (s.watch !== (op === "listen")) return drop(ws);
      const key = await crypto.subtle.importKey(
        "raw",
        decode(id),
        "Ed25519",
        false,
        ["verify"],
      );
      const payload = text.encode(
        ["qent/1", s.challenge, op, host, id, token].join("|"),
      );
      if (
        !(await crypto.subtle.verify("Ed25519", key, decode(proof), payload)) ||
        state(ws).stage !== "auth" ||
        !this.admit(host, id)
      )
        return drop(ws);
      const hostSocket = this.ctx
        .getWebSockets()
        .find((w) => state(w).stage === "listen" && w.readyState === 1);
      if (op === "listen" && id === host) {
        if (hostSocket) drop(hostSocket);
        ws.serializeAttachment({ stage: "listen" });
        send(ws, { op: "ok" });
        return;
      }
      if (op === "dial" && hostSocket) {
        const ticket = random();
        this.expire(ws, {
          stage: "dial",
          token: ticket,
          until: Date.now() + 8000,
        });
        send(hostSocket, { op: "invite", id, token: ticket });
        return;
      }
      if (op === "join" && id === host) {
        const leg = this.ctx.getWebSockets().find((w) => {
          const x = state(w);
          return (
            x.stage === "dial" && x.token === token && x.until > Date.now()
          );
        });
        if (!leg) return drop(ws);
        ws.serializeAttachment({ stage: "connected", token });
        leg.serializeAttachment({ stage: "connected", token });
        send(ws, { op: "ok" });
        send(leg, { op: "ok" });
        return;
      }
      drop(ws);
    } catch {
      drop(ws);
    }
  }
}

import { channel, type Pipe, type Reader, json } from "./wire.js";

export interface Attempt {
  readonly peer: string;
  readonly token: string;
  readonly signal: AbortSignal;
  readonly signaling: Reader;
}
export interface Provider {
  readonly id: string;
  readonly protocol: string;
  connect(attempt: Attempt): Promise<Pipe>;
}
const bound = new WeakSet<Provider>();
export function canReuse(p: Provider) {
  return bound.has(p);
}
function wait(
  target: EventTarget,
  event: string,
  ready: () => boolean,
  signal: AbortSignal,
) {
  signal.throwIfAborted();
  return new Promise<void>((resolve, reject) => {
    function done() {
      if (!ready() && !signal.aborted) return;
      target.removeEventListener(event, done);
      signal.removeEventListener("abort", done);
      if (signal.aborted) reject(signal.reason);
      else resolve();
    }
    target.addEventListener(event, done);
    signal.addEventListener("abort", done);
    done();
  });
}

export function webRTC({
  id = "webrtc",
  stun = [],
}: { id?: string; stun?: readonly string[] } = {}): Provider {
  const servers = stun.slice();
  if (servers.length > 8) throw Error("Too many STUN endpoints");
  const provider: Provider = {
    id,
    protocol: "webrtc",
    async connect({ signal, signaling: r }) {
      const pc = new RTCPeerConnection({
        iceServers: servers.map((addr) => ({ urls: "stun:" + addr })),
      });
      try {
        const dc = pc.createDataChannel("qent");
        const wire = channel(dc, signal, () => pc.close());
        await pc.setLocalDescription(await pc.createOffer());
        await wait(
          pc,
          "icegatheringstatechange",
          () => pc.iceGatheringState === "complete",
          signal,
        );
        await r.pipe.send(json(pc.localDescription!));
        const answer = await r.line(128 << 10);
        if (answer.type !== "answer" || typeof answer.sdp !== "string")
          throw Error("Invalid SDP");
        await pc.setRemoteDescription({ type: "answer", sdp: answer.sdp });
        await wait(dc, "open", () => dc.readyState === "open", signal);

        return wire;
      } catch (e) {
        pc.close();
        throw e;
      }
    },
  };
  bound.add(provider);
  return Object.freeze(provider);
}

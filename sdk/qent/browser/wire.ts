export type Bytes = Uint8Array<ArrayBuffer>;
export const utf = (s: string) => new TextEncoder().encode(s);
export const json = (o: object) => utf(JSON.stringify(o) + "\n");
export function join(...parts: Bytes[]) {
  const out = new Uint8Array(parts.reduce((n, b) => n + b.length, 0));
  let i = 0;
  for (const b of parts) {
    out.set(b, i);
    i += b.length;
  }
  return out;
}
export interface Pipe {
  read(): Promise<Bytes>;
  send(data: Bytes): Promise<void>;
  close(): void;
}
// Keep leftovers across transitions between handshake records, encrypted
// records and multiplexed frames. No assumption about packet boundaries.
export class Reader {
  private rest: Bytes = new Uint8Array();
  constructor(readonly pipe: Pipe) {}
  async read() {
    if (!this.rest.length) return this.pipe.read();
    const b = this.rest;
    this.rest = new Uint8Array();
    return b;
  }
  async take(n: number) {
    const out = new Uint8Array(n);
    for (let i = 0; i < n;) {
      if (!this.rest.length) this.rest = await this.pipe.read();
      const k = Math.min(n - i, this.rest.length);
      out.set(this.rest.subarray(0, k), i);
      this.rest = this.rest.subarray(k);
      i += k;
    }
    return out;
  }
  async line(limit = 4096): Promise<Record<string, unknown>> {
    const parts: Bytes[] = [];
    for (;;) {
      const b = await this.read(),
        end = b.indexOf(10);
      limit -= end < 0 ? b.length : end + 1;
      if (limit < 0) throw Error("Qent record too large");
      if (end < 0) {
        parts.push(b);
        continue;
      }
      this.rest = b.subarray(end + 1);
      return JSON.parse(
        new TextDecoder().decode(join(...parts, b.subarray(0, end))),
      );
    }
  }
}
export class Queue {
  private data: Bytes[] = [];
  private total = 0;
  private wake?: () => void;
  private error?: Error;
  constructor(private max = 2 << 20) {}
  push(b: Bytes) {
    if (this.error || !b.length) return;
    if ((this.total += b.length) > this.max || this.data.length >= 4096)
      throw Error("Qent receive buffer full");
    this.data.push(b);
    this.wake?.();
  }
  end(error = Error("Qent connection closed"), discard = true) {
    this.error = error;
    if (discard) this.data = [];
    this.wake?.();
  }
  async read() {
    if (this.wake) throw Error("Concurrent read");
    if (!this.data.length && !this.error)
      await new Promise<void>((resolve) => (this.wake = resolve));
    this.wake = undefined;
    const b = this.data.shift();
    if (!b) throw this.error;
    this.total -= b.length;
    return b;
  }
}
export function channel(
  ch: WebSocket | RTCDataChannel,
  signal: AbortSignal,
  dispose: () => void,
): Pipe {
  const q = new Queue();
  let closed = false;
  function close() {
    if (closed) return;
    closed = true;
    signal.removeEventListener("abort", close);
    q.end();
    dispose();
  }
  signal.throwIfAborted();
  signal.addEventListener("abort", close, { once: true });
  ch.binaryType = "arraybuffer";
  ch.onclose = ch.onerror = close;
  ch.onmessage = (e: MessageEvent) => {
    if (!(e.data instanceof ArrayBuffer) || e.data.byteLength > 65536)
      return close();
    try {
      q.push(new Uint8Array(e.data));
    } catch {
      close();
    }
  };
  return {
    close,
    read: () => q.read(),
    async send(data) {
      const deadline = Date.now() + 10000;
      for (let i = 0; i < data.length; i += 12288) {
        while (!closed && ch.bufferedAmount > 1 << 20) {
          if (Date.now() > deadline) close();
          await new Promise((r) => setTimeout(r, 5));
        }
        if (closed) throw Error("Qent channel closed");
        ch.send(data.slice(i, i + 12288).buffer);
      }
    },
  };
}

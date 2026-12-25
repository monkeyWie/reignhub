import { type Bytes, type Pipe, Reader, Queue, json, join } from "./wire.js";

// yamux v0 initiator. Separate windows let an unread attachment stream
// back up independently from interactive RPCs sharing the same path.
const data = 0,
  windowUpdate = 1,
  ping = 2,
  syn = 1,
  ack = 2,
  fin = 4,
  rst = 8,
  initial = 256 << 10;
export class Session {
  private next = 1;
  private streams = new Map<number, Stream>();
  private writes = Promise.resolve();
  closed = false;
  private draining = false;
  drain() {
    this.draining = true;
    if (!this.streams.size) this.close();
  }
  constructor(
    private pipe: Pipe,
    readonly provider: string,
    readonly protection: "transport" | "webcrypto",
  ) {
    this.receive().catch(() => this.close());
  }
  close() {
    if (this.closed) return;
    this.closed = true;
    for (const s of this.streams.values()) s.stop();
    this.pipe.close();
  }
  remove(id: number) {
    this.streams.delete(id);
    if (this.draining && !this.streams.size) this.close();
  }
  frame(type: number, id: number, flags: number, n: number, payload?: Bytes) {
    const header = new Uint8Array(12),
      v = new DataView(header.buffer);
    v.setUint8(1, type);
    v.setUint16(2, flags);
    v.setUint32(4, id);
    v.setUint32(8, n);
    const b = payload ? join(header, payload) : header;
    const pending = this.writes.then(() => {
      if (this.closed) throw Error("Closed session");
      return this.pipe.send(b);
    });
    this.writes = pending.catch(() => this.close());
    return pending;
  }
  async open(command: object, signal: AbortSignal) {
    signal.throwIfAborted();
    if (this.closed || this.streams.size >= 128 || this.next > 0xffffffff)
      throw Error("Qent session unavailable");
    const id = this.next;
    this.next += 2;
    const s = new Stream(this, id);
    this.streams.set(id, s);
    const abort = () => s.close();
    signal.addEventListener("abort", abort, { once: true });
    try {
      await s.send(json(command));
      const r = new Reader(s);
      if ((await r.line()).op !== "ok") throw Error("Qent stream denied");
      signal.throwIfAborted();
      return r;
    } catch (e) {
      s.close();
      throw e;
    } finally {
      signal.removeEventListener("abort", abort);
    }
  }
  private async receive() {
    const r = new Reader(this.pipe);
    while (!this.closed) {
      const h = new DataView((await r.take(12)).buffer);
      const type = h.getUint8(1),
        flags = h.getUint16(2),
        id = h.getUint32(4),
        n = h.getUint32(8);
      if (h.getUint8(0) !== 0 || type > ping) throw Error("Session ended");
      if (type === ping) {
        if (flags & syn) await this.frame(ping, 0, ack, n);
        continue;
      }
      if (flags & syn || id % 2 === 0 || id >= this.next)
        throw Error("Unexpected incoming stream");
      if (type === data && n > initial) throw Error("Invalid frame size");
      const b = type === data && n ? await r.take(n) : null;
      const stream = this.streams.get(id);
      if (!stream) continue;
      if (b) stream.push(b);
      if (type === windowUpdate) stream.credit(n);
      if (flags & (rst | fin)) {
        stream.stop(Boolean(flags & rst));
        if (!(flags & rst)) await this.frame(windowUpdate, id, fin, 0);
      }
    }
  }
}
class Stream implements Pipe {
  private q = new Queue(initial);
  private available = initial;
  private received = 0;
  private consumed = 0;
  private wake?: () => void;
  private flags = syn;
  private ended = false;
  private writes = Promise.resolve();
  constructor(
    private session: Session,
    private id: number,
  ) {}
  stop(discard = true) {
    this.ended = true;
    this.session.remove(this.id);
    this.q.end(undefined, discard);
    this.wake?.();
  }
  close() {
    if (!this.ended) {
      this.stop();
      void this.session.frame(windowUpdate, this.id, rst, 0).catch(() => {});
    }
  }
  push(b: Bytes) {
    if ((this.received += b.length) > initial)
      throw Error("Qent receive window exceeded");
    this.q.push(b);
  }
  credit(n: number) {
    if ((this.available += n) > initial)
      throw Error("Qent send window exceeded");
    if (n) this.wake?.();
  }
  async read() {
    const b = await this.q.read();
    this.consumed += b.length;
    if (!this.ended && this.consumed >= initial / 2) {
      const n = this.consumed;
      this.received -= n;
      this.consumed = 0;
      await this.session.frame(windowUpdate, this.id, 0, n);
    }
    return b;
  }
  send(b: Bytes) {
    const pending = this.writes.then(async () => {
      for (let i = 0; i < b.length;) {
        if (this.available === 0 && !this.ended)
          await new Promise<void>((resolve) => (this.wake = resolve));
        this.wake = undefined;
        if (this.ended) throw Error("Stream closed");
        const n = Math.min(12288, b.length - i, this.available);
        this.available -= n;
        await this.session.frame(
          data,
          this.id,
          this.flags,
          n,
          b.subarray(i, i + n),
        );
        this.flags = 0;
        i += n;
      }
    });
    this.writes = pending.catch(() => this.close());
    return pending;
  }
}

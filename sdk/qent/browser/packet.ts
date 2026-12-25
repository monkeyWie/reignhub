// Binary record format shared with packet/frame. Numeric fields are big endian.
export const packetVersion = 1;
export const dataChannel = "qent.packet.v1";
const utf = new TextEncoder();
const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });
const domain = "qent/packet/";
export interface Chunk {
  r: string;
  id: string;
  i: number;
  n: number;
  e: "identity" | "gzip";
  s: number;
  b: Uint8Array;
}

function valid(c: Chunk, request: number, id: number) {
  return (
    request > 0 &&
    request <= 256 &&
    id > 0 &&
    id <= 256 &&
    (c.e === "identity" || c.e === "gzip") &&
    Number.isInteger(c.i) &&
    Number.isInteger(c.n) &&
    c.i >= 0 &&
    c.i < c.n &&
    c.n <= 4096 &&
    Number.isInteger(c.s) &&
    c.s > 0 &&
    c.s <= 16 * 1024 * 1024 &&
    c.b.length > 0 &&
    c.b.length <= 4096
  );
}
export function pack(c: Chunk) {
  const r = utf.encode(c.r),
    id = utf.encode(c.id);
  if (!valid(c, r.length, id.length)) throw Error("Qent: invalid chunk");
  const bytes = new Uint8Array(13 + r.length + id.length + c.b.length);
  const v = new DataView(bytes.buffer);
  bytes[0] = c.e === "gzip" ? 1 : 0;
  v.setUint16(1, c.i);
  v.setUint16(3, c.n);
  v.setUint32(5, c.s);
  v.setUint16(9, r.length);
  v.setUint16(11, id.length);
  bytes.set(r, 13);
  bytes.set(id, 13 + r.length);
  bytes.set(c.b, 13 + r.length + id.length);
  return bytes;
}

export function unpack(bytes: Uint8Array): Chunk | undefined {
  if (bytes.length < 13 || bytes.length > 13 + 512 + 4096 || bytes[0] > 1)
    return;
  const v = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const i = 13 + v.getUint16(9),
    j = i + v.getUint16(11);
  if (j >= bytes.length) return;
  try {
    const c: Chunk = {
      r: text.decode(bytes.subarray(13, i)),
      id: text.decode(bytes.subarray(i, j)),
      e: bytes[0] ? "gzip" : "identity",
      i: v.getUint16(1),
      n: v.getUint16(3),
      s: v.getUint32(5),
      b: bytes.subarray(j),
    };
    if (valid(c, i - 13, j - i)) return c;
  } catch {
    return;
  }
}

export function aad(peer: string, kind: string, fromHost: boolean) {
  return domain + peer + (fromHost ? "/h2c/" : "/c2h/") + kind;
}
export class Cipher {
  private counter = 0n;
  private highest = 0n;
  private seen?: BigUint64Array;
  private hellos = new Set<string>();
  private constructor(
    private key: CryptoKey,
    private prefix: number,
    private randomNonce: boolean,
  ) {}
  static handshake(key: string, peer: string) {
    return Cipher.derive("peer/" + peer + "/" + key, 0);
  }
  static session(
    key: string,
    peer: string,
    clientNonce: string,
    hostNonce: string,
    host: boolean,
  ) {
    return Cipher.derive(
      "session/" + key + "/" + peer + "/" + clientNonce + "/" + hostNonce,
      host ? 2 : 1,
    );
  }
  private static async derive(material: string, prefix: number) {
    const base = await crypto.subtle.digest(
      "SHA-256",
      utf.encode(domain + material),
    );
    const raw = await crypto.subtle.digest(
      "SHA-256",
      new Uint8Array([
        ...utf.encode(domain + "aead/"),
        ...new Uint8Array(base),
      ]),
    );
    const key = await crypto.subtle.importKey("raw", raw, "AES-GCM", false, [
      "encrypt",
      "decrypt",
    ]);
    return new Cipher(key, prefix, prefix === 0);
  }
  async seal(aad: string, plain: Uint8Array) {
    const nonce = this.randomNonce
      ? crypto.getRandomValues(new Uint8Array(12))
      : new Uint8Array(12);
    if (!this.randomNonce) {
      nonce[0] = this.prefix;
      new DataView(nonce.buffer).setBigUint64(4, ++this.counter);
    }
    const body = new Uint8Array(
      await crypto.subtle.encrypt(
        { name: "AES-GCM", iv: nonce, additionalData: utf.encode(aad) },
        this.key,
        plain as BufferSource,
      ),
    );
    const sealed = new Uint8Array(12 + body.length);
    sealed.set(nonce);
    sealed.set(body, 12);
    return sealed;
  }
  async open(aad: string, packet: Uint8Array) {
    if (packet.length < 28) throw Error("Qent: invalid record");
    const nonce = packet.slice(0, 12);
    const count = new DataView(nonce.buffer).getBigUint64(4);
    const slot = Number(count % 4096n);
    if (
      !this.randomNonce &&
      (nonce[0] === this.prefix ||
        nonce[1] ||
        nonce[2] ||
        nonce[3] ||
        !count ||
        this.seen?.[slot] === count ||
        count + 4096n <= this.highest)
    )
      throw Error("Qent: replayed record");
    const plain = new Uint8Array(
      await crypto.subtle.decrypt(
        { name: "AES-GCM", iv: nonce, additionalData: utf.encode(aad) },
        this.key,
        packet.slice(12),
      ),
    );
    if (this.randomNonce) {
      const id = String.fromCharCode(...nonce);
      if (this.hellos.size >= 32 || this.hellos.has(id))
        throw Error("Qent: invalid handshake");
      this.hellos.add(id);
    } else {
      this.seen ??= new BigUint64Array(4096);
      if (this.seen[slot] === count || count + 4096n <= this.highest)
        throw Error("Qent: replayed record");
      this.seen[slot] = count;
      if (count > this.highest) this.highest = count;
    }
    return plain;
  }
}

// The sender is serialized. Release listeners on every exit, including close
// and timeout. Never replay a send whose result is unknown.
export function waitForDrain(channel: RTCDataChannel) {
  return new Promise<boolean>((resolve) => {
    const finish = () => {
      clearTimeout(timer);
      channel.removeEventListener("bufferedamountlow", finish);
      channel.removeEventListener("close", finish);
      channel.removeEventListener("error", finish);
      resolve(
        channel.readyState === "open" && channel.bufferedAmount <= 512 * 1024,
      );
    };
    const timer = setTimeout(finish, 8000);
    channel.bufferedAmountLowThreshold = 256 * 1024;
    channel.addEventListener("bufferedamountlow", finish);
    channel.addEventListener("close", finish);
    channel.addEventListener("error", finish);
    if (channel.bufferedAmount <= 512 * 1024 || channel.readyState !== "open")
      finish();
  });
}

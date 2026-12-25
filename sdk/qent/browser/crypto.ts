import { type Bytes, type Pipe, Reader, join, utf } from "./wire.js";

export function encode(b: Bytes) {
  return btoa(String.fromCharCode(...b))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");
}
export function decode(s: string) {
  const b = Uint8Array.from(
    atob(s.replaceAll("-", "+").replaceAll("_", "/")),
    (c) => c.charCodeAt(0),
  );
  if (encode(b) !== s) throw Error("Noncanonical encoding");
  return b;
}
export function device(id: string) {
  if (typeof id !== "string" || id.length !== 43 || decode(id).length !== 32)
    throw Error("Invalid Qent ID");
  return id;
}
export interface Identity {
  id: string;
  key: CryptoKey;
}
export async function sign(key: CryptoKey, s: string) {
  return new Uint8Array(await crypto.subtle.sign("Ed25519", key, utf(s)));
}
export async function verify(id: string, s: string, sig: Bytes) {
  const pub = await crypto.subtle.importKey(
    "raw",
    decode(id),
    "Ed25519",
    false,
    ["verify"],
  );
  if (!(await crypto.subtle.verify("Ed25519", pub, sig, utf(s))))
    throw Error("Qent identity mismatch");
}
export async function confirm(pipe: Pipe, token: string) {
  const key = await crypto.subtle.importKey(
    "raw",
    utf(token),
    { name: "HMAC", hash: "SHA-256" },
    false,
    ["sign", "verify"],
  );
  await pipe.send(
    new Uint8Array(
      await crypto.subtle.sign("HMAC", key, utf("qent/bind/client")),
    ),
  );
  const reader = new Reader(pipe);
  if (
    !(await crypto.subtle.verify(
      "HMAC",
      key,
      await reader.take(32),
      utf("qent/bind/server"),
    ))
  )
    throw Error("Qent channel binding failed");
  return { ...pipe, read: () => reader.read() };
}
// Browser profile shared with webcrypto.go. Never accept a key learned from
// the rendezvous. Pin both roles, both ephemeral keys and the upgrade token.
export async function protect(
  raw: Reader,
  local: Identity,
  host: string,
  token: string,
): Promise<Pipe> {
  const api = crypto.subtle;
  const pair = (await api.generateKey("X25519", false, [
    "deriveBits",
  ])) as CryptoKeyPair;
  const client = new Uint8Array(await api.exportKey("raw", pair.publicKey));
  await raw.pipe.send(client);
  const server = await raw.take(32);
  const transcript = [
    "qent/web/1",
    host,
    local.id,
    token,
    encode(client),
    encode(server),
  ].join("|");
  await verify(host, "server|" + transcript, await raw.take(64));
  const pub = await api.importKey("raw", server, "X25519", false, []);
  const secret = await api.deriveBits(
    { name: "X25519", public: pub },
    pair.privateKey,
    256,
  );
  const hk = await api.importKey("raw", secret, "HKDF", false, ["deriveKey"]);
  const salt = await api.digest("SHA-256", utf(transcript));
  const key = (role: string, usage: KeyUsage) =>
    api.deriveKey(
      { name: "HKDF", hash: "SHA-256", salt, info: utf("qent/web/" + role) },
      hk,
      { name: "AES-GCM", length: 256 },
      false,
      [usage],
    );
  const tx = await key("client", "encrypt"),
    rx = await key("server", "decrypt");
  await raw.pipe.send(await sign(local.key, "client|" + transcript));
  let sent = 0,
    received = 0;
  function params(seq: number, header: Bytes) {
    if (seq >= 2 ** 32) throw Error("Qent record limit");
    const iv = new Uint8Array(12);
    new DataView(iv.buffer).setUint32(8, seq);
    return { name: "AES-GCM", iv, additionalData: header };
  }
  return {
    close: raw.pipe.close,
    async read() {
      const header = await raw.take(2),
        size = new DataView(header.buffer).getUint16(0);
      if (size <= 16 || size > 16400) throw Error("Invalid Qent record size");
      return new Uint8Array(
        await api.decrypt(params(received++, header), rx, await raw.take(size)),
      );
    },
    async send(data) {
      for (let i = 0; i < data.length; i += 16384) {
        const block = data.subarray(i, i + 16384),
          h = new Uint8Array(2);
        new DataView(h.buffer).setUint16(0, block.length + 16);
        const ciphertext = await api.encrypt(params(sent++, h), tx, block);
        await raw.pipe.send(join(h, new Uint8Array(ciphertext)));
      }
    },
  };
}

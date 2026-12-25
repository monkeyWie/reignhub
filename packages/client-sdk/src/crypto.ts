import { x25519 } from "@noble/curves/ed25519.js";
const e = new TextEncoder();
export const utf8 = (s: string) => e.encode(s);
export const decode = (b: Uint8Array) => new TextDecoder().decode(b);
export const hex = (b: Uint8Array) =>
  [...b].map((x) => x.toString(16).padStart(2, "0")).join("");
export function unhex(s: string) {
  if (!/^(?:[a-f0-9]{2})+$/.test(s)) throw Error("无效密钥");
  return Uint8Array.from(s.match(/../g)!, (x) => parseInt(x, 16));
}
export function b64(b: Uint8Array) {
  let s = "";
  for (const x of b) s += String.fromCharCode(x);
  return btoa(s);
}
export const un64 = (s: string) =>
  Uint8Array.from(atob(s.replaceAll("-", "+").replaceAll("_", "/")), (x) =>
    x.charCodeAt(0),
  );
export const url64 = (b: Uint8Array) =>
  b64(b).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");
export const random = (n = 32) => crypto.getRandomValues(new Uint8Array(n));
export async function sha(b: Uint8Array) {
  return new Uint8Array(
    await crypto.subtle.digest("SHA-256", b as BufferSource),
  );
}
export async function sum(s: string) {
  return hex(await sha(utf8(s)));
}
export function keypair() {
  const privateKey = random();
  return {
    private: hex(privateKey),
    public: hex(x25519.getPublicKey(privateKey)),
  };
}
async function aes(raw: Uint8Array) {
  return crypto.subtle.importKey("raw", raw as BufferSource, "AES-GCM", false, [
    "encrypt",
    "decrypt",
  ]);
}
export async function envelope(
  privateKey: string,
  publicKey: string,
  context: string,
  value?: unknown,
  packet?: string,
): Promise<unknown> {
  const shared = x25519.getSharedSecret(unhex(privateKey), unhex(publicKey));
  const hk = await crypto.subtle.importKey(
    "raw",
    shared as BufferSource,
    "HKDF",
    false,
    ["deriveBits"],
  );
  const raw = await crypto.subtle.deriveBits(
    {
      name: "HKDF",
      hash: "SHA-256",
      salt: utf8("reign/pairing"),
      info: utf8(context),
    },
    hk,
    256,
  );
  const key = await aes(new Uint8Array(raw));
  if (packet !== undefined) {
    const b = un64(packet);
    const plain = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv: b.slice(0, 12), additionalData: utf8(context) },
      key,
      b.slice(12),
    );
    return JSON.parse(decode(new Uint8Array(plain)));
  }
  const nonce = random(12);
  const sealed = new Uint8Array(
    await crypto.subtle.encrypt(
      { name: "AES-GCM", iv: nonce, additionalData: utf8(context) },
      key,
      utf8(JSON.stringify(value)),
    ),
  );
  return b64(new Uint8Array([...nonce, ...sealed]));
}

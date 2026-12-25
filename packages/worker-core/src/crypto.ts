import type { CoreEnv } from "./types";
const enc = new TextEncoder();
export function bytes64(b: Uint8Array): string {
  let s = "";
  for (const n of b) s += String.fromCharCode(n);
  return btoa(s).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");
}
export function un64(s: string): Uint8Array<ArrayBuffer> {
  const raw = atob(s.replaceAll("-", "+").replaceAll("_", "/"));
  return Uint8Array.from(raw, (c) => c.charCodeAt(0));
}
export function random(): string {
  return (
    crypto.randomUUID().replaceAll("-", "") +
    crypto.randomUUID().replaceAll("-", "")
  );
}
export function id(): string {
  return crypto.randomUUID().replaceAll("-", "");
}
export async function hash(s: string): Promise<string> {
  return [
    ...new Uint8Array(await crypto.subtle.digest("SHA-256", enc.encode(s))),
  ]
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("");
}
interface ServiceIdentity {
  serviceId: string;
}
export async function serviceIdentity(env: CoreEnv): Promise<ServiceIdentity> {
  let row = await env.DB.prepare(
    "SELECT value FROM metadata WHERE key='identity'",
  ).first<{ value: string }>();
  if (!row) {
    const value: ServiceIdentity = { serviceId: id() };
    await env.DB.prepare(
      "INSERT OR IGNORE INTO metadata(key,value) VALUES('identity',?)",
    )
      .bind(JSON.stringify(value))
      .run();
    row = await env.DB.prepare(
      "SELECT value FROM metadata WHERE key='identity'",
    ).first<{ value: string }>();
  }
  if (!row) throw new Error("Service identity unavailable");
  const parsed = JSON.parse(row.value) as ServiceIdentity;
  return { serviceId: parsed.serviceId };
}

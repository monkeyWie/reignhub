import { APIError } from "@reignhub/protocol";
import { configArray, transportEndpoints } from "./endpoint";
import { bytes64, un64 } from "./crypto";
import type { CoreEnv } from "./types";

export interface RelayNode {
  address?: string;
  udpAddress?: string;
  tcpAddress?: string;
  wss?: string;
  pin: string;
}

export function externalRelays(env: CoreEnv) {
  const error = () =>
    new APIError("INVALID_RELAY_CONFIG", "外部中继配置无效", 503);
  const entries = configArray(
    env.EXTERNAL_RELAYS === undefined ? [] : env.EXTERNAL_RELAYS,
    error,
  );
  const seen = new Set<string>();
  return entries.map((entry: unknown) => {
    if (
      !entry ||
      typeof entry !== "object" ||
      !("addresses" in entry) ||
      Object.keys(entry).some(
        (k) =>
          ![
            "addresses",
            "credential",
            "region",
            "latitude",
            "longitude",
          ].includes(k),
      ) ||
      !("credential" in entry) ||
      typeof entry.credential !== "string"
    )
      throw error();
    const { addresses, credential } = entry;
    const region = "region" in entry ? entry.region : "";
    if (typeof region !== "string" || !/^[A-Za-z0-9_-]{0,32}$/.test(region))
      throw error();
    const match = /^rh1\.([A-Za-z0-9_-]{43})\.([A-Za-z0-9_-]{43})$/.exec(
      credential,
    );
    if (!match || bytes64(un64(match[2])) !== match[2]) throw error();
    const [, pin, secret] = match;
    if (!Array.isArray(addresses) || addresses.length > 32) throw error();
    let wss: string | undefined;
    const native = addresses.filter((address: unknown) => {
      if (typeof address !== "string" || !address.startsWith("wss://"))
        return true;
      let url: URL;
      try {
        url = new URL(address);
      } catch {
        throw error();
      }
      if (
        wss ||
        !/^wss:\/\/([a-zA-Z0-9.-]+|\[[a-fA-F0-9:.]+\])(:[0-9]+)?\/?$/.test(
          address,
        ) ||
        url.port === "0"
      )
        throw error();
      wss = url.origin + "/p2p/v3/node";
      return false;
    });
    const { udp, tcp } = transportEndpoints(native, error);
    if (
      (!wss && udp.length + tcp.length === 0) ||
      udp.length > 1 ||
      tcp.length > 1 ||
      !/^[a-zA-Z0-9_-]{43}$/.test(pin) ||
      bytes64(un64(pin)) !== pin ||
      seen.has(pin)
    )
      throw error();
    seen.add(pin);
    const endpoint: RelayNode =
      udp[0] === tcp[0]
        ? { address: udp[0], pin }
        : { udpAddress: udp[0], tcpAddress: tcp[0], pin };
    if (wss) endpoint.wss = wss;
    const { latitude, longitude } = entry as {
      latitude?: number;
      longitude?: number;
    };
    if (
      (latitude !== undefined || longitude !== undefined) &&
      (typeof latitude !== "number" ||
        typeof longitude !== "number" ||
        !Number.isFinite(latitude) ||
        !Number.isFinite(longitude) ||
        Math.abs(latitude) > 90 ||
        Math.abs(longitude) > 180)
    )
      throw error();
    return { endpoint, secret, region, latitude, longitude };
  });
}

// Highest-random-weight hashing keeps unrelated assignments stable on node changes.
function weight(host: string, pin: string) {
  let h = 2166136261;
  for (const c of host + ":" + pin)
    h = Math.imul(h ^ c.charCodeAt(0), 16777619);
  return h >>> 0;
}

export function preferredRelay(
  env: CoreEnv,
  host: string,
  cf?: {
    country?: unknown;
    colo?: unknown;
    latitude?: unknown;
    longitude?: unknown;
  },
) {
  if (!cf) return "";
  const lat = Number(cf.latitude),
    lon = Number(cf.longitude);
  const rad = Math.PI / 180;
  let best = "",
    distance = Infinity;
  for (const n of rankedRelays(env, host, "")) {
    let d = Infinity;
    if (
      n.latitude != null &&
      n.longitude != null &&
      Number.isFinite(lat) &&
      Number.isFinite(lon)
    ) {
      d =
        Math.sin(((n.latitude - lat) * rad) / 2) ** 2 +
        Math.cos(lat * rad) *
          Math.cos(n.latitude * rad) *
          Math.sin(((n.longitude - lon) * rad) / 2) ** 2;
    } else if (n.region) {
      const region = n.region.toUpperCase().split(/[_-]/)[0];
      if (region === cf.colo) d = 0;
      else if (region === cf.country) d = 0.0001;
    }
    if (d < distance) {
      distance = d;
      best = n.endpoint.pin;
    }
  }
  return best;
}

function rankedRelays(env: CoreEnv, host: string, preferred: string) {
  const nodes = externalRelays(env);
  nodes.sort(
    (a, b) =>
      Number(b.endpoint.pin === preferred) -
        Number(a.endpoint.pin === preferred) ||
      weight(host, b.endpoint.pin) - weight(host, a.endpoint.pin) ||
      (a.endpoint.pin < b.endpoint.pin ? -1 : 1),
  );
  return nodes;
}
export function assignedRelays(
  env: CoreEnv,
  host: string,
  maxNodes: number,
  preferred = "",
) {
  const nodes = rankedRelays(env, host, preferred);
  const seen = new Set<string>(),
    ordered: typeof nodes = [],
    other: typeof nodes = [];
  for (const n of nodes) {
    (n.region && seen.has(n.region) ? other : ordered).push(n);
    seen.add(n.region);
  }
  return ordered.concat(other).slice(0, Math.min(maxNodes, 3));
}
export async function enrollNodes(
  env: CoreEnv,
  namespace: string,
  issuer: string,
  host: string,
  device: string,
  role: string,
  grant: string,
  maxNodes = 3,
  preferred = "",
) {
  const nodes = assignedRelays(env, host, maxNodes, preferred);
  return Promise.all(
    nodes.map(async (node) => {
      const key = await crypto.subtle.importKey(
        "raw",
        un64(node.secret),
        { name: "HMAC", hash: "SHA-256" },
        false,
        ["sign"],
      );
      const proof = await crypto.subtle.sign(
        "HMAC",
        key,
        new TextEncoder().encode(
          ["reign-member-v2", namespace, issuer, host, device, role].join("."),
        ),
      );
      return {
        ...node.endpoint,
        region: node.region || undefined,
        namespace,
        issuer: issuer || undefined,
        grant: issuer ? grant : undefined,
        host,
        device,
        role,
        key: Array.from(new Uint8Array(proof), (b) =>
          b.toString(16).padStart(2, "0"),
        ).join(""),
      };
    }),
  );
}

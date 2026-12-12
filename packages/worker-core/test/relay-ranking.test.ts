import { it, expect } from "vitest";
import { assignedRelays, preferredRelay } from "../src/external-relay";
import type { CoreEnv } from "../src/types";
const host = "f0".repeat(16);
const nodes = ["hk", "sg", "au", "uk", "us"].map((region, i) => ({
  region,
  latitude: [22, 1, -33, 51, 40][i],
  longitude: [114, 104, 151, 0, -73][i],
  addresses: ["relay" + i + ".test:26332"],
  credential:
    "rh1." +
    btoa(String.fromCharCode(i + 1).repeat(32)).slice(0, -1) +
    "." +
    "A".repeat(43),
}));
const config = (items: typeof nodes) => ({ EXTERNAL_RELAYS: items }) as CoreEnv;
it("places the same nearby relay on both legs without an IP query", () => {
  const env = config(nodes);
  const pin = preferredRelay(env, host, {
    latitude: "22.4",
    longitude: "113.9",
  });
  expect(assignedRelays(env, host, 3, pin)[0].region).toBe("hk");
  expect(
    assignedRelays(
      env,
      host,
      1,
      preferredRelay(env, host, { country: "SG" }),
    )[0].region,
  ).toBe("sg");
  expect(assignedRelays(config([...nodes].reverse()), host, 3, pin)).toEqual(
    assignedRelays(env, host, 3, pin),
  );
  expect(preferredRelay(env, host, undefined)).toBe("");
});
it("preserves relative hash ordering when another relay disappears", () => {
  const choices = assignedRelays(config(nodes), host, 3);
  const keep = nodes.filter((n) => n.region !== choices[0].region);
  expect(assignedRelays(config(keep), host, 2)).toEqual(choices.slice(1));
});

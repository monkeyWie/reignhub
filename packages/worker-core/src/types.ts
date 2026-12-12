import type { Decision, Role } from "@reignhub/protocol";
import type { DeviceRow } from "./schema";
export interface CoreEnv {
  DB: D1Database;
  ROOMS: DurableObjectNamespace;
  ALLOWED_ORIGINS?: string;
  EXTERNAL_STUN?: string | string[];
  DISABLE_PUBLIC_STUN?: string | boolean;
  PUBLIC_URL?: string;
  EXTERNAL_RELAYS?:
    | string
    | {
        addresses: string[];
        credential: string;
        region?: string;
        latitude?: number;
        longitude?: number;
      }[];
}
export interface Policy {
  deployment: "self-hosted" | "saas";
  loginProviders(env: CoreEnv): string[];
  accountRequired?(env: CoreEnv): boolean;
  accountBinding?(
    env: CoreEnv,
    client: string,
    host: string,
  ): Promise<string | undefined>;
  accountPeers?(
    env: CoreEnv,
    host: string,
  ): Promise<{ client: string; public: string; binding: string }[]>;
  hostOnline?(env: CoreEnv, host: string, decision: Decision): Promise<void>;
  relayControlUrl?(env: CoreEnv): string;
  useRelay?(
    env: CoreEnv,
    host: string,
    client: string,
    holder: string,
    release: boolean,
  ): Promise<number>;
  revokeRelay?(env: CoreEnv, host: string, client: string): Promise<void>;
  admit(
    env: CoreEnv,
    device: DeviceRow,
    host: DeviceRow,
    operation: "connect" | "renew" | "relay",
    role: Role,
  ): Promise<Decision>;
  release?(env: CoreEnv, device: DeviceRow, host: DeviceRow): Promise<void>;
}
export const unrestricted: Policy = {
  deployment: "self-hosted",
  loginProviders: () => [],
  async admit(_env, _device, host) {
    return {
      limits: {
        maxHostDevices: null,
        maxAgentsPerDevice: null,
        maxConcurrentConnections: null,
        allowRelay: true,
      },
      products: null,
      quotaKey: host.id,
      revision: "self-hosted",
    };
  },
};

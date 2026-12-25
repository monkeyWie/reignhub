export const PROTOCOL = 1;
export const SOCKET_PROTOCOL = "reign.p2p.v1";
export const routes = {
  enrollment: "/p2p/v1/routes",
  config: "/p2p/v1/config",
  register: "/p2p/v1/devices/register",
  profile: "/p2p/v1/devices/profile",
  status: "/p2p/v1/devices/status",
  resolve: "/p2p/v1/devices/resolve",
  request: "/p2p/v1/pairings/request",
  directory: "/p2p/v1/host/directory",
  result: "/p2p/v1/pairings/result",
  respond: "/p2p/v1/pairings/respond",
  revoke: "/p2p/v1/pairings/revoke",
  signal: "/p2p/v1/signal",
  relay: "/p2p/v1/relay",
} as const;
export type Role = "host" | "client";
export type ObjectValue = Record<string, unknown>;
export interface Identity {
  id: string;
  connectionId: string;
  name: string;
  private: string;
  public: string;
  token: string;
  service: string;
}
export interface Device {
  id: string;
  connectionId: string;
  name: string;
  public: string;
  host: boolean;
  seen: number;
}
export interface Pairing {
  id: string;
  host: string;
  client: string;
  name: string;
  public: string;
  envelope: string;
  reply?: string;
  state: "pending" | "approved" | "denied";
  expires: number;
}
export interface Limits {
  maxHostDevices: number | null;
  maxAgentsPerDevice: number | null;
  maxConcurrentConnections: number | null;
  allowRelay: boolean;
  relayNodes?: number;
}
export const unlimited: Limits = {
  maxHostDevices: null,
  maxAgentsPerDevice: null,
  maxConcurrentConnections: null,
  allowRelay: true,
};
export interface Decision {
  limits: Limits;
  products: string[] | null;
  quotaKey: string;
  revision: string;
}
export interface Grant {
  aud: "reign-connect-v1";
  namespace: string;
  hostId: string;
  deviceId: string;
  role: Role;
  scopes: string[];
  products: string[] | null;
  iat: number;
  exp: number;
  jti: string;
  relayControlUrl?: string;
}
export interface Frame {
  channel?: import("../../../sdk/qent/worker/packet").DirectChannel;
  idleSignal?: boolean;
  routePlan?: {
    grant: string;
    expires?: number;
    node?: unknown;
    alternates?: unknown[];
  };
  probe?: boolean;
  peer?: string;
  device?: string;
  kind: string;
  body?: string;
  grant?: string;
  allowRelay?: boolean;
  protocol?: number;
  error?: string;
}
export interface ServiceConfig {
  protocol: number;
  deployment: "self-hosted" | "saas";
  accountRequired: boolean;
  loginProviders: string[];
  publicStun: string[];
  selfStun: string[];
  tcpStun: string[];
  grantPublicKey: string;
  serviceId: string;
}
export interface AgentUsageRequest {
  identify?: boolean;
  manual?: boolean;
}
export interface AgentUsage {
  changed?: boolean;
  needsRead?: boolean;
  cooldown?: boolean;
  issue?: "unavailable" | "rateLimited" | "denied" | "unsupported";
  retryAt?: number;
  accountKey?: string;
  account?: string;
  plan?: string;
  observedAt: number;
  windows?: {
    name?: string;
    monthly?: boolean;
    minutes: number;
    usedPercent: number;
    resetsAt?: number;
  }[];
}
export interface Provider {
  usageRevision?: number;
  id: string;
  name: string;
  state: string;
  detail: string;
  installed: boolean;
  needsAuthorization?: boolean;
  authorizationState?:
    | "waiting"
    | "saving"
    | "expired"
    | "storageFailed"
    | "planFailed"
    | "networkFailed"
    | "loginFailed";
  enabled: boolean;
  running: boolean;
  controllable: boolean;
  capabilities: {
    usage?: boolean;
    sessionRename?: boolean;
    sessionFork?: boolean;
    sessionDetach?: boolean;
    sessionDelete?: boolean;
    [name: string]: boolean | number | string | undefined;
  };
  model?: string;
}
export type SessionWriteAccess = "writable" | "readOnly" | "unknown";
export interface Session {
  writeAccess?: SessionWriteAccess;
  id: string;
  providerId: string;
  title: string;
  preview: string;
  cwd: string;
  project?: { id?: string; name?: string; root?: string; roots?: string[] };
  /** Host-resolved execution checkout; repository excludes credentials and URL parameters. */
  gitInfo?: {
    repository?: string;
    remoteUrl?: string;
    branch?: string;
    commit?: string;
  };
  projectAssigned?: boolean;
  projectDir?: string;
  projectKey?: string;
  /** Unix milliseconds; 0 means the Agent did not supply a creation time. */
  createdAt: number;
  /** Unix milliseconds. */
  updatedAt: number;
  /** Latest user submission or successful reply completion, in Unix milliseconds. */
  recencyAt?: number;
  status: string;
  model?: string;
  activeTurnId?: string;
  sourceKind?: string;
}
export interface Attachment {
  source?: string;
  id: string;
  name: string;
  kind: string;
  mime: string;
  size: number;
  state: string;
  sha256?: string;
  thumbnail?: boolean;
  preview?: boolean;
}
export interface Item {
  fileChanges?: {
    path: string;
    from?: string;
    hunks?: string;
    added?: number;
    deleted?: number;
    unavailable?: boolean;
  }[];
  id: string;
  role: string;
  type: string;
  text: string;
  status?: string;
  timestampMs?: number;
  phase?: string;
  attachments?: Attachment[];
  activities?: {
    kind: string;
    title: string;
    detail?: string;
    status?: string;
  }[];
}
export interface Turn {
  id: string;
  status: string;
  items: Item[];
  /** Provider-recorded elapsed milliseconds. Omitted when unknown. */
  durationMs?: number;
  /** Same fixed conversation boundary as Session.recencyAt. */
  recencyAt?: number;
}
export interface RPCRequest {
  recentTurns?: number;
  historyItems?: number;
  turn?: string;
  id?: string;
  method: string;
  provider?: string;
  session?: string;
  [key: string]: unknown;
}
export function productFor(provider: string): string {
  return provider.startsWith("codex") ? "codex" : provider.split(/[.:/]/)[0];
}
export class APIError extends Error {
  constructor(
    public code: string,
    message: string,
    public status = 400,
    public details?: ObjectValue,
  ) {
    super(message);
    this.name = "APIError";
  }
}
export function validLimits(input: unknown): input is Limits {
  if (!input || typeof input !== "object") return false;
  const x = input as Limits;
  return (
    [x.maxHostDevices, x.maxAgentsPerDevice, x.maxConcurrentConnections].every(
      (v) => v === null || (Number.isSafeInteger(v) && v >= 0),
    ) && typeof x.allowRelay === "boolean"
  );
}

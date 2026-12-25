// Matches packet/channel.go. Products authorize the peer and the route before forwarding.
export const directChannels = ["QUIC", "TCP", "WebRTC"] as const;
export type DirectChannel = (typeof directChannels)[number];

export function validChannel(value: unknown): value is DirectChannel {
  return directChannels.some((channel) => channel === value);
}

export function canForward(signal: boolean, channel: unknown, kind: unknown) {
  if (signal) {
    return (
      (channel === undefined || validChannel(channel)) &&
      (kind === "hello" || kind === "signal")
    );
  }
  return channel === undefined && kind === "chunk";
}

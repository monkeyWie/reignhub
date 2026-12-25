package packet

// Channel identifies the isolated, encrypted signaling exchange for a direct
// transport. The unnamed channel belongs to the shared connection.
const (
	QUIC        = "QUIC"
	TCP         = "TCP"
	WebRTC      = "WebRTC"
	DataChannel = "qent.packet.v1"
)

func DirectChannels() []string { return []string{QUIC, TCP, WebRTC} }

func ValidChannel(name string) bool {
	return name == "" || name == QUIC || name == TCP || name == WebRTC
}

// CanForward keeps opaque application data off signaling sockets.
func CanForward(signal bool, channel, kind string) bool {
	if signal {
		return ValidChannel(channel) && (kind == "hello" || kind == "signal")
	}
	return channel == "" && kind == "chunk"
}

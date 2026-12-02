package control

const ConnectionAuthorizationExpired = "CONNECTION_AUTH_EXPIRED"

// An authenticated busy reply confirms reachability on an established route.
func PeerProbeError(err error) error {
	if ErrorCode(err) == "HOST_BUSY" {
		return nil
	}
	return err
}

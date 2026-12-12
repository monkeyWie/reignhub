package device

// Peer is the public device projection returned by the pairing service.
// The client never needs server persistence or credential hashes.
type Peer struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connectionId"`
	Name         string `json:"name"`
	Public       string `json:"public"`
}

// Pairing is the wire record used for approval, not the service database row.
type Pairing struct {
	ID       string `json:"id"`
	Host     string `json:"host"`
	Client   string `json:"client"`
	Name     string `json:"name"`
	Public   string `json:"public"`
	Envelope string `json:"envelope,omitempty"`
	Reply    string `json:"reply,omitempty"`
	State    string `json:"state"`
	Expires  int64  `json:"expires"`
}

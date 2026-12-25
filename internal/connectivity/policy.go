// Package connectivity contains the public/self-hosted STUN discovery policy.
// The signal welcome separately advertises optional native relay transport.
package connectivity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"strings"
)

const DefaultSTUNPort = "26331"

type Policy struct {
	Version        string   `json:"policyVersion"`
	Deployment     string   `json:"deployment"`
	ServiceID      string   `json:"serviceId"`
	GrantPublicKey string   `json:"grantPublicKey"`
	PublicSTUN     []string `json:"publicStun"`
	SelfSTUN       []string `json:"selfStun"`
	TCPSTUN        []string `json:"tcpStun,omitempty"` // host:port, TCP transport (not ICE URLs)
}

func (p Policy) Revision() string {
	data, _ := json.Marshal([][]string{p.PublicSTUN, p.SelfSTUN, p.TCPSTUN})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func DefaultPolicy() Policy {
	return Policy{PublicSTUN: []string{"stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302", "stun:stun.chat.bilibili.com:3478"}, SelfSTUN: []string{}}
}

func STUNURL(host, port string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "" || port == "" {
		return ""
	}
	return "stun:" + net.JoinHostPort(host, port)
}

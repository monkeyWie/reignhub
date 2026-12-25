package remote

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"

	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/pion/webrtc/v4"
)

type Pairing struct {
	Relay      string             `json:"relay"`
	Host       string             `json:"host"`
	Key        string             `json:"key"`
	RelayToken string             `json:"relayToken"`
	ICEServers []webrtc.ICEServer `json:"iceServers,omitempty"`
}

func (p Pairing) Code() string {
	b, _ := json.Marshal(p)
	return "agenthub1:" + base64.RawURLEncoding.EncodeToString(b)
}
func Parse(code string) (Pairing, error) {
	var p Pairing
	const prefix = "agenthub1:"
	if len(code) > 65536 {
		return p, errors.New("配对码过长")
	}
	if len(code) < len(prefix) || code[:len(prefix)] != prefix {
		return p, errors.New("无效配对码")
	}
	b, err := base64.RawURLEncoding.DecodeString(code[len(prefix):])
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return p, err
	}
	return p, p.Validate()
}
func (p Pairing) Validate() error {
	u, err := url.Parse(p.Relay)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" || u.User != nil {
		return errors.New("relay 必须为 ws:// 或 wss:// 地址")
	}
	if u.Scheme == "ws" && !device.CleartextAllowed(u.Hostname()) {
		return errors.New("relay 地址缺少主机名")
	}
	if len(p.Host) < 16 || len(p.Host) > 128 || p.RelayToken == "" {
		return errors.New("缺少主机 ID 或 relay 凭据")
	}
	key, err := hex.DecodeString(p.Key)
	if err != nil || len(key) != 32 {
		return errors.New("配对密钥必须为 256 位")
	}
	return nil
}

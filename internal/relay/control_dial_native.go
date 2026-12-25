//go:build !js

package relay

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

func (p *controlPool) dialControl(ctx context.Context, endpoint, pin string, signer ed25519.PrivateKey) (*websocket.Conn, error) {
	at, nonce := strconv.FormatInt(time.Now().Unix(), 10), ID()
	proof := strings.Join([]string{"reign-relay-control-v1", endpoint, pin, at, nonce}, "\n")
	headers := http.Header{}
	headers.Set("Authorization", "ReignNode "+strings.Join([]string{pin, at, nonce, b64.EncodeToString(ed25519.Sign(signer, []byte(proof)))}, "."))
	client := http.Client{}
	if p.http != nil {
		client = *p.http
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	conn, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: &client, HTTPHeader: headers})
	if err != nil && resp != nil {
		return nil, fmt.Errorf("HTTP %d: %w", resp.StatusCode, err)
	}
	return conn, err
}

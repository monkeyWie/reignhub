package device

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// AllowLANHTTP is retained for older build scripts. HTTP/WS are now supported
// for both IP and domain deployments; the user chooses HTTP or HTTPS explicitly.
var AllowLANHTTP = "false"

// Network permits controller candidate discovery to fall back to public STUN.
// Hosts use HostNetwork because their authorization identity is mandatory.
func Network(ctx context.Context, service string) connectivity.Policy {
	policy, err := fetchNetwork(ctx, service)
	if err != nil {
		connectivity.Note(ctx, "network-fallback", "network", "连接配置暂不可用，使用公共 STUN", "继续尝试直连与可用的服务中继", "warning")
		return connectivity.DefaultPolicy()
	}
	return policy
}

func fetchNetwork(ctx context.Context, service string) (connectivity.Policy, error) {
	ctx, cancel := context.WithTimeout(ctx, connectivity.StageTimeout)
	defer cancel()
	var policy connectivity.Policy
	err := Post(ctx, service, "", "/p2p/v2/config", map[string]any{}, &policy)
	return policy, err
}

// HostNetwork never substitutes an empty trust identity after discovery fails.
func HostNetwork(ctx context.Context, service string) (connectivity.Policy, error) {
	policy, err := fetchNetwork(ctx, service)
	if err != nil {
		return policy, fmt.Errorf("获取服务授权配置失败: %w", err)
	}
	key, err := base64.RawURLEncoding.DecodeString(policy.GrantPublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return policy, fmt.Errorf("服务未提供有效的授权公钥")
	}
	if strings.TrimSpace(policy.ServiceID) == "" {
		return policy, fmt.Errorf("服务未提供有效的服务标识")
	}
	return policy, nil
}

func CleartextAllowed(host string) bool {
	return host != ""
}

func ServiceURL(raw string) (string, error) {
	u, e := url.Parse(strings.TrimRight(raw, "/"))
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("无效服务地址")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && CleartextAllowed(u.Hostname())) {
		return "", fmt.Errorf("服务地址必须使用 HTTP 或 HTTPS")
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("服务地址不能包含路径")
	}
	return strings.TrimRight(u.String(), "/"), nil
}
func Post(ctx context.Context, service, token, path string, in, out any) error {
	base, e := ServiceURL(service)
	if e != nil {
		return e
	}
	b, e := json.Marshal(in)
	if e != nil {
		return e
	}
	r, e := http.NewRequestWithContext(ctx, "POST", base+path, bytes.NewReader(b))
	if e != nil {
		return e
	}
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := connectivity.ConnectionHTTPClient.Do(r)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
		var detail struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &detail) == nil && detail.Message != "" {
			return &HTTPError{StatusCode: resp.StatusCode, Detail: detail.Message}
		}
		return &HTTPError{StatusCode: resp.StatusCode, Detail: strings.TrimSpace(string(b))}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out)
}
func Register(ctx context.Context, service string, i Identity, host bool) (Identity, error) {
	var r struct{ ID, ConnectionID, Token string }
	e := Post(ctx, service, "", "/p2p/v2/devices/register", map[string]any{"name": i.Name, "public": i.Public, "isHost": host}, &r)
	ReportService(ctx, e)
	if e != nil {
		return i, e
	}
	i.ID = r.ID
	i.ConnectionID = r.ConnectionID
	i.Token = r.Token
	i.Service = service
	return i, nil
}

// HTTPError allows optional extensions to distinguish unsupported endpoints
// from authentication or network failures without parsing error strings.
type HTTPError struct {
	StatusCode int
	Detail     string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Detail) }

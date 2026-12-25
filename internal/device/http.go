package device

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/internal/connectivity"
)

// Network leaves discovery endpoints under the service operator's control.
func Network(ctx context.Context, service string) (connectivity.Policy, error) {
	ctx, cancel := context.WithTimeout(ctx, qroute.StageTimeout)
	defer cancel()
	var policy connectivity.Policy
	err := Post(ctx, service, "", "/p2p/v1/config", map[string]any{}, &policy)
	return policy, err
}

// HostNetwork never substitutes an empty trust identity after discovery fails.
func HostNetwork(ctx context.Context, service string) (connectivity.Policy, error) {
	policy, err := Network(ctx, service)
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
	return post(ctx, connectivity.ConnectionHTTPClient, service, token, path, in, out)
}

func post(ctx context.Context, client *http.Client, service, token, path string, in, out any) error {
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
	resp, e := client.Do(r)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
		var detail struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &detail) == nil && (detail.Message != "" || detail.Code != "") {
			return &HTTPError{StatusCode: resp.StatusCode, Code: detail.Code, Detail: detail.Message}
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
	e := Post(ctx, service, "", "/p2p/v1/devices/register", map[string]any{"name": i.Name, "public": i.Public, "isHost": host}, &r)
	ReportService(ctx, e)
	if e != nil {
		return i, e
	}
	if r.ID == "" || r.ConnectionID == "" || r.Token == "" {
		return i, errors.New("设备登记响应不完整")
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
	Code       string
	Detail     string
}

func RegistrationRejected(err error) bool {
	var response *HTTPError
	return errors.As(err, &response) && response.StatusCode == http.StatusUnauthorized && response.Code == "DEVICE_REQUIRED"
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Detail) }

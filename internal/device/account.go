package device

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	qroute "github.com/monkeyWie/qent/route"
)

// AccountKey binds the two device keys to one server-confirmed account link.
// Removing and recreating a link produces a new key, even for the same devices.
func AccountKey(private, public, binding string) (string, error) {
	if b, err := hex.DecodeString(binding); err != nil || len(b) != 16 {
		return "", errors.New("无效的账号设备关联")
	}
	key, err := sharedKey(private, public, "reignhub/account/link/"+binding)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(key), nil
}

func WaitAccountHost(ctx context.Context, service, token, binding string) error {
	return directory.waitAccountHost(ctx, service, token, binding)
}

func (pool *resolver) waitAccountHost(ctx context.Context, service, token, binding string) error {
	const timeout = 15 * time.Second
	qroute.Report(ctx, "account-ready", "正在等待被控设备确认账号授权", timeout)
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for delay := 500 * time.Millisecond; ; delay = min(2*delay, 2*time.Second) {
		var r struct{ Ready bool }
		client := pool.acquire()
		if err := post(wait, client, service, token, "/api/account/access/ready", map[string]string{"binding": binding}, &r); err != nil {
			if ctx.Err() == nil && errors.Is(wait.Err(), context.DeadlineExceeded) {
				pool.retire(client)
			}
			return fmt.Errorf("查询账号授权状态失败: %w", err)
		}
		if r.Ready {
			return nil
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("等待被控设备确认账号授权超时: %w", wait.Err())
		case <-time.After(delay):
		}
	}
}

// AccountRequest carries the inputs for a single authenticated account operation.
type AccountRequest struct {
	Email           string `json:"email,omitempty"`
	OTP             string `json:"otp,omitempty"`
	Password        string `json:"password,omitempty"`
	Provider        string `json:"provider,omitempty"`
	ID              string `json:"id,omitempty"`
	ControllerToken string `json:"controllerToken,omitempty"`
}

func AccountAction(ctx context.Context, service, token, action string, params AccountRequest) (map[string]any, error) {
	if action == "watch" {
		return nil, watchAccount(ctx, service, token)
	}
	paths := map[string]string{
		"send": "/api/account/device-email/send", "verify": "/api/account/device-email/verify",
		"password": "/api/account/device-email/password", "start": "/api/account/device-login/start",
		"poll": "/api/account/device-login/poll", "status": "/api/account/device-snapshot",
		"logout": "/api/account/device-logout",
	}
	path, ok := paths[action]
	if !ok {
		return nil, fmt.Errorf("无效账号操作")
	}
	var out map[string]any
	err := Post(ctx, service, token, path, params, &out)
	if err == nil && action == "status" {
		if _, ok := out["linked"].(bool); !ok {
			return nil, errors.New("无效的账号状态")
		}
		if _, ok := out["devices"].([]any); !ok {
			return nil, errors.New("无效的账号设备目录")
		}
	}
	return out, err
}

// AccountDirectory projects service identities onto the controller's local environment
// routes. Resolving a route neither pairs the peer nor creates a saved transport.
func AccountDirectory(ctx context.Context, directory map[string]any, service, self string, route func(context.Context, string) (string, error)) (map[string]any, error) {
	origin, err := ServiceURL(service)
	if err != nil {
		return nil, err
	}
	entries, ok := directory["devices"].([]any)
	if !ok {
		return nil, fmt.Errorf("无效的账号设备目录")
	}
	devices := make([]map[string]any, 0, len(entries))
	for _, raw := range entries {
		d, _ := raw.(map[string]any)
		host, _ := d["id"].(string)
		code, _ := d["connectionId"].(string)
		public, _ := d["public"].(string)
		if host == self || host == "" || code == "" || public == "" {
			continue
		}
		id, err := route(ctx, origin+"|"+host)
		if err != nil {
			return nil, err
		}
		devices = append(devices, map[string]any{"id": id, "host": host, "service": origin, "connectionId": code, "public": public, "name": d["name"]})
	}
	directory["devices"], directory["service"] = devices, origin
	delete(directory, "self")
	return directory, nil
}

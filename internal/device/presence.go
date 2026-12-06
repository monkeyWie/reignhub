package device

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/connectivity"
)

type PresenceTarget struct {
	ID, Service, Host, Token string
}

type DeviceStatus struct {
	ID               string `json:"id"`
	Host             string `json:"host"`
	Name             string `json:"name,omitempty"`
	ServiceState     string `json:"serviceState,omitempty"`
	ServiceCheckedAt int64  `json:"serviceCheckedAt,omitempty"`
	Online           *bool  `json:"online"`
	CheckedAt        int64  `json:"checkedAt,omitempty"`
}

// directoryState distinguishes an unreachable service from a server response.
func directoryState(err error) string {
	var response *HTTPError
	var network *url.Error
	switch {
	case err == nil:
		return "reachable"
	case errors.Is(err, context.Canceled):
		return ""
	case errors.As(err, &response):
		switch response.StatusCode {
		case 401, 403:
			return "denied"
		case 404:
			return "reachable"
		}
		return "error"
	case errors.As(err, &network), errors.Is(err, context.DeadlineExceeded):
		return "unreachable"
	default:
		return "error"
	}
}

// ReportService observes a completed HTTP exchange during connection setup.
func ReportService(ctx context.Context, err error) {
	if state := directoryState(err); state != "" {
		connectivity.Note(ctx, "directory", "directory", "中控服务响应", state, "info")
	}
}

// ReportLookup uses only the result of an actual lookup, never cached presence.
func ReportLookup(ctx context.Context, err error, online bool) {
	ReportService(ctx, err)
	if err == nil {
		status := "offline"
		if online {
			status = "online"
		}
		connectivity.Note(ctx, "directory-device", "directory-device", "设备在线状态", status, "info")
	}
}

// Presence queries the directory only. It never opens a control connection or
// renews pairing. Failed/unauthorized lookups remain unknown, never offline.
func Presence(ctx context.Context, targets []PresenceTarget) []DeviceStatus {
	out := make([]DeviceStatus, len(targets))
	groups := map[string][]int{}
	for i, t := range targets {
		out[i] = DeviceStatus{ID: t.ID, Host: t.Host}
		if t.Token != "" && t.Host != "" {
			groups[t.Service] = append(groups[t.Service], i)
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for service, indices := range groups {
		for start := 0; start < len(indices); start += 50 {
			batch := indices[start:min(start+50, len(indices))]
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case slots <- struct{}{}:
					defer func() { <-slots }()
				case <-ctx.Done():
					return
				}
				hosts := make([]string, len(batch))
				for i, index := range batch {
					hosts[i] = targets[index].Host
				}
				var result struct {
					Devices []DeviceStatus `json:"devices"`
				}
				call, cancel := context.WithTimeout(ctx, connectivity.StageTimeout)
				defer cancel()
				err := Post(call, service, targets[batch[0]].Token, "/p2p/v3/devices/status", map[string]any{"hosts": hosts}, &result)
				serviceState := directoryState(err)
				checked := time.Now().UnixMilli()
				byHost := map[string]DeviceStatus{}
				for _, status := range result.Devices {
					byHost[status.Host] = status
				}
				for _, index := range batch {
					if status, ok := byHost[targets[index].Host]; err == nil && ok {
						status.ID = targets[index].ID
						out[index] = status
					}
					out[index].ServiceState = serviceState
					out[index].ServiceCheckedAt = checked
				}
			}()
		}
	}
	wg.Wait()
	return out
}

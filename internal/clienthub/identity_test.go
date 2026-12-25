package clienthub

import (
	"context"
	"encoding/json"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/deviceservice"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestControllerRenameKeepsPairingIdentity(t *testing.T) {
	svc, err := deviceservice.New(filepath.Join(t.TempDir(), "devices.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(svc)
	defer server.Close()
	hub, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	ctx := context.Background()
	first, err := hub.identity(ctx, server.URL, "RAS")
	if err != nil {
		t.Fatal(err)
	}
	info := device.ClientInfo{Name: "Pixel 9", Platform: "android", Kind: "native", Model: "Pixel 9"}
	ctx = device.WithClientInfo(ctx, info)
	named, err := hub.identity(ctx, server.URL, "outdated name")
	if err != nil {
		t.Fatal(err)
	}
	if named.Info != info || named.Name != "Pixel 9" || named.ID != first.ID || named.Public != first.Public || named.Token != first.Token {
		t.Fatal("rename replaced identity or was not persisted")
	}
	again, err := hub.identity(context.Background(), server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Name != "Pixel 9" || again.Info != info {
		t.Fatal("background reconnect overwrote the resolved name")
	}
}

func TestAccountRegistrationRecovery(t *testing.T) {
	for _, companion := range []bool{false, true} {
		t.Run(map[bool]string{true: "desktop", false: "mobile"}[companion], func(t *testing.T) {
			var registrations, passwords atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/p2p/v1/devices/register":
					registrations.Add(1)
					json.NewEncoder(w).Encode(map[string]string{"id": "new", "token": "current", "connectionId": "123456"})
				case "/api/account/device-snapshot":
					if r.Header.Get("Authorization") != "Bearer current" {
						w.WriteHeader(401)
						_, _ = w.Write([]byte(`{"code":"DEVICE_REQUIRED","message":"rejected"}`))
						return
					}
					_, _ = w.Write([]byte(`{"linked":false,"devices":[]}`))
				case "/api/account/device-email/password":
					passwords.Add(1)
					w.WriteHeader(401)
					_, _ = w.Write([]byte(`{"code":"INVALID_CREDENTIALS","message":"denied"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			h, err := New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			stale, err := device.NewIdentity("desktop")
			if err != nil {
				t.Fatal(err)
			}
			stale.Token, stale.Service = "expired", srv.URL
			if err = h.DB.SaveIdentity(srv.URL, "controller", stale); err != nil {
				t.Fatal(err)
			}
			if companion {
				if token, err := h.ControllerCredential(t.Context(), srv.URL, "desktop"); err != nil || token != "current" {
					t.Fatal("companion registration failed", err)
				}
			}
			if _, err = h.Account(t.Context(), srv.URL, "desktop", "status", device.AccountRequest{}); err != nil {
				t.Fatal(err)
			}
			if _, err = h.Account(t.Context(), srv.URL, "desktop", "password", device.AccountRequest{}); err == nil {
				t.Fatal("accepted invalid password")
			}
			saved, err := h.identity(t.Context(), srv.URL, "desktop")
			if err != nil || saved.Token != "current" || saved.Private != stale.Private || registrations.Load() != 1 || passwords.Load() != 1 {
				t.Fatal("lost identity or repeated request", err)
			}
		})
	}
}

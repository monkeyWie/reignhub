package host_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/deviceservice"
	"github.com/monkeyWie/reignhub/internal/host"
	"github.com/monkeyWie/reignhub/internal/remote"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

func TestHostRegistrationAfterServiceReset(t *testing.T) {
	for _, trigger := range []string{"directory", "send"} {
		t.Run(trigger, func(t *testing.T) {
			svc, err := deviceservice.New(filepath.Join(t.TempDir(), "fresh.db"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			var registrations, deliveries atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/p2p/v1/devices/register":
					registrations.Add(1)
				case "/p2p/v1/host/directory":
					if trigger == "send" && r.Header.Get("Authorization") == "Bearer stale" {
						_, _ = w.Write([]byte("{}"))
						return
					}
				case "/api/account/device-email/send":
					if r.Header.Get("Authorization") == "Bearer stale" {
						w.WriteHeader(401)
						_, _ = w.Write([]byte(`{"code":"DEVICE_REQUIRED","message":"expired"}`))
						return
					}
					deliveries.Add(1)
					_, _ = w.Write([]byte(`{"sent":true}`))
					return
				}
				svc.ServeHTTP(w, r)
			}))
			defer server.Close()
			cfg, err := config.Load(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cfg.ServiceURL = server.URL
			db, err := appdb.Open(appdb.Path(cfg.DataDir))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			old, err := device.NewIdentity("fixture")
			if err != nil {
				t.Fatal(err)
			}
			old.Service, old.Token, old.ID = server.URL, "stale", "11111111111111111111111111111111"
			if err = db.SaveIdentity(server.URL, "host", map[string]any{"identity": old, "policy": map[string]any{"serviceId": "old", "grantPublicKey": "obsolete", "deployment": "saas"}}); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(`INSERT INTO host_grants VALUES(?, 'previous', CAST('{"client":"previous","name":"prior"}' AS BLOB))`, server.URL); err != nil {
				t.Fatal(err)
			}
			m := host.New(cfg, &control.Dispatcher{}, func(config.Config) remote.Options { return remote.Options{} })
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			done := make(chan struct{})
			go func() { defer close(done); m.Run(ctx) }()
			defer func() { cancel(); <-done }()
			info := func() map[string]any { return invoke(t, m, "host.info", nil).(map[string]any) }
			if trigger == "send" {
				eventually(t, func() bool { return info()["deviceId"] == old.ID })
				if _, err = m.Local(ctx, control.Request{Method: "host.account.send"}); err != nil {
					t.Fatal(err)
				}
				if deliveries.Load() != 1 {
					t.Fatal("unexpected delivery count", deliveries.Load())
				}
			}
			eventually(t, func() bool { return m.Network().State == "connected" && info()["deviceId"] != old.ID })
			if registrations.Load() != 1 || info()["public"] != old.Public {
				t.Fatal("registration duplicated or key changed")
			}
			var retired string
			if err = db.QueryRow(`SELECT json_extract(CAST(value AS TEXT),'$.retiredHost') FROM host_grants WHERE service=? AND client='previous'`, server.URL).Scan(&retired); err != nil || retired != old.ID || len(info()["grants"].([]map[string]any)) != 0 {
				t.Fatal("previous host authorization not isolated", err)
			}
			var current struct {
				Identity device.Identity
				Policy   struct{ GrantPublicKey string }
			}
			if err = db.LoadIdentity(server.URL, "host", &current); err != nil || current.Identity.ID != info()["deviceId"] || current.Policy.GrantPublicKey == "" || current.Policy.GrantPublicKey == "obsolete" {
				t.Fatal("new identity and service key not persisted", err)
			}
		})
	}
}

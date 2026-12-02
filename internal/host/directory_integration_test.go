package host_test

import (
	"context"
	"net"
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
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/remote"
)

func TestDirectoryIdleRetryAndReconnect(t *testing.T) {
	service, err := deviceservice.New(filepath.Join(t.TempDir(), "registry.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	var presence, pending atomic.Int32
	var failNext, blockSignal atomic.Bool
	type connectionKey struct{}
	signals := make(chan net.Conn, 4)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/p2p/signal":
			if blockSignal.Load() {
				http.Error(w, "offline", 503)
				return
			}
			signals <- r.Context().Value(connectionKey{}).(net.Conn)
		case "/p2p/devices/presence":
			presence.Add(1)
		case "/p2p/pairings/pending":
			pending.Add(1)
			if failNext.Swap(false) {
				http.Error(w, "fixture", 503)
				return
			}
		}
		service.ServeHTTP(w, r)
	}))
	server.Config.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
		return context.WithValue(ctx, connectionKey{}, conn)
	}
	server.Start()
	defer server.Close()
	cfg, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.ServiceURL = server.URL
	manager := host.New(cfg, &control.Dispatcher{}, func(config.Config) remote.Options { return remote.Options{} })
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); manager.Run(ctx) }()
	defer func() { cancel(); <-done }()
	eventually(t, func() bool {
		return manager.Network().State == "connected" && presence.Load() > 0 && pending.Load() > 0
	})
	info := invoke(t, manager, "host.info", nil).(map[string]any)
	controller, err := device.NewIdentity("Test controller")
	if err != nil {
		t.Fatal(err)
	}
	controller, err = device.Register(ctx, server.URL, controller, false)
	if err != nil {
		t.Fatal(err)
	}
	// A rename gives us a committed snapshot after the startup and welcome reads.
	invoke(t, manager, "host.configure", map[string]string{"serviceUrl": server.URL, "name": "New host name"})
	eventually(t, func() bool {
		var host deviceservice.Device
		return service.DB.First(&host, "id = ?", info["deviceId"]).Error == nil && host.Name == "New host name"
	})
	holds := func() int {
		return len(invoke(t, manager, "host.info", nil).(map[string]any)["pending"].([]map[string]any))
	}
	p, q := presence.Load(), pending.Load()
	time.Sleep(4200 * time.Millisecond)
	if presence.Load() != p || pending.Load() != q {
		t.Fatalf("idle HTTP requests: presence +%d, pending +%d", presence.Load()-p, pending.Load()-q)
	}
	request := func() {
		id := relay.ID()
		envelope, err := device.Seal(controller.Private, info["public"].(string), "reignhub/pair/request/"+id, host.Intent{})
		if err != nil {
			t.Fatal(err)
		}
		if err = device.Post(ctx, server.URL, controller.Token, "/p2p/pairings/request", map[string]any{"host": info["deviceId"], "id": id, "envelope": envelope}, nil); err != nil {
			t.Fatal(err)
		}
	}
	failNext.Store(true)
	request()
	eventually(t, func() bool { return holds() == 1 })
	// Wait for the disconnect reconciliation before creating an offline request.
	blockSignal.Store(true)
	before := pending.Load()
	(<-signals).Close()
	eventually(t, func() bool { return pending.Load() > before && manager.Network().State != "connected" })
	request()
	blockSignal.Store(false)
	eventually(t, func() bool { return manager.Network().State == "connected" && holds() == 2 })
}

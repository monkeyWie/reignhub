//go:build !js

package hubui

import (
	"context"
	"encoding/json"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/bridge"
	"github.com/nsgo-dev/nsgo/core"
)

type nativeAPI struct{ dir, uiPath string }

func platformAPI(cx *core.Scope) API {
	initializeTerminalHost()
	dir := filepath.Join(cx.DataDir(), "agenthub")
	if custom := os.Getenv("AGENTHUB_NSGO_DATA_DIR"); custom != "" {
		dir = custom
	}
	uiPath := ""
	if exe, err := os.Executable(); err == nil && runtime.GOOS == "darwin" {
		uiPath = filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	}
	return &nativeAPI{dir: dir, uiPath: uiPath}
}
func (*nativeAPI) CanHost() bool               { return runtime.GOOS != "ios" && runtime.GOOS != "android" }
func (*nativeAPI) Close()                      { bridge.Shutdown() }
func (*nativeAPI) PrepareDelegationQuit() bool { return bridge.PrepareDelegationQuit() }
func (n *nativeAPI) Call(ctx context.Context, method string, params Object, target string, request Object) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(Object{"method": method, "dataDir": n.dir, "hostDir": n.dir, "uiPath": n.uiPath, "params": params, "target": target, "request": request})
	if err != nil {
		return nil, err
	}
	var answer struct {
		Result any    `json:"result"`
		Error  string `json:"error"`
		Code   string `json:"code"`
	}
	if err = json.Unmarshal([]byte(bridge.CallContext(ctx, string(b))), &answer); err != nil {
		return nil, err
	}
	if answer.Error != "" {
		return nil, &control.ResponseError{Code: answer.Code, Message: answer.Error}
	}
	return answer.Result, ctx.Err()
}
func serviceOrigin() string {
	if service := strings.TrimSpace(os.Getenv("AGENTHUB_SERVER_URL")); service != "" {
		return strings.TrimRight(service, "/")
	}
	return DefaultService
}
func demoRequested() bool { return os.Getenv("AGENTHUB_NSGO_DEMO") == "1" }
func isWeb() bool         { return false }

func platformDeviceName() string {
	l := locales.Current()
	if runtime.GOOS == "ios" {
		return "iPhone / iPad"
	}
	if runtime.GOOS == "android" {
		return l.AndroidDevice()
	}
	if name, err := os.Hostname(); err == nil && strings.TrimSpace(name) != "" {
		return name
	}
	return l.OsDevice(runtime.GOOS)
}
func platformClientInfo() device.ClientInfo {
	return device.ClientInfo{Name: platformDeviceName(), Platform: runtime.GOOS, Kind: "native"}.Normalize()
}
func resolveClientInfo(cx *core.Scope, done func(device.ClientInfo)) {
	info := platformClientInfo()
	if runtime.GOOS == "darwin" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "ComputerName").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
				info.Name = strings.TrimSpace(string(out))
			}
			cx.Post(func() { done(info.Normalize()) })
		}()
		return
	}
	if runtime.GOOS != "android" && runtime.GOOS != "ios" {
		done(info)
		return
	}
	cx.CallHost("ras.device", nil, func(v any, err error) {
		if err == nil {
			if name := strings.TrimSpace(str(object(v), "name")); name != "" {
				info.Name = name
			}
			info.Model = str(object(v), "model")
			if runtime.GOOS == "ios" {
				info.Name = appleDeviceName(info.Name, info.Model)
			}
		}
		done(info.Normalize())
	})
}

func (n *nativeAPI) ApplyHistory(ctx context.Context, k persistence.Session, p persistence.HistoryPatch) error {
	db, err := appdb.Open(appdb.Path(n.dir))
	if err != nil {
		return err
	}
	defer db.Close()
	return db.ApplyHistory(ctx, k, p)
}
func (n *nativeAPI) ReadPage(ctx context.Context, k persistence.Session, q persistence.PageQuery) (persistence.HistoryPage, error) {
	db, err := appdb.Open(appdb.Path(n.dir))
	if err != nil {
		return persistence.HistoryPage{}, err
	}
	defer db.Close()
	return db.ReadPage(ctx, k, q)
}

func (n *nativeAPI) Navigation(ctx context.Context, k persistence.Session) ([]persistence.Landmark, error) {
	db, err := appdb.Open(appdb.Path(n.dir))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return db.Navigation(ctx, k)
}

func (n *nativeAPI) IndexPrompts(ctx context.Context, k persistence.Session, ids []string) error {
	db, err := appdb.Open(appdb.Path(n.dir))
	if err != nil {
		return err
	}
	defer db.Close()
	return db.IndexPrompts(ctx, k, ids)
}

func (n *nativeAPI) SearchPrompts(ctx context.Context, q persistence.PromptQuery) ([]persistence.PromptHit, error) {
	db, err := appdb.Open(appdb.Path(n.dir))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return db.SearchPrompts(ctx, q)
}

func (n *nativeAPI) GalleryShortcuts(ctx context.Context) (appdb.GalleryShortcut, error) {
	db, err := appdb.Open(appdb.Path(n.dir))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return db.GalleryShortcuts(ctx)
}

func (n *nativeAPI) RememberGalleryShortcut(ctx context.Context, key appdb.GalleryShortcut) error {
	db, err := appdb.Open(appdb.Path(n.dir))
	if err != nil {
		return err
	}
	defer db.Close()
	return db.RememberGalleryShortcut(ctx, key)
}

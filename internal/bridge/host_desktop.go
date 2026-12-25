//go:build !android && !ios

package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/monkeyWie/reignhub/internal/app"
	"github.com/monkeyWie/reignhub/internal/clienthub"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

var hostMu sync.Mutex
var hosts = map[string]*app.Embedded{}
var shuttingDown bool
var terminalFactory terminal.Factory

// CanHost reports whether this platform embeds a local desktop host.
func CanHost() bool { return true }

// SetTerminalFactory supplies the desktop engine before the first host starts.
func SetTerminalFactory(factory terminal.Factory) {
	hostMu.Lock()
	defer hostMu.Unlock()
	terminalFactory = factory
}

func embeddedHost(dir, uiPath string) (*app.Embedded, error) {
	hostMu.Lock()
	defer hostMu.Unlock()
	if shuttingDown {
		return nil, fmt.Errorf("RAS 已退出")
	}
	if h := hosts[dir]; h != nil {
		return h, nil
	}
	c, err := config.Load(dir)
	if err != nil {
		return nil, err
	}
	if uiPath != "" && runtime.GOOS == "darwin" {
		c.UIPath = filepath.Clean(uiPath)
		if err := c.Save(); err != nil {
			return nil, err
		}
	}
	// The lifetime belongs to the application, never to a short-lived UI call.
	h, err := app.StartEmbedded(context.Background(), c, terminalFactory)
	if err != nil {
		return nil, err
	}
	hosts[dir] = h
	return h, nil
}

func shutdownHost() {
	closeCLI()
}

func shutdownHostLocked() {
	hostMu.Lock()
	shuttingDown = true
	for _, h := range hosts {
		_ = h.Close()
	}
	hosts = map[string]*app.Embedded{}
	hostMu.Unlock()
}

func callHostMethod(ctx context.Context, h *clienthub.Hub, in bridgeRequest, p bridgeParams) (any, error) {
	switch in.Method {
	case "host.delegation.profiles", "host.delegation.profile.save", "host.delegation.profile.delete":
		return manageProfiles(ctx, h, in.Method, in.Params)
	case "host.delegation.enabled":
		var params struct{ Enabled *bool }
		if json.Unmarshal(in.Params, &params) != nil || params.Enabled == nil {
			return nil, fmt.Errorf("缺少连接设置的开关状态")
		}
		return nil, configureCLI(h, in.DataDir, params.Enabled)
	case control.AgentActivityWatch:
		return watchActivity(ctx, h, p.ID)
	case "client.call":
		return localComposerTargets(ctx, h)
	}
	if !strings.HasPrefix(in.Method, "host.") && in.Method != "providers" {
		return nil, fmt.Errorf("unknown bridge method")
	}
	dir := in.HostDir
	if dir == "" {
		dir = config.DefaultDir()
	}
	embedded, err := embeddedHost(dir, in.UIPath)
	if err != nil {
		return nil, err
	}
	// The controller sees the local runtime as an ordinary environment.
	// Attaching it needs neither a service identity nor a network connection.
	name := "本机"
	if c, err := config.Load(dir); err == nil && c.DeviceName != "" {
		name = c.DeviceName
	}
	h.SetLocal(embedded, name)
	var out any
	var e error
	if in.Method == "host.bootstrap" {
		_ = configureCLI(h, in.DataDir, nil) // A local delegation issue must not prevent host startup.
		cliMu.Lock()
		server := cliServers[h]
		cliMu.Unlock()
		if server != nil {
			embedded.Directory.SetRunningParents(server.RunningParents)
		}
		out = map[string]any{"ready": true, "pid": os.Getpid(), "transport": "embedded"}
	} else {
		r := in.Request
		r.Method = in.Method
		r.Params = in.Params
		if in.Method == "host.account.verify" || in.Method == "host.account.password" || in.Method == "host.account.start" {
			var info struct {
				ServiceURL string `json:"serviceUrl"`
			}
			if err := embedded.Call(ctx, control.Request{Method: "host.info"}, &info); err != nil {
				return nil, err
			}
			token, err := h.ControllerCredential(ctx, info.ServiceURL, p.Name)
			if err != nil {
				return nil, err
			}
			r.Params, _ = json.Marshal(map[string]string{"controllerToken": token, "serviceUrl": info.ServiceURL, "email": p.Email, "otp": p.OTP, "password": p.Password, "provider": p.Provider})
		}
		e = embedded.Call(ctx, r, &out)
	}
	if in.Method == "host.info" {
		if info, _ := out.(map[string]any); info != nil {
			cliMu.Lock()
			info["delegationEnabled"] = swarmEnabled[h]
			info["delegationIssue"] = cliIssues[h]
			cliMu.Unlock()
		}
	}
	return out, e
}

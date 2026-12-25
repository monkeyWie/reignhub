//go:build android || ios

package bridge

import (
	"context"
	"errors"
	"strings"

	"github.com/monkeyWie/reignhub/internal/clienthub"
	"github.com/monkeyWie/reignhub/internal/control"
)

// CanHost reports whether this platform embeds a local desktop host.
func CanHost() bool { return false }

// PrepareDelegationQuit always permits quitting on mobile controller-only builds.
func PrepareDelegationQuit() bool { return true }

func shutdownHost() {}

func shutdownHostLocked() {}

func callHostMethod(_ context.Context, _ *clienthub.Hub, in bridgeRequest, _ bridgeParams) (any, error) {
	switch in.Method {
	case "host.delegation.profiles", "host.delegation.profile.save", "host.delegation.profile.delete":
		return nil, errors.New("请在运行 Agent 协同的电脑上管理预设")
	case control.AgentActivityWatch:
		return nil, errors.New("本机 Agent 连接不可用")
	case "client.call":
		return nil, errors.New("请检查 Agent 协同与设备互联设置")
	}
	if strings.HasPrefix(in.Method, "host.") || in.Method == "providers" {
		return nil, errors.New("移动端只提供远控功能")
	}
	return nil, errors.New("unknown bridge method")
}

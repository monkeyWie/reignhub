//go:build (darwin && !ios) || windows || (linux && !android)

package hubui

import (
	"sync"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/clients/nsgo/terminalengine"
	"github.com/monkeyWie/reignhub/internal/bridge"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

var terminalHostOnce sync.Once

func initializeTerminalHost() {
	terminalHostOnce.Do(func() { bridge.SetTerminalFactory(terminalengine.New) })
}

func (s *State) remoteAccessSettings(cx *core.Scope) core.Node {
	l := locales.For(cx)

	return core.Group{
		sectionDivider(cx), settingsGroupTitle(cx, l.RemoteAccess()),
		s.hostSettingSwitch(cx, "direct-enabled", "deviceLinkEnabled", "host.deviceLink.enabled", l.DirectControl(), l.DirectControlHint(), lucide.Monitor),
		s.hostSettingSwitch(cx, "remote-terminal-enabled", "remoteTerminalEnabled", "host.terminal.enabled", l.RemoteTerminal(), l.RemoteTerminalHint(), lucide.Terminal),
		s.hostSettingSwitch(cx, "remote-preview-enabled", "remotePreviewEnabled", "host.preview.enabled", l.AutoForwardPorts(), l.AutoForwardHint(), lucide.Globe),
	}
}

package main

import (
	"os"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui"
	"github.com/monkeyWie/reignhub/clients/nsgo/nativecap"
	"github.com/monkeyWie/reignhub/internal/agentcli"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		os.Exit(agentcli.Run(os.Args[2:], os.Stdin, os.Stdout))
	}
	// App mode gives every desktop a managed window that can hide to the
	// tray. Phones and browsers still use the same single main view.
	nsgo.Run(func(app *core.Scope) {
		nativecap.ConfigureTextEditing()
		nsgo.SetMainView(app, hubui.Root)
	}, append([]nsgo.Option{nsgo.WindowSize(1320, 880)}, nativecap.Options()...)...)
}

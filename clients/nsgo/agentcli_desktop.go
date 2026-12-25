//go:build !android && !ios && !js

package main

import (
	"os"

	"github.com/monkeyWie/reignhub/internal/agentcli"
)

func maybeRunAgentCLI() {
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		os.Exit(agentcli.Run(os.Args[2:], os.Stdin, os.Stdout))
	}
}

//go:build !unix

package terminal

import (
	"os/exec"

	"github.com/monkeyWie/reignhub/internal/system"
)

func prepareCommand(cmd *exec.Cmd) { system.HideConsole(cmd) }

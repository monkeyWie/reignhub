package codex

import (
	"os/exec"

	"github.com/monkeyWie/reignhub/internal/system"
	"golang.org/x/sys/windows"
)

func startDetachedRuntime(cmd *exec.Cmd) error {
	system.HideConsole(cmd)
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
	return cmd.Start()
}

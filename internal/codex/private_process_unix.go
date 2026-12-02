//go:build unix

package codex

import (
	"os/exec"
	"syscall"
)

func startDetachedRuntime(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

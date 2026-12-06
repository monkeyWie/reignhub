//go:build unix

package agents

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

func isolateProcess(cmd *exec.Cmd) {
	// Only subprocesses created by this adapter enter this group. A shutdown must
	// never signal a user's independently running terminal or desktop Agent.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func validateExecutable(string) error { return nil }

func agentInstallDirs() []string {
	return append(userAgentBinDirs(), "/opt/homebrew/bin", "/usr/local/bin")
}

// Desktop launchers may inherit only system paths. Give scripts and their
// interpreters the same fallback directories used to discover the Agent.
func agentEnvironment() []string {
	dirs := slices.Clone(loginShellDirs())
	for _, dir := range append(filepath.SplitList(os.Getenv("PATH")), agentInstallDirs()...) {
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return append(os.Environ(), "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}

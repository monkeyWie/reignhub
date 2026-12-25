//go:build ignore

// Cross-platform -toolexec wrapper used by scripts/build.sh on Windows where
// Go cannot execute POSIX shell scripts directly.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	tool := os.Args[1]
	args := os.Args[2:]
	base := strings.ToLower(filepath.Base(tool))
	if base == "link" || base == "link.exe" {
		var extra []string
		if os.Getenv("GOOS") == "android" {
			extra = append(extra, "-checklinkname=0")
		}
		if v := os.Getenv("AGENTHUB_SERVER_URL"); v != "" {
			extra = append(extra, "-X=github.com/monkeyWie/reignhub/clients/nsgo/hubui.DefaultService="+v)
		}
		if v := os.Getenv("REIGNHUB_BUILD_VERSION"); v != "" {
			extra = append(extra, "-X=github.com/monkeyWie/reignhub/clients/nsgo/hubui.AppVersion="+v)
		}
		if v := os.Getenv("REIGNHUB_BUILD_NUMBER"); v != "" {
			extra = append(extra, "-X=github.com/monkeyWie/reignhub/clients/nsgo/hubui.BuildNumber="+v)
		}
		args = append(extra, args...)
	}
	cmd := exec.Command(tool, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		os.Exit(1)
	}
}

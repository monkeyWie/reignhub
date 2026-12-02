//go:build !unix && !windows

package codex

import (
	"os/exec"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func startDetachedRuntime(*exec.Cmd) error { return provider.ErrUnavailable }

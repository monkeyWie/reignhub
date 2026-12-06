//go:build !unix

package agents

import "os"

func agentInstallDirs() []string { return userAgentBinDirs() }
func agentEnvironment() []string { return os.Environ() }

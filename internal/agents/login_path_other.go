//go:build !darwin || ios

package agents

import "context"

func PrepareLoginPath(context.Context) {}
func loginShellDirs() []string         { return nil }

func waitForLoginPath(context.Context) error { return nil }

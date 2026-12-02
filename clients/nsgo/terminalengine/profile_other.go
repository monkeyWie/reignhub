//go:build windows || (linux && !android)

package terminalengine

func profileCommand(path string) []string { return []string{path} }

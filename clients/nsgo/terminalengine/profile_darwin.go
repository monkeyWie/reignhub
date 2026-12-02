//go:build darwin && !ios

package terminalengine

import "path/filepath"

// NSGo starts the default macOS shell as a login shell. An explicit
// Command needs the selected shell's own login switch.
func profileCommand(path string) []string {
	switch filepath.Base(path) {
	case "sh", "bash", "dash", "ksh", "zsh", "csh", "tcsh", "fish":
		return []string{path, "-l"}
	case "nu":
		return []string{path, "--login"}
	case "pwsh":
		return []string{path, "-Login"}
	default:
		return []string{path}
	}
}

//go:build darwin && !ios

package system

import (
	"context"
	"os"
	"path/filepath"
)

const DesktopSupported = true
const DesktopUnsupportedReason = ""

func FindAppContext(_ context.Context, configured string) (string, error) {
	return FindApp(configured), nil
}

func FindApp(configured string) string {
	home, _ := os.UserHomeDir()
	paths := []string{configured, "/Applications/Codex.app", "/Applications/ChatGPT.app", filepath.Join(home, "Applications/Codex.app"), filepath.Join(home, "Applications/ChatGPT.app")}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	return ""
}

func bundledCLIPaths(app string) []string {
	if app == "" {
		return nil
	}
	return []string{filepath.Join(app, "Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"), filepath.Join(app, "Contents/Resources/codex")}
}

func AppExecutable(app string) string {
	// Current official distributions use one of these executable names.
	for _, name := range []string{"Codex", "ChatGPT"} {
		p := filepath.Join(app, "Contents/MacOS", name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

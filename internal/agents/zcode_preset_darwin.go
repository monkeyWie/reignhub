package agents

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/monkeyWie/reignhub/internal/config"
)

// The standalone CLI and desktop package expose the same ZCode Protocol.
func zcodePreset() config.Agent {
	def := zcodeCLI()
	if _, err := resolveExecutable(def.Command); err == nil {
		return def
	}
	home, _ := os.UserHomeDir()
	for _, apps := range []string{filepath.Join(home, "Applications"), "/Applications"} {
		contents := filepath.Join(apps, "ZCode.app", "Contents")
		entry := filepath.Join(contents, "Resources", "glm", "zcode.cjs")
		builtin := filepath.Join(contents, "Resources", "config", "provider", zcodeBuiltinFile)
		if _, err := os.Stat(entry); err != nil {
			continue
		}
		if _, err := os.Stat(builtin); err != nil {
			continue
		}
		// Electron's main executable registers a foreground Dock application even
		// in Node mode. Desktop itself hosts its CLIs with this LSUIElement helper.
		helper, err := exec.LookPath(filepath.Join(contents, "Frameworks", "ZCode Helper.app", "Contents", "MacOS", "ZCode Helper"))
		if err != nil {
			continue
		}
		v2 := filepath.Join(home, ".zcode", "v2")
		def.Command = helper
		def.Args = []string{entry, "app-server"}
		// Both provider paths stay explicit: the runtime boots from the table
		// this host names, so account discovery derives the revision it expects.
		def.Env = map[string]string{
			"ELECTRON_RUN_AS_NODE": "1",
			zcodeBuiltinEnv:        zcodeNewestTable(builtin, v2),
			zcodePersonalEnv:       filepath.Join(v2, "provider_config.json"),
		}
		return def
	}
	return def
}

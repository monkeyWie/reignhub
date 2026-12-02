package system

import (
	"os"
	"os/exec"
)

func FindCLI(configured, app string) string {
	paths := append([]string{configured}, bundledCLIPaths(app)...)
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() && isExecutable(st) {
			return p
		}
	}
	p, _ := exec.LookPath("codex")
	return p
}

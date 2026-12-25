package workspace

import (
	"path/filepath"
	"strings"
)

// SameProjectRoot allows the drive-letter normalization performed by Codex
// at thread start. Directory names can be case-sensitive even on Windows.
func SameProjectRoot(a, b string) bool {
	a, b = filepath.FromSlash(a), filepath.FromSlash(b)
	if a == b {
		return true
	}
	va, vb := filepath.VolumeName(a), filepath.VolumeName(b)
	return len(va) == 2 && len(vb) == 2 && filepath.IsAbs(a) && filepath.IsAbs(b) && strings.EqualFold(va, vb) && a[2:] == b[2:]
}

package hubui

import "strings"

// AppVersion and BuildNumber default to the nsgo.yaml metadata and can be
// overridden at link time via scripts/go-toolexec.sh during release builds.
var (
	AppVersion  = "1.0.0"
	BuildNumber = ""
)

func appVersionLabel() string {
	v := strings.TrimSpace(AppVersion)
	if v == "" {
		v = "1.0.0"
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if b := strings.TrimSpace(BuildNumber); b != "" && b != "1" {
		return v + " (" + b + ")"
	}
	return v
}

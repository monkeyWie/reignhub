//go:build (darwin && !ios) || (linux && !android)

package agentcli

import "os"

func linkSkillDir(source, link string) error { return os.Symlink(source, link) }

//go:build (darwin && !ios) || windows || (linux && !android)

package terminalengine

import (
	"strconv"
	"strings"
)

// VS Code can drop empty environment variables when forwarding a CLI launch to
// a window. Git requires every indexed value, including an explicitly empty
// one. Keep the unaffected prefix indexed and pass the suffix the way git -c
// passes configuration to its children.
func gitConfigEnvironment(lookup func(string) (string, bool)) []string {
	raw, _ := lookup("GIT_CONFIG_COUNT")
	count, err := strconv.Atoi(raw)
	if err != nil || count <= 0 {
		return nil
	}
	firstEmpty := count
	var params strings.Builder
	for i := 0; i < count; i++ {
		index := strconv.Itoa(i)
		key, hasKey := lookup("GIT_CONFIG_KEY_" + index)
		value, hasValue := lookup("GIT_CONFIG_VALUE_" + index)
		if !hasKey || !hasValue {
			// A missing entry is an existing Git configuration error.
			return nil
		}
		if firstEmpty == count {
			if value != "" {
				continue
			}
			firstEmpty = i
		}
		if i > firstEmpty {
			params.WriteByte(' ')
		}
		params.WriteString(quoteGitConfig(key))
		params.WriteByte('=')
		params.WriteString(quoteGitConfig(value))
	}
	if firstEmpty == count {
		return nil
	}
	// Git processes numbered entries before any existing command parameters.
	if existing, _ := lookup("GIT_CONFIG_PARAMETERS"); existing != "" {
		params.WriteByte(' ')
		params.WriteString(existing)
	}
	return []string{"GIT_CONFIG_COUNT=" + strconv.Itoa(firstEmpty), "GIT_CONFIG_PARAMETERS=" + params.String()}
}

func quoteGitConfig(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

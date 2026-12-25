package locales

import "sync/atomic"

var currentLanguage atomic.Value

// SetCurrent records the active UI language so background helpers and
// controller transport layers outside a core.Scope format messages in the
// same language as the workspace.
func SetCurrent(lang string) {
	currentLanguage.Store(lang)
}

// Current returns Messages in the active UI language, falling back to Source.
func Current() Messages {
	if lang, _ := currentLanguage.Load().(string); lang != "" {
		return In(lang)
	}
	return In(Source)
}

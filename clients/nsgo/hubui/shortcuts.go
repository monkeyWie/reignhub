package hubui

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

type shortcut struct {
	id, key string
	label   func(*core.Scope) string
}

var (
	keyCommands   = shortcut{"commands", "mod+k", locales.ShortcutPalette}
	keySearch     = shortcut{"search", "mod+shift+f", locales.SearchSessions}
	keyNew        = shortcut{"new", "mod+alt+n", locales.NewSession}
	keyPrevious   = shortcut{"previous", "mod+alt+up", locales.ShortcutPrevious}
	keyNext       = shortcut{"next", "mod+alt+down", locales.ShortcutNext}
	keyTerminal   = shortcut{"terminal", "ctrl+`", locales.ToggleTerminal}
	keyMarkUp     = shortcut{"mark-up", "mod+shift+up", locales.TerminalPreviousCommand}
	keyMarkDown   = shortcut{"mark-down", "mod+shift+down", locales.TerminalNextCommand}
	keyEffort     = shortcut{"effort", "ctrl+t", locales.ShortcutEffort}
	keyImageLeft  = shortcut{"image-left", "left", locales.ShortcutPreviousImage}
	keyImageRight = shortcut{"image-right", "right", locales.ShortcutNextImage}
)

var shortcutGroups = []struct {
	title func(*core.Scope) string
	items []shortcut
}{
	{locales.ShortcutWorkspace, []shortcut{keyCommands, keySearch, keyNew, keyPrevious, keyNext}},
	{locales.Terminal, []shortcut{keyTerminal, keyMarkUp, keyMarkDown}},
	{locales.ShortcutModel, []shortcut{keyEffort}},
	{locales.ShortcutGallery, []shortcut{keyImageLeft, keyImageRight}},
}

type shortcutMap map[string]string

func (m shortcutMap) key(action shortcut) string {
	if key := m[action.id]; key != "" {
		return key
	}
	return action.key
}

func shortcutStorageKey(cx *core.Scope) string {
	return choose(cx.Env().AppleKeys(), "shortcuts-apple", "shortcuts-pc")
}

func readShortcuts(cx *core.Scope) shortcutMap {
	raw, ok := cx.Storage().GetItem(shortcutStorageKey(cx))
	var m shortcutMap
	if !ok || json.Unmarshal([]byte(raw), &m) != nil || m == nil {
		return shortcutMap{}
	}
	return m
}

func (s *State) shortcutKey(action shortcut) string {
	return s.shortcuts.Get().key(action)
}

// The effect owns only the binding. NSGo removes it on the next run and
// when the enclosing workspace, picker or preview leaves the tree.
func (s *State) bindShortcut(cx *core.Scope, action shortcut, run func()) {
	cx.Effect(func() {
		cx.OnKeyWith(s.shortcutKey(action), core.KeyOptions{When: core.KeyAlways}, run)
	})
}

// Keep plain typing, editing and window management available while an editor
// has focus. Unmodified arrows are local to the image viewer.
func validShortcut(action shortcut, key string, apple bool) bool {
	if key == "" || strings.Contains(key, " ") {
		return false
	}
	if key == core.NormalizeShortcut(action.key, apple) {
		return true
	}
	if key == "left" || key == "right" {
		return action.id == keyImageLeft.id || action.id == keyImageRight.id
	}
	switch key {
	case "meta+q", "meta+w", "meta+h", "meta+m", "meta+tab", "alt+f4", "ctrl+w", "ctrl+q", "ctrl+tab", "alt+tab":
		return false
	}
	switch key[strings.LastIndex(key, "+")+1:] {
	case "up", "down", "left", "right":
		return strings.Contains(key, "+") && (strings.Contains(key, "meta+") || strings.Contains(key, "ctrl+")) && (strings.Contains(key, "alt+") || strings.Contains(key, "shift+"))
	}
	return !core.EditsText(key)
}

func (s *State) saveShortcut(action shortcut, stroke string) string {
	cx := s.cx
	m := shortcutMap{}
	if action.id != "" {
		apple := cx.Env().AppleKeys()
		key := core.NormalizeShortcut(stroke, apple)
		if !validShortcut(action, key, apple) {
			return locales.ShortcutInvalid(cx)
		}
		m = maps.Clone(s.shortcuts.GetUntracked())
		for _, group := range shortcutGroups {
			for _, other := range group.items {
				if other.id != action.id && key == core.NormalizeShortcut(m.key(other), apple) {
					return locales.ShortcutConflict(cx, other.label(cx))
				}
			}
		}
		if key == core.NormalizeShortcut(action.key, apple) {
			delete(m, action.id)
		} else {
			m[action.id] = key
		}
	}
	raw, err := json.Marshal(m)
	if err != nil || cx.Storage().SetItem(shortcutStorageKey(cx), string(raw)) != nil {
		return locales.ShortcutSaveError(cx)
	}
	s.shortcuts.Set(m)
	return ""
}

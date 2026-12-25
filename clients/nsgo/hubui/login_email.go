package hubui

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// These are completion hints only. A custom domain always remains editable.
func emailSuggestions(value string) []base.SuggestItem {
	local, suffix, _ := strings.Cut(value, "@")
	if local == "" || strings.ContainsAny(value, " \t\r\n") || strings.Contains(suffix, "@") {
		return nil
	}
	suffix = strings.ToLower(suffix)
	var items []base.SuggestItem
	for _, domain := range []string{"gmail.com", "qq.com", "163.com", "outlook.com", "icloud.com", "hotmail.com", "126.com", "foxmail.com", "yahoo.com", "proton.me"} {
		if suffix == domain {
			return nil
		}
		address := local + "@" + domain
		if strings.HasPrefix(domain, suffix) && len(address) <= 254 {
			items = append(items, base.SuggestItem{ID: domain, Label: address})
		}
	}
	return items
}

func loginField(input formInput) core.Node {
	input.Style = core.Style{Height: core.Pt(46), FontSize: 15, CornerRadius: 11,
		Padding: core.Symmetric(0, 14), MinWidth: core.Pt(0)}
	return input
}

func loginEmailField(cx *core.Scope, value func() string, change func(string), title string, disabled func() bool, submit func()) core.Node {
	ref := new(core.Ref)
	expanded := core.NewSignal(cx, false)
	// Feed the entire draft as one query, including before the user types @.
	// Accepting replaces the address once, even when editing in the middle.
	suggest := core.NewSuggest(cx, core.SuggestOptions{
		Triggers: []core.SuggestTrigger{{Text: "@", AtStart: true}},
		OnAccept: func(_, _ int, value string) {
			change(value)
			end := core.UTF16Len(value)
			ref.SetSelection(end, end)
		},
	})
	anchor := func() {
		if b, ok := ref.Bounds(); ok {
			suggest.SetAnchor(b)
		}
	}
	input := formInput{Ref: ref, TestID: "account-email", Label: title, Placeholder: "name@example.com", KeyboardType: core.KeyboardEmail,
		AutoComplete: core.AutoCompleteEmail, NoAutoCorrect: true, Role: core.RoleCombobox, Expanded: expanded.Get,
		Value: value, Disabled: disabled, OnSubmit: func(string) { submit() },
		OnFocus:             func() { suggest.SetFocused(true); anchor() },
		OnBlur:              func() { suggest.SetFocused(false) },
		OnCaretMove:         func(core.CaretEvent) { anchor() },
		OnCompositionChange: func(e core.Composition) { suggest.SetComposing(e.Composing) },
		OnChange: func(value string) {
			change(value)
			anchor()
			if !suggest.Open() {
				// A new edit starts a fresh query after acceptance or Escape.
				suggest.Sync("")
			}
			query := "@" + value
			end := core.UTF16Len(query)
			suggest.Feed(query, core.TextRange{Start: end, End: end})
		},
	}
	menu := ui.SuggestList{Suggest: suggest, Items: emailSuggestions, Label: title, TestID: "account-email-options",
		OnOpen: func() { expanded.Set(true) }, OnClose: func() { expanded.Set(false) }}.Render(cx).(base.SuggestList)
	menu.PopupStyle.MaxHeight = core.Pt(choose(ui.Touch(cx), core.Points(102), 192))
	look := menu.PopupStyleFunc
	menu.PopupStyleFunc = func() core.Style {
		style := look()
		style.Width = core.Pt(suggest.Anchor().Size.Width)
		return style
	}
	menu.ItemStyle.MinHeight = core.Pt(choose(ui.Touch(cx), core.Points(46), 36))
	return core.Group{loginField(input), menu}
}

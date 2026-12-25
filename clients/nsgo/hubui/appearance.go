package hubui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type colorScheme struct {
	canvas, sidebar, page, elevated, muted, selected, border, text, secondary, brand, brandText, code uint32
	sidebarText, sidebarSecondary, readingText                                                        uint32
}

// Use the system material on native Apple surfaces. Older systems and
// increased-contrast appearances keep the opaque controls.
func conversationGlass(cx *core.Scope) bool {
	env := cx.Env()
	appleSurface := env.OS() == core.OSMacOS || env.OS() == core.OSIOS && env.Idiom() == core.IdiomPhone
	return appleSurface && !isWeb() && !env.Simulated() && env.OSVersion().Major >= 26 && !env.IncreaseContrast()
}

// Zinc surfaces with green links, selected controls and attention markers.
var lightColors = colorScheme{
	canvas: 0xfafafa, sidebar: 0xfafafa, page: 0xffffff, elevated: 0xffffff,
	muted: 0xf4f4f5, selected: 0xf4f4f5, border: 0xe4e4e7,
	sidebarText: 0x50525a, sidebarSecondary: 0x696b74, readingText: 0x35363c,
	text: 0x09090b, secondary: 0x71717a, brand: 0x79c476, brandText: 0x102610, code: 0xf4f4f5,
}
var darkColors = colorScheme{
	canvas: 0x09090b, sidebar: 0x18181b, page: 0x09090b, elevated: 0x18181b,
	muted: 0x27272a, selected: 0x27272a, border: 0x27272a,
	sidebarText: 0xbfc1c4, sidebarSecondary: 0x969699, readingText: 0xdddfe2,
	text: 0xfafafa, secondary: 0xa1a1aa, brand: 0x79c476, brandText: 0x09090b, code: 0x18181b,
}

func schemePalette(c colorScheme, p core.Palette) core.Palette {
	p.Background, p.Surface = core.RGB(c.page), core.RGB(c.muted)
	p.SurfaceHover, p.SurfacePressed = core.RGB(c.selected).Faded(.7), core.RGB(c.selected)
	p.Text, p.TextMuted, p.Border = core.RGB(c.text), core.RGB(c.secondary), core.RGB(c.border)
	p.Accent = core.RGB(c.brand)
	p.AccentHover, p.AccentPressed, p.AccentText = p.Accent.Faded(.85), p.Accent, core.RGB(c.brandText)
	p.Focus, p.Selection, p.Scrollbar = p.TextMuted, p.Accent.Faded(.22), p.TextMuted.Faded(.35)
	// Keep NSGo component roles alongside the workspace surface roles.
	roles := map[string]core.Color{
		"brand": core.RGB(c.brand), "brandText": core.RGB(c.brandText),
		"canvas": core.RGB(c.canvas), "sidebar": core.RGB(c.sidebar), "elevated": core.RGB(c.elevated), "selected": core.RGB(c.selected), "codeSurface": core.RGB(c.code),
		"field": core.RGB(c.elevated), "fieldBorder": p.Border, "inset": core.RGB(c.code), "raised": core.RGB(c.elevated), "line": p.Border, "faint": p.TextMuted,
		"foreground": p.Text, "card": core.RGB(c.elevated), "card-foreground": p.Text,
		"popover": core.RGB(c.elevated), "popover-foreground": p.Text,
		"primary": p.Text, "primary-foreground": p.Background,
		"secondary": p.Surface, "secondary-foreground": p.Text,
		"muted": p.Surface, "muted-foreground": p.TextMuted, "accent-foreground": p.Text,
		"input": p.Border, "ring": p.Focus,
		"sidebar-foreground": core.RGB(c.sidebarText), "sidebar-muted-foreground": core.RGB(c.sidebarSecondary), "sidebar-primary": p.Accent, "sidebar-primary-foreground": p.AccentText,
		"sidebar-accent": core.RGB(c.selected), "sidebar-accent-foreground": core.RGB(c.readingText), "reading-foreground": core.RGB(c.readingText),
		"sidebar-border": p.Border, "sidebar-ring": p.Focus,
		"code": p.Text, "accentFill": p.Accent, "light": p.Text, "onLight": p.Background, "track": p.Border, "knob": p.Background, "info": p.Accent,
	}
	for name, value := range roles {
		p.Colors[name] = value
	}

	return p
}

var rootThemeKey = core.NewKey[*core.Signal[*core.Theme]]("hubui-root-theme", nil)

func setRootTheme(cx *core.Scope, t *core.Theme) {
	if sig := rootThemeKey.Use(cx); sig != nil {
		sig.Set(t)
	} else {
		rootThemeKey.Provide(cx, core.NewSignal(cx, t))
	}
	cx.SetTheme(t)
}

// deriveTheme applies a scoped override on top of the active workspace theme
// and keeps the derived subtree synchronized when accent or code font changes.
func deriveTheme(cx *core.Scope, adjust func(*core.Theme)) {
	if sig := rootThemeKey.Use(cx); sig != nil {
		apply := func(base *core.Theme) {
			if base == nil {
				base = core.DefaultTheme()
			}
			theme := *base
			adjust(&theme)
			cx.SetTheme(&theme)
		}
		apply(sig.GetUntracked())
		cx.Effect(func() { apply(sig.Get()) })
		return
	}
	theme := *cx.Theme()
	adjust(&theme)
	cx.SetTheme(&theme)
}

// The sidebar and its inline title bar share navigation colors across layouts.
func useSidebarTheme(cx *core.Scope) {
	deriveTheme(cx, func(theme *core.Theme) {
		theme.Light.Text = theme.Light.Colors["sidebar-foreground"]
		theme.Light.TextMuted = theme.Light.Colors["sidebar-muted-foreground"]
		theme.Dark.Text = theme.Dark.Colors["sidebar-foreground"]
		theme.Dark.TextMuted = theme.Dark.Colors["sidebar-muted-foreground"]
	})
}

// NSGo uses the editor's palette accent for its field caret and for macOS
// input-method marks. Scope the override so links and selections keep their colors.
func useEditorTheme(cx *core.Scope) {
	deriveTheme(cx, func(theme *core.Theme) {
		theme.Light.Accent = theme.Light.Text
		theme.Dark.Accent = theme.Dark.Text
	})
}

type formInput ui.Input

func (in formInput) Render(cx *core.Scope) core.Node {
	useEditorTheme(cx)
	in.AutoCapitalize = core.AutoCapitalizeNone
	return ui.Input(in)
}

type editorInput core.Input

func (in editorInput) Render(cx *core.Scope) core.Node {
	useEditorTheme(cx)
	in.AutoCapitalize = core.AutoCapitalizeNone
	return core.Input(in)
}

type searchField struct {
	editorInput
	iconInset core.Points
	busy      func() bool
	busyLabel string
}

func (field searchField) Render(cx *core.Scope) core.Node {
	const iconSize core.Points = 16
	input := field.editorInput
	if input.Ref == nil {
		input.Ref = &core.Ref{}
	}
	height := choose(ui.Touch(cx), core.Points(44), 36)
	input.Placeholder, input.NoAutoCorrect = input.Label, true
	input.Style = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Height: core.Pt(height), FontSize: 14,
		Padding: core.Edges{Left: field.iconInset + iconSize + 8, Right: 8}, CornerRadius: 8}
	input.StyleFunc = func() core.Style { return textInputStyle(cx) }
	icon := core.Icon{TestID: input.TestID + "-icon", SVG: lucide.Search(), Style: core.Style{Width: core.Pt(iconSize), Height: core.Pt(iconSize)},
		StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }}
	var leading core.Node = icon
	if field.busy != nil {
		leading = core.Show{When: field.busy, Then: func(cx *core.Scope) core.Node {
			return actionSpinner(cx, input.TestID+"-loading", field.busyLabel, false, iconSize)
		}, Else: func(*core.Scope) core.Node { return icon }}
	}
	return core.View{TestID: input.TestID + "-surface", Style: fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignCenter, CornerRadius: 8}), StyleFunc: func() core.Style {
		return core.Style{Hover: &core.Style{Background: palette(cx).muted}}
	}, Children: []core.Node{input,
		core.View{PointerEvents: core.PointerEventsNone, Style: core.Style{Position: core.Absolute, Left: core.Pt(field.iconInset), Top: core.Pt(0), Bottom: core.Pt(0), JustifyContent: core.JustifyCenter}, Children: []core.Node{leading}},
		core.Show{When: func() bool { return input.Value() != "" }, Then: func(cx *core.Scope) core.Node {
			clear := contextualIconButton(cx, input.TestID+"-clear", locales.For(cx).ClearSearch(), lucide.X, func() {
				input.OnChange("")
				input.Ref.Focus()
			})
			clear.Style.Width, clear.Style.Height = core.Pt(height), core.Pt(height)
			return clear
		}},
	}}
}

func textInputStyle(cx *core.Scope) core.Style {
	p := cx.Palette()
	return core.Style{Color: p.Text, PlaceholderColor: p.TextMuted, CaretColor: p.Text, SelectionColor: p.Selection}
}

type accentPreset struct {
	id                    string
	lightBrand, lightText uint32
	darkBrand, darkText   uint32
	label                 func(locales.Messages) string
}

var accentPresets = []accentPreset{
	{id: "green", lightBrand: 0x79c476, lightText: 0x102610, darkBrand: 0x79c476, darkText: 0x09090b, label: func(l locales.Messages) string { return l.AccentGreen() }},
	{id: "blue", lightBrand: 0x3b82f6, lightText: 0xffffff, darkBrand: 0x60a5fa, darkText: 0x09090b, label: func(l locales.Messages) string { return l.AccentBlue() }},
	{id: "amber", lightBrand: 0xd97706, lightText: 0xffffff, darkBrand: 0xf5b841, darkText: 0x09090b, label: func(l locales.Messages) string { return l.AccentAmber() }},
	{id: "violet", lightBrand: 0x7c3aed, lightText: 0xffffff, darkBrand: 0xa78bfa, darkText: 0x09090b, label: func(l locales.Messages) string { return l.AccentViolet() }},
	{id: "rose", lightBrand: 0xe11d48, lightText: 0xffffff, darkBrand: 0xfb7185, darkText: 0x09090b, label: func(l locales.Messages) string { return l.AccentRose() }},
	{id: "mono", lightBrand: 0x18181b, lightText: 0xfafafa, darkBrand: 0xe4e4e7, darkText: 0x09090b, label: func(l locales.Messages) string { return l.AccentMono() }},
}

var monoFontOptions = []string{"", "JetBrains Mono", "SF Mono", "Fira Code", "Cascadia Code", "Menlo"}

func accentByID(id string) accentPreset {
	for _, preset := range accentPresets {
		if preset.id == id {
			return preset
		}
	}
	return accentPresets[0]
}

func accentScheme(base colorScheme, dark bool, accentID string) colorScheme {
	preset := accentByID(accentID)
	if dark {
		base.brand, base.brandText = preset.darkBrand, preset.darkText
	} else {
		base.brand, base.brandText = preset.lightBrand, preset.lightText
	}
	return base
}

func codeFontStack(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	return name + ", " + core.FontMonospace
}

func codeFont(cx *core.Scope) string {
	if cx != nil && cx.Theme() != nil && cx.Theme().Mono != "" {
		return cx.Theme().Mono
	}
	return core.FontMonospace
}

func (s *State) applyColors() {
	t := core.DefaultTheme()
	t.Light = schemePalette(accentScheme(lightColors, false, s.accent), t.Light)
	t.Dark = schemePalette(accentScheme(darkColors, true, s.accent), t.Dark)
	t.Radius = 10
	t.Mono = codeFontStack(s.monoFont)
	setRootTheme(s.cx, t)
}

func supportedLocale(cx *core.Scope, value string) bool {
	return value != "" && slices.Contains(locales.Catalog.LanguagesFor(cx), value)
}

func (s *State) loadLocale() {
	s.locale = ""
	if v, ok := s.cx.Storage().GetItem("locale"); ok && supportedLocale(s.cx, v) {
		s.locale = v
	}
	s.cx.SetLocale(s.locale)
	locales.SetCurrent(i18n.Language(s.cx))
}

func (s *State) setLocale(value string) {
	if supportedLocale(s.cx, value) {
		s.locale = value
	} else {
		s.locale = ""
	}
	_ = s.cx.Storage().SetItem("locale", s.locale)
	s.cx.SetLocale(s.locale)
	locales.SetCurrent(i18n.Language(s.cx))
	s.changed()
}

func (s *State) loadAppearance() {
	s.appearance = "dark"
	if v, ok := s.cx.Storage().GetItem("appearance"); ok {
		switch v {
		case "true", "dark":
			s.appearance = "dark"
		case "false", "light":
			s.appearance = "light"
		case "system":
			s.appearance = "system"
		}
	}
	s.accent = "green"
	if v, ok := s.cx.Storage().GetItem("accent"); ok {
		s.accent = accentByID(v).id
	}
	s.fontScale = ""
	if v, ok := s.cx.Storage().GetItem("font-scale"); ok {
		switch v {
		case "0.9", "1.1", "1.25":
			s.fontScale = v
		}
	}
	s.monoFont = ""
	if v, ok := s.cx.Storage().GetItem("mono-font"); ok {
		for _, opt := range monoFontOptions {
			if opt == v {
				s.monoFont = v
				break
			}
		}
	}
	s.sendKey = "enter"
	if v, ok := s.cx.Storage().GetItem("send-key"); ok && v == "mod+enter" {
		s.sendKey = v
	}
	s.closeBehavior = "tray"
	if v, ok := s.cx.Storage().GetItem("close-behavior"); ok && v == "quit" {
		s.closeBehavior = v
	}
	s.keepScreenAwake = true
	if v, ok := s.cx.Storage().GetItem("keep-awake"); ok && v == "false" {
		s.keepScreenAwake = false
	}
	s.applyColors()
	s.applyFontScale()
	s.setAppearance(s.appearance)
}

func (s *State) applyFontScale() {
	if s.fontScale == "" {
		s.cx.SetFontScale(0)
		return
	}
	if scale, err := strconv.ParseFloat(s.fontScale, 32); err == nil && scale > 0 {
		s.cx.SetFontScale(float32(scale))
		return
	}
	s.cx.SetFontScale(0)
}

func (s *State) setAppearance(value string) {
	s.appearance = value
	switch value {
	case "dark":
		s.cx.SetAppearance(core.AppearanceDark)
	case "light":
		s.cx.SetAppearance(core.AppearanceLight)
	default:
		s.appearance = "system"
		s.cx.SetAppearance(core.AppearanceSystem)
	}
	s.dark = s.cx.Dark()
	_ = s.cx.Storage().SetItem("appearance", s.appearance)
	s.changed()
}

func (s *State) setAccent(value string) {
	s.accent = accentByID(value).id
	_ = s.cx.Storage().SetItem("accent", s.accent)
	s.applyColors()
	s.changed()
}

func (s *State) setFontScale(value string) {
	switch value {
	case "0.9", "1.1", "1.25":
		s.fontScale = value
	default:
		s.fontScale = ""
	}
	_ = s.cx.Storage().SetItem("font-scale", s.fontScale)
	s.applyFontScale()
	s.changed()
}

func (s *State) setMonoFont(value string) {
	s.monoFont = ""
	for _, opt := range monoFontOptions {
		if opt == value {
			s.monoFont = opt
			break
		}
	}
	_ = s.cx.Storage().SetItem("mono-font", s.monoFont)
	s.applyColors()
	s.changed()
}

func (s *State) setSendKey(value string) {
	if value == "mod+enter" {
		s.sendKey = value
	} else {
		s.sendKey = "enter"
	}
	_ = s.cx.Storage().SetItem("send-key", s.sendKey)
	s.changed()
}

func (s *State) setCloseBehavior(value string) {
	if value == "quit" {
		s.closeBehavior = value
	} else {
		s.closeBehavior = "tray"
	}
	_ = s.cx.Storage().SetItem("close-behavior", s.closeBehavior)
	s.changed()
}

func (s *State) setKeepScreenAwake(value bool) {
	s.keepScreenAwake = value
	_ = s.cx.Storage().SetItem("keep-awake", strconv.FormatBool(value))
	s.changed()
}

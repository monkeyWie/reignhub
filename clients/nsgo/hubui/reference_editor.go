package hubui

import (
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/swarm"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type referenceEditor struct {
	s         *State
	cx        *core.Scope
	field     editorInput
	home      bool
	suggest   *core.Suggest
	tokens    *base.TokenInputState
	rich      *core.Signal[bool]
	selection *core.Signal[core.TextRange]
	card      core.Ref
	retry     *core.Signal[int]
	pending   composerReference
	onRefocus func()
}

func (s *State) referenceEditor(cx *core.Scope, c composerContent) *referenceEditor {
	e := &referenceEditor{retry: core.NewSignal(cx, 0), s: s, cx: cx, home: c.home, field: c.field, tokens: base.NewTokenInputState(cx),
		rich: core.NewSignal(cx, false), selection: core.NewSignal(cx, core.TextRange{})}
	var triggers []core.SuggestTrigger
	for _, trigger := range []string{"@", "#", "$"} {
		triggers = append(triggers, core.SuggestTrigger{Text: trigger, AllowedPrefixes: []string{""}})
	}
	e.suggest = core.NewSuggest(cx, core.SuggestOptions{Triggers: triggers, OnAccept: e.accept})
	return e
}

func (e *referenceEditor) editorText() string {
	text := e.field.Value()
	if e.rich.Get() {
		var b strings.Builder
		for _, run := range e.tokens.Draft().Runs {
			if run.Token == nil {
				b.WriteString(run.Text)
			} else {
				b.WriteRune('\ufffc')
			}
		}
		text = b.String()
	}
	return text
}
func (e *referenceEditor) beforeQuery(trigger, q string) string {
	text := e.editorText()
	at := core.UTF16Offset(text, e.selection.Get().End)
	if at < 0 || at > len(text) {
		return ""
	}
	return strings.TrimSuffix(text[:at], trigger+q)
}

func (e *referenceEditor) accept(from, to int, _ string) {
	if sel := e.selection.GetUntracked(); sel.End == sel.Start+1 && e.rich.GetUntracked() {
		from, to = sel.Start, sel.End
	}
	r := e.pending
	e.pending = composerReference{}
	if r.Kind == "retry" {
		e.retry.Update(func(n int) int { return n + 1 })
		trigger := e.suggest.Trigger()
		e.suggest.Sync("")
		if sel := e.selection.GetUntracked(); sel.Start != sel.End {
			e.suggest.Feed(trigger, core.TextRange{Start: 1, End: 1})
		} else {
			e.suggest.Feed(e.editorText(), sel)
		}
		return
	}
	if r.Kind == "" || e.field.Disabled() {
		return
	}
	switch r.Kind {
	case "profile-create":
		e.createProfile(from, to)
		return
	case "profile-manage":
		e.s.openSettings("swarm")
		return
	}
	e.insert(from, to, r)
}

func profileReference(t control.ComposerTarget) composerReference {
	return composerReference{Kind: "profile", Label: "#" + t.Name, Target: &t}
}

// A dialog may outlive its original conversation or a draft refresh. Retain
// the UTF-16 replacement range only for that exact draft, including its chips.
func (e *referenceEditor) createProfile(from, to int) {
	route, key := e.s.referenceRoute(e.home), e.s.key()
	selection := e.selection.GetUntracked()
	draft := func() base.TokenDraft { return e.s.references(e.home).draft(e.field.Value()) }
	before := draft()
	restore := func() bool {
		if e.cx.Disposed() || e.field.Disabled() || e.s.referenceRoute(e.home) != route ||
			!e.home && e.s.key() != key || !before.Equal(draft()) {
			return false
		}
		e.field.Ref.Focus()
		return true
	}
	e.s.createSwarmProfile(e.suggest.Query(), func(p swarm.Profile) {
		if restore() {
			r := profileReference(control.ProfileTarget(p))
			r.Host = route.host
			e.insert(from, to, r)
		}
	}, func() {
		if restore() {
			e.field.Ref.SetSelection(selection.Start, selection.End)
		}
	})
}

func (e *referenceEditor) insert(from, to int, r composerReference) {
	if r.Path != "" {
		prev := slices.DeleteFunc(e.s.recentReferences, func(x composerReference) bool {
			return x.Host == r.Host && x.Workspace == r.Workspace && x.Path == r.Path
		})
		e.s.recentReferences = append(composerReferences{r}, prev[:min(11, len(prev))]...)
	}
	run := base.TokenRun{Token: r.token()}
	if e.rich.GetUntracked() {
		e.tokens.Accept(from, to, run)
		return
	}
	// Keep the native editor for ordinary messages. Switch once, when the
	// draft actually needs atomic runs. Apply the edit after mount so undo
	// restores the original query, including any text after the caret.
	text := e.field.Value()
	e.rich.Set(true)
	e.cx.Post(func() {
		if e.field.Value() != text || e.field.Disabled() {
			return
		}
		e.field.Ref.Focus()
		e.tokens.Accept(from, to, run)
	})
}

// Selecting a chip reopens its picker without editing the document. Escape
// leaves the selection intact and Backspace still deletes one complete run.
func (e *referenceEditor) selectRun(sel core.TextRange) {
	e.selection.Set(sel)
	if sel.End != sel.Start+1 {
		return
	}
	pos := 0
	for _, run := range e.tokens.DraftUntracked().Runs {
		if run.Token == nil {
			pos += core.UTF16Len(run.Text)
			continue
		}
		if pos == sel.Start {
			trigger := run.Token.Label[:1]
			e.cx.Post(func() {
				if e.field.Ref.HoldsFocus() && e.selection.GetUntracked() == sel && !e.field.Disabled() {
					e.suggest.Sync("")
					e.suggest.Feed(trigger, core.TextRange{Start: 1, End: 1})
				}
			})
			break
		}
		pos++
	}
}

func (e *referenceEditor) input(cx *core.Scope) core.Node {
	f := e.field
	useEditorTheme(cx)
	cx.Effect(func() {
		text := f.Value()
		if text == "" {
			e.selection.Set(core.TextRange{})
			if e.rich.GetUntracked() && f.Ref.HoldsFocus() {
				cx.Post(f.Ref.Focus)
			}
			e.rich.Set(false)
		} else if len(e.s.references(e.home)) > 0 {
			e.rich.Set(true)
		}
	})
	f.Suggest = e.suggest
	onFocus := f.OnFocus
	f.OnFocus = func() {
		if onFocus != nil {
			onFocus()
		}
		if insert := e.onRefocus; insert != nil {
			e.onRefocus = nil
			insert()
		}
	}
	f.OnSelectionChange = e.selection.Set
	f.Role = core.RoleCombobox
	f.Expanded = func() bool { return e.suggest.ActiveDescendant() != nil }
	return core.Show{When: func() bool { return e.rich.Get() && !f.Disabled() }, Else: func(*core.Scope) core.Node { return f }, Then: func(cx *core.Scope) core.Node {
		if f.OnCompositionChange != nil {
			cx.Effect(func() { f.OnCompositionChange(core.Composition{Composing: e.suggest.Composing()}) })
		}
		return base.TokenInput{
			State: e.tokens, Ref: f.Ref, TestID: f.TestID, Label: f.Label, Placeholder: f.Placeholder,
			Style: f.Style, StyleFunc: f.StyleFunc, OnFocus: f.OnFocus, OnBlur: f.OnBlur, OnPaste: f.OnPaste,
			OnSelectionChange: e.selectRun, OnContentSizeChange: f.OnContentSizeChange,
			Suggest: e.suggest, Expanded: f.Expanded, SubmitBehavior: f.SubmitBehavior,
			Value: func() base.TokenDraft { return e.s.references(e.home).draft(f.Value()) },
			OnChange: func(d base.TokenDraft) {
				if f.Disabled() {
					return
				}
				text, refs := splitReferenceDraft(d)
				e.s.setReferences(e.home, refs)
				f.OnChange(text)
			},
			OnSubmit: func(d base.TokenDraft) {
				if !f.Disabled() {
					f.OnSubmit(d.Text())
				}
			},
			RenderToken: e.chip,
		}
	}}
}

func (e *referenceEditor) insertTrigger(trigger string) {
	selection := e.selection.GetUntracked()
	text := e.editorText()
	key, route := e.s.key(), e.s.referenceRoute(e.home)
	insert := func() {
		if e.field.Disabled() || e.s.key() != key || e.s.referenceRoute(e.home) != route || e.editorText() != text {
			return
		}
		prefix := text[:core.UTF16Offset(text, selection.Start)]
		if prefix != "" && !strings.HasSuffix(prefix, " ") && !strings.HasSuffix(prefix, "\n") {
			trigger = " " + trigger
		}
		if e.rich.GetUntracked() {
			e.tokens.Accept(selection.Start, selection.End, base.TokenRun{Text: trigger})
		} else {
			e.field.Ref.SetSelection(selection.Start, selection.End)
			e.field.Ref.InsertText(trigger)
		}
	}
	// Let the menu restore focus first. Android can defer Focus until the
	// next layout, and Suggest ignores edits while the field lacks focus.
	e.cx.Post(func() {
		if e.field.Disabled() {
			return
		}
		focused := e.field.Ref.HoldsFocus()
		e.field.Ref.Focus()
		if focused {
			e.onRefocus = nil
			insert()
			return
		}
		e.onRefocus = insert
	})
}

func (e *referenceEditor) addButton(cx *core.Scope, c composerContent, compact bool) core.Node {
	l := locales.For(cx)
	size := choose(compact, core.Points(44), 32)
	return base.Menu{TestID: "attach-files", Label: l.ReferenceAdd(), Placement: core.PlaceTop, Margin: 8, Offset: 6,
		Style:     core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Width: core.Pt(size), Height: core.Pt(size), CornerRadius: size / 2},
		StyleFunc: func() core.Style { return pressStyle(cx) }, Trigger: glyph(cx, lucide.Plus, 18),
		PopupStyleFunc: func() core.Style { return contextMenuSurface(cx) },
		Children: []core.Node{
			core.Show{When: c.canAttach, Then: func(*core.Scope) core.Node {
				return contextMenuItem{TestID: "reference-attach", Text: l.ReferenceAttach(), Icon: lucide.Paperclip, Disabled: c.attachDisabled, OnSelect: func() { c.attach(cx) }}
			}},
			contextMenuItem{TestID: "reference-files", Text: "@   " + l.ReferenceFiles(), Icon: lucide.Folder, Disabled: e.field.Disabled, OnSelect: func() { e.insertTrigger("@") }},
			contextMenuItem{TestID: "reference-targets", Text: "#   " + l.ReferenceTargets(), Icon: lucide.MonitorSmartphone, Disabled: e.field.Disabled, OnSelect: func() { e.insertTrigger("#") }},
			contextMenuItem{TestID: "reference-resources", Text: "$   " + l.ReferenceResources(), Icon: lucide.Puzzle, Disabled: e.field.Disabled, OnSelect: func() { e.insertTrigger("$") }},
		}}
}

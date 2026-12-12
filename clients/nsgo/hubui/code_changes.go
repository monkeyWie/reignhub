package hubui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/codediff"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/diff"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	uidiff "github.com/nsgo-dev/nsgo/ui/diff"
)

type turnChanges struct {
	turn  string
	files []codediff.File
}

func fileChanges(item Object) []codediff.File {
	var files []codediff.File
	for _, f := range objects(item["fileChanges"]) {
		if path := str(f, "path"); codediff.ValidPath(path) {
			files = append(files, codediff.File{Path: path, From: str(f, "from"), Hunks: str(f, "hunks"), Added: int(number(f, "added")), Deleted: int(number(f, "deleted")), Unavailable: flag(f, "unavailable")})
		}
	}
	return files
}

func changesForTurn(t Object) turnChanges {
	result := turnChanges{turn: str(t, "id")}
	for _, item := range presentationItems(t) {
		if str(item, "type") == "turnDiff" {
			result.files = fileChanges(item)
			return result
		}
		if str(item, "status") == "completed" {
			result.files = append(result.files, fileChanges(item)...)
		}
	}
	result.files = codediff.Bounded(result.files)
	return result
}

func (c turnChanges) counts() (int, int, int, bool) {
	seen := map[string]bool{}
	added, deleted := 0, 0
	complete := true
	for _, f := range c.files {
		seen[f.Path] = true
		added += f.Added
		deleted += f.Deleted
		complete = complete && !f.Unavailable
	}
	return len(seen), added, deleted, complete
}

func sameChanges(a, b turnChanges) bool { return a.turn == b.turn && slices.Equal(a.files, b.files) }

func (s *State) latestChanges() turnChanges {
	s.read()
	turns := objects(s.transcript["turns"])
	if len(turns) == 0 {
		return turnChanges{}
	}
	turn := turns[len(turns)-1]
	id := str(turn, "id")
	if active := str(s.selected, "activeTurnId"); active != "" && active != id {
		return turnChanges{}
	}
	for _, m := range s.outgoing[s.key()] {
		if m.PreviousTurn == id && m.Status != "failed" {
			return turnChanges{}
		}
	}
	return changesForTurn(turn)
}

func diffCount(cx *core.Scope, value string, added bool) core.Text {
	t := label(cx, value, 13, false)
	t.Style.FlexShrink = core.Shrink(0)
	t.StyleFunc = func() core.Style {
		if cx.Dark() {
			return core.Style{Color: choose(added, core.RGB(0x7ed49c), core.RGB(0xff9298))}
		}
		return core.Style{Color: choose(added, core.RGB(0x207244), core.RGB(0xb13848))}
	}
	return t
}

func (s *State) changeChip(cx *core.Scope) core.Node {
	changes := core.NewMemoFunc(cx, s.latestChanges, sameChanges)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		c := changes.Get()
		n, a, d, complete := c.counts()
		if n == 0 {
			return nil
		}
		title := locales.ChangedFiles(cx, n)
		v := button(cx, "turn-changes-"+c.turn, title, nil, "ghost", func() {
			s.reviewChanges = c
			s.dialog.Set("code-changes")
		}).(core.View)
		v.Style.AlignSelf = core.AlignCenter
		v.Style.CornerRadius = 24
		v.Style.Padding = core.Symmetric(5, 14)
		v.Style.MinHeight = core.Pt(choose(cx.Env().Desktop(), core.Points(36), core.Points(44)))
		normal := v.StyleFunc
		v.StyleFunc = func() core.Style {
			return normal().Merge(floatingPillSurface(cx))
		}
		if complete {
			v.Children = append(v.Children, diffCount(cx, fmt.Sprintf("+%d", a), true), diffCount(cx, fmt.Sprintf("−%d", d), false))
			v.Label = title + " · " + locales.ChangedLines(cx, a, d)
		}
		return v
	})
}

func relativeChangePath(path, cwd string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	root := strings.TrimRight(strings.ReplaceAll(cwd, "\\", "/"), "/")
	if root != "" {
		return strings.TrimPrefix(path, root+"/")
	}
	return path
}

func (s *State) codeChangesDialog(cx *core.Scope, close func()) core.Node {
	initial := s.reviewChanges
	cx.Cleanup(func() {
		if s.reviewChanges.turn == initial.turn {
			s.reviewChanges = turnChanges{}
		}
	})
	session := s.key()
	cwd := str(s.selected, "cwd")
	current := core.NewMemoFunc(cx, func() turnChanges {
		latest := s.latestChanges()
		if s.key() != session {
			return turnChanges{}
		}
		return latest
	}, sameChanges)
	cx.Effect(func() {
		s.read()
		if c := current.Get(); c.turn != initial.turn || len(c.files) == 0 {
			cx.Post(func() {
				if s.dialog.GetUntracked() == "code-changes" && s.reviewChanges.turn == initial.turn {
					close()
				}
			})
		}
	})
	title := func() string { n, _, _, _ := current.Get().counts(); return locales.ChangedFiles(cx, n) }
	header := dynamicText(cx, title, 17, false)
	header.Role = core.RoleHeader
	header.Style.FontWeight = core.FontWeightSemibold
	header.Style.TextAlign = core.TextAlignCenter
	ref := &diff.Ref{}
	paths := core.NewMemoFunc(cx, func() map[string]codediff.File {
		out := map[string]codediff.File{}
		bodies := map[string]*strings.Builder{}
		for _, f := range current.Get().files {
			key := relativeChangePath(f.Path, cwd)
			v := out[key]
			v.Path = key
			if f.From != "" {
				v.From = relativeChangePath(f.From, cwd)
			}
			v.Added += f.Added
			v.Deleted += f.Deleted
			v.Unavailable = v.Unavailable || f.Unavailable
			if bodies[key] == nil {
				bodies[key] = new(strings.Builder)
			}
			bodies[key].WriteString(f.Hunks)
			out[key] = v
		}
		for key, body := range bodies {
			v := out[key]
			v.Hunks = body.String()
			out[key] = v
		}
		return out
	}, nil)
	order := core.NewMemoFunc(cx, func() []string {
		var keys []string
		seen := map[string]bool{}
		for _, f := range current.Get().files {
			key := relativeChangePath(f.Path, cwd)
			if !seen[key] {
				keys = append(keys, key)
				seen[key] = true
			}
		}
		return keys
	}, slices.Equal)
	filePatch := func(key string) string {
		return fmt.Sprintf("diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", key, key, key, key) + paths.Get()[key].Hunks
	}
	patch := core.NewMemo(cx, func() string {
		var b strings.Builder
		for _, key := range order.Get() {
			b.WriteString(filePatch(key))
		}
		return b.String()
	})
	selectedFile := core.NewSignal(cx, "")
	diffView := uidiff.View{TestID: "code-diff", Ref: ref, Patch: patch.Get, Unified: true, Inline: diff.InlineWordAlt, SoftWrap: true, Selectable: true, Style: fill, SeparatorHeight: 40}
	diffView.RenderFileHeader = func(cx *core.Scope, f diff.File) core.Node {
		file := paths.Get()[f.Path]
		header := changeFileButton(cx, file, !f.Collapsed, func() { ref.ToggleFile(f.Path) })
		if file.Hunks == "" {
			return header
		}
		return core.View{Style: core.Style{Direction: core.Row, Width: core.Pct(100), AlignItems: core.AlignCenter}, Children: []core.Node{
			core.View{Style: fill, Children: []core.Node{header}},
			labelledIconButton(cx, "diff-select-"+f.Path, locales.SelectCode(cx), lucide.TextCursorInput, func() { selectedFile.Set(f.Path) }),
		}}
	}
	showSource := func() bool { return selectedFile.Get() != "" && paths.Get()[selectedFile.Get()].Hunks != "" }
	diffView.StyleFunc = func() core.Style {
		return core.Style{Display: choose(showSource(), core.DisplayNone, core.DisplayFlex)}
	}
	view := core.Group{selectableDiff{diffView}, core.Show{When: showSource, Then: func(cx *core.Scope) core.Node {
		path := selectedFile.Get()
		return diffSourceView(cx, path, func() string { return paths.Get()[path].Hunks }, func() { selectedFile.Set("") })
	}}}
	open := core.NewSignal(cx, true)
	if ui.Touch(cx) {
		sheet := bottomSheet(cx, base.Sheet{TestID: "dialog-code-changes", Label: title(), Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) }, OnClose: close, Children: []core.Node{header, view}})
		sheet.PopupStyleFunc = func() core.Style {
			st := bottomSheetStyle(cx)
			st.Height = st.MaxHeight
			st.Padding.Left = 0
			st.Padding.Right = 0
			return st
		}
		return sheet
	}
	return base.Dialog{TestID: "dialog-code-changes", LabelFunc: title, Open: func() bool { return true }, OnOpenChange: func(v bool, _ base.Reason) {
		if !v {
			close()
		}
	}, BackdropStyle: sheetBackdrop, PopupStyleFunc: func() core.Style {
		return core.Style{Width: core.Pt(min(960, cx.Env().Window().Width-32)), Height: core.Pt(cx.Env().Window().Height * .88), Background: palette(cx).background, CornerRadius: 14, Overflow: core.Hidden}
	}, Children: []core.Node{core.View{Style: core.Style{Direction: core.Row, Padding: core.Symmetric(8, 14), AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween}, Children: []core.Node{header, dialogCloseButton(cx, "diff-close", close)}}, view}}
}

func changeFileButton(cx *core.Scope, f codediff.File, expanded bool, toggle func()) core.Node {
	title := f.Path
	if f.From != "" {
		title = f.From + " → " + title
	}
	name := label(cx, title, 13, false)
	name.MaxLines = 2
	name.Style.FlexShrink = core.Shrink(1)
	name.Style.FlexGrow = 1
	name.Style.MinWidth = core.Pt(0)
	name.Style.FontWeight = core.FontWeightSemibold
	children := []core.Node{glyph(cx, choose(expanded, lucide.ChevronDown, lucide.ChevronRight), 14), name}
	if f.Unavailable {
		children = append(children, label(cx, locales.DiffUnavailable(cx), 11, true))
	} else {
		children = append(children, diffCount(cx, fmt.Sprintf("+%d", f.Added), true), diffCount(cx, fmt.Sprintf("−%d", f.Deleted), false))
	}
	return base.Button{Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff}, TestID: "diff-file-" + f.Path, Label: title, Expanded: func() bool { return expanded }, OnPress: func(core.PressEvent) { toggle() }, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Width: core.Pct(100), Height: core.Pt(40), Padding: core.Symmetric(0, 12)}, StyleFunc: func() core.Style { return pressStyle(cx) }, Children: children}
}

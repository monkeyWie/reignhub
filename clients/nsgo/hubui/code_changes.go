package hubui

import (
	"context"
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

const (
	diffAutoLoadFileBytes  int64 = 128 << 10
	diffAutoLoadTotalBytes int64 = 512 << 10
	diffMaxConcurrentLoads       = 3
)

type turnChanges struct {
	turn  string
	files []codediff.File
}

type diffAssetRef struct {
	id, sha256 string
	size       int64
}

type diffSegment struct {
	hunks string
	ref   *diffAssetRef
}

type mergedDiffFile struct {
	codediff.File
	segments     []diffSegment
	refSignature string
	totalRefSize int64
	hasRefs      bool
}

func fileChanges(item Object) []codediff.File {
	var files []codediff.File
	for _, f := range objects(item["fileChanges"]) {
		if path := str(f, "path"); codediff.ValidPath(path) {
			files = append(files, codediff.File{
				Path:        path,
				From:        str(f, "from"),
				Hunks:       str(f, "hunks"),
				Added:       int(number(f, "added")),
				Deleted:     int(number(f, "deleted")),
				AssetID:     str(f, "assetId"),
				AssetSize:   number(f, "assetSize"),
				AssetSHA256: str(f, "assetSha256"),
				Unavailable: flag(f, "unavailable"),
			})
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
	// If a cached tail split a long turn without a turnDiff summary, include
	// any earlier pages of the same turn already loaded in historyPrefix so
	// switching sessions does not undercount before host sync completes.
	if len(s.historyPrefix.pages) > 0 && !turnHasSummaryDiff(turn) {
		var prefixItems []Object
		for _, page := range s.historyPrefix.pages {
			for _, pt := range objects(page.Transcript["turns"]) {
				if str(pt, "id") == id {
					prefixItems = append(prefixItems, objects(pt["items"])...)
				}
			}
		}
		if len(prefixItems) > 0 {
			combined := copyObject(turn)
			combined["items"] = append(prefixItems, objects(turn["items"])...)
			return changesForTurn(combined)
		}
	}
	return changesForTurn(turn)
}

func turnHasSummaryDiff(turn Object) bool {
	for _, item := range presentationItems(turn) {
		if str(item, "type") == "turnDiff" {
			return true
		}
	}
	return false
}

func diffCount(cx *core.Scope, value string, added bool, size core.Points) core.Text {
	t := label(cx, value, size, false)
	t.Style.FlexShrink = core.Shrink(0)
	t.StyleFunc = func() core.Style {
		if cx.Dark() {
			return core.Style{Color: choose(added, core.RGB(0x7ed49c), core.RGB(0xff9298))}
		}
		return core.Style{Color: choose(added, core.RGB(0x207244), core.RGB(0xb13848))}
	}
	return t
}

func (s *State) changeBar(cx *core.Scope) core.Node {
	changes := core.NewMemoFunc(cx, s.latestChanges, sameChanges)
	compact := core.NewMemo(cx, func() bool {
		return s.narrowLayout() || isMobile(cx) || !cx.Env().Desktop()
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		c := changes.Get()
		n, a, d, complete := c.counts()
		if n == 0 {
			return nil
		}
		slim := compact.Get()
		title := locales.ChangedFiles(cx, n)
		fontSize := choose(slim, core.Points(12), 13)
		v := button(cx, "turn-changes-"+c.turn, title, nil, "ghost", func() {
			s.reviewChanges = c
			s.dialog.Set("code-changes")
		}).(core.View)
		v.Desktop.WindowDrag = core.WindowDragOff
		v.Style.AlignSelf = core.AlignCenter
		v.Style.CornerRadius = choose(slim, core.Points(16), 24)
		v.Style.Gap = choose(slim, core.Points(6), 8)
		v.Style.Padding = choose(slim, core.Symmetric(3, 11), core.Symmetric(5, 14))
		v.Style.MinHeight = core.Pt(choose(slim, core.Points(28), 36))
		if slim && len(v.Children) > 0 {
			if txt, ok := v.Children[0].(core.Text); ok {
				txt.Style.FontSize = fontSize
				txt.Style.LineHeight = 16
				v.Children[0] = txt
			}
		}
		normal := v.StyleFunc
		v.StyleFunc = func() core.Style {
			if slim {
				p := palette(cx)
				st := normal()
				if cx.Env().IncreaseContrast() {
					return st.Merge(core.Style{Background: p.elevated, BorderWidth: 1, BorderColor: p.mutedText})
				}
				return st.Merge(core.Style{
					Background:  p.muted.Faded(choose(cx.Dark(), float32(.52), float32(.55))),
					BorderWidth: 1,
					BorderColor: p.border.Faded(.42),
				})
			}
			return normal().Merge(floatingPillSurface(cx))
		}
		if complete {
			v.Children = append(v.Children, diffCount(cx, fmt.Sprintf("+%d", a), true, fontSize), diffCount(cx, fmt.Sprintf("−%d", d), false, fontSize))
			v.Label = title + " · " + locales.ChangedLines(cx, a, d)
		}
		pad := choose(slim, core.Edges{Top: 4, Bottom: 0, Left: 10, Right: 10}, core.Edges{Top: 6, Bottom: 2, Left: 18, Right: 18})
		return core.View{TestID: "turn-changes-bar", Style: core.Style{Width: core.Pct(100), AlignItems: core.AlignCenter, FlexShrink: core.NoShrink, Padding: pad}, Children: []core.Node{v}}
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

func diffAttachmentObject(ref diffAssetRef) Object {
	return Object{
		"id":     ref.id,
		"name":   "diff.patch",
		"mime":   "text/x-diff; charset=utf-8",
		"kind":   "diff",
		"state":  "ready",
		"size":   ref.size,
		"sha256": ref.sha256,
	}
}

func (s *State) codeChangesDialog(cx *core.Scope, close func()) core.Node {
	initial := s.reviewChanges
	dialogCtx, cancelLoads := context.WithCancel(s.ctx)
	cx.Cleanup(func() {
		cancelLoads()
		if s.reviewChanges.turn == initial.turn {
			s.reviewChanges = turnChanges{}
		}
	})
	target := s.target
	providerID := str(s.selected, "providerId")
	sessionID := str(s.selected, "id")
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

	paths := core.NewMemoFunc(cx, func() map[string]mergedDiffFile {
		out := map[string]mergedDiffFile{}
		bodies := map[string]*strings.Builder{}
		sigs := map[string]*strings.Builder{}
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
			if f.AssetID != "" {
				r := diffAssetRef{id: f.AssetID, sha256: f.AssetSHA256, size: f.AssetSize}
				v.segments = append(v.segments, diffSegment{ref: &r})
				v.hasRefs = true
				v.totalRefSize += f.AssetSize
				if sigs[key] == nil {
					sigs[key] = new(strings.Builder)
				}
				sigs[key].WriteString(r.id)
				sigs[key].WriteByte('|')
			} else if f.Hunks != "" {
				v.segments = append(v.segments, diffSegment{hunks: f.Hunks})
				if bodies[key] == nil {
					bodies[key] = new(strings.Builder)
				}
				bodies[key].WriteString(f.Hunks)
			}
			out[key] = v
		}
		for key, v := range out {
			if body := bodies[key]; body != nil && !v.hasRefs {
				v.Hunks = body.String()
			}
			if sig := sigs[key]; sig != nil {
				v.refSignature = sig.String()
			}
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

	// Separate header loading-status updates from patch updates so starting a
	// spinner never forces DiffView to re-parse unaffected files.
	type loadedEntry struct {
		signature string
		hunks     string
	}
	loaded := map[string]loadedEntry{}
	loading := map[string]string{}
	loadErr := map[string]string{}
	statusRev := core.NewSignal(cx, 0)
	patchRev := core.NewSignal(cx, 0)
	sem := make(chan struct{}, diffMaxConcurrentLoads)
	autoStarted := map[string]string{}

	resolvedHunks := func(key string) string {
		mf := paths.Get()[key]
		if !mf.hasRefs {
			return mf.Hunks
		}
		_ = patchRev.Get()
		if entry, ok := loaded[key]; ok && entry.signature == mf.refSignature {
			return entry.hunks
		}
		return ""
	}
	resolvedHunksUntracked := func(key string) string {
		mf := paths.GetUntracked()[key]
		if !mf.hasRefs {
			return mf.Hunks
		}
		if entry, ok := loaded[key]; ok && entry.signature == mf.refSignature {
			return entry.hunks
		}
		return ""
	}

	loadFile := func(key string, expandOnReady bool) {
		mf, ok := paths.GetUntracked()[key]
		if !ok || !mf.hasRefs || mf.Unavailable {
			return
		}
		sig := mf.refSignature
		if entry, done := loaded[key]; done && entry.signature == sig {
			if expandOnReady {
				ref.ExpandFile(key)
			}
			return
		}
		if loading[key] == sig {
			return
		}
		loading[key] = sig
		delete(loadErr, key)
		statusRev.Set(statusRev.GetUntracked() + 1)
		segments := slices.Clone(mf.segments)
		go func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-dialogCtx.Done():
				return
			}
			var combined strings.Builder
			for _, seg := range segments {
				if seg.ref == nil {
					combined.WriteString(seg.hunks)
					continue
				}
				b, err := s.attachmentBytes(dialogCtx, target, providerID, sessionID, diffAttachmentObject(*seg.ref), false)
				if err != nil {
					if dialogCtx.Err() != nil {
						return
					}
					s.cx.Post(func() {
						if dialogCtx.Err() != nil || loading[key] != sig {
							return
						}
						delete(loading, key)
						loadErr[key] = err.Error()
						statusRev.Set(statusRev.GetUntracked() + 1)
					})
					return
				}
				combined.Write(b)
			}
			body := combined.String()
			s.cx.Post(func() {
				if dialogCtx.Err() != nil || loading[key] != sig {
					return
				}
				delete(loading, key)
				delete(loadErr, key)
				loaded[key] = loadedEntry{signature: sig, hunks: body}
				statusRev.Set(statusRev.GetUntracked() + 1)
				patchRev.Set(patchRev.GetUntracked() + 1)
				if expandOnReady {
					ref.ExpandFile(key)
				}
			})
		}()
	}

	cx.Effect(func() {
		keys := order.Get()
		byPath := paths.Get()
		var budget = diffAutoLoadTotalBytes
		for _, key := range keys {
			mf := byPath[key]
			if !mf.hasRefs || mf.Unavailable {
				continue
			}
			if mf.totalRefSize > diffAutoLoadFileBytes || mf.totalRefSize > budget {
				continue
			}
			budget -= mf.totalRefSize
			if autoStarted[key] == mf.refSignature {
				continue
			}
			autoStarted[key] = mf.refSignature
			loadFile(key, false)
		}
	})

	filePatch := func(key string) string {
		return fmt.Sprintf("diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", key, key, key, key) + resolvedHunks(key)
	}
	patch := core.NewMemo(cx, func() string {
		_ = patchRev.Get()
		var b strings.Builder
		for _, key := range order.Get() {
			b.WriteString(filePatch(key))
		}
		return b.String()
	})
	selectedFile := core.NewSignal(cx, "")
	diffView := uidiff.View{TestID: "code-diff", Ref: ref, Patch: patch.Get, Unified: true, Inline: diff.InlineWordAlt, SoftWrap: true, Selectable: true, Style: fill, SeparatorHeight: 40}
	diffView.RenderFileHeader = func(cx *core.Scope, f diff.File) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			_ = statusRev.Get()
			mf := paths.Get()[f.Path]
			hunks := resolvedHunks(f.Path)
			isLoading := mf.hasRefs && loading[f.Path] == mf.refSignature
			hasError := mf.hasRefs && loadErr[f.Path] != ""
			deferred := mf.hasRefs && hunks == "" && !mf.Unavailable
			expanded := !f.Collapsed && !deferred
			toggle := func() {
				if deferred {
					loadFile(f.Path, true)
					return
				}
				ref.ToggleFile(f.Path)
			}
			headerBtn := changeFileButton(cx, mf.File, expanded, isLoading, hasError, toggle, func() { loadFile(f.Path, true) })
			if hunks == "" {
				return headerBtn
			}
			return core.View{Style: core.Style{Direction: core.Row, Width: core.Pct(100), AlignItems: core.AlignCenter}, Children: []core.Node{
				core.View{Style: fill, Children: []core.Node{headerBtn}},
				labelledIconButton(cx, "diff-select-"+f.Path, locales.SelectCode(cx), lucide.TextCursorInput, func() { selectedFile.Set(f.Path) }),
			}}
		})
	}
	showSource := func() bool { return selectedFile.Get() != "" && resolvedHunks(selectedFile.Get()) != "" }
	diffView.StyleFunc = func() core.Style {
		return core.Style{Display: choose(showSource(), core.DisplayNone, core.DisplayFlex)}
	}
	view := core.Group{selectableDiff{diffView}, core.Show{When: showSource, Then: func(cx *core.Scope) core.Node {
		path := selectedFile.Get()
		return diffSourceView(cx, path, func() string { return resolvedHunksUntracked(path) }, func() { selectedFile.Set("") })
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

func changeFileButton(cx *core.Scope, f codediff.File, expanded, loading, hasError bool, toggle, retry func()) core.Node {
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
	if loading {
		children = append(children, actionSpinner(cx, "diff-loading-"+f.Path, locales.ReadingEllipsis(cx), false, 14))
	}
	if f.Unavailable {
		children = append(children, label(cx, locales.DiffUnavailable(cx), 11, true))
	} else {
		children = append(children, diffCount(cx, fmt.Sprintf("+%d", f.Added), true, 13), diffCount(cx, fmt.Sprintf("−%d", f.Deleted), false, 13))
	}
	btn := base.Button{Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff}, TestID: "diff-file-" + f.Path, Label: title, Expanded: func() bool { return expanded }, OnPress: func(core.PressEvent) { toggle() }, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Width: core.Pct(100), Height: core.Pt(40), Padding: core.Symmetric(0, 12)}, StyleFunc: func() core.Style { return pressStyle(cx) }, Children: children}
	if !hasError {
		return btn
	}
	retryBtn := contextualIconButton(cx, "diff-retry-"+f.Path, locales.For(cx).NetworkRetry(), lucide.RotateCw, retry)
	return core.View{Style: core.Style{Direction: core.Row, Width: core.Pct(100), AlignItems: core.AlignCenter}, Children: []core.Node{
		core.View{Style: fill, Children: []core.Node{btn}},
		retryBtn,
	}}
}

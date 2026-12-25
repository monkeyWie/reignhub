package hubui

import (
	"errors"
	"io"
	"os"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func attachmentSizeNotice() string { return locales.Current().AttachmentSizeLimitNotice() }

func (s *State) attachmentDropArea(cx *core.Scope, children []core.Node) core.Node {
	area := core.View{Style: fill.Merge(core.Style{FlexBasis: core.Pt(0)}), Children: children}
	if isMobile(cx) && !isWeb() {
		return area
	}
	dragging := core.NewSignal(cx, false)
	area.OnFileDragEnter = func() { dragging.Set(true) }
	area.OnFileDragLeave = func() { dragging.Set(false) }
	area.OnFileDrop = func(uris []string) {
		dragging.Set(false)
		s.drop(uris)
	}
	area.Children = append(area.Children, core.Show{When: func() bool {
		return dragging.Get() && s.canImportAttachments()
	}, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "attachment-drop-hint", PointerEvents: core.PointerEventsNone,
			Style: core.Style{Position: core.Absolute, Left: core.Pt(4), Right: core.Pt(4), Top: core.Pt(4), Bottom: core.Pt(4),
				ZIndex: 2, CornerRadius: 12, BorderWidth: 2, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			StyleFunc: func() core.Style {
				c := palette(cx)
				return core.Style{BorderColor: c.brand, Background: c.background.Faded(.9)}
			},
			Children: []core.Node{label(cx, locales.For(cx).DropAttachments(), 16, false)}}
	}})
	return area
}

func (s *State) canImportAttachments() bool {
	return s.selected != nil && s.connected() && s.draftReady() && !s.bindingProject() && s.sessionWriteAccess() != writeLocked
}

func (s *State) chooseFiles(cx *core.Scope) {
	owner, generation := s.key(), s.sessionGeneration
	cx.PickFiles(core.PickFilesOptions{Multiple: true, Limit: 16}, func(files []core.File, err error) {
		if owner != s.key() || generation != s.sessionGeneration {
			return
		}
		if err != nil {
			s.error = err.Error()
			s.changed()
			return
		}
		s.importAttachmentFiles(len(files), func(i int) (core.File, error) { return files[i], nil }, nil)
	})
}

func (s *State) drop(uris []string) {
	if len(uris) == 0 {
		return
	}
	s.importAttachmentFiles(len(uris), func(i int) (core.File, error) { return droppedFile(uris[i]) }, func() { releaseDroppedFiles(uris) })
}

// Read each batch in order. Reserve its slots until each file enters the draft
// so submitting or dropping a second batch cannot outrun a slow file read.
func (s *State) importAttachmentFiles(count int, fileAt func(int) (core.File, error), done func()) {
	key, generation := s.key(), s.sessionGeneration
	if count > 0 && !s.canImportAttachments() {
		s.showNotice(s.messages().AttachmentsUnavailable())
		count = 0
	}
	slots := max(0, 16-len(s.uploads)-s.attachmentReads[key])
	if count > slots {
		count = slots
		s.error = attachmentSizeNotice()
		s.changed()
	}
	if count == 0 {
		if done != nil {
			done()
		}
		return
	}
	if s.attachmentReads == nil {
		s.attachmentReads = make(map[string]int)
	}
	s.attachmentReads[key] += count
	s.changed()
	go func() {
		if done != nil {
			defer done()
		}
		accepted := make(chan bool, 1)
		for i := range count {
			file, err := fileAt(i)
			var data []byte
			if err == nil {
				data, err = readAttachmentFile(file)
			}
			s.cx.Post(func() {
				current := key == s.key() && generation == s.sessionGeneration
				available := current && s.canImportAttachments()
				if available {
					s.attachmentReads[key]--
					if err != nil {
						s.error = err.Error()
					} else {
						s.addUpload(file.Name, file.MIME, data)
					}
				} else {
					s.attachmentReads[key] -= count - i
					if current {
						s.showNotice(s.messages().AttachmentsUnavailable())
					}
				}
				if s.attachmentReads[key] == 0 {
					delete(s.attachmentReads, key)
				}
				s.changed()
				accepted <- available
			})
			select {
			case ok := <-accepted:
				if !ok {
					return
				}
			case <-s.ctx.Done():
				return
			}
		}
	}()
}

func readAttachmentFile(file core.File) ([]byte, error) {
	if file.Path != "" && file.Opener == nil {
		info, err := os.Stat(file.Path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New(locales.Current().SelectRegularFile())
		}
		file.Size = info.Size()
	}
	const limit = 50 << 20
	if file.Size > limit {
		return nil, errors.New(attachmentSizeNotice())
	}
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if len(data) > limit {
		return nil, errors.New(attachmentSizeNotice())
	}
	return data, err
}

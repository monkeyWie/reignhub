package hubui

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/pkg/messagecontent"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/internal/readretry"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
)

type Upload struct {
	Name, MIME, ID, Status, Error string
	SHA256                        string
	Data                          []byte
	Sent                          int64
	Target, Provider, Session     string
	cancelled                     atomic.Bool
	cancel                        context.CancelFunc
	active                        bool
	finished                      func(error)
}

func hashBytes(b []byte) string { v := sha256.Sum256(b); return hex.EncodeToString(v[:]) }
func base64URL(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func (s *State) paste(cx *core.Scope, e core.PasteEvent) {
	for _, f := range e.Files {
		name := f.Name
		if name == "" {
			name = "clipboard.png"
		}
		s.addUpload(name, f.MIME, f.Data)
	}
	s.drop(e.URIs)
}
func attachmentLimitError(capabilities Object, mime string, data []byte) string {
	if capabilities != nil {
		image := strings.HasPrefix(mime, "image/") || strings.HasPrefix(http.DetectContentType(data), "image/")
		if image && !flag(capabilities, "imageInput") || !image && !flag(capabilities, "fileInput") {
			return "此 Agent 不支持这种附件类型"
		}
		if limit := number(capabilities, "maxAttachmentBytes"); limit > 0 && int64(len(data)) > limit {
			return fmt.Sprintf("此 Agent 的单个附件上限为 %d MiB", limit/(1<<20))
		}
	}
	return ""
}
func (s *State) addUpload(name, mime string, data []byte) {
	if s.selected == nil || !s.connected() || !s.draftReady() || s.bindingProject() {
		return
	}
	if reason := attachmentLimitError(s.agentCapabilities(), mime, data); reason != "" {
		s.error = reason
		s.changed()
		return
	}
	total := 0
	for _, u := range s.uploads {
		total += len(u.Data)
	}
	if len(data) > 50<<20 || total+len(data) > 100<<20 || len(s.uploads) >= 16 {
		s.error = attachmentSizeNotice
		s.changed()
		return
	}
	u := &Upload{Name: name, MIME: mime, Data: data, Status: "queued", Target: s.target, Provider: str(s.selected, "providerId"), Session: str(s.selected, "id")}
	s.uploads = append(s.uploads, u)
	s.persistDraft()
	s.changed()
	s.upload(u)
}

// All drafts share one FIFO, so navigation cannot bypass the concurrency bound.
func (s *State) upload(u *Upload) {
	if u.active || u.cancelled.Load() || u.Status == "ready" {
		return
	}
	if bitmapInput(u.Data) {
		s.prepareBitmapUpload(u)
		return
	}
	if u.Provider == projectDraftProvider {
		u.Status = "ready"
		s.changed()
		return
	}
	for _, queued := range s.uploadQueue {
		if queued == u {
			return
		}
	}
	u.Status, u.Error = "queued", ""
	s.uploadQueue = append(s.uploadQueue, u)
	s.pumpUploads()
	s.changed()
}
func (s *State) pumpUploads() {
	for s.uploadActive < 2 && len(s.uploadQueue) > 0 {
		u := s.uploadQueue[0]
		s.uploadQueue = s.uploadQueue[1:]
		if u.cancelled.Load() {
			continue
		}
		if u.ID == "" {
			var id [32]byte
			if _, err := rand.Read(id[:]); err != nil {
				u.Status, u.Error = "failed", err.Error()
				if u.finished != nil {
					u.finished(err)
				}
				continue
			}
			u.ID = hex.EncodeToString(id[:])
		}
		ctx, cancel := context.WithCancel(s.ctx)
		u.cancel, u.active, u.Status = cancel, true, "preparing"
		s.uploadActive++
		go s.runUpload(ctx, u)
	}
}
func (s *State) runUpload(ctx context.Context, u *Upload) {
	id := u.ID
	generation := s.cacheGeneration.Load()
	mime := u.MIME
	sum := hashBytes(u.Data)
	// Only these scoped, idempotent file operations may replay after a lost ACK.
	// Never apply this retry policy to Agent send/steer or other mutations.
	call := func(method string, p Object) (Object, error) {
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			request, stop := context.WithTimeout(ctx, 15*time.Second)
			v, e := rpc(request, s.api, u.Target, u.Provider, u.Session, method, Object{"params": p})
			stop()
			if e == nil {
				return object(v), nil
			}
			err = e
			if attempt < 2 {
				timer := time.NewTimer(time.Duration(attempt+1) * 300 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
			}
		}
		return nil, err
	}
	r, err := call("attachment.begin", Object{"id": id, "name": u.Name, "size": len(u.Data), "sha256": sum})
	offset := number(r, "offset")
	if err == nil && (str(r, "id") != id || offset < 0 || offset > int64(len(u.Data))) {
		err = fmt.Errorf("上传偏移无效")
	}
	chunkSize := int64(4 << 10)
	for err == nil && offset < int64(len(u.Data)) && ctx.Err() == nil {
		s.cx.Post(func() {
			if !u.cancelled.Load() {
				u.Status = "uploading"
				s.changed()
			}
		})
		end := min(offset+chunkSize, int64(len(u.Data)))
		started := time.Now()
		r, err = call("attachment.write", Object{"id": id, "offset": offset, "data": base64.StdEncoding.EncodeToString(u.Data[offset:end])})
		if err != nil {
			break
		}
		next := number(r, "offset")
		if next != end {
			err = fmt.Errorf("上传偏移无效")
			break
		}
		offset = next
		progress := offset
		s.cx.Post(func() {
			if !u.cancelled.Load() {
				u.Sent = progress
				s.changed()
			}
		})
		elapsed := time.Since(started)
		if elapsed < 500*time.Millisecond {
			chunkSize = min(chunkSize*2, 48<<10)
		} else if elapsed > 2*time.Second {
			chunkSize = max(chunkSize/2, 4<<10)
		}
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil {
		s.cx.Post(func() {
			if !u.cancelled.Load() {
				u.Status = "verifying"
				s.changed()
			}
		})
		r, err = call("attachment.finish", Object{"id": id})
		a := object(r["attachment"])
		if err == nil && (str(a, "id") != id || str(a, "sha256") != sum || number(a, "size") != int64(len(u.Data))) {
			err = fmt.Errorf("上传结果校验失败")
		}
		if err == nil && str(a, "kind") == "image" {
			if detected := str(a, "mime"); strings.HasPrefix(detected, "image/") {
				mime = detected
			}
			if u.Target != "" && u.Target != control.LocalTarget {
				// The confirmed message can use another host ID for these bytes.
				// Seed the same scoped original used by previews and downloads.
				write, stop := context.WithTimeout(ctx, 3*time.Second)
				_ = s.putAttachmentCache(write, generation, u.Target, originalImageKey(u.Provider, u.Session, sum), u.Data)
				stop()
			}
		}
	}
	if u.cancelled.Load() {
		cleanup, stop := context.WithTimeout(s.ctx, 3*time.Second)
		_, _ = rpc(cleanup, s.api, u.Target, u.Provider, u.Session, "attachment.abort", Object{"params": Object{"id": id}})
		stop()
	}
	s.cx.Post(func() {
		u.cancel()
		u.cancel, u.active = nil, false
		s.uploadActive--
		if !u.cancelled.Load() {
			u.Sent = offset
			if err != nil {
				u.Status, u.Error = "failed", err.Error()
			} else {
				u.Status, u.SHA256, u.MIME = "ready", sum, mime
			}
		}
		s.pumpUploads()
		if u.finished != nil {
			u.finished(err)
			u.finished = nil
		}
		s.changed()
	})
}
func (s *State) uploadPreviews(cx *core.Scope) core.Node {
	rows := core.Each(func() []*Upload { s.read(); return s.uploads }, func(u *Upload) *Upload { return u }, func(cx *core.Scope, get func() *Upload, _ func() int) core.Node {
		u := get()
		remove := func() {
			if s.bindingProject() {
				return
			}
			u.cancelled.Store(true)
			if u.cancel != nil {
				u.cancel()
			}
			for i, v := range s.uploads {
				if v == u {
					s.uploads = append(s.uploads[:i], s.uploads[i+1:]...)
					break
				}
			}
			s.persistDraft()
			s.changed()
		}
		// Bytes and metadata are immutable for this keyed upload. Only progress
		// changes; remounting the image on every poll restarts native decoding.
		var tile core.Node = chat.Attachment{Label: u.Name, Detail: fmt.Sprintf("%.1f KB", float64(len(u.Data))/1024), RemoveLabel: locales.For(cx).RemoveAttachment(), OnRemove: remove}
		isImage := strings.HasPrefix(u.MIME, "image/") || strings.HasPrefix(http.DetectContentType(u.Data), "image/")
		if isImage {
			unreadable := core.NewSignal(cx, bitmapInput(u.Data))
			image := core.Image{TestID: "upload-image-" + u.Name, Label: u.Name, Source: core.ImageSource{Data: u.Data}, ResizeMode: core.Cover,
				Style: core.Style{Width: core.Pct(100), Height: core.Pct(100)}, OnError: func(error) { unreadable.Set(true) }}
			preview := core.View{TestID: "preview-upload-" + u.Name, Role: core.RoleButton, Label: "预览图片 " + u.Name, Disabled: unreadable.Get,
				Tooltip: tooltipCard(cx, dynamicText(cx, func() string {
					if unreadable.Get() {
						return "图片暂时无法预览"
					}
					return u.Name
				}, 12, false)),
				OnPress: func(core.PressEvent) { s.previewDraftImage(u) }, Style: core.Style{Width: core.Pt(64), Height: core.Pt(64), CornerRadius: 8, Overflow: core.Hidden},
				StyleFunc: func() core.Style { return pressStyle(cx).Merge(core.Style{Background: palette(cx).muted}) }, Children: []core.Node{
					core.Show{When: func() bool { return !unreadable.Get() }, Then: func(*core.Scope) core.Node { return image }},
					core.Show{When: unreadable.Get, Then: func(cx *core.Scope) core.Node {
						return core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: []core.Node{glyph(cx, lucide.Image, 20)}}
					}},
				}}
			removeButton := contextualIconButton(cx, "remove-upload-"+u.Name, locales.For(cx).RemoveAttachment(), lucide.X, remove)
			removeButton.Style.Padding = core.All(5)
			removeButton.Children = []core.Node{core.View{Style: core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 10, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).elevated} }, Children: []core.Node{core.Icon{SVG: lucide.X(), Style: core.Style{Width: core.Pt(12), Height: core.Pt(12)}}}}}
			actions := core.View{TestID: "upload-actions-" + u.Name,
				Style:     core.Style{Position: core.Absolute, Top: core.Pt(-6), Right: core.Pt(-6)},
				StyleFunc: func() core.Style { return contextualAffordance(cx, "draft-image", false) },
				Children:  []core.Node{removeButton}}
			var items []core.Node
			if cx.Env().Desktop() && !s.mobileClient {
				copyError := core.NewSignal(cx, "")
				preview.Children = append(preview.Children, imageCopyErrorIndicator(cx, copyError))
				items = append(items, copyImageMenuItem(func() { s.copyImage(nil, u.Data, copyError) }))
			}
			tile = ui.ContextMenu{TestID: "upload-menu-" + u.Name,
				Trigger: core.View{Style: core.Style{Group: "draft-image", Width: core.Pt(64), Height: core.Pt(64)}, Children: []core.Node{preview, actions}},
				Children: append(items,
					core.Show{When: func() bool { s.read(); return u.Status == "failed" }, Then: func(cx *core.Scope) core.Node {
						return ui.MenuItem{TestID: "upload-retry-action", Text: locales.For(cx).RetryUpload(), Icon: lucide.RotateCcw, OnSelect: func() { s.upload(u) }}
					}},
					ui.MenuItem{TestID: "upload-remove-action", Text: locales.For(cx).RemoveAttachment(), Icon: lucide.X, OnSelect: remove},
				)}
		}
		state := core.NewMemo(cx, func() string { s.read(); return u.Status })
		status := core.View{TestID: "upload-status-" + u.Name, Style: core.Style{Height: core.Pt(30), Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: core.Shrink(0)}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				status := state.Get()
				if status == "ready" {
					return nil
				}
				messages := locales.For(cx)
				if status == "failed" {
					v := contextualIconButton(cx, "retry-upload-"+u.Name, messages.RetryUpload(), lucide.RotateCcw, func() { s.upload(u) })
					v.Tooltip = tooltipCard(cx, dynamicText(cx, func() string { s.read(); return messages.UploadFailed(u.Error) }, 12, false))
					return v
				}
				value := func() float32 { s.read(); return u.progressPercent() }
				progress := dynamicText(cx, func() string { return i18n.FormatNumberSkeleton(i18n.Language(cx), float64(value())/100, "percent .#") }, 11, true)
				progress.TestID = "upload-progress-" + u.Name
				return core.View{Role: core.RoleStatus, Label: choose(status == "queued", messages.UploadQueued(), messages.Upload()),
					Tooltip: tooltipCard(cx, label(cx, choose(status == "queued", messages.UploadQueued(), messages.Upload()), 12, false)), Children: []core.Node{progress}}
			}),
		}}
		return core.View{TestID: "upload-" + u.Name, Style: core.Style{FlexShrink: core.Shrink(0), MaxWidth: core.Pct(100)}, Children: []core.Node{tile, status}}
	})
	return attachmentStrip(cx, "upload-previews", rows, false)
}

// Short sent strips align with the user bubble. On narrow screens the scroll
// content grows to its intrinsic width so the first and last image are reachable.
func attachmentStrip(cx *core.Scope, id string, tiles core.Node, sent bool) core.Node {
	compact := core.NewMemo(cx, func() bool { return cx.Env().Window().Width < compactBreakpoint })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		alignment := choose(sent, core.JustifyEnd, core.JustifyStart)
		row := core.View{Style: core.Style{Direction: core.Row, Gap: 8, JustifyContent: alignment}, Children: []core.Node{tiles}}
		if sent {
			row.Style.Padding.Bottom = 8
		}
		if compact.Get() {
			row.Style.MinWidth = core.Pct(100)
			return core.Scroll{TestID: id, Horizontal: true, Style: core.Style{Width: core.Pct(100), MinWidth: core.Pt(0)}, Children: []core.Node{row}}
		}
		row.TestID, row.Style.Width, row.Style.Wrap = id, core.Pct(100), core.Wrap
		return row
	})
}

func originalImageKey(provider, session, digest string) string {
	return previewKey(provider, session, "original", digest, "")
}

// The host can assign a new attachment ID when importing an uploaded image.
func previewKey(provider, session, variant, digest, id string) string {
	identity, _ := json.Marshal([]string{provider, session, variant, digest, id})
	return "preview/v2/" + hashBytes(identity)
}

func attachmentCacheKey(provider, session string, a Object, thumbnail bool) string {
	digest := str(a, "sha256")
	if !thumbnail && digest != "" {
		return originalImageKey(provider, session, digest)
	}
	return previewKey(provider, session, fmt.Sprint("thumbnail:", thumbnail), digest, str(a, "id"))
}

func (s *State) imageKey(a Object, thumbnail bool) string {
	return s.target + "|" + attachmentCacheKey(str(s.selected, "providerId"), str(s.selected, "id"), a, thumbnail)
}

func (s *State) attachmentBytes(ctx context.Context, target, p, session string, a Object, thumbnail bool) ([]byte, error) {
	return s.attachmentBytesProgress(ctx, target, p, session, a, thumbnail, nil)
}

// A clear waits for earlier cache writes. Reads already in flight may still
// display their result, but cannot republish it under the cleared generation.
func (s *State) putAttachmentCache(ctx context.Context, generation uint64, target, key string, data []byte) error {
	s.cacheWriteMu.RLock()
	defer s.cacheWriteMu.RUnlock()
	if generation != s.cacheGeneration.Load() || ctx.Err() != nil {
		return context.Canceled
	}
	_, err := s.api.Call(ctx, "client.assetCache.put", Object{"key": key, "data": base64.StdEncoding.EncodeToString(data)}, target, nil)
	return err
}

func (s *State) cachedAttachmentBytes(ctx context.Context, target, key, expectedDigest string) []byte {
	cached, err := s.api.Call(ctx, "client.assetCache.get", Object{"key": key}, target, nil)
	if err != nil || ctx.Err() != nil {
		return nil
	}
	encoded, ok := object(cached)["data"].(string)
	if !ok {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || expectedDigest != "" && hashBytes(b) != expectedDigest {
		return nil
	}
	return b
}

// Read immutable chunks with bounded concurrency, checking every offset and the
// final digest. Progress counts bytes actually received, never queued requests.
func (s *State) attachmentBytesProgress(ctx context.Context, target, p, session string, a Object, thumbnail bool, progress func(int64, int64)) ([]byte, error) {
	key := attachmentCacheKey(p, session, a, thumbnail)
	digest := str(a, "sha256")
	generation := s.cacheGeneration.Load()
	download := progress != nil
	remote := target != "" && target != control.LocalTarget
	preview := remote && digest != "" && (str(a, "kind") == "image" || str(a, "kind") == "visualization" || previewableText(a))
	var b []byte
	if preview && thumbnail {
		if entry := s.cachedAttachmentBytes(ctx, target, key, ""); len(entry) > sha256.Size {
			sum := sha256.Sum256(entry[sha256.Size:])
			if bytes.Equal(sum[:], entry[:sha256.Size]) {
				b = entry[sha256.Size:]
			}
		}
		if len(b) == 0 && digest != "" && str(a, "kind") == "image" && ctx.Err() == nil {
			b = s.cachedAttachmentBytes(ctx, target, originalImageKey(p, session, digest), digest)
		}
	} else if preview {
		b = s.cachedAttachmentBytes(ctx, target, key, digest)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if b != nil {
		if !download && previewableText(a) && !validPreviewText(b) {
			return nil, fmt.Errorf("此文件无法显示为文本")
		}
		if progress != nil {
			progress(int64(len(b)), int64(len(b)))
		}
		return b, nil
	}
	if detail := attachmentUnavailable(a); detail != "" {
		return nil, fmt.Errorf("%s", detail)
	}
	read := func(ctx context.Context, offset int64) (Object, []byte, error) {
		var v any
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if attempt > 0 && transportError(err) {
				if e := readretry.Wait(ctx, time.Duration(attempt)*500*time.Millisecond); e != nil {
					return nil, nil, e
				}
			}
			v, err = rpc(ctx, s.api, target, p, session, "attachment.read", Object{"params": Object{"id": a["id"], "offset": offset, "thumbnail": thumbnail}})
			if err == nil {
				break
			}
		}
		if err != nil {
			return nil, nil, err
		}
		r := object(v)
		chunk, err := base64.StdEncoding.DecodeString(str(r, "data"))
		if err != nil {
			return nil, nil, err
		}
		return r, chunk, nil
	}
	size, expected := number(a, "size"), digest
	var parts downloadParts
	var first Object
	var firstChunk []byte
	_, hasSize := a["size"]
	if remote && !thumbnail && download && hasSize && len(digest) == sha256.Size*2 && size > 0 {
		parts = newDownloadParts(s, target, p, session, a)
		parts.generation = generation
	} else {
		var err error
		first, firstChunk, err = read(ctx, 0)
		if err != nil {
			return nil, err
		}
		size, expected = number(first, "size"), str(first, "sha256")
	}
	if str(a, "kind") == "visualization" && (size != number(a, "size") || size > messagecontent.MaxVisualizationBytes) {
		return nil, fmt.Errorf("预览大小无效")
	}
	if size < 0 || size > 50<<20 {
		return nil, fmt.Errorf("附件大小无效")
	}
	if !thumbnail && (expected != digest || hasSize && size != number(a, "size")) {
		return nil, fmt.Errorf("附件完整性校验失败")
	}
	out := make([]byte, int(size))
	fetch := func(ctx context.Context, offset int64, dest []byte) error {
		if offset == 0 && first != nil {
			return acceptDownloadChunk(first, firstChunk, 0, size, expected, dest)
		}
		r, chunk, err := read(ctx, offset)
		if err != nil {
			return err
		}
		return acceptDownloadChunk(r, chunk, offset, size, expected, dest)
	}
	if size == 0 {
		if err := fetch(ctx, 0, out); err != nil {
			return nil, err
		}
	}
	if progress == nil {
		progress = func(int64, int64) {}
	}
	if err := parts.read(ctx, out, fetch, progress); err != nil {
		return nil, err
	}
	if hashBytes(out) != expected {
		if parts.state != nil {
			parts.discard(ctx)
		}
		return nil, fmt.Errorf("附件完整性校验失败")
	}
	if !download && previewableText(a) && !validPreviewText(out) {
		return nil, fmt.Errorf("此文件无法显示为文本")
	}
	if preview && !download && ctx.Err() == nil {
		data := out
		if thumbnail {
			sum := sha256.Sum256(out)
			data = append(sum[:], out...)
		}
		_ = s.putAttachmentCache(ctx, generation, target, key, data)
	}
	return out, nil
}

func attachmentUnavailable(a Object) string {
	switch str(a, "state") {
	case "ready":
		return ""
	case "storageFull":
		return "被控端附件存储空间不足"
	case "tooLarge":
		return "附件超过 50 MB"
	case "missing":
		return "被控端找不到附件源文件"
	default:
		return "被控端暂时无法提供此附件"
	}
}
func (s *State) loadImage(a Object, thumbnail bool) {
	key := s.imageKey(a, thumbnail)
	if s.images[key] != nil {
		s.touchImage(key)
		return
	}
	if s.loadingImages[key] {
		return
	}
	s.loadingImages[key] = true
	if s.imageContext == nil {
		s.imageContext, s.imageCancel = context.WithCancel(s.ctx)
	}
	ctx := s.imageContext
	target, p, id := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	go func() {
		b, e := s.attachmentBytes(ctx, target, p, id, a, thumbnail)
		s.cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
			delete(s.loadingImages, key)
			if e == nil {
				s.cacheImage(key, b)
			}
			s.changed()
		})
	}()
}
func (s *State) imageTile(cx *core.Scope, message func() Message, get func() Object) core.Node {
	a := core.Untracked(cx, get)
	thumb := flag(a, "thumbnail")
	s.loadImage(a, thumb)
	key := s.imageKey(a, thumb)
	source := func() core.ImageSource {
		s.read()
		return core.ImageSource{Data: s.images[key]}
	}
	return s.messagePhoto(cx, message, get, source)
}

func (s *State) messagePhoto(cx *core.Scope, message func() Message, get func() Object, source func() core.ImageSource) core.Node {
	image := core.Image{
		LabelFunc: func() string { return str(get(), "name") }, SourceFunc: source,
		ResizeMode: core.Cover, Style: core.Style{Width: core.Pct(100), AspectRatio: 1},
	}
	card := messageAttachmentCard(cx, str(core.Untracked(cx, get), "id"), image)
	card.Style.Width, card.Style.MaxWidth = core.Pt(88), core.Pct(100)
	return s.attachmentActions(cx, get, card, func() { s.previewAttachment(message(), get()) }, true)
}

func messageAttachmentCard(cx *core.Scope, id string, content core.Node) core.View {
	return core.View{TestID: "attachment-" + id, Style: core.Style{MinWidth: core.Pt(0), Width: core.Pct(100), AlignSelf: core.AlignStart, CornerRadius: 10, Overflow: core.Hidden, BorderWidth: 1}, StyleFunc: func() core.Style {
		return core.Style{BorderColor: palette(cx).border, Background: palette(cx).muted}
	}, Children: []core.Node{content}}
}

func (s *State) fileTile(cx *core.Scope, get func() Object) core.Node {
	const iconSize, gap, inset, fontSize = 18, 8, 10, 12
	const rowInsets = 2 + iconSize + gap + 2*inset // Includes the two card borders.
	const maxWidth = 260
	a := core.Untracked(cx, get)
	name := core.NewMemo(cx, func() string {
		if n := str(get(), "name"); n != "" {
			return n
		}
		return "附件"
	})
	caption := singleLine(cx, name.Get, fontSize, false)
	captionView := core.View{TestID: "attachment-name-" + str(a, "id"), Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{caption}}
	actionSpace := func() core.Points { return choose(s.canRevealAttachment(cx, get()), core.Points(64), 32) }
	if cx.Env().Desktop() && !s.mobileClient {
		captionView.StyleFunc = func() core.Style {
			space := actionSpace()
			shown := &core.Style{Margin: core.Edges{Right: space}}
			return core.Style{GroupStyle: &core.GroupStyle{Name: "attachment", Hover: shown, FocusWithin: shown}}
		}
	}
	row := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinWidth: core.Pt(0), MinHeight: core.Pt(44), Gap: gap, Padding: core.Symmetric(6, inset)}, Children: []core.Node{attachmentFileIcon(cx, name.GetUntracked(), iconSize), captionView}}
	card := messageAttachmentCard(cx, str(a, "id"), row)
	return core.View{Style: core.Style{AlignSelf: core.AlignStart, MaxWidth: core.Pct(100), MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
		font := core.Font{Size: core.Points(fontSize * cx.Env().FontScale())}
		advance := cx.MeasureText(name.Get(), font).Width
		textWidth := core.Points(math.Ceil(float64(advance)))
		width := min(maxWidth, rowInsets+textWidth)
		st := core.Style{Width: core.Pt(width)}
		if cx.Env().Desktop() && !s.mobileClient {
			// A one-character name can be narrower than the action buttons.
			activeWidth := max(width, rowInsets+actionSpace()+min(16, textWidth))
			active := &core.Style{Width: core.Pt(activeWidth)}
			st.Hover, st.FocusWithin = active, active
		}
		return st
	}, Children: []core.Node{s.attachmentActions(cx, get, card, nil, false)}}
}

func (s *State) attachmentActions(cx *core.Scope, get func() Object, card core.View, preview func(), thumbnail bool) core.Node {
	id := str(core.Untracked(cx, get), "id")
	name := func() string {
		if n := str(get(), "name"); n != "" {
			return n
		}
		return "附件"
	}
	card.Ref = new(core.Ref)
	download := func() { s.download(get(), downloadOrigin(card.Ref)) }
	wrapper := core.Style{Width: card.Style.Width, Height: card.Style.Height, MaxWidth: core.Pct(100), MinWidth: core.Pt(0), AlignSelf: core.AlignStart}
	fullName := dynamicText(cx, name, 13, false)
	fullName.TestID = "attachment-full-name"
	fullName.Style.WhiteSpace = core.WhiteSpaceNormal
	var openText func()
	file := core.Untracked(cx, get)
	markdown := markdownAttachment(file)
	if preview == nil && (markdown || previewableText(file)) {
		openText = func() { s.openTextPreview(get(), "") }
	}
	if s.mobileClient || !cx.Env().Desktop() {
		if preview != nil {
			card.Role = core.RoleButton
			card.LabelFunc = func() string { return "预览图片 " + name() }
			card.OnPress = func(core.PressEvent) { preview() }
			return card
		}
		if markdown {
			card.Role, card.LabelFunc = core.RoleButton, name
			card.OnPress = func(core.PressEvent) { openText() }
			return card
		}
		return attachmentFileSheet(cx, card, name, get, download, openText)
	}
	fullName.StyleFunc = func() core.Style {
		return core.Style{MaxWidth: core.Pt(tooltipMaxWidth(cx) - 2*tooltipInset), Color: palette(cx).foreground}
	}
	card.Tooltip = tooltipCard(cx, fullName)
	if openText != nil {
		card.Children = []core.Node{core.View{TestID: "text-" + id, Role: core.RoleButton, LabelFunc: func() string { return "预览文本 " + name() }, OnPress: func(core.PressEvent) { openText() }, Children: card.Children}}
	}
	if preview != nil {
		previewStyle := core.Style{MinWidth: core.Pt(0)}
		if thumbnail {
			previewStyle.Width = core.Pct(100)
		}
		card.Children = []core.Node{core.View{TestID: "image-" + id, Role: core.RoleButton, LabelFunc: func() string { return "预览图片 " + name() }, Style: previewStyle,
			StyleFunc: func() core.Style { return pressStyle(cx) }, OnPress: func(core.PressEvent) { preview() }, Children: card.Children}}
	}
	downloadTitle := func() string { return "下载 " + name() }
	owner := s.key()
	canReveal := func() bool { return owner == s.key() && s.canRevealAttachment(cx, get()) }
	reveal := func() {
		if canReveal() {
			s.revealAttachment(get())
		}
	}
	revealButton := core.Show{When: canReveal, Then: func(cx *core.Scope) core.Node {
		v := contextualIconButton(cx, "reveal-"+id, "打开所在文件夹", lucide.FolderOpen, reveal)
		if thumbnail {
			v.Style.Width, v.Style.Padding = core.Pt(27), core.Symmetric(7, 5)
		}
		return v
	}}
	downloadButton := contextualIconButtonWithLabel(cx, "download-"+id, dynamicText(cx, downloadTitle, 12, false), lucide.Download, download)
	card.Style.Group = "attachment"
	if thumbnail {
		downloadButton.Style.Width, downloadButton.Style.Padding = core.Pt(27), core.Symmetric(7, 5)
		// Contrast belongs to the image surface, not a filled tile on the icon.
		card.Children = append(card.Children, core.View{PointerEvents: core.PointerEventsNone,
			Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Height: core.Pt(42)},
			StyleFunc: func() core.Style {
				st := contextualAffordance(cx, "attachment", false)
				st.PointerEvents = core.PointerEventsNone
				if st.GroupStyle != nil {
					st.GroupStyle.Hover.PointerEvents = core.PointerEventsNone
				}
				c := palette(cx).background
				st.Gradients = []core.Gradient{core.LinearGradient(180, c.Faded(0), c.Faded(.96))}
				return st
			}})
	}
	card.Children = append(card.Children, core.View{TestID: "attachment-actions-" + id,
		Style:     core.Style{Direction: core.Row, Gap: 2, Position: core.Absolute, Right: core.Pt(choose(thumbnail, core.Points(2), core.Points(6))), Bottom: core.Pt(choose(thumbnail, core.Points(2), core.Points(9)))},
		StyleFunc: func() core.Style { return contextualAffordance(cx, "attachment", false) },
		Children:  []core.Node{revealButton, downloadButton}})
	items := []core.Node{core.View{Style: core.Style{Padding: core.Symmetric(5, 8)}, Children: []core.Node{fullName}}, ui.MenuSeparator{}}
	var copyItem core.Node
	if preview != nil {
		copyError := core.NewSignal(cx, "")
		card.Children = append(card.Children, imageCopyErrorIndicator(cx, copyError))
		copyItem = copyImageMenuItem(func() {
			if s.key() == owner {
				s.copyImage(get(), nil, copyError)
			}
		})
	}
	return ui.ContextMenu{TestID: "attachment-menu-" + id, Style: wrapper, Trigger: card,
		Children: append(items, attachmentMenuActions(copyItem, canReveal, reveal, download)...)}
}

func copyImageMenuItem(copyImage func()) ui.MenuItem {
	return ui.MenuItem{TestID: "attachment-copy-image", Text: "复制图片", Icon: lucide.Copy, OnSelect: copyImage}
}

func attachmentMenuActions(copyItem core.Node, canReveal func() bool, reveal, download func()) []core.Node {
	var items []core.Node
	if copyItem != nil {
		items = append(items, copyItem)
	}
	return append(items, core.Show{When: canReveal, Then: func(*core.Scope) core.Node {
		return ui.MenuItem{TestID: "attachment-reveal-action", Text: "打开所在文件夹", Icon: lucide.FolderOpen, OnSelect: reveal}
	}}, ui.MenuItem{TestID: "attachment-download-action", Text: "下载", Icon: lucide.Download, OnSelect: download})
}

func (s *State) previewAttachment(message Message, a Object) {
	if str(a, "kind") != "image" {
		return
	}
	images := []Object{}
	index := 0
	for _, v := range message.Attachments {
		if str(v, "kind") == "image" {
			if str(v, "id") == str(a, "id") {
				index = len(images)
			}
			images = append(images, v)
		}
	}
	s.preview = images
	s.previewIndex.Set(index)
	s.dialog.Set("preview")
}

func (s *State) attachmentGallery(cx *core.Scope, get func() Message, sent bool) core.Node {
	type groups struct{ images, files []Object }
	attachments := core.NewMemoFunc(cx, func() groups {
		m := get()
		var out groups
		for _, a := range m.Attachments {
			inline := flag(a, "inline")
			if _, location := filelink.Path(str(a, "source")); inline && (location || str(a, "kind") == "visualization") {
				continue
			}
			if str(a, "kind") == "image" {
				if !inline && !sent {
					out.images = append(out.images, a)
				}
			} else {
				out.files = append(out.files, a)
			}
		}
		return out
	}, nil)
	images := func() []Object { return attachments.Get().images }
	files := func() []Object { return attachments.Get().files }
	key := func(a Object) string { return str(a, "id") }
	return core.Show{When: func() bool { return len(images())+len(files()) > 0 }, Then: func(cx *core.Scope) core.Node {
		fileRow := core.View{TestID: "attachment-files-" + get().ID, Style: core.Style{
			Direction: core.Row, Wrap: core.Wrap, JustifyContent: choose(sent, core.JustifyEnd, core.JustifyStart),
			Width: core.Pct(100), MinWidth: core.Pt(0), Gap: 8,
		}, Children: []core.Node{core.Each(files, key, func(cx *core.Scope, a func() Object, _ func() int) core.Node {
			return s.fileTile(cx, a)
		})}}
		if sent {
			fileRow.TestID = "attachments-" + get().ID
			fileRow.Style.Padding.Bottom = 8
			return fileRow
		}
		return core.View{TestID: "attachments-" + get().ID, Style: core.Style{Width: core.Pct(100), MinWidth: core.Pt(0), Gap: 8, Padding: core.Edges{Top: 10}}, Children: []core.Node{
			core.Show{When: func() bool { return len(images()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "attachment-photos-" + get().ID, Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8}, Children: []core.Node{
					core.Each(images, key, func(cx *core.Scope, a func() Object, _ func() int) core.Node { return s.imageTile(cx, get, a) }),
				}}
			}},
			core.Show{When: func() bool { return len(files()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return fileRow
			}},
		}}
	}}
}

func (u *Upload) progressPercent() float32 {
	if u.Status == "ready" {
		return 100
	}
	return min(99, max(0, float32(u.Sent)*100/float32(max(1, len(u.Data)))))
}

// User images are compact composer-style previews above the right-aligned
// bubble; Agent files and generated images use the full gallery below text.
func (s *State) userImageGallery(cx *core.Scope, get func() Message) core.Node {
	type imageKey struct {
		content    string
		occurrence int
	}
	type entry struct {
		key  imageKey
		meta Object
	}
	images := core.NewMemoFunc(cx, func() []entry {
		var out []entry
		counts := map[string]int{}
		for _, a := range get().Attachments {
			if str(a, "kind") == "image" && !flag(a, "inline") {
				content := s.imageKey(a, false)
				out = append(out, entry{imageKey{content, counts[content]}, a})
				counts[content]++
			}
		}
		return out
	}, nil)
	return core.Show{When: func() bool { return len(images.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		tiles := core.Each(images.Get, func(e entry) imageKey { return e.key }, func(cx *core.Scope, current func() entry, _ func() int) core.Node {
			return s.userImageTile(cx, get, func() Object { return current().meta })
		})
		return attachmentStrip(cx, "user-images-"+get().ID, tiles, true)
	}}
}

func (s *State) userImageTile(cx *core.Scope, message func() Message, attachment func() Object) core.Node {
	meta := core.Untracked(cx, attachment)
	original := s.imageKey(meta, false)

	// Keep using the same cached source across updates to the host's resource.
	// Only the cache owns the bytes, so eviction and clearing still take effect.
	displayedKey := original
	resource := core.NewMemoFunc(cx, attachment, func(a, b Object) bool {
		return str(a, "id") == str(b, "id") && str(a, "state") == str(b, "state") && flag(a, "thumbnail") == flag(b, "thumbnail")
	})
	cx.Effect(func() {
		a := resource.Get()
		if len(s.images[displayedKey]) == 0 && len(s.images[original]) == 0 {
			s.loadImage(a, flag(a, "thumbnail"))
		}
	})
	source := func() core.ImageSource {
		s.read()
		a := resource.Get()
		if len(s.images[displayedKey]) == 0 {
			displayedKey = original
			if len(s.images[original]) == 0 {
				displayedKey = s.imageKey(a, flag(a, "thumbnail"))
			}
		}
		return core.ImageSource{Data: s.images[displayedKey]}
	}
	return s.messagePhoto(cx, message, attachment, source)
}

func (s *State) previewDraftImage(selected *Upload) {
	images := []Object{}
	index := 0
	for _, u := range s.uploads {
		if !strings.HasPrefix(u.MIME, "image/") && !strings.HasPrefix(http.DetectContentType(u.Data), "image/") {
			continue
		}
		if u == selected {
			index = len(images)
		}
		images = append(images, Object{"name": u.Name, "mime": u.MIME, "kind": "image", "size": len(u.Data), "localData": u.Data})
	}
	s.preview = images
	s.previewIndex.Set(index)
	s.dialog.Set("preview")
}

const imageCacheBytes = 64 << 20

func (s *State) touchImage(key string) {
	for i, k := range s.imageOrder {
		if k == key {
			s.imageOrder = append(s.imageOrder[:i], s.imageOrder[i+1:]...)
			break
		}
	}
	s.imageOrder = append(s.imageOrder, key)
}
func (s *State) cacheImage(key string, data []byte) {
	if s.images == nil {
		s.images = map[string][]byte{}
	}
	s.imageBytes += len(data) - len(s.images[key])
	s.images[key] = data
	s.touchImage(key)
	for s.imageBytes > imageCacheBytes && len(s.imageOrder) > 0 {
		victim := s.imageOrder[0]
		s.imageOrder = s.imageOrder[1:]
		s.imageBytes -= len(s.images[victim])
		delete(s.images, victim)
	}
}
func (s *State) resetImages() {
	s.clearLinkLookup()
	s.linkLookup.files = nil
	if s.imageCancel != nil {
		s.imageCancel()
	}
	s.imageContext = nil
	s.imageCancel = nil
	s.loadingImages = map[string]bool{}
	s.images = map[string][]byte{}
	s.imageOrder = nil
	s.imageBytes = 0
}

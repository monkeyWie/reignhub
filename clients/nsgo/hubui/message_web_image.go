package hubui

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	_ "golang.org/x/image/webp"
)

func webImageURL(src string) *url.URL {
	u, err := url.Parse(src)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return nil
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || net.ParseIP(host) != nil {
		return nil
	}
	u.Fragment = ""
	return u
}

// Do not contact arbitrary origins just because a conversation was opened.
func autoWebImage(u *url.URL) bool {
	switch strings.ToLower(u.Hostname()) {
	case "raw.githubusercontent.com", "user-images.githubusercontent.com", "private-user-images.githubusercontent.com", "camo.githubusercontent.com", "avatars.githubusercontent.com":
		return true
	}
	return false
}

type webImageFetcher func(context.Context, *url.URL) ([]byte, error)

var webImageSlots = make(chan struct{}, 3)

func fetchWebImage(ctx context.Context, u *url.URL) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	select {
	case webImageSlots <- struct{}{}:
		defer func() { <-webImageSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/webp,image/gif,image/bmp")
	configureWebImageRequest(req)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const maxBytes = 16 << 20
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
		return nil, errors.New("image unavailable or too large")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(b) > maxBytes {
		return nil, errors.New("invalid image length")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width) > 24_000_000/int64(cfg.Height) {
		return nil, errors.New("invalid image dimensions")
	}
	return b, nil
}

// Keep supplemental photos in Markdown order even when their requests finish
// out of order. These objects never enter the Provider's transcript or RPCs.
type messagePictures struct {
	photos []*Object
}

func (p *messagePictures) include(m Message) Message {
	if len(p.photos) == 0 {
		return m
	}
	m.Attachments = slices.Clone(m.Attachments)
	for _, photo := range p.photos {
		if *photo != nil {
			m.Attachments = append(m.Attachments, *photo)
		}
	}
	return m
}

func (p *messagePictures) track(cx *core.Scope, photo *Object) {
	p.photos = append(p.photos, photo)
	cx.Cleanup(func() { p.photos = slices.DeleteFunc(p.photos, func(v *Object) bool { return v == photo }) })
}

func (p *messagePictures) tile(cx *core.Scope, s *State, u *url.URL, alt string, message func() Message) core.Node {
	href := u.String()
	id := "web-" + hashBytes([]byte(href))
	key := s.imageKey(Object{"id": id}, false)
	var photo Object
	p.track(cx, &photo)
	status := core.NewSignal(cx, "idle")
	accept := func(b []byte) {
		mime := http.DetectContentType(b)
		name := downloadName(path.Base(u.Path))
		ext := strings.TrimPrefix(mime, "image/")
		if ext == "jpeg" {
			ext = "jpg"
		}
		if !strings.EqualFold(path.Ext(name), "."+ext) {
			name = strings.TrimSuffix(name, path.Ext(name)) + "." + ext
		}
		photo = Object{"id": id, "name": name, "kind": "image", "source": href, "mime": mime, "inline": true, "localData": b, "size": len(b)}
		status.Set("ready")
	}
	ctx := cx.Context()
	load := func() {
		if status.GetUntracked() == "loading" {
			return
		}
		status.Set("loading")
		fetch := s.webImageFetch
		if fetch == nil {
			fetch = fetchWebImage
		}
		go func() {
			b, err := fetch(ctx, u)
			cx.Post(func() {
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					status.Set("error")
					return
				}
				s.cacheImage(key, b)
				accept(b)
			})
		}()
	}
	if b := s.images[key]; len(b) != 0 {
		s.touchImage(key)
		accept(b)
	} else if autoWebImage(u) {
		load()
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		state := status.Get()
		if state == "ready" {
			return s.messagePhoto(cx, message, func() Object { return photo }, func() core.ImageSource {
				return core.ImageSource{Data: photo["localData"].([]byte)}
			})
		}
		l := locales.For(cx)
		title := l.LoadWebImage(u.Hostname())
		if state == "error" {
			title = l.ReloadWebImage(u.Hostname())
		}
		if alt != "" {
			title += " · " + alt
		}
		card := messageAttachmentCard(cx, id, glyph(cx, choose(state == "error", lucide.RotateCcw, lucide.Image), 19))
		card.Style.Width, card.Style.AspectRatio = core.Pt(88), 1
		card.Style.AlignItems, card.Style.JustifyContent = core.AlignCenter, core.JustifyCenter
		if state == "loading" {
			card.Children = []core.Node{actionSpinner(cx, "loading-"+id, l.LoadingImage(), false, 16)}
		} else {
			card.Label, card.Role = title, core.RoleButton
			card.Tooltip = tooltipCard(cx, label(cx, title, 12, false))
			card.OnPress = func(core.PressEvent) { load() }
		}
		return card
	})
}

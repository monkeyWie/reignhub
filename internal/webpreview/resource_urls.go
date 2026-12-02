package webpreview

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/text/transform"
)

// Development servers can emit absolute asset URLs even inside JavaScript
// modules which inject CSS. Change only paths under the mapped source origin.
func rewriteResourceURLs(resp *http.Response, source *url.URL, mapped string) {
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Range") != "" || resp.Header.Get("Content-Encoding") != "" {
		return
	}
	kind, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "text/html", "text/css", "text/javascript", "application/javascript", "application/xhtml+xml", "image/svg+xml":
	default:
		return
	}
	to := []byte(mapped + "/")
	var reader io.Reader = resp.Body
	wrap := func(origin string) {
		reader = transform.NewReader(reader, &originPaths{from: []byte(origin + "/"), to: to})
	}
	wrap(Origin(source))
	if source.Scheme == "http" && source.Port() == "80" || source.Scheme == "https" && source.Port() == "443" {
		wrap(source.Scheme + "://" + strings.TrimSuffix(source.Host, ":"+source.Port()))
	}
	resp.Body = struct {
		io.Reader
		io.Closer
	}{reader, resp.Body}
	resp.ContentLength = -1
	for _, key := range []string{"Content-Length", "ETag", "Accept-Ranges", "Content-MD5", "Content-Digest", "Repr-Digest"} {
		resp.Header.Del(key)
	}
}

type originPaths struct {
	transform.NopResetter
	from, to []byte
}

func (r *originPaths) Transform(dst, src []byte, atEOF bool) (written, read int, err error) {
	for read < len(src) {
		rest := src[read:]
		index := bytes.Index(rest, r.from)
		count := index
		if index < 0 {
			count = len(rest)
			// Keep enough bytes to match a URL split across upstream reads.
			if !atEOF {
				tailStart := max(0, len(rest)-len(r.from)+1)
				if start := bytes.IndexByte(rest[tailStart:], r.from[0]); start >= 0 {
					count = tailStart + start
					err = transform.ErrShortSrc
				}
			}
		}
		n := copy(dst[written:], rest[:count])
		written, read = written+n, read+n
		if n < count {
			return written, read, transform.ErrShortDst
		}
		if index < 0 {
			return written, read, err
		}
		if len(dst)-written < len(r.to) {
			return written, read, transform.ErrShortDst
		}
		written += copy(dst[written:], r.to)
		read += len(r.from)
	}
	return written, read, nil
}

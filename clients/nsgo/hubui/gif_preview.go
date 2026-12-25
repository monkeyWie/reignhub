package hubui

import (
	"encoding/binary"
	"path"
	"sort"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

// The host's thumbnail is a still JPEG. The original also supplies the
// gallery and the verified disk cache when a GIF is opened from a message.
func useImageThumbnail(a Object) bool {
	if !flag(a, "thumbnail") {
		return false
	}
	if attachmentFileSize(a) > maxPreviewBytes {
		return true
	}
	return !strings.EqualFold(str(a, "mime"), "image/gif") && !strings.EqualFold(path.Ext(str(a, "name")), ".gif")
}

// Keep the camera and the image's layout at the original dimensions. Only
// the decoder's pixel limit changes when the original replaces a thumbnail.
func galleryPhoto(cx *core.Scope, img core.Image) core.Node {
	// Sources are immutable. Avoid rescanning the GIF on unrelated updates.
	data := core.NewMemoFunc(cx, func() []byte { return img.SourceFunc().Data }, func(a, b []byte) bool {
		return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
	})
	limit := core.NewMemo(cx, func() int { return gifDecodeLimit(data.Get()) })
	return core.Dynamic(func(*core.Scope) core.Node {
		view := img
		view.MaxPixels = limit.Get()
		return view
	})
}

// NSGo's Apple decoder falls back to frame one if the decoded RGBA frames
// exceed 48 MiB. Reserve room for pixel rounding when scaling the long side.
func gifDecodeLimit(data []byte) int {
	if len(data) < 13 || (string(data[:6]) != "GIF89a" && string(data[:6]) != "GIF87a") {
		return 0
	}
	w, h := int64(binary.LittleEndian.Uint16(data[6:8])), int64(binary.LittleEndian.Uint16(data[8:10]))
	const pixelBudget = (48 << 20) / 4
	if w*h*maxGIFFrames <= pixelBudget {
		return 0
	}
	frames := gifFrameCount(data)
	if frames < 2 || w*h*frames <= pixelBudget {
		return 0
	}
	long, short := max(w, h), min(w, h)
	return sort.Search(int(long)+1, func(side int) bool {
		other := (short*int64(side) + long - 1) / long
		return int64(side)*other*frames > pixelBudget
	}) - 1
}

const maxGIFFrames = 600

// Count image descriptors without decompressing frames. Skip palettes and
// length-prefixed data so pixel bytes cannot be mistaken for descriptors.
func gifFrameCount(data []byte) int64 {
	if len(data) < 13 {
		return 0
	}
	paletteBytes := func(packed byte) int {
		if packed&0x80 == 0 {
			return 0
		}
		return 6 << (packed & 7)
	}
	var frames int64
	pos := 13 + paletteBytes(data[10])
	for blocks := 0; pos < len(data) && frames < maxGIFFrames; {
		switch data[pos] {
		case 0x3b:
			return frames
		case 0x21:
			pos += 2 // extension introducer and label
		case 0x2c:
			if len(data)-pos < 11 {
				return 0
			}
			frames++
			pos += 10 + paletteBytes(data[pos+9]) + 1 // descriptor, local table, LZW code size
		default:
			return 0
		}
		for pos < len(data) {
			// Bound work even for adversarial streams of tiny sub-blocks.
			if blocks >= 1<<16 {
				return maxGIFFrames
			}
			blocks++
			n := int(data[pos])
			pos += 1 + n
			if n == 0 {
				break
			}
		}
	}
	return frames
}

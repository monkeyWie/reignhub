package assets

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/monkeyWie/reignhub/pkg/attachmentmime"
)

// Session inputs and workspace exports supply verified ranges from their source.
// Only the host retains the Provider-authorized location.
type exportFile struct {
	Root   string   `json:"root"`
	Path   string   `json:"path"`
	Hashes []string `json:"hashes"`
}

var errExportChanged = errors.New("附件源文件已更改，请重新导出")

// Keep a small index inline. Larger exports use fixed-width records so
// indexing and range reads both have bounded memory and lookup cost.
const inlineIndexChunks = 32

func (s *Store) blockIndex(hash string) string {
	return filepath.Join(s.Root, "indexes", hash)
}

func (s *Store) indexFile(ctx context.Context, r *record, file *os.File, root, rel string) error {
	if !filepath.IsLocal(rel) {
		return errors.New("无效的附件路径")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errExportChanged
	}
	r.Meta.Size = info.Size()
	source := &exportFile{Root: root, Path: rel}
	var index *os.File
	var hashes *bufio.Writer
	if r.Meta.Size > inlineIndexChunks*ChunkSize {
		dir := filepath.Join(s.Root, "indexes")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		index, err = os.CreateTemp(dir, ".index-*")
		if err != nil {
			return err
		}
		defer os.Remove(index.Name())
		defer index.Close()
		hashes = bufio.NewWriter(index)
	}
	sum := sha256.New()
	block := make([]byte, ChunkSize)
	for offset := int64(0); offset < r.Meta.Size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := block[:min(int64(len(block)), r.Meta.Size-offset)]
		if _, err := io.ReadFull(file, part); err != nil {
			return err
		}
		sum.Write(part)
		if hashes == nil {
			source.Hashes = append(source.Hashes, Hash(part))
		} else {
			h := sha256.Sum256(part)
			if _, err := hashes.Write(h[:]); err != nil {
				return err
			}
		}
		if offset == 0 {
			r.Meta.MIME = attachmentmime.ForFile(r.Meta.Name, http.DetectContentType(part))
			if strings.HasPrefix(r.Meta.MIME, "image/") && r.Meta.MIME != "image/svg+xml" {
				r.Meta.Kind = "image"
			}
		}
		offset += int64(len(part))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.Meta.SHA256 = hex.EncodeToString(sum.Sum(nil))
	if hashes != nil {
		if err := hashes.Flush(); err != nil {
			return err
		}
		if err := index.Close(); err != nil {
			return err
		}
		if err := os.Rename(index.Name(), s.blockIndex(r.Meta.SHA256)); err != nil {
			return err
		}
	}
	if r.Meta.Kind == "image" && r.Meta.Size <= MaxFileSize {
		if cfg, ok := thumbnailConfig(io.NewSectionReader(file, 0, r.Meta.Size)); ok {
			r.Meta.Width, r.Meta.Height, r.Meta.Thumbnail = cfg.Width, cfg.Height, true
		}
	}
	r.File = source
	return nil
}

type contentReader interface {
	io.ReaderAt
	io.Closer
}

func (s *Store) openContent(r record, hash string) (contentReader, error) {
	if r.File == nil || hash != r.Meta.SHA256 {
		f, err := os.Open(s.object(hash))
		if err != nil {
			return nil, errors.New("源文件已失效")
		}
		return f, nil
	}
	f, err := os.OpenInRoot(r.File.Root, r.File.Path)
	if err != nil {
		return nil, errors.New("无法读取被控端的附件源文件")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != r.Meta.Size {
		f.Close()
		return nil, errExportChanged
	}
	v := &verifiedExport{File: f, size: r.Meta.Size, hashes: r.File.Hashes}
	if r.Meta.Size > 0 {
		count := 1 + (r.Meta.Size-1)/ChunkSize
		if len(v.hashes) == 0 {
			v.index, err = os.Open(s.blockIndex(hash))
			if err != nil {
				f.Close()
				return nil, errExportChanged
			}
			info, err = v.index.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Size() != count*sha256.Size {
				v.Close()
				return nil, errExportChanged
			}
		} else if int64(len(v.hashes)) != count {
			f.Close()
			return nil, errExportChanged
		}
	}
	return v, nil
}

type verifiedExport struct {
	*os.File
	size   int64
	hashes []string
	index  *os.File
}

func (f *verifiedExport) Close() error {
	if f.index != nil {
		return errors.Join(f.index.Close(), f.File.Close())
	}
	return f.File.Close()
}

func (f *verifiedExport) matches(index int64, data []byte) bool {
	if f.index == nil {
		return Hash(data) == f.hashes[index]
	}
	var want [sha256.Size]byte
	_, err := f.index.ReadAt(want[:], index*sha256.Size)
	return err == nil && sha256.Sum256(data) == want
}

func (f *verifiedExport) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, errors.New("无效附件偏移")
	}
	block := make([]byte, ChunkSize)
	total := 0
	for total < len(p) {
		if offset >= f.size {
			return total, io.EOF
		}
		index := offset / ChunkSize
		start := index * ChunkSize
		part := block[:min(int64(len(block)), f.size-start)]
		if _, err := f.File.ReadAt(part, start); err != nil || !f.matches(index, part) {
			return total, errExportChanged
		}
		n := copy(p[total:], part[offset-start:])
		total += n
		offset += int64(n)
	}
	return total, nil
}

package assets

import (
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

// When the snapshot store is full, an exported workspace file can supply
// verified ranges. Only the host retains this Provider-authorized location.
type exportFile struct {
	Root   string   `json:"root"`
	Path   string   `json:"path"`
	Hashes []string `json:"hashes"`
}

var errExportChanged = errors.New("附件源文件已更改，请重新导出")

func (s *Store) indexExport(ctx context.Context, r *record, root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return errors.New("无效的附件路径")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	file, err := os.OpenInRoot(root, rel)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != r.Meta.Size {
		return errExportChanged
	}
	source := &exportFile{Root: root, Path: rel}
	sum := sha256.New()
	block := make([]byte, ChunkSize)
	for offset := int64(0); offset < r.Meta.Size; offset += ChunkSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := block[:min(int64(len(block)), r.Meta.Size-offset)]
		if _, err := io.ReadFull(file, part); err != nil {
			return err
		}
		sum.Write(part)
		source.Hashes = append(source.Hashes, Hash(part))
		if offset == 0 {
			r.Meta.MIME = attachmentmime.ForFile(r.Meta.Name, http.DetectContentType(part))
			if strings.HasPrefix(r.Meta.MIME, "image/") && r.Meta.MIME != "image/svg+xml" {
				r.Meta.Kind = "image"
			}
		}
	}
	if hex.EncodeToString(sum.Sum(nil)) != r.Meta.SHA256 {
		return errExportChanged
	}
	r.File = source
	return s.archive(*r)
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
	if err != nil || !info.Mode().IsRegular() || info.Size() != r.Meta.Size || int64(len(r.File.Hashes)) != (r.Meta.Size+ChunkSize-1)/ChunkSize {
		f.Close()
		return nil, errExportChanged
	}
	return &verifiedExport{File: f, size: r.Meta.Size, hashes: r.File.Hashes}, nil
}

type verifiedExport struct {
	*os.File
	size   int64
	hashes []string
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
		if _, err := f.File.ReadAt(part, start); err != nil || Hash(part) != f.hashes[index] {
			return total, errExportChanged
		}
		n := copy(p[total:], part[offset-start:])
		total += n
		offset += int64(n)
	}
	return total, nil
}

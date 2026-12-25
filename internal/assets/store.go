// Package assets preserves session attachments and transfers them over the
// existing authenticated, encrypted control connection.
package assets

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"database/sql"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/monkeyWie/reignhub/pkg/attachmentmime"
	"github.com/monkeyWie/reignhub/pkg/codediff"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// MaxFileSize bounds uploads, snapshots and in-memory previews. Indexed
// downloads read directly from the authorized source.
const MaxFileSize int64 = 50 << 20
const ChunkSize = 48 << 10
const MaxStoreSize int64 = 1 << 30

var errStoreFull = errors.New("被控端附件存储已满（1 GB）")

type Store struct {
	Root     string
	Database string
	mu       sync.Mutex
	thumbMu  sync.Mutex
	// At most one derived thumbnail, shared across its range requests.
	thumbnailSource, thumbnailHash string
	thumbnail                      []byte
}

func New(root string) *Store               { return &Store{Root: root} }
func NewInDatabase(root, db string) *Store { return &Store{Root: root, Database: db} }
func (s *Store) open() (*appdb.Handle, error) {
	path := s.Database
	if path == "" {
		path = appdb.Path(s.Root)
	}
	return appdb.Open(path)
}
func Scope(p, session string) string { return p + "\x00" + session }
func digest(s string) string         { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func validID(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && len(s) == 64
}
func safeName(s string) string {
	s = filepath.Base(strings.ReplaceAll(s, "\\", "/"))
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, s)
	if s == "" || s == "." || s == ".." {
		return "attachment"
	}
	if len(s) > 180 {
		ext := filepath.Ext(s)
		if len(ext) > 20 {
			ext = ""
		}
		return "attachment-" + digest(s)[:12] + ext
	}
	return s
}

type record struct {
	Scope         string              `json:"scope"`
	Meta          provider.Attachment `json:"meta"`
	ThumbnailHash string              `json:"thumbnailHash,omitempty"`
	ThumbnailSize int64               `json:"thumbnailSize,omitempty"`
	File          *exportFile         `json:"file,omitempty"`
}
type upload struct {
	Scope, Name, SHA256 string
	Size                int64
	Created             int64
}
type Params = provider.AttachmentParams
type UploadState struct {
	ID         string               `json:"id"`
	Offset     int64                `json:"offset"`
	Attachment *provider.Attachment `json:"attachment,omitempty"`
}
type Chunk struct {
	Data   string `json:"data"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	EOF    bool   `json:"eof"`
}

func (s *Store) init() error {
	for _, dir := range []string{"objects", "uploads", "inputs"} {
		if e := os.MkdirAll(filepath.Join(s.Root, dir), 0700); e != nil {
			return e
		}
	}
	return nil
}
func referenceID(scope, ref string) string { return digest(scope + "\x00" + ref) }

// ByReference looks up metadata registered by the owner without opening a source path.
func (s *Store) ByReference(scope, ref string) (*provider.Attachment, error) {
	id := referenceID(scope, ref)
	raw, err := s.archived(id, scope)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if r.Scope != scope || r.Meta.ID != id {
		return nil, fmt.Errorf("附件索引与会话不匹配")
	}
	return &r.Meta, nil
}

func (s *Store) archived(id, scope string) ([]byte, error) {
	db, e := s.open()
	if e != nil {
		return nil, e
	}
	defer db.Close()
	var raw []byte
	e = db.QueryRow("SELECT value FROM host_assets WHERE id=? AND scope=?", id, scope).Scan(&raw)
	return raw, e
}
func (s *Store) archive(r record) error {
	db, e := s.open()
	if e != nil {
		return e
	}
	defer db.Close()
	raw, e := json.Marshal(r)
	if e != nil {
		return e
	}
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	result, e := tx.Exec("INSERT INTO host_assets VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET value=excluded.value WHERE scope=excluded.scope", r.Meta.ID, r.Scope, raw)
	if e != nil {
		return e
	}
	count, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if count != 1 {
		return fmt.Errorf("附件 ID 已被占用")
	}
	// Index only newly finished uploads. Provider echoes may contain the bytes
	// themselves and lose both the upload ID and the original pathname.
	if _, e = tx.Exec("INSERT INTO host_input_sources(scope,sha256,id) SELECT scope,?,id FROM host_uploads WHERE id=? AND scope=? ON CONFLICT(scope,sha256) DO UPDATE SET id=excluded.id", r.Meta.SHA256, r.Meta.ID, r.Scope); e != nil {
		return e
	}
	if _, e = tx.Exec("DELETE FROM host_uploads WHERE id=? AND scope=?", r.Meta.ID, r.Scope); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) load(scope, id string) (record, error) {
	var r record
	if !validID(id) {
		return r, fmt.Errorf("附件不存在或不属于当前会话")
	}
	b, e := s.archived(id, scope)
	if e != nil {
		return r, fmt.Errorf("附件不存在或已失效")
	}
	if json.Unmarshal(b, &r) != nil || r.Scope != scope {
		return record{}, fmt.Errorf("附件不存在或不属于当前会话")
	}
	return r, nil
}
func (s *Store) object(hash string) string { return filepath.Join(s.Root, "objects", hash) }
func (s *Store) usage() int64 {
	var size int64
	entries, _ := os.ReadDir(filepath.Join(s.Root, "objects"))
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			size += info.Size()
		}
	}
	return size
}
func (s *Store) preserve(ctx context.Context, scope, id, name string, in io.Reader, rasterOnly bool) (record, error) {
	r := record{Scope: scope, Meta: provider.Attachment{ID: id, Name: safeName(name), Kind: "file", State: "ready"}}
	if e := ctx.Err(); e != nil {
		return r, e
	}
	f, e := os.CreateTemp(filepath.Join(s.Root, "uploads"), ".import-*")
	if e != nil {
		return r, e
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(in, MaxFileSize+1))
	if e == nil && rasterOnly {
		// Validate the copied bytes. The producer can replace a temp file
		// while the screenshot is being archived.
		if _, ok := thumbnailConfig(io.NewSectionReader(f, 0, n)); !ok {
			e = errors.New("无效的图片")
		}
	}
	ce := f.Close()
	if e != nil {
		return r, e
	}
	if ce != nil {
		return r, ce
	}
	if n > MaxFileSize {
		return r, fmt.Errorf("附件不能超过 50 MB")
	}
	if e = ctx.Err(); e != nil {
		return r, e
	}
	hash := hex.EncodeToString(h.Sum(nil))
	r.Meta.SHA256, r.Meta.Size = hash, n
	if input, ok := s.matchingInput(scope, hash); ok {
		input.Meta.ID, input.Meta.Name = id, r.Meta.Name
		return input, s.archive(input)
	}
	dest := s.object(hash)
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		if s.usage()+n > MaxStoreSize {
			return r, errStoreFull
		}
		if err := os.Rename(f.Name(), dest); err != nil {
			return r, err
		}
	}
	return s.describeObject(r)
}

func (s *Store) matchingInput(scope, hash string) (record, bool) {
	db, err := s.open()
	if err != nil {
		return record{}, false
	}
	defer db.Close()
	var id string
	if db.QueryRow("SELECT id FROM host_input_sources WHERE scope=? AND sha256=?", scope, hash).Scan(&id) != nil {
		return record{}, false
	}
	r, err := s.load(scope, id)
	if err != nil || r.File == nil || r.Meta.SHA256 != hash {
		return record{}, false
	}
	in, err := s.openContent(r, hash)
	if err != nil {
		return record{}, false
	}
	defer in.Close()
	_, err = io.Copy(io.Discard, io.NewSectionReader(in, 0, r.Meta.Size))
	return r, err == nil
}

func (s *Store) describeObject(r record) (record, error) {
	file, e := os.Open(s.object(r.Meta.SHA256))
	if e != nil {
		return r, e
	}
	defer file.Close()
	head := make([]byte, 512)
	used, _ := file.Read(head)
	r.Meta.MIME = attachmentmime.ForFile(r.Meta.Name, http.DetectContentType(head[:used]))
	if strings.HasPrefix(r.Meta.MIME, "image/") && r.Meta.MIME != "image/svg+xml" {
		r.Meta.Kind = "image"
		_, _ = file.Seek(0, io.SeekStart)
		if cfg, ok := thumbnailConfig(file); ok {
			r.Meta.Width, r.Meta.Height = cfg.Width, cfg.Height
			if data := encodeThumbnail(file, cfg); data != nil {
				r.ThumbnailHash, r.ThumbnailSize = Hash(data), int64(len(data))
				path := s.object(r.ThumbnailHash)
				if _, err := os.Stat(path); err == nil {
					r.Meta.Thumbnail = true
				} else if os.IsNotExist(err) && s.usage()+r.ThumbnailSize <= MaxStoreSize {
					r.Meta.Thumbnail = os.WriteFile(path, data, 0600) == nil
				}
			}
		}
	}
	return r, s.archive(r)
}

func thumbnailConfig(file io.Reader) (image.Config, bool) {
	cfg, _, err := image.DecodeConfig(file)
	return cfg, err == nil && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width) <= 24_000_000/int64(cfg.Height)
}

func encodeThumbnail(file io.ReadSeeker, cfg image.Config) []byte {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	img, _, err := image.Decode(bufio.NewReaderSize(file, ChunkSize))
	if err != nil {
		return nil
	}
	w, h := cfg.Width, cfg.Height
	if w > 640 {
		h = max(1, h*640/w)
		w = 640
	}
	if h > 480 {
		w = max(1, w*480/h)
		h = 480
	}
	thumb := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(thumb, thumb.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(thumb, thumb.Bounds(), img, img.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if jpeg.Encode(&out, thumb, &jpeg.Options{Quality: 80}) != nil {
		return nil
	}
	return out.Bytes()
}

// Import snapshots only an attachment identified by a Provider's actual message.
// ref is stable per item; subsequent polls use the preserved copy even when the
// source was a clipboard temporary file that no longer exists.
func (s *Store) Import(ctx context.Context, scope, ref, source string, inline bool) provider.Attachment {
	return s.importSource(ctx, scope, ref, source, "", inline, importAny)
}

// ImportFile opens a Markdown artifact relative to its authorized owner directory.
// OpenInRoot also enforces containment if a path is replaced during import.
func (s *Store) ImportFile(ctx context.Context, scope, ref, source, root string, inline bool) provider.Attachment {
	return s.importSource(ctx, scope, ref, source, root, inline, importAny)
}

// SnapshotRasterFile preserves a linked image for history.
func (s *Store) SnapshotRasterFile(ctx context.Context, scope, ref, source, root string, inline bool) provider.Attachment {
	return s.importSource(ctx, scope, ref, source, root, inline, snapshotRaster)
}

type importMode int

const (
	importAny importMode = iota
	indexExact
	snapshotRaster
)

func (s *Store) importSource(ctx context.Context, scope, ref, source, root string, inline bool, mode importMode) provider.Attachment {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := referenceID(scope, ref)
	if r, e := s.load(scope, id); e == nil && (mode == importAny || mode == indexExact || r.Meta.Size > MaxFileSize || r.Meta.Thumbnail && r.Meta.Kind == "image") {
		if !strings.HasPrefix(source, "data:") {
			r.Meta.Source = source
		}
		r.Meta.Inline = inline
		return r.Meta
	}
	missing := provider.Attachment{ID: id, Name: safeName(source), Kind: "file", State: "missing", Source: source, Inline: inline}
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp"} {
		if strings.HasSuffix(strings.ToLower(source), ext) {
			missing.Kind = "image"
		}
	}
	if e := s.init(); e != nil {
		missing.State = "unavailable"
		return missing
	}
	// A Provider echo of an uploaded input gets its own transcript ID while
	// retaining the same scoped source and verified content identity.
	inputRoot := filepath.Join(s.Root, "inputs")
	if rel, err := filepath.Rel(inputRoot, source); err == nil && filepath.IsLocal(rel) {
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 2 {
			return missing
		}
		original, err := s.load(scope, parts[0])
		if err != nil || safeName(original.Meta.Name) != parts[1] {
			return missing
		}
		original.Meta.ID = id
		if err := s.archive(original); err != nil {
			missing.State = "unavailable"
			return missing
		}
		original.Meta.Source, original.Meta.Inline = source, inline
		return original.Meta
	}
	var in io.ReadCloser
	if strings.HasPrefix(source, "data:image/") {
		missing.Source = ""
		parts := strings.SplitN(source, ",", 2)
		missing.Name = "image"
		missing.Kind = "image"
		if len(parts) != 2 || !strings.HasSuffix(parts[0], ";base64") || len(parts[1]) > int(MaxFileSize)*4/3+4 {
			return missing
		}
		in = io.NopCloser(base64.NewDecoder(base64.StdEncoding, strings.NewReader(parts[1])))
		missing.Source = ""
	} else {
		var f *os.File
		var e error
		var exactFile os.FileInfo
		if root == "" {
			f, e = os.Open(source)
		} else {
			var rel string
			rel, e = filepath.Rel(root, source)
			if mode == snapshotRaster || mode == indexExact {
				base, baseErr := filepath.EvalSymlinks(root)
				target, err := filepath.EvalSymlinks(source)
				if baseErr != nil || err != nil || target != filepath.Join(base, rel) {
					return missing
				}
				exactFile, err = os.Lstat(target)
				if err != nil || !exactFile.Mode().IsRegular() {
					return missing
				}
				root, source = base, target
			}
			if e == nil {
				f, e = os.OpenInRoot(root, rel)
			}
		}
		if e != nil {
			return missing
		}
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() || exactFile != nil && !os.SameFile(exactFile, info) {
			f.Close()
			return missing
		}
		if root == "" && info.Size() > MaxFileSize {
			f.Close()
			missing.State = "tooLarge"
			return missing
		}
		if root != "" && (mode != snapshotRaster || info.Size() > MaxFileSize) {
			defer f.Close()
			r := record{Scope: scope, Meta: missing}
			r.Meta.State = "ready"
			rel, err := filepath.Rel(root, source)
			if err == nil {
				// Indexing can read many GiB. Let independent sessions continue
				// and keep the first immutable export if another caller wins.
				s.mu.Unlock()
				err = s.indexFile(ctx, &r, f, root, rel)
				s.mu.Lock()
			}
			if err == nil {
				if prior, e := s.load(scope, id); e == nil {
					prior.Meta.Source, prior.Meta.Inline = missing.Source, inline
					return prior.Meta
				}
				err = s.archive(r)
			}
			if err != nil {
				missing.State = "unavailable"
				return missing
			}
			return r.Meta
		}
		in = f
	}
	defer in.Close()
	r, e := s.preserve(ctx, scope, id, missing.Name, in, mode == snapshotRaster)
	if e != nil {
		missing.State = "unavailable"
		if errors.Is(e, errStoreFull) {
			missing.State = "storageFull"
		}
		return missing
	}
	r.Meta.Source, r.Meta.Inline = missing.Source, inline
	return r.Meta
}

// StoreDiff archives immutable unified diff hunks under one session scope,
// deduplicating identical patches by SHA-256 for on-demand attachment.read.
func (s *Store) StoreDiff(scope, hunks string) (id, sha string, size int64, err error) {
	if s == nil || scope == "" || strings.HasSuffix(scope, "\x00") {
		return "", "", 0, errors.New("附件存储不可用")
	}
	raw := []byte(hunks)
	size = int64(len(raw))
	if size == 0 || size > codediff.MaxPatchBytes {
		return "", "", 0, errors.New("diff 体积超出上限")
	}
	sha = Hash(raw)
	id = referenceID(scope, "diff:"+sha)

	s.mu.Lock()
	defer s.mu.Unlock()
	if r, e := s.load(scope, id); e == nil && r.Meta.SHA256 == sha && r.Meta.Size == size {
		if _, statErr := os.Stat(s.object(sha)); statErr == nil {
			return id, sha, size, nil
		}
	}
	if err = s.init(); err != nil {
		return "", "", 0, err
	}
	dest := s.object(sha)
	if _, statErr := os.Stat(dest); os.IsNotExist(statErr) {
		if s.usage()+size > MaxStoreSize {
			return "", "", 0, errStoreFull
		}
		tmp, e := os.CreateTemp(filepath.Join(s.Root, "uploads"), ".diff-*")
		if e != nil {
			return "", "", 0, e
		}
		tmpPath := tmp.Name()
		_, writeErr := tmp.Write(raw)
		closeErr := tmp.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(tmpPath)
			return "", "", 0, errors.Join(writeErr, closeErr)
		}
		if e := os.Rename(tmpPath, dest); e != nil {
			_ = os.Remove(tmpPath)
			return "", "", 0, e
		}
	}
	r := record{
		Scope: scope,
		Meta: provider.Attachment{
			ID:     id,
			Name:   "diff.patch",
			MIME:   "text/x-diff; charset=utf-8",
			Size:   size,
			SHA256: sha,
			Kind:   "diff",
			State:  "ready",
		},
	}
	if err = s.archive(r); err != nil {
		return "", "", 0, err
	}
	return id, sha, size, nil
}

// OffloadDiffs archives large file patches into the session store so transcripts
// stay lightweight while keeping exact line counts and complete on-demand diffs.
func (s *Store) OffloadDiffs(scope string, files []codediff.File) []codediff.File {
	if s == nil || scope == "" || strings.HasSuffix(scope, "\x00") {
		return codediff.Bounded(files)
	}
	return codediff.Offload(files, func(hunks string) (string, string, int64, error) {
		return s.StoreDiff(scope, hunks)
	})
}

func (s *Store) readAttachment(ctx context.Context, scope string, p Params) (any, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if !validID(p.ID) {
		return nil, fmt.Errorf("无效附件 ID")
	}
	r, e := s.load(scope, p.ID)
	if e != nil {
		return nil, e
	}
	if p.Thumbnail && r.Meta.Thumbnail && r.File != nil && r.ThumbnailHash == "" {
		s.thumbMu.Lock()
		if s.thumbnailSource != r.Meta.SHA256 {
			f, err := s.openContent(r, r.Meta.SHA256)
			if err != nil {
				s.thumbMu.Unlock()
				return nil, err
			}
			cfg := image.Config{Width: r.Meta.Width, Height: r.Meta.Height}
			data := encodeThumbnail(io.NewSectionReader(f, 0, r.Meta.Size), cfg)
			_ = f.Close()
			if data == nil {
				s.thumbMu.Unlock()
				return nil, errors.New("无法读取图片预览")
			}
			s.thumbnail, s.thumbnailHash, s.thumbnailSource = data, Hash(data), r.Meta.SHA256
		}
		thumb, thumbHash := s.thumbnail, s.thumbnailHash
		s.thumbMu.Unlock()
		size := int64(len(thumb))
		if p.Offset < 0 || p.Offset > size {
			return nil, errors.New("无效附件偏移")
		}
		end := min(size, p.Offset+ChunkSize)
		return Chunk{Data: base64.StdEncoding.EncodeToString(thumb[p.Offset:end]), Offset: p.Offset, Size: size, SHA256: thumbHash, EOF: end == size}, nil
	}
	hash, size := r.Meta.SHA256, r.Meta.Size
	if p.Thumbnail && r.Meta.Thumbnail {
		hash, size = r.ThumbnailHash, r.ThumbnailSize
	}
	if p.Offset < 0 || p.Offset > size || !validID(hash) {
		return nil, fmt.Errorf("无效附件偏移")
	}
	f, e := s.openContent(r, hash)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b := make([]byte, min(int64(ChunkSize), size-p.Offset))
	n, e := f.ReadAt(b, p.Offset)
	if e != nil && e != io.EOF {
		return nil, e
	}
	return Chunk{Data: base64.StdEncoding.EncodeToString(b[:n]), Offset: p.Offset, Size: size, SHA256: hash, EOF: p.Offset+int64(n) >= size}, nil
}

func (s *Store) Handle(ctx context.Context, scope, method string, p Params) (any, error) {
	if scope == "" || strings.HasSuffix(scope, "\x00") {
		return nil, fmt.Errorf("请选择会话")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if method == "attachment.read" {
		return s.readAttachment(ctx, scope, p)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := s.init(); e != nil {
		return nil, e
	}
	if method == "attachment.begin" {
		if p.Size < 0 || p.Size > MaxFileSize || !validID(p.SHA256) {
			return nil, fmt.Errorf("文件大小或校验值无效，最大 50 MB")
		}
		if p.ID != "" {
			if !validID(p.ID) {
				return nil, fmt.Errorf("无效附件 ID")
			}
			if r, e := s.load(scope, p.ID); e == nil {
				if r.Meta.Name != safeName(p.Name) || r.Meta.Size != p.Size || r.Meta.SHA256 != p.SHA256 {
					return nil, fmt.Errorf("上传元数据不一致")
				}
				return UploadState{ID: p.ID, Offset: r.Meta.Size, Attachment: &r.Meta}, nil
			}
			db, e := s.open()
			if e != nil {
				return nil, e
			}
			defer db.Close()
			var n int
			if e = db.QueryRow("SELECT count(*) FROM host_assets WHERE id=?", p.ID).Scan(&n); e != nil {
				return nil, e
			}
			if n > 0 {
				return nil, fmt.Errorf("附件 ID 已被占用")
			}
			var b []byte
			if e := db.QueryRow("SELECT value FROM host_uploads WHERE id=?", p.ID).Scan(&b); e == nil {
				var u upload
				if json.Unmarshal(b, &u) != nil || u.Scope != scope || u.Name != safeName(p.Name) || u.Size != p.Size || u.SHA256 != p.SHA256 {
					return nil, fmt.Errorf("上传元数据不一致")
				}
				_, info, e := s.pendingFile(p.ID, u.Name)
				if e != nil {
					return nil, e
				}
				return UploadState{ID: p.ID, Offset: info.Size()}, nil
			} else if !errors.Is(e, sql.ErrNoRows) {
				return nil, e
			}
		}
		db, e := s.open()
		if e != nil {
			return nil, e
		}
		defer db.Close()
		if e = s.pruneUploads(db); e != nil {
			return nil, e
		}
		var count int
		if e = db.QueryRow("SELECT count(*) FROM host_uploads").Scan(&count); e != nil {
			return nil, e
		}
		if count >= 8 {
			return nil, fmt.Errorf("同时上传数量过多")
		}
		id := p.ID
		if id == "" {
			var random [32]byte
			if _, e := rand.Read(random[:]); e != nil {
				return nil, e
			}
			id = hex.EncodeToString(random[:])
		}
		u := upload{Scope: scope, Name: safeName(p.Name), Size: p.Size, SHA256: p.SHA256, Created: time.Now().Unix()}
		raw, e := json.Marshal(u)
		if e != nil {
			return nil, e
		}
		tx, e := db.Begin()
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		if _, e = tx.Exec("INSERT INTO host_uploads VALUES(?,?,?,?)", id, scope, u.Created, raw); e != nil {
			return nil, e
		}
		part := filepath.Join(s.Root, "uploads", id+".part")
		if e := os.WriteFile(part, nil, 0600); e != nil {
			return nil, e
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
		return UploadState{ID: id}, nil
	}
	if !validID(p.ID) {
		return nil, fmt.Errorf("无效附件 ID")
	}
	if method == "attachment.finish" || method == "attachment.status" {
		if r, e := s.load(scope, p.ID); e == nil {
			return UploadState{ID: p.ID, Offset: r.Meta.Size, Attachment: &r.Meta}, nil
		}
	}
	var u upload
	db, e := s.open()
	if e != nil {
		return nil, e
	}
	defer db.Close()
	var b []byte
	e = db.QueryRow("SELECT value FROM host_uploads WHERE id=? AND scope=?", p.ID, scope).Scan(&b)
	if e != nil || json.Unmarshal(b, &u) != nil || u.Scope != scope {
		return nil, fmt.Errorf("上传不存在、已过期或不属于当前会话")
	}
	partPath, info, e := s.pendingFile(p.ID, u.Name)
	if e != nil {
		return nil, e
	}
	switch method {
	case "attachment.status":
		return UploadState{ID: p.ID, Offset: info.Size()}, nil
	case "attachment.abort":
		if err := os.Remove(partPath); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if _, e = db.Exec("DELETE FROM host_uploads WHERE id=? AND scope=?", p.ID, scope); e != nil {
			return nil, e
		}
		return nil, nil
	case "attachment.write":
		if len(p.Data) > (ChunkSize*4/3)+4 {
			return nil, fmt.Errorf("附件分块过大")
		}
		data, e := base64.StdEncoding.DecodeString(p.Data)
		if e != nil || len(data) == 0 || len(data) > ChunkSize || p.Offset < 0 || p.Offset+int64(len(data)) > u.Size || p.Offset > info.Size() {
			return nil, fmt.Errorf("无效上传分块或偏移")
		}
		f, e := os.OpenFile(partPath, os.O_RDWR, 0600)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		if p.Offset < info.Size() {
			previous := make([]byte, len(data))
			n, _ := f.ReadAt(previous, p.Offset)
			if n != len(data) || !bytes.Equal(previous, data) {
				return nil, fmt.Errorf("重试分块与已收到的内容不一致")
			}
		} else {
			if _, e := f.WriteAt(data, p.Offset); e != nil {
				return nil, e
			}
		}
		return UploadState{ID: p.ID, Offset: max(info.Size(), p.Offset+int64(len(data)))}, nil
	case "attachment.finish":
		if info.Size() != u.Size {
			return nil, fmt.Errorf("文件尚未上传完成")
		}
		r, e := s.finishUpload(ctx, scope, p.ID, partPath, u)
		if e != nil {
			return nil, e
		}
		return UploadState{ID: p.ID, Offset: r.Meta.Size, Attachment: &r.Meta}, nil
	}
	return nil, fmt.Errorf("不支持的附件操作")
}

// A pending transfer owns one file, including a verified input renamed just
// before a crash. A committed input belongs to its session and never expires here.
func (s *Store) pruneUploads(db *appdb.Handle) error {
	cutoff := time.Now().Add(-24 * time.Hour)
	rows, err := db.Query("SELECT id,value FROM host_uploads WHERE created<? AND id NOT IN (SELECT id FROM host_assets)", cutoff.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		var u upload
		if !validID(id) || json.Unmarshal(raw, &u) != nil {
			continue
		}
		path, info, err := s.pendingFile(id, u.Name)
		if err == nil {
			if !info.ModTime().Before(cutoff) {
				continue
			}
			if err = os.Remove(path); err != nil {
				return err
			}
			if filepath.Base(filepath.Dir(path)) == id {
				_ = os.Remove(filepath.Dir(path))
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if _, err = db.Exec("DELETE FROM host_uploads WHERE id=? AND scope=?", id, u.Scope); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Orphan staging files can also precede a rolled-back begin or import.
	entries, err := os.ReadDir(filepath.Join(s.Root, "uploads"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if strings.HasPrefix(entry.Name(), ".import-") || strings.HasPrefix(entry.Name(), ".diff-") || (strings.HasSuffix(entry.Name(), ".part") && validID(strings.TrimSuffix(entry.Name(), ".part"))) {
			_ = os.Remove(filepath.Join(s.Root, "uploads", entry.Name()))
		}
	}
	return nil
}

// A process may stop after renaming the verified staging file and before
// publishing its record. The pending row still owns the same named input.
func (s *Store) pendingFile(id, name string) (string, os.FileInfo, error) {
	path := filepath.Join(s.Root, "uploads", id+".part")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		path = filepath.Join(s.Root, "inputs", id, safeName(name))
		info, err = os.Lstat(path)
	}
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("附件位置不是文件")
	}
	return path, info, err
}

func (s *Store) finishUpload(ctx context.Context, scope, id, partPath string, u upload) (record, error) {
	r := record{Scope: scope, Meta: provider.Attachment{ID: id, Name: u.Name, Kind: "file", State: "ready"}}
	root := filepath.Join(s.Root, "inputs")
	rel := filepath.Join(id, safeName(u.Name))
	dest := filepath.Join(root, rel)
	f, err := os.Open(partPath)
	if err != nil {
		return r, err
	}
	err = s.indexFile(ctx, &r, f, root, rel)
	if err = errors.Join(err, f.Close()); err != nil {
		return r, err
	}
	if r.Meta.Size != u.Size || r.Meta.SHA256 != u.SHA256 {
		return r, errors.New("附件校验失败，请重新上传")
	}
	if partPath != dest {
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return r, err
		}
		fs, err := os.OpenRoot(s.Root)
		if err != nil {
			return r, err
		}
		defer fs.Close()
		if err := fs.Rename(filepath.Join("uploads", id+".part"), filepath.Join("inputs", rel)); err != nil {
			return r, err
		}
	}
	return r, s.archive(r)
}

// Input resolves only a completed attachment in this exact Provider/session.
func (s *Store) Input(scope, id string) (provider.Attachment, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, e := s.load(scope, id)
	if e != nil {
		return r.Meta, "", e
	}
	if !validID(r.Meta.SHA256) || r.Meta.Size > MaxFileSize {
		return r.Meta, "", errors.New("附件不可用")
	}
	if r.File != nil {
		// Revalidate the complete source before handing its path to the Agent.
		in, err := s.openContent(r, r.Meta.SHA256)
		if err != nil {
			return r.Meta, "", err
		}
		defer in.Close()
		if _, err := io.Copy(io.Discard, io.NewSectionReader(in, 0, r.Meta.Size)); err != nil {
			return r.Meta, "", err
		}
		return r.Meta, filepath.Join(r.File.Root, r.File.Path), nil
	}
	dir := filepath.Join(s.Root, "inputs", id)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return r.Meta, "", e
	}
	path := filepath.Join(dir, safeName(r.Meta.Name))
	info, err := os.Stat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return r.Meta, "", errors.New("附件位置不是文件")
		}
		return r.Meta, path, nil
	}
	if !os.IsNotExist(err) {
		return r.Meta, "", err
	}
	in, err := s.openContent(r, r.Meta.SHA256)
	if err != nil {
		return r.Meta, "", err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return r.Meta, "", err
	}
	_, e = io.CopyN(out, io.NewSectionReader(in, 0, r.Meta.Size), r.Meta.Size)
	ce := out.Close()
	if e != nil || ce != nil {
		_ = os.Remove(path)
		return r.Meta, "", errors.Join(e, ce)
	}
	return r.Meta, path, nil
}

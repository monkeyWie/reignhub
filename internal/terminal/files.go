package terminal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/device"
)

var (
	ErrFileChecksum    = errors.New("文件校验失败")
	ErrFileDestination = errors.New("目标已存在或无法访问，请选择其他文件名")
)

// Destination is the absolute local write path. Readers have no destination.
func (t *Transfer) Destination() string { return t.dest }

const BlockSize = 256 << 10

type FileRequest struct {
	ID     string `json:"id,omitempty"`
	Path   string `json:"path,omitempty"`
	Write  bool   `json:"write,omitempty"`
	Offset int64  `json:"offset,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Data   []byte `json:"data,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

type FileResult struct {
	ID     string `json:"id,omitempty"`
	Size   int64  `json:"size"`
	Data   []byte `json:"data,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

type Transfer struct {
	file         *os.File
	original     os.FileInfo
	temp, dest   string
	digest       hash.Hash
	size, offset int64
}

func OpenTransfer(p FileRequest) (*Transfer, error) {
	path, err := directPath(p.Path)
	if err != nil {
		return nil, err
	}
	t := &Transfer{digest: sha256.New()}
	if p.Write {
		if p.Size < 0 {
			return nil, errors.New("文件大小无效")
		}
		if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrFileDestination
		}
		t.file, err = os.CreateTemp(filepath.Dir(path), ".reignhub-transfer-*")
		if err != nil {
			return nil, errors.New("无法在目标目录创建文件")
		}
		t.temp, t.dest, t.size = t.file.Name(), path, p.Size
	} else {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("请选择可读取的普通文件")
		}
		t.file, err = os.Open(path)
		if err != nil {
			return nil, errors.New("无法读取文件")
		}
		t.original, err = t.file.Stat()
		if err != nil || !os.SameFile(info, t.original) {
			t.Close()
			return nil, errors.New("源文件已变更")
		}
		t.size = t.original.Size()
	}
	return t, nil
}

func (t *Transfer) Size() int64 { return t.size }

func (t *Transfer) Close() {
	if t.file != nil {
		_ = t.file.Close()
		t.file = nil
	}
	if t.temp != "" {
		_ = os.Remove(t.temp)
		t.temp = ""
	}
}

func (t *Transfer) Block(offset int64, data []byte) ([]byte, error) {
	if t.file == nil || offset != t.offset || offset >= t.size {
		return nil, errors.New("文件传输位置无效")
	}
	n := int(min(t.size-offset, BlockSize))
	if t.temp != "" {
		if len(data) != n {
			return nil, errors.New("文件分块大小无效")
		}
		if _, err := t.file.Write(data); err != nil {
			return nil, errors.New("无法写入文件，请检查磁盘空间和权限")
		}
	} else {
		if len(data) > 0 {
			return nil, errors.New("文件传输方向无效")
		}
		data = make([]byte, n)
		if _, err := io.ReadFull(t.file, data); err != nil {
			return nil, errors.New("无法读取完整的源文件")
		}
	}
	t.digest.Write(data)
	t.offset += int64(n)
	if t.temp != "" {
		return nil, nil
	}
	return data, nil
}

// Publish only the complete verified copy. Link fails atomically if a file
// appeared at the destination during transfer.
func (t *Transfer) Finish(want string) (string, error) {
	defer t.Close()
	if t.file == nil || t.offset != t.size {
		return "", errors.New("文件传输未完成")
	}
	sum := hex.EncodeToString(t.digest.Sum(nil))
	if t.temp == "" {
		info, err := t.file.Stat()
		if err != nil || info.Size() != t.size || !info.ModTime().Equal(t.original.ModTime()) {
			return "", errors.New("传输期间源文件已变更")
		}
		return sum, nil
	}
	if want != sum {
		return "", ErrFileChecksum
	}
	if t.file.Close() != nil {
		return "", errors.New("无法保存文件")
	}
	t.file = nil
	if err := os.Link(t.temp, t.dest); err != nil {
		return "", errors.New("无法保存文件，目标已存在或文件系统不支持硬链接")
	}
	return sum, nil
}

type fileEntry struct {
	mu       sync.Mutex
	scope    Scope
	transfer *Transfer
	timer    *time.Timer
}

func (f *fileEntry) cancel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.timer.Stop()
	f.transfer.Close()
}

func (m *Manager) File(ctx context.Context, scope Scope, method string, p FileRequest) (FileResult, error) {
	var result FileResult
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if scope.Owner == "" {
		return result, ErrMissing
	}
	if method == "deviceLink.fileOpen" {
		t, err := OpenTransfer(p)
		if err != nil {
			return result, err
		}
		id := device.Random()
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || len(m.files) >= 8 {
			t.Close()
			return result, errors.New("文件传输不可用或已达到并发上限")
		}
		if m.files == nil {
			m.files = make(map[string]*fileEntry)
		}
		f := &fileEntry{scope: scope, transfer: t}
		m.files[id] = f
		f.timer = time.AfterFunc(90*time.Second, func() { m.endFile(id, f) })
		return FileResult{ID: id, Size: t.size}, nil
	}
	m.mu.Lock()
	f := m.files[p.ID]
	m.mu.Unlock()
	if f == nil || f.scope != scope {
		return result, ErrMissing
	}
	if method == "deviceLink.fileAbort" {
		m.endFile(p.ID, f)
		return result, nil
	}
	if method == "deviceLink.fileFinish" {
		defer m.endFile(p.ID, f)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.timer.Reset(90 * time.Second) {
		f.timer.Stop()
		return result, ErrMissing
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	var err error
	switch method {
	case "deviceLink.fileBlock":
		result.Data, err = f.transfer.Block(p.Offset, p.Data)
	case "deviceLink.fileFinish":
		result.SHA256, err = f.transfer.Finish(p.SHA256)
	default:
		return result, ErrMissing
	}
	return result, err
}

func (m *Manager) endFile(id string, f *fileEntry) {
	m.mu.Lock()
	if m.files[id] == f {
		delete(m.files, id)
	}
	m.mu.Unlock()
	f.cancel()
}

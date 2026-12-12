package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type FolderPage struct {
	PartialName bool     `json:"partialName,omitempty"`
	Path        string   `json:"path"`
	Parent      string   `json:"parent,omitempty"`
	Folders     []Folder `json:"folders"`
	NextCursor  string   `json:"nextCursor,omitempty"`
}

func folderPath(path string) (string, error) {
	if path == "" {
		return os.UserHomeDir()
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("请选择被控端上的绝对路径")
	}
	return filepath.Clean(path), nil
}

func ListFolders(ctx context.Context, path, cursor string) (FolderPage, error) {
	return browseFolders(ctx, path, cursor, false)
}

func CompleteFolder(ctx context.Context, path, cursor string) (FolderPage, error) {
	return browseFolders(ctx, path, cursor, true)
}

func browseFolders(ctx context.Context, path, cursor string, complete bool) (FolderPage, error) {
	path, err := folderPath(path)
	if err != nil {
		return FolderPage{}, err
	}
	offset := 0
	if cursor != "" {
		offset, err = strconv.Atoi(cursor)
		if err != nil || offset < 0 {
			return FolderPage{}, errors.New("无效目录页")
		}
	}
	prefix := ""
	info, err := os.Stat(path)
	if complete && os.IsNotExist(err) {
		prefix = strings.ToLower(filepath.Base(path))
		path = filepath.Dir(path)
		info, err = os.Stat(path)
	}
	if err != nil {
		return FolderPage{}, err
	}
	if !info.IsDir() {
		return FolderPage{}, fmt.Errorf("%s 不是目录", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return FolderPage{}, err
	}
	defer f.Close()
	const batch = 256
	for remaining := offset; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return FolderPage{}, err
		}
		n := min(batch, remaining)
		names, err := f.Readdirnames(n)
		if err != nil {
			return FolderPage{}, err
		}
		remaining -= len(names)
	}
	page := FolderPage{PartialName: prefix != "", Path: path, Folders: []Folder{}}
	if parent := filepath.Dir(path); parent != path {
		page.Parent = parent
	}
	for len(page.Folders) < 64 {
		if err := ctx.Err(); err != nil {
			return FolderPage{}, err
		}
		entries, err := f.ReadDir(64)
		if err != nil && err != io.EOF {
			return FolderPage{}, err
		}
		for _, entry := range entries {
			if prefix != "" && !strings.HasPrefix(strings.ToLower(entry.Name()), prefix) {
				continue
			}
			child := filepath.Join(path, entry.Name())
			isDir := entry.IsDir()
			if entry.Type()&os.ModeSymlink != 0 {
				stat, e := os.Stat(child)
				isDir = e == nil && stat.IsDir()
			}
			if isDir {
				page.Folders = append(page.Folders, Folder{entry.Name(), child})
			}
		}
		offset += len(entries)
		if err == io.EOF {
			break
		}
		if len(page.Folders) >= 64 {
			page.NextCursor = strconv.Itoa(offset)
		}
	}
	sort.Slice(page.Folders, func(i, j int) bool { return page.Folders[i].Name < page.Folders[j].Name })
	return page, nil
}

// EnsureDefaultFolder resolves the execution user's home on the host.
func EnsureDefaultFolder() (Folder, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Folder{}, err
	}
	if !filepath.IsAbs(home) {
		return Folder{}, errors.New("用户目录不是绝对路径")
	}
	path := filepath.Join(home, ".reignhub", "workspace")
	if err := os.MkdirAll(path, 0700); err != nil {
		return Folder{}, err
	}
	return Folder{Name: "workspace", Path: path}, nil
}

func CreateFolder(parent, name string) (Folder, error) {
	if !filepath.IsAbs(parent) || name == "" || name == "." || !filepath.IsLocal(name) || filepath.Base(name) != name {
		return Folder{}, errors.New("请选择上级目录并输入文件夹名")
	}
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0755); err != nil {
		return Folder{}, err
	}
	return Folder{Name: name, Path: path}, nil
}

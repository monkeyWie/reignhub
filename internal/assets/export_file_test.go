package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLargeExportVerifiesDiskIndex(t *testing.T) {
	const size = MaxFileSize + 13
	ctx, scope := t.Context(), Scope("agent", "session")
	root := t.TempDir()
	path := filepath.Join(root, "build.bin")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte("end"), size-3); err != nil {
		t.Fatal(err)
	}
	s := New(t.TempDir())
	a := s.ImportFile(ctx, scope, "output", path, root, false)
	if a.State != "ready" || a.Size != size {
		t.Fatal(a.State, a.Size)
	}
	if _, err := s.Handle(ctx, scope, "attachment.begin", Params{Size: size, SHA256: a.SHA256}); err == nil {
		t.Fatal("oversized upload accepted")
	}
	if _, _, err := s.Input(scope, a.ID); err == nil {
		t.Fatal("oversized export accepted as input")
	}
	s = New(s.Root)
	index := s.blockIndex(a.SHA256)
	if info, err := os.Stat(index); err != nil || info.Size() != ((size+ChunkSize-1)/ChunkSize)*sha256.Size {
		t.Fatal(info, err)
	}
	read := func(scope string) (Chunk, error) {
		v, err := s.Handle(ctx, scope, "attachment.read", Params{ID: a.ID, Offset: size - ChunkSize})
		if err != nil {
			return Chunk{}, err
		}
		return v.(Chunk), nil
	}
	if _, err := read(Scope("agent", "other")); err == nil {
		t.Fatal("cross-session read")
	}
	c, err := read(scope)
	if err != nil {
		t.Fatal(err)
	}
	b, err := base64.StdEncoding.DecodeString(c.Data)
	if err != nil || !c.EOF || len(b) != ChunkSize || !bytes.HasSuffix(b, []byte("end")) {
		t.Fatal("cross-block tail", err)
	}
	if _, err := file.WriteAt([]byte("bad"), size-3); err != nil {
		t.Fatal(err)
	}
	if _, err := read(scope); !errors.Is(err, errExportChanged) {
		t.Fatal("changed source accepted", err)
	}
	if _, err := file.WriteAt([]byte("end"), size-3); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(index, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := read(scope); !errors.Is(err, errExportChanged) {
		t.Fatal("invalid block index accepted", err)
	}
}

func TestCancelledIndexRemovesTemporaryFiles(t *testing.T) {
	s := New(t.TempDir())
	root := t.TempDir()
	path := filepath.Join(root, "temp.bin")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(MaxFileSize + 1); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if a := s.ImportFile(ctx, Scope("agent", "session"), "output", path, root, false); a.State == "ready" {
		t.Fatal("cancelled index published")
	}
	if files, err := os.ReadDir(filepath.Join(s.Root, "indexes")); !os.IsNotExist(err) && (err != nil || len(files) > 0) {
		t.Fatal(files, err)
	}
}

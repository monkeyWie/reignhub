package assets

import (
	"bytes"
	"context"
	"encoding/base64"
	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
	"github.com/monkeyWie/reignhub/pkg/codediff"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func uploadBytes(t *testing.T, s *Store, scope string, data []byte) providerUpload {
	t.Helper()
	call := func(method string, p Params) any {
		t.Helper()
		v, e := s.Handle(context.Background(), scope, "attachment."+method, p)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	id := call("begin", Params{Name: "../../bad\\report.txt", Size: int64(len(data)), SHA256: Hash(data)}).(UploadState).ID
	for offset := 0; offset < len(data); {
		end := min(offset+ChunkSize, len(data))
		p := Params{ID: id, Offset: int64(offset), Data: base64.StdEncoding.EncodeToString(data[offset:end])}
		call("write", p)
		call("write", p) // Lost replies are safe to replay.
		s = New(s.Root)
		state, err := s.Handle(context.Background(), scope, "attachment.status", Params{ID: id})
		if err != nil || state.(UploadState).Offset != int64(end) {
			t.Fatal(state, err)
		}
		offset = end
	}
	finished := call("finish", Params{ID: id}).(UploadState)
	again := call("status", Params{ID: id}).(UploadState)
	if again.Attachment == nil || again.Offset != int64(len(data)) {
		t.Fatal("finished status must survive lost finish reply")
	}
	if finished.Attachment.Name != "report.txt" {
		t.Fatal(finished.Attachment.Name)
	}
	return providerUpload{id: id}
}

type providerUpload struct{ id string }

func readBytes(t *testing.T, s *Store, scope, id string, thumb bool) []byte {
	t.Helper()
	var data []byte
	for {
		v, e := s.Handle(context.Background(), scope, "attachment.read", Params{ID: id, Offset: int64(len(data)), Thumbnail: thumb})
		if e != nil {
			t.Fatal(e)
		}
		c := v.(Chunk)
		b, e := base64.StdEncoding.DecodeString(c.Data)
		if e != nil || len(b) > ChunkSize {
			t.Fatal("invalid block", e)
		}
		data = append(data, b...)
		if c.EOF {
			if int64(len(data)) != c.Size || Hash(data) != c.SHA256 {
				t.Fatal("bad checksum")
			}
			return data
		}
	}
}
func TestUploadResumeScopeAndVerifiedInput(t *testing.T) {
	s := New(t.TempDir())
	scope := Scope("codex-app", "one")
	data := bytes.Repeat([]byte("test file bytes"), 10000)
	u := uploadBytes(t, s, scope, data)
	if !bytes.Equal(readBytes(t, s, scope, u.id, false), data) {
		t.Fatal("data changed")
	}
	for _, method := range []string{"read", "finish", "status", "write", "abort"} {
		if _, e := s.Handle(context.Background(), Scope("codex-cli", "one"), "attachment."+method, Params{ID: u.id}); e == nil {
			t.Fatal("cross-provider access", method)
		}
	}
	_, path, e := s.Input(scope, u.id)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, []byte("agent edited input"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, err := s.Handle(t.Context(), scope, "attachment.read", Params{ID: u.id}); err == nil {
		t.Fatal("served modified input under its original digest")
	}
}
func TestImportPreservesTempImageAcrossRestarts(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "clipboard.png")
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	img.Set(1, 1, color.White)
	var raw bytes.Buffer
	if e := png.Encode(&raw, img); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(path, raw.Bytes(), 0600)
	s := New(root)
	scope := Scope("codex-app", "session")
	a := s.Import(context.Background(), scope, "turn/item", path, false)
	if a.State != "ready" || !a.Thumbnail || a.Width != 32 || a.Height != 16 || a.Kind != "image" {
		t.Fatalf("bad image metadata: %+v", a)
	}
	os.Remove(path)
	s = New(root)
	again := s.Import(context.Background(), scope, "turn/item", path, false)
	if again.ID != a.ID || again.State != "ready" || !bytes.Equal(readBytes(t, s, scope, a.ID, false), raw.Bytes()) {
		t.Fatal("temporary image not preserved")
	}
	if len(readBytes(t, s, scope, a.ID, true)) == 0 {
		t.Fatal("thumbnail empty")
	}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw.Bytes())
	for range 2 {
		a = s.Import(context.Background(), scope, "inline", dataURI, false)
		if a.Source != "" || a.Kind != "image" || a.SHA256 != Hash(raw.Bytes()) {
			t.Fatal("inline image invalid")
		}
	}
}
func TestUploadRejectsInvalidDataAndAborts(t *testing.T) {
	s := New(t.TempDir())
	ctx := context.Background()
	scope := Scope("p", "s")
	for _, p := range []Params{{Size: MaxFileSize + 1, SHA256: Hash(nil)}, {Size: -1, SHA256: Hash(nil)}, {Size: 1, SHA256: "invalid"}} {
		if _, e := s.Handle(ctx, scope, "attachment.begin", p); e == nil {
			t.Fatal("invalid begin accepted")
		}
	}
	v, e := s.Handle(ctx, scope, "attachment.begin", Params{Name: "f", Size: 3, SHA256: Hash([]byte("abc"))})
	if e != nil {
		t.Fatal(e)
	}
	id := v.(UploadState).ID
	if _, e = s.Handle(ctx, scope, "attachment.write", Params{ID: id, Offset: 1, Data: "YQ=="}); e == nil {
		t.Fatal("out of order accepted")
	}
	s.Handle(ctx, scope, "attachment.write", Params{ID: id, Data: "eHl6"})
	if _, e = s.Handle(ctx, scope, "attachment.finish", Params{ID: id}); e == nil {
		t.Fatal("bad hash accepted")
	}
	if _, e = s.Handle(ctx, scope, "attachment.write", Params{ID: id, Data: "YWJj"}); e == nil {
		t.Fatal("changed duplicate accepted")
	}
	s.Handle(ctx, scope, "attachment.abort", Params{ID: id})
	if _, e = s.Handle(ctx, scope, "attachment.status", Params{ID: id}); e == nil {
		t.Fatal("aborted upload remains")
	}
	if _, _, e = s.Input(scope, id); e == nil {
		t.Fatal("aborted file usable by agent")
	}
}
func TestControllerCacheIsolationAndEviction(t *testing.T) {
	c := &Cache{Root: t.TempDir()}
	for _, env := range []string{"one", "two"} {
		for _, key := range []string{"recent", "cold", attachmentcache.CheckpointPrefix + "part"} {
			if err := c.Put(env, key, []byte(env)); err != nil {
				t.Fatal(err)
			}
		}
	}
	db, err := c.open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	if _, err := db.Exec("UPDATE download_cache SET touched=?", now.Add(-25*time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE download_cache SET touched=? WHERE key='cold'", now.Add(-8*24*time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	c = &Cache{Root: c.Root}
	b, err := c.Get("two", "recent")
	if err != nil || string(b) != "two" {
		t.Fatal("lost recent preview", err)
	}
	var touched int64
	if err := db.QueryRow("SELECT touched FROM download_cache WHERE env='two' AND key='recent'").Scan(&touched); err != nil || touched < now.UnixNano() {
		t.Fatal("hit did not extend expiry", err)
	}
	for _, key := range []string{"cold", attachmentcache.CheckpointPrefix + "part"} {
		b, err := c.Get("two", key)
		if err != nil || b != nil {
			t.Fatal("expired entry", key, err)
		}
	}
	if err := c.Clear("one"); err != nil {
		t.Fatal(err)
	}
	b, err = c.Get("two", "recent")
	if err != nil || string(b) != "two" {
		t.Fatal("cross-device clear", err)
	}

}

func TestClientUploadIdentitySurvivesLostAcknowledgements(t *testing.T) {
	s := New(t.TempDir())
	ctx := context.Background()
	data := []byte("an attachment uploaded over an unreliable connection")
	id := strings.Repeat("c", 64)
	scope := Scope("agent", "chat")
	p := Params{ID: id, Name: "photo.txt", Size: int64(len(data)), SHA256: Hash(data)}
	begin := func() UploadState {
		t.Helper()
		v, err := s.Handle(ctx, scope, "attachment.begin", p)
		if err != nil {
			t.Fatal(err)
		}
		return v.(UploadState)
	}
	if begin().ID != id || begin().Offset != 0 {
		t.Fatal("begin lost identity")
	}
	chunk := Params{ID: id, Data: base64.StdEncoding.EncodeToString(data)}
	for range 2 {
		if _, err := s.Handle(ctx, scope, "attachment.write", chunk); err != nil {
			t.Fatal("lost ACK retry failed", err)
		}
	}
	if begin().Offset != int64(len(data)) {
		t.Fatal("begin retry reset uploaded bytes")
	}
	for range 2 {
		if _, err := s.Handle(ctx, scope, "attachment.finish", Params{ID: id}); err != nil {
			t.Fatal("finish retry failed", err)
		}
	}
	if begin().Attachment == nil {
		t.Fatal("lost finish ACK did not reconcile")
	}
	if _, err := s.Handle(ctx, Scope("agent", "other-chat"), "attachment.begin", p); err == nil {
		t.Fatal("ID reuse crossed scopes")
	}
	p.Name = "different.txt"
	if _, err := s.Handle(ctx, scope, "attachment.begin", p); err == nil {
		t.Fatal("same ID accepted different metadata")
	}
}

func TestFinishImageAtStoreQuota(t *testing.T) {
	s := New(t.TempDir())
	ctx := t.Context()
	scope := Scope("codex-app", "phone")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 20, 30))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if err := s.init(); err != nil {
		t.Fatal(err)
	}
	occupied := s.object("pressure")
	if err := os.WriteFile(occupied, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(occupied, MaxStoreSize); err != nil {
		t.Fatal(err)
	}
	p := Params{ID: strings.Repeat("a", 64), Name: "phone.png", Size: int64(len(data)), SHA256: Hash(data)}
	if _, err := s.Handle(ctx, scope, "attachment.begin", p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Handle(ctx, scope, "attachment.write", Params{ID: p.ID, Data: base64.StdEncoding.EncodeToString(data)}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s = New(s.Root)
		result, err := s.Handle(ctx, scope, "attachment.finish", Params{ID: p.ID})
		if err != nil {
			t.Fatal(err)
		}
		a := result.(UploadState).Attachment
		if a == nil || a.ID != p.ID || a.SHA256 != p.SHA256 || a.Size != p.Size || a.Kind != "image" {
			t.Fatal(a)
		}
	}
	_, input, err := s.Input(scope, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	echo := s.Import(ctx, scope, "reimport", input, false)
	if echo.State != "ready" || echo.SHA256 != p.SHA256 {
		t.Fatal("could not send and import at archive quota", echo)
	}
	inline := s.Import(ctx, scope, "data-echo", "data:image/png;base64,"+base64.StdEncoding.EncodeToString(data), false)
	if inline.State != "ready" || inline.SHA256 != p.SHA256 || !bytes.Equal(readBytes(t, s, scope, inline.ID, false), data) {
		t.Fatal("inline echo unavailable at full quota", inline)
	}
	if entries, err := os.ReadDir(filepath.Join(s.Root, "uploads")); err != nil || len(entries) != 0 {
		t.Fatal("retained transfer staging", err)
	}
	if used := s.usage(); used != MaxStoreSize {
		t.Fatalf("store uses %d bytes after finish, want %d", used, MaxStoreSize)
	}
	if !bytes.Equal(readBytes(t, s, scope, p.ID, false), data) {
		t.Fatal("original not preserved")
	}
}

func TestFullStoreExportsVerifiedWorkspaceFile(t *testing.T) {
	ctx := t.Context()
	s := New(t.TempDir())
	if err := s.init(); err != nil {
		t.Fatal(err)
	}
	occupied := filepath.Join(s.Root, "objects", "pressure")
	if err := os.WriteFile(occupied, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(occupied, MaxStoreSize); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	data := bytes.Repeat([]byte("artifact"), ChunkSize/2)
	path := filepath.Join(root, "game.apk")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	scope := Scope("codex", "fixture")
	a := s.ImportFile(ctx, scope, "link", path, root, false)
	if a.State != "ready" || a.SHA256 != Hash(data) || a.Size != int64(len(data)) {
		t.Fatal("workspace export unavailable at quota")
	}
	if _, err := os.Stat(s.object(a.SHA256)); !os.IsNotExist(err) {
		t.Fatal("quota exceeded by copied export")
	}
	if got := s.Import(ctx, scope, "arbitrary", path, false); got.State != "storageFull" {
		t.Fatal("unscoped import bypassed quota")
	}
	s = New(s.Root)
	offset := int64(ChunkSize - 9)
	params := Params{ID: a.ID, Offset: offset}
	if _, err := s.Handle(ctx, Scope("codex", "other"), "attachment.read", params); err == nil {
		t.Fatal("another session could read the file")
	}
	value, err := s.Handle(ctx, scope, "attachment.read", params)
	if err != nil {
		t.Fatal(err)
	}
	block, err := base64.StdEncoding.DecodeString(value.(Chunk).Data)
	if err != nil || !bytes.Equal(block, data[offset:offset+ChunkSize]) {
		t.Fatal("resumed download changed bytes")
	}
	if err := os.Remove(occupied); err != nil {
		t.Fatal(err)
	}
	_, input, err := s.Input(scope, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(input); err != nil || !bytes.Equal(got, data) {
		t.Fatal("materialized input changed bytes")
	}
	data[offset+12] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if value, err := s.Handle(ctx, scope, "attachment.read", params); err == nil || value != nil {
		t.Fatal("returned content after an in-place edit to the requested range")
	}
}

func TestFinishUploadRecoversRenamedInput(t *testing.T) {
	s := New(t.TempDir())
	scope := Scope("agent", "session")
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 12, 9))); err != nil {
		t.Fatal(err)
	}
	data := imageBytes.Bytes()
	p := Params{ID: strings.Repeat("9", 64), Name: "photo.png", Size: int64(len(data)), SHA256: Hash(data)}
	if _, err := s.Handle(t.Context(), scope, "attachment.begin", p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Handle(t.Context(), scope, "attachment.write", Params{ID: p.ID, Data: base64.StdEncoding.EncodeToString(data)}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Root, "inputs", p.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(s.Root, "uploads", p.ID+".part"), filepath.Join(dir, p.Name)); err != nil {
		t.Fatal(err)
	}
	s = New(s.Root)
	if v, err := s.Handle(t.Context(), scope, "attachment.begin", p); err != nil || v.(UploadState).Offset != p.Size {
		t.Fatal("cannot reconcile after rename", err)
	}
	if _, err := s.Handle(t.Context(), scope, "attachment.finish", p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Handle(t.Context(), scope, "attachment.abort", p); err == nil {
		t.Fatal("abort accepted a committed input")
	}
	if !bytes.Equal(readBytes(t, s, scope, p.ID, false), data) {
		t.Fatal("committed input changed")
	}
	if b := readBytes(t, s, scope, p.ID, true); bytes.Equal(b, data) || len(b) == 0 {
		t.Fatal("missing derived thumbnail")
	}
	if other := s.Import(t.Context(), Scope("agent", "other"), "echo", filepath.Join(dir, p.Name), false); other.State == "ready" {
		t.Fatal("input echo crossed sessions")
	}
}

func TestStoreDiffAndScopeIsolation(t *testing.T) {
	s := New(t.TempDir())
	scope := Scope("antigravity", "session-1")
	largeHunks := "@@ -1,1 +1,220 @@\n-old\n" + strings.Repeat("+line of diff content here\n", 220)
	smallHunks := "@@ -1,1 +1,1 @@\n-a\n+b\n"
	files := s.OffloadDiffs(scope, []codediff.File{
		{Path: "small.go", Hunks: smallHunks, Added: 1, Deleted: 1},
		{Path: "large.go", Hunks: largeHunks, Added: 220, Deleted: 1},
	})
	if files[0].Hunks != smallHunks || files[0].AssetID != "" {
		t.Fatalf("small diff should remain inline: %+v", files[0])
	}
	if files[1].Hunks != "" || files[1].AssetID == "" || files[1].Added != 220 || files[1].Deleted != 1 || files[1].Unavailable {
		t.Fatalf("large diff should offload with intact counts: %+v", files[1])
	}
	// Deduplicates identical patch in same scope.
	id2, sha2, sz2, err := s.StoreDiff(scope, largeHunks)
	if err != nil || id2 != files[1].AssetID || sha2 != files[1].AssetSHA256 || sz2 != files[1].AssetSize {
		t.Fatalf("dedup mismatch: %q %q %d %v", id2, sha2, sz2, err)
	}
	if got := string(readBytes(t, s, scope, files[1].AssetID, false)); got != largeHunks {
		t.Fatal("read back diff did not match stored hunks")
	}
	// Cross-session read must be rejected.
	if _, err := s.Handle(t.Context(), Scope("antigravity", "session-2"), "attachment.read", Params{ID: files[1].AssetID}); err == nil {
		t.Fatal("diff read crossed session scope")
	}
}

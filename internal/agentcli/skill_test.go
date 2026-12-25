//go:build (darwin && !ios) || (linux && !android) || windows

package agentcli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSharedSkillLifecycle(t *testing.T) {
	home := t.TempDir()
	first, second := managed([]byte("first")), managed([]byte("second"))
	path, err := reconcileSkills(home, first)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(home, ".reignhub", "skills", "reignhub", "SKILL.md") {
		t.Fatal(path)
	}
	entries := []string{filepath.Join(home, ".agents", "skills", "reignhub"), filepath.Join(home, ".claude", "skills", "reignhub")}
	verify := func(content []byte) {
		t.Helper()
		source, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			dst, err := os.Readlink(entry)
			if err != nil || dst != filepath.Dir(path) {
				t.Fatalf("not linked: %s %s %v", entry, dst, err)
			}
			f := filepath.Join(entry, "SKILL.md")
			info, err := os.Stat(f)
			if err != nil || !os.SameFile(source, info) {
				t.Fatal("copies instead of shared file", err)
			}
			b, err := os.ReadFile(f)
			if err != nil || !bytes.Equal(b, content) {
				t.Fatal("content mismatch", err)
			}
		}
	}
	verify(first)
	old, _ := os.Stat(path)
	if _, err := reconcileSkills(home, first); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !os.SameFile(old, info) {
		t.Fatal("rewrote unchanged file")
	}
	if _, err := reconcileSkills(home, second); err != nil {
		t.Fatal(err)
	}
	verify(second)
	if err := os.Remove(entries[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcileSkills(home, second); err != nil {
		t.Fatal(err)
	}
	verify(second)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcileSkills(home, first); err != nil {
		t.Fatal(err)
	}
	verify(first)
	for range 2 {
		if _, err := reconcileSkills(home, nil); err != nil {
			t.Fatal(err)
		}
		for _, f := range append(entries, path) {
			if _, err := os.Lstat(f); !os.IsNotExist(err) {
				t.Fatal("stale entry", f, err)
			}
		}
	}
}

func TestSharedSkillPreservesEdits(t *testing.T) {
	home := t.TempDir()
	path, err := reconcileSkills(home, managed([]byte("initial")))
	if err != nil {
		t.Fatal(err)
	}
	edited := append([]byte("my edits\n"), managed([]byte("initial"))...)
	if err := os.WriteFile(filepath.Join(home, ".claude", "skills", "reignhub", "SKILL.md"), edited, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcileSkills(home, managed([]byte("update"))); !errors.Is(err, os.ErrExist) {
		t.Fatal("did not report edit", err)
	}
	if _, err := reconcileSkills(home, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, edited) {
		t.Fatal("lost manual changes")
	}
}

func TestSharedSkillAvoidsForeignLinks(t *testing.T) {
	for _, part := range []string{".agents/skills/reignhub", ".claude/skills", ".reignhub/skills/reignhub"} {
		t.Run(part, func(t *testing.T) {
			home := t.TempDir()
			other := t.TempDir()
			link := filepath.Join(home, part)
			if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
				t.Fatal(err)
			}
			if err := linkSkillDir(other, link); err != nil {
				t.Fatal(err)
			}
			defer os.Remove(link)
			if _, err := reconcileSkills(home, managed([]byte("test"))); err == nil {
				t.Fatal("foreign link should be reported")
			}
			_, _ = reconcileSkills(home, nil)
			if target, err := os.Readlink(link); err != nil || target != other {
				t.Fatal("changed another link", err)
			}
			if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
				t.Fatal("wrote through a redirect")
			}
		})
	}
}

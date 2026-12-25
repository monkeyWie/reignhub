package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeReferenceFile(t *testing.T, root, rel, data string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSearchReferencesRanksRelativePaths(t *testing.T) {
	root := t.TempDir()
	for _, entry := range []string{"README.md", "src/README.md", "src/Readme-test.md", "docs/输入框设计.md", "docs/README file.md"} {
		writeReferenceFile(t, root, entry, "")
	}
	for _, tt := range []struct {
		query string
		want  []FileReference
	}{
		{"", []FileReference{{"README.md", false}, {"docs/README file.md", false}, {"docs/输入框设计.md", false}, {"src/README.md", false}, {"src/Readme-test.md", false}, {"docs", true}, {"src", true}}},
		{"rDm", []FileReference{{"README.md", false}, {"docs/README file.md", false}, {"src/README.md", false}, {"src/Readme-test.md", false}}},
		{"src/rdm", []FileReference{{"src/README.md", false}, {"src/Readme-test.md", false}}},
		{"输框", []FileReference{{"docs/输入框设计.md", false}}},
		{"dcs", []FileReference{{"docs/README file.md", false}, {"docs/输入框设计.md", false}, {"docs", true}}},
		{"docs", []FileReference{{"docs/README file.md", false}, {"docs/输入框设计.md", false}, {"docs", true}}},
		{"../", []FileReference{}},
	} {
		got, partial, err := SearchReferences(t.Context(), root, tt.query)
		if err != nil || partial || !slices.Equal(got, tt.want) {
			t.Errorf("query %q: %v, partial = %v, err = %v", tt.query, got, partial, err)
		}
	}
}

func TestSearchReferencesUsesScopedGitignoreRules(t *testing.T) {
	root := t.TempDir()
	writeReferenceFile(t, root, ".gitignore", "# ignored\r\n/root-only\n*.log\n!keep.log\n**/build/\ncache/**\n!cache/ok\nfoo/**/temp?.go\n\\!literal\nfile[!a].txt\n")
	writeReferenceFile(t, root, "src/.gitignore", "!safe.log\nkeep.log\n/local\n")
	for _, name := range []string{".git/config", "root-only", "src/root-only", "app.log", "keep.log", "src/keep.log", "src/safe.log", "src/local", "src/sub/local", "src/sub/build/binary", "cache/private", "cache/ok", "foo/temp1.go", "foo/x/temp2.go", "foo/x/temp22.go", "!literal", "fileb.txt", "filea.txt"} {
		writeReferenceFile(t, root, name, "")
	}
	got, partial, err := SearchReferences(t.Context(), root, "")
	if err != nil || partial {
		t.Fatal(got, partial, err)
	}
	var names []string
	for _, item := range got {
		names = append(names, item.Path)
	}
	want := []string{".gitignore", "filea.txt", "keep.log", "cache/ok", "src/.gitignore", "src/root-only", "src/safe.log", "foo/x/temp22.go", "src/sub/local", "cache", "foo", "src", "foo/x", "src/sub"}
	if !slices.Equal(names, want) {
		t.Fatal(names)
	}
}

func TestSearchReferencesDoesNotFollowLinks(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	writeReferenceFile(t, root, "README.md", "")
	writeReferenceFile(t, other, "external", "*.md")
	for name, target := range map[string]string{"outside": other, "outside-file": filepath.Join(other, "external"), ".gitignore": filepath.Join(other, "external"), "cycle": root} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skip(err)
		}
	}
	got, partial, err := SearchReferences(t.Context(), root, "")
	if err != nil || partial || !slices.Equal(got, []FileReference{{"README.md", false}}) {
		t.Fatal(got, partial, err)
	}
}

func TestSearchReferencesLimitsAndRecovery(t *testing.T) {
	root := t.TempDir()
	for i := maxReferenceResults; i >= 0; i-- {
		writeReferenceFile(t, root, fmt.Sprintf("item-%03d", i), "")
	}
	writeReferenceFile(t, root, "nested/item", "")
	got, partial, err := SearchReferences(t.Context(), root, "item")
	if err != nil || !partial || len(got) != maxReferenceResults || got[0].Path != "nested/item" || got[1].Path != "item-000" {
		t.Fatal(got, partial, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := SearchReferences(ctx, root, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := SearchReferences(t.Context(), ".", ""); err == nil {
		t.Fatal("accepted relative workspace")
	}
	if _, _, err := SearchReferences(t.Context(), root, strings.Repeat("a", maxReferencePath+1)); err == nil {
		t.Fatal("accepted oversized query")
	}
	writeReferenceFile(t, root, "nested/.gitignore", strings.Repeat("a", 65537))
	if got, partial, err := SearchReferences(t.Context(), root, "nested/item"); err != nil || !partial || len(got) != 0 {
		t.Fatal(got, partial, err)
	}
	writeReferenceFile(t, root, "nested/.gitignore", "")
	if got, partial, err := SearchReferences(t.Context(), root, "nested/item"); err != nil || partial || len(got) != 1 {
		t.Fatal(got, partial, err)
	}
}

func TestSearchReferencesFilesBeforeFoldersAtLimit(t *testing.T) {
	root := t.TempDir()
	for i := range maxReferenceResults {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("folder-%03d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeReferenceFile(t, root, "folder-063/deep/note.md", "")
	got, partial, err := SearchReferences(t.Context(), root, "")
	if err != nil || !partial || len(got) != maxReferenceResults || got[0].Path != "folder-063/deep/note.md" || !got[1].Directory {
		t.Fatal(got, partial, err)
	}
	for i := range maxReferenceResults {
		writeReferenceFile(t, root, fmt.Sprintf("docs/%03d.md", i), "")
	}
	got, partial, err = SearchReferences(t.Context(), root, "docs")
	if err != nil || !partial || len(got) != maxReferenceResults || got[0].Path != "docs/000.md" || got[len(got)-1] != (FileReference{"docs", true}) {
		t.Fatal(got, partial, err)
	}
}

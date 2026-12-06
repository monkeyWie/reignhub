package codediff

import (
	"strings"
	"testing"
)

func TestComparePreservesPatchContent(t *testing.T) {
	f := Compare("a b.txt", "context\n--old\nlast", "context\n++new\nlast\n")
	if f.Unavailable || f.Added != 2 || f.Deleted != 2 || !strings.Contains(f.Hunks, "+++new\n") || !strings.Contains(f.Hunks, "\\ No newline at end of file") {
		t.Fatal(f)
	}
	for _, s := range []string{"@@ -1 +1 @@\n-old\n", "@@ -x +1 @@\n-a\n+b\n", strings.Repeat("x", MaxPatchBytes+1)} {
		if !Unified("src.go", s).Unavailable {
			t.Fatal("invalid patch accepted")
		}
	}
	if f := Compare("empty", "", ""); f.Unavailable || f.Added+f.Deleted != 0 {
		t.Fatal(f)
	}
}
func TestGitTurnDiffMixedFiles(t *testing.T) {
	raw := "diff --git a/one.go b/one.go\n--- a/one.go\n+++ b/one.go\n@@ -2,1 +2,2 @@\n-old\n+new\n+line\ndiff --git a/old b/new name\nsimilarity index 100%\nrename from old\nrename to new name\ndiff --git a/gone b/gone\n--- a/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\n"
	f := GitFiles(raw)
	if len(f) != 3 || f[0].Added != 2 || f[0].Deleted != 1 || f[1].From != "old" || f[1].Path != "new name" || f[1].Unavailable || f[2].Path != "gone" || f[2].Deleted != 1 {
		t.Fatal(f)
	}
}

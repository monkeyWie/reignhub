package codediff

import (
	"fmt"
	"math/rand/v2"
	"strconv"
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
	if f := Compare("pure-add.txt", "", "one\ntwo\n"); f.Unavailable || f.Added != 2 || f.Deleted != 0 {
		t.Fatal(f)
	}
	if f := Compare("pure-del.txt", "one\ntwo\n", ""); f.Unavailable || f.Added != 0 || f.Deleted != 2 {
		t.Fatal(f)
	}
}

func TestCompareLargeFileSmallEdit(t *testing.T) {
	var oldBuf, newBuf strings.Builder
	for i := range 4000 {
		line := fmt.Sprintf("line %04d: %s\n", i, strings.Repeat("content-", 8))
		oldBuf.WriteString(line)
		if i == 1999 {
			newBuf.WriteString("line 1999: modified value\n")
			newBuf.WriteString("line 1999b: inserted line\n")
		} else {
			newBuf.WriteString(line)
		}
	}
	// Combined input exceeds 500 KiB (well above the old 192 KiB cap).
	if oldBuf.Len()+newBuf.Len() < 500<<10 {
		t.Fatalf("fixture too small: %d", oldBuf.Len()+newBuf.Len())
	}
	f := Compare("docs/large.md", oldBuf.String(), newBuf.String())
	if f.Unavailable || f.Added != 2 || f.Deleted != 1 {
		t.Fatalf("unexpected diff result: %+v", f)
	}
	parsed := Unified(f.Path, f.Hunks)
	if parsed.Unavailable || parsed.Added != 2 || parsed.Deleted != 1 {
		t.Fatalf("generated patch failed Unified validation: %+v", parsed)
	}
	if got := applyUnifiedPatch(t, oldBuf.String(), f.Hunks); got != newBuf.String() {
		t.Fatal("applying large-file patch did not reproduce new text")
	}
}

func TestCompareRandomizedRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 99))
	vocab := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta"}
	makeDoc := func(lines int, trailingNewline bool) string {
		var b strings.Builder
		for i := range lines {
			b.WriteString(vocab[rng.IntN(len(vocab))])
			if i < lines-1 || trailingNewline {
				b.WriteByte('\n')
			}
		}
		return b.String()
	}
	for trial := range 200 {
		oldText := makeDoc(rng.IntN(40), rng.IntN(2) == 0)
		newText := makeDoc(rng.IntN(40), rng.IntN(2) == 0)
		f := Compare("trial.txt", oldText, newText)
		if f.Unavailable {
			t.Fatalf("trial %d unavailable", trial)
		}
		if oldText == newText {
			if f.Hunks != "" || f.Added != 0 || f.Deleted != 0 {
				t.Fatalf("trial %d identical texts produced diff: %+v", trial, f)
			}
			continue
		}
		parsed := Unified(f.Path, f.Hunks)
		if parsed.Unavailable || parsed.Added != f.Added || parsed.Deleted != f.Deleted {
			t.Fatalf("trial %d invalid patch: %+v vs %+v\n%s", trial, f, parsed, f.Hunks)
		}
		got := applyUnifiedPatch(t, oldText, f.Hunks)
		if got != newText {
			t.Fatalf("trial %d round-trip mismatch:\nold=%q\nnew=%q\ngot=%q\nhunks=\n%s", trial, oldText, newText, got, f.Hunks)
		}
	}
}

func TestCompareScatteredEditsAndFallback(t *testing.T) {
	var oldLines, newLines []string
	for i := range 2000 {
		line := fmt.Sprintf("row-%d\n", i)
		oldLines = append(oldLines, line)
		if i%97 == 0 {
			newLines = append(newLines, fmt.Sprintf("changed-%d\n", i))
		} else {
			newLines = append(newLines, line)
		}
	}
	oldText, newText := strings.Join(oldLines, ""), strings.Join(newLines, "")
	f := Compare("scattered.go", oldText, newText)
	if f.Unavailable || f.Added != 21 || f.Deleted != 21 {
		t.Fatalf("unexpected scattered result: %+v", f)
	}
	if got := applyUnifiedPatch(t, oldText, f.Hunks); got != newText {
		t.Fatal("scattered round-trip failed")
	}
}

func TestOffloadPreservesCountsAndCapsInline(t *testing.T) {
	small := File{Path: "small.go", Hunks: "@@ -1,1 +1,1 @@\n-a\n+b\n", Added: 1, Deleted: 1}
	largeHunk := "@@ -1,1 +1,200 @@\n-old\n" + strings.Repeat("+added line of code here\n", 200)
	large := File{Path: "large.go", Hunks: largeHunk, Added: 200, Deleted: 1}
	stored := map[string]string{}
	out := Offload([]File{small, large}, func(hunks string) (string, string, int64, error) {
		id := fmt.Sprintf("%064x", len(stored)+1)
		sha := fmt.Sprintf("%064x", len(hunks))
		stored[id] = hunks
		return id, sha, int64(len(hunks)), nil
	})
	if out[0].Hunks == "" || out[0].AssetID != "" {
		t.Fatalf("small file should stay inline: %+v", out[0])
	}
	if out[1].Hunks != "" || out[1].AssetID == "" || out[1].Added != 200 || out[1].Deleted != 1 || out[1].Unavailable {
		t.Fatalf("large file should offload while preserving counts: %+v", out[1])
	}
	if stored[out[1].AssetID] != largeHunk {
		t.Fatal("stored hunks mismatch")
	}
	// Bounded must preserve stored references without marking them unavailable.
	bounded := Bounded(out)
	if bounded[1].Unavailable || bounded[1].AssetID != out[1].AssetID || bounded[1].Added != 200 {
		t.Fatalf("Bounded corrupted offloaded file: %+v", bounded[1])
	}
}

func TestGitTurnDiffMixedFiles(t *testing.T) {
	raw := "diff --git a/one.go b/one.go\n--- a/one.go\n+++ b/one.go\n@@ -2,1 +2,2 @@\n-old\n+new\n+line\ndiff --git a/old b/new name\nsimilarity index 100%\nrename from old\nrename to new name\ndiff --git a/gone b/gone\n--- a/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\n"
	f := GitFiles(raw)
	if len(f) != 3 || f[0].Added != 2 || f[0].Deleted != 1 || f[1].From != "old" || f[1].Path != "new name" || f[1].Unavailable || f[2].Path != "gone" || f[2].Deleted != 1 {
		t.Fatal(f)
	}
}

func BenchmarkCompareLargeFileSmallEdit(b *testing.B) {
	var oldBuf, newBuf strings.Builder
	for i := range 10000 {
		line := fmt.Sprintf("const entry_%05d = %q\n", i, "some representative source code line value")
		oldBuf.WriteString(line)
		if i == 5000 {
			newBuf.WriteString("const entry_05000 = \"updated\"\n")
		} else {
			newBuf.WriteString(line)
		}
	}
	oldText, newText := oldBuf.String(), newBuf.String()
	b.ResetTimer()
	for range b.N {
		f := Compare("bench.go", oldText, newText)
		if f.Unavailable || f.Added != 1 || f.Deleted != 1 {
			b.Fatal(f)
		}
	}
}

func applyUnifiedPatch(t *testing.T, oldText, hunks string) string {
	t.Helper()
	oldLines := contentLines(oldText)
	var out []string
	pos := 0
	rawLines := strings.Split(strings.TrimSuffix(hunks, "\n"), "\n")
	for i := 0; i < len(rawLines); {
		line := rawLines[i]
		if !strings.HasPrefix(line, "@@ ") {
			t.Fatalf("unexpected line %q", line)
		}
		header, _, _ := strings.Cut(strings.TrimPrefix(line, "@@ "), " @@")
		fields := strings.Fields(header)
		oldSpec := strings.TrimPrefix(fields[0], "-")
		startStr, countStr, hasCount := strings.Cut(oldSpec, ",")
		start, _ := strconv.Atoi(startStr)
		count := 1
		if hasCount {
			count, _ = strconv.Atoi(countStr)
		}
		hunkStart := start - 1
		if count == 0 {
			hunkStart = start
		}
		for pos < hunkStart {
			out = append(out, oldLines[pos])
			pos++
		}
		i++
		for i < len(rawLines) && !strings.HasPrefix(rawLines[i], "@@ ") {
			body := rawLines[i]
			if strings.HasPrefix(body, "\\ ") {
				i++
				continue
			}
			noNewline := i+1 < len(rawLines) && strings.HasPrefix(rawLines[i+1], "\\ ")
			content := body[1:]
			if !noNewline {
				content += "\n"
			}
			switch body[0] {
			case ' ':
				if oldLines[pos] != content {
					t.Fatalf("context mismatch at %d: got %q want %q", pos, oldLines[pos], content)
				}
				out = append(out, content)
				pos++
			case '-':
				if oldLines[pos] != content {
					t.Fatalf("delete mismatch at %d: got %q want %q", pos, oldLines[pos], content)
				}
				pos++
			case '+':
				out = append(out, content)
			}
			i++
		}
	}
	for pos < len(oldLines) {
		out = append(out, oldLines[pos])
		pos++
	}
	return strings.Join(out, "")
}

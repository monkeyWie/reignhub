package workspace

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Directory rules are immutable and shared by all their descendants. Walking
// only visible directories also enforces Git's parent exclusion rule.
type referenceRules struct {
	parent   *referenceRules
	prefix   string
	patterns []referencePattern
}

type referencePattern struct {
	parts                       []string
	negate, directory, anchored bool
}

func (s *referenceSearch) loadRules(root *os.Root, folder referenceDirectory) (*referenceRules, error) {
	name := filepath.FromSlash(folder.prefix + ".gitignore")
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return folder.rules, nil
	}
	if err != nil {
		return nil, err
	}
	limit := min(64<<10, (256<<10)-s.ignoreBytes)
	if info.Size() > int64(limit) {
		return nil, errors.New("reference ignore rules too large")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit+1)))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("reference ignore rules too large")
	}
	s.ignoreBytes += len(data)
	rules := &referenceRules{parent: folder.rules, prefix: folder.prefix}
	for line := range strings.Lines(strings.TrimPrefix(string(data), "\ufeff")) {
		line = strings.TrimRight(line, "\r\n")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, "\\ ") {
			line = strings.TrimSuffix(line, " ")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line, negate := strings.CutPrefix(line, "!")
		line, directory := strings.CutSuffix(line, "/")
		anchored := strings.Contains(line, "/")
		line = strings.TrimPrefix(line, "/")
		if line == "" {
			continue
		}
		if len(line) > maxReferencePath || len(rules.patterns) >= 1024 {
			return nil, errors.New("reference ignore rules too large")
		}
		parts := strings.Split(strings.ReplaceAll(line, "[!", "[^"), "/")
		rules.patterns = append(rules.patterns, referencePattern{parts, negate, directory, anchored})
	}
	return rules, nil
}

func (rules *referenceRules) ignored(rel, name string, isDir bool) bool {
	for ; rules != nil; rules = rules.parent {
		var parts []string
		for _, pattern := range slices.Backward(rules.patterns) {
			if pattern.directory && !isDir {
				continue
			}
			if !pattern.anchored {
				if ok, _ := path.Match(pattern.parts[0], name); ok {
					return !pattern.negate
				}
				continue
			}
			if parts == nil {
				parts = strings.Split(rel[len(rules.prefix):], "/")
			}
			if pattern.matches(parts) {
				return !pattern.negate
			}
		}
	}
	return false
}

// A full ** component can consume zero or more directories. Retry from
// the most recent ** on mismatch, without recursive wildcard expansion.
func (p referencePattern) matches(parts []string) bool {
	i, j, star, retry := 0, 0, -1, 0
	for j < len(parts) {
		if i < len(p.parts) {
			if p.parts[i] == "**" {
				star, retry = i, j
				i++
				continue
			}
			if ok, _ := path.Match(p.parts[i], parts[j]); ok {
				i++
				j++
				continue
			}
		}
		if star < 0 {
			return false
		}
		retry++
		i, j = star+1, retry
	}
	return i == len(p.parts)
}

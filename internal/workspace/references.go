package workspace

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// FileReference is always relative to the selected execution directory.
type FileReference struct {
	Path      string `json:"path"`
	Directory bool   `json:"directory,omitempty"`
}

const (
	maxReferenceResults = 64
	maxReferenceEntries = 50000
	maxReferenceFolders = 4096
	maxReferencePath    = 1024
)

// An OS directory read can stall on an offline mount even after cancellation.
// Bound outstanding workers independently of session and directory reads.
var referenceWorkers = make(chan struct{}, 4)

// SearchReferences ranks names on the execution host. A partial scan or more
// matches than fit in one response sets truncated. No file contents are returned.
func SearchReferences(ctx context.Context, root, query string) ([]FileReference, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if !filepath.IsAbs(root) || len(query) > maxReferencePath {
		return nil, false, errors.New("invalid reference search")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	select {
	case referenceWorkers <- struct{}{}:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	search := referenceSearch{query: strings.ToLower(filepath.ToSlash(query))}
	done := make(chan error, 1)
	go func() {
		defer func() { <-referenceWorkers }()
		done <- search.scan(ctx, root)
	}()
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case err := <-done:
		if err != nil {
			return nil, false, err
		}
		items := make([]FileReference, len(search.matches))
		for i, match := range search.matches {
			items[i] = match.FileReference
		}
		// A directory name also matches every file beneath it. Keep an
		// exact folder selectable at the end of a full page of files.
		if len(items) == maxReferenceResults && !items[len(items)-1].Directory && search.exactFolder.Path != "" {
			items[len(items)-1] = search.exactFolder.FileReference
		}
		return items, search.truncated, nil
	}
}

type referenceDirectory struct {
	prefix string
	rules  *referenceRules
}

type referenceSearch struct {
	query                string
	folders              []referenceDirectory
	matches              []referenceMatch
	exactFolder          referenceMatch
	entries, ignoreBytes int
	truncated            bool
}

func (s *referenceSearch) scan(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Breadth first so a large subtree cannot displace top-level suggestions.
	s.folders = []referenceDirectory{{}}
	for i := 0; i < len(s.folders); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		folder := s.folders[i]
		if s.entries >= maxReferenceEntries || s.filledShallowerLevel(folder) {
			s.truncated = true
			break
		}
		if err := s.readDirectory(ctx, root, folder); err != nil {
			if i == 0 || ctx.Err() != nil {
				return err
			}
			s.truncated = true
		}
	}
	return nil
}

func (s *referenceSearch) filledShallowerLevel(folder referenceDirectory) bool {
	if s.query != "" || len(s.matches) < maxReferenceResults {
		return false
	}
	// A file at any depth still outranks every directory.
	last := s.matches[maxReferenceResults-1]
	return !last.Directory && strings.Count(folder.prefix, "/") > last.depth
}

func (s *referenceSearch) readDirectory(ctx context.Context, root *os.Root, folder referenceDirectory) error {
	rules, err := s.loadRules(root, folder)
	if err != nil {
		return err
	}
	dir, err := root.Open(filepath.FromSlash(folder.prefix + "."))
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(128)
		if err != nil && err != io.EOF {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.entries++
			if s.entries > maxReferenceEntries {
				s.truncated = true
				return nil
			}
			name := entry.Name()
			if strings.EqualFold(name, ".git") || (!entry.IsDir() && !entry.Type().IsRegular()) {
				continue
			}
			rel := folder.prefix + name
			if len(rel) > maxReferencePath || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				s.truncated = true
				continue
			}
			if rules.ignored(rel, name, entry.IsDir()) {
				continue
			}
			s.consider(FileReference{Path: rel, Directory: entry.IsDir()})
			if entry.IsDir() {
				if len(s.folders) >= maxReferenceFolders {
					s.truncated = true
					continue
				}
				s.folders = append(s.folders, referenceDirectory{rel + "/", rules})
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}

type referenceMatch struct {
	FileReference
	rank, depth int
}

func compareReferences(a, b referenceMatch) int {
	if a.Directory != b.Directory {
		if a.Directory {
			return 1
		}
		return -1
	}
	return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.depth, b.depth), strings.Compare(a.Path, b.Path))
}

func (s *referenceSearch) consider(item FileReference) {
	rank := referenceRank(item.Path, s.query)
	if rank < 0 {
		return
	}
	match := referenceMatch{item, rank, strings.Count(item.Path, "/")}
	if item.Directory && s.query != "" && rank == 0 && (s.exactFolder.Path == "" || compareReferences(match, s.exactFolder) < 0) {
		s.exactFolder = match
	}
	i, _ := slices.BinarySearchFunc(s.matches, match, compareReferences)
	if len(s.matches) >= maxReferenceResults {
		s.truncated = true
		if i == maxReferenceResults {
			return
		}
		s.matches = s.matches[:maxReferenceResults-1]
	}
	s.matches = slices.Insert(s.matches, i, match)
}

func referenceRank(rel, query string) int {
	if query == "" {
		return 0
	}
	rel = strings.ToLower(rel)
	name := rel[strings.LastIndexByte(rel, '/')+1:]
	switch {
	case rel == query || name == query:
		return 0
	case strings.HasPrefix(name, query):
		return 1
	case strings.Contains(name, query):
		return 2
	case strings.Contains(rel, query):
		return 3
	case referenceSubsequence(name, query):
		return 4
	case referenceSubsequence(rel, query):
		return 5
	}
	return -1
}

func referenceSubsequence(value, query string) bool {
	for _, r := range query {
		i := strings.IndexRune(value, r)
		if i < 0 {
			return false
		}
		value = value[i+utf8.RuneLen(r):]
	}
	return true
}

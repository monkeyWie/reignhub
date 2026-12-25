package workspace

import (
	"os"
	"path/filepath"
	"strings"
)

// CheckoutKey identifies the exact working directory inside its checkout.
// Unlike sidebar grouping, a child directory never inherits the parent's key.
func (r *Resolver) CheckoutKey(dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	dir = CanonicalPath(dir)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return ""
	}
	c := r.directory(dir)
	key := r.repositoryKey(c.gitDir)
	rel, err := filepath.Rel(c.root, dir)
	if key == "" || err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return key + ":" + filepath.ToSlash(rel)
}

// MatchCheckout considers only an explicitly registered root or a directory
// below it. Resolve links before comparing the actual checkout and subpath.
func (r *Resolver) MatchCheckout(root, key string) string {
	if !filepath.IsAbs(root) {
		return ""
	}
	root = CanonicalPath(root)
	c := r.directory(root)
	repo := r.repositoryKey(c.gitDir)
	rel, ok := strings.CutPrefix(key, repo+":")
	if repo == "" || !ok {
		return ""
	}
	local, err := filepath.Localize(rel)
	if err != nil || !filepath.IsLocal(local) {
		return ""
	}
	dir := CanonicalPath(filepath.Join(c.root, local))
	within, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(within) || r.CheckoutKey(dir) != key {
		return ""
	}
	return dir
}

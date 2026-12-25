//go:build !windows

package workspace

// SameProjectRoot compares project paths without changing their case.
func SameProjectRoot(a, b string) bool { return a == b }

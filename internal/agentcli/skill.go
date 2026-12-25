package agentcli

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed reignhub/SKILL.md
var skill string

func skillContent() ([]byte, error) {
	exe, err := os.Executable()
	if err != nil || strings.ContainsAny(exe, "\r\n`") {
		return nil, os.ErrInvalid
	}
	return []byte(strings.ReplaceAll(skill, "{{executable}}", exe)), nil
}

func managed(content []byte) []byte {
	return append(content, []byte(fmt.Sprintf("\n<!-- ReignHub managed %x -->\n", sha256.Sum256(content)))...)
}

// SyncSkills exposes a single rendered Skill through per-Agent directory links.
func SyncSkills(enable bool) error {
	_, err := syncSkills(enable)
	return err
}

func syncSkills(enable bool) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", os.ErrInvalid
	}
	var content []byte
	if enable {
		content, err = skillContent()
		if err != nil {
			return "", err
		}
		content = managed(content)
	}
	return reconcileSkills(home, content)
}

func reconcileSkills(home string, content []byte) (string, error) {
	enable := content != nil
	source := filepath.Join(home, ".reignhub", "skills", "reignhub")
	path := filepath.Join(source, "SKILL.md")
	if enable {
		if err := syncSource(home, content); err != nil {
			return "", err
		}
	}
	var result error
	for _, base := range []string{".agents", ".claude"} {
		result = errors.Join(result, syncSkillLink(home, base, source, enable))
	}
	// Remove links first. Never leave a live entry pointing at a deleted source.
	if !enable && result == nil {
		result = syncSource(home, nil)
	}
	return path, result
}

// Each parent must be an ordinary directory. Never follow a redirect through
// a user's skills root when installing or removing an entry.
func skillDir(home string, create bool, parts ...string) (string, error) {
	dir := home
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		if create {
			if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", os.ErrPermission
		}
	}
	return dir, nil
}

func syncSkillLink(home, base, source string, enable bool) error {
	dir, err := skillDir(home, enable, base, "skills")
	if !enable && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	link := filepath.Join(dir, "reignhub")
	info, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		if !enable {
			return nil
		}
		return linkSkillDir(source, link)
	}
	if err != nil {
		return err
	}
	// Go may report a Windows junction as ModeIrregular. Readlink
	// identifies both kinds without traversing the destination.
	if !info.IsDir() && !info.Mode().IsRegular() {
		target, err := os.Readlink(link)
		if err != nil {
			return err
		}
		if target == source {
			if enable {
				return nil
			}
			return os.Remove(link)
		}
	}
	if enable {
		return os.ErrExist
	}
	return nil
}

// Only replace or delete a file whose management stamp still matches its body.
func syncSource(home string, content []byte) error {
	dir, err := skillDir(home, content != nil, ".reignhub", "skills", "reignhub")
	if content == nil && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "SKILL.md")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if content == nil {
			return nil
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(content)
		if err = errors.Join(err, f.Close()); err != nil {
			_ = os.Remove(path)
		}
		return err
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return os.ErrPermission
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if content != nil && bytes.Equal(content, old) {
		return nil
	}
	pos := bytes.LastIndex(old, []byte("\n<!-- ReignHub managed "))
	if pos < 0 || !bytes.Equal(old, managed(bytes.Clone(old[:pos]))) {
		if content == nil {
			return nil
		}
		return os.ErrExist
	}
	if content == nil {
		if err := os.Remove(path); err != nil {
			return err
		}
		_ = os.Remove(dir) // only if empty
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".skill-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(content)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// InstalledSkill returns the canonical path that Codex indexes, including
// when its discovery directory links to the shared ReignHub directory.
func InstalledSkill() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir, err := skillDir(home, false, ".reignhub", "skills", "reignhub")
	if err != nil {
		return ""
	}
	path := filepath.Join(dir, "SKILL.md")
	content, err := skillContent()
	if err != nil {
		return ""
	}
	want := managed(content)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
		return ""
	}
	if installed, err := os.ReadFile(path); err != nil || !bytes.Equal(installed, want) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	return resolved
}

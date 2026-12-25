package swarm

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// OwnerKey identifies the same host across independent pairings. It is
// only a lookup key. The parent must have its own authenticated connection.
func OwnerKey(service, public string) string {
	service = strings.TrimRight(service, "/")
	if service == "" || public == "" {
		return ""
	}
	key := sha256.Sum256([]byte(service + "\x00" + public))
	return hex.EncodeToString(key[:])
}

// A foreign selection appends the owner's key to the pinned revision.
// Local profile CRUD accepts only the unqualified ID and revision.
func SplitRoute(ref string) (local, owner string, ok bool) {
	if ValidRef(ref) {
		return ref, "", true
	}
	if len(ref) != 130 || ref[65] != '.' || !ValidRef(ref[:65]) {
		return "", "", false
	}
	key := ref[66:]
	if _, err := hex.DecodeString(key); err != nil || strings.ToLower(key) != key {
		return "", "", false
	}
	return ref[:65], key, true
}

func ValidRoute(ref string) bool { _, _, ok := SplitRoute(ref); return ok }

func (p Profile) Prompt(text string) string {
	if p.Role == "" {
		return text
	}
	return "Role\n" + p.Role + "\n\nTask\n" + text
}

// Package attachmentcache defines the shared controller retention policy.
package attachmentcache

import (
	"strings"
	"time"
)

const (
	CheckpointPrefix = "partial-download/v1/"
	CheckpointIdle   = 24 * time.Hour
	PreviewIdle      = 7 * 24 * time.Hour
	SweepInterval    = time.Hour
)

func Retention(key string) time.Duration {
	if strings.HasPrefix(key, CheckpointPrefix) {
		return CheckpointIdle
	}
	return PreviewIdle
}

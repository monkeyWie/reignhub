package provider

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
)

// UsageReader reads the executor's own subscription, never the controller's login.
type UsageReader interface {
	Usage(context.Context, UsageRequest) (Usage, error)
}

type Usage struct {
	ModelProvider string        `json:"modelProvider,omitempty"` // For model IDs scoped to one subscription provider.
	Changed       bool          `json:"changed,omitempty"`
	NeedsRead     bool          `json:"needsRead,omitempty"`
	Cooldown      bool          `json:"cooldown,omitempty"`
	Issue         string        `json:"issue,omitempty"`
	RetryAt       int64         `json:"retryAt,omitempty"`
	AccountKey    string        `json:"accountKey,omitempty"`
	Account       string        `json:"account,omitempty"`
	Plan          string        `json:"plan,omitempty"`
	Windows       []UsageWindow `json:"windows,omitempty"`
	ObservedAt    int64         `json:"observedAt"` // Unix milliseconds
}

type UsageWindow struct {
	Secondary   bool    `json:"-"`
	Bucket      string  `json:"-"`
	Shared      bool    `json:"shared,omitempty"`
	Model       string  `json:"model,omitempty"`
	Name        string  `json:"name,omitempty"`
	Monthly     bool    `json:"monthly,omitempty"`
	Minutes     int64   `json:"minutes"`
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    int64   `json:"resetsAt,omitempty"` // Unix seconds
}

// Keep raw vendor IDs and email addresses on the execution host. Workspace
// accounts can share a billing identity across different members.
func UsageIdentity(vendor, id, email, workspace string) Usage {
	var u Usage
	email = strings.ToLower(strings.TrimSpace(email))
	if local, domain, ok := strings.Cut(email, "@"); ok && local != "" && domain != "" {
		u.Account = string([]rune(local)[0]) + "•••@" + domain
	} else {
		email = ""
	}
	if id != "" || email != "" {
		if id != "" {
			workspace = ""
		}
		u.AccountKey = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{vendor, id, email, workspace}, "\x00"))))
	}
	return u
}

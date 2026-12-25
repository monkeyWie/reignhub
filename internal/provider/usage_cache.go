package provider

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	UsageTTL         = 5 * time.Minute
	UsageCooldown    = 30 * time.Second
	UsageLimited     = "rateLimited"
	UsageDenied      = "denied"
	UsageFailed      = "unavailable"
	UsageUnsupported = "unsupported"
)

// UsageRequest separates account discovery from a quota read. Fresh on the
// outer RPC only controls offline controller storage.
type UsageRequest struct {
	CachedOnly bool `json:"cachedOnly,omitempty"`
	Identify   bool `json:"identify,omitempty"`
	Manual     bool `json:"manual,omitempty"`
	ForSend    bool `json:"forSend,omitempty"`
}

// UsageCache lives on the execution host, shared by all connected controllers.
// No timers or background refresh loops. An active reader owns the operation.
type UsageCache struct {
	mu                       sync.Mutex
	busy                     chan struct{}
	measuring                bool
	sendRead                 bool
	value                    Usage
	last, identified, pushed time.Time
	dirty                    bool
	failures                 int
	epoch, revision          uint64
}

func (c *UsageCache) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Invalidate on sign-out or a changed executor. A late reply must be discarded.
func (c *UsageCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	c.revision++
	c.value = Usage{}
	c.last, c.identified, c.pushed = time.Time{}, time.Time{}, time.Time{}
	c.failures = 0
	c.dirty = false
	c.sendRead = false
}

// Changed marks a completed turn for rechecking on demand. A push can
// update an existing snapshot without spending a quota request.
func (c *UsageCache) Changed(update func(Usage) Usage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sendRead = false
	if update != nil && c.value.ObservedAt != 0 {
		c.value = update(c.value)
		c.pushed = time.Now()
		c.dirty = false
	} else if time.Since(c.pushed) >= UsageCooldown {
		c.dirty = true
	}
	c.revision++
}

func (c *UsageCache) Read(ctx context.Context, r UsageRequest, read func(context.Context, bool) (Usage, error)) (Usage, error) {
	// A session indicator only needs the last observation. Never join an
	// in-flight lookup, initiate discovery, or touch refresh/backoff clocks.
	if r.CachedOnly {
		if err := ctx.Err(); err != nil {
			return Usage{}, err
		}
		if !c.mu.TryLock() {
			return Usage{}, nil
		}
		defer c.mu.Unlock()
		u := c.value
		u.Windows = slices.Clone(u.Windows)
		return u, nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return Usage{}, err
		}
		c.mu.Lock()
		if wait := c.busy; wait != nil {
			// A concurrent quota read satisfies this send. An identity-only
			// lookup cannot tell us whether there is room for the next turn.
			if c.measuring {
				r.ForSend = false
			}
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return Usage{}, ctx.Err()
			case <-wait:
				continue
			}
		}
		now := time.Now()
		if u, ok := c.cached(now, r); ok {
			c.mu.Unlock()
			return u, nil
		}
		c.busy = make(chan struct{})
		c.measuring = !r.Identify
		epoch, revision := c.epoch, c.revision
		c.mu.Unlock()

		u, err := read(ctx, r.Identify)
		c.mu.Lock()
		close(c.busy)
		c.busy = nil
		defer c.mu.Unlock()
		if epoch != c.epoch {
			return Usage{}, ErrUnavailable
		}
		now = time.Now()
		var failure *UsageError
		if errors.Is(ctx.Err(), context.Canceled) && err != nil && !errors.As(err, &failure) {
			// An interrupted request may already have reached the vendor.
			if !r.Identify {
				c.last, c.dirty = now, true
				if c.value.Issue == "" {
					c.value.Issue = UsageFailed
				}
			}
			return Usage{}, ctx.Err()
		}
		if err != nil {
			if u.AccountKey != "" && u.AccountKey != c.value.AccountKey {
				c.value = u
			}
			c.last = now
			c.failures++
			c.value.Issue = UsageFailed
			c.value.RetryAt = now.Add(UsageCooldown).UnixMilli()
			if errors.As(err, &failure) {
				c.value.Issue = failure.Reason
				if failure.Reason == UsageLimited {
					delay := failure.After
					if delay <= 0 {
						delay = time.Minute << min(c.failures-1, 5)
					}
					c.value.RetryAt = now.Add(max(UsageCooldown, delay)).UnixMilli()
				}
			}
			if c.value.Issue == UsageDenied || (c.value.Issue == UsageUnsupported && u.AccountKey == "") {
				// Do not share past meters with a new controller if the CLI
				// cannot verify the login or the account was denied access.
				c.value = Usage{AccountKey: c.value.AccountKey, Account: u.Account, Issue: c.value.Issue, RetryAt: c.value.RetryAt}
			}
			return c.value, nil
		}
		c.identified = now
		if r.Identify {
			if c.value.AccountKey != u.AccountKey {
				c.value, c.last, c.failures = u, time.Time{}, 0
			}
			return c.discovery(), nil
		}
		c.last = now
		c.failures = 0
		c.sendRead = r.ForSend && c.revision == revision
		if c.revision != revision && !c.dirty && c.value.AccountKey == u.AccountKey && c.value.ObservedAt != 0 {
			// A push arrived while this read was pending.
			c.value.Issue, c.value.RetryAt = "", 0
			return c.value, nil
		}
		c.dirty = c.revision != revision
		c.value = u
		return u, nil
	}
}

func (c *UsageCache) discovery() Usage {
	u := c.value
	return Usage{AccountKey: u.AccountKey, Account: u.Account, NeedsRead: true, ObservedAt: u.ObservedAt, Changed: c.dirty}
}

func (c *UsageCache) cached(now time.Time, r UsageRequest) (Usage, bool) {
	u := c.value
	if now.UnixMilli() < u.RetryAt || (!r.Manual && (u.Issue == UsageDenied || u.Issue == UsageUnsupported)) {
		return u, true
	}
	age := now.Sub(c.last)
	// Never authorize a new send using the success cache. Preserve vendor
	// backoff and avoid repeating an interrupted request immediately.
	if r.ForSend && !r.Identify && (u.Issue == "" || age >= UsageCooldown) {
		// Fold a burst of clicks into the same check. A reset between
		// clicks or an intervening turn invalidates that observation.
		if c.sendRead && age < time.Second && !c.dirty {
			for _, w := range u.Windows {
				if w.ResetsAt > 0 && w.ResetsAt <= now.Unix() {
					return Usage{}, false
				}
			}
			return u, true
		}
		return Usage{}, false
	}
	if age < UsageCooldown || (!r.Manual && !c.dirty && age < UsageTTL && u.Issue != UsageLimited) {
		if r.Manual {
			u.Cooldown = true
		}
		return u, true
	}
	ttl := UsageTTL
	if r.Manual || c.dirty {
		ttl = UsageCooldown
	}
	if r.Identify && now.Sub(c.identified) < ttl && u.Issue == "" {
		return c.discovery(), true
	}
	return Usage{}, false
}

type UsageError struct {
	Reason string
	After  time.Duration
}

func (e *UsageError) Error() string { return e.Reason }

var retryDelay = regexp.MustCompile(`(?i)retry[-_ ]?(?:after|delay)(ms)?["\s:=]+([0-9]{1,9})(ms|s)?`)
var retryDate = regexp.MustCompile(`(?i)retry-after:\s*([^\r\n]+? GMT)`)
var usageForbidden = regexp.MustCompile(`(?i)\b403\b|permission.denied|forbidden|service (?:has been |is )?disabled|account (?:has been |is )?suspended|violation of terms of service`)
var usageThrottled = regexp.MustCompile(`(?i)\b429\b|resource.exhausted|too many requests|rate.limit`)

// UsageFailure classifies bounded vendor output locally. Never return it to a
// controller or copy it into logs, even for unsupported command versions.
func UsageFailure(detail string) error {
	if usageForbidden.MatchString(detail) {
		return &UsageError{Reason: UsageDenied}
	}
	if usageThrottled.MatchString(detail) {
		e := &UsageError{Reason: UsageLimited}
		if match := retryDelay.FindStringSubmatch(detail); len(match) > 1 {
			n, _ := strconv.ParseInt(match[2], 10, 64)
			e.After = time.Duration(n) * time.Second
			if match[1] != "" || strings.EqualFold(match[3], "ms") {
				e.After = time.Duration(n) * time.Millisecond
			}
		} else if match := retryDate.FindStringSubmatch(detail); len(match) > 1 {
			if at, err := http.ParseTime(match[1]); err == nil {
				e.After = time.Until(at)
			}
		}
		return e
	}
	return ErrUnavailable
}

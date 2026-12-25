package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// Only the unmodified ACP entry point is a known Antigravity CLI. Never
// reinterpret an arbitrary custom wrapper's arguments as discovery or usage commands.
func (p *Provider) standardAgyCLI() bool {
	name := strings.ToLower(filepath.Base(p.def.Command))
	return p.id == "antigravity" && p.def.Protocol == "acp" && (name == "agy" || name == "agy.exe") && slices.Equal(p.def.Args, []string{"acp"})
}

type usageOutput struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (w *usageOutput) Write(b []byte) (int, error) {
	n := min(len(b), w.max-w.buf.Len())
	if n < len(b) {
		w.overflow = true
	}
	w.buf.Write(b[:n])
	return len(b), nil
}

// The CLI owns sign-in, credentials and the network transport. Never forward
// raw subprocess output or use a prompt to obtain quota.
func (p *Provider) agyCommand(ctx context.Context, args ...string) ([]byte, error) {
	return p.runAgy(ctx, "", args...)
}

func (p *Provider) runAgy(ctx context.Context, cwd string, args ...string) ([]byte, error) {
	def := p.def
	def.Args = nil
	cmd, err := agentCommand(ctx, def, args, cwd)
	if err != nil {
		return nil, provider.ErrUnavailable
	}
	out, diag := usageOutput{max: 256 << 10}, usageOutput{max: 16 << 10}
	cmd.Stdout, cmd.Stderr = &out, &diag
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if out.overflow {
		return nil, provider.ErrUnavailable
	}
	if err != nil {
		detail := diag.buf.String() + " " + out.buf.String()
		if failure := provider.UsageFailure(detail); failure != provider.ErrUnavailable {
			return nil, failure
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && args[0] == "login" {
			return nil, &provider.UsageError{Reason: provider.UsageUnsupported}
		}
		return nil, provider.ErrUnavailable
	}
	// Both top-level and subcommand help can be printed on stderr.
	if len(args) > 0 && args[len(args)-1] == "--help" {
		if diag.overflow {
			return nil, provider.ErrUnavailable
		}
		return bytes.Join([][]byte{out.buf.Bytes(), diag.buf.Bytes()}, []byte("\n")), nil
	}
	return out.buf.Bytes(), nil
}

var agyVersion = regexp.MustCompile(`\b[vV]?(\d+\.\d+\.\d+)\b`)
var agyIdentity = regexp.MustCompile(`(?im)^\s*(?:signed|logged) in as ([^\s@]+@[^\s@()]+)`)

func (p *Provider) agyIdentity(ctx context.Context) (provider.Usage, error) {
	status, err := p.agyCommand(ctx, "login", "--status")
	if err != nil {
		return provider.Usage{}, err
	}
	if m := agyIdentity.FindSubmatch(status); m != nil {
		return provider.UsageIdentity("antigravity", "", strings.TrimSuffix(string(m[1]), "."), ""), nil
	}
	return provider.Usage{}, nil
}

// The usage gate serializes access. A follow-up read can consume the
// preflight from discovery once, and still checks the login after the read.
type agyLookup struct {
	account provider.Usage
	at      time.Time
}

func (p *Provider) agyAccount(ctx context.Context) (provider.Usage, error) {
	// Check the installed version before passing a subcommand to an older CLI.
	version, err := p.agyCommand(ctx, "--version")
	if err != nil {
		return provider.Usage{}, err
	}
	var major, minor, patch int
	match := agyVersion.FindSubmatch(version)
	if match == nil {
		return provider.Usage{}, provider.ErrUnavailable
	}
	_, err = fmt.Sscanf(string(match[1]), "%d.%d.%d", &major, &minor, &patch)
	if err != nil || major < 1 || major == 1 && (minor < 5 || minor == 5 && patch < 22) {
		return provider.Usage{}, &provider.UsageError{Reason: provider.UsageUnsupported}
	}
	if major > 1 || minor > 5 || patch >= 28 {
		return p.agyIdentity(ctx)
	}
	return provider.Usage{}, nil
}

func (p *Provider) readAntigravityUsage(ctx context.Context, identify bool) (provider.Usage, error) {
	preflight := p.agyLookup
	p.agyLookup = agyLookup{}
	u := preflight.account
	if identify || time.Since(preflight.at) >= provider.UsageCooldown {
		var err error
		u, err = p.agyAccount(ctx)
		if err != nil {
			return u, err
		}
		if identify {
			p.agyLookup = agyLookup{account: u, at: time.Now()}
			return u, nil
		}
	}
	raw, err := p.agyCommand(ctx, "usage", "--json")
	if err != nil {
		return u, err
	}
	snapshot, err := antigravitySnapshot(raw, u)
	if err != nil {
		return u, err
	}
	if u.AccountKey != "" {
		current, err := p.agyIdentity(ctx)
		if err != nil {
			return u, err
		}
		if current.AccountKey != u.AccountKey {
			p.usageCache.Invalidate()
			return provider.Usage{}, provider.ErrUnavailable
		}
	}
	return snapshot, nil
}

func antigravitySnapshot(raw []byte, u provider.Usage) (provider.Usage, error) {
	var result struct {
		Status  string
		Command struct {
			Name string
			Data struct {
				Groups []struct {
					Name    string
					Buckets []struct {
						ID, Window string
						Remaining  *float64 `json:"remaining_fraction"`
						Reset      string   `json:"reset_time"`
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Status != "SUCCESS" || result.Command.Name != "usage" {
		return u, provider.UsageFailure(string(raw))
	}
	for _, group := range result.Command.Data.Groups {
		name := strings.TrimSpace(group.Name)
		switch strings.ToLower(name) {
		case "gemini models":
			name = "Gemini"
		case "claude and gpt models", "claude and gpt":
			name = "Claude / GPT"
		}
		var windows []provider.UsageWindow
		for _, b := range group.Buckets {
			if b.Remaining == nil || *b.Remaining < 0 || *b.Remaining > 1 {
				continue
			}
			w := provider.UsageWindow{Name: name, UsedPercent: 100 * (1 - *b.Remaining)}
			if name == "" {
				switch {
				case strings.HasPrefix(b.ID, "gemini-"):
					w.Name = "Gemini"
				case strings.HasPrefix(b.ID, "3p-"):
					w.Name = "Claude / GPT"
				default:
					// A missing group is not evidence of a shared quota.
					continue
				}
			}
			switch b.Window {
			case "5h":
				w.Minutes = 300
			case "weekly":
				w.Minutes = 10080
			default:
				continue
			}
			if reset, err := time.Parse(time.RFC3339, b.Reset); err == nil && reset.Unix() > 0 {
				w.ResetsAt = reset.Unix()
			}
			windows = append(windows, w)
		}
		slices.SortStableFunc(windows, func(a, b provider.UsageWindow) int { return int(a.Minutes - b.Minutes) })
		u.Windows = append(u.Windows, windows...)
	}
	if len(u.Windows) == 0 {
		return u, &provider.UsageError{Reason: provider.UsageUnsupported}
	}
	u.ObservedAt = time.Now().UnixMilli()
	return u, nil
}

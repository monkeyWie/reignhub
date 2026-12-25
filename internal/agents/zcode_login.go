package agents

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The URL is held only for the lifetime of the CLI polling that authorization.
type zcodeLoginAttempt struct {
	ready chan struct{}
	url   string
}

var errZCodeAuthorize = errors.New("无法打开 ZCode 授权，请重试")

func (a *zcodeDesktopAuth) authorized() bool {
	ctx := context.Background()
	for _, family := range []string{"zai", "bigmodel"} {
		token, err := a.token.loginToken(ctx, family)
		if err != nil || token == "" {
			continue
		}
		if !zcodeLoginExpired(token) {
			return true
		}
		if family == "zai" {
			login, err := a.token.savedBusiness(ctx, token)
			if err == nil && login.Token != "" {
				return true
			}
		}
	}
	return false
}

// An expiry claim can rule out a stale grant. Opaque tokens are checked by the service.
func zcodeLoginExpired(token string) bool {
	token = strings.TrimSpace(token)
	if len(token) >= 7 && strings.EqualFold(token[:7], "bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	parts := strings.Split(token, ".")
	var claims struct {
		Exp *int64 `json:"exp"`
	}
	return len(parts) == 3 && zcodeJSONSegment(parts[1], &claims) && claims.Exp != nil && *claims.Exp <= time.Now().Unix()
}

// Authorize is reachable only from the local host manager. The CLI polls for
// completion independently of the UI request and expires with the provider.
func (p *Provider) Authorize(ctx context.Context) (string, error) {
	if p.zcodeLogin == nil {
		return "", errors.New("此 Agent 无需授权")
	}
	p.mu.Lock()
	attempt := p.loginAttempt
	if attempt == nil {
		attempt = &zcodeLoginAttempt{ready: make(chan struct{})}
		p.loginAttempt = attempt
		p.loginState = "waiting"
		go p.runLogin(attempt)
	}
	p.mu.Unlock()
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	select {
	case <-attempt.ready:
		if attempt.url != "" {
			return attempt.url, nil
		}
		return "", errZCodeAuthorize
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
		return "", errZCodeAuthorize
	}
}

func (p *Provider) runLogin(attempt *zcodeLoginAttempt) {
	published := false
	outcome := "storageFailed"
	defer func() {
		p.mu.Lock()
		p.usageCache.Invalidate()
		p.loginState = outcome
		p.loginAttempt = nil
		if !published {
			close(attempt.ready)
		}
		p.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(p.life, 5*time.Minute)
	defer cancel()
	store := p.zcodeLogin.store
	priorGrant, _ := p.zcodeLogin.token.loginToken(ctx, "zai")
	dir := filepath.Dir(store.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	if err := prepareZCodeSecret(store); err != nil {
		return
	}
	outcome = "loginFailed"
	def := p.def
	def.Env = maps.Clone(p.def.Env)
	// Isolate the CLI's post-login config patch as well as the credential store.
	def.Env[zcodeDataDirEnv] = dir
	def.Env[zcodePersonalEnv] = filepath.Join(dir, "provider_config.json")
	def.Env["HOME"] = dir
	def.Env["USERPROFILE"] = dir
	def.Args = append([]string{}, def.Args...)
	if len(def.Args) == 0 || def.Args[len(def.Args)-1] != "app-server" {
		return
	}
	def.Args[len(def.Args)-1] = "login"
	cmd, err := agentCommand(ctx, def, []string{"--no-browser"}, dir)
	if err != nil {
		return
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	var diagnostic zcodeStderr
	cmd.Stderr = &diagnostic
	if err = cmd.Start(); err != nil {
		return
	}
	scan := bufio.NewScanner(out)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if published {
			continue
		}
		u, err := url.Parse(line)
		if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
			attempt.url = line
			published = true
			close(attempt.ready)
		}
	}
	if scan.Err() != nil {
		cancel()
	}
	exitErr := cmd.Wait()
	grant, grantErr := p.zcodeLogin.token.loginToken(ctx, "zai")
	// The CLI commits the login before patching its default model. An error in
	// that later step must not discard a newly granted, usable login.
	if exitErr != nil && (grantErr != nil || grant == "" || grant == priorGrant || zcodeLoginExpired(grant)) {
		outcome = zcodeLoginFailureState(diagnostic, ctx.Err())
		return
	}
	if !published {
		return
	}
	p.mu.Lock()
	p.loginState = "saving"
	p.mu.Unlock()
	outcome = "storageFailed"
	if grantErr != nil || grant == "" || zcodeLoginExpired(grant) {
		return
	}
	if _, err := p.zcodeLogin.token.businessLogin(ctx, grant); err != nil {
		var credentialErr *zcodeAuthError
		if !errors.As(err, &credentialErr) {
			outcome = "planFailed"
		}
		return
	}
	outcome = ""
}

// Only a fixed category can leave the host. CLI stderr can contain an OAuth URL.
func zcodeLoginFailureState(stderr []byte, ctxErr error) string {
	tail := bytes.ToLower(stderr)
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded), bytes.Contains(tail, []byte("authorization timed out")), bytes.Contains(tail, []byte("auth_timeout")):
		return "expired"
	case bytes.Contains(tail, []byte("credential")), bytes.Contains(tail, []byte("before login commit")):
		return "storageFailed"
	case bytes.Contains(tail, []byte("project_token_")), bytes.Contains(tail, []byte("coding plan")):
		return "planFailed"
	case bytes.Contains(tail, []byte("fetch failed")), bytes.Contains(tail, []byte("network")), bytes.Contains(tail, []byte("econn")):
		return "networkFailed"
	default:
		return "loginFailed"
	}
}

func prepareZCodeSecret(store *zcodeCredentialStore) error {
	if _, err := os.Stat(store.secretPath()); err == nil {
		_, err = store.key()
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Stat(store.path); !errors.Is(err, os.ErrNotExist) {
		return errZCodeKeyUnavailable
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	data := base64.RawURLEncoding.EncodeToString(secret[:])
	f, err := os.OpenFile(store.secretPath(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

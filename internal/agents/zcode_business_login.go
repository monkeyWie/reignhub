package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The browser grant identifies the login generation. Its expiry does not revoke
// a business token already issued for that generation.
type zcodeBusinessLogin struct {
	Grant   string `json:"grant"`
	Token   string `json:"token"`
	Expires int64  `json:"expires,omitempty"`
}

func (t *zcodeTokenSource) businessPath() string {
	return filepath.Join(filepath.Dir(t.store.path), "zai-business-login.enc")
}

func (t *zcodeTokenSource) savedBusiness(ctx context.Context, grant string) (zcodeBusinessLogin, error) {
	var login zcodeBusinessLogin
	raw, err := os.ReadFile(t.businessPath())
	if errors.Is(err, os.ErrNotExist) {
		return login, nil
	}
	if err != nil {
		return login, errZCodeKeyUnavailable
	}
	plain, err := t.store.cipher(ctx, "decrypt", string(raw))
	if err != nil {
		return login, err
	}
	if json.Unmarshal([]byte(plain), &login) != nil {
		return zcodeBusinessLogin{}, errZCodeValueUnreadable
	}
	if login.Grant != zcodeFingerprint(grant) || (login.Expires > 0 && login.Expires <= time.Now().Unix()) || zcodeLoginExpired(login.Token) {
		return zcodeBusinessLogin{}, nil
	}
	return login, nil
}

func (t *zcodeTokenSource) saveBusiness(ctx context.Context, login zcodeBusinessLogin) error {
	plain, err := json.Marshal(login)
	if err != nil {
		return errZCodeValueUnreadable
	}
	sealed, err := t.store.cipher(ctx, "encrypt", string(plain))
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(t.businessPath()), ".zai-login-*")
	if err != nil {
		return errZCodeKeyUnavailable
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(sealed)
	closeErr := file.Close()
	if err != nil || closeErr != nil || os.Rename(file.Name(), t.businessPath()) != nil {
		return errZCodeKeyUnavailable
	}
	return nil
}

// A successful CLI login and a concurrent first prompt share one exchange.
func (t *zcodeTokenSource) businessLogin(ctx context.Context, grant string) (string, error) {
	select {
	case t.businessGate <- struct{}{}:
		defer func() { <-t.businessGate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	saved, err := t.savedBusiness(ctx, grant)
	if err != nil {
		return "", err
	}
	if saved.Token != "" {
		return saved.Token, nil
	}
	if zcodeLoginExpired(grant) {
		return "", &zcodeTokenError{"project_token_login_expired"}
	}
	body, _ := json.Marshal(map[string]string{"token": grant})
	started := time.Now().Unix()
	raw, _, err := t.data(ctx, "POST", t.origin("zai")+"/api/auth/z/login", "", body)
	if err != nil {
		return "", err
	}
	var result struct {
		Token        string `json:"access_token"`
		Alternate    string `json:"accessToken"`
		TTL          *int64 `json:"expires_in"`
		AlternateTTL *int64 `json:"expiresIn"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return "", &zcodeTokenError{"project_token_invalid_response"}
	}
	token := strings.TrimSpace(result.Token)
	if token == "" {
		token = strings.TrimSpace(result.Alternate)
	}
	if token == "" || zcodeLoginExpired(token) {
		return "", &zcodeTokenError{"project_token_login_required"}
	}
	login := zcodeBusinessLogin{Token: token, Grant: zcodeFingerprint(grant)}
	ttl := result.TTL
	if ttl == nil {
		ttl = result.AlternateTTL
	}
	if ttl != nil {
		login.Expires = started + *ttl
		if login.Expires <= time.Now().Unix() {
			return "", &zcodeTokenError{"project_token_login_required"}
		}
	}
	current, err := t.loginToken(ctx, "zai")
	if err != nil || current != grant {
		return "", &zcodeTokenError{"project_token_scope_invalidated"}
	}
	if err := t.saveBusiness(ctx, login); err != nil {
		return "", err
	}
	return token, nil
}

// A definite business API rejection invalidates only the credential used by
// this request. A late rejection cannot clear a newly authorized login.
func (t *zcodeTokenSource) rejectBusiness(ctx context.Context, grant, rejected string) {
	select {
	case t.businessGate <- struct{}{}:
		defer func() { <-t.businessGate }()
	case <-ctx.Done():
		return
	}
	login, err := t.savedBusiness(ctx, grant)
	if err == nil && login.Token == rejected {
		_ = os.Remove(t.businessPath())
	}
}

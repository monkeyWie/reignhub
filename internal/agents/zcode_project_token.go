package agents

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ZCode Desktop 3.15+ keeps no plan key on disk. Before every account-model
// request it trades the OAuth sign-in for a short-lived project access token
// and hands that to the runtime. The exchange below mirrors that host, as
// zcode-acp-server ports it:
//
//  1. GET  {origin}/api/biz/customer/getCustomerInfo             organizations and projects
//  2. pick the personal default project; team projects are excluded
//  3. GET  {origin}/api/biz/v1/organization/{org}/projects/{project}/api_keys
//  4. POST …/api_keys/{key}/access_tokens                        {clientType, clientVersion}
//
// It stays read-only towards the account: ZCode Desktop creates the key on
// first use and this never does. Locations and tokens live in memory only,
// and every failure is a fixed project_token_* code.
const (
	zcodeAccountKey        = "zcode-api-key"
	zcodeDefaultOrg        = "默认机构"
	zcodeDefaultProject    = "默认项目"
	zcodeTeamProjectType   = "2"
	zcodeTokenResponseMax  = 1 << 20
	zcodeTokenRefreshLead  = 120 * time.Second
	zcodeTokenRequestLimit = 15 * time.Second
	zcodeTokenRetryBackoff = 5 * time.Second

	zcodeLinkedBigModelKey = "oauth:linked_bigmodel"
	zcodeActiveProviderKey = "oauth:active_provider"
	zcodeUserJWTKey        = "zcodejwttoken"
)

var zcodeFamilyOrigins = map[string]string{"zai": "https://api.z.ai", "bigmodel": "https://bigmodel.cn"}

// zcodeTokenError is one of the fixed project_token_* codes. It never names a
// token, an identifier or a response body.
type zcodeTokenError struct{ code string }

func (e *zcodeTokenError) Error() string { return e.code }

type zcodeTokenMaterial struct {
	Token, APIKeyID, AccountScope string
}

type zcodeKeyLocation struct{ organization, project, key string }

type zcodeProjectToken struct {
	token, fingerprint, key string
	expiresAt, refreshAt    time.Time
}

// zcodeTokenSession caches what one sign-in resolved. A different sign-in
// starts a new one, so nothing of the previous account is reused.
type zcodeTokenSession struct {
	login    string
	location zcodeKeyLocation
	resolved bool
	token    *zcodeProjectToken
	flight   *zcodeTokenFlight
}

// zcodeTokenFlight is one exchange in flight; everyone joining it gets its
// own outcome, whichever exchange runs next.
type zcodeTokenFlight struct {
	done     chan struct{}
	material zcodeTokenMaterial
	err      error
}

type zcodeTokenSource struct {
	store         *zcodeCredentialStore
	client        *http.Client
	origin        func(family string) string
	clientVersion func() string
	timeout       time.Duration // zero means zcodeTokenRequestLimit

	mu           sync.Mutex
	businessGate chan struct{}
	sessions     map[string]*zcodeTokenSession
}

func newZCodeTokenSource(store *zcodeCredentialStore) *zcodeTokenSource {
	return &zcodeTokenSource{
		store: store,
		// The sign-in is only ever sent to the plan's own origin; a redirect
		// must not carry it elsewhere.
		client:        &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		origin:        func(family string) string { return zcodeFamilyOrigins[family] },
		clientVersion: func() string { return "0.0.0" },
		businessGate:  make(chan struct{}, 1),
		sessions:      map[string]*zcodeTokenSession{},
	}
}

// loginToken is the Coding Plan sign-in for a family: a direct login, or for
// bigmodel the plan linked to the signed-in account. Desktop 4.0's regional
// sign-in stores no bigmodel token of its own.
func (t *zcodeTokenSource) loginToken(ctx context.Context, family string) (string, error) {
	direct, err := t.store.secret(ctx, "oauth:"+family+":access_token")
	if err != nil {
		return "", err
	}
	direct = strings.TrimSpace(direct)
	if len(direct) > 7 && strings.EqualFold(direct[:7], "bearer ") {
		direct = strings.TrimSpace(direct[7:])
	}
	if family != "bigmodel" {
		return direct, nil
	}
	linked, err := t.linkedBigModelToken(ctx)
	if err != nil || linked != "" {
		return linked, err
	}
	return direct, nil
}

// linkedBigModelToken honors the linked plan only while it belongs to the
// signed-in account, as the desktop binds the link to that account's ID.
func (t *zcodeTokenSource) linkedBigModelToken(ctx context.Context) (string, error) {
	raw, err := t.store.secret(ctx, zcodeLinkedBigModelKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return "", err
	}
	var link struct {
		UserID      json.RawMessage `json:"userId"`
		AccessToken json.RawMessage `json:"accessToken"`
	}
	if json.Unmarshal([]byte(raw), &link) != nil {
		return "", nil
	}
	userID, accessToken := zcodeJSONString(link.UserID), zcodeJSONString(link.AccessToken)
	active, err := t.store.secret(ctx, zcodeActiveProviderKey)
	if err != nil {
		return "", err
	}
	active = strings.TrimSpace(active)
	if userID == "" || active == "" {
		return "", nil
	}
	profile, err := t.store.secret(ctx, "oauth:"+active+":user_info")
	if err != nil {
		return "", err
	}
	var info map[string]json.RawMessage
	if json.Unmarshal([]byte(profile), &info) != nil {
		return "", nil
	}
	account := zcodeJSONString(info["id"])
	if account == "" && (active == "zai" || active == "zai_cn") {
		account = zcodeJSONString(info["user_id"])
	}
	if account != userID {
		return "", nil
	}
	return accessToken, nil
}

// zcodeJSONString reads a JSON string, trimmed; anything else is absent.
func zcodeJSONString(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

// accountScope identifies the sign-in a token was issued for, the way the
// desktop host does: a hash over the family, the plan and the current login.
func (t *zcodeTokenSource) accountScope(ctx context.Context, family, login string) (string, error) {
	jwt, err := t.store.secret(ctx, zcodeUserJWTKey)
	if err != nil {
		return "", err
	}
	jwt = strings.TrimSpace(jwt)
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	var signJWT any
	if jwt != "" {
		signJWT = jwt
	}
	if err = encoder.Encode([]any{family, zcodePlanIndividual, nil, login, signJWT}); err != nil {
		return "", err
	}
	sum := sha256.Sum256(bytes.TrimRight(body.Bytes(), "\n"))
	return hex.EncodeToString(sum[:]), nil
}

func zcodeFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// resolve returns a project access token for a family's Coding Plan. The
// token is cached until shortly before it expires and exchanged once at a
// time. After a model 401 the runtime sends back the rejected token's
// fingerprint together with the scope of the answer that served it; a scope
// that no longer matches the sign-in is refused instead of re-serving.
func (t *zcodeTokenSource) resolve(ctx context.Context, family, rejected string, expectedScope *string) (zcodeTokenMaterial, error) {
	if err := ctx.Err(); err != nil {
		return zcodeTokenMaterial{}, err
	}
	login, err := t.loginToken(ctx, family)
	if err != nil {
		return zcodeTokenMaterial{}, err
	}
	if login == "" {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_login_required"}
	}
	if family != "zai" && zcodeLoginExpired(login) {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_login_expired"}
	}
	scope, err := t.accountScope(ctx, family, login)
	if err != nil {
		return zcodeTokenMaterial{}, err
	}
	if (rejected != "" && expectedScope == nil) || (expectedScope != nil && *expectedScope != scope) {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_scope_invalidated"}
	}
	loginFingerprint := zcodeFingerprint(login)
	t.mu.Lock()
	session := t.sessions[family]
	if session == nil || session.login != loginFingerprint {
		session = &zcodeTokenSession{login: loginFingerprint}
		t.sessions[family] = session
	}
	if session.token != nil && rejected != "" && session.token.fingerprint == rejected {
		session.token = nil
	}
	cached := session.token
	if cached != nil && time.Now().Before(cached.refreshAt) {
		t.mu.Unlock()
		return zcodeTokenMaterial{Token: cached.token, APIKeyID: cached.key, AccountScope: scope}, nil
	}
	t.mu.Unlock()

	material, err := t.exchange(ctx, family, login, session)
	if err != nil {
		return zcodeTokenMaterial{}, err
	}
	// The sign-in may have changed while the exchange was in flight: never
	// hand out a token under a scope it was not issued for.
	if latest, err := t.loginToken(ctx, family); err != nil || latest != login {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_scope_invalidated"}
	}
	material.AccountScope = scope
	return material, nil
}

// exchange issues a token for the session, once at a time. Callers that join
// an exchange in flight wait for its outcome.
func (t *zcodeTokenSource) exchange(ctx context.Context, family, login string, session *zcodeTokenSession) (zcodeTokenMaterial, error) {
	t.mu.Lock()
	if session.flight == nil {
		flight := &zcodeTokenFlight{done: make(chan struct{})}
		session.flight = flight
		t.mu.Unlock()
		flight.material, flight.err = t.issue(ctx, family, login, session)
		t.mu.Lock()
		session.flight = nil
		t.mu.Unlock()
		close(flight.done)
		return flight.material, flight.err
	}
	flight := session.flight
	t.mu.Unlock()
	select {
	case <-flight.done:
	case <-ctx.Done():
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_timeout"}
	}
	return flight.material, flight.err
}

func (t *zcodeTokenSource) issue(ctx context.Context, family, login string, session *zcodeTokenSession) (zcodeTokenMaterial, error) {
	if family != "zai" {
		return t.issueProject(ctx, family, login, session)
	}
	business, err := t.businessLogin(ctx, login)
	if err != nil {
		return t.keepValid(session, err)
	}
	material, err := t.issueProject(ctx, family, business, session)
	var failure *zcodeTokenError
	if errors.As(err, &failure) && failure.code == "project_token_http_401" {
		t.rejectBusiness(ctx, login, business)
		if zcodeLoginExpired(login) {
			return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_login_expired"}
		}
	}
	return material, err
}

func (t *zcodeTokenSource) issueProject(ctx context.Context, family, login string, session *zcodeTokenSession) (zcodeTokenMaterial, error) {
	t.mu.Lock()
	location, resolved := session.location, session.resolved
	t.mu.Unlock()
	if !resolved {
		found, err := t.locate(ctx, family, login)
		if err != nil {
			return t.keepValid(session, err)
		}
		location = found
		t.mu.Lock()
		session.location, session.resolved = found, true
		t.mu.Unlock()
	}
	origin := t.origin(family)
	if origin == "" {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_plan_unsupported"}
	}
	body, _ := json.Marshal(map[string]string{"clientType": "zcode", "clientVersion": t.clientVersion()})
	started := time.Now()
	raw, notFound, err := t.data(ctx, http.MethodPost, zcodeKeyListURL(origin, location.organization, location.project)+"/"+zcodePathSegment(location.key)+"/access_tokens", "Bearer "+login, body)
	if err != nil {
		return t.keepValid(session, err)
	}
	if notFound {
		// The key was deleted or moved since the location was resolved.
		t.mu.Lock()
		session.resolved = false
		t.mu.Unlock()
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_key_missing"}
	}
	var issued struct {
		AccessToken string  `json:"accessToken"`
		TokenType   string  `json:"tokenType"`
		ExpiresIn   float64 `json:"expiresIn"`
		ExpiresAt   float64 `json:"expiresAt"`
		Enable      *bool   `json:"enable"`
	}
	if json.Unmarshal(raw, &issued) != nil {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_invalid_response"}
	}
	if issued.Enable != nil && !*issued.Enable {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_disabled"}
	}
	expiresAt := time.UnixMilli(int64(issued.ExpiresAt * 1000))
	if limit := started.Add(time.Duration(issued.ExpiresIn * float64(time.Second))); limit.Before(expiresAt) {
		expiresAt = limit
	}
	if strings.TrimSpace(issued.AccessToken) == "" || issued.TokenType != "Bearer" || issued.ExpiresIn <= 0 || issued.ExpiresAt <= 0 || !expiresAt.After(time.Now()) {
		return zcodeTokenMaterial{}, &zcodeTokenError{"project_token_invalid_response"}
	}
	token := strings.TrimSpace(issued.AccessToken)
	stored := &zcodeProjectToken{
		token: token, fingerprint: zcodeFingerprint(token), key: location.key,
		expiresAt: expiresAt, refreshAt: expiresAt.Add(-zcodeTokenRefreshLead),
	}
	if stored.refreshAt.Before(started) {
		stored.refreshAt = started
	}
	t.mu.Lock()
	session.token = stored
	t.mu.Unlock()
	return zcodeTokenMaterial{Token: token, APIKeyID: location.key}, nil
}

// keepValid applies the desktop's parity rule: when refreshing fails on a
// transient error and the previous token is still valid, keep serving it and
// retry shortly instead of failing every model request.
func (t *zcodeTokenSource) keepValid(session *zcodeTokenSession, err error) (zcodeTokenMaterial, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	still := session.token
	if zcodeTransient(err) && still != nil && time.Now().Before(still.expiresAt) {
		still.refreshAt = minTime(time.Now().Add(zcodeTokenRetryBackoff), still.expiresAt)
		return zcodeTokenMaterial{Token: still.token, APIKeyID: still.key}, nil
	}
	session.token = nil
	return zcodeTokenMaterial{}, err
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// zcodeTransient reports a failure worth retrying while a token is still valid.
func zcodeTransient(err error) bool {
	var failure *zcodeTokenError
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.code {
	case "project_token_timeout", "project_token_network_error", "project_token_http_429":
		return true
	}
	return strings.HasPrefix(failure.code, "project_token_http_5")
}

// locate finds the account's personal default project and the key ZCode
// Desktop provisioned there for this client.
func (t *zcodeTokenSource) locate(ctx context.Context, family, login string) (zcodeKeyLocation, error) {
	origin := t.origin(family)
	if origin == "" {
		return zcodeKeyLocation{}, &zcodeTokenError{"project_token_plan_unsupported"}
	}
	raw, _, err := t.data(ctx, http.MethodGet, origin+"/api/biz/customer/getCustomerInfo", login, nil)
	if err != nil {
		return zcodeKeyLocation{}, err
	}
	var customer struct {
		Organizations []struct {
			OrganizationID   string `json:"organizationId"`
			OrganizationName string `json:"organizationName"`
			Projects         []struct {
				ProjectID   string `json:"projectId"`
				ProjectName string `json:"projectName"`
				ProjectType any    `json:"projectType"`
			} `json:"projects"`
		} `json:"organizations"`
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(raw, &customer) != nil {
		return zcodeKeyLocation{}, &zcodeTokenError{"project_token_invalid_response"}
	}
	type project struct{ id, name string }
	type organization struct {
		id, name string
		projects []project
	}
	var personal []organization
	for _, org := range customer.Organizations {
		entry := organization{id: strings.TrimSpace(org.OrganizationID), name: strings.TrimSpace(org.OrganizationName)}
		if entry.id == "" {
			continue
		}
		for _, p := range org.Projects {
			// Team projects are never the personal plan's home.
			if strings.TrimSpace(fmt.Sprint(p.ProjectType)) == zcodeTeamProjectType || strings.TrimSpace(p.ProjectID) == "" {
				continue
			}
			entry.projects = append(entry.projects, project{strings.TrimSpace(p.ProjectID), strings.TrimSpace(p.ProjectName)})
		}
		if len(entry.projects) > 0 {
			personal = append(personal, entry)
		}
	}
	var chosen *organization
	for i := range personal {
		if strings.Contains(personal[i].name, zcodeDefaultOrg) {
			chosen = &personal[i]
			break
		}
	}
	if chosen == nil && len(personal) > 0 {
		chosen = &personal[0]
	}
	if chosen == nil {
		return zcodeKeyLocation{}, &zcodeTokenError{"project_token_project_unavailable"}
	}
	home := chosen.projects[0]
	for _, p := range chosen.projects {
		if strings.Contains(p.name, zcodeDefaultProject) {
			home = p
			break
		}
	}
	// The desktop sends the zai key list with a Bearer prefix and bigmodel's bare.
	authorization := login
	if family == "zai" {
		authorization = "Bearer " + login
	}
	raw, _, err = t.data(ctx, http.MethodGet, zcodeKeyListURL(origin, chosen.id, home.id), authorization, nil)
	if err != nil {
		return zcodeKeyLocation{}, err
	}
	var keys []struct {
		Name   string `json:"name"`
		APIKey string `json:"apiKey"`
	}
	if json.Unmarshal(raw, &keys) != nil || keys == nil {
		return zcodeKeyLocation{}, &zcodeTokenError{"project_token_invalid_response"}
	}
	for _, key := range keys {
		if key.Name != zcodeAccountKey {
			continue
		}
		id := strings.TrimSpace(key.APIKey)
		if id == "" {
			return zcodeKeyLocation{}, &zcodeTokenError{"project_token_invalid_response"}
		}
		return zcodeKeyLocation{organization: chosen.id, project: home.id, key: id}, nil
	}
	// Never create the key: the desktop does on first use.
	return zcodeKeyLocation{}, &zcodeTokenError{"project_token_key_missing"}
}

// data performs one request against the business API and returns the data of
// its {code, data} envelope. notFound reports an HTTP 404 response.
func (t *zcodeTokenSource) data(ctx context.Context, method, endpoint, authorization string, body []byte) (raw json.RawMessage, notFound bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(t.timeout, zcodeTokenRequestLimit))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, &zcodeTokenError{"project_token_request_failed"}
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := t.client.Do(req)
	if err != nil {
		code := "project_token_network_error"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = "project_token_timeout"
		}
		return nil, false, &zcodeTokenError{code}
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, true, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, false, &zcodeTokenError{fmt.Sprintf("project_token_http_%d", res.StatusCode)}
	}
	limited := io.LimitReader(res.Body, zcodeTokenResponseMax+1)
	payload, err := io.ReadAll(limited)
	if err != nil || len(payload) > zcodeTokenResponseMax {
		return nil, false, &zcodeTokenError{"project_token_invalid_response"}
	}
	var envelope struct {
		Code any             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(payload, &envelope) != nil || !zcodeSuccess(envelope.Code) {
		return nil, false, &zcodeTokenError{"project_token_invalid_response"}
	}
	return envelope.Data, false, nil
}

func zcodeSuccess(code any) bool {
	switch code := code.(type) {
	case float64:
		return code == 200 || code == 0
	case string:
		return code == "200" || code == "0"
	}
	return false
}

func zcodeKeyListURL(origin, organization, project string) string {
	return origin + "/api/biz/v1/organization/" + zcodePathSegment(organization) + "/projects/" + zcodePathSegment(project) + "/api_keys"
}

func zcodePathSegment(value string) string {
	return url.PathEscape(value)
}

package agents

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
)

// Use the upstream managed-secret derivation in fixtures as well.
const zcodeFixtureSecret = "0123456789abcdef0123456789abcdef"

var zcodeFixtureKey = func() []byte { key := sha256.Sum256([]byte(zcodeFixtureSecret)); return key[:] }()

// zcodeWriteStore replaces the credential store with sealed entries.
func zcodeWriteStore(t *testing.T, v2 string, entries map[string]string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(v2, zcodeSecretFile), []byte(zcodeFixtureSecret), 0600); err != nil {
		t.Fatal(err)
	}
	file := map[string]string{}
	for name, value := range entries {
		sealed, err := zcodeSeal(value, zcodeFixtureKey)
		if err != nil {
			t.Fatal(err)
		}
		file[name] = sealed
	}
	raw, _ := json.Marshal(file)
	if err := os.WriteFile(filepath.Join(v2, zcodeCredentialsFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

// zcodeHome is a ZCode data directory holding one sealed credential store.
func zcodeHome(t *testing.T, entries map[string]string) string {
	t.Helper()
	v2 := filepath.Join(t.TempDir(), "v2")
	if err := os.MkdirAll(v2, 0700); err != nil {
		t.Fatal(err)
	}
	zcodeWriteStore(t, v2, entries)
	return v2
}

func zcodeScopeFor(family, login, jwt string) string {
	account := "null"
	if jwt != "" {
		account = `"` + jwt + `"`
	}
	sum := sha256.Sum256([]byte(`["` + family + `","individual-coding-plan",null,"` + login + `",` + account + `]`))
	return hex.EncodeToString(sum[:])
}

const (
	zcodeCustomerDefault = `{"organizations":[` +
		`{"organizationId":"org-team","organizationName":"团队","projects":[{"projectId":"p","projectType":"2"}]},` +
		`{"organizationId":"org-1","organizationName":"默认机构","projects":[{"projectId":"proj-2","projectName":"other"},{"projectId":"proj-1","projectName":"默认项目","projectType":"1"}]}]}`
	zcodeKeysDefault = `[{"name":"console","apiKey":"unused.secret"},{"name":"zcode-api-key","apiKey":"key-1.abc"}]`
)

// zcodeFakeAPI stands in for the plan's business API.
type zcodeFakeAPI struct {
	url      string
	mu       sync.Mutex
	requests []string
	issued   int
	customer string
	keys     string
	answer   func(w http.ResponseWriter, n int) // the token answer; nil issues a fresh token
	before   func()                             // runs before the token answer
}

func newZCodeFakeAPI(t *testing.T) *zcodeFakeAPI {
	t.Helper()
	api := &zcodeFakeAPI{customer: zcodeCustomerDefault, keys: zcodeKeysDefault}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (a *zcodeFakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/api/auth/z/login" {
		var input struct {
			Token string `json:"token"`
		}
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "" || json.Unmarshal(body, &input) != nil || input.Token == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]string{"access_token": "business-" + input.Token}})
		return
	}
	a.mu.Lock()
	a.requests = append(a.requests, strings.Join([]string{r.Method + " " + r.URL.Path, r.Header.Get("Authorization"), string(body)}, " | "))
	answer, n, before := a.answer, a.issued, a.before
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasSuffix(r.URL.Path, "/getCustomerInfo"):
		_, _ = io.WriteString(w, `{"code":200,"data":`+a.customer+`}`)
	case strings.HasSuffix(r.URL.Path, "/api_keys"):
		_, _ = io.WriteString(w, `{"code":200,"data":`+a.keys+`}`)
	case strings.HasSuffix(r.URL.Path, "/access_tokens"):
		a.mu.Lock()
		a.issued++
		a.mu.Unlock()
		if before != nil {
			before()
		}
		if answer != nil {
			answer(w, n)
			return
		}
		_, _ = io.WriteString(w, `{"code":200,"data":{"accessToken":"pat-`+strconv.Itoa(n)+`","tokenType":"Bearer","expiresIn":3600,"expiresAt":`+strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)+`}}`)
	default:
		http.NotFound(w, r)
	}
}

func (a *zcodeFakeAPI) sent() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.requests...)
}

func zcodeFixtureSource(api *zcodeFakeAPI, store *zcodeCredentialStore) *zcodeTokenSource {
	source := newZCodeTokenSource(store)
	source.origin = func(string) string { return api.url }
	source.clientVersion = func() string { return "4.1.2" }
	return source
}

func zcodeTokenCode(t *testing.T, err error) string {
	t.Helper()
	var failure *zcodeTokenError
	if !errors.As(err, &failure) {
		t.Fatalf("not a token failure: %v", err)
	}
	return failure.code
}

func TestZCodeProjectTokenExchange(t *testing.T) {
	v2 := zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1", "zcodejwttoken": "jwt-1"})
	api := newZCodeFakeAPI(t)
	source := zcodeFixtureSource(api, newZCodeCredentialStore(v2))
	material, err := source.resolve(context.Background(), "zai", "", nil)
	if err != nil || material.Token != "pat-0" || material.APIKeyID != "key-1.abc" || material.AccountScope != zcodeScopeFor("zai", "login-1", "jwt-1") {
		t.Fatalf("first answer: %+v %v", material, err)
	}
	// The location is resolved once and the token is reused until it nears expiry.
	if material, err = source.resolve(context.Background(), "zai", "", nil); err != nil || material.Token != "pat-0" || len(api.sent()) != 3 {
		t.Fatalf("cached answer: %+v %v requests=%v", material, err, api.sent())
	}
	want := []string{
		"GET /api/biz/customer/getCustomerInfo | business-login-1 | ",
		"GET /api/biz/v1/organization/org-1/projects/proj-1/api_keys | Bearer business-login-1 | ",
		`POST /api/biz/v1/organization/org-1/projects/proj-1/api_keys/key-1.abc/access_tokens | Bearer business-login-1 | {"clientType":"zcode","clientVersion":"4.1.2"}`,
	}
	if sent := api.sent(); len(sent) != len(want) {
		t.Fatalf("requests %v", sent)
	} else {
		for i := range want {
			if sent[i] != want[i] {
				t.Fatalf("request %d:\n got %s\nwant %s", i, sent[i], want[i])
			}
		}
	}
}

func TestZCodeProjectTokenLocatesThePersonalDefaultProject(t *testing.T) {
	for _, tc := range []struct {
		name, customer, keys, keysPath, code string
	}{
		{"default names", zcodeCustomerDefault, zcodeKeysDefault, "/api/biz/v1/organization/org-1/projects/proj-1/api_keys", ""},
		{"first personal", `{"organizations":[{"organizationId":"a","projects":[]},{"organizationId":"b","projects":[{"projectId":"q","projectType":2}]},{"organizationId":"c","projects":[{"projectId":"r"}]}]}`, zcodeKeysDefault, "/api/biz/v1/organization/c/projects/r/api_keys", ""},
		{"no personal project", `{"organizations":[{"organizationId":"a","projects":[{"projectId":"q","projectType":"2"}]}]}`, "", "", "project_token_project_unavailable"},
		{"no customer record", `null`, "", "", "project_token_invalid_response"},
		{"no provisioned key", zcodeCustomerDefault, `[{"name":"console","apiKey":"unused.secret"}]`, "/api/biz/v1/organization/org-1/projects/proj-1/api_keys", "project_token_key_missing"},
		{"key without an ID", zcodeCustomerDefault, `[{"name":"zcode-api-key","apiKey":" "}]`, "/api/biz/v1/organization/org-1/projects/proj-1/api_keys", "project_token_invalid_response"},
	} {
		api := newZCodeFakeAPI(t)
		api.customer, api.keys = tc.customer, tc.keys
		store := newZCodeCredentialStore(zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1"}))
		_, err := zcodeFixtureSource(api, store).resolve(context.Background(), "zai", "", nil)
		sent := api.sent()
		if tc.code == "" {
			if err != nil || len(sent) != 3 || !strings.HasPrefix(sent[1], "GET "+tc.keysPath+" ") {
				t.Fatalf("%s: %v requests=%v", tc.name, err, sent)
			}
			continue
		}
		if zcodeTokenCode(t, err) != tc.code {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if tc.keysPath != "" && (len(sent) != 2 || !strings.HasPrefix(sent[1], "GET "+tc.keysPath+" ")) {
			t.Fatalf("%s: requests=%v", tc.name, sent)
		}
		if tc.keysPath == "" && len(sent) != 1 {
			t.Fatalf("%s: the key list was requested without a project: %v", tc.name, sent)
		}
	}
}

func TestZCodeProjectTokenRefusals(t *testing.T) {
	status := func(code int) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, _ int) { w.WriteHeader(code) }
	}
	for _, tc := range []struct {
		name, code string
		answer     func(http.ResponseWriter, int)
		relocated  bool // the key is looked up again on the next request
	}{
		{"unauthorized", "project_token_http_401", status(http.StatusUnauthorized), false},
		{"forbidden", "project_token_http_403", status(http.StatusForbidden), false},
		{"redirected", "project_token_http_302", func(w http.ResponseWriter, _ int) {
			w.Header().Set("Location", "https://example.invalid/")
			w.WriteHeader(http.StatusFound)
		}, false},
		{"key gone", "project_token_key_missing", status(http.StatusNotFound), true},
		{"plan disabled", "project_token_disabled", func(w http.ResponseWriter, n int) {
			io.WriteString(w, `{"code":200,"data":{"accessToken":"pat","tokenType":"Bearer","expiresIn":600,"expiresAt":9999999999,"enable":false}}`)
		}, false},
		{"plan answer failed", "project_token_invalid_response", func(w http.ResponseWriter, n int) { io.WriteString(w, `{"code":500,"data":null}`) }, false},
		{"not a bearer token", "project_token_invalid_response", func(w http.ResponseWriter, n int) {
			io.WriteString(w, `{"code":200,"data":{"accessToken":"pat","tokenType":"Basic","expiresIn":600,"expiresAt":9999999999}}`)
		}, false},
		{"already expired", "project_token_invalid_response", func(w http.ResponseWriter, n int) {
			io.WriteString(w, `{"code":200,"data":{"accessToken":"pat","tokenType":"Bearer","expiresIn":600,"expiresAt":1}}`)
		}, false},
		{"not JSON", "project_token_invalid_response", func(w http.ResponseWriter, n int) { io.WriteString(w, `<html>${"private body"}</html>`) }, false},
	} {
		api := newZCodeFakeAPI(t)
		api.answer = tc.answer
		store := newZCodeCredentialStore(zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1"}))
		source := zcodeFixtureSource(api, store)
		_, err := source.resolve(context.Background(), "zai", "", nil)
		if zcodeTokenCode(t, err) != tc.code {
			t.Fatalf("%s: %v", tc.name, err)
		}
		// The plan's own answer never reaches an error; only its code does.
		if strings.Contains(err.Error(), "private body") {
			t.Fatalf("%s: response body in error %q", tc.name, err)
		}
		_, _ = source.resolve(context.Background(), "zai", "", nil)
		if sent := api.sent(); tc.relocated && len(sent) != 6 || !tc.relocated && len(sent) != 4 {
			t.Fatalf("%s: requests after retry %v", tc.name, sent)
		}
	}
}

func TestZCodeProjectTokenRecoveryContract(t *testing.T) {
	v2 := zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1"})
	api := newZCodeFakeAPI(t)
	source := zcodeFixtureSource(api, newZCodeCredentialStore(v2))
	first, err := source.resolve(context.Background(), "zai", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	rejected := zcodeFingerprint(first.Token)
	if _, err = source.resolve(context.Background(), "zai", rejected, nil); zcodeTokenCode(t, err) != "project_token_scope_invalidated" {
		t.Fatalf("a rejection without its scope was honored: %v", err)
	}
	other := "another sign-in"
	if _, err = source.resolve(context.Background(), "zai", rejected, &other); zcodeTokenCode(t, err) != "project_token_scope_invalidated" {
		t.Fatalf("a rejection under another scope was honored: %v", err)
	}
	scope := first.AccountScope
	second, err := source.resolve(context.Background(), "zai", rejected, &scope)
	if err != nil || second.Token != "pat-1" || second.AccountScope != scope || len(api.sent()) != 4 {
		t.Fatalf("the rejected token was not replaced: %+v %v requests=%v", second, err, api.sent())
	}
	// A fingerprint that names no cached token is not a reason to exchange again.
	if third, err := source.resolve(context.Background(), "zai", zcodeFingerprint("pat-old"), &scope); err != nil || third.Token != "pat-1" || len(api.sent()) != 4 {
		t.Fatalf("unknown rejection re-issued: %+v %v", third, err)
	}
}

func TestZCodeProjectTokenKeepsAValidTokenAcrossTransientFailures(t *testing.T) {
	shortLived := func(w http.ResponseWriter, _ int) {
		io.WriteString(w, `{"code":200,"data":{"accessToken":"pat-short","tokenType":"Bearer","expiresIn":3600,"expiresAt":`+strconv.FormatInt(time.Now().Add(30*time.Second).Unix(), 10)+`}}`)
	}
	// The token expires within the refresh lead, so every use exchanges again.
	api := newZCodeFakeAPI(t)
	api.answer = shortLived
	store := newZCodeCredentialStore(zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1"}))
	source := zcodeFixtureSource(api, store)
	if material, err := source.resolve(context.Background(), "zai", "", nil); err != nil || material.Token != "pat-short" {
		t.Fatalf("short-lived token: %+v %v", material, err)
	}
	api.answer = func(w http.ResponseWriter, _ int) { w.WriteHeader(http.StatusBadGateway) }
	if material, err := source.resolve(context.Background(), "zai", "", nil); err != nil || material.Token != "pat-short" {
		t.Fatalf("a transient failure dropped a valid token: %+v %v", material, err)
	}
	// The backoff keeps the next request from retrying the refresh at once.
	if material, err := source.resolve(context.Background(), "zai", "", nil); err != nil || material.Token != "pat-short" || len(api.sent()) != 4 {
		t.Fatalf("refresh retried at once: %+v %v requests=%v", material, err, api.sent())
	}

	// A refusal is not transient: the token is forgotten and the refusal reported.
	api = newZCodeFakeAPI(t)
	api.answer = shortLived
	source = zcodeFixtureSource(api, store)
	if _, err := source.resolve(context.Background(), "zai", "", nil); err != nil {
		t.Fatal(err)
	}
	api.answer = func(w http.ResponseWriter, _ int) { w.WriteHeader(http.StatusUnauthorized) }
	if _, err := source.resolve(context.Background(), "zai", "", nil); zcodeTokenCode(t, err) != "project_token_http_401" {
		t.Fatalf("refusal: %v", err)
	}
	api.answer = shortLived
	if material, err := source.resolve(context.Background(), "zai", "", nil); err != nil || material.Token != "pat-short" || len(api.sent()) != 5 {
		t.Fatalf("refused token served again: %+v %v requests=%v", material, err, api.sent())
	}
}

func TestZCodeProjectTokenFollowsTheSignIn(t *testing.T) {
	v2 := zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1"})
	api := newZCodeFakeAPI(t)
	source := zcodeFixtureSource(api, newZCodeCredentialStore(v2))
	first, err := source.resolve(context.Background(), "zai", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A new sign-in starts over: another location lookup and another scope.
	zcodeWriteStore(t, v2, map[string]string{"oauth:zai:access_token": "login-2"})
	second, err := source.resolve(context.Background(), "zai", "", nil)
	if err != nil || second.Token != "pat-1" || second.AccountScope == first.AccountScope || second.AccountScope != zcodeScopeFor("zai", "login-2", "") || len(api.sent()) != 6 {
		t.Fatalf("new sign-in: %+v %v requests=%v", second, err, api.sent())
	}
	// A sign-in that changes while the exchange runs yields no token at all.
	api.before = func() { zcodeWriteStore(t, v2, map[string]string{"oauth:zai:access_token": "login-3"}) }
	if _, err = source.resolve(context.Background(), "zai", zcodeFingerprint(second.Token), &second.AccountScope); zcodeTokenCode(t, err) != "project_token_scope_invalidated" {
		t.Fatalf("sign-in changed in flight: %v", err)
	}
	// Without a sign-in there is nothing to trade.
	zcodeWriteStore(t, v2, map[string]string{})
	if _, err = source.resolve(context.Background(), "zai", "", nil); zcodeTokenCode(t, err) != "project_token_login_required" {
		t.Fatalf("signed out: %v", err)
	}
}

func TestZCodeProjectTokenExchangesOnceAtATime(t *testing.T) {
	api := newZCodeFakeAPI(t)
	api.answer = func(w http.ResponseWriter, n int) {
		time.Sleep(150 * time.Millisecond)
		io.WriteString(w, `{"code":200,"data":{"accessToken":"pat-once","tokenType":"Bearer","expiresIn":3600,"expiresAt":9999999999}}`)
	}
	store := newZCodeCredentialStore(zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1"}))
	source := zcodeFixtureSource(api, store)
	const callers = 6
	results := make(chan string, callers)
	for range callers {
		go func() {
			material, err := source.resolve(context.Background(), "zai", "", nil)
			if err != nil {
				results <- err.Error()
				return
			}
			results <- material.Token
		}()
	}
	for range callers {
		if got := <-results; got != "pat-once" {
			t.Fatalf("caller got %q", got)
		}
	}
	api.mu.Lock()
	issued := api.issued
	api.mu.Unlock()
	if issued != 1 {
		t.Fatalf("tokens issued %d times for one sign-in", issued)
	}
}

func TestZCodeProjectTokenTransportFailures(t *testing.T) {
	store := newZCodeCredentialStore(zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1"}))
	api := newZCodeFakeAPI(t)
	source := zcodeFixtureSource(api, store)
	api.url = "http://127.0.0.1:1" // nothing listens here
	if _, err := source.resolve(context.Background(), "zai", "", nil); zcodeTokenCode(t, err) != "project_token_network_error" {
		t.Fatalf("unreachable service: %v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		io.WriteString(w, `{}`)
	}))
	t.Cleanup(slow.Close)
	source = zcodeFixtureSource(&zcodeFakeAPI{url: slow.URL}, store)
	source.timeout = 50 * time.Millisecond
	if _, err := source.resolve(context.Background(), "zai", "", nil); zcodeTokenCode(t, err) != "project_token_timeout" {
		t.Fatalf("slow service: %v", err)
	}
	// A caller that already gave up is not reported as a service failure.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := source.resolve(cancelled, "zai", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait: %v", err)
	}
}

func TestZCodeBigModelLinkedPlan(t *testing.T) {
	for _, tc := range []struct {
		name, link, login string
	}{
		{"bound to the signed-in account", `{"userId":"u-1","accessToken":"linked-login"}`, "linked-login"},
		{"bound to another account", `{"userId":"u-2","accessToken":"linked-login"}`, "direct-login"},
	} {
		v2 := zcodeHome(t, map[string]string{
			"oauth:active_provider": "zai_cn", "oauth:zai_cn:user_info": `{"user_id":"u-1"}`,
			"oauth:linked_bigmodel": tc.link, "oauth:bigmodel:access_token": "Bearer direct-login",
		})
		api := newZCodeFakeAPI(t)
		store := newZCodeCredentialStore(v2)
		if _, err := zcodeFixtureSource(api, store).resolve(context.Background(), "bigmodel", "", nil); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		// bigmodel's key list carries the bare login; a Bearer prefix is trimmed.
		sent := api.sent()
		if want := "GET /api/biz/v1/organization/org-1/projects/proj-1/api_keys | " + tc.login + " | "; len(sent) != 3 || sent[1] != want || !strings.Contains(sent[2], "| Bearer "+tc.login+" | ") {
			t.Fatalf("%s: requests %v", tc.name, sent)
		}
	}
}

func TestZCodeCredentialStoreRoundTrip(t *testing.T) {
	v2 := zcodeHome(t, map[string]string{"oauth:zai:access_token": "login-1", "plain": "as written", "other": "x"})
	raw, _ := os.ReadFile(filepath.Join(v2, zcodeCredentialsFile))
	var file map[string]string
	_ = json.Unmarshal(raw, &file)
	// A seal of another kind is never handed over as if it were plaintext.
	file["other"] = "enc:v2:env:0123456789abcdef01234567:a.b.c"
	_ = os.WriteFile(filepath.Join(v2, zcodeCredentialsFile), mustJSON(file), 0600)

	ctx := context.Background()
	store := newZCodeCredentialStore(v2)
	for name, want := range map[string]string{"oauth:zai:access_token": "login-1", "plain": "as written", "absent": ""} {
		if got, err := store.secret(ctx, name); err != nil || got != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
	if _, err := store.secret(ctx, "other"); !errors.Is(err, errZCodeValueUnreadable) {
		t.Fatalf("another kind of seal: %v", err)
	}
	// The runtime's own operations use the same key and wire form.
	sealed, err := store.cipher(ctx, "encrypt", "renewed login")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, zcodeCipherPrefix+zcodeKeyFingerprint(zcodeFixtureKey)+":") {
		t.Fatalf("seal %q does not follow ZCode's wire form", sealed)
	}
	if got, err := store.cipher(ctx, "decrypt", sealed); err != nil || got != "renewed login" {
		t.Fatalf("round trip: %q %v", got, err)
	}
	if _, err = store.cipher(ctx, "sign", "x"); !errors.Is(err, errZCodeCipherOperation) {
		t.Fatalf("unknown operation: %v", err)
	}
	// Each seal uses a fresh IV.
	again, _ := store.cipher(ctx, "encrypt", "renewed login")
	if again == sealed {
		t.Fatal("two seals of one value are identical")
	}

	// The seal opens with the format ZCode documents, built independently here.
	iv := []byte("0123456789ab")
	block, _ := aes.NewCipher(zcodeFixtureKey)
	gcm, _ := cipher.NewGCM(block)
	joined := gcm.Seal(nil, iv, []byte("written by ZCode"), nil)
	independent := zcodeCipherPrefix + zcodeKeyFingerprint(zcodeFixtureKey) + ":" + strings.Join([]string{
		base64.RawURLEncoding.EncodeToString(iv),
		base64.RawURLEncoding.EncodeToString(joined[len(joined)-16:]),
		base64.RawURLEncoding.EncodeToString(joined[:len(joined)-16]),
	}, ".")
	if got, err := store.cipher(ctx, "decrypt", independent); err != nil || got != "written by ZCode" {
		t.Fatalf("a seal written by ZCode: %q %v", got, err)
	}
}

func mustJSON(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}

// zcodeDesktopFixture is a ZCode installation whose plan is reachable through
// a fake business API.
func zcodeDesktopFixture(t *testing.T, entries map[string]string, selection string) (*zcodeDesktopAuth, *zcodeFakeAPI, string) {
	t.Helper()
	data := t.TempDir()
	v2 := filepath.Join(data, ".zcode", "v2")
	if err := os.MkdirAll(v2, 0700); err != nil {
		t.Fatal(err)
	}
	zcodeWriteStore(t, v2, entries)
	os.WriteFile(filepath.Join(v2, "setting.json"), []byte(`{"providerFamilyConnectionSelections":{"zai":{"kind":`+strconv.Quote(selection)+`}}}`), 0600)
	os.WriteFile(filepath.Join(v2, "provider_config.json"), []byte(`{"config":{"providerConfigRules":{"providerRules":[]}}}`), 0600)
	table := filepath.Join(data, zcodeBuiltinFile)
	os.WriteFile(table, []byte(`{"revision":9,"config":{"providerConfigRules":{"providerRules":[
		{"providerId":"account:zai-individual-coding-plan","config":{"access":{"type":"zhipu-account","mode":"individual-coding-plan","accountType":"zai"}}},
		{"providerId":"account:zai-offpeak-idle-plan","config":{"access":{"type":"zhipu-account","mode":"off-peak","accountType":"zai"}}},
		{"providerId":"account:zai-start-plan","config":{"access":{"type":"zhipu-account","mode":"start-plan","accountType":"zai"}}}]}}}`), 0600)
	api := newZCodeFakeAPI(t)
	def := config.Agent{Protocol: "zcode", Env: map[string]string{zcodeDataDirEnv: data, zcodeBuiltinEnv: table, zcodePersonalEnv: filepath.Join(v2, "provider_config.json")}}
	auth := newZCodeDesktopAuth(def, v2)
	auth.token = zcodeFixtureSource(api, auth.store)
	return auth, api, v2
}

func TestZCodeSavedBusinessLoginSurvivesGrantExpiryAndRestart(t *testing.T) {
	ctx := context.Background()
	const expiredGrant = "header.eyJleHAiOjF9.sig"
	a, api, dir := zcodeDesktopFixture(t, map[string]string{"oauth:zai:access_token": expiredGrant}, zcodePlanIndividual)
	// Simulate a completed browser login before the OAuth grant's expiry.
	if err := a.token.saveBusiness(ctx, zcodeBusinessLogin{Grant: zcodeFingerprint(expiredGrant), Token: "platform-session", Expires: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(a.token.businessPath())
	if err != nil || strings.Contains(string(data), "platform-session") {
		t.Fatal("platform login was not sealed")
	}
	a.token = zcodeFixtureSource(api, newZCodeCredentialStore(dir))
	ask := zcodeRuntimeHeadersAsk{ProviderID: "account:zai-individual-coding-plan"}
	if !a.authorized() {
		t.Fatal("restart lost the platform login")
	}
	material, err := a.requestAuth(ctx, ask)
	if err != nil || material.APIKey == "" {
		t.Fatalf("using platform login: %v", err)
	}
	if requests := api.sent(); len(requests) != 3 || !strings.Contains(requests[0], " | platform-session | ") {
		t.Fatal("project lookup did not use the preserved login")
	}
	api.answer = func(w http.ResponseWriter, _ int) { w.WriteHeader(http.StatusUnauthorized) }
	a.token = zcodeFixtureSource(api, a.store)
	_, err = a.requestAuth(ctx, ask)
	if zcodeAuthFailure(err) != errZCodeLoginExpired || a.authorized() {
		t.Fatal("revoked platform session did not expose authorization")
	}
}

func TestZCodeExpiredLoginOffersAuthorizationAndRecovers(t *testing.T) {
	ctx := context.Background()
	a, api, dir := zcodeDesktopFixture(t, map[string]string{"oauth:zai:access_token": "header.eyJleHAiOjF9.sig"}, zcodePlanIndividual)
	if a.authorized() {
		t.Fatal("expired login hid the authorization link")
	}
	ask := zcodeRuntimeHeadersAsk{ProviderID: "account:zai-individual-coding-plan"}
	_, err := a.requestAuth(ctx, ask)
	if err == nil || zcodeAuthFailure(err) != errZCodeLoginExpired || len(api.sent()) != 0 {
		t.Fatalf("expired login: %v", err)
	}
	zcodeWriteStore(t, dir, map[string]string{"oauth:zai:access_token": "fresh-login"})
	m, err := a.requestAuth(ctx, ask)
	if !a.authorized() || err != nil || m.APIKey == "" {
		t.Fatalf("new login: %v", err)
	}
}

func TestZCodeDesktopAuthAnswersByPrecedence(t *testing.T) {
	ctx := context.Background()
	individual := zcodeRuntimeHeadersAsk{ProviderID: "account:zai-individual-coding-plan", ModelSelection: zcodeModelRef{ProviderID: "account:zai-individual-coding-plan", ModelID: "GLM-X"}}

	auth, _, _ := zcodeDesktopFixture(t, map[string]string{}, zcodePlanIndividual)
	if _, err := auth.requestAuth(ctx, individual); zcodeTokenCode(t, err) != "project_token_login_required" {
		t.Fatalf("signed out: %v", err)
	}

	login := map[string]string{"oauth:zai:access_token": "login-1"}
	auth, api, v2 := zcodeDesktopFixture(t, login, zcodePlanIndividual)
	material, err := auth.requestAuth(ctx, individual)
	if err != nil || material.APIKey != "pat-0" || material.APIKeyID != "key-1.abc" || material.AccountScope != zcodeScopeFor("zai", "login-1", "") {
		t.Fatalf("sign-in traded: %+v %v", material, err)
	}

	// A key the user entered in ZCode outranks the sign-in and needs no exchange.
	manual := filepath.Join(v2, "provider_config.json")
	os.WriteFile(manual, []byte(`{"config":{"providerConfigRules":{"providerRules":[{"providerId":"mine","config":{"access":{"type":"zhipu-coding-plan-api-key","apiKey":" id.secret "},"api":{"baseUrl":"https://api.z.ai/api/anthropic/"}}}]}}}`), 0600)
	if material, err = auth.requestAuth(ctx, individual); err != nil || material != (zcodeRequestAuth{APIKey: "id.secret"}) || len(api.sent()) != 3 {
		t.Fatalf("manual key: %+v %v requests=%v", material, err, api.sent())
	}
	// ZCode 4.0+ fails closed on a key its signer cannot parse: such a key is skipped.
	os.WriteFile(manual, []byte(`{"config":{"providerConfigRules":{"providerRules":[{"providerId":"mine","config":{"access":{"type":"zhipu-coding-plan-api-key","apiKey":"not a key"},"api":{"baseUrl":"https://api.z.ai/api/anthropic"}}}]}}}`), 0600)
	if material, err = auth.requestAuth(ctx, individual); err != nil || material.APIKey != "pat-0" {
		t.Fatalf("unparsable key on a signing bundle: %+v %v", material, err)
	}
	auth.token.clientVersion = func() string { return "3.17.0" }
	if material, err = auth.requestAuth(ctx, individual); err != nil || material.APIKey != "not a key" {
		t.Fatalf("key on an older bundle: %+v %v", material, err)
	}
	os.WriteFile(manual, []byte(`{"config":{"providerConfigRules":{"providerRules":[]}}}`), 0600)

	// Derived entries follow the family's connected plan.
	for _, tc := range []struct {
		selection, provider, code string
		token                     bool
	}{
		{zcodePlanIndividual, "account:zai-offpeak-idle-plan", "", true},
		{zcodePlanTeam, "account:zai-offpeak-idle-plan", "project_token_plan_unsupported", false},
		{zcodePlanIndividual, "account:zai-start-plan", "project_token_plan_unsupported", false},
		{zcodePlanIndividual, "account:unknown-family-plan", "project_token_plan_unsupported", false},
	} {
		auth, _, v2 := zcodeDesktopFixture(t, login, tc.selection)
		_ = v2
		material, err := auth.requestAuth(ctx, zcodeRuntimeHeadersAsk{ProviderID: tc.provider})
		var failure *zcodeAuthError
		if tc.token {
			if err != nil || material.APIKey != "pat-0" {
				t.Fatalf("%s %s: %+v %v", tc.selection, tc.provider, material, err)
			}
		} else if !errors.As(err, &failure) || failure.code != tc.code {
			t.Fatalf("%s %s: %v", tc.selection, tc.provider, err)
		}
	}
	// The runtime may state the plan itself, without a lookup in the table.
	auth, _, _ = zcodeDesktopFixture(t, map[string]string{"oauth:bigmodel:access_token": "login-b"}, zcodePlanIndividual)
	material, err = auth.requestAuth(ctx, zcodeRuntimeHeadersAsk{AccountAccess: &struct{ AccountType, Mode string }{AccountType: "bigmodel", Mode: zcodePlanIndividual}})
	if err != nil || material.APIKey != "pat-0" || material.AccountScope != zcodeScopeFor("bigmodel", "login-b", "") {
		t.Fatalf("stated access: %+v %v", material, err)
	}
	// Both cipher operations are answered from the same store.
	if value, err := auth.cipher(ctx, "encrypt", "renewed"); err != nil {
		t.Fatal(err)
	} else if plain, err := auth.cipher(ctx, "decrypt", value); err != nil || plain != "renewed" {
		t.Fatalf("cipher: %q %v", plain, err)
	}
}

func TestZCodeCredentialFailuresNameAnOutcome(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want error
	}{
		{errZCodeKeyUnavailable, errZCodeCredentialLocked},
		{errZCodeValueUnreadable, errZCodeCredentialLocked},
		{&zcodeTokenError{"project_token_login_required"}, errZCodeLoginRequired},
		{&zcodeTokenError{"project_token_scope_invalidated"}, errZCodeLoginRequired},
		{&zcodeTokenError{"project_token_http_401"}, errZCodeLoginRequired},
		{&zcodeTokenError{"project_token_http_403"}, errZCodeLoginRequired},
		{&zcodeTokenError{"project_token_key_missing"}, errZCodePlanUnavailable},
		{&zcodeTokenError{"project_token_disabled"}, errZCodePlanUnavailable},
		{&zcodeTokenError{"project_token_plan_unsupported"}, errZCodePlanUnavailable},
		{&zcodeTokenError{"project_token_timeout"}, errZCodeAuthTimeout},
		{&zcodeTokenError{"project_token_network_error"}, errZCodeAuthNetwork},
		{&zcodeTokenError{"project_token_http_503"}, errZCodeAuthUnavailable},
		{&zcodeTokenError{"project_token_http_429"}, errZCodeAuthRateLimit},
		{errors.New("native text"), errZCodeTurnFailed},
	} {
		if got := zcodeAuthFailure(tc.err); got != tc.want {
			t.Fatalf("%v: %v", tc.err, got)
		}
		// The runtime repeats the reason inside its own wording; the outcome is the same.
		native := "request failed: " + tc.err.Error()
		if got := zcodeRefusal(native); got != tc.want && (tc.want != errZCodeTurnFailed || got != nil) {
			t.Fatalf("native text %q mapped to %v", native, got)
		}
		// Every reason is a fixed sentence: none of the exchange's secrets appear.
		if text := tc.err.Error(); strings.Contains(text, "login-1") || strings.Contains(text, "key-1.abc") || strings.Contains(text, "pat-") {
			t.Fatalf("secret in reason %q", text)
		}
	}
}

func TestZCodeSigningShapeAndVersions(t *testing.T) {
	projectJWT := func() string {
		header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT","sign_type":"SIGN"}`))
		payload := base64.RawURLEncoding.EncodeToString([]byte(`{"token_use":"project_access","api_key":"key-1.abc"}`))
		return header + "." + payload + ".signature"
	}
	for key, want := range map[string]bool{
		"id.secret": true, projectJWT(): true,
		"a.b.c": false, "id.secret.extra": false, ".secret": false, "id.": false, "": false,
	} {
		if got := zcodeSigningShapeOK(key); got != want {
			t.Fatalf("%q: %v", key, got)
		}
	}
	for _, tc := range []struct {
		version, floor string
		want           bool
	}{{"4.0.0", "4.0.0", true}, {"4.1.2", "4.0.0", true}, {"3.17.9", "4.0.0", false}, {"0.0.0", "4.0.0", false}, {"10.0", "4.0.0", true}, {"4.10.0", "4.9.9", true}} {
		if got := zcodeVersionAtLeast(tc.version, tc.floor); got != tc.want {
			t.Fatalf("%s >= %s: %v", tc.version, tc.floor, got)
		}
	}
	if zcodeBundleVersion("/usr/local/bin/zcode") != "0.0.0" {
		t.Fatal("a command outside a bundle has no bundle version")
	}
	bundle := filepath.Join(t.TempDir(), "ZCode.app", "Contents")
	os.MkdirAll(filepath.Join(bundle, "MacOS"), 0700)
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleName</key><string>ZCode</string><key>CFBundleShortVersionString</key><string> 4.1.2 </string><key>CFBundleVersion</key><string>4120</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(bundle, "Info.plist"), []byte(plist), 0600); err != nil {
		t.Fatal(err)
	}
	if got := zcodeBundleVersion(filepath.Join(bundle, "Frameworks", "ZCode Helper.app", "Contents", "MacOS", "ZCode Helper")); got != "4.1.2" {
		t.Fatalf("background helper reported app version %q", got)
	}
	if got := zcodeBundleVersion(filepath.Join(bundle, "MacOS", "ZCode")); got != "4.1.2" {
		t.Fatalf("bundle version %q", got)
	}
}

func TestZCodeCredentialRefusalReachesTheTurn(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		denied     bool
	}{
		{"vault refused", "credentialLocked", true},
		{"sign-in rejected by the plan", "unauthorized", false},
	} {
		f := startZCodeFixture(t, "ask-headers")
		zcodeWriteStore(t, f.v2, map[string]string{"oauth:zai:access_token": "login-1"})
		if tc.denied {
			if err := os.Remove(filepath.Join(f.v2, zcodeSecretFile)); err != nil {
				t.Fatal(err)
			}
		}
		api := newZCodeFakeAPI(t)
		api.answer = func(w http.ResponseWriter, _ int) { w.WriteHeader(http.StatusUnauthorized) }
		auth := newZCodeDesktopAuth(f.p.def, f.v2)
		auth.token = zcodeFixtureSource(api, auth.store)
		f.p.mu.Lock()
		f.p.zcodeAuth = auth
		f.p.mu.Unlock()
		ctx := f.ctx()
		id := f.directory()
		if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
			t.Fatal(err)
		}
		// A refused credential ends the turn before any tool asks for permission.
		if turn := f.settled(id, "failed"); turn.FailureCode != tc.code {
			t.Fatalf("%s: failure %+v", tc.name, turn)
		}
		var headers struct {
			HeadersApplied bool
			ErrorMessage   string
		}
		f.record("runtime-headers.json", &headers)
		if headers.HeadersApplied || strings.Contains(headers.ErrorMessage, "login-1") {
			t.Fatalf("%s: answer %+v", tc.name, headers)
		}
	}
}

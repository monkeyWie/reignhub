package agents

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/monkeyWie/reignhub/internal/config"
)

// Answers account-model requests using the login granted to this Provider.
type zcodeDesktopAuth struct {
	def   config.Agent
	store *zcodeCredentialStore
	token *zcodeTokenSource
}

// zcodeAuthReasons are fixed sentences for the runtime to repeat. None of
// them carries a token, an identifier or a response body.
var zcodeAuthReasons = map[string]string{
	"credential_store_unavailable":      "Could not read the credential secret for this ReignHub login",
	"credential_value_unreadable":       "A ZCode credential could not be opened",
	"project_token_login_required":      "Sign in to the Coding Plan in ZCode Desktop",
	"project_token_scope_invalidated":   "The ZCode sign-in changed; send again",
	"project_token_key_missing":         "Open ZCode Desktop once so it provisions the account's zcode-api-key",
	"project_token_disabled":            "Check in ZCode Desktop that the account's Coding Plan is active",
	"project_token_project_unavailable": "Check in ZCode Desktop that the account's Coding Plan is active",
	"project_token_plan_unsupported":    "This ZCode plan cannot be used from ReignHub",
	"project_token_timeout":             "The Coding Plan service did not answer in time",
	"project_token_network_error":       "The Coding Plan service could not be reached",
	"project_token_login_expired":       "Authorize ZCode again in ReignHub's Agents list",
	"project_token_invalid_response":    "The Coding Plan service returned an unexpected answer",
	"project_token_request_failed":      "The Coding Plan service could not be reached",
}

func newZCodeDesktopAuth(def config.Agent, dir string) *zcodeDesktopAuth {
	store := newZCodeCredentialStore(dir)
	token := newZCodeTokenSource(store)
	installed := sync.OnceValue(func() string { return zcodeBundleVersion(def.Command) })
	token.clientVersion = installed
	return &zcodeDesktopAuth{def: def, store: store, token: token}
}

func (a *zcodeDesktopAuth) requestAuth(ctx context.Context, ask zcodeRuntimeHeadersAsk) (zcodeRequestAuth, error) {
	providerID := ask.ModelSelection.ProviderID
	if providerID == "" {
		providerID = ask.ProviderID
	}
	family, mode := "", ""
	if ask.AccountAccess != nil {
		family, mode = ask.AccountAccess.AccountType, ask.AccountAccess.Mode
	}
	if family == "" || mode == "" {
		if rule, ok := zcodeAccountRule(zcodeBuiltinTablePath(a.def, zcodeDataDir(a.def)), providerID); ok {
			if family == "" {
				family = rule.Config.Access.AccountType
			}
			if mode == "" {
				mode = rule.Config.Access.Mode
			}
		}
	}
	if family != "zai" && family != "bigmodel" {
		return zcodeRequestAuth{}, &zcodeAuthError{"project_token_plan_unsupported"}
	}
	switch mode {
	case zcodePlanIndividual:
		if key := a.manualKey(family); key != "" {
			return zcodeRequestAuth{APIKey: key}, nil
		}
	case "off-peak", "highspeed":
		// Derived entries: they are paid for by the family's Coding Plan, and
		// only the individual plan can be answered from here.
		if plans, _ := zcodeConnections(filepath.Dir(a.store.path)); plans[family] != zcodePlanIndividual {
			return zcodeRequestAuth{}, &zcodeAuthError{"project_token_plan_unsupported"}
		}
	default:
		return zcodeRequestAuth{}, &zcodeAuthError{"project_token_plan_unsupported"}
	}
	material, err := a.token.resolve(ctx, family, ask.RejectedProjectTokenFingerprint, scopePointer(ask.ExpectedAccountScope))
	if err != nil {
		return zcodeRequestAuth{}, err
	}
	return zcodeRequestAuth{APIKey: material.Token, APIKeyID: material.APIKeyID, AccountScope: material.AccountScope}, nil
}

func (a *zcodeDesktopAuth) cipher(ctx context.Context, operation, value string) (string, error) {
	return a.store.cipher(ctx, operation, value)
}

// manualKey is the plan key the user entered in ZCode Desktop. An explicit
// key outranks the sign-in.
func (a *zcodeDesktopAuth) manualKey(family string) string {
	key := zcodeManualPlanKeys(filepath.Dir(a.store.path))[family]
	// ZCode 4.0+ signs each request with the key and fails closed on one it
	// cannot parse; such a key is worse than none.
	if key != "" && zcodeVersionAtLeast(a.token.clientVersion(), "4.0.0") && !zcodeSigningShapeOK(key) {
		return ""
	}
	return key
}

// scopePointer keeps an absent expected scope distinct from an empty one.
func scopePointer(scope string) *string {
	if scope == "" {
		return nil
	}
	return &scope
}

// zcodeAuthFailure names the outcome for the user. Only the fixed codes take
// part; native text around them never reaches the conversation.
func zcodeAuthFailure(err error) error {
	var auth *zcodeAuthError
	var token *zcodeTokenError
	switch {
	case errors.As(err, &auth):
		// Every vault failure means the same to the user: allow access on the host.
		return errZCodeCredentialLocked
	case errors.As(err, &token):
		switch token.code {
		case "project_token_login_expired":
			return errZCodeLoginExpired
		case "project_token_login_required", "project_token_scope_invalidated", "project_token_http_401", "project_token_http_403":
			return errZCodeLoginRequired
		case "project_token_key_missing", "project_token_disabled", "project_token_project_unavailable", "project_token_plan_unsupported":
			return errZCodePlanUnavailable
		}
	}
	return errZCodeTurnFailed
}

// zcodeSigningShapeOK reports whether ZCode's request signing can use a key:
// a project-access JWT, or a console key in id.secret form.
func zcodeSigningShapeOK(apiKey string) bool {
	parts := strings.Split(apiKey, ".")
	if len(parts) == 3 && parts[2] != "" {
		var header, payload map[string]any
		if !zcodeJSONSegment(parts[0], &header) || !zcodeJSONSegment(parts[1], &payload) {
			return false
		}
		key, _ := payload["api_key"].(string)
		return header["alg"] == "HS256" && header["typ"] == "JWT" && header["sign_type"] == "SIGN" &&
			payload["token_use"] == "project_access" && key != ""
	}
	dot := strings.Index(apiKey, ".")
	return dot > 0 && dot == strings.LastIndex(apiKey, ".") &&
		strings.TrimSpace(apiKey[:dot]) != "" && strings.TrimSpace(apiKey[dot+1:]) != ""
}

func zcodeJSONSegment(segment string, out any) bool {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(strings.NewReplacer("-", "+", "_", "/").Replace(segment), "="))
	return err == nil && json.Unmarshal(raw, out) == nil
}

// zcodeBundleVersion reads the version of the application bundle a command
// runs from, for the client version the plan's API expects.
func zcodeBundleVersion(command string) string {
	dir := filepath.Dir(command)
	if filepath.Base(dir) != "MacOS" || filepath.Base(filepath.Dir(dir)) != "Contents" ||
		!strings.HasSuffix(filepath.Base(filepath.Dir(filepath.Dir(dir))), ".app") {
		return "0.0.0"
	}
	contents := filepath.Dir(dir)
	bundle := filepath.Dir(contents)
	if filepath.Base(bundle) == "ZCode Helper.app" && filepath.Base(filepath.Dir(bundle)) == "Frameworks" {
		contents = filepath.Dir(filepath.Dir(bundle))
	}
	raw, err := os.ReadFile(filepath.Join(contents, "Info.plist"))
	if err != nil {
		return "0.0.0"
	}
	decoder := xml.NewDecoder(strings.NewReader(string(raw)))
	want := false
	for {
		token, err := decoder.Token()
		if err != nil {
			return "0.0.0"
		}
		start, ok := token.(xml.StartElement)
		// Only the leaf elements carry text; decoding a container would
		// consume the rest of the document.
		if !ok || start.Name.Local != "key" && start.Name.Local != "string" {
			continue
		}
		var text string
		if err = decoder.DecodeElement(&text, &start); err != nil {
			return "0.0.0"
		}
		switch start.Name.Local {
		case "key":
			want = text == "CFBundleShortVersionString"
		case "string":
			if want && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text)
			}
			want = false
		}
	}
}

func zcodeVersionAtLeast(version, floor string) bool {
	parse := func(v string) []int {
		var out []int
		for _, part := range strings.Split(strings.Split(v, "-")[0], ".") {
			n, _ := strconv.Atoi(part)
			out = append(out, n)
		}
		return out
	}
	a, b := parse(version), parse(floor)
	for i := range max(len(a), len(b)) {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

// UseZCodeLogin configures the private login before publishing the Provider.
func UseZCodeLogin(p *Provider) bool {
	if p == nil || p.def.Protocol != "zcode" {
		return false
	}
	// One private store per provider. Hash the configured ID to keep it a path component.
	dir := filepath.Join(p.dir, "agent-logins", fmt.Sprintf("zcode-%x", sha256.Sum256([]byte(p.id))))
	p.zcodeLogin = newZCodeDesktopAuth(p.def, dir)
	p.zcodeAuth = p.zcodeLogin
	p.def.Env = maps.Clone(p.def.Env)
	if p.def.Env == nil {
		p.def.Env = map[string]string{}
	}
	p.def.Env["ZCODE_CREDENTIALS_FILE"] = p.zcodeLogin.store.path
	p.def.Env["ZCODE_CREDENTIAL_SECRET_FILE"] = p.zcodeLogin.store.secretPath()
	p.def.Env["ZCODE_CREDENTIAL_SECRET"] = ""
	return true
}

var _ zcodeAccountAuth = (*zcodeDesktopAuth)(nil)

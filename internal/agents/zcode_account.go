package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

// A hosted app-server builds its provider registry without the account overlay
// ZCode Desktop pushes for its own agents, so subscription models stay missing
// until a host supplies one. The overlay below comes from the provider table,
// the connection choices the desktop recorded and the names of the stored login
// keys. Credential values never enter it; request-time authentication is a
// separate ask (interaction/requestProviderRuntimeHeaders).

const (
	zcodeBuiltinEnv  = "ZCODE_BUILTIN_PROVIDER_CONFIG_FILE"
	zcodePersonalEnv = "ZCODE_PERSONAL_PROVIDER_CONFIG_FILE"
	zcodeDataDirEnv  = "ZCODE_DATA_BASE_DIR"
	zcodeBuiltinFile = "zcode-builtin.json"

	zcodePlanIndividual = "individual-coding-plan"
	zcodePlanTeam       = "team-coding-plan"
	zcodePlanStart      = "start-plan"
)

type zcodeAccountProvider struct {
	BuiltinModelIds []string `json:"builtinModelIds"`
	Access          struct {
		Type     string `json:"type"`
		Entitled bool   `json:"entitled"`
	} `json:"access"`
}

type zcodeAccountState struct {
	Availability string `json:"availability"`
	Entitled     bool   `json:"entitled"`
	Current      bool   `json:"current"`
}

type zcodeAccountConfig struct {
	Revision                    string                          `json:"revision"`
	BasedOnZCodeBuiltinRevision string                          `json:"basedOnZCodeBuiltinRevision"`
	Providers                   map[string]zcodeAccountProvider `json:"providers"`
	States                      map[string]zcodeAccountState    `json:"states"`
}

type zcodeProviderRule struct {
	ProviderID string `json:"providerId"`
	Enabled    *bool  `json:"enabled"` // absent means enabled
	Config     struct {
		Access struct {
			Type        string `json:"type"`
			Mode        string `json:"mode"`
			AccountType string `json:"accountType"`
			APIKey      string `json:"apiKey"`
		} `json:"access"`
		API struct {
			BaseURL string `json:"baseUrl"`
		} `json:"api"`
		BuiltinModelIds []string `json:"builtinModelIds"`
	} `json:"config"`
}

// zcodeProviderRules is the rule envelope shared by the builtin table and the
// desktop's personal provider configuration.
type zcodeProviderRules struct {
	Config struct {
		ProviderConfigRules struct {
			ProviderRules []zcodeProviderRule `json:"providerRules"`
		} `json:"providerConfigRules"`
	} `json:"config"`
}

type zcodeBuiltinTable struct {
	Revision int `json:"revision"`
	zcodeProviderRules
}

type zcodeAccountSource struct {
	builtin string // provider table the runtime boots from; empty when unknown
	v2      string // ZCode's data directory that holds settings and credentials
}

func zcodeDataDir(def config.Agent) string {
	base := strings.TrimSpace(def.Env[zcodeDataDirEnv])
	if base == "" {
		base, _ = os.UserHomeDir()
	}
	return filepath.Join(base, ".zcode", "v2")
}

func zcodeClientPlatform() string {
	platform, arch := runtime.GOOS, runtime.GOARCH
	if platform == "windows" {
		platform = "win32"
	}
	switch arch {
	case "arm64":
		arch = "aarch64"
	case "amd64":
		arch = "x86_64"
	}
	return platform + "-" + arch
}

// zcodeBuiltinTablePath names the provider table the runtime resolves to. The
// account overlay must carry the revision derived from this exact path.
func zcodeBuiltinTablePath(def config.Agent, v2 string) string {
	if explicit := strings.TrimSpace(def.Env[zcodeBuiltinEnv]); explicit != "" {
		return filepath.Clean(explicit)
	}
	// Without an explicit table the runtime boots from its endpoint-scoped cache
	// and keeps the newest release there.
	root := filepath.Join(v2, "runtime", "provider", zcodeClientPlatform())
	best, revision := "", -1
	versions, _ := os.ReadDir(root)
	for _, version := range versions {
		if !version.IsDir() {
			continue
		}
		endpoints, _ := os.ReadDir(filepath.Join(root, version.Name()))
		for _, endpoint := range endpoints {
			if !endpoint.IsDir() || !strings.HasPrefix(endpoint.Name(), "endpoint-") {
				continue
			}
			path := filepath.Join(root, version.Name(), endpoint.Name(), zcodeBuiltinFile)
			if r, err := os.ReadFile(path); err == nil {
				var table zcodeBuiltinTable
				if json.Unmarshal(r, &table) == nil && table.Revision > revision {
					best, revision = path, table.Revision
				}
			}
		}
	}
	return best
}

// zcodeNewestTable prefers the release the desktop refreshed over the one
// bundled with the application, so an original conversation keeps its models.
func zcodeNewestTable(bundled, v2 string) string {
	cached := zcodeBuiltinTablePath(config.Agent{}, v2)
	if cached == "" {
		return bundled
	}
	read := func(path string) int {
		raw, err := os.ReadFile(path)
		if err != nil {
			return -1
		}
		var table zcodeBuiltinTable
		if json.Unmarshal(raw, &table) != nil {
			return -1
		}
		return table.Revision
	}
	if read(cached) > read(bundled) {
		return cached
	}
	return bundled
}

// zcodeConnections reports, per provider family, the plan the desktop recorded
// and whether a login or manual plan key is present. It reads key names only.
func zcodeConnections(v2 string) (map[string]string, map[string]bool) {
	plans, connected := map[string]string{}, map[string]bool{}
	var setting struct {
		ProviderFamilyConnectionSelections map[string]struct{ Kind string } `json:"providerFamilyConnectionSelections"`
	}
	if raw, err := os.ReadFile(filepath.Join(v2, "setting.json")); err == nil {
		_ = json.Unmarshal(raw, &setting)
		for family, selection := range setting.ProviderFamilyConnectionSelections {
			if selection.Kind != "" {
				plans[family] = selection.Kind
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(v2, "credentials.json")); err == nil {
		var names map[string]json.RawMessage
		if json.Unmarshal(raw, &names) == nil {
			for _, family := range []string{"zai", "bigmodel"} {
				if _, ok := names["oauth:"+family+":access_token"]; ok {
					connected[family] = true
				}
			}
		}
	}
	for family := range zcodeManualPlanKeys(v2) {
		connected[family] = true
	}
	if connected["zai"] && plans["zai"] == "" {
		plans["zai"] = zcodePlanIndividual
	}
	if connected["bigmodel"] && plans["bigmodel"] == "" {
		plans["bigmodel"] = zcodePlanIndividual
	}
	return plans, connected
}

// zcodeManualPlanKeys returns, per provider family, the plan key the user
// entered in ZCode Desktop as a personal provider.
func zcodeManualPlanKeys(v2 string) map[string]string {
	keys := map[string]string{}
	var personal zcodeProviderRules
	if raw, err := os.ReadFile(filepath.Join(v2, "provider_config.json")); err == nil {
		_ = json.Unmarshal(raw, &personal)
		for _, rule := range personal.Config.ProviderConfigRules.ProviderRules {
			// Personal rules are enabled unless the desktop disabled them.
			if rule.Enabled != nil && !*rule.Enabled || rule.Config.Access.Type != "zhipu-coding-plan-api-key" || strings.TrimSpace(rule.Config.Access.APIKey) == "" {
				continue
			}
			// A manual plan key names its family by endpoint; the rule ID is user-chosen.
			switch strings.TrimRight(rule.Config.API.BaseURL, "/") {
			case "https://api.z.ai/api/anthropic":
				keys["zai"] = strings.TrimSpace(rule.Config.Access.APIKey)
			case "https://open.bigmodel.cn/api/anthropic":
				keys["bigmodel"] = strings.TrimSpace(rule.Config.Access.APIKey)
			}
		}
	}
	return keys
}

// zcodeAccountRule is the provider table's declaration of one account provider.
func zcodeAccountRule(tablePath, providerID string) (zcodeProviderRule, bool) {
	if tablePath == "" || providerID == "" {
		return zcodeProviderRule{}, false
	}
	raw, err := os.ReadFile(tablePath)
	if err != nil {
		return zcodeProviderRule{}, false
	}
	var table zcodeBuiltinTable
	if json.Unmarshal(raw, &table) != nil {
		return zcodeProviderRule{}, false
	}
	for _, rule := range table.Config.ProviderConfigRules.ProviderRules {
		if rule.ProviderID == providerID {
			return rule, true
		}
	}
	return zcodeProviderRule{}, false
}

func zcodeEntitled(mode, plan string, connected bool) bool {
	if !connected {
		return false
	}
	if mode == plan {
		return true
	}
	// Idle-plan and highspeed entries are paid for by the family's coding plan.
	return (mode == "off-peak" || mode == "highspeed") && (plan == zcodePlanIndividual || plan == zcodePlanTeam)
}

func (s zcodeAccountSource) snapshot() (zcodeAccountConfig, string, error) {
	var overlay zcodeAccountConfig
	if s.builtin == "" {
		return overlay, "", errors.New("ZCode Built-in Provider Config 路径未知")
	}
	raw, err := os.ReadFile(s.builtin)
	if err != nil {
		return overlay, "", err
	}
	var table zcodeBuiltinTable
	if err = json.Unmarshal(raw, &table); err != nil {
		return overlay, "", err
	}
	path, err := filepath.Abs(s.builtin)
	if err != nil {
		return overlay, "", err
	}
	// The runtime derives its revision from the resolved path, not the content.
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	overlay.BasedOnZCodeBuiltinRevision = fmt.Sprintf("zcode-builtin:%d:%x", table.Revision, sum)
	overlay.Providers, overlay.States = map[string]zcodeAccountProvider{}, map[string]zcodeAccountState{}
	plans, connected := zcodeConnections(s.v2)
	for _, rule := range table.Config.ProviderConfigRules.ProviderRules {
		if rule.Config.Access.Type != "zhipu-account" {
			continue
		}
		entitled := zcodeEntitled(rule.Config.Access.Mode, plans[rule.Config.Access.AccountType], connected[rule.Config.Access.AccountType])
		var provider zcodeAccountProvider
		provider.Access.Type = rule.Config.Access.Type
		provider.Access.Entitled = entitled
		provider.BuiltinModelIds = rule.Config.BuiltinModelIds
		overlay.Providers[rule.ProviderID] = provider
		availability := "unavailable"
		if entitled {
			availability = "available"
		}
		overlay.States[rule.ProviderID] = zcodeAccountState{Availability: availability, Entitled: entitled, Current: entitled}
	}
	if len(overlay.Providers) == 0 {
		return overlay, "", errors.New("ZCode Built-in Provider Config 未声明账号 Provider")
	}
	overlay.Revision = fmt.Sprintf("account:reignhub:%d", time.Now().UnixMilli())
	body, _ := json.Marshal([]any{overlay.BasedOnZCodeBuiltinRevision, overlay.Providers, overlay.States})
	return overlay, fmt.Sprintf("%x", sha256.Sum256(body)), nil
}

// pushAccountConfig keeps this process's registry aligned with the desktop's
// recorded login. Each app-server process owns its overlay, so every executor
// pushes once and the long-lived reader re-pushes after a change.
func (r *zcodeRuntime) pushAccountConfig(ctx context.Context) error {
	v2 := zcodeDataDir(r.host.def)
	accountDir := v2
	if login := r.host.zcodeLogin; login != nil {
		accountDir = filepath.Dir(login.store.path)
	}
	overlay, fingerprint, err := (zcodeAccountSource{builtin: zcodeBuiltinTablePath(r.host.def, v2), v2: accountDir}).snapshot()
	if err != nil {
		return err
	}
	r.mu.Lock()
	unchanged := r.account == fingerprint
	r.mu.Unlock()
	if unchanged {
		return nil
	}
	var result struct{ Status string }
	if err = r.client.Call(ctx, "provider/updateAccountConfig", overlay, &result); err != nil {
		var method *rpc.Error
		if errors.As(err, &method) && method.Code == -32601 {
			err = nil // Older runtimes have no account overlay.
		}
		return err
	}
	r.mu.Lock()
	r.account = fingerprint
	r.mu.Unlock()
	return nil
}

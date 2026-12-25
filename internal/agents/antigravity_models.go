package agents

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/monkeyWie/reignhub/internal/provider"
)

var agyModelsCommand = regexp.MustCompile(`(?m)^[ \t]+models[ \t]+`)

// The ACP initialize response has no model options. Only use the read-only
// subcommand when this CLI advertises it, never a positional prompt. The
// control layer bounds the call; agy models fetches from the network.
func (p *Provider) agyModels(ctx context.Context, cwd string) ([]provider.Model, error) {
	help, err := p.agyCommand(ctx, "--help")
	if err != nil || !agyModelsCommand.Match(help) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("请更新 Antigravity CLI 后刷新模型")
	}
	raw, err := p.runAgy(ctx, cwd, "models")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		if models := parseAgyModels(string(raw)); len(models) != 0 {
			return models, nil
		}
	}
	return nil, errors.New("无法获取 Antigravity 模型，请检查网络和登录状态后刷新")
}

// agy models emits tab-separated variant IDs and labels. ACP configOptions
// address the family and thought_level separately. Only split matching suffixes
// on both fields, leaving ordinary IDs (including ones ending in -low) intact.
func parseAgyModels(raw string) []provider.Model {
	levels := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
	var out []provider.Model
	index := map[string]int{}
	for line := range strings.Lines(raw) {
		id, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if !ok || id == "" || name == "" || len(id) > 2048 || len(name) > 512 || strings.IndexFunc(id+name, unicode.IsControl) >= 0 {
			continue
		}
		var level string
		if prefix, suffix, ok := strings.Cut(strings.TrimSuffix(name, ")"), " ("); ok && prefix != "" && strings.HasSuffix(name, ")") {
			v := strings.ToLower(suffix)
			if base, found := strings.CutSuffix(id, "-"+v); found && base != "" && slices.Contains(levels, v) {
				id, name, level = base, prefix, v
			}
		}
		i, ok := index[id]
		if !ok {
			i = len(out)
			index[id] = i
			out = append(out, provider.Model{ID: id, Name: name})
		}
		if level == "" {
			continue
		}
		m := &out[i]
		if m.Effort == nil {
			m.Effort = &provider.ComposerControl{ID: "effort", Kind: "effort", Label: "Thinking Level"}
		}
		choices := m.Effort.Choices
		if !slices.ContainsFunc(choices, func(c provider.ComposerChoice) bool { return c.ID == level }) {
			m.Effort.Choices = append(choices, provider.ComposerChoice{ID: level, Label: level, EffortLevel: provider.NormalizeEffortLevel(level, level)})
			slices.SortFunc(m.Effort.Choices, func(a, b provider.ComposerChoice) int { return slices.Index(levels, a.ID) - slices.Index(levels, b.ID) })
		}
	}
	for i := range out {
		provider.NormalizeEffortControl(out[i].Effort)
	}
	return out
}

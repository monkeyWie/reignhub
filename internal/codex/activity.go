package codex

import (
	"encoding/json"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func toolActivities(raw json.RawMessage) []provider.Activity {
	var i struct {
		Type, Command, Server, Tool, Namespace, Path, Query, Text string
		CommandActions                                            []struct{ Type, Command, Name, Path, Query string }
		Changes                                                   []struct{ Path string }
		Action                                                    struct {
			Type, Query, URL, Pattern string
			Queries                   []string
		}
	}
	if json.Unmarshal(raw, &i) != nil {
		return nil
	}
	activity := func(kind, title, detail string) []provider.Activity {
		return []provider.Activity{{Kind: kind, Title: title, Detail: detail}}
	}
	switch i.Type {
	case "commandExecution":
		var out []provider.Activity
		for _, a := range i.CommandActions {
			command := a.Command
			if command == "" {
				command = i.Command
			}
			switch a.Type {
			case "read":
				name := a.Name
				if name == "" {
					name = a.Path
				}
				out = append(out, provider.Activity{Kind: "read", Title: strings.TrimSpace("读取 " + name), Detail: strings.TrimSpace(a.Path + "\n" + command)})
			case "listFiles":
				out = append(out, provider.Activity{Kind: "list", Title: strings.TrimSpace("列出文件 " + a.Path), Detail: command})
			case "search":
				out = append(out, provider.Activity{Kind: "search", Title: strings.TrimSpace("搜索 " + a.Query), Detail: strings.TrimSpace(a.Path + "\n" + command)})
			default:
				out = append(out, provider.Activity{Kind: "command", Title: "运行命令", Detail: command})
			}
		}
		if len(out) == 0 {
			return activity("command", "运行命令", i.Command)
		}
		return out
	case "fileChange":
		var out []provider.Activity
		for _, c := range i.Changes {
			out = append(out, provider.Activity{Kind: "edit", Title: "编辑 " + c.Path, Detail: ""})
		}
		if len(out) == 0 {
			return activity("edit", "修改文件", "")
		}
		return out
	case "mcpToolCall":
		if i.Tool == "js" && (i.Server == "cua_repl" || i.Server == "node_repl") {
			if a, ok := integrationActivity(raw, i.Server); ok {
				return []provider.Activity{a}
			}
		}
		return activity("tool", "调用 "+strings.Trim(i.Server+"."+i.Tool, "."), "")
	case "dynamicToolCall":
		return activity("tool", "调用 "+strings.Trim(i.Namespace+"."+i.Tool, "."), "")
	case "collabAgentToolCall":
		return activity("agent", "调用子 Agent "+i.Tool, "")
	case "webSearch":
		switch i.Action.Type {
		case "openPage":
			return activity("web", "打开网页 "+i.Action.URL, "")
		case "findInPage":
			return activity("web", "查找网页内容 "+i.Action.Pattern, i.Action.URL)
		}
		query := i.Query
		if query == "" {
			query = i.Action.Query
		}
		if query == "" {
			query = strings.Join(i.Action.Queries, ", ")
		}
		return activity("web", strings.TrimSpace("搜索网页 "+query), "")
	case "imageView":
		return activity("image", "查看图片 "+i.Path, "")
	case "imageGeneration":
		return activity("image", "生成图片", "")
	case "plan":
		return activity("plan", "更新计划", i.Text)
	default:
		return nil
	}
}

// Read only the user-facing step title and the integration identity. The
// script, tab history, screenshots and arbitrary app IDs stay on the host.
func integrationActivity(raw json.RawMessage, server string) (provider.Activity, bool) {
	var call struct {
		Arguments struct{ Title string }
		Result    struct {
			Meta struct {
				Surface struct {
					Kind, BrowserFamily string
					App                 struct{ AppID string }
					History             struct{ Provider string }
				} `json:"codex/toolSurface"`
			} `json:"_meta"`
		}
	}
	if json.Unmarshal(raw, &call) != nil {
		return provider.Activity{}, false
	}
	surface := call.Result.Meta.Surface
	a := provider.Activity{Kind: "integration"}
	var family string
	switch surface.Kind {
	case "browserUse":
		a.Kind = "browser"
		family = strings.ToLower(surface.BrowserFamily)
		if family == "" {
			family = surface.History.Provider
		}
	case "computerUse":
		family = surface.App.AppID
	default:
		// A pending CUA call has no result yet. Ordinary Node scripts
		// without surface metadata must remain ordinary tool calls.
		if server != "cua_repl" {
			return provider.Activity{}, false
		}
	}
	switch family {
	case "com.apple.Safari", "safari":
		a.Detail = "Safari"
	case "com.google.Chrome", "chrome":
		a.Detail = "Chrome"
	case "com.microsoft.edgemac", "edge":
		a.Detail = "Edge"
	case "org.mozilla.firefox", "firefox":
		a.Detail = "Firefox"
	case "com.brave.Browser", "brave":
		a.Detail = "Brave"
	}
	if a.Detail != "" {
		a.Kind = "browser"
	} else if surface.Kind == "computerUse" && family == "dev.agenthub.nsgo" {
		a.Detail = "ReignHub"
	}
	title := []rune(strings.Join(strings.Fields(call.Arguments.Title), " "))
	if len(title) > 80 {
		title = append(title[:79], '…')
	}
	a.Title = string(title)
	return a, true
}

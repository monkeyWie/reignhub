package hubui

import (
	"cmp"
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
)

type referenceRead struct {
	composerDestination
	session, trigger, query, directory string
}

type referenceResult struct {
	read      referenceRead
	peers     []peerProfiles
	files     control.ComposerFiles
	targets   []control.ComposerTarget
	resources []provider.ComposerResource
	err       error
}

type referenceOption struct {
	base.SuggestItem
	ref composerReference
}

func readReferences(ctx context.Context, api API, r referenceRead) *referenceResult {
	result := &referenceResult{read: r}
	extra := Object{"fresh": true, "options": Object{"cwd": r.path}}
	var out any
	var method string
	switch r.trigger {
	case "@":
		method, out = "composer.files", &result.files
		extra["text"] = r.query
	case "#":
		method, out = "composer.targets", &result.targets
	case "$":
		method, out = "composer.resources", &result.resources
	}
	v, err := rpc(ctx, api, r.host, r.agent, r.session, method, extra)
	if err == nil {
		var data []byte
		if data, err = json.Marshal(v); err == nil {
			err = json.Unmarshal(data, out)
		}
	}
	result.err = err
	return result
}

// The editor also accepts a trigger directly after CJK text. Reject symbols
// inside addresses, shell expansions, Markdown headings and inline code.
func referenceQueryAllowed(before, trigger, query string) bool {
	if len(query) > 512 || strings.ContainsAny(query, "\r\n\t `，。！？") {
		return false
	}
	line := before[strings.LastIndexByte(before, '\n')+1:]
	if strings.Count(line, "`")%2 != 0 || strings.Count(before, "```")%2 != 0 {
		return false
	}
	if len(line) > 0 {
		ch, _ := utf8.DecodeLastRuneInString(line)
		if !unicode.IsSpace(ch) && !unicode.In(ch, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) && !strings.ContainsRune("\ufffc([{（「【，、。:：", ch) {
			return false
		}
	}
	switch trigger {
	case "#":
		return !strings.HasPrefix(query, "#") && (query == "" || query[0] < '0' || query[0] > '9')
	case "$":
		if strings.ContainsAny(query, "{}()$") || query != "" && (query[0] >= '0' && query[0] <= '9' || len(query) > 1 && query == strings.ToUpper(query) && query != strings.ToLower(query)) {
			return false
		}
		return !strings.HasPrefix(strings.TrimSpace(line), "echo ") && !strings.HasPrefix(strings.TrimSpace(line), "export ")
	}
	return true
}

func (e *referenceEditor) readKey() referenceRead {
	if !e.suggest.Open() || e.suggest.Composing() || e.field.Disabled() {
		return referenceRead{}
	}
	trigger, query := e.suggest.Trigger(), e.suggest.Query()
	if sel := e.selection.Get(); sel.Start == sel.End && !referenceQueryAllowed(e.beforeQuery(trigger, query), trigger, query) {
		return referenceRead{}
	}
	e.s.read()
	r := referenceRead{composerDestination: e.s.referenceRoute(e.home), trigger: trigger}
	if !e.home && e.s.projectDraft(e.s.selected) == nil {
		r.session = str(e.s.selected, "id")
	}
	// Targets and tools are complete catalogues. Filter locally for the life
	// of this popup. Only project file queries need a new host read.
	if trigger == "#" {
		var directory strings.Builder
		// Device Link remains independent when Agent Swarm is off.
		if r.host == control.LocalTarget {
			for _, d := range e.s.devices {
				id := str(d, "id")
				if id != control.LocalTarget && e.s.connectionReady(id) {
					directory.WriteString(id + "\x00" + choose(flag(d, "deviceLink"), "1", "0") + "\x00")
				}
			}
		}
		if e.s.swarmOff(r.host) {
			directory.WriteString("off")
		}
		for _, src := range e.s.profileSources(r.host) {
			directory.WriteString(src.id + "\x00" + src.key + "\x00" + src.name + "\x00" + choose(src.online, "1", "0") + "\x00")
		}
		r.directory = directory.String()
	}
	if trigger == "@" {
		r.query = query
	}
	return r
}

func (e *referenceEditor) picker(cx *core.Scope) core.Node {
	key := core.NewMemo(cx, e.readKey)
	cx.Effect(func() {
		if key.Get().trigger != "" {
			e.suggest.Anchor()
			cx.Untrack(e.alignPicker)
		}
	})
	result := core.NewSignal[*referenceResult](cx, nil)
	var stop context.CancelFunc
	cx.Cleanup(func() {
		if stop != nil {
			stop()
		}
	})
	cx.Effect(func() {
		r := key.Get()
		e.retry.Get()
		if stop != nil {
			stop()
		}
		result.Set(nil)
		if r.trigger == "" || r.host == "" || r.agent == "" || (r.trigger != "#" && r.path == "") {
			return
		}
		ctx, cancel := context.WithCancel(e.s.ctx)
		stop = cancel
		var sources []profileSource
		if r.trigger == "#" {
			sources = e.s.profileSources(r.host)
			for i, src := range sources {
				sources[i].cached, _ = cx.Storage().GetItem(profileCacheKey(src.id))
			}
		}
		go func() {
			if r.trigger == "@" && r.query != "" {
				select {
				case <-ctx.Done():
					return
				case <-time.After(85 * time.Millisecond):
				}
			}
			var other chan []peerProfiles
			if len(sources) > 0 {
				other = make(chan []peerProfiles, 1)
				go func() { other <- readPeerProfiles(ctx, e.s.api, r.host, sources) }()
			}
			data := readReferences(ctx, e.s.api, r)
			if ctx.Err() != nil {
				return
			}
			cx.Post(func() {
				if ctx.Err() == nil && key.GetUntracked() == r {
					if r.trigger == "#" && data.err == nil {
						e.s.cacheProfiles(r.host, data.targets)
					}
					result.Set(data)
				}
			})
			if other != nil {
				peers := <-other
				cx.Post(func() {
					if ctx.Err() != nil || key.GetUntracked() != r {
						return
					}
					for _, p := range peers {
						if p.fresh {
							e.s.cacheProfiles(p.source.id, p.targets)
						}
					}
					next := *data
					next.peers = peers
					result.Set(&next)
				})
			}
		}()
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		r := key.Get()
		if r.trigger == "" {
			return nil
		}
		data := result.Get()
		l := locales.For(cx)
		var rows []referenceOption
		var msg string
		switch {
		case len(e.s.references(e.home)) >= 64 && e.selection.Get().Start == e.selection.Get().End:
			msg = l.ReferenceLimit()
		case r.host == "" || r.agent == "" || r.trigger != "#" && r.path == "":
			msg = l.ReferenceWorkspace()
		case data == nil || data.read != r:
			msg = l.ReferenceLoading()
			// Do not let a racing Return submit the raw query before rows arrive.
			cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() {})
		case data.err != nil:
			rows = []referenceOption{{SuggestItem: base.SuggestItem{Label: l.ReferenceUnavailable(), Detail: l.NetworkRetry()}, ref: composerReference{Kind: "retry"}}}
			if r.trigger == "#" && !e.s.swarmOff(r.host) {
				query := strings.ToLower(e.suggest.Query())
				rows = append(rows, e.peerOptions(data, func(v string) bool { return strings.Contains(strings.ToLower(v), query) })...)
			}
		default:
			rows, msg = e.options(cx, data, e.suggest.Query())
		}
		if msg != "" {
			rows = append(rows, referenceOption{SuggestItem: base.SuggestItem{Label: msg, Disabled: true}})
		}
		return e.list(cx, rows)
	})
}

func (e *referenceEditor) options(cx *core.Scope, data *referenceResult, q string) ([]referenceOption, string) {
	l := locales.For(cx)
	r := data.read
	var rows []referenceOption
	query := strings.ToLower(q)
	match := func(value string) bool { return strings.Contains(strings.ToLower(value), query) }
	add := func(ref composerReference, label, detail string, disabled bool) {
		ref.Host = r.host
		rows = append(rows, referenceOption{base.SuggestItem{Label: label, Detail: detail, Disabled: disabled}, ref})
	}
	switch r.trigger {
	case "@":
		recent := e.s.recentReferences
		for _, it := range data.files.Items {
			kind, name := "file", path.Base(it.Path)
			if it.Directory {
				kind = "folder"
				name += "/"
			}
			detail := path.Dir(it.Path)
			if detail == "." {
				detail = ""
			}
			add(composerReference{Kind: kind, Label: "@" + name, Path: it.Path, Workspace: r.path}, name, detail, false)
		}
		if q == "" {
			rank := func(o referenceOption) int {
				i := slices.IndexFunc(recent, func(x composerReference) bool {
					return x.Host == r.host && x.Workspace == r.path && x.Path == o.ref.Path
				})
				if i < 0 {
					return len(recent)
				}
				return i
			}
			slices.SortStableFunc(rows, func(a, b referenceOption) int {
				if a.ref.Kind != b.ref.Kind {
					if a.ref.Kind == "folder" {
						return 1
					}
					return -1
				}
				return cmp.Compare(rank(a), rank(b))
			})
			for i, o := range rows {
				if rank(o) < len(recent) {
					rows[i].Detail = strings.TrimSuffix(l.ReferenceRecent()+" · "+o.Detail, " · ")
				}
			}
		}
		if data.files.Truncated {
			return rows, l.ReferenceMore()
		}
	case "#":
		local := r.host == control.LocalTarget && e.s.api.CanHost()
		disabled := e.s.swarmOff(r.host)
		var profiles []referenceOption
		for _, it := range data.targets {
			if disabled && it.Agent != "" {
				continue
			}
			label := it.Label
			if it.Device == control.LocalTarget {
				if r.host == control.LocalTarget {
					label = l.ReferenceLocal()
				} else {
					label = e.s.environmentName(r.host)
				}
			}
			label = cmp.Or(label, it.Device)
			if it.Profile != "" && it.Device != control.LocalTarget {
				label = e.s.environmentName(r.host) + " → " + label
			}
			if !match(strings.Join([]string{it.Name, label, it.Agent, it.AgentName, it.ModelName, it.Model}, " ")) {
				continue
			}
			if it.Profile != "" {
				ref := profileReference(it)
				ref.Host = r.host
				detail := profileDetails(l, it, label)
				profiles = append(profiles, referenceOption{base.SuggestItem{Label: it.Name, Detail: detail, Disabled: it.Offline}, ref})
			} else if it.Agent != "" {
				name := cmp.Or(it.Name, it.Agent)
				add(composerReference{Kind: "agent", Label: "#" + name + " · " + label, Target: &it}, name, label, it.Offline)
			} else if !it.Offline && (!local || e.s.connectionReady(it.Device)) {
				add(composerReference{Kind: "device", Label: "#" + label, Target: &it}, label, "Device Link", false)
			}
		}
		if !disabled {
			profiles = append(profiles, e.peerOptions(data, match)...)
		}
		if local {
			// Keep an ordinary matching Agent first for a targeted search. A
			// miss offers creation with the original spelling of the query.
			if !disabled && len(profiles) == 0 {
				create := l.SwarmCreate()
				if q != "" {
					create = l.SwarmCreateNamed(q)
				}
				action := referenceOption{base.SuggestItem{Label: create}, composerReference{Kind: "profile-create"}}
				if q == "" {
					profiles = append(profiles, action)
				} else {
					rows = append(rows, action)
				}
			}
			if q == "" || disabled && len(rows) == 0 {
				profiles = append(profiles, referenceOption{base.SuggestItem{Label: l.SwarmManage()}, composerReference{Kind: "profile-manage"}})
			}
		}
		rows = append(profiles, rows...)
		if len(rows) == 0 && len(data.targets) == 0 {
			return nil, l.ReferenceNoTargets()
		}
	case "$":
		for _, kind := range []string{"skill", "mcp", "tool"} {
			for _, it := range data.resources {
				if it.Kind != kind || !match(it.Server+" "+it.Name) {
					continue
				}
				detail, label := "Skill", "$"+it.Name
				switch kind {
				case "mcp":
					detail = "MCP"
					label = "$MCP/" + it.Name
				case "tool":
					detail = "MCP · " + it.Server
					label = "$MCP/" + it.Server + "/" + it.Name
				}
				add(composerReference{Kind: kind, Workspace: r.path, Provider: r.agent, Resource: &it, Label: label}, it.Name, detail, false)
			}
		}
		if len(data.resources) == 0 {
			return nil, l.ReferenceNoResources()
		}
	}
	if len(rows) == 0 {
		return nil, l.ReferenceEmpty()
	}
	if len(rows) > 100 {
		return rows[:100], l.ReferenceMore()
	}
	return rows, ""
}

func profileDetails(l locales.Messages, t control.ComposerTarget, device string) string {
	parts := []string{cmp.Or(t.AgentName, t.Agent), device}
	if t.Model != "" {
		parts = append(parts, (provider.Model{ID: t.Model, Name: t.ModelName}).DisplayName())
	}
	if t.Effort != "" {
		parts = append(parts, effortLabel(l, "", t.Effort, ""))
	}
	if t.Offline {
		parts = append([]string{l.ReferenceOffline()}, parts...)
	}
	return strings.Join(parts, " · ")
}

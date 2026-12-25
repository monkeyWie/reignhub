//go:build (darwin && !ios) || (linux && !android)

package clienthub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/agentcli"
	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/remote"
	"github.com/monkeyWie/reignhub/internal/store"
	"github.com/monkeyWie/reignhub/internal/syncstate"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

const delegationTarget = "https://relay.example|windows-fixture"

type delegationParent struct {
	control.Caller
	selector, cwd, model, effort string
	project                      *provider.Project
}

func (delegationParent) Path() string                       { return "In-process" }
func (delegationParent) HostFeatures() control.HostFeatures { return control.HostFeatures{} }
func (delegationParent) Close() error                       { return nil }
func (p delegationParent) Call(_ context.Context, r control.Request, out any) error {
	if (r.Session != "parent" && r.Method != "project.read") || r.Provider != "codex-app" || !r.Fresh {
		return errors.New("unexpected parent request")
	}
	var result any
	switch r.Method {
	case "transcript":
		command := "ReignHub agent run '" + delegationTarget + "' demo " + p.selector
		if p.model != "" {
			command += " --model '" + p.model + "'"
		}
		if p.effort != "" {
			command += " --effort " + p.effort
		}
		if p.selector == "" {
			command = `"ReignHub" agent match "` + delegationTarget + `" demo`
		}
		session := provider.Session{ID: "parent", CWD: p.cwd, ProjectAssigned: p.project != nil}
		if p.project != nil {
			session.Project = &provider.Project{ID: p.project.ID}
		}
		result = provider.Transcript{Session: session, Turns: []provider.Turn{{ID: "origin", Status: "inProgress", Items: []provider.Item{{Role: "tool", Type: "commandExecution", Status: "inProgress", Activities: []provider.Activity{{Kind: "command", Detail: command}}}}}}}
	case "project.read":
		var ref provider.ProjectRef
		if p.project == nil || json.Unmarshal(r.Params, &ref) != nil || ref.ID != p.project.ID {
			return errors.New("wrong parent project")
		}
		result = p.project
	case "composer.settings":
		result = []provider.ComposerControl{{ID: "permission", Kind: "permission", SelectedPermission: provider.PermissionFull}}
	case "watch":
		result = provider.StreamBatch{Epoch: "fixture"}
	default:
		return errors.New("unexpected parent method")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

type delegateFixture struct {
	pendingInput bool
	effort       *atomic.Bool
	ignoreEffort bool
	wantModel    string
	hideModel    bool
	sent         *atomic.Int32
	provider.AttachmentSender
	outputs    []provider.Attachment
	configured *atomic.Bool
	created    *atomic.Int32
	projects   []provider.Project
	want       provider.CreateOptions
	wantRoots  []string
	option     provider.ComposerChoice
	provider.Provider
	stream   *provider.EventLog
	done     *atomic.Bool
	watching chan struct{}
}

func (f delegateFixture) Watch(ctx context.Context, session, epoch string, after int64) (provider.StreamBatch, error) {
	select {
	case f.watching <- struct{}{}:
	default:
	}
	return f.stream.Watch(ctx, session, epoch, after)
}
func (f delegateFixture) Probe(ctx context.Context, session, epoch string, after int64) (provider.StreamBatch, error) {
	return f.stream.Probe(ctx, session, epoch, after)
}
func (delegateFixture) Approvals() []provider.Approval { return nil }

func (delegateFixture) Status(context.Context) provider.Status {
	return provider.Status{ID: "demo", State: "ready", Capabilities: provider.Capabilities{ProjectList: true, ProjectCreate: true, Create: true, Send: true, Usage: true, Streaming: true, ComposerSettings: true}}
}
func (f delegateFixture) Sessions(context.Context, string) (provider.SessionPage, error) {
	return provider.SessionPage{Sessions: []provider.Session{{ID: "new", ProviderID: "demo", Status: "running"}}}, nil
}
func (f delegateFixture) Projects(context.Context) ([]provider.Project, error) {
	return f.projects, nil
}
func (f delegateFixture) CreateWorkspace(_ context.Context, roots []string) (provider.Session, error) {
	f.created.Add(1)
	if !slices.Equal(roots, f.wantRoots) {
		return provider.Session{}, errors.New("incorrect subset or order")
	}
	return provider.Session{ID: "new", ProviderID: "demo", CWD: roots[0]}, nil
}
func (f delegateFixture) Create(_ context.Context, opts provider.CreateOptions) (provider.Session, error) {
	f.created.Add(1)
	if len(f.wantRoots) > 0 || opts != f.want {
		return provider.Session{}, errors.New("wrong destination workspace")
	}
	return provider.Session{ID: "new", ProviderID: "demo", Title: "Example", CWD: opts.CWD}, nil
}
func (f delegateFixture) ComposerControls(context.Context, string, string) ([]provider.ComposerControl, error) {
	mode := provider.PermissionAsk
	if f.configured.Load() {
		mode = f.option.PermissionMode
	}
	out := []provider.ComposerControl{{ID: "acp:mode", Kind: "permission", SelectedPermission: mode, Choices: []provider.ComposerChoice{{ID: "default", PermissionMode: provider.PermissionAsk}, f.option}}}
	if f.effort != nil {
		level := "low"
		if f.effort.Load() && !f.ignoreEffort {
			level = "high"
		}
		out = append(out, provider.ComposerControl{ID: "acp:thinking", Kind: "effort", Selected: level, Choices: []provider.ComposerChoice{{ID: "high"}, {ID: "low"}}})
	}
	return out, nil
}
func (f delegateFixture) ConfigureComposer(_ context.Context, id string, change provider.ComposerChange) error {
	if change.Control == "acp:thinking" && f.effort != nil && id == "new" && change.Value == "high" && change.Model == f.wantModel && !f.effort.Swap(true) {
		return nil
	}
	if id != "new" || change.Control != "acp:mode" || change.Value != f.option.ID || f.configured.Swap(true) {
		return errors.New("invalid permission change")
	}
	return nil
}
func (f delegateFixture) Models(context.Context) ([]provider.Model, error) {
	return []provider.Model{{ID: "standard", Default: true}, {ID: "specific", Name: "Requested Model"}}, nil
}
func (f delegateFixture) SessionModels(ctx context.Context, id string) ([]provider.Model, error) {
	if f.hideModel {
		return []provider.Model{{ID: "standard"}}, nil
	}
	return f.Models(ctx)
}
func (f delegateFixture) SendWithModel(ctx context.Context, id, text, model string) error {
	if f.wantModel == "" || model != f.wantModel || (f.effort != nil && !f.effort.Load()) {
		return errors.New("incorrect model")
	}
	f.sent.Add(1)
	return nil
}
func (f delegateFixture) Send(context.Context, string, string) error {
	f.sent.Add(1)
	if f.wantModel != "" {
		return errors.New("implicit model")
	}
	if !f.configured.Load() {
		return errors.New("prompt before permission change")
	}
	return nil
}
func (f delegateFixture) Transcript(context.Context, string, string) (provider.Transcript, error) {
	state := "inProgress"
	if f.done.Load() {
		state = "completed"
	} else if f.pendingInput {
		return provider.Transcript{Session: provider.Session{ID: "new"}, Turns: []provider.Turn{{ID: "turn", Status: state}}}, nil
	}
	return provider.Transcript{Session: provider.Session{ID: "new", Model: f.wantModel}, Turns: []provider.Turn{{ID: "turn", Status: state, Items: []provider.Item{{Role: "user", Text: "investigate"}, {Role: "assistant", Type: "agentMessage", Text: "success", Attachments: f.outputs}}}}}, nil
}
func (delegateFixture) Usage(_ context.Context, r provider.UsageRequest) (provider.Usage, error) {
	return provider.Usage{Plan: "Pro", NeedsRead: r.Identify, Cooldown: r.Manual}, nil
}

type delegationCase struct {
	name, selector, problem string
	option                  provider.ComposerChoice
}

func TestDelegationAcrossEncryptedRelay(t *testing.T) {
	full := provider.ComposerChoice{ID: "bypassPermissions", PermissionMode: provider.PermissionFull, FullAccess: true}
	edits := provider.ComposerChoice{ID: "acceptEdits", PermissionMode: provider.PermissionAcceptEdits}
	for _, tc := range []delegationCase{
		{"bypassPermissions", "project", "", full},
		{"acceptEdits", "project", "", edits},
		{"current", "@current", "", full},
		{"one-of-three", "", "", full},
		{"two-of-three", "", "", edits},
		{"removed-after-match", "", "No exact repository", full},
		{"no-match-device", "", "", full},
		{"device", "@device", "", edits},
		{"model-device", "@device", "", full},
		{"pending-input", "@device", "", full},
		{"effort-only", "project", "", full},
		{"effort-not-confirmed", "project", "", full},
		{"model-missing", "project", "Requested model is unavailable", full},
		{"model-changed", "project", "", full},
		{"missing", "@current", "No exact repository", full},
		{"ambiguous", "@current", "Multiple checkouts", full},
		{"unversioned", "@current", "No verifiable Git origin", full},
	} {
		t.Run(tc.name, func(t *testing.T) { testDelegationAcrossEncryptedRelay(t, tc) })
	}
}

func testDelegationAcrossEncryptedRelay(t *testing.T, tc delegationCase) {
	home, err := os.MkdirTemp("/tmp", "reign-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("CODEX_THREAD_ID", "parent")
	t.Setenv("REIGNHUB_AGENT_ORIGIN", "")
	t.Setenv("HOME", home)
	hub, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	parent := delegationParent{selector: tc.selector, cwd: t.TempDir()}
	fixture := delegateFixture{created: new(atomic.Int32), configured: new(atomic.Bool), option: tc.option, stream: provider.NewEventLog(), done: new(atomic.Bool), watching: make(chan struct{}, 1)}
	switch tc.selector {
	case "@current", "":
		checkout := func(origin string) string {
			root := t.TempDir()
			for _, name := range []string{".git", "src"} {
				if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[remote \"origin\"]\nurl = "+origin+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			return root
		}
		if tc.name != "unversioned" {
			parent.cwd = filepath.Join(checkout("git@example.org:team/repo.git"), "src")
		}
		origin := "https://example.org/team/repo"
		if tc.name == "missing" {
			origin = "https://example.org/other/repo"
		}
		dest := checkout(origin)
		fixture.want.CWD = workspace.CanonicalPath(filepath.Join(dest, "src"))
		fixture.projects = []provider.Project{{ID: "one", Roots: []string{dest}}}
		if tc.name == "ambiguous" {
			fixture.projects = append(fixture.projects, provider.Project{ID: "two", Root: checkout(origin)})
		}
		if tc.selector == "" {
			backend := checkout("git@example.org:team/backend.git")
			frontend := checkout("git@example.org:team/frontend.git")
			docs := checkout("git@example.org:team/docs.git")
			parent.cwd = backend
			parent.project = &provider.Project{ID: "local", Root: backend, Roots: []string{backend, frontend, docs}}
			remoteFront := checkout("https://example.org/team/frontend")
			fixture.projects = []provider.Project{{ID: "one", Root: remoteFront}}
			fixture.want.CWD = workspace.CanonicalPath(remoteFront)
			if tc.name == "two-of-three" {
				remoteBack := checkout("https://example.org/team/backend")
				fixture.projects = append(fixture.projects, provider.Project{ID: "two", Root: remoteBack})
				fixture.wantRoots = []string{fixture.want.CWD, workspace.CanonicalPath(remoteBack)}
			}
			if tc.name == "no-match-device" {
				fixture.projects = nil
				fixture.want.CWD = filepath.Join(home, ".reignhub", "workspace")
			}
		}
	case "@device":
		fixture.want.CWD = filepath.Join(home, ".reignhub", "workspace")
	default:
		fixture.projects = []provider.Project{{ID: "project", Name: "Fixture", Root: home}}
		fixture.want = provider.CreateOptions{ProjectID: "project", CWD: home}
	}
	fixture.sent = new(atomic.Int32)
	switch tc.name {
	case "model-device", "model-changed", "two-of-three", "pending-input":
		parent.model = "Requested Model"
		fixture.wantModel = "specific"
		fixture.pendingInput = tc.name == "pending-input"
		fixture.hideModel = tc.name == "model-changed"
		if tc.name != "two-of-three" {
			fixture.want.Model = fixture.wantModel
		}
	case "model-missing":
		parent.model = "unavailable"
	}
	switch tc.name {
	case "two-of-three", "effort-only", "effort-not-confirmed", "pending-input":
		parent.effort = "xhigh"
		fixture.effort = new(atomic.Bool)
		fixture.ignoreEffort = tc.name == "effort-not-confirmed"
	}
	hub.SetLocal(parent, "fixture")
	token := strings.Repeat("x", 32)
	server := httptest.NewServer(relay.New(token))
	defer server.Close()
	pair := remote.Pairing{Relay: "ws" + strings.TrimPrefix(server.URL, "http"), Host: relay.ID(), Key: strings.Repeat("ab", 32), RelayToken: token}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	files := assets.New(t.TempDir())
	want := bytes.Repeat([]byte("test file."), 15000)
	if tc.name == "current" {
		src := filepath.Join(t.TempDir(), "archive.zip")
		if err := os.WriteFile(src, want, 0600); err != nil {
			t.Fatal(err)
		}
		a := files.ImportFile(ctx, assets.Scope("demo", "new"), "example", src, filepath.Dir(src), false)
		if a.State != "ready" {
			t.Fatal("missing export")
		}
		fixture.outputs = []provider.Attachment{a}
	}
	hostDB, err := store.Open(filepath.Join(t.TempDir(), "host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer hostDB.Close()
	d := &control.Dispatcher{Directory: &syncstate.Index{DB: hostDB}, Assets: files, Providers: map[string]provider.Provider{"demo": fixture}}
	monitor := remote.NewHostStatus(pair.Relay)
	go remote.RunHostObserved(ctx, pair, remote.Options{RelayOnly: true}, d, monitor)
	for monitor.Snapshot().State != "connected" {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond * 10):
		}
	}
	client, err := remote.Connect(ctx, pair, remote.Options{RelayOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	hub.connections[delegationTarget] = client
	srv, err := agentcli.Start(ctx, hub, hub.DB.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	result, err := hub.Call(ctx, delegationTarget, control.Request{Method: "usage", Provider: "demo", Fresh: true, Params: json.RawMessage(`{"identify":true,"manual":true}`)})
	if err != nil || result.(map[string]any)["plan"] != "Pro" || result.(map[string]any)["needsRead"] != true || result.(map[string]any)["cooldown"] != true {
		t.Fatal("usage", err)
	}
	var b bytes.Buffer
	if tc.selector == "" {
		if agentcli.Run([]string{"match", delegationTarget, "demo"}, nil, &b) != 0 {
			t.Fatal("discovery", b.String())
		}
		var listing struct {
			Result []struct {
				State, Selector, Directory string
				Current                    bool
			}
		}
		if json.Unmarshal(b.Bytes(), &listing) != nil || len(listing.Result) != 3 || !listing.Result[0].Current || fixture.created.Load() != 0 || fixture.configured.Load() {
			t.Fatal("invalid or mutating discovery", b.String())
		}
		for i, item := range listing.Result {
			available := (i == 1 && tc.name != "no-match-device") || (i == 0 && tc.name == "two-of-three")
			if item.Directory != parent.project.Roots[i] || available != (item.State == "matched") || available != (item.Selector != "") || !available && item.State != "missing" {
				t.Fatal("incorrect matches", b.String())
			}
		}
		tc.selector = listing.Result[1].Selector
		switch tc.name {
		case "two-of-three":
			tc.selector += "," + listing.Result[0].Selector
		case "removed-after-match":
			if err := os.Remove(filepath.Join(fixture.want.CWD, ".git", "config")); err != nil {
				t.Fatal(err)
			}
		case "no-match-device":
			tc.selector = "@device"
		}
		parent.selector = tc.selector
		hub.SetLocal(parent, "fixture")
		b.Reset()
	}
	args := []string{"run", delegationTarget, "demo", tc.selector}
	if parent.model != "" {
		if agentcli.Run([]string{"models", delegationTarget, "demo"}, nil, &b) != 0 || !strings.Contains(b.String(), "Requested Model") || fixture.created.Load() != 0 {
			t.Fatal("list models", b.String())
		}
		b.Reset()
		args = append(args, "--model", parent.model)
	}
	if parent.effort != "" {
		args = append(args, "--effort", parent.effort)
	}
	code := agentcli.Run(args, strings.NewReader("investigate"), &b)
	if fixture.ignoreEffort {
		if code == 0 || !strings.Contains(b.String(), "No prompt sent") || fixture.sent.Load() != 0 || !fixture.effort.Load() {
			t.Fatal("unconfirmed effort", b.String())
		}
		return
	}
	if fixture.hideModel {
		if code == 0 || !strings.Contains(b.String(), "No prompt sent") || fixture.sent.Load() != 0 || fixture.created.Load() != 1 {
			t.Fatal("session model changed", b.String())
		}
		return
	}
	if tc.problem != "" {
		if code == 0 || !strings.Contains(b.String(), tc.problem) || fixture.created.Load() != 0 || fixture.configured.Load() {
			t.Fatal("failed to stop before creating a session", b.String())
		}
		if _, err := os.Stat(filepath.Join(home, ".reignhub", "workspace")); !os.IsNotExist(err) {
			t.Fatal("tried the device workspace on failure")
		}
		return
	}
	if code != 0 || fixture.created.Load() != 1 {
		t.Fatal(b.String())
	}
	var page provider.SessionPage
	if err := client.Call(ctx, control.Request{ID: "directory", Method: "sessions", Provider: "demo"}, &page); err != nil || len(page.Sessions) != 1 || !page.Sessions[0].Delegated {
		t.Fatal("missing child role on encrypted directory", err)
	}
	var handle struct {
		Result struct {
			Task, ParentPermission, InheritedPermission, Model, RequestedEffort, Effort string
			EffortFallback                                                              bool
		}
	}
	if json.Unmarshal(b.Bytes(), &handle) != nil || handle.Result.Model != fixture.wantModel || (fixture.wantModel != "" && fixture.sent.Load() != 1) || handle.Result.Task == "" || handle.Result.ParentPermission != "full" || handle.Result.InheritedPermission != string(tc.option.PermissionMode) || !fixture.configured.Load() {
		t.Fatal("expected a task with the confirmed child permission", b.String())
	}
	if parent.effort != "" && (handle.Result.RequestedEffort != "xhigh" || handle.Result.Effort != "high" || !handle.Result.EffortFallback || fixture.sent.Load() != 1) {
		t.Fatal("unconfirmed downgrade", b.String())
	}
	select {
	case <-fixture.watching:
	case <-ctx.Done():
		t.Fatal("no encrypted subscription")
	}
	if fixture.pendingInput {
		snapshot, err := srv.Watch(ctx, "")
		if err != nil || len(snapshot.Links) != 1 || !snapshot.Links[0].Active || snapshot.Links[0].State != "unconfirmed" {
			t.Fatal("pending first message mistaken for takeover", err, snapshot)
		}
	}
	b.Reset()
	resultCode := make(chan int, 1)
	go func() { resultCode <- agentcli.Run([]string{"wait", handle.Result.Task}, nil, &b) }()
	fixture.done.Store(true)
	fixture.stream.Publish(provider.StreamEvent{SessionID: "new", TurnID: "turn", Kind: "turn", Status: "completed"})
	if <-resultCode != 0 || !strings.Contains(b.String(), `"answer":"success"`) {
		t.Fatal("wait", b.String())
	}
	b.Reset()
	if agentcli.Run([]string{"status", handle.Result.Task}, nil, &b) != 0 || !strings.Contains(b.String(), `"answer":"success"`) {
		t.Fatal(b.String())
	}

	if parent.effort != "" {
		snapshot, err := srv.Watch(ctx, "")
		if err != nil || len(snapshot.Links) != 1 || snapshot.Links[0].State != "completed" || snapshot.Links[0].Effort != "high" || snapshot.Links[0].Model != fixture.wantModel {
			t.Fatal("wrong card settings", err, snapshot)
		}
	}
	if len(fixture.outputs) > 0 {
		var status struct {
			Result struct{ Attachments []provider.Attachment }
		}
		if json.Unmarshal(b.Bytes(), &status) != nil || len(status.Result.Attachments) != 1 || status.Result.Attachments[0].Source != "" {
			t.Fatal("missing or unsafe result")
		}
		srv.Close()
		next, err := agentcli.Start(ctx, hub, hub.DB.DB)
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		b.Reset()
		if agentcli.Run([]string{"fetch", handle.Result.Task, fixture.outputs[0].ID}, nil, &b) != 0 {
			t.Fatal(b.String())
		}
		var fetched struct {
			Result struct{ Path, Markdown string }
		}
		if json.Unmarshal(b.Bytes(), &fetched) != nil {
			t.Fatal("invalid fetch")
		}
		if got, err := os.ReadFile(fetched.Result.Path); err != nil || !bytes.Equal(got, want) {
			t.Fatal("wrong download after restart", err)
		}
		parentStore := assets.New(t.TempDir())
		message := provider.Item{ID: "result", Role: "assistant", Type: "agentMessage", Text: fetched.Result.Markdown}
		scope := assets.Scope("codex-app", "parent")
		parentStore.ExportMessageLinks(ctx, scope, t.TempDir(), "new-turn", &message, nil)
		if len(message.Attachments) != 1 || message.Attachments[0].Name != "archive.zip" || message.Attachments[0].Inline || message.Attachments[0].SHA256 != assets.Hash(want) {
			t.Fatal("missing ordinary parent file")
		}
		if _, err := parentStore.Handle(ctx, scope, "attachment.read", assets.Params{ID: message.Attachments[0].ID, Offset: assets.ChunkSize}); err != nil {
			t.Fatal("parent could not download its selected file", err)
		}
	}
}

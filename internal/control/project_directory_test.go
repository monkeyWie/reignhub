package control

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

type projectHost struct{ provider.Provider }

func (projectHost) Status(context.Context) provider.Status {
	return provider.Status{State: "ready", Capabilities: provider.Capabilities{Create: true}}
}

func TestProjectDirectoriesUseHostPathsAndMutationReceipts(t *testing.T) {
	root := t.TempDir()
	for i := range 140 {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("project-%03d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	writes := 0
	d := Dispatcher{Providers: map[string]provider.Provider{"a": projectHost{}}, Execute: func(r Request, run func() Response) Response { writes++; return run() }}
	call := func(remote bool, method, path, name, cursor string) Response {
		params, _ := json.Marshal(map[string]string{"path": path, "name": name})
		r := Request{ID: "test", Provider: "a", Method: method, Cursor: cursor, Params: params}
		if remote {
			return d.HandleRemote(WithRemoteIdentity(t.Context(), "paired"), r)
		}
		return d.HandleRequest(t.Context(), r)
	}
	for _, remote := range []bool{true, false} {
		seen := map[string]bool{}
		cursor := ""
		for {
			out := call(remote, "directory.list", root, "", cursor)
			var page workspace.FolderPage
			if out.Error != "" || json.Unmarshal(out.Result, &page) != nil || page.Path != root || page.Parent != filepath.Dir(root) {
				t.Fatal(out)
			}
			for _, f := range page.Folders {
				if f.Name == "file" || f.Path != filepath.Join(root, f.Name) || seen[f.Path] {
					t.Fatal("invalid entry", f)
				}
				seen[f.Path] = true
			}
			cursor = page.NextCursor
			if cursor == "" {
				break
			}
		}
		if len(seen) != 140 || writes != 0 {
			t.Fatal(len(seen), writes)
		}
	}
	if v := call(true, "directory.create", root, "new", ""); v.Error != "" || writes != 1 {
		t.Fatal(v)
	}
	if st, err := os.Stat(filepath.Join(root, "new")); err != nil || !st.IsDir() {
		t.Fatal("folder missing")
	}
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	t.Setenv("USERPROFILE", hostHome)
	for _, remote := range []bool{true, false} {
		result := call(remote, "directory.workspace", "", "", "")
		var folder workspace.Folder
		if result.Error != "" || json.Unmarshal(result.Result, &folder) != nil || folder.Path != filepath.Join(hostHome, ".reignhub", "workspace") {
			t.Fatal("wrong default host directory", result)
		}
		if info, err := os.Stat(folder.Path); err != nil || !info.IsDir() {
			t.Fatal("default directory unavailable", err)
		}
	}
	for _, invalid := range []string{"..", "../outside", ".", "a/b", "new"} {
		if out := call(true, "directory.create", root, invalid, ""); out.Error == "" {
			t.Fatal("accepted", invalid)
		}
	}
	if r := call(true, "directory.list", filepath.Join(root, "file"), "", ""); r.Error == "" {
		t.Fatal("listed regular file")
	}
	if r := call(true, "directory.list", "relative", "", ""); r.Error == "" {
		t.Fatal("listed relative path")
	}
}

type matchHost struct {
	provider.Provider
	projects []provider.Project
	err      error
	created  []provider.CreateOptions
	redirect string
}

func (*matchHost) Status(context.Context) provider.Status {
	return provider.Status{State: "ready", Capabilities: provider.Capabilities{Create: true, ProjectList: true}}
}
func (h *matchHost) Projects(context.Context) ([]provider.Project, error) {
	return h.projects, h.err
}
func (h *matchHost) Create(_ context.Context, o provider.CreateOptions) (provider.Session, error) {
	h.created = append(h.created, o)
	if h.redirect != "" {
		o.CWD = h.redirect
	}
	return provider.Session{ID: "new", CWD: o.CWD}, nil
}

func TestMatchedCreationUsesOnlyTheUniqueDirectoryAcrossAgents(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[remote \"origin\"]\nurl = https://example.org/team/repo.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var resolver workspace.Resolver
	params, err := json.Marshal(ProjectMatch{Keys: []string{resolver.CheckoutKey(root)}})
	if err != nil {
		t.Fatal(err)
	}
	target := new(matchHost)
	owner := &matchHost{projects: []provider.Project{{ID: "pair", Roots: []string{t.TempDir(), root}}, {ID: "duplicate", Root: root}}}
	writes := 0
	d := Dispatcher{Providers: map[string]provider.Provider{"codex-app": owner, "zcode": target}, Execute: func(r Request, run func() Response) Response {
		writes++
		if r.ReceiptOwner != "remote:paired" {
			t.Fatal("missing mutation receipt owner")
		}
		return run()
	}}
	req := Request{Method: "session.createMatched", Provider: "zcode", ID: "1", Params: params}
	run := func() Response { return d.HandleRemote(WithRemoteIdentity(t.Context(), "paired"), req) }
	req.Method = "project.match"
	if out := run(); out.Error != "" || string(out.Result) != `["matched"]` || writes != 0 || len(target.created) != 0 || !CancellableRead(req.Method) {
		t.Fatal("discovery affected sessions or exposed a destination path", out)
	}
	req.Method = "session.createMatched"
	if out := run(); out.Error != "" || writes != 1 || len(target.created) != 1 || target.created[0] != (provider.CreateOptions{CWD: workspace.CanonicalPath(root)}) || len(owner.created) != 0 {
		t.Fatal("wrong destination or inherited unrelated roots", out)
	}
	req.ID = "2"
	req.Options.CWD = t.TempDir()
	if run().Error == "" {
		t.Fatal("accepted a caller-supplied directory")
	}
	req.ID, req.Options = "3", provider.CreateOptions{}
	owner.err = provider.ErrUnavailable
	if out := run(); out.Code != ProjectUnavailable {
		t.Fatal("accepted an unreadable project catalogue", out)
	}
	req.ID = "4"
	d.ProviderEnabled = func(id string) bool { return id == "zcode" }
	if out := run(); out.Code != ProjectMissing || len(target.created) != 1 {
		t.Fatal("used a disabled Agent or created a session on failure", out)
	}
	req.ID = "5"
	d.ProviderEnabled = nil
	owner.err = nil
	target.redirect = t.TempDir()
	if out := run(); out.Code != ProjectUnconfirmed || len(target.created) != 2 {
		t.Fatal("accepted redirected session", out)
	}
}

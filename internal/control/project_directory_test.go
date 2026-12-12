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

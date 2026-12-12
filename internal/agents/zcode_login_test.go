package agents

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func serveZCodeLoginFixture(t *testing.T) {
	dir := os.Getenv("REIGN_ZCODE_FIXTURE_DIR")
	store := newZCodeCredentialStore(os.Getenv(zcodeDataDirEnv))
	if store.path != os.Getenv("ZCODE_CREDENTIALS_FILE") || store.secretPath() != os.Getenv("ZCODE_CREDENTIAL_SECRET_FILE") || os.Getenv(zcodePersonalEnv) != filepath.Join(filepath.Dir(store.path), "provider_config.json") {
		t.Fatal("unexpected login destinations")
	}
	if _, err := os.Stat(filepath.Join(dir, "cancel-login")); err == nil {
		return
	}
	fmt.Println("Open this URL to sign in:\nhttps://example.invalid/authorize")
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, "authorized")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "plan-denied")); err == nil {
				fmt.Fprintln(os.Stderr, "project_token_disabled")
				os.Exit(1)
			}
			token, err := store.cipher(context.Background(), "encrypt", "fixture-access-token")
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(store.path, mustJSON(map[string]string{"oauth:zai:access_token": token}), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "config-error-after-save")); err == nil {
				os.Exit(1)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for fixture authorization")
}

func TestZCodePrivateLoginAndSharedDirectory(t *testing.T) {
	f := newZCodeFixture(t, "cancel-login")
	p := f.p
	p.def.Args = append(p.def.Args, "app-server")
	if !UseZCodeLogin(p) {
		t.Fatal("login was not configured")
	}
	api := newZCodeFakeAPI(t)
	p.zcodeLogin.token.origin = func(string) string { return api.url }
	ctx := f.ctx()
	if !p.Status(ctx).NeedsAuthorization {
		t.Fatal("the Desktop account satisfied the private login")
	}
	if _, err := os.Stat(filepath.Dir(p.zcodeLogin.store.path)); !os.IsNotExist(err) {
		t.Fatal("discovery initialized the login store")
	}
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	id := f.directory()
	if _, err := p.Authorize(ctx); err == nil {
		t.Fatal("cancelled CLI reported success")
	}
	f.unmark("cancel-login")
	for range 2 {
		url, err := p.Authorize(ctx)
		if err != nil || url != "https://example.invalid/authorize" {
			t.Fatalf("login link: %v", err)
		}
	}
	if stage := p.Status(ctx).AuthorizationState; stage != "waiting" {
		t.Fatalf("pending approval: %s", stage)
	}
	f.write(filepath.Join(f.dir, "plan-denied"), "")
	f.write(filepath.Join(f.dir, "authorized"), "")
	eventually(t, func() bool { return p.Status(ctx).AuthorizationState == "planFailed" })
	if !p.Status(ctx).NeedsAuthorization {
		t.Fatal("failed approval hid retry")
	}
	f.unmark("plan-denied")
	f.write(filepath.Join(f.dir, "config-error-after-save"), "")
	if _, err := p.Authorize(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		login, err := p.zcodeLogin.token.savedBusiness(ctx, "fixture-access-token")
		return err == nil && login.Token == "business-fixture-access-token" && !p.Status(ctx).NeedsAuthorization && p.Status(ctx).AuthorizationState == ""
	})
	if got := f.directory(); got != id {
		t.Fatalf("directory ID changed after login")
	}
	data, err := os.ReadFile(filepath.Join(f.v2, zcodeCredentialsFile))
	if err != nil || string(data) != `{"oauth:zai:access_token":"enc:v2:os:opaque","zcodejwttoken":"enc:v2:os:opaque"}` {
		t.Fatal("Desktop credentials changed")
	}
}

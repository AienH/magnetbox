package settings

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"magnetbox/internal/config"
	"magnetbox/internal/store"
)

func newTestService(t *testing.T, cfg *config.Config) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "settings.db"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc, err := Load(context.Background(), st, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func TestLoadRequiresPasswordWhenAuthEnabled(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "settings.db"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, err = Load(context.Background(), st, &config.Config{
		AuthUsername: "admin",
		AuthPassword: "",
		AllowNoAuth:  false,
	}, slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("expected an empty password to be rejected when auth is enabled")
	}
}

func TestCredentialsSurviveRestartAndUpdate(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "settings.db"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	first, err := Load(ctx, st, &config.Config{
		AuthUsername: "admin",
		AuthPassword: "bootstrap",
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if user, pass := first.Credentials(); user != "admin" || pass != "bootstrap" {
		t.Fatalf("unexpected bootstrap credentials %q/%q", user, pass)
	}

	newName, newPass := "owner", "changed-in-ui"
	view, err := first.Update(ctx, Update{Username: &newName, Password: &newPass})
	if err != nil {
		t.Fatal(err)
	}
	if view.Username != newName || !view.PasswordSet {
		t.Fatalf("unexpected view: %+v", view)
	}

	// A restart with no MB_PASSWORD must keep the password stored in SQLite.
	second, err := Load(ctx, st, &config.Config{AuthUsername: "admin", AuthPassword: ""}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if user, pass := second.Credentials(); user != newName || pass != newPass {
		t.Fatalf("persisted credentials not restored: %q/%q", user, pass)
	}
}

func TestUpdateKeepsPasswordWhenBlank(t *testing.T) {
	svc, _ := newTestService(t, &config.Config{AuthUsername: "admin", AuthPassword: "secret"})
	blank := ""
	if _, err := svc.Update(context.Background(), Update{Password: &blank}); err != nil {
		t.Fatal(err)
	}
	if _, pass := svc.Credentials(); pass != "secret" {
		t.Fatalf("blank update cleared the password: %q", pass)
	}
}

func TestProxySettingsNormalizeAndPersist(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "settings.db"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	svc, err := Load(ctx, st, &config.Config{
		AuthUsername: "admin",
		AuthPassword: "secret",
		ProxyEnabled: true,
		ProxyURL:     "127.0.0.1:7890",
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.Proxy(); !got.Enabled || got.URL != "http://127.0.0.1:7890" {
		t.Fatalf("proxy not normalized: %+v", got)
	}

	disabled := false
	url := "socks5://proxy.local:1080"
	view, err := svc.Update(ctx, Update{ProxyEnabled: &disabled, ProxyURL: &url})
	if err != nil {
		t.Fatal(err)
	}
	if view.Proxy.Enabled || view.Proxy.URL != url {
		t.Fatalf("unexpected proxy view: %+v", view.Proxy)
	}

	reloaded, err := Load(ctx, st, &config.Config{
		AuthUsername: "admin",
		AuthPassword: "not-used",
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Proxy(); got.Enabled || got.URL != url {
		t.Fatalf("proxy setting not restored from SQLite: %+v", got)
	}
}

func TestProxyViewExposesBootstrapDefault(t *testing.T) {
	svc, _ := newTestService(t, &config.Config{
		AuthUsername: "admin",
		AuthPassword: "secret",
		ProxyEnabled: true,
		ProxyURL:     "127.0.0.1:7890",
	})
	if got := svc.View().Proxy.DefaultURL; got != "http://127.0.0.1:7890" {
		t.Fatalf("default proxy URL = %q, want normalized bootstrap address", got)
	}

	svc2, _ := newTestService(t, &config.Config{AuthUsername: "admin", AuthPassword: "secret"})
	if got := svc2.View().Proxy.DefaultURL; got != defaultProxyURLFallback {
		t.Fatalf("default proxy URL = %q, want %q", got, defaultProxyURLFallback)
	}
}

func TestUpdateRejectsMissingProxyURL(t *testing.T) {
	svc, _ := newTestService(t, &config.Config{AuthUsername: "admin", AuthPassword: "secret"})
	enabled := true
	if _, err := svc.Update(context.Background(), Update{ProxyEnabled: &enabled}); err == nil {
		t.Fatal("expected an enabled proxy without a URL to be rejected")
	}
}

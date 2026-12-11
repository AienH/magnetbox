// Package settings owns the mutable subset of runtime configuration managed from
// the web UI: login credentials and the outbound HTTP(S) proxy. Values are kept
// in memory for fast reads and mirrored to the SQLite settings table so they
// survive restarts. Environment variables only seed an empty database.
package settings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"magnetbox/internal/config"
	"magnetbox/internal/netx"
	"magnetbox/internal/store"
)

const (
	keyUsername     = "auth_username"
	keyPassword     = "auth_password"
	keyProxyEnabled = "proxy_enabled"
	keyProxyURL     = "proxy_url"

	// defaultProxyURLFallback matches the docker-compose service used by this
	// deployment when MB_PROXY_URL is not provided at all.
	defaultProxyURLFallback = "http://xray:8118"
)

// ProxyView is the wire representation of the proxy switch and endpoint.
// DefaultURL is the bootstrap address from MB_PROXY_URL, used by the UI when
// the user asks to restore the direct-connection defaults.
type ProxyView struct {
	Enabled    bool   `json:"enabled"`
	URL        string `json:"url"`
	DefaultURL string `json:"defaultUrl"`
}

// View is returned by the settings API. The password itself is never exposed;
// PasswordSet tells the UI whether one has been configured.
type View struct {
	Username    string    `json:"username"`
	PasswordSet bool      `json:"passwordSet"`
	AuthEnabled bool      `json:"authEnabled"`
	NoAuth      bool      `json:"noAuth"`
	Proxy       ProxyView `json:"proxy"`
}

// Update is a partial settings update. Nil fields are left unchanged; an empty
// password string also means "keep the current password".
type Update struct {
	Username     *string `json:"username"`
	Password     *string `json:"password"`
	ProxyEnabled *bool   `json:"proxyEnabled"`
	ProxyURL     *string `json:"proxyUrl"`
}

type runtimeSettings struct {
	username string
	password string
	proxy    netx.ProxyConfig
}

// Service provides lock-free reads and serialised updates of the mutable settings.
type Service struct {
	st          *store.Store
	log         *slog.Logger
	allowNoAuth bool
	// defaultProxyURL is the bootstrap endpoint (MB_PROXY_URL). Reset in the UI
	// returns to this address with the proxy switch turned off.
	defaultProxyURL string
	mu              sync.Mutex
	cur             atomic.Pointer[runtimeSettings]
}

// Load reads the persisted settings, falling back to the environment-provided
// bootstrap values, and validates the effective proxy configuration.
func Load(ctx context.Context, st *store.Store, cfg *config.Config, log *slog.Logger) (*Service, error) {
	cur := &runtimeSettings{
		username: strings.TrimSpace(cfg.AuthUsername),
		password: cfg.AuthPassword,
		proxy: netx.ProxyConfig{
			Enabled: cfg.ProxyEnabled,
			URL:     strings.TrimSpace(cfg.ProxyURL),
		},
	}
	if cur.username == "" {
		cur.username = "admin"
	}

	if v, ok, err := st.GetSetting(ctx, keyUsername); err != nil {
		return nil, fmt.Errorf("读取登录账号设置: %w", err)
	} else if ok && strings.TrimSpace(v) != "" {
		cur.username = strings.TrimSpace(v)
	}
	if v, ok, err := st.GetSetting(ctx, keyPassword); err != nil {
		return nil, fmt.Errorf("读取登录密码设置: %w", err)
	} else if ok {
		cur.password = v
	}
	if v, ok, err := st.GetSetting(ctx, keyProxyEnabled); err != nil {
		return nil, fmt.Errorf("读取代理开关设置: %w", err)
	} else if ok {
		cur.proxy.Enabled = v == "true" || v == "1"
	}
	if v, ok, err := st.GetSetting(ctx, keyProxyURL); err != nil {
		return nil, fmt.Errorf("读取代理地址设置: %w", err)
	} else if ok {
		cur.proxy.URL = strings.TrimSpace(v)
	}

	if cur.proxy.URL != "" {
		u, err := netx.NormalizeProxyURL(cur.proxy.URL)
		if err != nil {
			return nil, fmt.Errorf("代理设置无效: %w", err)
		}
		cur.proxy.URL = u.String()
	}
	if cur.proxy.Enabled && cur.proxy.URL == "" {
		return nil, errors.New("代理已启用但未配置代理地址")
	}
	if !cfg.AllowNoAuth && cur.password == "" {
		return nil, errors.New("登录密码为空：请设置 MB_PASSWORD，或先在已登录状态下通过系统设置修改密码")
	}

	defaultProxy := strings.TrimSpace(cfg.ProxyURL)
	if defaultProxy == "" {
		defaultProxy = defaultProxyURLFallback
	}
	if u, err := netx.NormalizeProxyURL(defaultProxy); err == nil {
		defaultProxy = u.String()
	}

	s := &Service{st: st, log: log, allowNoAuth: cfg.AllowNoAuth, defaultProxyURL: defaultProxy}
	s.cur.Store(cur)

	// Persist the bootstrap values so subsequent edits from the UI have a stable
	// database source of truth.
	if err := s.persist(ctx, cur); err != nil {
		return nil, fmt.Errorf("保存初始系统设置: %w", err)
	}
	if cur.proxy.Enabled {
		log.Info("outbound HTTP proxy enabled", "url", RedactProxy(cur.proxy.URL))
	} else {
		log.Info("outbound HTTP proxy disabled; downloads connect directly")
	}
	return s, nil
}

// View returns the public snapshot of the current settings.
func (s *Service) View() View {
	cur := s.cur.Load()
	return View{
		Username:    cur.username,
		PasswordSet: cur.password != "",
		AuthEnabled: !s.allowNoAuth,
		NoAuth:      s.allowNoAuth,
		Proxy:       ProxyView{Enabled: cur.proxy.Enabled, URL: cur.proxy.URL, DefaultURL: s.defaultProxyURL},
	}
}

// Credentials returns the active login username and password.
func (s *Service) Credentials() (username, password string) {
	cur := s.cur.Load()
	return cur.username, cur.password
}

// Proxy returns the active outbound proxy setting for downloads and search.
func (s *Service) Proxy() netx.ProxyConfig {
	return s.cur.Load().proxy
}

// HTTPProxy is the net/http-compatible callback for the current proxy setting.
func (s *Service) HTTPProxy(*http.Request) (*url.URL, error) {
	return netx.HTTPProxyURL(s.Proxy())
}

// Update validates and applies a partial settings change, then persists it.
func (s *Service) Update(ctx context.Context, in Update) (View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur := *s.cur.Load()

	if in.Username != nil {
		username := strings.TrimSpace(*in.Username)
		if username == "" {
			return View{}, errors.New("登录账号不能为空")
		}
		if utf8.RuneCountInString(username) > 128 {
			return View{}, errors.New("登录账号不能超过 128 个字符")
		}
		cur.username = username
	}
	if in.Password != nil && *in.Password != "" {
		if utf8.RuneCountInString(*in.Password) > 1024 {
			return View{}, errors.New("登录密码不能超过 1024 个字符")
		}
		cur.password = *in.Password
	}
	if in.ProxyEnabled != nil {
		cur.proxy.Enabled = *in.ProxyEnabled
	}
	if in.ProxyURL != nil {
		cur.proxy.URL = strings.TrimSpace(*in.ProxyURL)
	}
	if cur.proxy.URL != "" {
		u, err := netx.NormalizeProxyURL(cur.proxy.URL)
		if err != nil {
			return View{}, err
		}
		cur.proxy.URL = u.String()
	}
	if cur.proxy.Enabled && cur.proxy.URL == "" {
		return View{}, errors.New("启用代理前请填写代理地址，例如 http://127.0.0.1:7890")
	}

	if err := s.persist(ctx, &cur); err != nil {
		return View{}, fmt.Errorf("保存系统设置失败: %w", err)
	}
	s.cur.Store(&cur)
	s.log.Info("system settings updated", "username", cur.username,
		"proxyEnabled", cur.proxy.Enabled, "proxyURL", RedactProxy(cur.proxy.URL))
	return s.View(), nil
}

// RedactProxy keeps credentials out of log lines while preserving the host and
// port needed to diagnose connectivity.
func RedactProxy(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := netx.NormalizeProxyURL(raw)
	if err != nil {
		return "<invalid>"
	}
	return u.Redacted()
}

func (s *Service) persist(ctx context.Context, cur *runtimeSettings) error {
	return s.st.SetSettings(ctx, map[string]string{
		keyUsername:     cur.username,
		keyPassword:     cur.password,
		keyProxyEnabled: fmt.Sprint(cur.proxy.Enabled),
		keyProxyURL:     cur.proxy.URL,
	})
}

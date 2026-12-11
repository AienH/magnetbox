package netx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// ProxyConfig is the runtime-configurable outbound proxy setting. When Enabled
// is false every connection goes direct; when true the configured URL is used
// for every HTTP(S) request, with no silent direct fallback.
type ProxyConfig struct {
	Enabled bool
	URL     string
}

// NormalizeProxyURL validates a proxy address and adds the conventional
// "http://" scheme when the user omitted it. Supported schemes are http,
// https, socks5 and socks5h (the latter two only make sense for TCP dialing).
func NormalizeProxyURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("代理地址不能为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("代理地址无效: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("不支持的代理协议 %q（可用 http、https、socks5）", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("代理地址缺少主机名")
	}
	if u.Port() == "" {
		return nil, errors.New("代理地址缺少端口")
	}
	return u, nil
}

// endpoint returns the parsed proxy URL, or nil when the proxy is disabled.
func (p ProxyConfig) endpoint() (*url.URL, error) {
	if !p.Enabled {
		return nil, nil
	}
	return NormalizeProxyURL(p.URL)
}

// HTTPProxyURL is the net/http Proxy callback for the current setting. HTTP and
// HTTPS proxies are returned so net/http can issue CONNECT / absolute-form
// requests; SOCKS5 is handled by the dialer instead.
func HTTPProxyURL(p ProxyConfig) (*url.URL, error) {
	u, err := p.endpoint()
	if err != nil || u == nil {
		return nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u, nil
	default:
		return nil, nil
	}
}

// NewProxyDialer builds a dial function that consults resolve for every
// connection. It dials directly when the proxy is disabled, through SOCKS5 when
// one is configured, and directly to the proxy endpoint for HTTP proxies (the
// calling http.Transport then performs the proxy handshake).
//
// Unlike the legacy FallbackDialer there is deliberately no direct fallback
// while the proxy is enabled: a configured proxy is authoritative.
func NewProxyDialer(resolve func() ProxyConfig) func(ctx context.Context, network, addr string) (net.Conn, error) {
	direct := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		u, err := resolve().endpoint()
		if err != nil {
			return nil, err
		}
		if u == nil {
			return direct.DialContext(ctx, network, addr)
		}
		switch strings.ToLower(u.Scheme) {
		case "socks5", "socks5h":
			var auth *proxy.Auth
			if u.User != nil {
				password, _ := u.User.Password()
				auth = &proxy.Auth{User: u.User.Username(), Password: password}
			}
			dialer, err := proxy.SOCKS5("tcp", u.Host, auth, direct)
			if err != nil {
				return nil, fmt.Errorf("初始化 SOCKS5 代理失败: %w", err)
			}
			if cd, ok := dialer.(proxy.ContextDialer); ok {
				return cd.DialContext(ctx, network, addr)
			}
			return dialer.Dial(network, addr)
		case "http", "https":
			// The transport connects to the proxy itself through this dialer and
			// then negotiates CONNECT/absolute-form.
			return direct.DialContext(ctx, network, addr)
		default:
			return nil, fmt.Errorf("不支持的代理协议 %q", u.Scheme)
		}
	}
}

// NewProxyTransport builds the single HTTP transport used for direct links,
// torrent metadata, HTTP trackers and search. The proxy decision is evaluated
// per request, so changing it in System Settings takes effect immediately.
func NewProxyTransport(resolve func() ProxyConfig) *http.Transport {
	return &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			return HTTPProxyURL(resolve())
		},
		DialContext:           NewProxyDialer(resolve),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConnsPerHost:   64,
		ForceAttemptHTTP2:     true,
	}
}

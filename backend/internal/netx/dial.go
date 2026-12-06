// Package netx holds small networking helpers shared across magnetbox.
package netx

import (
	"context"
	"fmt"
	"net"
	"time"

	"golang.org/x/net/proxy"
)

// FallbackDialer dials through a SOCKS5 proxy first and retries directly when
// the proxy is unreachable. This keeps outbound traffic working (HTTP tracker
// announces, search, torrent-file downloads, peer connections) even if the
// proxy sidecar or the upstream node is down, without a hard dependency on it.
//
// Destination-aware splitting (domestic direct vs foreign proxied) is done by
// the proxy itself, not here: every connection first goes to the proxy, which
// decides the exit path based on geo rules.
type FallbackDialer struct {
	direct       *net.Dialer
	socks        proxy.Dialer
	proxyTimeout time.Duration
	socksOnly    bool
}

// NewFallbackDialer builds a dialer for socksAddr ("host:port"). An empty
// address yields a dialer that always connects directly.
func NewFallbackDialer(socksAddr string) *FallbackDialer {
	d := &FallbackDialer{
		direct:       &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second},
		proxyTimeout: 8 * time.Second,
	}
	if socksAddr != "" {
		if s, err := proxy.SOCKS5("tcp", socksAddr, nil, d.direct); err == nil {
			d.socks = s
		}
	}
	return d
}

// SocksOnly disables the direct fallback. When the proxy cannot be reached the
// dial fails instead of leaking the connection past the proxy.
func (d *FallbackDialer) SocksOnly() *FallbackDialer {
	d.socksOnly = true
	return d
}

// DialContext implements the signature expected by http.Transport and the
// BitTorrent tracker dialer.
func (d *FallbackDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if d.socks == nil {
		if d.socksOnly {
			return nil, fmt.Errorf("socks5 proxy not configured for %s", addr)
		}
		return d.direct.DialContext(ctx, network, addr)
	}
	attempt := ctx
	var cancel context.CancelFunc
	if d.proxyTimeout > 0 {
		attempt, cancel = context.WithTimeout(ctx, d.proxyTimeout)
	}
	conn, err := dialSocks(attempt, d.socks, network, addr)
	if cancel != nil {
		cancel()
	}
	if err == nil {
		return conn, nil
	}
	if d.socksOnly {
		return nil, err
	}
	// The proxy is unreachable or refused this destination; try the direct path
	// so the app keeps working without the sidecar.
	return d.direct.DialContext(ctx, network, addr)
}

func dialSocks(ctx context.Context, d proxy.Dialer, network, addr string) (net.Conn, error) {
	if cd, ok := d.(proxy.ContextDialer); ok {
		return cd.DialContext(ctx, network, addr)
	}
	return d.Dial(network, addr)
}

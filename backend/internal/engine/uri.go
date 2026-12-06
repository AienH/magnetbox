package engine

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

var infoHashRe = regexp.MustCompile(`^[a-fA-F0-9]{40}([a-fA-F0-9]{24})?$`)

// classify decides whether a link is a BitTorrent resource or a plain HTTP download.
func classify(uri string) string {
	switch {
	case strings.HasPrefix(uri, "magnet:?"):
		return KindBT
	case isInfoHash(uri):
		return KindBT
	case isHTTPURL(uri) && looksLikeTorrentURL(uri):
		return KindBT
	}
	return KindHTTP
}

// isInfoHash matches a bare v1 (40 hex) or v2 (64 hex) infohash.
func isInfoHash(s string) bool { return infoHashRe.MatchString(strings.TrimSpace(s)) }

// isHTTPURL reports whether the string is an http(s) URL with a host.
func isHTTPURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// looksLikeTorrentURL heuristically recognises links that point at a .torrent file.
func looksLikeTorrentURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return false
	}
	if strings.HasSuffix(strings.ToLower(u.Path), ".torrent") {
		return true
	}
	q := strings.ToLower(u.RawQuery)
	return strings.Contains(q, "type=torrent") || strings.Contains(q, "format=torrent")
}

func contextWithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

func errgroupWithContext(ctx context.Context) (*errgroup.Group, context.Context) {
	g, gctx := errgroup.WithContext(ctx)
	// Note: SetLimit(0) would mean "zero concurrent goroutines" and block forever; never call it.
	return g, gctx
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// baseName is the last path element of a URL path, used for display fallbacks.
func baseName(p string) string {
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return ""
	}
	return filepath.Base(p)
}

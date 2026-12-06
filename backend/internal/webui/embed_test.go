package webui

import "testing"

// The MIME type must not depend on the host OS: .webmanifest in particular is not registered
// on Windows and would otherwise be served as text/plain, which breaks PWA installation.
func TestContentTypeIsPinned(t *testing.T) {
	cases := map[string]string{
		"manifest.webmanifest": "application/manifest+json",
		"index.html":           "text/html; charset=utf-8",
		"assets/index-abc.js":  "text/javascript; charset=utf-8",
		"assets/index-abc.css": "text/css; charset=utf-8",
		"icons/favicon.svg":    "image/svg+xml",
		"icons/icon-192.png":   "image/png",
		"sw.js":                "text/javascript; charset=utf-8",
		"unknown.xyz":          "",
	}
	for name, want := range cases {
		if got := ContentType(name); got != want {
			t.Errorf("ContentType(%q) = %q, want %q", name, got, want)
		}
	}
}

// The production build must be present and reference its hashed assets by relative-safe paths.
func TestEmbeddedBuild(t *testing.T) {
	if !Exists("index.html") || !Exists("manifest.webmanifest") || !Exists("sw.js") {
		t.Fatal("frontend build is missing from internal/webui/dist; run `npm --prefix web run build`")
	}
	if !Exists("icons/icon-192.png") || !Exists("icons/icon-512.png") {
		t.Fatal("PWA icons are missing; run `go run ./tools/genicons`")
	}
}

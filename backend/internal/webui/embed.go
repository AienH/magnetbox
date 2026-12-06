// Package webui embeds the compiled frontend so the whole product ships as one binary.
package webui

import (
	"embed"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var embedded embed.FS

var dist fs.FS

// contentTypes pins the MIME types of the build output. Relying on the OS registry (Windows)
// or /etc/mime.types would make .webmanifest and friends come back as text/plain.
var contentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json; charset=utf-8",
	".webmanifest": "application/manifest+json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".webp":        "image/webp",
	".gif":         "image/gif",
	".ico":         "image/x-icon",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".wasm":        "application/wasm",
	".txt":         "text/plain; charset=utf-8",
}

func init() {
	var err error
	dist, err = fs.Sub(embedded, "dist")
	if err != nil {
		panic("webui: embedding dist: " + err.Error())
	}
}

// Exists reports whether a file with that name is part of the build.
func Exists(name string) bool {
	data, err := fs.ReadFile(dist, name)
	return err == nil && len(data) > 0
}

// ContentType returns the MIME type the handler will use for a file name ("" when unknown).
func ContentType(name string) string {
	return contentTypes[strings.ToLower(path.Ext(name))]
}

// Serve writes an embedded file with caching validators handled by http.ServeContent.
func Serve(w http.ResponseWriter, r *http.Request, name string) {
	f, err := dist.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, "unsupported file", http.StatusInternalServerError)
		return
	}
	if ct := ContentType(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, name, st.ModTime(), rs)
}

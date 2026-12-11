package api

import (
	"encoding/xml"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"magnetbox/internal/stream"
)

// This file implements the small read-only WebDAV subset PotPlayer and other
// desktop players need: OPTIONS, PROPFIND, GET and HEAD. It deliberately does
// not implement PUT/MKCOL/DELETE — uploads and moves go through the REST API.

type davMultistatus struct {
	XMLName   xml.Name      `xml:"D:multistatus"`
	XmlnsD    string        `xml:"xmlns:D,attr"`
	Responses []davResponse `xml:"D:response"`
}

type davResponse struct {
	Href     string        `xml:"D:href"`
	Propstat []davPropstat `xml:"D:propstat"`
}

type davPropstat struct {
	Prop   davProp `xml:"D:prop"`
	Status string  `xml:"D:status"`
}

type davProp struct {
	DisplayName   string          `xml:"D:displayname"`
	ResourceType  davResourceType `xml:"D:resourcetype"`
	ContentLength int64           `xml:"D:getcontentlength"`
	LastModified  string          `xml:"D:getlastmodified"`
	ContentType   string          `xml:"D:getcontenttype,omitempty"`
}

type davResourceType struct {
	Collection *struct{} `xml:"D:collection,omitempty"`
}

// handleWebDAV is mounted outside the cookie-auth group; desktop players use
// HTTP Basic with the same credentials as the web UI.
func (s *Server) handleWebDAV(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.AllowNoAuth {
		user, pass, ok := r.BasicAuth()
		expectedUser, expectedPass := s.settings.Credentials()
		if !ok || user != expectedUser || !verifyPassword(expectedPass, pass) {
			w.Header().Set("WWW-Authenticate", `Basic realm="magnetbox", charset="UTF-8"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	rel := strings.TrimPrefix(r.URL.Path, "/webdav/")
	abs, err := s.safePath(rel, true)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("DAV", "1,2")
		w.Header().Set("Allow", "OPTIONS, PROPFIND, GET, HEAD")
		w.WriteHeader(http.StatusNoContent)
	case "PROPFIND":
		s.webdavPropfind(w, r, abs, rel)
	case http.MethodGet, http.MethodHead:
		s.webdavGet(w, r, abs)
	default:
		w.Header().Set("Allow", "OPTIONS, PROPFIND, GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) webdavPropfind(w http.ResponseWriter, r *http.Request, abs, rel string) {
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "not found", http.StatusNotFound)
		} else {
			http.Error(w, "stat failed", http.StatusInternalServerError)
		}
		return
	}
	depth := r.Header.Get("Depth")
	if depth == "" {
		depth = "infinity"
	}
	ms := davMultistatus{XmlnsD: "DAV:"}
	ms.Responses = append(ms.Responses, s.davResponseFor(abs, rel, info))
	if info.IsDir() && depth != "0" {
		entries, err := os.ReadDir(abs)
		if err != nil {
			http.Error(w, "read dir failed", http.StatusInternalServerError)
			return
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") || name == "hls" {
				continue
			}
			childAbs := filepath.Join(abs, name)
			childRel := name
			if rel != "" {
				childRel = strings.TrimSuffix(rel, "/") + "/" + name
			}
			ci, err := os.Stat(childAbs)
			if err != nil {
				continue
			}
			ms.Responses = append(ms.Responses, s.davResponseFor(childAbs, childRel, ci))
		}
	}
	body, err := xml.Marshal(ms)
	if err != nil {
		http.Error(w, "encode failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(body)
}

func (s *Server) davResponseFor(abs, rel string, info os.FileInfo) davResponse {
	href := "/webdav/"
	if rel != "" {
		href += escapeRelPath(rel)
	}
	if info.IsDir() && !strings.HasSuffix(href, "/") {
		href += "/"
	}
	prop := davProp{
		DisplayName:   info.Name(),
		ContentLength: info.Size(),
		LastModified:  info.ModTime().UTC().Format(http.TimeFormat),
	}
	if info.IsDir() {
		prop.ResourceType.Collection = &struct{}{}
		prop.ContentType = "httpd/unix-directory"
	} else {
		prop.ContentType = contentTypeFor(abs, info.Name())
	}
	return davResponse{
		Href: href,
		Propstat: []davPropstat{{
			Prop:   prop,
			Status: "HTTP/1.1 200 OK",
		}},
	}
}

func contentTypeFor(abs, name string) string {
	f, err := os.Open(abs)
	if err != nil {
		return "application/octet-stream"
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	return http.DetectContentType(buf[:n])
}

func (s *Server) webdavGet(w http.ResponseWriter, r *http.Request, abs string) {
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "not found", http.StatusNotFound)
		} else {
			http.Error(w, "stat failed", http.StatusInternalServerError)
		}
		return
	}
	if info.IsDir() {
		http.Error(w, "is a directory", http.StatusForbidden)
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		http.Error(w, "open failed", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", contentTypeFor(abs, info.Name()))
	// Serve through ServeRange so the pacing cap applies: a raw ServeContent can
	// push an 11 GB file at full NIC speed and hard-reset the board.
	stream.ServeRange(w, r, f, info.Size(), contentTypeFor(abs, info.Name()))
}

// webdavPing is a tiny reachability probe used by the frontend settings page.
func (s *Server) handleWebdavPing(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true,
		"url":     "/webdav/",
		"time":    time.Now().Unix(),
	})
}

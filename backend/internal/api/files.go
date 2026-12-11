package api

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"magnetbox/internal/apperr"
	"magnetbox/internal/engine"
	"magnetbox/internal/store"
)

// trashDirName is the hidden directory inside DownloadDir that receives deleted
// resources. Keeping it under the same filesystem makes os.Rename atomic.
const trashDirName = ".trash"

// newID returns a random opaque identifier used for trash records.
func newID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err == nil {
		return hex.EncodeToString(buf)
	}
	return fmt.Sprintf("%016x", os.Getpid()) + fmt.Sprintf("%08x", time.Now().UnixNano())
}

// downloadRoot returns the absolute download directory.
func (s *Server) downloadRoot() (string, error) {
	return filepath.Abs(s.cfg.DownloadDir)
}

// safePath resolves a client-supplied path relative to the download root and
// rejects traversal, absolute paths and the root itself.
func (s *Server) safePath(rel string, allowRoot bool) (string, error) {
	root, err := s.downloadRoot()
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(filepath.ToSlash(rel), "/") {
		return "", apperr.BadRequest("invalid_path", "路径必须是相对路径")
	}
	clean := filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
	r, err := filepath.Rel(root, clean)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) {
		return "", apperr.BadRequest("invalid_path", "路径越界")
	}
	if !allowRoot && (r == "." || r == "") {
		return "", apperr.BadRequest("invalid_path", "不能操作根目录")
	}
	// Hidden management directories are never client-addressable.
	// A resolved "." is the download root itself and is allowed when requested.
	if r != "." {
		first := strings.Split(filepath.ToSlash(r), "/")[0]
		if first == trashDirName || strings.HasPrefix(first, ".") || first == "hls" {
			return "", apperr.BadRequest("invalid_path", "系统目录不可访问")
		}
	}
	return clean, nil
}

// relPath converts an absolute path back into a slash-separated relative path.
func (s *Server) relPath(abs string) (string, error) {
	root, err := s.downloadRoot()
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", apperr.BadRequest("invalid_path", "路径越界")
	}
	return filepath.ToSlash(rel), nil
}

func (s *Server) trashRoot() (string, error) {
	root, err := s.downloadRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, trashDirName), nil
}

// isInside reports whether child is within parent (both absolute).
func isInside(parent, child string) bool {
	r, err := filepath.Rel(parent, child)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(os.PathSeparator))
}

// trashJSON is the wire representation of a recycled resource.
type trashJSON struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	IsDir     bool      `json:"isDir"`
	DeletedAt time.Time `json:"deletedAt"`
	ExpireAt  time.Time `json:"expireAt"`
}

func (s *Server) toTrashJSON(t store.TrashItem) trashJSON {
	shown := t.OriginalPath
	if root, err := s.downloadRoot(); err == nil {
		if rel, err := filepath.Rel(root, t.OriginalPath); err == nil &&
			rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			shown = filepath.ToSlash(rel)
		}
	}
	name := t.Name
	if name == "" {
		name = filepath.Base(shown)
	}
	return trashJSON{
		ID: t.ID, Name: name, Path: shown, Size: t.Size, IsDir: t.IsDir,
		DeletedAt: t.DeletedAt, ExpireAt: t.ExpireAt,
	}
}

// handleTrashDelete moves a file or folder into the trash instead of deleting it
// outright. The record keeps the original path so it can be restored later.
func (s *Server) handleTrashDelete(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	if rel == "" {
		rel = chi.URLParam(r, "path")
	}
	abs, err := s.safePath(rel, false)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			s.respondError(w, r, apperr.NotFound("path_not_found", "文件不存在"))
		} else {
			s.respondError(w, r, err)
		}
		return
	}
	trashRoot, err := s.trashRoot()
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := os.MkdirAll(trashRoot, 0o755); err != nil {
		s.respondError(w, r, err)
		return
	}
	id := newID()
	dest := filepath.Join(trashRoot, id)
	if info.IsDir() {
		dest = filepath.Join(trashRoot, id+"_dir")
	}
	if err := os.Rename(abs, dest); err != nil {
		s.respondError(w, r, apperr.Conflict("move_failed", "移入回收站失败").WithCause(err))
		return
	}
	now := time.Now()
	rec := store.TrashItem{
		ID: id, OriginalPath: abs, TrashPath: dest, Name: info.Name(),
		Size: info.Size(), IsDir: info.IsDir(),
		DeletedAt: now, ExpireAt: now.Add(time.Duration(s.cfg.TrashTTLDays) * 24 * time.Hour),
	}
	// Find the owning task, if any, so restoring can refresh the library view.
	for _, snap := range s.mg.List(false) {
		if snap.ID != "" && (abs == snap.SavePath || isInside(snap.SavePath, abs)) {
			rec.TaskID = snap.ID
			break
		}
	}
	if err := s.st.InsertTrash(r.Context(), rec); err != nil {
		// Roll back the filesystem move so nothing is orphaned.
		_ = os.Rename(dest, abs)
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toTrashJSON(rec))
}

type mkdirRequest struct {
	Path string `json:"path"`
}

// handleMkdir creates a folder inside the download directory.
func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req mkdirRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	abs, err := s.safePath(req.Path, false)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		s.respondError(w, r, err)
		return
	}
	rel, err := s.relPath(abs)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": rel})
}

type moveRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// handleMove moves a resource to a folder. `to` may be a folder (the file name is
// preserved) or a complete destination path.
func (s *Server) handleMove(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req moveRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	src, err := s.safePath(req.From, false)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	// The destination may be the download root itself; only the source is
	// forbidden from referring to the root.
	dst, err := s.safePath(req.To, true)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if info, err := os.Stat(dst); err == nil && info.IsDir() {
		dst = filepath.Join(dst, filepath.Base(src))
	}
	if src == dst {
		s.respondError(w, r, apperr.BadRequest("same_path", "源路径与目标路径相同"))
		return
	}
	// Refuse to overwrite an existing entry. Before this check os.Rename silently
	// replaced a same-named file, which could destroy data on a mis-typed rename.
	if info, err := os.Lstat(dst); err == nil {
		if info.IsDir() {
			dst = filepath.Join(dst, filepath.Base(src))
			if src == dst {
				s.respondError(w, r, apperr.BadRequest("same_path", "源路径与目标路径相同"))
				return
			}
			if _, err := os.Lstat(dst); err == nil {
				s.respondError(w, r, apperr.Conflict("target_exists", "目标文件已存在"))
				return
			}
		} else {
			s.respondError(w, r, apperr.Conflict("target_exists", "目标文件已存在"))
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := os.Rename(src, dst); err != nil {
		s.respondError(w, r, apperr.Conflict("move_failed", "移动失败").WithCause(err))
		return
	}
	rel, err := s.relPath(dst)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": rel})
}

// handleFolders lists selectable folders for the move/upload dialogs.
func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request) {
	root, err := s.downloadRoot()
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	folders := []string{}
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p == root {
			return nil
		}
		base := d.Name()
		if strings.HasPrefix(base, ".") || base == "hls" {
			return filepath.SkipDir
		}
		rel, err := s.relPath(p)
		if err == nil {
			folders = append(folders, rel)
		}
		return nil
	})
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	sort.Strings(folders)
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

// linkResponse bundles every way a player can open one library file.
type linkResponse struct {
	Name         string `json:"name"`
	SMB          string `json:"smb,omitempty"`
	PotPlayer    string `json:"potplayer"`
	WebDAV       string `json:"webdav"`
	WebDAVAuthed string `json:"webdavAuthed,omitempty"` // WebDAV URL with credentials for mobile players
	Share        string `json:"share,omitempty"`
}

// handleLinks builds smb://, potplayer:// and WebDAV URLs for a library entry.
func (s *Server) handleLinks(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	abs, err := s.safePath(rel, false)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if _, err := os.Stat(abs); err != nil {
		s.respondError(w, r, apperr.NotFound("path_not_found", "文件不存在"))
		return
	}
	share := r.URL.Query().Get("share")
	if share == "" {
		if len(s.cfg.SambaShares) > 0 {
			share = s.cfg.SambaShares[0]
		} else {
			share = "media"
		}
	}
	if !shareTokenValid(share) {
		s.respondError(w, r, apperr.BadRequest("invalid_share", "共享名无效"))
		return
	}
	escaped := escapeRelPath(rel)
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	webdav := scheme + "://" + r.Host + "/webdav/" + escaped
	webdavAuthed := ""
	authUser, authPass := s.settings.Credentials()
	if !s.cfg.AllowNoAuth && authUser != "" {
		// UserPassword escapes ":" and "@" as well, so passwords such as
		// "p@ss:word" stay inside the userinfo component for strict URL parsers.
		webdavAuthed = scheme + "://" + url.UserPassword(authUser, authPass).String() + "@" + r.Host + "/webdav/" + escaped
	}
	resp := linkResponse{
		Name: filepath.Base(abs), WebDAV: webdav, WebDAVAuthed: webdavAuthed, Share: share,
		PotPlayer: "potplayer://" + webdav,
	}
	if s.cfg.SambaHost != "" {
		userinfo := ""
		if s.cfg.SambaUser != "" {
			if s.cfg.SambaPass != "" {
				userinfo = url.UserPassword(s.cfg.SambaUser, s.cfg.SambaPass).String()
			} else {
				userinfo = url.User(s.cfg.SambaUser).String()
			}
			userinfo += "@"
		}
		resp.SMB = "smb://" + userinfo + s.cfg.SambaHost + "/" + url.PathEscape(share) + "/" + escaped
		resp.PotPlayer = "potplayer://" + resp.SMB
	}
	writeJSON(w, http.StatusOK, resp)
}

func shareTokenValid(s string) bool {
	if s == "" || len(s) > 128 || strings.ContainsAny(s, `/\\:@?%`) {
		return false
	}
	for _, c := range s {
		if c < 0x20 {
			return false
		}
	}
	return true
}

// escapeRelPath escapes each segment of a relative path for use in a URL.
func escapeRelPath(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// handleStrm downloads a .strm file that points a local player at this resource.
func (s *Server) handleStrm(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	links, err := s.buildLinks(r, rel)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	target := links.WebDAV
	if links.SMB != "" {
		target = links.SMB
	}
	name := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel)) + ".strm"
	w.Header().Set("Content-Type", "application/octet-stream; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(target + "\n"))
}

// buildLinks is the non-HTTP-writer counterpart of handleLinks.
func (s *Server) buildLinks(r *http.Request, rel string) (linkResponse, error) {
	abs, err := s.safePath(rel, false)
	if err != nil {
		return linkResponse{}, err
	}
	if _, err := os.Stat(abs); err != nil {
		return linkResponse{}, apperr.NotFound("path_not_found", "文件不存在")
	}
	return s.buildLinksForRel(r, rel, abs)
}

// buildLinksForRel builds links from an already-validated relative+absolute path pair.
// Unlike buildLinks it does not require the file to exist on disk yet (useful for
// in-progress torrent files whose on-disk allocation hasn't started).
func (s *Server) buildLinksForRel(r *http.Request, rel, abs string) (linkResponse, error) {
	share := r.URL.Query().Get("share")
	if share == "" {
		if len(s.cfg.SambaShares) > 0 {
			share = s.cfg.SambaShares[0]
		} else {
			share = "media"
		}
	}
	if !shareTokenValid(share) {
		return linkResponse{}, apperr.BadRequest("invalid_share", "共享名无效")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	webdav := scheme + "://" + r.Host + "/webdav/" + escapeRelPath(rel)
	webdavAuthed := ""
	authUser, authPass := s.settings.Credentials()
	if !s.cfg.AllowNoAuth && authUser != "" {
		webdavAuthed = scheme + "://" + url.UserPassword(authUser, authPass).String() + "@" + r.Host + "/webdav/" + escapeRelPath(rel)
	}
	out := linkResponse{Name: filepath.Base(abs), WebDAV: webdav, WebDAVAuthed: webdavAuthed, Share: share, PotPlayer: "potplayer://" + webdav}
	if s.cfg.SambaHost != "" {
		userinfo := ""
		if s.cfg.SambaUser != "" {
			if s.cfg.SambaPass != "" {
				userinfo = url.UserPassword(s.cfg.SambaUser, s.cfg.SambaPass).String()
			} else {
				userinfo = url.User(s.cfg.SambaUser).String()
			}
			userinfo += "@"
		}
		out.SMB = "smb://" + userinfo + s.cfg.SambaHost + "/" + url.PathEscape(share) + "/" + escapeRelPath(rel)
		out.PotPlayer = "potplayer://" + out.SMB
	}
	return out, nil
}

// handleSambaShares reports the configured Samba shares.
func (s *Server) handleSambaShares(w http.ResponseWriter, r *http.Request) {
	shares := make([]map[string]any, 0, len(s.cfg.SambaShares))
	for _, name := range s.cfg.SambaShares {
		uri := ""
		if s.cfg.SambaHost != "" {
			uri = "smb://" + s.cfg.SambaHost + "/" + url.PathEscape(name)
		}
		shares = append(shares, map[string]any{"name": name, "uri": uri})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host": s.cfg.SambaHost, "configured": s.cfg.SambaHost != "", "shares": shares,
	})
}

// handleSambaLink mirrors handleLinks but is exposed under the samba namespace.
func (s *Server) handleSambaLink(w http.ResponseWriter, r *http.Request) {
	links, err := s.buildLinks(r, r.URL.Query().Get("path"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, links)
}

// libraryRef looks up a task reference for a library path; used by upload so the
// returned item is indistinguishable from a discovered download.
func (s *Server) libraryRef(abs string) (taskID string, fileIndex int, taskName string) {
	for _, snap := range s.mg.List(true) {
		if snap.Kind == engine.KindHTTP && abs == snap.SavePath {
			return snap.ID, 0, snap.Name
		}
	}
	return "", 0, ""
}

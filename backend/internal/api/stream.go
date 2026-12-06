package api

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"magnetbox/internal/apperr"
	"magnetbox/internal/engine"
	"magnetbox/internal/stream"
)

type mediaResponse struct {
	File     engine.FileInfo  `json:"file"`
	Media    *stream.MediaInfo `json:"media"`
	Decision stream.Decision  `json:"decision"`
	RawURL   string           `json:"rawUrl"`
}

type openHLSRequest struct {
	StartTime float64 `json:"startTime"`
}

type hlsResponse struct {
	SessionID   string `json:"sessionId"`
	PlaylistURL string `json:"playlistUrl"`
}

// handleLibraryMedia probes a library file by relative path and returns playback info.
func (s *Server) handleLibraryMedia(w http.ResponseWriter, r *http.Request) {
	abs, err := s.safeLibraryPath(r.URL.Query().Get("path"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if strings.HasSuffix(strings.ToLower(abs), ".part") {
		s.respondError(w, r, apperr.BadRequest("file_incomplete", "文件尚未下载完成"))
		return
	}
	mi, dec, err := s.sm.InspectPath(r.Context(), abs)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	name := filepath.Base(abs)
	st, serr := os.Stat(abs)
	var size int64
	if serr == nil {
		size = st.Size()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"file": map[string]any{
			"index": 0, "path": name, "size": size, "completed": size, "selected": true,
			"media": engine.MediaKind(name),
		},
		"media":    mi,
		"decision": dec,
		"rawUrl":   fmt.Sprintf("/api/library/raw?path=%s", url.PathEscape(r.URL.Query().Get("path"))),
	})
}

// handleLibraryHLS starts an HLS remux session for a library file by its relative path,
// without requiring an active torrent task.
func (s *Server) handleLibraryHLS(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req struct {
		Path      string  `json:"path"`
		StartTime float64 `json:"startTime"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	abs, err := s.safeLibraryPath(req.Path)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if req.StartTime != req.StartTime || req.StartTime < 0 || req.StartTime > 1e7 {
		req.StartTime = 0
	}
	sess, err := s.sm.OpenSessionFromPath(r.Context(), abs, req.StartTime)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, hlsResponse{
		SessionID:   sess.ID,
		PlaylistURL: fmt.Sprintf("/api/stream/%s/index.m3u8", sess.ID),
	})
}

// handleLibraryRaw serves a library file with byte-range support for direct play.
func (s *Server) handleLibraryRaw(w http.ResponseWriter, r *http.Request) {
	pathParam := r.URL.Query().Get("path")
	abs, err := s.safeLibraryPath(pathParam)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	// Refuse .part files: they are still being written by the download engine.
	// Playing them via the filesystem path would cause indefinitely-blocking reads
	// that can stall the server's I/O queue and trigger a hardware watchdog reset.
	if strings.HasSuffix(strings.ToLower(abs), ".part") {
		s.respondError(w, r, apperr.BadRequest("file_incomplete", "文件尚未下载完成，请等待下载结束后再播放"))
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		s.respondError(w, r, apperr.NotFound("file_not_found", "文件不存在"))
		return
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		f.Close()
		s.respondError(w, r, apperr.NotFound("file_not_found", "文件不存在"))
		return
	}
	stream.ServeRange(w, r, f, info.Size(), stream.ContentTypeFor(abs))
}

// safeLibraryPath resolves a client-supplied relative path under the download directory.
func (s *Server) safeLibraryPath(rel string) (string, error) {
	if rel == "" {
		return "", apperr.BadRequest("invalid_path", "路径不能为空")
	}
	root, err := filepath.Abs(s.cfg.DownloadDir)
	if err != nil {
		return "", apperr.Internal("bad_root", "下载目录无效").WithCause(err)
	}
	if filepath.IsAbs(rel) {
		return "", apperr.BadRequest("invalid_path", "路径必须是相对路径")
	}
	clean := filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
	r, err := filepath.Rel(root, clean)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) {
		return "", apperr.BadRequest("invalid_path", "路径越界")
	}
	return clean, nil
}

func (s *Server) handleMediaInfo(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	idx, err := fileIndexParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	snap := t.Snapshot(true)
	var file engine.FileInfo
	for _, f := range snap.Files {
		if f.Index == idx {
			file = f
			break
		}
	}
	if file.Path == "" && snap.Kind == engine.KindHTTP && idx == 0 && snap.Name != "" {
		file = engine.FileInfo{Index: 0, Path: snap.Name, Size: snap.TotalSize, Completed: snap.CompletedSize,
			Selected: true, Media: engine.MediaKind(snap.Name)}
	}
	if file.Path == "" {
		s.respondError(w, r, apperr.NotFound("file_not_found", "文件不存在"))
		return
	}
	mi, dec, err := s.sm.Inspect(r.Context(), t.ID, idx)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mediaResponse{
		File: file, Media: mi, Decision: dec,
		RawURL: fmt.Sprintf("/api/tasks/%s/files/%d/raw", t.ID, idx),
	})
}

// handleRaw streams a task file with byte-range support (direct play / browser download).
func (s *Server) handleRaw(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	idx, err := fileIndexParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	src, err := s.sm.OpenRaw(r.Context(), t.ID, idx)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", urlEscape(src.Name)))
	}
	stream.ServeRange(w, r, src.Reader, src.Size, stream.ContentTypeFor(src.Name))
}

// handleTaskFileLinks builds WebDAV/SMB/potplayer links for a task file (any state).
func (s *Server) handleTaskFileLinks(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	idx, err := fileIndexParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	abs, err := s.mg.TaskFileDiskPath(t.ID, idx)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	rel, err := s.relPath(abs)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	// Use buildLinksForRel (no os.Stat) so the WebDAV URL is returned even
	// while the file is still being downloaded.
	links, err := s.buildLinksForRel(r, rel, abs)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, links)
}

// handleInternalRaw is the loopback-only endpoint ffmpeg and ffprobe read from.
func (s *Server) handleInternalRaw(w http.ResponseWriter, r *http.Request) {
	if !s.sm.ValidToken(r.Header.Get("X-MB-Token")) {
		s.respondError(w, r, apperr.Forbidden("invalid_token", "forbidden"))
		return
	}
	id := chi.URLParam(r, "id")
	if id == "" || len(id) > 64 || !isTokenLike(id) {
		s.respondError(w, r, apperr.BadRequest("invalid_task_id", "任务 ID 无效"))
		return
	}
	idx, err := fileIndexParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	src, err := s.sm.OpenRaw(r.Context(), id, idx)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	stream.ServeRange(w, r, src.Reader, src.Size, stream.ContentTypeFor(src.Name))
}

// handleOpenHLS starts a remux session for a file and returns the playlist URL.
func (s *Server) handleOpenHLS(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	idx, err := fileIndexParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	var req openHLSRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			s.respondError(w, r, err)
			return
		}
	}
	if req.StartTime != req.StartTime || req.StartTime < 0 || req.StartTime > 1e7 { // NaN, negative or absurd
		req.StartTime = 0
	}
	sess, err := s.sm.OpenSession(r.Context(), stream.OpenRequest{TaskID: t.ID, FileIndex: idx, StartTime: req.StartTime})
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, hlsResponse{
		SessionID:   sess.ID,
		PlaylistURL: fmt.Sprintf("/api/stream/%s/index.m3u8", sess.ID),
	})
}

func sessionIDParam(r *http.Request) (string, error) {
	id := chi.URLParam(r, "sid")
	if id == "" || len(id) > 64 || !isTokenLike(id) {
		return "", apperr.BadRequest("invalid_session", "会话 ID 无效")
	}
	return id, nil
}

// handleStreamPing keeps a playback session alive.
func (s *Server) handleStreamPing(w http.ResponseWriter, r *http.Request) {
	id, err := sessionIDParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if !s.sm.Ping(id) {
		s.respondError(w, r, apperr.NotFound("session_not_found", "播放会话已结束"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleStreamClose stops a playback session and frees its cache.
func (s *Server) handleStreamClose(w http.ResponseWriter, r *http.Request) {
	id, err := sessionIDParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	s.sm.CloseSession(id)
	w.WriteHeader(http.StatusNoContent)
}

// handleStreamFile serves the HLS playlist, init segment and media segments.
func (s *Server) handleStreamFile(w http.ResponseWriter, r *http.Request) {
	id, err := sessionIDParam(r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	name := chi.URLParam(r, "name")
	if name == "" {
		// The static /index.m3u8 route has no {name} parameter: fall back to the URL's last segment.
		name = path.Base(r.URL.Path)
	}
	if err := s.sm.ServeFile(w, r, id, name); err != nil {
		s.respondError(w, r, err)
	}
}

func urlEscape(s string) string {
	return url.PathEscape(s)
}

package api

import (
	"context"
	"net/http"
	"os"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/config"
	"magnetbox/internal/engine"
	"magnetbox/internal/logging"
	"magnetbox/internal/settings"
)

type limitsRequest struct {
	Download int64 `json:"download"`
	Upload   int64 `json:"upload"`
}

type pathsInfo struct {
	Data     string `json:"data"`
	Download string `json:"download"`
	Cache    string `json:"cache"`
}

// storageInfo describes the filesystem behind the download directory so the UI
// can show real free space and warn before a large upload fills the disk.
type storageInfo struct {
	Path      string `json:"path"`
	Total     int64  `json:"total"`
	Free      int64  `json:"free"`
	Used      int64  `json:"used"`
	Available bool   `json:"available"`
}

// trashInfo summarises the recycle bin so the storage card can offer a cleanup.
type trashInfo struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

type systemInfo struct {
	Version        string       `json:"version"`
	StartedAt      time.Time    `json:"startedAt"`
	Uptime         string       `json:"uptime"`
	Stats          engine.Stats `json:"stats"`
	Paths          pathsInfo    `json:"paths"`
	Storage        storageInfo  `json:"storage"`
	Trash          trashInfo    `json:"trash"`
	UploadMaxBytes int64        `json:"uploadMaxBytes"`
	UploadThrottle int64        `json:"uploadThrottle"`
	FfmpegPath     string       `json:"ffmpegPath"`
	Trackers       []string     `json:"trackers"`
	DHT            bool         `json:"dht"`
	UPnP           bool         `json:"upnp"`
	TorrentPort    int          `json:"torrentPort"`
	AuthEnabled    bool         `json:"authEnabled"`
	LogFile        string       `json:"logFile"`
	LogLevel       string       `json:"logLevel"`
	LogFormat      string       `json:"logFormat"`
	Stream         streamPolicy `json:"stream"`
}

type streamPolicy struct {
	HEVC              bool  `json:"hevc"`
	AllowTranscode    bool  `json:"allowTranscode"`
	HLSSegmentSeconds int   `json:"hlsSegmentSeconds"`
	ReadaheadBytes    int64 `json:"readaheadBytes"`
}

// handleHealth is the liveness probe: the process is up and serving.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReady is the readiness probe: database reachable and ffmpeg available.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.st.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "degraded", "reason": "database"})
		return
	}
	if _, err := os.Stat(s.cfg.FfmpegPath); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "degraded", "reason": "ffmpeg"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// handleSystemInfo returns the runtime summary shown on the status page.
func (s *Server) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	storage := storageInfo{Path: s.cfg.DownloadDir}
	if total, free, err := diskStats(s.cfg.DownloadDir); err == nil {
		used := total - free
		if used < 0 {
			used = 0
		}
		storage.Total, storage.Free, storage.Used, storage.Available = total, free, used, true
	}
	trash := trashInfo{}
	if count, bytes, err := s.st.TrashStats(r.Context()); err == nil {
		trash.Count, trash.Bytes = count, bytes
	}
	info := systemInfo{
		Version: config.Version, StartedAt: s.started, Uptime: time.Since(s.started).Round(time.Second).String(),
		Stats: s.mg.Stats(), Paths: pathsInfo{Data: s.cfg.DataDir, Download: s.cfg.DownloadDir, Cache: s.cfg.CacheDir},
		Storage: storage, Trash: trash,
		UploadMaxBytes: s.cfg.UploadMaxBytes, UploadThrottle: s.cfg.UploadThrottle,
		FfmpegPath: s.cfg.FfmpegPath, Trackers: s.cfg.Trackers, DHT: s.cfg.DHT, UPnP: s.cfg.UPnP, TorrentPort: s.cfg.TorrentPort,
		AuthEnabled: !s.cfg.AllowNoAuth,
		LogFile:     s.cfg.LogFile, LogLevel: s.cfg.LogLevel, LogFormat: s.cfg.LogFormat,
		Stream: streamPolicy{
			HEVC: s.cfg.StreamHEVC, AllowTranscode: s.cfg.AllowTranscode,
			HLSSegmentSeconds: s.cfg.HLSSegmentSeconds, ReadaheadBytes: s.cfg.ReadaheadBytes,
		},
	}
	writeJSON(w, http.StatusOK, info)
}

// handleGetSettings returns the editable account and proxy configuration.
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settings.View())
}

// handleUpdateSettings applies a partial account/proxy update. An empty or
// omitted password keeps the current one; the password is never returned.
func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req settings.Update
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	view, err := s.settings.Update(r.Context(), req)
	if err != nil {
		s.respondError(w, r, apperr.BadRequest("invalid_settings", err.Error()))
		return
	}
	s.log.Info("system settings changed", "requestId", logging.RequestID(r.Context()), "remote", remoteIP(r))
	writeJSON(w, http.StatusOK, view)
}

// handleSetLimits changes the global bandwidth limits (bytes per second, 0 = unlimited).
func (s *Server) handleSetLimits(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req limitsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	if req.Download < 0 || req.Upload < 0 || req.Download > 1<<40 || req.Upload > 1<<40 {
		s.respondError(w, r, apperr.BadRequest("invalid_limit", "限速值无效"))
		return
	}
	limits, err := s.mg.SetLimits(req.Download, req.Upload)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, limits)
}

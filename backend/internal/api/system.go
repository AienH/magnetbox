package api

import (
	"context"
	"net/http"
	"os"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/config"
	"magnetbox/internal/engine"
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

type systemInfo struct {
	Version     string        `json:"version"`
	StartedAt   time.Time     `json:"startedAt"`
	Uptime      string        `json:"uptime"`
	Stats       engine.Stats  `json:"stats"`
	Paths       pathsInfo     `json:"paths"`
	FfmpegPath  string        `json:"ffmpegPath"`
	Trackers    []string      `json:"trackers"`
	DHT         bool          `json:"dht"`
	TorrentPort int           `json:"torrentPort"`
	AuthEnabled bool          `json:"authEnabled"`
	Stream      streamPolicy  `json:"stream"`
}

type streamPolicy struct {
	HEVC            bool   `json:"hevc"`
	AllowTranscode  bool   `json:"allowTranscode"`
	HLSSegmentSeconds int  `json:"hlsSegmentSeconds"`
	ReadaheadBytes  int64  `json:"readaheadBytes"`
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
	info := systemInfo{
		Version: config.Version, StartedAt: s.started, Uptime: time.Since(s.started).Round(time.Second).String(),
		Stats: s.mg.Stats(), Paths: pathsInfo{Data: s.cfg.DataDir, Download: s.cfg.DownloadDir, Cache: s.cfg.CacheDir},
		FfmpegPath: s.cfg.FfmpegPath, Trackers: s.cfg.Trackers, DHT: s.cfg.DHT, TorrentPort: s.cfg.TorrentPort,
		AuthEnabled: !s.cfg.AllowNoAuth,
		Stream: streamPolicy{
			HEVC: s.cfg.StreamHEVC, AllowTranscode: s.cfg.AllowTranscode,
			HLSSegmentSeconds: s.cfg.HLSSegmentSeconds, ReadaheadBytes: s.cfg.ReadaheadBytes,
		},
	}
	writeJSON(w, http.StatusOK, info)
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

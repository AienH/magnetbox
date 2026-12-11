package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"magnetbox/internal/apperr"
	"magnetbox/internal/config"
	"magnetbox/internal/engine"
	"magnetbox/internal/netx"
	"magnetbox/internal/settings"
	"magnetbox/internal/store"
	"magnetbox/internal/stream"
	"magnetbox/internal/translate"
	"magnetbox/internal/webui"
)

// Server owns the HTTP router and its collaborators.
type Server struct {
	cfg      *config.Config
	log      *slog.Logger
	st       *store.Store
	mg       *engine.Manager
	sm       *stream.Service
	settings *settings.Service
	tr       *translate.Service
	search   *http.Client
	limiter  *loginLimiter
	// proxyTestSem caps concurrent outbound proxy probes; it also keeps one
	// authenticated session from tying up the process with slow dials.
	proxyTestSem chan struct{}
	started      time.Time
	http         *http.Server
	bgCancel     context.CancelFunc
	// uploadOnce/uploadStore hold in-flight resumable upload sessions.
	uploadOnce  sync.Once
	uploadStore *uploadSessionStore
}

// New wires the HTTP layer.
func New(cfg *config.Config, st *store.Store, mg *engine.Manager, sm *stream.Service, set *settings.Service, log *slog.Logger) *Server {
	bgCtx, cancel := context.WithCancel(context.Background())
	tr := translate.New(cfg.YoudaoAppID, cfg.YoudaoKey, 0)
	s := &Server{
		cfg: cfg, log: log, st: st, mg: mg, sm: sm, settings: set, tr: tr,
		search: &http.Client{
			Transport: netx.NewProxyTransport(set.Proxy),
			Timeout:   15 * time.Second,
		},
		limiter: newLoginLimiter(), proxyTestSem: make(chan struct{}, 2), started: time.Now(), bgCancel: cancel,
	}
	s.startMaintenance(bgCtx)
	return s
}

// Handler builds the full route table.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.requestID)
	r.Use(s.accessLog)
	r.Use(s.recoverer)
	r.Use(s.securityHeaders)
	r.Use(s.cors)

	// Public endpoints.
	r.Get("/api/health", s.handleHealth)
	r.Get("/api/ready", s.handleReady)
	r.Get("/api/auth/me", s.handleMe)
	r.Post("/api/auth/login", s.handleLogin)

	// Authenticated API.
	r.Group(func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Post("/api/auth/logout", s.handleLogout)
		r.Get("/api/ws", s.handleWS)
		r.Get("/api/tasks", s.handleListTasks)
		r.Post("/api/tasks", s.handleAddTask)
		r.Get("/api/library", s.handleLibrary)
		r.Get("/api/library/media", s.handleLibraryMedia)
		r.Post("/api/library/hls", s.handleLibraryHLS)
		r.Get("/api/library/raw", s.handleLibraryRaw)
		r.Route("/api/tasks/{id}", func(r chi.Router) {
			r.Get("/", s.handleGetTask)
			r.Delete("/", s.handleDelete)
			r.Post("/pause", s.handlePause)
			r.Post("/resume", s.handleResume)
			r.Put("/files", s.handleSelectFiles)
			r.Put("/ratio", s.handleRatio)
			r.Get("/files/{idx}/media", s.handleMediaInfo)
			r.Get("/files/{idx}/raw", s.handleRaw)
			r.Get("/files/{idx}/links", s.handleTaskFileLinks)
			r.Post("/files/{idx}/hls", s.handleOpenHLS)
		})
		r.Post("/api/stream/{sid}/ping", s.handleStreamPing)
		r.Delete("/api/stream/{sid}", s.handleStreamClose)
		r.Get("/api/stream/{sid}/index.m3u8", s.handleStreamFile)
		r.Get("/api/stream/{sid}/{name}", s.handleStreamFile)
		r.Get("/api/system/info", s.handleSystemInfo)
		r.Get("/api/system/settings", s.handleGetSettings)
		r.Put("/api/system/settings", s.handleUpdateSettings)
		r.Put("/api/system/limits", s.handleSetLimits)
		r.Post("/api/system/proxy/test", s.handleProxyTest)
		r.Get("/api/system/logs", s.handleSystemLogs)

		// Library management: recycle bin, download history, folders and uploads.
		r.Get("/api/trash", s.handleListTrash)
		r.Delete("/api/trash/entry", s.handleTrashDelete)
		r.Post("/api/trash/empty", s.handleTrashEmpty)
		r.Route("/api/trash/{id}", func(r chi.Router) {
			r.Delete("/", s.handleTrashPurgeOne)
			r.Post("/restore", s.handleTrashRestore)
		})
		r.Get("/api/history", s.handleListHistory)
		r.Delete("/api/history", s.handleClearHistory)
		r.Delete("/api/history/{id}", s.handleDeleteHistory)
		r.Get("/api/fs/folders", s.handleFolders)
		r.Post("/api/fs/mkdir", s.handleMkdir)
		r.Post("/api/fs/move", s.handleMove)
		r.Get("/api/fs/links", s.handleLinks)
		r.Get("/api/fs/strm", s.handleStrm)
		r.Get("/api/samba/shares", s.handleSambaShares)
		r.Get("/api/samba/link", s.handleSambaLink)
		r.Get("/api/webdav/ping", s.handleWebdavPing)
		r.Post("/api/upload", s.handleUpload)
		r.Post("/api/upload/session", s.handleUploadCreate)
		r.Route("/api/upload/session/{id}", func(r chi.Router) {
			r.Head("/", s.handleUploadHead)
			r.Patch("/", s.handleUploadPatch)
			r.Delete("/", s.handleUploadDelete)
			r.Post("/finish", s.handleUploadFinish)
		})
		r.Get("/api/smb/browse", s.handleSmbBrowse)
		r.Post("/api/smb/import", s.handleSmbImport)
		r.Get("/api/search", s.handleSearch)
	})

	// Read-only WebDAV for desktop players. Authenticated with HTTP Basic using
	// the same credentials as the web UI (skipped when MB_ALLOW_NO_AUTH=true).
	r.Get("/webdav", http.HandlerFunc(s.handleWebDAV))
	r.Handle("/webdav/*", http.HandlerFunc(s.handleWebDAV))

	// Loopback-only raw endpoint consumed by ffmpeg/ffprobe.
	r.Group(func(r chi.Router) {
		r.Use(s.requireLoopback)
		r.Get("/internal/stream/{id}/{idx}/raw", s.handleInternalRaw)
	})

	// Everything else is the embedded single-page app.
	r.NotFound(s.handleSPA)
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/internal/") {
			w.Header().Set("Allow", "GET, POST, PUT, DELETE, OPTIONS")
			s.respondError(w, r, apperr.MethodNotAllowed("method_not_allowed", "不支持的请求方法"))
			return
		}
		s.handleSPA(w, r)
	})

	// chi's method table has no PROPFIND entry, so dispatch that WebDAV verb
	// before the router sees it. All other verbs go through the normal table.
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "PROPFIND" && (req.URL.Path == "/webdav" || strings.HasPrefix(req.URL.Path, "/webdav/")) {
			s.handleWebDAV(w, req)
			return
		}
		r.ServeHTTP(w, req)
	})
}

// handleSPA serves the embedded frontend with an index.html fallback for client routes.
func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Unknown API routes must stay JSON: falling through to the SPA would hand clients HTML.
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/internal/") {
		s.respondError(w, r, apperr.NotFound("route_not_found", "接口不存在"))
		return
	}
	clean := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
	name := strings.TrimPrefix(clean, "/")
	if name == "" {
		name = "index.html"
	}
	if webui.Exists(name) && !strings.HasSuffix(name, "/") {
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		webui.Serve(w, r, name)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	webui.Serve(w, r, "index.html")
}

// Start begins serving on cfg.Host:cfg.Port in the background.
func (s *Server) Start() error {
	s.http = &http.Server{
		Addr:              fmt.Sprintf("%s:%d", s.cfg.Host, s.cfg.Port),
		Handler:           s.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		// No ReadTimeout/WriteTimeout: streaming responses legitimately stay open for hours.
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 64 << 10,
		ErrorLog:       slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	go func() {
		s.log.Info("http server listening", "addr", s.http.Addr)
		if err := s.http.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("http server failed", "err", err)
		}
	}()
	return nil
}

// Shutdown gracefully drains in-flight requests.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.bgCancel != nil {
		s.bgCancel()
	}
	if s.http == nil {
		return nil
	}
	return s.http.Shutdown(ctx)
}

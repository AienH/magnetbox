// Command magnetbox is a self-hosted magnet/BitTorrent/HTTP downloader with
// in-browser streaming preview. It is a single static binary that embeds the
// web frontend and needs only ffmpeg on the host.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"log/slog"

	"magnetbox/internal/api"
	"magnetbox/internal/config"
	"magnetbox/internal/engine"
	"magnetbox/internal/logging"
	"magnetbox/internal/settings"
	"magnetbox/internal/store"
	"magnetbox/internal/stream"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "magnetbox: "+err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	log, closeLog, err := logging.NewWithFile(cfg.LogLevel, cfg.LogFormat, cfg.LogFile)
	if err != nil {
		return fmt.Errorf("configuring logging: %w", err)
	}
	if closeLog != nil {
		defer closeLog()
	}
	slog.SetDefault(log)
	log.Info("magnetbox starting",
		"version", config.Version, "go", goVersion(), "addr", fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		"downloadDir", cfg.DownloadDir, "dataDir", cfg.DataDir, "cacheDir", cfg.CacheDir,
		"logFile", cfg.LogFile,
		"authEnabled", !cfg.AllowNoAuth,
		"ffmpeg", cfg.FfmpegPath, "torrentPort", cfg.TorrentPort, "dht", cfg.DHT,
		"downloadLimit", config.FormatRate(cfg.MaxDownloadRate), "uploadLimit", config.FormatRate(cfg.MaxUploadRate))

	st, err := store.Open(filepath.Join(cfg.DataDir, "magnetbox.db"), log)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer st.Close()

	set, err := settings.Load(context.Background(), st, cfg, log)
	if err != nil {
		return fmt.Errorf("loading system settings: %w", err)
	}
	username, _ := set.Credentials()
	log.Info("system settings loaded", "username", username,
		"proxyEnabled", set.Proxy().Enabled, "proxyURL", settings.RedactProxy(set.Proxy().URL))

	mg, err := engine.NewManager(cfg, st, set, log)
	if err != nil {
		return fmt.Errorf("starting engine: %w", err)
	}
	defer mg.Close()

	sm := stream.NewService(cfg, mg, log)
	sm.Start()
	defer sm.Close()

	// Propagate the configured raw-serve cap to the streaming package.
	stream.MaxServeRate = cfg.MaxServeRate

	srv := api.New(cfg, st, mg, sm, set, log)
	if err := srv.Start(); err != nil {
		return fmt.Errorf("starting http server: %w", err)
	}
	log.Info("magnetbox ready", "url", fmt.Sprintf("http://localhost:%d", cfg.Port))

	// The root context is cancelled by SIGINT/SIGTERM or, for scripted runs, by MB_EXIT_AFTER.
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()
	ctx, stop := signal.NotifyContext(rootCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.ExitAfter > 0 {
		log.Info("scheduled shutdown armed", "in", cfg.ExitAfter.String())
		time.AfterFunc(cfg.ExitAfter, func() {
			log.Info("scheduled shutdown firing")
			cancelRoot()
		})
	}
	<-ctx.Done()
	log.Info("shutdown signal received")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	sm.Close()
	if err := mg.Close(); err != nil {
		log.Warn("engine shutdown", "err", err)
	}
	if err := st.Close(); err != nil {
		log.Warn("closing database", "err", err)
	}
	log.Info("magnetbox stopped")
	return nil
}

func goVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.GoVersion != "" {
		return bi.GoVersion
	}
	return "unknown"
}

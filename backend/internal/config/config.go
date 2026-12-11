// Package config loads every runtime setting from environment variables and
// validates them eagerly so a misconfigured deployment fails at startup
// instead of halfway through a download.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// EnvPrefix is the prefix shared by every environment variable magnetbox reads.
const EnvPrefix = "MB_"

// Version is injected at build time with -ldflags.
var Version = "dev"

// DefaultTrackers is appended to every torrent that does not already carry them.
// They are public, tracker-less-fallback trackers; the user can override the list with MB_TRACKERS.
var DefaultTrackers = []string{
	// HTTP(S) trackers first: they can be proxied through an HTTP proxy, which
	// makes peer discovery work from networks that block BitTorrent traffic.
	"http://tracker.opentrackr.org:1337/announce",
	"http://open.tracker.cl:1337/announce",
	"http://tracker.dler.org:6969/announce",
	"https://tracker.zhuqiy.com:443/announce",
	"https://tracker.renfei.net:443/announce",
	// UDP trackers as a direct-connection fallback.
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
}

// Config is the fully resolved runtime configuration.
type Config struct {
	Host string
	Port int

	DataDir     string
	DownloadDir string
	CacheDir    string

	AuthUsername string
	AuthPassword string
	AllowNoAuth  bool
	Secret       string
	SessionTTL   time.Duration

	Trackers    []string
	TorrentPort int
	// TorrentSocks5 routes outgoing peer TCP connections through a SOCKS5 proxy
	// ("host:port", e.g. "xray:1080"). Empty means connect directly.
	TorrentSocks5 string
	// TorrentSocksOnly disables the per-connection direct fallback. When false
	// (default) every dial goes to TorrentSocks5 first and falls back to a
	// direct dial only if the proxy is unreachable, so the proxy stays
	// non-critical. When true, proxy failures fail hard.
	TorrentSocksOnly bool
	// ProxyEnabled and ProxyURL are the bootstrap values for the runtime proxy
	// setting managed from System Settings. They only seed an empty database;
	// after the first start the value persisted in SQLite wins.
	ProxyEnabled bool
	ProxyURL     string
	DHT          bool
	UPnP         bool // ask the router to forward TorrentPort automatically
	// DisableIPv6 keeps the BitTorrent client on IPv4 only. Many NAS/self-hosted
	// networks have an IPv6 default route but no working IPv6 outbound; without
	// this, DHT binds to [::] and every query to an IPv4 peer's IPv6 address
	// fails with "network is unreachable". Default true; set MB_DISABLE_IPV6=false
	// on hosts with real IPv6 connectivity.
	DisableIPv6 bool

	MaxDownloadRate int64 // bytes per second, 0 = unlimited
	MaxUploadRate   int64 // bytes per second, 0 = unlimited
	SeedRatio       float64
	HTTPConnections int

	FfmpegPath        string
	FfprobePath       string
	AllowTranscode    bool
	StreamHEVC        bool
	HLSSegmentSeconds int
	HLSListSize       int
	ReadaheadBytes    int64
	StreamSessionTTL  time.Duration
	CacheMaxGB        float64

	LogLevel   string
	LogFormat  string
	LogFile    string // optional: also write process logs to this file (rotated at 10 MiB, 3 backups)
	BTLogLevel string // verbosity of the BitTorrent engine's own logs: debug|info|warn|error
	// ExitAfter shut the server down gracefully after this duration (used by smoke tests
	// and one-off container runs). Zero disables it.
	ExitAfter   time.Duration
	CorsOrigins []string

	// Trash / recycle bin
	TrashTTLDays int // days to keep deleted items before purge; default 7

	// Samba integration
	SambaHost   string   // hostname or IP of the Samba server
	SambaUser   string   // SMB username
	SambaPass   string   // SMB password
	SambaShares []string // share names to expose, e.g. ["media","backup"]

	// Upload
	UploadMaxBytes int64 // max file size for a single upload; 0 means unlimited
	UploadThrottle int64 // per-client upload throughput in bytes/s; 0 means unlimited

	// SmbShareDir is the local filesystem path that the Samba share is mounted at.
	// When set, /api/smb/browse and /api/smb/import are enabled.
	SmbShareDir string

	// MaxServeRate limits per-client raw file serving throughput in bytes/s.
	// Default 100 MiB/s. 0 disables the cap.
	MaxServeRate int64

	// Translation (Chinese→English for dual-language search)
	YoudaoAppID string // Youdao API app ID; empty = built-in dictionary only
	YoudaoKey   string // Youdao API key; empty = built-in dictionary only
}

// Load reads the environment, applies defaults, normalises values and validates the result.
func Load() (*Config, error) {
	c := &Config{
		Host:              envStr("HOST", "0.0.0.0"),
		Port:              envInt("PORT", 8090),
		DataDir:           envStr("DATA_DIR", "./data"),
		DownloadDir:       envStr("DOWNLOAD_DIR", "./downloads"),
		CacheDir:          envStr("CACHE_DIR", "./cache"),
		AuthUsername:      envStr("USERNAME", "admin"),
		AuthPassword:      os.Getenv(EnvPrefix + "PASSWORD"),
		AllowNoAuth:       envBool("ALLOW_NO_AUTH", false),
		Secret:            os.Getenv(EnvPrefix + "SECRET"),
		SessionTTL:        envDuration("SESSION_TTL", 7*24*time.Hour),
		Trackers:          envList("TRACKERS", DefaultTrackers),
		TorrentPort:       envInt("TORRENT_PORT", 51413),
		TorrentSocks5:     envStr("TORRENT_SOCKS5", ""),
		TorrentSocksOnly:  envBool("TORRENT_SOCKS5_ONLY", false),
		ProxyEnabled:      envBool("PROXY_ENABLED", false),
		ProxyURL:          envStr("PROXY_URL", ""),
		DHT:               envBool("DHT", true),
		UPnP:              envBool("UPNP", true),
		DisableIPv6:       envBool("DISABLE_IPV6", true),
		MaxDownloadRate:   int64(envInt("DOWNLOAD_LIMIT", 0)),
		MaxUploadRate:     int64(envInt("UPLOAD_LIMIT", 0)),
		SeedRatio:         envFloat("SEED_RATIO", 0),
		HTTPConnections:   envInt("HTTP_CONNECTIONS", 8),
		FfmpegPath:        envStr("FFMPEG", "ffmpeg"),
		FfprobePath:       envStr("FFPROBE", "ffprobe"),
		AllowTranscode:    envBool("ALLOW_TRANSCODE", false),
		StreamHEVC:        envBool("STREAM_HEVC", true),
		HLSSegmentSeconds: envInt("HLS_TIME", 4),
		HLSListSize:       envInt("HLS_LIST_SIZE", 0),
		ReadaheadBytes:    int64(envInt("READAHEAD", 8<<20)),
		StreamSessionTTL:  envDuration("STREAM_SESSION_TTL", 30*time.Second),
		CacheMaxGB:        envFloat("CACHE_MAX_GB", 20),
		LogLevel:          envStr("LOG_LEVEL", "info"),
		LogFormat:         envStr("LOG_FORMAT", "json"),
		LogFile:           os.Getenv(EnvPrefix + "LOG_FILE"),
		BTLogLevel:        envStr("BT_LOG_LEVEL", "warn"),
		CorsOrigins:       envList("CORS_ORIGINS", nil),
		ExitAfter:         envDuration("EXIT_AFTER", 0),

		TrashTTLDays:   envInt("TRASH_TTL_DAYS", 7),
		SambaHost:      envStr("SAMBA_HOST", ""),
		SambaUser:      envStr("SAMBA_USER", ""),
		SambaPass:      os.Getenv(EnvPrefix + "SAMBA_PASS"),
		SambaShares:    envList("SAMBA_SHARES", nil),
		UploadMaxBytes: 0, // 0 = no per-file limit; MB_UPLOAD_MAX can still set one
		UploadThrottle: 0, // 0 = no HTTP upload throttle; MB_UPLOAD_RATE can set one
		SmbShareDir:    envStr("SMB_SHARE_DIR", ""),
		MaxServeRate:   100 << 20, // 100 MiB/s default; prevents board hard-reset on LAN streaming

		YoudaoAppID: os.Getenv(EnvPrefix + "YOUDAO_APP_ID"),
		YoudaoKey:   os.Getenv(EnvPrefix + "YOUDAO_KEY"),
	}

	// Outbound HTTP uses the runtime proxy setting managed from System Settings.
	// No HTTP_PROXY/HTTPS_PROXY environment coupling: when the switch is off the
	// downloader always connects directly.

	// MB_MAX_SERVE_RATE caps per-client raw file serving (WebDAV + raw endpoints)
	// in bytes/s. Prevents a LAN client from saturating I/O and hard-resetting
	// low-RAM boards. Accepts "100MiB/s" or plain bytes; 0 disables the cap.
	if raw := strings.TrimSpace(os.Getenv(EnvPrefix + "MAX_SERVE_RATE")); raw != "" {
		if rate, err := ParseRate(raw); err != nil {
			return nil, fmt.Errorf("%sMAX_SERVE_RATE: %w", EnvPrefix, err)
		} else {
			c.MaxServeRate = rate
		}
	}

	// Human friendly rate strings such as "10MiB/s" or "500KB/s" are accepted in addition to raw bytes/sec.
	var err error
	if raw := strings.TrimSpace(os.Getenv(EnvPrefix + "DOWNLOAD_LIMIT")); raw != "" {
		if c.MaxDownloadRate, err = ParseRate(raw); err != nil {
			return nil, fmt.Errorf("%sDOWNLOAD_LIMIT: %w", EnvPrefix, err)
		}
	}
	if raw := strings.TrimSpace(os.Getenv(EnvPrefix + "UPLOAD_LIMIT")); raw != "" {
		if c.MaxUploadRate, err = ParseRate(raw); err != nil {
			return nil, fmt.Errorf("%sUPLOAD_LIMIT: %w", EnvPrefix, err)
		}
	}
	// MB_UPLOAD_MAX accepts human-friendly sizes ("4GiB", "500MiB") as well as raw
	// bytes. Unset or 0 means unlimited.
	if raw := strings.TrimSpace(os.Getenv(EnvPrefix + "UPLOAD_MAX")); raw != "" {
		if c.UploadMaxBytes, err = ParseRate(raw); err != nil {
			return nil, fmt.Errorf("%sUPLOAD_MAX: %w", EnvPrefix, err)
		}
	}
	// MB_UPLOAD_RATE caps HTTP upload throughput per client. 0/unset means the
	// upload is only limited by disk and network speed.
	if raw := strings.TrimSpace(os.Getenv(EnvPrefix + "UPLOAD_RATE")); raw != "" {
		if c.UploadThrottle, err = ParseRate(raw); err != nil {
			return nil, fmt.Errorf("%sUPLOAD_RATE: %w", EnvPrefix, err)
		}
	}

	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) validate() error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if c.Port < 1 || c.Port > 65535 {
		fail("%sPORT must be within 1-65535, got %d", EnvPrefix, c.Port)
	}
	if c.TorrentPort < 0 || c.TorrentPort > 65535 {
		fail("%sTORRENT_PORT must be within 0-65535, got %d", EnvPrefix, c.TorrentPort)
	}
	// MB_PASSWORD is only the bootstrap credential. An existing installation may
	// have changed the password from System Settings, so the effective password
	// is validated in internal/settings after the database has been opened.
	if c.MaxDownloadRate < 0 || c.MaxUploadRate < 0 {
		fail("%sDOWNLOAD_LIMIT and %sUPLOAD_LIMIT must not be negative", EnvPrefix, EnvPrefix)
	}
	if math.IsNaN(c.SeedRatio) || c.SeedRatio < 0 {
		fail("%sSEED_RATIO must be a non-negative number (0 = seed forever)", EnvPrefix)
	}
	if c.HTTPConnections < 1 || c.HTTPConnections > 64 {
		fail("%sHTTP_CONNECTIONS must be within 1-64, got %d", EnvPrefix, c.HTTPConnections)
	}
	if c.HLSSegmentSeconds < 1 || c.HLSSegmentSeconds > 60 {
		fail("%sHLS_TIME must be within 1-60 seconds, got %d", EnvPrefix, c.HLSSegmentSeconds)
	}
	if c.HLSListSize < 0 {
		fail("%sHLS_LIST_SIZE must be >= 0 (0 keeps every segment)", EnvPrefix)
	}
	if c.ReadaheadBytes < 64<<10 {
		fail("%sREADAHEAD must be at least 65536 bytes", EnvPrefix)
	}
	if c.StreamSessionTTL < 10*time.Second {
		fail("%sSTREAM_SESSION_TTL must be at least 10s", EnvPrefix)
	}
	if c.SessionTTL < time.Minute {
		fail("%sSESSION_TTL must be at least 1m", EnvPrefix)
	}
	if c.CacheMaxGB <= 0 || math.IsNaN(c.CacheMaxGB) {
		fail("%sCACHE_MAX_GB must be a positive number", EnvPrefix)
	}
	switch strings.ToLower(c.LogLevel) {
	case "debug", "info", "warn", "error":
	default:
		fail("%sLOG_LEVEL must be one of debug|info|warn|error, got %q", EnvPrefix, c.LogLevel)
	}
	switch strings.ToLower(c.LogFormat) {
	case "json", "text":
	default:
		fail("%sLOG_FORMAT must be json or text, got %q", EnvPrefix, c.LogFormat)
	}
	switch strings.ToLower(c.BTLogLevel) {
	case "debug", "info", "warn", "error":
	default:
		fail("%sBT_LOG_LEVEL must be one of debug|info|warn|error, got %q", EnvPrefix, c.BTLogLevel)
	}
	for _, o := range c.CorsOrigins {
		if o == "*" {
			fail("%sCORS_ORIGINS must list explicit origins; the wildcard is rejected", EnvPrefix)
			break
		}
	}
	if c.TrashTTLDays < 1 || c.TrashTTLDays > 3650 {
		fail("%sTRASH_TTL_DAYS must be within 1-3650, got %d", EnvPrefix, c.TrashTTLDays)
	}
	if c.UploadMaxBytes < 0 {
		fail("%sUPLOAD_MAX must be zero (unlimited) or a positive size", EnvPrefix)
	}
	if c.UploadThrottle < 0 {
		fail("%sUPLOAD_RATE must be zero (unlimited) or a positive rate", EnvPrefix)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	var err error
	for _, dir := range []*string{&c.DataDir, &c.DownloadDir, &c.CacheDir} {
		if !filepath.IsAbs(*dir) {
			*dir, err = filepath.Abs(*dir)
			if err != nil {
				return fmt.Errorf("resolving directory %s: %w", *dir, err)
			}
		}
		if err := os.MkdirAll(*dir, 0o755); err != nil {
			return fmt.Errorf("creating directory %s: %w", *dir, err)
		}
	}
	for _, tool := range []struct{ name, path string }{{"ffmpeg", c.FfmpegPath}, {"ffprobe", c.FfprobePath}} {
		resolved, err := exec.LookPath(tool.path)
		if err != nil {
			return fmt.Errorf("%s not found (%s): install ffmpeg (apt install ffmpeg / apk add ffmpeg) or point MB_FFMPEG and MB_FFPROBE at it", tool.name, tool.path)
		}
		if tool.name == "ffmpeg" {
			c.FfmpegPath = resolved
		} else {
			c.FfprobePath = resolved
		}
	}
	if c.Secret == "" {
		if c.Secret, err = loadOrCreateSecret(filepath.Join(c.DataDir, "secret.key")); err != nil {
			return fmt.Errorf("provisioning secret: %w", err)
		}
	}
	return nil
}

// loadOrCreateSecret returns the persisted secret key for cookie signing, creating it on first run.
func loadOrCreateSecret(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); len(s) >= 32 {
			return s, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(raw)
	if err := os.WriteFile(path, []byte(secret+"\n"), 0o600); err != nil {
		return "", err
	}
	return secret, nil
}

// ParseRate converts a human readable rate ("0", "500KB/s", "10MiB/s", "100Mbps") into bytes per second.
func ParseRate(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty value")
	}
	lower := strings.ToLower(strings.ReplaceAll(s, " ", ""))
	units := []struct {
		suffix string
		mult   int64
	}{
		{"gib/s", 1 << 30}, {"mib/s", 1 << 20}, {"kib/s", 1 << 10},
		{"gb/s", 1 << 30}, {"mb/s", 1 << 20}, {"kb/s", 1 << 10},
		{"g/s", 1 << 30}, {"m/s", 1 << 20}, {"k/s", 1 << 10},
		{"gbps", 125_000_000}, {"mbps", 125_000}, {"kbps", 125},
		{"gib", 1 << 30}, {"mib", 1 << 20}, {"kib", 1 << 10},
		{"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10},
		{"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10},
		{"b/s", 1}, {"b", 1},
	}
	for _, u := range units {
		if strings.HasSuffix(lower, u.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(lower, u.suffix), 64)
			if err != nil || n < 0 || math.IsNaN(n) {
				return 0, fmt.Errorf("invalid rate %q", s)
			}
			return int64(n * float64(u.mult)), nil
		}
	}
	n, err := strconv.ParseInt(lower, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid rate %q", s)
	}
	return n, nil
}

// FormatRate renders bytes per second back into a compact human readable string.
func FormatRate(bps int64) string {
	if bps <= 0 {
		return "unlimited"
	}
	switch {
	case bps >= 1<<30:
		return fmt.Sprintf("%.2fGiB/s", float64(bps)/(1<<30))
	case bps >= 1<<20:
		return fmt.Sprintf("%.2fMiB/s", float64(bps)/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.2fKiB/s", float64(bps)/(1<<10))
	default:
		return fmt.Sprintf("%dB/s", bps)
	}
}

func envStr(key, def string) string {
	if v, ok := os.LookupEnv(EnvPrefix + key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(key string, def int) int {
	v, ok := os.LookupEnv(EnvPrefix + key)
	if !ok || strings.TrimSpace(v) == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return -1
	}
	return n
}

func envBool(key string, def bool) bool {
	v, ok := os.LookupEnv(EnvPrefix + key)
	if !ok || strings.TrimSpace(v) == "" {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return !def
}

func envFloat(key string, def float64) float64 {
	v, ok := os.LookupEnv(EnvPrefix + key)
	if !ok || strings.TrimSpace(v) == "" {
		return def
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return math.NaN()
	}
	return n
}

func envDuration(key string, def time.Duration) time.Duration {
	v, ok := os.LookupEnv(EnvPrefix + key)
	if !ok || strings.TrimSpace(v) == "" {
		return def
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return -1
	}
	return d
}

func envList(key string, def []string) []string {
	v, ok := os.LookupEnv(EnvPrefix + key)
	if !ok {
		return def
	}
	// An explicitly empty value (MB_TRACKERS="") means "no trackers at all".
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

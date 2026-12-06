package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/config"
	"magnetbox/internal/engine"
)

const (
	playlistName   = "index.m3u8"
	initSegment    = "init.mp4"
	startupTimeout = 90 * time.Second
	probeTTL       = 10 * time.Minute
)

var segmentNameRe = regexp.MustCompile(`^seg_\d+\.m4s$`)

// Service owns streaming sessions and the loopback raw endpoint used by ffmpeg.
type Service struct {
	cfg     *config.Config
	log     *slog.Logger
	mg      *engine.Manager
	baseURL string

	mu       sync.Mutex
	sessions map[string]*Session
	tokens   map[string]time.Time
	probes   map[string]probeCache

	stop chan struct{}
	wg   sync.WaitGroup

	closeOnce sync.Once
}

type probeCache struct {
	mi      *MediaInfo
	expires time.Time
}

// Session is one ffmpeg remux run producing an HLS playlist into its own cache directory.
type Session struct {
	ID        string
	TaskID    string
	FileIndex int
	Dir       string
	Mode      string
	CreatedAt time.Time
	Token     string

	cmd      *exec.Cmd
	cancel   context.CancelFunc
	done     chan struct{}
	lastPing atomic.Int64
	stderr   *ringBuffer
	mu       sync.Mutex
	exitErr  error
}

// OpenRequest describes a playback session request.
type OpenRequest struct {
	TaskID    string
	FileIndex int
	StartTime float64
	Force     string // "", "direct" or "hls"
}

// NewService wires the stream layer. port is the main HTTP port used for loopback fetches.
func NewService(cfg *config.Config, mg *engine.Manager, log *slog.Logger) *Service {
	host := cfg.Host
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return &Service{
		cfg: cfg, mg: mg, log: log,
		baseURL:  fmt.Sprintf("http://%s:%d", host, cfg.Port),
		sessions: make(map[string]*Session),
		tokens:   make(map[string]time.Time),
		probes:   make(map[string]probeCache),
		stop:     make(chan struct{}),
	}
}

// Start launches the reaper goroutine.
func (s *Service) Start() {
	s.wg.Add(1)
	go s.reapLoop()
}

// Close terminates every ffmpeg process and removes session caches. It is idempotent.
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		close(s.stop)
		s.mu.Lock()
		ids := make([]string, 0, len(s.sessions))
		for id := range s.sessions {
			ids = append(ids, id)
		}
		s.mu.Unlock()
		for _, id := range ids {
			s.CloseSession(id)
		}
		s.wg.Wait()
	})
}

func (s *Service) reapLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	lastSweep := time.Now()
	for {
		select {
		case <-s.stop:
			return
		case now := <-ticker.C:
			ttl := s.cfg.StreamSessionTTL
			s.mu.Lock()
			var idle []string
			for id, sess := range s.sessions {
				last := time.Unix(0, sess.lastPing.Load())
				if now.Sub(last) > ttl {
					idle = append(idle, id)
				}
			}
			for tok, exp := range s.tokens {
				if now.After(exp) {
					delete(s.tokens, tok)
				}
			}
			for key, pc := range s.probes {
				if now.After(pc.expires) {
					delete(s.probes, key)
				}
			}
			s.mu.Unlock()
			for _, id := range idle {
				s.log.Info("closing idle stream session", "session", id)
				s.CloseSession(id)
			}
			if now.Sub(lastSweep) > time.Minute {
				lastSweep = now
				s.enforceCacheLimit()
			}
		}
	}
}

func (s *Service) issueToken(ttl time.Duration) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	s.mu.Lock()
	exp := time.Now().Add(ttl)
	if ttl <= 0 {
		exp = time.Now().Add(24 * time.Hour)
	}
	s.tokens[tok] = exp
	s.mu.Unlock()
	return tok
}

func (s *Service) revokeToken(tok string) {
	s.mu.Lock()
	delete(s.tokens, tok)
	s.mu.Unlock()
}

// ValidToken reports whether a loopback token is known and unexpired.
func (s *Service) ValidToken(tok string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.tokens[tok]
	return ok && time.Now().Before(exp)
}

func (s *Service) rawURL(taskID string, fileIndex int) string {
	return fmt.Sprintf("%s/internal/stream/%s/%d/raw", s.baseURL, taskID, fileIndex)
}

// RawSource is an open, seekable view of a task file ready for range serving.
type RawSource struct {
	Reader io.ReadSeekCloser
	Size   int64
	Name   string
}

// OpenRaw opens a task file for range serving: through the torrent reader (which blocks
// until the pieces arrive) or, for a finished HTTP task, directly from disk.
func (s *Service) OpenRaw(ctx context.Context, taskID string, fileIndex int) (*RawSource, error) {
	sf, err := s.mg.Streamable(taskID, fileIndex)
	if err != nil {
		return nil, err
	}
	if sf.Kind == engine.KindHTTP {
		f, name, err := s.mg.OpenCompletedHTTP(taskID)
		if err != nil {
			return nil, err
		}
		return &RawSource{Reader: f, Size: sf.Size, Name: name}, nil
	}
	_, tf, err := s.mg.TorrentFile(taskID, fileIndex)
	if err != nil {
		return nil, err
	}
	// Give the file being watched priority over the rest of the pack so seeking
	// and probing don't queue behind unrelated background downloads.
	if err := s.mg.FocusPlayback(taskID, fileIndex); err != nil {
		s.log.Debug("focus playback", "err", err)
	}
	rd := tf.NewReader()
	rd.SetResponsive()
	rd.SetReadahead(s.cfg.ReadaheadBytes)
	rd.SetContext(ctx)
	return &RawSource{Reader: rd, Size: tf.Length(), Name: tf.Path()}, nil
}

// InspectPath probes a file on disk directly and returns its media info and playback decision.
func (s *Service) InspectPath(ctx context.Context, absPath string) (*MediaInfo, Decision, error) {
	if !IsMediaFile(absPath) {
		return nil, Decision{}, apperr.BadRequest("not_media", "不是可播放的音视频文件")
	}
	s.mu.Lock()
	if pc, ok := s.probes[absPath]; ok && time.Now().Before(pc.expires) {
		s.mu.Unlock()
		return pc.mi, Decide(ExtOf(absPath), pc.mi, s.cfg.StreamHEVC, s.cfg.AllowTranscode), nil
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	mi, err := s.probeFilePath(ctx, absPath)
	if err != nil {
		return nil, Decision{}, apperr.Upstream("probe_failed", err.Error())
	}
	s.mu.Lock()
	s.probes[absPath] = probeCache{mi: mi, expires: time.Now().Add(probeTTL)}
	s.mu.Unlock()
	return mi, Decide(ExtOf(absPath), mi, s.cfg.StreamHEVC, s.cfg.AllowTranscode), nil
}

// OpenSessionFromPath starts an HLS remux session directly from a file on disk,
// without requiring a torrent task.
func (s *Service) OpenSessionFromPath(ctx context.Context, absPath string, startTime float64) (*Session, error) {
	mi, dec, err := s.InspectPath(ctx, absPath)
	if err != nil {
		return nil, err
	}
	if dec.Mode == ModeUnsupported {
		return nil, apperr.BadRequest("unsupported_codec", dec.Reason)
	}
	if startTime < 0 || (mi.Duration > 0 && startTime >= mi.Duration) {
		startTime = 0
	}
	id, err := newSessionID()
	if err != nil {
		return nil, apperr.Internal("session_id", "生成会话失败").WithCause(err)
	}
	dir := filepath.Join(s.cfg.CacheDir, "hls", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, apperr.Internal("cache_dir", "创建缓存目录失败").WithCause(err)
	}
	// No loopback token needed: ffmpeg reads directly from the local filesystem.
	sctx, cancel := context.WithCancel(context.Background())
	args := s.hlsArgs(hlsInput{
		Token: "", RawURL: pathToFileURL(absPath), Start: startTime, MI: mi, Dir: dir,
		AudioTranscode: dec.AudioTranscode, VideoTranscode: dec.VideoTranscode,
	})
	cmd := exec.CommandContext(sctx, s.cfg.FfmpegPath, args...)
	cmd.Stdout = io.Discard
	stderr := newRingBuffer(8 << 10)
	cmd.Stderr = stderr
	s.log.Debug("starting ffmpeg (path)", "args", strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		cancel()
		os.RemoveAll(dir)
		return nil, apperr.Internal("ffmpeg_start", "启动 ffmpeg 失败").WithCause(err)
	}
	sess := &Session{
		ID: id, TaskID: "", FileIndex: 0, Dir: dir, Mode: dec.Mode,
		CreatedAt: time.Now(), Token: "", cmd: cmd, cancel: cancel, done: make(chan struct{}), stderr: stderr,
	}
	sess.lastPing.Store(time.Now().UnixNano())
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()
	go s.waitSession(sess)

	deadline := time.Now().Add(startupTimeout)
	req := OpenRequest{StartTime: startTime}
	for {
		select {
		case <-ctx.Done():
			s.CloseSession(id)
			return nil, apperr.BadRequest("cancelled", "请求已取消")
		case <-sess.done:
			sess.mu.Lock()
			exitErr := sess.exitErr
			sess.mu.Unlock()
			if exitErr == nil && playlistReady(dir) {
				return s.readySession(sess, req, dec)
			}
			s.CloseSession(id)
			if exitErr != nil {
				return nil, apperr.Upstream("ffmpeg_failed", "ffmpeg 转封装失败："+exitErr.Error()+" "+stderr.Tail())
			}
			return nil, apperr.Upstream("ffmpeg_failed", "ffmpeg 过早退出："+stderr.Tail()+"；目录内容："+strings.Join(listDir(dir), ", "))
		case <-time.After(250 * time.Millisecond):
		}
		if playlistReady(dir) {
			return s.readySession(sess, req, dec)
		}
		if time.Now().After(deadline) {
			break
		}
	}
	s.CloseSession(id)
	return nil, apperr.Upstream("ffmpeg_timeout", "转封装启动超时：请稍后重试")
}

// pathToFileURL converts an absolute OS path to a file:// URL that ffmpeg understands.
func pathToFileURL(absPath string) string {
	// Convert Windows backslashes and ensure a leading slash.
	p := filepath.ToSlash(absPath)
	if len(p) > 0 && p[0] != '/' {
		p = "/" + p
	}
	return "file://" + p
}

// Inspect probes a file and returns its media info together with the playback decision.
func (s *Service) Inspect(ctx context.Context, taskID string, fileIndex int) (*MediaInfo, Decision, error) {
	sf, err := s.mg.Streamable(taskID, fileIndex)
	if err != nil {
		return nil, Decision{}, err
	}
	if sf.Kind == engine.KindHTTP && !sf.Completed {
		return nil, Decision{}, apperr.BadRequest("not_ready", "HTTP 直链任务下载完成后才能播放")
	}
	if !IsMediaFile(sf.Name) {
		return nil, Decision{}, apperr.BadRequest("not_media", "不是可播放的音视频文件")
	}
	key := fmt.Sprintf("%s/%d", taskID, fileIndex)
	s.mu.Lock()
	if pc, ok := s.probes[key]; ok && time.Now().Before(pc.expires) {
		s.mu.Unlock()
		return pc.mi, Decide(ExtOf(sf.Name), pc.mi, s.cfg.StreamHEVC, s.cfg.AllowTranscode), nil
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	mi, err := s.probeFile(ctx, taskID, fileIndex, sf.Size)
	if err != nil {
		return nil, Decision{}, apperr.Upstream("probe_failed", err.Error())
	}
	s.mu.Lock()
	s.probes[key] = probeCache{mi: mi, expires: time.Now().Add(probeTTL)}
	s.mu.Unlock()
	return mi, Decide(ExtOf(sf.Name), mi, s.cfg.StreamHEVC, s.cfg.AllowTranscode), nil
}

// OpenSession starts an ffmpeg HLS remux for a file and waits until the playlist is playable.
func (s *Service) OpenSession(ctx context.Context, req OpenRequest) (*Session, error) {
	mi, dec, err := s.Inspect(ctx, req.TaskID, req.FileIndex)
	if err != nil {
		return nil, err
	}
	if req.Force == "direct" {
		return nil, apperr.BadRequest("direct_only", "该文件已请求直接播放")
	}
	if dec.Mode == ModeUnsupported {
		return nil, apperr.BadRequest("unsupported_codec", dec.Reason)
	}
	if req.StartTime < 0 || (mi.Duration > 0 && req.StartTime >= mi.Duration) {
		req.StartTime = 0
	}
	id, err := newSessionID()
	if err != nil {
		return nil, apperr.Internal("session_id", "生成会话失败").WithCause(err)
	}
	dir := filepath.Join(s.cfg.CacheDir, "hls", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, apperr.Internal("cache_dir", "创建缓存目录失败").WithCause(err)
	}
	token := s.issueToken(0)
	sctx, cancel := context.WithCancel(context.Background())
	args := s.hlsArgs(hlsInput{
		Token: token, RawURL: s.rawURL(req.TaskID, req.FileIndex), Start: req.StartTime, MI: mi, Dir: dir,
		AudioTranscode: dec.AudioTranscode, VideoTranscode: dec.VideoTranscode,
	})
	cmd := exec.CommandContext(sctx, s.cfg.FfmpegPath, args...)
	cmd.Stdout = io.Discard
	stderr := newRingBuffer(8 << 10)
	cmd.Stderr = stderr
	s.log.Debug("starting ffmpeg", "args", strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		cancel()
		os.RemoveAll(dir)
		return nil, apperr.Internal("ffmpeg_start", "启动 ffmpeg 失败").WithCause(err)
	}
	sess := &Session{
		ID: id, TaskID: req.TaskID, FileIndex: req.FileIndex, Dir: dir, Mode: dec.Mode,
		CreatedAt: time.Now(), Token: token, cmd: cmd, cancel: cancel, done: make(chan struct{}), stderr: stderr,
	}
	sess.lastPing.Store(time.Now().UnixNano())
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()
	go s.waitSession(sess)

	deadline := time.Now().Add(startupTimeout)
	for {
		select {
		case <-ctx.Done():
			s.CloseSession(id)
			return nil, apperr.BadRequest("cancelled", "请求已取消")
		case <-sess.done:
			sess.mu.Lock()
			exitErr := sess.exitErr
			sess.mu.Unlock()
			// Small or already-downloaded files finish before the first poll: a complete
			// playlist is a success, not an early exit.
			if exitErr == nil && playlistReady(dir) {
				return s.readySession(sess, req, dec)
			}
			s.CloseSession(id)
			if exitErr != nil {
				return nil, apperr.Upstream("ffmpeg_failed", "ffmpeg 转封装失败："+exitErr.Error()+" "+stderr.Tail())
			}
			return nil, apperr.Upstream("ffmpeg_failed", "ffmpeg 过早退出："+stderr.Tail()+"；目录内容："+strings.Join(listDir(dir), ", "))
		case <-time.After(250 * time.Millisecond):
		}
		if playlistReady(dir) {
			return s.readySession(sess, req, dec)
		}
		if time.Now().After(deadline) {
			break
		}
	}
	s.CloseSession(id)
	return nil, apperr.Upstream("ffmpeg_timeout", "转封装启动超时：分片下载过慢，请稍后重试")
}

// readySession records the readiness and refreshes the keep-alive clock before handing the
// session to the client.
func (s *Service) readySession(sess *Session, req OpenRequest, dec Decision) (*Session, error) {
	sess.lastPing.Store(time.Now().UnixNano())
	s.log.Info("hls session ready", "session", sess.ID, "task", req.TaskID, "file", req.FileIndex, "mode", dec.Mode)
	return sess, nil
}

// listDir returns the file names in dir for diagnostics.
func listDir(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{"<" + err.Error() + ">"}
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func playlistReady(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, playlistName))
	if err != nil || !bytes.Contains(data, []byte("#EXTINF")) {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, initSegment)); err != nil {
		return false
	}
	return true
}

func (s *Service) waitSession(sess *Session) {
	err := sess.cmd.Wait()
	sess.mu.Lock()
	sess.exitErr = err
	sess.mu.Unlock()
	close(sess.done)
	if err != nil && !errors.Is(err, context.Canceled) {
		s.log.Warn("ffmpeg exited with error", "session", sess.ID, "err", err, "stderr", sess.stderr.Tail())
	} else {
		s.log.Info("ffmpeg finished", "session", sess.ID)
	}
}

// Get returns a live session.
func (s *Service) Get(id string) (*Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	return sess, ok
}

// Ping refreshes the keep-alive timestamp of a session.
func (s *Service) Ping(id string) bool {
	sess, ok := s.Get(id)
	if !ok {
		return false
	}
	sess.lastPing.Store(time.Now().UnixNano())
	return true
}

// CloseSession stops ffmpeg, revokes its loopback token and deletes the cached segments.
func (s *Service) CloseSession(id string) {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	delete(s.sessions, id)
	s.mu.Unlock()
	if !ok {
		return
	}
	delete(s.tokens, sess.Token)
	sess.cancel()
	select {
	case <-sess.done:
	case <-time.After(5 * time.Second):
	}
	if err := os.RemoveAll(sess.Dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warn("removing session cache", "session", id, "err", err)
	}
}

// ServeFile serves the playlist, init segment or a media segment of a session.
func (s *Service) ServeFile(w http.ResponseWriter, r *http.Request, sessionID, name string) error {
	sess, ok := s.Get(sessionID)
	if !ok {
		return apperr.NotFound("session_not_found", "播放会话已结束")
	}
	if name != playlistName && name != initSegment && !segmentNameRe.MatchString(name) {
		return apperr.NotFound("file_not_found", "文件不存在")
	}
	path := filepath.Join(sess.Dir, name)
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return apperr.NotFound("file_not_found", "分片尚未生成")
		}
		return apperr.Internal("open_failed", "读取缓存文件失败").WithCause(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return apperr.NotFound("file_not_found", "文件不存在")
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case name == playlistName:
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	case name == initSegment || strings.HasSuffix(name, ".m4s"):
		w.Header().Set("Content-Type", "video/iso.segment")
		w.Header().Set("Cache-Control", "private, max-age=3600")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	http.ServeContent(w, r, name, time.Time{}, f)
	return nil
}

// enforceCacheLimit evicts the oldest session directories once the cache exceeds CacheMaxGB.
func (s *Service) enforceCacheLimit() {
	root := filepath.Join(s.cfg.CacheDir, "hls")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type item struct {
		id   string
		size int64
		mod  time.Time
	}
	var items []item
	var total int64
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		size := dirSize(dir)
		info, err := e.Info()
		mod := time.Now()
		if err == nil {
			mod = info.ModTime()
		}
		items = append(items, item{e.Name(), size, mod})
		total += size
	}
	limit := int64(s.cfg.CacheMaxGB * float64(1<<30))
	if total <= limit {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.Before(items[j].mod) })
	for _, it := range items {
		if total <= limit {
			break
		}
		if _, live := s.Get(it.id); live {
			continue // never evict a session somebody is watching
		}
		if err := os.RemoveAll(filepath.Join(root, it.id)); err == nil {
			total -= it.size
			s.log.Info("evicted stream cache", "session", it.id, "bytes", it.size)
		}
	}
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

func newSessionID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "s" + hex.EncodeToString(b), nil
}

// ringBuffer keeps the last n bytes written to it.
type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newRingBuffer(max int) *ringBuffer { return &ringBuffer{max: max} }

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.max {
		r.buf = r.buf[len(r.buf)-r.max:]
	}
	return len(p), nil
}

func (r *ringBuffer) Tail() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(r.buf)), "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	return strings.Join(lines, " | ")
}

// hlsInput carries the parameters for the ffmpeg command line.
type hlsInput struct {
	Token, RawURL  string
	Dir            string
	Start          float64
	MI             *MediaInfo
	AudioTranscode bool
	VideoTranscode bool
}

// hlsArgs builds the ffmpeg HLS remux command. Video is stream-copied unless the
// codec cannot be placed in MP4; audio is only re-encoded when the browser cannot decode it.
// The playlist is of type "event": it grows while ffmpeg works and ends with ENDLIST, so
// hls.js can treat it as a seekable VOD once the file has been fully remuxed.
func (s *Service) hlsArgs(in hlsInput) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-fflags", "+genpts",
	}
	// Only add HTTP headers when reading from the loopback endpoint (task-based sessions).
	// Path-based sessions use a file:// URL and don't need a token header.
	if in.Token != "" {
		args = append(args, "-headers", tokenHeader(in.Token), "-user_agent", "magnetbox-ffmpeg")
	}
	if in.Start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(in.Start, 'f', 3, 64))
	}
	args = append(args, "-i", in.RawURL)
	if in.MI != nil && in.MI.Video != nil {
		args = append(args, "-map", "0:V:0")
	}
	if in.MI != nil && in.MI.Audio != nil && in.MI.AudioIndex >= 0 {
		args = append(args, "-map", fmt.Sprintf("0:a:%d", in.MI.AudioIndex))
	}
	args = append(args, "-sn", "-dn", "-map_chapters", "-1")
	if in.VideoTranscode {
		// Cap the transcode output at 720p: mobile hardware decoders handle this
		// comfortably and it keeps real-time encoding fast on the server's CPU.
		// High bitrate (not resolution) is what caused frame drops on phones.
		vf := "scale='min(1280,iw)':'-2'"
		if in.MI != nil && in.MI.Video != nil && in.MI.Video.Height > 0 && in.MI.Video.Height <= 730 {
			vf = "null" // already <=720p; only re-encode the bitrate
		}
		args = append(args,
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
			"-maxrate", "4M", "-bufsize", "8M",
			"-vf", vf, "-pix_fmt", "yuv420p",
		)
	} else {
		args = append(args, "-c:v", "copy")
	}
	if in.AudioTranscode {
		args = append(args, "-c:a", "aac", "-b:a", "160k", "-ac", "2")
	} else {
		args = append(args, "-c:a", "copy")
	}
	flags := "independent_segments"
	if s.cfg.HLSListSize > 0 {
		flags += "+delete_segments"
	}
	// ffmpeg places the fMP4 init segment next to the segment pattern, but only recognises
	// "/" as a path separator when it derives that directory; with backslashes (Windows) it
	// silently drops init.mp4 into the working directory. Always hand it forward slashes.
	dir := filepath.ToSlash(in.Dir)
	args = append(args,
		"-f", "hls",
		"-hls_segment_type", "fmp4",
		"-hls_time", strconv.Itoa(s.cfg.HLSSegmentSeconds),
		"-hls_playlist_type", "event",
		"-hls_list_size", strconv.Itoa(s.cfg.HLSListSize),
		"-hls_flags", flags,
		"-hls_segment_filename", dir+"/seg_%06d.m4s",
		dir+"/"+playlistName,
	)
	return args
}

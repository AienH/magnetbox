// Package engine owns every download: the BitTorrent client (anacrolix/torrent),
// the segmented HTTP downloader, per-task lifecycle, speed sampling, persistence
// and the snapshot feed consumed by the WebSocket.
package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/dialer"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"github.com/anacrolix/torrent/types/infohash"
	"golang.org/x/time/rate"

	"magnetbox/internal/apperr"
	"magnetbox/internal/config"
	"magnetbox/internal/logging"
	"magnetbox/internal/netx"
	"magnetbox/internal/store"
)

const (
	maxTorrentFileBytes = 16 << 20
	minSegmentBytes     = 2 << 20
)

// AddInput is what the API layer passes to create a task.
type AddInput struct {
	URI         string
	Folder      string
	Select      []int
	Paused      bool
	Headers     map[string]string
	TorrentBody []byte // set when a .torrent file was uploaded instead of linked
}

// Limits are the global bandwidth limits in bytes per second (0 = unlimited).
type Limits struct {
	Download int64 `json:"download"`
	Upload   int64 `json:"upload"`
}

// Stats is the process-wide summary shown in the status bar.
type Stats struct {
	Torrents      int     `json:"torrents"`
	Downloading   int     `json:"downloading"`
	Seeding       int     `json:"seeding"`
	Paused        int     `json:"paused"`
	Completed     int     `json:"completed"`
	Failed        int     `json:"failed"`
	DownSpeed     float64 `json:"downSpeed"`
	UpSpeed       float64 `json:"upSpeed"`
	ListenPort    int     `json:"listenPort"`
	PublicIPs     []string `json:"publicIps"`
	Limits        Limits  `json:"limits"`
}

// Manager coordinates all tasks.
type Manager struct {
	cfg     *config.Config
	log     *slog.Logger
	st      *store.Store
	client  *torrent.Client
	storage storage.ClientImplCloser
	dl      *rate.Limiter
	ul      *rate.Limiter
	http    *http.Client

	mu    sync.RWMutex
	tasks map[string]*Task

	subsMu sync.Mutex
	subs   map[uint64]chan []Snapshot
	nextSub uint64

	done   chan struct{}
	wg     sync.WaitGroup
	taskWG sync.WaitGroup

	closeOnce sync.Once
	closeErr  error
}

// NewManager builds the BitTorrent client, restores persisted tasks and starts the sampler.
func NewManager(cfg *config.Config, st *store.Store, log *slog.Logger) (*Manager, error) {
	m := &Manager{
		cfg: cfg, st: st, log: log,
		tasks: make(map[string]*Task),
		subs:  make(map[uint64]chan []Snapshot),
		done:  make(chan struct{}),
		dl:    newLimiter(cfg.MaxDownloadRate),
		ul:    newLimiter(cfg.MaxUploadRate),
	}
	httpTransport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConnsPerHost:   64,
		ForceAttemptHTTP2:     true,
	}
	if cfg.HTTPSocks5 != "" {
		// SOCKS5 first, direct as a fallback, so outbound HTTP never hard-depends
		// on the proxy being up.
		httpTransport.Proxy = nil
		httpTransport.DialContext = netx.NewFallbackDialer(cfg.HTTPSocks5).DialContext
	}
	m.http = &http.Client{
		Transport: httpTransport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}

	cc := torrent.NewDefaultClientConfig()
	cc.ListenPort = cfg.TorrentPort
	cc.NoDHT = !cfg.DHT
	cc.DisableIPv6 = cfg.DisableIPv6
	cc.NoDefaultPortForwarding = !cfg.UPnP
	cc.DownloadRateLimiter = m.dl
	cc.UploadRateLimiter = m.ul
	cc.Seed = true
	cc.DisableWebtorrent = true
	if cfg.HTTPSocks5 != "" {
		// HTTP(S) tracker announces go through SOCKS5 with a direct fallback.
		cc.HTTPProxy = nil
		cc.TrackerDialContext = netx.NewFallbackDialer(cfg.HTTPSocks5).DialContext
	} else {
		cc.HTTPProxy = http.ProxyFromEnvironment
	}
	if cfg.TorrentSocks5 != "" {
		// Our SOCKS5 dialer (added below) is the only outbound peer path, so the
		// built-in direct dialers must not race it. The dialer itself still falls
		// back to a direct dial when the proxy is unreachable, and the proxy does
		// per-destination splitting (domestic direct / foreign proxied).
		cc.DialForPeerConns = false
	}
	cc.Slogger = logging.New(cfg.BTLogLevel, "text")
	cc.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: cfg.DownloadDir, DisableMmap: true})
	cl, err := torrent.NewClient(cc)
	if err != nil {
		return nil, fmt.Errorf("starting bittorrent client: %w", err)
	}
	m.client = cl
	m.storage = cc.DefaultStorage.(storage.ClientImplCloser)

	// Send every outbound peer connection to the SOCKS5 entry point. The proxy
	// routes domestic peers out directly (fast) and foreign peers through the
	// VLESS tunnel. A direct dial is used only if the proxy is unreachable, and
	// can be disabled with MB_TORRENT_SOCKS5_ONLY=true.
	if cfg.TorrentSocks5 != "" {
		peerDialer := netx.NewFallbackDialer(cfg.TorrentSocks5)
		if cfg.TorrentSocksOnly {
			peerDialer = peerDialer.SocksOnly()
		}
		cl.AddDialer(dialer.WithNetwork{Network: "tcp", Dialer: peerDialer})
		log.Info("routing peer connections through SOCKS5 proxy",
			"addr", cfg.TorrentSocks5, "socksOnly", cfg.TorrentSocksOnly)
	}

	m.loadPersistedLimits(context.Background())
	m.restore()

	m.wg.Add(1)
	go m.loop()
	return m, nil
}

// Close stops sampling, cancels downloads, drops torrents and flushes state to disk.
// It is idempotent so it can be both deferred and called explicitly for ordered shutdown.
func (m *Manager) Close() error {
	m.closeOnce.Do(func() { m.closeErr = m.close() })
	return m.closeErr
}

func (m *Manager) close() error {
	close(m.done)
	m.wg.Wait()

	m.mu.RLock()
	tasks := make([]*Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		tasks = append(tasks, t)
	}
	m.mu.RUnlock()

	for _, t := range tasks {
		t.mu.Lock()
		if t.http != nil && t.http.cancel != nil {
			t.http.cancel()
		}
		t.mu.Unlock()
	}
	for _, t := range tasks {
		t.mu.Lock()
		done := t.httpDoneLocked()
		t.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		t.mu.Lock()
		if t.tor != nil {
			t.tor.Drop()
			t.tor = nil
		}
		if t.storageCloser != nil {
			t.storageCloser.Close()
		}
		row := t.toRow()
		t.dirty = false
		t.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := m.st.SaveTask(ctx, row); err != nil && !errors.Is(err, store.ErrNotFound) {
			m.log.Warn("persisting task on shutdown", "task", t.ID, "err", err)
		}
		cancel()
	}
	m.client.Close()
	m.storage.Close()
	m.http.CloseIdleConnections()
	m.taskWG.Wait()
	return nil
}

// safego runs fn in a background goroutine, converting a panic into a logged error plus a
// failed task instead of taking the whole process down.
func (m *Manager) safego(taskID string, fn func()) {
	m.taskWG.Add(1)
	go func() {
		defer m.taskWG.Done()
		defer func() {
			if rec := recover(); rec != nil {
				m.log.Error("task goroutine panicked", "task", taskID, "panic", rec, "stack", string(debug.Stack()))
				if t := m.get(taskID); t != nil {
					t.mu.Lock()
					t.Status = StatusFailed
					t.Error = "内部错误，任务已停止，可尝试重新开始"
					t.downSpeed, t.upSpeed = 0, 0
					t.dirty = true
					t.mu.Unlock()
					m.persist(t)
				}
			}
		}()
		fn()
	}()
}

func (t *Task) httpDoneLocked() <-chan struct{} {
	if t.http == nil {
		return nil
	}
	return t.http.done
}

// loop samples every task once a second, publishes snapshots and periodically flushes state.
func (m *Manager) loop() {
	defer m.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	flush := time.NewTicker(5 * time.Second)
	defer flush.Stop()
	for {
		select {
		case <-m.done:
			return
		case now := <-ticker.C:
			m.mu.RLock()
			tasks := make([]*Task, 0, len(m.tasks))
			for _, t := range m.tasks {
				tasks = append(tasks, t)
			}
			m.mu.RUnlock()
			snaps := make([]Snapshot, 0, len(tasks))
			for _, t := range tasks {
				t.sample(now)
				snaps = append(snaps, t.Snapshot(false))
			}
			sort.Slice(snaps, func(i, j int) bool { return snaps[i].CreatedAt.After(snaps[j].CreatedAt) })
			m.publish(snaps)
		case <-flush.C:
			m.mu.RLock()
			tasks := make([]*Task, 0, len(m.tasks))
			for _, t := range m.tasks {
				tasks = append(tasks, t)
			}
			m.mu.RUnlock()
			for _, t := range tasks {
				if t.isDirty() {
					m.persist(t)
				}
			}
		}
	}
}

func (t *Task) isDirty() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dirty
}

// sample refreshes the runtime figures of a task; it is called once per second by the loop.
func (t *Task) sample(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch t.Kind {
	case KindBT:
		t.sampleBT(now)
	case KindHTTP:
		t.sampleHTTP(now)
	}
}

func (t *Task) sampleHTTP(now time.Time) {
	if t.http != nil {
		t.Completed = t.http.completed.Load()
	}
	t.updateSpeeds(now)
	t.dirty = true
}

func (t *Task) updateSpeeds(now time.Time) {
	if dt := now.Sub(t.lastSample).Seconds(); dt > 0 {
		t.downSpeed = max(0, float64(t.Completed-t.lastCompleted)/dt)
		t.upSpeed = max(0, float64(t.Uploaded-t.lastUploaded)/dt)
	}
	t.lastCompleted, t.lastUploaded, t.lastSample = t.Completed, t.Uploaded, now
}

func (t *Task) sampleBT(now time.Time) {
	if t.tor == nil || t.tor.Info() == nil {
		return
	}
	st := t.tor.Stats()
	t.Downloaded = t.baseDownloaded + st.ConnStats.BytesReadUsefulData.Int64()
	t.Uploaded = t.baseUploaded + st.ConnStats.BytesWrittenData.Int64()
	t.peers = st.ActivePeers
	t.seeds = st.ConnectedSeeders
	t.recomputeProgressLocked()
	t.updateSpeeds(now)
	switch t.Status {
	case StatusDownloading:
		if t.Total > 0 && t.Completed >= t.Total {
			if t.shouldSeedLocked() {
				t.Status = StatusSeeding
			} else {
				t.finishLocked()
			}
		}
	case StatusSeeding:
		if !t.shouldSeedLocked() {
			t.finishLocked()
		} else if t.Completed < t.Total {
			t.Status = StatusDownloading
		}
	}
	t.dirty = true
}

func (t *Task) recomputeProgressLocked() {
	if t.tor == nil {
		return
	}
	files := t.tor.Files()
	var total, completed int64
	for i := range t.Files {
		torIndex := t.Files[i].torIndex
		if torIndex >= len(files) {
			continue
		}
		f := files[torIndex]
		t.Files[i].Completed = f.BytesCompleted()
		if t.isItemSelectedLocked(t.Files[i].Index) {
			total += f.Length()
			completed += t.Files[i].Completed
		}
	}
	t.Total, t.Completed = total, completed
}

func (t *Task) shouldSeedLocked() bool {
	if t.RatioLimit <= 0 {
		return true
	}
	den := t.Downloaded
	if den <= 0 {
		den = t.Total
	}
	if den <= 0 {
		return true
	}
	return float64(t.Uploaded)/float64(den) < t.RatioLimit
}

// finishLocked stops seeding on a task that has reached its share ratio.
func (t *Task) finishLocked() {
	if t.tor != nil {
		t.tor.DisallowDataUpload()
		t.tor.DisallowDataDownload()
	}
	t.Status = StatusCompleted
	t.Error = ""
	t.downSpeed, t.upSpeed = 0, 0
}

func (m *Manager) get(id string) *Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tasks[id]
}

func (m *Manager) findByInfoHash(ih string) *Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.tasks {
		t.mu.Lock()
		match := t.InfoHash == ih && t.Kind == KindBT
		t.mu.Unlock()
		if match {
			return t
		}
	}
	return nil
}

// toRow converts the in-memory task into its persisted shape. The caller holds t.mu.
func (t *Task) toRow() *store.Task {
	return &store.Task{
		ID: t.ID, Kind: t.Kind, Name: t.Name, Status: string(t.Status), URI: t.URI, InfoHash: t.InfoHash,
		SavePath: t.SavePath, Selected: t.Selected, TotalSize: t.Total, Completed: t.Completed,
		Downloaded: t.Downloaded, Uploaded: t.Uploaded, RatioLimit: t.RatioLimit, Error: t.Error,
		Meta: t.Meta, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func (m *Manager) persist(t *Task) {
	t.mu.Lock()
	row := t.toRow()
	t.dirty = false
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.st.SaveTask(ctx, row); err != nil && !errors.Is(err, store.ErrNotFound) {
		m.log.Warn("persisting task", "task", t.ID, "err", err)
	}
}

// resolveSavePath validates a user supplied sub-folder and returns its absolute path and the
// normalised relative form. Paths outside DownloadDir are rejected.
func (m *Manager) resolveSavePath(folder string) (abs string, rel string, err error) {
	base := m.cfg.DownloadDir
	folder = strings.TrimSpace(filepath.ToSlash(folder))
	if folder != "" {
		folder = strings.Trim(folder, "/")
		if strings.Contains(folder, "..") || filepath.IsAbs(folder) {
			return "", "", apperr.BadRequest("invalid_folder", "保存目录必须是下载目录内的相对子目录")
		}
	}
	abs = filepath.Join(base, filepath.FromSlash(folder))
	rel = folder
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", "", apperr.Internal("mkdir_failed", "创建保存目录失败").WithCause(err)
	}
	return abs, rel, nil
}

// Add creates a task. BitTorrent tasks start fetching metadata immediately; HTTP tasks
// probe the server and start downloading unless paused was requested.
func (m *Manager) Add(ctx context.Context, in AddInput) (*Task, error) {
	uri := strings.TrimSpace(in.URI)
	if len(in.TorrentBody) == 0 && uri == "" {
		return nil, apperr.BadRequest("uri_required", "请粘贴磁力链接、种子链接或 HTTP 直链")
	}
	kind := KindHTTP
	if len(in.TorrentBody) > 0 || classify(uri) == KindBT {
		kind = KindBT
	}
	absPath, rel, err := m.resolveSavePath(in.Folder)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	t := &Task{
		ID: newID(), Kind: kind, URI: uri, SavePath: absPath, Folder: rel,
		CreatedAt: now, UpdatedAt: now, RatioLimit: m.cfg.SeedRatio,
		Status: StatusResolving, Selected: "*", lastSample: now, Meta: "{}",
	}
	if in.Select != nil {
		t.Selected = encodeSelection(in.Select)
		t.selectedSet = decodeSelection(t.Selected)
	}
	if len(in.Headers) > 0 {
		t.Meta = encodeJSON(httpMeta{Headers: in.Headers})
	}
	var spec *torrent.TorrentSpec
	if kind == KindBT {
		spec, err = m.buildSpec(ctx, uri, in.TorrentBody)
		if err != nil {
			return nil, err
		}
		if !spec.InfoHash.IsZero() {
			if existing := m.findByInfoHash(spec.InfoHash.HexString()); existing != nil {
				return nil, apperr.Conflict("duplicate_torrent", "该种子已在任务列表中："+existing.Snapshot(false).Name)
			}
		}
	}
	m.mu.Lock()
	m.tasks[t.ID] = t
	m.mu.Unlock()

	t.mu.Lock()
	row := t.toRow()
	t.mu.Unlock()
	if err := m.st.InsertTask(ctx, row); err != nil {
		m.mu.Lock()
		delete(m.tasks, t.ID)
		m.mu.Unlock()
		return nil, apperr.Internal("insert_failed", "保存任务失败").WithCause(err)
	}

	if kind == KindBT {
		m.startBT(t, spec, in.Paused)
	} else if in.Paused {
		t.mu.Lock()
		t.Status = StatusPaused
		t.mu.Unlock()
		m.persist(t)
	} else {
		m.startHTTP(t)
	}
	return t, nil
}

// Get returns a task or a typed not-found error.
func (m *Manager) Get(id string) (*Task, error) {
	t := m.get(id)
	if t == nil {
		return nil, apperr.NotFound("task_not_found", "任务不存在")
	}
	return t, nil
}

// List returns snapshots of every task sorted newest first.
func (m *Manager) List(withFiles bool) []Snapshot {
	m.mu.RLock()
	tasks := make([]*Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		tasks = append(tasks, t)
	}
	m.mu.RUnlock()
	snaps := make([]Snapshot, 0, len(tasks))
	for _, t := range tasks {
		snaps = append(snaps, t.Snapshot(withFiles))
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].CreatedAt.After(snaps[j].CreatedAt) })
	return snaps
}

// Pause stops a task without discarding progress.
func (m *Manager) Pause(id string) error {
	t, err := m.Get(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Status == StatusPaused || t.Status == StatusCompleted {
		return nil
	}
	if t.tor != nil {
		t.tor.DisallowDataDownload()
		t.tor.DisallowDataUpload()
	}
	if d := t.http; d != nil && d.cancel != nil && !d.isDone() {
		d.cancel()
	}
	t.Status = StatusPaused
	t.downSpeed, t.upSpeed = 0, 0
	t.dirty = true
	return nil
}

// Resume continues a paused or failed task.
func (m *Manager) Resume(id string) error {
	t, err := m.Get(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if t.Status == StatusCompleted {
		t.mu.Unlock()
		return nil
	}
	if t.tor != nil {
		t.tor.AllowDataDownload()
		t.tor.AllowDataUpload()
	}
	if t.Kind == KindHTTP {
		wasDone := t.http == nil || t.http.isDone()
		t.Status = StatusResolving
		t.Error = ""
		t.dirty = true
		t.mu.Unlock()
		if wasDone {
			m.startHTTP(t)
		}
		return nil
	}
	if t.HasMetadata {
		t.Status = StatusDownloading
	} else {
		t.Status = StatusResolving
	}
	t.Error = ""
	t.dirty = true
	t.mu.Unlock()
	m.persist(t)
	return nil
}

// Delete removes a task; with deleteFiles the downloaded data is removed as well.
func (m *Manager) Delete(id string, deleteFiles bool) error {
	m.mu.Lock()
	t := m.tasks[id]
	delete(m.tasks, id)
	m.mu.Unlock()
	if t == nil {
		return apperr.NotFound("task_not_found", "任务不存在")
	}
	t.mu.Lock()
	if d := t.http; d != nil && d.cancel != nil {
		d.cancel()
	}
	tor := t.tor
	t.tor = nil
	if tor != nil {
		tor.Drop()
	}
	if t.storageCloser != nil {
		t.storageCloser.Close()
	}
	done := t.httpDoneLocked()
	t.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	if deleteFiles {
		if err := m.deleteTaskFiles(t); err != nil {
			m.log.Warn("deleting task files", "task", id, "err", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.st.DeleteTask(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return apperr.Internal("delete_failed", "删除任务失败").WithCause(err)
	}
	return nil
}

// deleteTaskFiles removes the files a task wrote, then prunes directories left empty.
func (m *Manager) deleteTaskFiles(t *Task) error {
	t.mu.Lock()
	paths := make([]string, 0, len(t.Files)+1)
	if t.Kind == KindBT {
		for _, f := range t.Files {
			rel := filepath.FromSlash(f.Path)
			if t.isDir {
				rel = filepath.Join(t.Name, rel)
			}
			paths = append(paths, filepath.Join(t.SavePath, rel))
		}
	} else if meta := decodeHTTPMeta(t.Meta); meta.FilePath != "" {
		paths = append(paths, meta.FilePath)
	} else if t.Name != "" {
		paths = append(paths, filepath.Join(t.SavePath, t.Name))
	}
	base := t.SavePath
	t.mu.Unlock()

	var errs []error
	for _, p := range paths {
		for _, cand := range []string{p, p + ".part"} {
			if err := os.Remove(cand); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		// Remove directories that became empty, never going above the task's save path.
		for dir := filepath.Dir(p); dir != base && strings.HasPrefix(dir, base); dir = filepath.Dir(dir) {
			if err := os.Remove(dir); err != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

// SelectFiles changes which files of a BitTorrent task are downloaded.
func (m *Manager) SelectFiles(id string, indices []int) (*Task, error) {
	t, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if t.Kind != KindBT {
		return nil, apperr.BadRequest("not_a_torrent", "只有种子任务可以选择文件")
	}
	t.mu.Lock()
	if !t.HasMetadata {
		return nil, apperr.BadRequest("no_metadata", "种子信息尚未获取，稍后再试")
	}
	t.Selected = encodeSelection(indices)
	t.selectedSet = decodeSelection(t.Selected)
	if t.selectedSet != nil {
		valid := make(map[int]bool, len(t.selectedSet))
		for i := range t.Files {
			if t.selectedSet[t.Files[i].Index] {
				valid[t.Files[i].Index] = true
			}
		}
		if len(valid) == 0 {
			return nil, apperr.BadRequest("empty_selection", "至少选择一个文件")
		}
		t.selectedSet = valid
	}
	t.applyPrioritiesLocked()
	t.recomputeProgressLocked()
	if t.Status == StatusCompleted {
		if t.tor != nil {
			t.tor.AllowDataDownload()
			t.tor.AllowDataUpload()
		}
		t.Status = StatusDownloading
	}
	t.dirty = true
	row := t.toRow()
	files := make([]store.File, 0, len(t.Files))
	for _, f := range t.Files {
		files = append(files, store.File{TaskID: t.ID, Index: f.Index, Path: f.Path, Size: f.Size})
	}
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.st.ReplaceFiles(ctx, t.ID, files); err != nil {
		return nil, apperr.Internal("persist_failed", "保存文件选择失败").WithCause(err)
	}
	if err := m.st.SaveTask(ctx, row); err != nil {
		return nil, apperr.Internal("persist_failed", "保存任务失败").WithCause(err)
	}
	return t, nil
}

// SetRatioLimit overrides the share ratio at which a task stops seeding (0 = forever).
func (m *Manager) SetRatioLimit(id string, ratio float64) error {
	t, err := m.Get(id)
	if err != nil {
		return err
	}
	if ratio < 0 {
		return apperr.BadRequest("invalid_ratio", "分享率不能为负数")
	}
	t.mu.Lock()
	t.RatioLimit = ratio
	t.dirty = true
	t.mu.Unlock()
	m.persist(t)
	return nil
}

// TorrentFile returns the live torrent handle and one of its files for streaming.
func (m *Manager) TorrentFile(id string, fileIndex int) (*torrent.Torrent, *torrent.File, error) {
	t, err := m.Get(id)
	if err != nil {
		return nil, nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Kind != KindBT || t.tor == nil || !t.HasMetadata {
		return nil, nil, apperr.BadRequest("no_metadata", "种子信息尚未获取，无法播放")
	}
	if fileIndex < 0 || fileIndex >= len(t.Files) {
		return nil, nil, apperr.NotFound("file_not_found", "文件不存在")
	}
	files := t.tor.Files()
	torIndex := t.Files[fileIndex].torIndex
	if torIndex >= len(files) {
		return nil, nil, apperr.NotFound("file_not_found", "文件不存在")
	}
	return t.tor, files[torIndex], nil
}

// TaskFileDiskPath returns the absolute on-disk path of a task file.
// For BT tasks the file is stored even while downloading; for HTTP tasks the file
// must be completed before it exists. Returns an error if the path can't be determined.
func (m *Manager) TaskFileDiskPath(id string, fileIndex int) (string, error) {
	t, err := m.Get(id)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Kind == KindHTTP {
		if meta := decodeHTTPMeta(t.Meta); meta.FilePath != "" {
			return meta.FilePath, nil
		}
		if t.Name != "" {
			return filepath.Join(t.SavePath, t.Name), nil
		}
		return "", apperr.BadRequest("not_ready", "文件尚未创建")
	}
	if t.Kind == KindBT {
		if !t.HasMetadata || t.tor == nil {
			return "", apperr.BadRequest("no_metadata", "种子信息尚未获取")
		}
		if fileIndex < 0 || fileIndex >= len(t.Files) {
			return "", apperr.NotFound("file_not_found", "文件不存在")
		}
		files := t.tor.Files()
		torIndex := t.Files[fileIndex].torIndex
		if torIndex >= len(files) {
			return "", apperr.NotFound("file_not_found", "文件不存在")
		}
		return filepath.Join(t.SavePath, files[torIndex].Path()), nil
	}
	return "", apperr.BadRequest("unsupported_kind", "不支持此任务类型")
}

// SetLimits changes the global bandwidth limits at runtime and persists them.
func (m *Manager) SetLimits(down, up int64) (Limits, error) {
	if down < 0 || up < 0 {
		return Limits{}, apperr.BadRequest("invalid_limit", "限速值不能为负数")
	}
	applyLimit(m.dl, down)
	applyLimit(m.ul, up)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = m.st.SetSetting(ctx, "download_limit", fmt.Sprint(down))
	_ = m.st.SetSetting(ctx, "upload_limit", fmt.Sprint(up))
	m.log.Info("bandwidth limits changed", "download", down, "upload", up)
	return Limits{Download: down, Upload: up}, nil
}

// Limits returns the effective global limits.
func (m *Manager) Limits() Limits {
	return Limits{Download: limitValue(m.dl), Upload: limitValue(m.ul)}
}

func (m *Manager) loadPersistedLimits(ctx context.Context) {
	if v, ok, err := m.st.GetSetting(ctx, "download_limit"); err == nil && ok {
		if n, err := parseInt(v); err == nil && n >= 0 {
			applyLimit(m.dl, n)
		}
	}
	if v, ok, err := m.st.GetSetting(ctx, "upload_limit"); err == nil && ok {
		if n, err := parseInt(v); err == nil && n >= 0 {
			applyLimit(m.ul, n)
		}
	}
}

// Stats aggregates the sampler's figures for the status bar.
func (m *Manager) Stats() Stats {
	m.mu.RLock()
	tasks := make([]*Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		tasks = append(tasks, t)
	}
	m.mu.RUnlock()
	s := Stats{ListenPort: m.cfg.TorrentPort, PublicIPs: []string{}}
	for _, ip := range m.client.PublicIPs() {
		s.PublicIPs = append(s.PublicIPs, ip.String())
	}
	for _, t := range tasks {
		snap := t.Snapshot(false)
		s.Torrents++
		switch snap.Status {
		case StatusDownloading, StatusResolving:
			s.Downloading++
		case StatusSeeding:
			s.Seeding++
		case StatusPaused:
			s.Paused++
		case StatusCompleted:
			s.Completed++
		case StatusFailed:
			s.Failed++
		}
		s.DownSpeed += snap.DownSpeed
		s.UpSpeed += snap.UpSpeed
	}
	s.Limits = m.Limits()
	return s
}

// Subscribe registers a listener for the once-per-second snapshot feed.
func (m *Manager) Subscribe() (<-chan []Snapshot, func()) {
	ch := make(chan []Snapshot, 4)
	m.subsMu.Lock()
	id := m.nextSub
	m.nextSub++
	m.subs[id] = ch
	m.subsMu.Unlock()
	cancel := func() {
		m.subsMu.Lock()
		if _, ok := m.subs[id]; ok {
			delete(m.subs, id)
			close(ch)
		}
		m.subsMu.Unlock()
	}
	return ch, cancel
}

func (m *Manager) publish(snaps []Snapshot) {
	m.subsMu.Lock()
	defer m.subsMu.Unlock()
	for _, ch := range m.subs {
		select {
		case ch <- snaps:
		default: // slow consumer: skip this tick rather than block the sampler
		}
	}
}

// restore re-creates every persisted task after a restart.
func (m *Manager) restore() {
	ctx := context.Background()
	rows, err := m.st.ListTasks(ctx)
	if err != nil {
		m.log.Error("loading tasks", "err", err)
		return
	}
	for _, row := range rows {
		t := &Task{
			ID: row.ID, Kind: row.Kind, URI: row.URI, SavePath: row.SavePath,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, RatioLimit: row.RatioLimit,
			Status: Status(row.Status), Selected: row.Selected, selectedSet: decodeSelection(row.Selected),
			baseDownloaded: row.Downloaded, baseUploaded: row.Uploaded, lastSample: time.Now(),
			Meta: row.Meta, Name: row.Name, InfoHash: row.InfoHash, Error: row.Error,
		}
		m.mu.Lock()
		m.tasks[t.ID] = t
		m.mu.Unlock()

		switch t.Kind {
		case KindBT:
			m.restoreBT(ctx, t, row)
		case KindHTTP:
			m.restoreHTTP(t, row)
		}
	}
	m.log.Info("restored tasks", "count", len(rows))
}

func (m *Manager) restoreBT(ctx context.Context, t *Task, row *store.Task) {
	// Prefer the copy persisted when metadata first arrived: it survives dead links and
	// uploaded .torrent files alike. Fall back to the original link, then to the bare infohash.
	spec, ok := m.loadTorrentFile(row.InfoHash)
	if !ok {
		var err error
		spec, err = m.buildSpec(ctx, t.URI, nil)
		if err != nil && row.InfoHash != "" {
			m.log.Warn("torrent file unavailable, falling back to infohash", "task", t.ID, "err", err)
			spec = &torrent.TorrentSpec{AddTorrentOpts: torrent.AddTorrentOpts{InfoHash: infohash.FromHexString(row.InfoHash)}}
			err = nil
		}
		if err != nil {
			m.failTask(t, err)
			return
		}
	}
	if row.Name != "" {
		spec.DisplayName = row.Name
	}
	tor, _, err := m.client.AddTorrentSpec(m.withStorage(spec, t.SavePath))
	if err != nil {
		m.failTask(t, err)
		return
	}
	t.mu.Lock()
	t.tor = tor
	t.storageCloser = spec.Storage.(storage.ClientImplCloser)
	stored := t.Status
	if stored == StatusDownloading || stored == StatusSeeding {
		t.Status = StatusResolving
	}
	t.mu.Unlock()
	m.safego(t.ID, func() { m.resolveBT(t.ID, stored) })
}

func (m *Manager) restoreHTTP(t *Task, row *store.Task) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch Status(row.Status) {
	case StatusDownloading, StatusResolving:
		t.Status = StatusResolving
		t.Error = ""
		t.mu.Unlock()
		m.startHTTP(t)
		t.mu.Lock()
	case StatusFailed, StatusPaused, StatusCompleted:
		// left as-is; the user resumes explicitly
	}
}

func (m *Manager) failTask(t *Task, err error) {
	m.log.Error("task failed", "task", t.ID, "err", err)
	t.mu.Lock()
	t.Status = StatusFailed
	t.Error = err.Error()
	t.dirty = true
	t.mu.Unlock()
	m.persist(t)
}

// unlimitedBurst keeps the token bucket non-empty when unlimited. The BitTorrent engine
// refuses to open peer connections while DownloadRateLimiter.Tokens() is zero, so an
// Inf limiter must still carry a positive burst.
const unlimitedBurst = 1 << 30

func newLimiter(bps int64) *rate.Limiter {
	if bps <= 0 {
		return rate.NewLimiter(rate.Inf, unlimitedBurst)
	}
	return rate.NewLimiter(rate.Limit(bps), burstFor(bps))
}

func applyLimit(l *rate.Limiter, bps int64) {
	if bps <= 0 {
		l.SetLimit(rate.Inf)
		l.SetBurst(unlimitedBurst)
		return
	}
	l.SetLimit(rate.Limit(bps))
	l.SetBurst(burstFor(bps))
}

func limitValue(l *rate.Limiter) int64 {
	if l.Limit() == rate.Inf {
		return 0
	}
	return int64(l.Limit())
}

// burstFor keeps the burst large enough for a 256 KiB read while staying proportional to the limit.
func burstFor(bps int64) int {
	return int(min(max(bps, int64(512<<10)), int64(8<<20)))
}

func (m *Manager) withStorage(spec *torrent.TorrentSpec, savePath string) *torrent.TorrentSpec {
	spec.Storage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: savePath, DisableMmap: true})
	return spec
}

// torrentPath is where the metainfo of an infohash is persisted.
func (m *Manager) torrentPath(infoHash string) string {
	return filepath.Join(m.cfg.DataDir, "torrents", infoHash+".torrent")
}

// saveTorrentFile writes the metainfo next to the database once, so the task can be
// restored after a restart even if the original magnet or URL has stopped working.
func (m *Manager) saveTorrentFile(mi *metainfo.MetaInfo) {
	if mi == nil || len(mi.InfoBytes) == 0 {
		return
	}
	path := m.torrentPath(mi.HashInfoBytes().HexString())
	if _, err := os.Stat(path); err == nil {
		return
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		m.log.Warn("encoding torrent file", "err", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.log.Warn("creating torrents directory", "err", err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		m.log.Warn("writing torrent file", "path", path, "err", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		m.log.Warn("renaming torrent file", "path", path, "err", err)
	}
}

// loadTorrentFile reads a persisted metainfo and turns it into a spec with default trackers.
func (m *Manager) loadTorrentFile(infoHash string) (*torrent.TorrentSpec, bool) {
	if infoHash == "" {
		return nil, false
	}
	data, err := os.ReadFile(m.torrentPath(infoHash))
	if err != nil {
		return nil, false
	}
	spec, err := specFromTorrentBytes(data)
	if err != nil {
		m.log.Warn("persisted torrent file is corrupt", "infoHash", infoHash, "err", err)
		return nil, false
	}
	return m.withDefaultTrackers(spec), true
}

// buildSpec turns a magnet link, infohash, torrent URL or uploaded bytes into a TorrentSpec,
// appending the configured default trackers as an extra tier.
func (m *Manager) buildSpec(ctx context.Context, uri string, body []byte) (*torrent.TorrentSpec, error) {
	var spec *torrent.TorrentSpec
	var err error
	switch {
	case len(body) > 0:
		spec, err = specFromTorrentBytes(body)
	case strings.HasPrefix(uri, "magnet:"):
		spec, err = torrent.TorrentSpecFromMagnetUri(uri)
	case isInfoHash(uri):
		spec = &torrent.TorrentSpec{AddTorrentOpts: torrent.AddTorrentOpts{InfoHash: infohash.FromHexString(uri)}, DisplayName: uri}
	case isHTTPURL(uri) && looksLikeTorrentURL(uri):
		var data []byte
		data, err = m.fetchTorrent(ctx, uri)
		if err == nil {
			spec, err = specFromTorrentBytes(data)
		}
	default:
		err = errors.New("unsupported link")
	}
	if err != nil {
		return nil, apperr.BadRequest("invalid_torrent", "无法解析该链接："+err.Error())
	}
	return m.withDefaultTrackers(spec), nil
}

// withDefaultTrackers appends the configured trackers as an extra tier, skipping duplicates.
func (m *Manager) withDefaultTrackers(spec *torrent.TorrentSpec) *torrent.TorrentSpec {
	existing := map[string]bool{}
	for _, tier := range spec.Trackers {
		for _, u := range tier {
			existing[u] = true
		}
	}
	extra := make([]string, 0, len(m.cfg.Trackers))
	for _, u := range m.cfg.Trackers {
		if !existing[u] {
			extra = append(extra, u)
		}
	}
	if len(extra) > 0 {
		spec.Trackers = append(spec.Trackers, extra)
	}
	return spec
}

func specFromTorrentBytes(body []byte) (*torrent.TorrentSpec, error) {
	if len(body) > maxTorrentFileBytes {
		return nil, fmt.Errorf("torrent file too large (%d bytes)", len(body))
	}
	mi, err := metainfo.Load(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("invalid torrent file: %w", err)
	}
	return torrent.TorrentSpecFromMetaInfoErr(mi)
}

func (m *Manager) fetchTorrent(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent(m.cfg))
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("torrent URL returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTorrentFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxTorrentFileBytes {
		return nil, errors.New("torrent file too large")
	}
	if len(data) == 0 || data[0] != 'd' {
		return nil, errors.New("response is not a bencoded torrent")
	}
	return data, nil
}

func userAgent(cfg *config.Config) string { return "magnetbox/" + config.Version }

func newID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return "t" + hex.EncodeToString(b)
}

func encodeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func parseInt(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscan(strings.TrimSpace(s), &n)
	return n, err
}

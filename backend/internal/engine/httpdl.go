package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// httpMeta is the JSON blob stored in tasks.meta for HTTP tasks.
type httpMeta struct {
	Headers  map[string]string `json:"headers,omitempty"`
	FilePath string            `json:"filePath,omitempty"`
	Resume   *httpResume       `json:"resume,omitempty"`
}

// httpResume is enough state to continue an interrupted segmented download.
type httpResume struct {
	URL          string    `json:"url"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"lastModified,omitempty"`
	Total        int64     `json:"total"`
	AcceptRanges bool      `json:"acceptRanges"`
	FilePath     string    `json:"filePath"`
	Segments     []segment `json:"segments"`
}

// segment is one byte range of the target file; End is inclusive, -1 means "until EOF".
type segment struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Done  int64 `json:"done"`
}

func (s *segment) length() int64 {
	if s.End < 0 {
		return -1
	}
	return s.End - s.Start + 1
}

// errPromoted signals that an HTTP task turned out to be a .torrent file and became a BT task.
var errPromoted = errors.New("promoted to torrent")

const (
	maxSegmentAttempts = 6
	readChunk          = 256 << 10
)

// httpDownloader runs the segmented download of a single HTTP task.
type httpDownloader struct {
	m         *Manager
	t         *Task
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	completed atomic.Int64
	segMu     sync.Mutex
	url       string
	info      *probeResult
	segs      []segment

	// Concurrency control: starts at the configured connection count and halves whenever
	// the server signals overload (HTTP 429), so a rate-limited server degrades gracefully.
	concMu     sync.Mutex
	concCond   *sync.Cond
	active     int
	maxActive  int
}

// startHTTP launches the downloader for a task unless one is already running.
func (m *Manager) startHTTP(t *Task) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Kind != KindHTTP || t.Status == StatusCompleted {
		return
	}
	if t.http != nil && !t.http.isDone() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &httpDownloader{m: m, t: t, ctx: ctx, cancel: cancel, done: make(chan struct{}), maxActive: m.cfg.HTTPConnections}
	d.concCond = sync.NewCond(&d.concMu)
	t.http = d
	t.Status = StatusResolving
	t.Error = ""
	t.dirty = true
	m.safego(t.ID, d.run)
}

// acquire takes one of the active connection slots, blocking while the task is throttled.
func (d *httpDownloader) acquire() {
	d.concMu.Lock()
	for d.active >= d.maxActive {
		d.concCond.Wait()
	}
	d.active++
	d.concMu.Unlock()
}

func (d *httpDownloader) release() {
	d.concMu.Lock()
	d.active--
	d.concCond.Broadcast()
	d.concMu.Unlock()
}

// throttle halves the allowed concurrency in response to server-side rate limiting.
func (d *httpDownloader) throttle() {
	d.concMu.Lock()
	if d.maxActive > 1 {
		d.maxActive = max(1, d.maxActive/2)
		d.concMu.Unlock()
		d.m.log.Info("http concurrency reduced after rate limiting", "task", d.t.ID, "maxActive", d.maxActive)
		return
	}
	d.concMu.Unlock()
}

func (d *httpDownloader) isDone() bool {
	select {
	case <-d.done:
		return true
	default:
		return false
	}
}

func (d *httpDownloader) run() {
	defer close(d.done)
	err := d.download()
	t := d.t
	t.mu.Lock()
	if errors.Is(err, errPromoted) {
		t.dirty = true
		t.mu.Unlock()
		return
	}
	if err != nil {
		if d.ctx.Err() != nil {
			t.downSpeed, t.upSpeed = 0, 0
		} else {
			t.Status = StatusFailed
			t.Error = err.Error()
			t.downSpeed, t.upSpeed = 0, 0
		}
		t.dirty = true
	} else {
		t.Status = StatusCompleted
		t.Error = ""
		t.Completed = d.completed.Load()
		if t.Total <= 0 {
			t.Total = t.Completed
		}
		t.downSpeed, t.upSpeed = 0, 0
		meta := decodeHTTPMeta(t.Meta)
		meta.Resume = nil
		t.Meta = encodeJSON(meta)
		t.dirty = true
	}
	row := t.toRow()
	t.mu.Unlock()
	d.m.persistRow(row, nil)
}

type probeResult struct {
	finalURL     string
	status       int
	total        int64
	acceptRanges bool
	etag         string
	lastModified string
	contentType  string
	disposition  string
}

// download performs probe → (resume|split) → parallel segment transfer → finalise.
func (d *httpDownloader) download() error {
	t := d.t
	t.mu.Lock()
	uri := t.URI
	savePath := t.SavePath
	meta := decodeHTTPMeta(t.Meta)
	t.mu.Unlock()

	probe, err := d.probeWithRetry(d.ctx, uri, meta.Headers)
	if err != nil {
		return err
	}
	if isTorrentContentType(probe.contentType) {
		body, err := d.fetchWhole(d.ctx, probe, meta.Headers)
		if err != nil {
			return err
		}
		return d.m.promoteToBT(t, body)
	}
	d.info = probe
	d.url = probe.finalURL

	segs, resumable := d.restoreSegments(meta.Resume, probe)
	filePath := filepath.Join(savePath, d.pickName(probe))
	if resumable && meta.Resume.FilePath != "" {
		filePath = meta.Resume.FilePath
		segs = meta.Resume.Segments
	}
	if !resumable {
		segs = splitSegments(probe.total, probe.acceptRanges, d.m.cfg.HTTPConnections)
	}
	d.segs = segs

	file, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("创建文件失败: %w", err)
	}
	if probe.total > 0 {
		if err := file.Truncate(probe.total); err != nil {
			file.Close()
			return fmt.Errorf("预分配文件失败: %w", err)
		}
	}
	var sum int64
	for i := range segs {
		sum += segs[i].Done
	}
	d.completed.Store(sum)

	t.mu.Lock()
	t.Name = filepath.Base(filePath)
	t.Total = probe.total
	t.Completed = sum
	meta.FilePath = filePath
	meta.Resume = d.resumeState(segs, probe, filePath)
	t.Meta = encodeJSON(meta)
	t.Status = StatusDownloading
	t.dirty = true
	row := t.toRow()
	t.mu.Unlock()
	d.m.persistRow(row, nil)

	// Persist resume state periodically so a crash loses at most a few seconds of work.
	saveTicker := time.NewTicker(3 * time.Second)
	defer saveTicker.Stop()
	saveDone := make(chan struct{})
	go func() {
		for {
			select {
			case <-saveDone:
				return
			case <-saveTicker.C:
				d.saveResume(probe, filePath)
			}
		}
	}()

	g, gctx := errgroupWithContext(d.ctx)
	for i := range segs {
		s := &segs[i]
		if l := s.length(); (l >= 0 && s.Done >= l) || (l < 0 && d.ctx.Err() != nil) {
			continue
		}
		g.Go(func() error { return d.runSegment(gctx, s, file) })
	}
	gErr := g.Wait()
	close(saveDone)
	file.Sync()
	file.Close()

	t.mu.Lock()
	if gErr == nil {
		meta.Resume = nil
	} else {
		meta.Resume = d.resumeState(segs, probe, filePath)
	}
	t.Meta = encodeJSON(meta)
	t.mu.Unlock()
	return gErr
}

func (d *httpDownloader) resumeState(segs []segment, probe *probeResult, filePath string) *httpResume {
	d.segMu.Lock()
	defer d.segMu.Unlock()
	cp := make([]segment, len(segs))
	copy(cp, segs)
	return &httpResume{
		URL: d.t.URI, ETag: probe.etag, LastModified: probe.lastModified, Total: probe.total,
		AcceptRanges: probe.acceptRanges, Segments: cp, FilePath: filePath,
	}
}

func (d *httpDownloader) saveResume(probe *probeResult, filePath string) {
	state := d.resumeState(d.segs, probe, filePath)
	d.t.mu.Lock()
	if d.t.Status == StatusDownloading {
		meta := decodeHTTPMeta(d.t.Meta)
		meta.Resume = state
		d.t.Meta = encodeJSON(meta)
		d.t.dirty = true
	}
	d.t.mu.Unlock()
}

// restoreSegments decides whether the stored resume state still matches the server.
func (d *httpDownloader) restoreSegments(r *httpResume, probe *probeResult) ([]segment, bool) {
	if r == nil || len(r.Segments) == 0 || r.URL != d.t.URI || !r.AcceptRanges {
		return nil, false
	}
	if r.Total != probe.total || r.AcceptRanges != probe.acceptRanges {
		return nil, false
	}
	if r.ETag != "" && probe.etag != "" && r.ETag != probe.etag {
		return nil, false
	}
	if r.LastModified != "" && probe.lastModified != "" && r.LastModified != probe.lastModified {
		return nil, false
	}
	if r.FilePath == "" {
		return nil, false
	}
	if st, err := os.Stat(r.FilePath); err != nil || st.Size() != r.Total {
		return nil, false
	}
	for i := range r.Segments {
		if l := r.Segments[i].length(); l >= 0 && r.Segments[i].Done > l {
			return nil, false
		}
	}
	return r.Segments, true
}

// splitSegments divides the file into at most conns ranges of at least minSegmentBytes.
func splitSegments(total int64, acceptRanges bool, conns int) []segment {
	if !acceptRanges || total <= 0 {
		end := int64(-1) // unknown size: stream until EOF
		if total > 0 {
			end = total - 1
		}
		return []segment{{Start: 0, End: end}}
	}
	n := int(min(int64(conns), (total+minSegmentBytes-1)/minSegmentBytes))
	if n < 1 {
		n = 1
	}
	segs := make([]segment, 0, n)
	for i := 0; i < n; i++ {
		start := total * int64(i) / int64(n)
		end := total*int64(i+1)/int64(n) - 1
		segs = append(segs, segment{Start: start, End: end})
	}
	return segs
}

// runSegment downloads one byte range with exponential backoff between attempts.
func (d *httpDownloader) runSegment(ctx context.Context, s *segment, file *os.File) error {
	buf := make([]byte, readChunk)
	backoff := time.Second
	var lastErr error
	for attempt := 0; ; attempt++ {
		if attempt >= maxSegmentAttempts {
			return fmt.Errorf("分段 %d-%d 多次重试失败: %w", s.Start, s.End, lastErr)
		}
		d.acquire()
		err := d.fetchRange(ctx, s, file, buf)
		d.release()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var pe *permanentError
		if errors.As(err, &pe) {
			return pe
		}
		var rae *retryAfterError
		if errors.As(err, &rae) {
			d.throttle()
			backoff = max(backoff, rae.delay)
		}
		lastErr = err
		wait := backoff + time.Duration(rand.Int64N(int64(500*time.Millisecond)))
		d.m.log.Warn("http segment retry", "task", d.t.ID, "segment", fmt.Sprintf("%d-%d", s.Start, s.End),
			"done", s.Done, "attempt", attempt+1, "max", maxSegmentAttempts, "wait", wait.Round(time.Millisecond), "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

func permanent(format string, args ...any) error {
	return &permanentError{err: fmt.Errorf(format, args...)}
}

// retryAfterError marks a failure as transient with a server-advised cooldown.
type retryAfterError struct {
	delay time.Duration
	err   error
}

func (e *retryAfterError) Error() string { return e.err.Error() }
func (e *retryAfterError) Unwrap() error { return e.err }

// parseRetryAfter reads a Retry-After header (delta-seconds or HTTP-date); it returns 0 when absent.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		return min(time.Duration(secs)*time.Second, 2*time.Minute)
	}
	if when, err := http.ParseTime(v); err == nil {
		return min(time.Until(when), 2*time.Minute)
	}
	return 0
}

func (d *httpDownloader) fetchRange(ctx context.Context, s *segment, file *os.File, buf []byte) error {
	offset := s.Start + s.Done
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return permanent("无效的链接: %v", err)
	}
	req.Header.Set("User-Agent", userAgent(d.m.cfg))
	if s.End >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, s.End))
	} else if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	if d.info.etag != "" {
		req.Header.Set("If-Range", d.info.etag)
	}
	if err := applyCustomHeaders(req, decodeHTTPMeta(d.t.Meta).Headers); err != nil {
		return permanent("%v", err)
	}
	resp, err := d.m.http.Do(req)
	if err != nil {
		return fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusRequestedRangeNotSatisfiable:
		if l := s.length(); l >= 0 && s.Done >= l {
			return nil
		}
		return permanent("服务器不支持续传 (HTTP 416)")
	case http.StatusPartialContent, http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		return permanent("资源不存在 (HTTP %d)", resp.StatusCode)
	case http.StatusUnauthorized, http.StatusForbidden:
		return permanent("服务器拒绝访问 (HTTP %d)", resp.StatusCode)
	case http.StatusTooManyRequests:
		delay := parseRetryAfter(resp.Header.Get("Retry-After"))
		if delay <= 0 {
			delay = 5 * time.Second
		}
		return &retryAfterError{delay: delay, err: fmt.Errorf("请求过于频繁 (HTTP 429)，%ds 后重试", int(delay.Seconds()))}
	default:
		if resp.StatusCode >= 500 {
			return fmt.Errorf("服务器错误 (HTTP %d)", resp.StatusCode)
		}
		return permanent("意外的响应 (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusOK && offset != 0 {
		return permanent("服务器忽略了 Range 请求，无法续传")
	}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if s.End >= 0 {
				room := s.End - (s.Start + s.Done) + 1
				n = int(min(int64(n), room))
				if n == 0 {
					break
				}
			}
			if err := d.m.dl.WaitN(ctx, n); err != nil {
				return err
			}
			if _, err := file.WriteAt(buf[:n], s.Start+s.Done); err != nil {
				return permanent("写入文件失败: %v", err)
			}
			d.segMu.Lock()
			s.Done += int64(n)
			d.segMu.Unlock()
			d.completed.Add(int64(n))
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return fmt.Errorf("连接中断: %w", rerr)
		}
	}
	if l := s.length(); l >= 0 && s.Done < l {
		return fmt.Errorf("连接提前结束 (%d/%d 字节)", s.Done, l)
	}
	return nil
}

// probeWithRetry retries transient probe failures (overload, 5xx, network hiccups) with backoff.
func (d *httpDownloader) probeWithRetry(ctx context.Context, rawURL string, headers map[string]string) (*probeResult, error) {
	backoff := time.Second
	for attempt := 1; ; attempt++ {
		pr, err := d.probe(ctx, rawURL, headers)
		if err == nil {
			return pr, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var pe *permanentError
		if errors.As(err, &pe) {
			return nil, pe
		}
		var rae *retryAfterError
		if errors.As(err, &rae) {
			backoff = max(backoff, rae.delay)
		}
		if attempt >= maxSegmentAttempts {
			return nil, err
		}
		d.m.log.Warn("http probe retry", "task", d.t.ID, "attempt", attempt, "wait", backoff, "err", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// probe issues a 1-byte range request to learn size, range support and validators.
func (d *httpDownloader) probe(ctx context.Context, rawURL string, headers map[string]string) (*probeResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, permanent("无效的链接: %v", err)
	}
	req.Header.Set("User-Agent", userAgent(d.m.cfg))
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept", "*/*")
	if err := applyCustomHeaders(req, headers); err != nil {
		return nil, permanent("%v", err)
	}
	resp, err := d.m.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接失败: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))

	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent:
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, permanent("资源不存在 (HTTP %d)", resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, permanent("服务器拒绝访问 (HTTP %d)，可在高级选项中添加 Referer/Cookie", resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests:
		delay := parseRetryAfter(resp.Header.Get("Retry-After"))
		if delay <= 0 {
			delay = 5 * time.Second
		}
		return nil, &retryAfterError{delay: delay, err: fmt.Errorf("服务器限流 (HTTP 429)，%ds 后重试", int(delay.Seconds()))}
	default:
		return nil, fmt.Errorf("服务器返回 HTTP %d", resp.StatusCode)
	}
	pr := &probeResult{
		finalURL:     resp.Request.URL.String(),
		status:       resp.StatusCode,
		etag:         resp.Header.Get("ETag"),
		lastModified: resp.Header.Get("Last-Modified"),
		contentType:  strings.ToLower(resp.Header.Get("Content-Type")),
		disposition:  resp.Header.Get("Content-Disposition"),
	}
	if resp.StatusCode == http.StatusPartialContent {
		pr.total = parseContentRangeTotal(resp.Header.Get("Content-Range"))
		if pr.total > 0 {
			pr.acceptRanges = true
		} else {
			pr.total = -1
		}
	} else {
		pr.total = resp.ContentLength
	}
	return pr, nil
}

// fetchWhole reads the whole body (used when the URL turns out to point at a .torrent file).
func (d *httpDownloader) fetchWhole(ctx context.Context, probe *probeResult, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.t.URI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent(d.m.cfg))
	_ = applyCustomHeaders(req, headers)
	resp, err := d.m.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("torrent URL returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTorrentFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxTorrentFileBytes || len(body) == 0 || body[0] != 'd' {
		return nil, errors.New("response is not a bencoded torrent")
	}
	return body, nil
}

// pickName derives a unique file name from the response headers or the final URL.
func (d *httpDownloader) pickName(probe *probeResult) string {
	name := filenameFromDisposition(probe.disposition)
	if name == "" {
		if u, err := url.Parse(probe.finalURL); err == nil {
			if p, err := url.PathUnescape(u.Path); err == nil {
				name = path.Base(p)
			}
		}
	}
	name = sanitizeFilename(name)
	if filepath.Ext(name) == "" {
		// A URL without an extension (…/download?id=1): recover one from the Content-Type.
		if ext := extForContentType(probe.contentType); ext != "" {
			name += ext
		}
	}
	if name == "" || name == "." || name == "/" {
		name = fmt.Sprintf("download-%d", time.Now().Unix())
	}
	candidate := filepath.Join(d.t.SavePath, name)
	if _, err := os.Stat(candidate); err == nil {
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		for i := 1; i < 1000; i++ {
			alt := filepath.Join(d.t.SavePath, fmt.Sprintf("%s (%d)%s", stem, i, ext))
			if _, err := os.Stat(alt); errors.Is(err, os.ErrNotExist) {
				return fmt.Sprintf("%s (%d)%s", stem, i, ext)
			}
		}
	}
	return name
}

// promoteToBT converts an HTTP task into a BitTorrent task in place.
func (m *Manager) promoteToBT(t *Task, body []byte) error {
	spec, err := m.buildSpec(context.Background(), "", body)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.Kind = KindBT
	t.http = nil
	t.Meta = "{}"
	t.Status = StatusResolving
	t.Name = ""
	row := t.toRow()
	t.mu.Unlock()
	ctx, cancel := contextWithTimeout(10 * time.Second)
	if err := m.st.SaveTask(ctx, row); err != nil {
		m.log.Warn("persisting promoted task", "task", t.ID, "err", err)
	}
	cancel()
	m.startBT(t, spec, false)
	return errPromoted
}

func decodeHTTPMeta(s string) httpMeta {
	var meta httpMeta
	if s != "" {
		_ = jsonUnmarshal(s, &meta)
	}
	if meta.Headers == nil {
		meta.Headers = map[string]string{}
	}
	return meta
}

func applyCustomHeaders(req *http.Request, headers map[string]string) error {
	for k, v := range headers {
		switch http.CanonicalHeaderKey(k) {
		case "Host", "Content-Length", "Range", "If-Range", "Transfer-Encoding", "Connection":
			return fmt.Errorf("不允许自定义请求头 %s", k)
		}
		req.Header.Set(k, v)
	}
	return nil
}

func parseContentRangeTotal(v string) int64 {
	// Content-Range: bytes 0-0/123456
	v = strings.TrimSpace(v)
	i := strings.LastIndex(v, "/")
	if i < 0 || i == len(v)-1 {
		return -1
	}
	var n int64
	if _, err := fmt.Sscan(v[i+1:], &n); err != nil {
		return -1
	}
	return n
}

// contentExtensions maps MIME types to the extension used when a URL carries none.
var contentExtensions = map[string]string{
	"video/mp4": ".mp4", "video/x-m4v": ".m4v", "video/x-matroska": ".mkv", "video/webm": ".webm",
	"video/quicktime": ".mov", "video/mp2t": ".ts", "video/x-msvideo": ".avi", "video/mpeg": ".mpg",
	"audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/x-m4a": ".m4a", "audio/aac": ".aac",
	"audio/flac": ".flac", "audio/x-flac": ".flac", "audio/ogg": ".ogg", "audio/wav": ".wav",
	"application/zip": ".zip", "application/x-zip-compressed": ".zip", "application/x-7z-compressed": ".7z",
	"application/gzip": ".gz", "application/x-gzip": ".gz", "application/x-rar-compressed": ".rar",
	"application/vnd.rar": ".rar", "application/pdf": ".pdf", "text/plain": ".txt",
	"application/x-iso9660-image": ".iso", "application/iso9660-image": ".iso",
	"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif",
}

func extForContentType(ct string) string {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return contentExtensions[strings.TrimSpace(ct)]
}

func isTorrentContentType(ct string) bool {
	return strings.Contains(ct, "bittorrent")
}

// filenameFromDisposition extracts the file name from a Content-Disposition header.
// mime.ParseMediaType decodes RFC 2231 encoded (filename*=UTF-8''...) values transparently.
func filenameFromDisposition(v string) string {
	if v == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(v)
	if err == nil {
		if fn := params["filename"]; fn != "" {
			return fn
		}
	}
	// Fallback for malformed headers that ParseMediaType rejects.
	lower := strings.ToLower(v)
	i := strings.Index(lower, "filename=")
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(v[i+len("filename="):])
	if j := strings.IndexAny(rest, ";\r\n"); j >= 0 {
		rest = rest[:j]
	}
	return strings.Trim(strings.TrimSpace(rest), `"`)
}

var filenameReplacer = strings.NewReplacer(
	"\\", "_", "/", "_", ":", "_", "*", "_", "?", "_", `"`, "_", "<", "_", ">", "_", "|", "_",
	"\x00", "", "\n", " ", "\r", " ", "\t", " ",
)

// sanitizeFilename strips path separators and control characters from a file name.
func sanitizeFilename(name string) string {
	name = filenameReplacer.Replace(name)
	name = strings.TrimSpace(name)
	if len(name) > 200 {
		ext := filepath.Ext(name)
		name = name[:200-len(ext)] + ext
	}
	if strings.HasSuffix(name, ".part") {
		name += "_"
	}
	return name
}

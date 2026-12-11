package api

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"magnetbox/internal/apperr"
	"magnetbox/internal/engine"
	"magnetbox/internal/store"
)

// Resumable uploads.
//
// A large file is uploaded as an ordered sequence of chunks so a dropped
// connection only costs the current chunk instead of the whole file. The
// protocol is intentionally small (a subset of tus):
//
//	POST   /api/upload/session          create -> {id, offset, chunkSize}
//	HEAD   /api/upload/session/{id}     current offset
//	PATCH  /api/upload/session/{id}     append a chunk (Upload-Offset header)
//	POST   /api/upload/session/{id}/finish  move the completed file into place
//	DELETE /api/upload/session/{id}     discard the partial file
//
// Chunks are appended to a hidden ".uploads" directory on the same filesystem
// as the download root, so finishing is an atomic rename. The directory name
// starts with a dot, which keep both safePath and the library scanner out of it.

const (
	uploadDirName      = ".uploads"
	uploadSessionTTL   = 24 * time.Hour
	uploadChunkSize    = 8 << 20  // advertised to clients
	uploadChunkMaxSize = 64 << 20 // hard cap on a single PATCH body
)

type uploadSession struct {
	id      string
	name    string
	folder  string
	size    int64
	part    string
	final   string
	mu      sync.Mutex
	created time.Time
	updated time.Time
}

type uploadSessionStore struct {
	mu sync.Mutex
	m  map[string]*uploadSession
}

func newUploadSessionStore() *uploadSessionStore {
	return &uploadSessionStore{m: make(map[string]*uploadSession)}
}

func (u *uploadSessionStore) add(s *uploadSession) {
	u.mu.Lock()
	u.m[s.id] = s
	u.mu.Unlock()
}

func (u *uploadSessionStore) get(id string) *uploadSession {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.m[id]
}

func (u *uploadSessionStore) remove(id string) {
	u.mu.Lock()
	delete(u.m, id)
	u.mu.Unlock()
}

func (u *uploadSessionStore) snapshot() []*uploadSession {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]*uploadSession, 0, len(u.m))
	for _, s := range u.m {
		out = append(out, s)
	}
	return out
}

// uploads is the lazily created session store (tests may build a Server without
// calling New).
func (s *Server) uploadSessions() *uploadSessionStore {
	s.uploadOnce.Do(func() {
		s.uploadStore = newUploadSessionStore()
	})
	return s.uploadStore
}

// uploadPartSize returns the number of bytes currently on disk for a session.
func (s *Server) uploadPartSize(sess *uploadSession) int64 {
	info, err := os.Stat(sess.part)
	if err != nil {
		return 0
	}
	return info.Size()
}

// uploadDir returns the hidden spool directory, creating it on demand.
func (s *Server) uploadDir() (string, error) {
	root, err := s.downloadRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, uploadDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

type uploadCreateRequest struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Folder string `json:"folder"`
}

type uploadSessionJSON struct {
	ID        string `json:"id"`
	Offset    int64  `json:"offset"`
	ChunkSize int64  `json:"chunkSize"`
}

// handleUploadCreate opens a resumable upload session.
func (s *Server) handleUploadCreate(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	var req uploadCreateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(req.Name), "\\", "/"))
	if name == "" || name == "." || name == ".." || len(name) > 255 {
		s.respondError(w, r, apperr.BadRequest("invalid_filename", "文件名无效"))
		return
	}
	if req.Size <= 0 {
		s.respondError(w, r, apperr.BadRequest("empty_file", "文件为空"))
		return
	}
	if max := s.cfg.UploadMaxBytes; max > 0 && req.Size > max {
		s.respondError(w, r, apperr.BadRequest("file_too_large", "文件超过上传大小限制"))
		return
	}

	dir, err := s.safePath(req.Folder, true)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.respondError(w, r, err)
		return
	}
	final := filepath.Join(dir, name)
	if _, err := os.Lstat(final); err == nil {
		s.respondError(w, r, apperr.Conflict("file_exists", "同名文件已存在"))
		return
	}

	spool, err := s.uploadDir()
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	id := newID()
	part := filepath.Join(spool, id+".part")
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	_ = f.Close()

	now := time.Now()
	sess := &uploadSession{
		id: id, name: name, folder: req.Folder, size: req.Size,
		part: part, final: final, created: now, updated: now,
	}
	s.uploadSessions().add(sess)

	w.Header().Set("Upload-Offset", "0")
	w.Header().Set("Upload-Length", strconv.FormatInt(req.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, uploadSessionJSON{ID: id, Offset: 0, ChunkSize: uploadChunkSize})
}

// handleUploadHead reports how many bytes the server already holds.
func (s *Server) handleUploadHead(w http.ResponseWriter, r *http.Request) {
	sess := s.uploadSessions().get(chi.URLParam(r, "id"))
	if sess == nil {
		s.respondError(w, r, apperr.NotFound("upload_not_found", "上传会话不存在或已过期"))
		return
	}
	size := s.uploadPartSize(sess)
	w.Header().Set("Upload-Offset", strconv.FormatInt(size, 10))
	w.Header().Set("Upload-Length", strconv.FormatInt(sess.size, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// handleUploadPatch appends one chunk at Upload-Offset.
func (s *Server) handleUploadPatch(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	sess := s.uploadSessions().get(chi.URLParam(r, "id"))
	if sess == nil {
		s.respondError(w, r, apperr.NotFound("upload_not_found", "上传会话不存在或已过期"))
		return
	}
	rawOffset := strings.TrimSpace(r.Header.Get("Upload-Offset"))
	offset, err := strconv.ParseInt(rawOffset, 10, 64)
	if err != nil || offset < 0 {
		s.respondError(w, r, apperr.BadRequest("invalid_offset", "缺少或无效的 Upload-Offset"))
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	current := s.uploadPartSize(sess)
	if offset != current {
		w.Header().Set("Upload-Offset", strconv.FormatInt(current, 10))
		s.respondError(w, r, apperr.Conflict("upload_offset_mismatch", "上传偏移不匹配"))
		return
	}
	remaining := sess.size - current
	if remaining <= 0 {
		w.Header().Set("Upload-Offset", strconv.FormatInt(current, 10))
		w.WriteHeader(http.StatusNoContent)
		return
	}

	limit := remaining
	if limit > uploadChunkMaxSize {
		limit = uploadChunkMaxSize
	}
	body := io.Reader(r.Body)
	if s.cfg.UploadThrottle > 0 {
		body = newThrottledReader(body, s.cfg.UploadThrottle)
	}
	f, err := os.OpenFile(sess.part, os.O_WRONLY, 0o644)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if _, err := f.Seek(current, io.SeekStart); err != nil {
		_ = f.Close()
		s.respondError(w, r, err)
		return
	}
	// Copy at most limit+1 bytes so an oversized chunk is detected instead of
	// silently truncated. The body is streamed, never held in memory.
	n, copyErr := io.Copy(f, io.LimitReader(body, limit+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		// Keep whatever arrived: the client re-reads the offset with HEAD and
		// resumes from there.
		s.respondError(w, r, apperr.BadRequest("upload_incomplete", "上传数据不完整").WithCause(copyErr))
		return
	}
	if n > limit {
		_ = os.Truncate(sess.part, current)
		w.Header().Set("Upload-Offset", strconv.FormatInt(current, 10))
		s.respondError(w, r, apperr.BadRequest("chunk_too_large", "上传分片超过允许大小"))
		return
	}
	next := current + n
	sess.updated = time.Now()

	w.Header().Set("Upload-Offset", strconv.FormatInt(next, 10))
	w.Header().Set("Upload-Length", strconv.FormatInt(sess.size, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// handleUploadFinish moves a fully received file into the download directory.
func (s *Server) handleUploadFinish(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	sess := s.uploadSessions().get(chi.URLParam(r, "id"))
	if sess == nil {
		s.respondError(w, r, apperr.NotFound("upload_not_found", "上传会话不存在或已过期"))
		return
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	size := s.uploadPartSize(sess)
	if size != sess.size {
		w.Header().Set("Upload-Offset", strconv.FormatInt(size, 10))
		s.respondError(w, r, apperr.Conflict("upload_incomplete", "文件尚未上传完成"))
		return
	}
	if max := s.cfg.UploadMaxBytes; max > 0 && size > max {
		w.Header().Set("Upload-Offset", strconv.FormatInt(size, 10))
		s.respondError(w, r, apperr.BadRequest("file_too_large", "文件超过上传大小限制"))
		return
	}
	if _, err := os.Lstat(sess.final); err == nil {
		s.respondError(w, r, apperr.Conflict("file_exists", "同名文件已存在"))
		return
	}
	if err := os.Rename(sess.part, sess.final); err != nil {
		s.respondError(w, r, err)
		return
	}
	s.uploadSessions().remove(sess.id)

	item, err := s.uploadedLibraryItem(r, sess.final, sess.name)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

// handleUploadDelete aborts a session and removes its partial file.
func (s *Server) handleUploadDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sess := s.uploadSessions().get(id)
	if sess == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	sess.mu.Lock()
	_ = os.Remove(sess.part)
	sess.mu.Unlock()
	s.uploadSessions().remove(id)
	w.WriteHeader(http.StatusNoContent)
}

// uploadedLibraryItem records history and returns the wire representation of a
// finished upload. Shared by the multipart and resumable paths.
func (s *Server) uploadedLibraryItem(r *http.Request, final, name string) (libraryItem, error) {
	rel, err := s.relPath(final)
	if err != nil {
		return libraryItem{}, err
	}
	info, err := os.Stat(final)
	if err != nil {
		return libraryItem{}, err
	}
	if _, err := s.st.InsertHistory(r.Context(), store.HistoryItem{
		Kind: "upload", URI: "", Name: rel, TotalSize: info.Size(), FinishedAt: time.Now(),
	}); err != nil {
		s.log.Warn("recording upload history", "err", err)
	}
	taskID, fileIndex, taskName := s.libraryRef(final)
	return libraryItem{
		ID: rel, Name: name, Path: rel, Size: info.Size(), ModifiedAt: info.ModTime(),
		Media: engine.MediaKind(name), TaskID: taskID, FileIndex: fileIndex, TaskName: taskName,
	}, nil
}

// sweepUploadSessions removes abandoned sessions. Called from maintenance.
func (s *Server) sweepUploadSessions() {
	sessions := s.uploadSessions()
	for _, sess := range sessions.snapshot() {
		if time.Since(sess.updated) < uploadSessionTTL {
			continue
		}
		if sess.mu.TryLock() {
			_ = os.Remove(sess.part)
			sess.mu.Unlock()
			sessions.remove(sess.id)
			s.log.Info("stale upload session removed", "id", sess.id, "name", sess.name)
		}
	}
	// Part files from before a restart have no in-memory session: reap them
	// once they are older than the TTL.
	dir, err := s.uploadDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".part") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || time.Since(info.ModTime()) < uploadSessionTTL {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".part")
		if sessions.get(id) != nil {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}

// throttledReader limits throughput to rate bytes per second with a simple
// one-second bucket, mirroring the raw-file pacing used by the stream package.
// A nil/zero rate passes reads straight through.
type throttledReader struct {
	rd         io.Reader
	rate       int64
	bucketAt   time.Time
	bucketLeft int64
}

func newThrottledReader(rd io.Reader, rate int64) io.Reader {
	if rate <= 0 {
		return rd
	}
	return &throttledReader{rd: rd, rate: rate, bucketAt: time.Now(), bucketLeft: rate}
}

func (t *throttledReader) Read(buf []byte) (int, error) {
	now := time.Now()
	if now.Sub(t.bucketAt) >= time.Second {
		t.bucketAt = now
		t.bucketLeft = t.rate
	}
	if t.bucketLeft <= 0 {
		if sleep := time.Second - time.Since(t.bucketAt); sleep > 0 {
			time.Sleep(sleep)
		}
		t.bucketAt = time.Now()
		t.bucketLeft = t.rate
	}
	want := int64(len(buf))
	if want > t.bucketLeft {
		want = t.bucketLeft
	}
	n, err := t.rd.Read(buf[:want])
	t.bucketLeft -= int64(n)
	return n, err
}

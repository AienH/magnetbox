package api

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"magnetbox/internal/apperr"
	"magnetbox/internal/engine"
	"magnetbox/internal/store"
)

// handleUpload accepts a multipart file and stores it directly in the library.
// The body is streamed to a temporary file so a 4 GiB upload never lives in RAM.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	max := s.cfg.UploadMaxBytes
	// Leave headroom for multipart boundaries and the folder field.
	r.Body = http.MaxBytesReader(w, r.Body, max+(16<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		s.respondError(w, r, apperr.BadRequest("invalid_multipart", "无法解析上传内容").WithCause(err))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	folder := strings.TrimSpace(r.FormValue("folder"))
	part, header, err := r.FormFile("file")
	if err != nil {
		s.respondError(w, r, apperr.BadRequest("missing_file", "缺少 file 字段").WithCause(err))
		return
	}
	defer part.Close()
	fileName := filepath.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	if fileName == "" || fileName == "." || fileName == ".." {
		s.respondError(w, r, apperr.BadRequest("invalid_filename", "文件名无效"))
		return
	}

	dir, err := s.safePath(folder, true)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.respondError(w, r, err)
		return
	}
	final := filepath.Join(dir, fileName)
	if _, err := os.Lstat(final); err == nil {
		s.respondError(w, r, apperr.Conflict("file_exists", "同名文件已存在"))
		return
	}
	tmp := filepath.Join(dir, "."+fileName+".upload-"+newID())
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	written, copyErr := io.Copy(out, io.LimitReader(part, max+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		s.respondError(w, r, apperr.Internal("upload_failed", "写入文件失败").WithCause(copyErr))
		return
	}
	if written > max {
		_ = os.Remove(tmp)
		s.respondError(w, r, apperr.BadRequest("file_too_large", "文件超过上传大小限制"))
		return
	}
	if written == 0 {
		_ = os.Remove(tmp)
		s.respondError(w, r, apperr.BadRequest("empty_file", "文件为空"))
		return
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		s.respondError(w, r, err)
		return
	}
	rel, err := s.relPath(final)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	info, err := os.Stat(final)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if _, err := s.st.InsertHistory(r.Context(), store.HistoryItem{
		Kind: "upload", URI: "", Name: rel, TotalSize: info.Size(), FinishedAt: time.Now(),
	}); err != nil {
		s.log.Warn("recording upload history", "err", err)
	}
	taskID, fileIndex, taskName := s.libraryRef(final)
	writeJSON(w, http.StatusCreated, libraryItem{
		ID: rel, Name: fileName, Path: rel, Size: info.Size(), ModifiedAt: info.ModTime(),
		Media: engine.MediaKind(fileName), TaskID: taskID, FileIndex: fileIndex, TaskName: taskName,
	})
}

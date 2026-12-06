package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"magnetbox/internal/apperr"
	"magnetbox/internal/engine"
)

type addTaskRequest struct {
	URI     string            `json:"uri"`
	Folder  string            `json:"folder"`
	Select  []int             `json:"select"`
	Paused  bool              `json:"paused"`
	Headers map[string]string `json:"headers"`
}

type taskResponse struct {
	Task engine.Snapshot `json:"task"`
}

type tasksResponse struct {
	Tasks []engine.Snapshot `json:"tasks"`
}

func (s *Server) taskFromCtx(w http.ResponseWriter, r *http.Request) (*engine.Task, error) {
	id := chi.URLParam(r, "id")
	if id == "" || len(id) > 64 || !isTokenLike(id) {
		return nil, apperr.BadRequest("invalid_task_id", "任务 ID 无效")
	}
	return s.mg.Get(id)
}

func fileIndexParam(r *http.Request) (int, error) {
	raw := chi.URLParam(r, "idx")
	idx, err := strconv.Atoi(raw)
	if err != nil || idx < 0 || idx > 100000 {
		return 0, apperr.BadRequest("invalid_file_index", "文件序号无效")
	}
	return idx, nil
}

// handleListTasks returns every task; `?files=1` includes per-file progress.
func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	withFiles := r.URL.Query().Get("files") == "1"
	tasks := s.mg.List(withFiles)
	if tasks == nil {
		tasks = []engine.Snapshot{}
	}
	writeJSON(w, http.StatusOK, tasksResponse{Tasks: tasks})
}

// handleGetTask returns one task with its file list.
func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, taskResponse{Task: t.Snapshot(true)})
}

// handleAddTask creates a task from JSON (link) or multipart (uploaded .torrent file).
func (s *Server) handleAddTask(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	in := engine.AddInput{}

	if ct := r.Header.Get("Content-Type"); strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, 20<<20)
		if err := r.ParseMultipartForm(18 << 20); err != nil {
			s.respondError(w, r, apperr.BadRequest("invalid_multipart", "无法解析上传内容"))
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		in.Folder = r.FormValue("folder")
		in.Paused = r.FormValue("paused") == "true" || r.FormValue("paused") == "1"
		if sel := r.FormValue("select"); sel != "" {
			if err := json.Unmarshal([]byte(sel), &in.Select); err != nil {
				s.respondError(w, r, apperr.BadRequest("invalid_select", "select 必须是文件序号数组"))
				return
			}
		}
		if f, hdr, err := r.FormFile("torrent"); err == nil {
			if hdr.Size > 16<<20 {
				f.Close()
				s.respondError(w, r, apperr.BadRequest("torrent_too_large", "种子文件过大"))
				return
			}
			body, err := io.ReadAll(io.LimitReader(f, 16<<20+1))
			f.Close()
			if err != nil || len(body) == 0 || body[0] != 'd' {
				s.respondError(w, r, apperr.BadRequest("invalid_torrent", "不是有效的种子文件"))
				return
			}
			in.TorrentBody = body
		}
	} else {
		var req addTaskRequest
		if err := decodeJSON(w, r, &req); err != nil {
			s.respondError(w, r, err)
			return
		}
		if len(req.URI) > 8192 {
			s.respondError(w, r, apperr.BadRequest("uri_too_long", "链接过长"))
			return
		}
		for k := range req.Headers {
			if len(k) > 128 || !isHeaderName(k) {
				s.respondError(w, r, apperr.BadRequest("invalid_header", "请求头名称无效"))
				return
			}
		}
		in.URI, in.Folder, in.Select, in.Paused, in.Headers = req.URI, req.Folder, req.Select, req.Paused, req.Headers
	}
	if len(in.Select) > 100000 {
		s.respondError(w, r, apperr.BadRequest("invalid_select", "选择过多"))
		return
	}
	t, err := s.mg.Add(r.Context(), in)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, taskResponse{Task: t.Snapshot(true)})
}

func isHeaderName(s string) bool {
	for _, c := range s {
		if !(c == '-' || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return s != ""
}

// handlePause pauses a task.
func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := s.mg.Pause(t.ID); err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, taskResponse{Task: t.Snapshot(false)})
}

// handleResume resumes a paused or failed task.
func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := s.mg.Resume(t.ID); err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, taskResponse{Task: t.Snapshot(false)})
}

// handleDelete removes a task; `?files=true` also deletes the downloaded data.
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	deleteFiles := r.URL.Query().Get("files") == "true" || r.URL.Query().Get("files") == "1"
	if err := s.mg.Delete(t.ID, deleteFiles); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type selectFilesRequest struct {
	Select []int `json:"select"`
}

// handleSelectFiles changes which files of a torrent are downloaded.
func (s *Server) handleSelectFiles(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	var req selectFilesRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	if len(req.Select) > 100000 {
		s.respondError(w, r, apperr.BadRequest("invalid_select", "选择过多"))
		return
	}
	for _, i := range req.Select {
		if i < 0 {
			s.respondError(w, r, apperr.BadRequest("invalid_select", "文件序号无效"))
			return
		}
	}
	updated, err := s.mg.SelectFiles(t.ID, req.Select)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, taskResponse{Task: updated.Snapshot(true)})
}

type ratioRequest struct {
	RatioLimit float64 `json:"ratioLimit"`
}

// handleRatio sets the share ratio at which the task stops seeding.
func (s *Server) handleRatio(w http.ResponseWriter, r *http.Request) {
	defer drainAndClose(r)
	t, err := s.taskFromCtx(w, r)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	var req ratioRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := s.mg.SetRatioLimit(t.ID, req.RatioLimit); err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, taskResponse{Task: t.Snapshot(false)})
}

package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"magnetbox/internal/apperr"
	"magnetbox/internal/store"
)

// handleListTrash returns every recycled resource.
func (s *Server) handleListTrash(w http.ResponseWriter, r *http.Request) {
	items, err := s.st.ListTrash(r.Context())
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	out := make([]trashJSON, 0, len(items))
	for _, t := range items {
		out = append(out, s.toTrashJSON(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "ttlDays": s.cfg.TrashTTLDays})
}

// handleTrashPurgeOne permanently deletes one recycled resource.
func (s *Server) handleTrashPurgeOne(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" || len(id) > 128 || strings.ContainsAny(id, `/\\`) {
		s.respondError(w, r, apperr.BadRequest("invalid_trash_id", "回收站 ID 无效"))
		return
	}
	item, err := s.st.GetTrash(r.Context(), id)
	if err != nil {
		if err == store.ErrNotFound {
			s.respondError(w, r, apperr.NotFound("trash_not_found", "记录不存在"))
		} else {
			s.respondError(w, r, err)
		}
		return
	}
	if err := s.removeTrashFiles(item); err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := s.st.DeleteTrash(r.Context(), id); err != nil && err != store.ErrNotFound {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTrashRestore moves a resource back to its original location.
func (s *Server) handleTrashRestore(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" || len(id) > 128 || strings.ContainsAny(id, `/\\`) {
		s.respondError(w, r, apperr.BadRequest("invalid_trash_id", "回收站 ID 无效"))
		return
	}
	item, err := s.st.GetTrash(r.Context(), id)
	if err != nil {
		if err == store.ErrNotFound {
			s.respondError(w, r, apperr.NotFound("trash_not_found", "记录不存在"))
		} else {
			s.respondError(w, r, err)
		}
		return
	}
	if _, err := os.Lstat(item.TrashPath); err != nil {
		s.respondError(w, r, apperr.NotFound("trash_file_missing", "回收站文件已丢失").WithCause(err))
		return
	}
	root, err := s.downloadRoot()
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if !isInside(root, item.OriginalPath) {
		s.respondError(w, r, apperr.Conflict("restore_blocked", "原始路径已不可写"))
		return
	}
	if _, err := os.Lstat(item.OriginalPath); err == nil {
		s.respondError(w, r, apperr.Conflict("target_exists", "原位置已存在同名资源"))
		return
	}
	if err := os.MkdirAll(filepath.Dir(item.OriginalPath), 0o755); err != nil {
		s.respondError(w, r, err)
		return
	}
	if err := os.Rename(item.TrashPath, item.OriginalPath); err != nil {
		s.respondError(w, r, apperr.Conflict("restore_failed", "恢复失败").WithCause(err))
		return
	}
	if err := s.st.DeleteTrash(r.Context(), id); err != nil && err != store.ErrNotFound {
		s.respondError(w, r, err)
		return
	}
	rel, err := s.relPath(item.OriginalPath)
	if err != nil {
		rel = filepath.Base(item.OriginalPath)
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": rel})
}

// handleTrashEmpty permanently deletes every recycled resource.
func (s *Server) handleTrashEmpty(w http.ResponseWriter, r *http.Request) {
	items, err := s.st.PurgeAllTrash(r.Context())
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	removed := 0
	for _, item := range items {
		if err := s.removeTrashFiles(item); err != nil {
			s.log.Warn("removing trash file", "id", item.ID, "err", err)
			continue
		}
		removed++
	}
	writeJSON(w, http.StatusOK, map[string]int{"removed": removed})
}

// removeTrashFiles deletes the physical copy after verifying it lives under the
// managed trash directory. A corrupted database row can never delete outside it.
func (s *Server) removeTrashFiles(item store.TrashItem) error {
	trashRoot, err := s.trashRoot()
	if err != nil {
		return err
	}
	if item.TrashPath == "" || !isInside(trashRoot, item.TrashPath) {
		return apperr.Conflict("invalid_trash_path", "回收站路径无效")
	}
	if err := os.RemoveAll(item.TrashPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

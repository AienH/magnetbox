package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"magnetbox/internal/apperr"
	"magnetbox/internal/store"
)

type historyJSON struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	URI        string    `json:"uri"`
	Name       string    `json:"name"`
	InfoHash   string    `json:"infoHash,omitempty"`
	TotalSize  int64     `json:"totalSize"`
	FinishedAt time.Time `json:"finishedAt"`
}

func toHistoryJSON(h store.HistoryItem) historyJSON {
	return historyJSON{
		ID: h.ID, Kind: h.Kind, URI: h.URI, Name: h.Name,
		InfoHash: h.InfoHash, TotalSize: h.TotalSize, FinishedAt: h.FinishedAt,
	}
}

// handleListHistory returns download and upload history, newest first.
// Optional ?kind=download|upload filters by record type.
func (s *Server) handleListHistory(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	kindFilter := r.URL.Query().Get("kind")
	items, err := s.st.ListHistory(r.Context(), limit, kindFilter)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	out := make([]historyJSON, 0, len(items))
	for _, h := range items {
		out = append(out, toHistoryJSON(h))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// handleDeleteHistory removes one history row.
func (s *Server) handleDeleteHistory(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		s.respondError(w, r, apperr.BadRequest("invalid_history_id", "历史记录 ID 无效"))
		return
	}
	if err := s.st.DeleteHistory(r.Context(), id); err != nil {
		if err == store.ErrNotFound {
			s.respondError(w, r, apperr.NotFound("history_not_found", "历史记录不存在"))
		} else {
			s.respondError(w, r, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleClearHistory removes every history row.
func (s *Server) handleClearHistory(w http.ResponseWriter, r *http.Request) {
	if err := s.st.ClearHistory(r.Context()); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

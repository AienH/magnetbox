package store

import (
	"context"
	"time"
)

// HistoryItem records a completed download (torrent or HTTP) or an upload.
type HistoryItem struct {
	ID         int64
	Kind       string // "bt" | "http" | "upload"
	URI        string // original magnet/HTTP URL, or "" for uploads
	Name       string // human-readable display name
	InfoHash   string // torrent info-hash, empty for HTTP/upload
	TotalSize  int64
	FinishedAt time.Time
}

const historyColumns = `id, kind, uri, name, info_hash, total_size, finished_at`

func scanHistory(r interface {
	Scan(...any) error
}) (HistoryItem, error) {
	var h HistoryItem
	var finishedAt int64
	if err := r.Scan(
		&h.ID, &h.Kind, &h.URI, &h.Name,
		&h.InfoHash, &h.TotalSize, &finishedAt,
	); err != nil {
		return HistoryItem{}, err
	}
	h.FinishedAt = time.Unix(finishedAt, 0)
	return h, nil
}

// InsertHistory adds a new history record (download or upload).
// The ID field is ignored; SQLite auto-assigns it.
func (s *Store) InsertHistory(ctx context.Context, h HistoryItem) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO download_history (kind, uri, name, info_hash, total_size, finished_at)
		 VALUES (?,?,?,?,?,?)`,
		h.Kind, h.URI, h.Name, h.InfoHash, h.TotalSize, h.FinishedAt.Unix(),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListHistory returns history records ordered newest-first.
// kindFilter: "" = all, "download" = bt+http, "upload" = upload only.
// limit ≤ 0 means no cap (uses a large sentinel).
func (s *Store) ListHistory(ctx context.Context, limit int, kindFilter string) ([]HistoryItem, error) {
	if limit <= 0 {
		limit = 10000
	}
	query := `SELECT ` + historyColumns + ` FROM download_history`
	args := []any{limit}
	if kindFilter == "download" {
		query += ` WHERE kind IN ('bt','http')`
	} else if kindFilter == "upload" {
		query += ` WHERE kind = 'upload'`
	}
	query += ` ORDER BY finished_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []HistoryItem
	for rows.Next() {
		h, err := scanHistory(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, h)
	}
	return items, rows.Err()
}

// HistoryExists reports whether a finished download has already been recorded.
// The (kind, uri, info_hash) triple identifies a download unambiguously: HTTP
// tasks have a URI and no hash, torrent tasks have both.
func (s *Store) HistoryExists(ctx context.Context, kind, uri, infoHash string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM download_history WHERE kind = ? AND uri = ? AND info_hash = ? LIMIT 1`,
		kind, uri, infoHash).Scan(&one)
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// DeleteHistory removes a single history record by its auto-assigned ID.
func (s *Store) DeleteHistory(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM download_history WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearHistory removes all history records.
func (s *Store) ClearHistory(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM download_history`)
	return err
}

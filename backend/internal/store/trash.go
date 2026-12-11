package store

import (
	"context"
	"time"
)

// TrashItem represents one entry in the trash table.
type TrashItem struct {
	ID           string
	OriginalPath string // absolute path before move
	TrashPath    string // absolute path inside .trash directory
	Name         string
	Size         int64
	IsDir        bool
	TaskID       string
	DeletedAt    time.Time
	ExpireAt     time.Time
}

const trashColumns = `id, original_path, trash_path, name, size, is_dir, task_id, deleted_at, expire_at`

func scanTrash(r interface {
	Scan(...any) error
}) (TrashItem, error) {
	var t TrashItem
	var isDir int
	var deletedAt, expireAt int64
	if err := r.Scan(
		&t.ID, &t.OriginalPath, &t.TrashPath, &t.Name, &t.Size,
		&isDir, &t.TaskID, &deletedAt, &expireAt,
	); err != nil {
		return TrashItem{}, err
	}
	t.IsDir = isDir == 1
	t.DeletedAt = time.Unix(deletedAt, 0)
	t.ExpireAt = time.Unix(expireAt, 0)
	return t, nil
}

// InsertTrash adds a new trash record.
func (s *Store) InsertTrash(ctx context.Context, t TrashItem) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO trash (`+trashColumns+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		t.ID, t.OriginalPath, t.TrashPath, t.Name, t.Size,
		boolInt(t.IsDir), t.TaskID,
		t.DeletedAt.Unix(), t.ExpireAt.Unix(),
	)
	return err
}

// GetTrash returns a single trash item by ID.
func (s *Store) GetTrash(ctx context.Context, id string) (TrashItem, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+trashColumns+` FROM trash WHERE id = ?`, id)
	t, err := scanTrash(row)
	if isNotFound(err) {
		return TrashItem{}, ErrNotFound
	}
	return t, err
}

// ListTrash returns all trash items ordered by deleted_at desc.
func (s *Store) ListTrash(ctx context.Context) ([]TrashItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+trashColumns+` FROM trash ORDER BY deleted_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []TrashItem
	for rows.Next() {
		t, err := scanTrash(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

// DeleteTrash removes a single trash record (call after the file has been
// physically removed from disk).
func (s *Store) DeleteTrash(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PurgeExpiredTrash deletes all rows whose expire_at is in the past and
// returns their IDs so the caller can remove the physical files.
func (s *Store) PurgeExpiredTrash(ctx context.Context) ([]TrashItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+trashColumns+` FROM trash WHERE expire_at <= ?`,
		time.Now().Unix(),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var expired []TrashItem
	for rows.Next() {
		t, err := scanTrash(rows)
		if err != nil {
			return nil, err
		}
		expired = append(expired, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(expired) == 0 {
		return nil, nil
	}
	_, err = s.db.ExecContext(ctx,
		`DELETE FROM trash WHERE expire_at <= ?`, time.Now().Unix())
	return expired, err
}

// TrashStats returns the recycled item count and their total recorded size.
func (s *Store) TrashStats(ctx context.Context) (int, int64, error) {
	var count int
	var bytes int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM trash`).Scan(&count, &bytes)
	return count, bytes, err
}

// PurgeAllTrash deletes every trash record and returns them for physical cleanup.
func (s *Store) PurgeAllTrash(ctx context.Context) ([]TrashItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+trashColumns+` FROM trash`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []TrashItem
	for rows.Next() {
		t, err := scanTrash(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, nil
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM trash`)
	return all, err
}

// boolInt converts a bool to 0/1 for SQLite storage.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

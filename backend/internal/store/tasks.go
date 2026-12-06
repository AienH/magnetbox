package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Task is the persisted representation of a download task.
type Task struct {
	ID          string
	Kind        string // "bt" or "http"
	Name        string
	Status      string
	URI         string
	InfoHash    string
	SavePath    string
	Selected    string // "*" for every file, otherwise a JSON array of file indexes
	TotalSize   int64
	Completed   int64
	Downloaded  int64
	Uploaded    int64
	RatioLimit  float64
	Error       string
	Meta        string // JSON blob with kind specific resume data
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// File is one file inside a task (only BitTorrent tasks have more than one).
type File struct {
	TaskID string
	Index  int
	Path   string
	Size   int64
}

const taskColumns = `id, kind, name, status, uri, info_hash, save_path, selected_files,
	total_size, completed_size, downloaded_bytes, uploaded_bytes, ratio_limit, error_message, meta,
	created_at, updated_at`

func scanTask(row interface{ Scan(args ...any) error }) (*Task, error) {
	var t Task
	var createdAt, updatedAt int64
	err := row.Scan(&t.ID, &t.Kind, &t.Name, &t.Status, &t.URI, &t.InfoHash, &t.SavePath, &t.Selected,
		&t.TotalSize, &t.Completed, &t.Downloaded, &t.Uploaded, &t.RatioLimit, &t.Error, &t.Meta,
		&createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	t.CreatedAt = time.Unix(createdAt, 0)
	t.UpdatedAt = time.Unix(updatedAt, 0)
	return &t, nil
}

// InsertTask persists a new task.
func (s *Store) InsertTask(ctx context.Context, t *Task) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO tasks (`+taskColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.Kind, t.Name, t.Status, t.URI, t.InfoHash, t.SavePath, t.Selected,
		t.TotalSize, t.Completed, t.Downloaded, t.Uploaded, t.RatioLimit, t.Error, t.Meta,
		t.CreatedAt.Unix(), t.UpdatedAt.Unix())
	if err != nil {
		return fmt.Errorf("inserting task %s: %w", t.ID, err)
	}
	return nil
}

// SaveTask updates every mutable column of an existing task.
func (s *Store) SaveTask(ctx context.Context, t *Task) error {
	t.UpdatedAt = time.Now()
	res, err := s.db.ExecContext(ctx, `UPDATE tasks SET kind=?, name=?, status=?, info_hash=?, selected_files=?,
		total_size=?, completed_size=?, downloaded_bytes=?, uploaded_bytes=?, ratio_limit=?, error_message=?, meta=?, updated_at=?
		WHERE id=?`,
		t.Kind, t.Name, t.Status, t.InfoHash, t.Selected,
		t.TotalSize, t.Completed, t.Downloaded, t.Uploaded, t.RatioLimit, t.Error, t.Meta, t.UpdatedAt.Unix(),
		t.ID)
	if err != nil {
		return fmt.Errorf("updating task %s: %w", t.ID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetTask loads a single task.
func (s *Store) GetTask(ctx context.Context, id string) (*Task, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

// ListTasks returns every task ordered by creation time (newest first).
func (s *Store) ListTasks(ctx context.Context) ([]*Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteTask removes a task and (through the foreign key cascade) its file rows.
func (s *Store) DeleteTask(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tasks WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ReplaceFiles atomically replaces the file list of a task.
func (s *Store) ReplaceFiles(ctx context.Context, taskID string, files []File) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_files WHERE task_id=?`, taskID); err != nil {
		tx.Rollback()
		return err
	}
	for _, f := range files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_files (task_id, idx, path, size) VALUES (?,?,?,?)`,
			taskID, f.Index, f.Path, f.Size); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ListFiles returns the files of a task ordered by index.
func (s *Store) ListFiles(ctx context.Context, taskID string) ([]File, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, idx, path, size FROM task_files WHERE task_id=? ORDER BY idx`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []File{}
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.TaskID, &f.Index, &f.Path, &f.Size); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

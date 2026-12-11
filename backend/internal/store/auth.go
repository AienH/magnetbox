package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Session is a server-side login session; only the hash of the cookie token is stored.
type Session struct {
	TokenHash  string
	Username   string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
}

// CreateSession stores a new login session.
func (s *Store) CreateSession(ctx context.Context, tokenHash, username string, expiresAt time.Time) error {
	n := now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, username, created_at, expires_at, last_seen_at) VALUES (?,?,?,?,?)`,
		tokenHash, username, n, expiresAt.Unix(), n)
	return err
}

// GetSession loads a session by token hash. Expired sessions are reported as not found.
func (s *Store) GetSession(ctx context.Context, tokenHash string) (*Session, error) {
	var sess Session
	var created, expires, seen int64
	err := s.db.QueryRowContext(ctx, `SELECT token_hash, username, created_at, expires_at, last_seen_at FROM sessions WHERE token_hash=?`, tokenHash).
		Scan(&sess.TokenHash, &sess.Username, &created, &expires, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sess.CreatedAt, sess.ExpiresAt, sess.LastSeenAt = time.Unix(created, 0), time.Unix(expires, 0), time.Unix(seen, 0)
	if !time.Now().Before(sess.ExpiresAt) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, tokenHash)
		return nil, ErrNotFound
	}
	return &sess, nil
}

// TouchSession refreshes the last-seen timestamp and slides the expiry forward.
func (s *Store) TouchSession(ctx context.Context, tokenHash string, expiresAt time.Time) error {
	n := now()
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at=?, expires_at=? WHERE token_hash=?`, n, expiresAt.Unix(), tokenHash)
	return err
}

// DeleteSession logs out one session.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	return err
}

// DeleteExpiredSessions removes stale sessions; it is safe to call concurrently with logins.
func (s *Store) DeleteExpiredSessions(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetSetting returns a persisted runtime setting, or ("", false) when it is absent.
func (s *Store) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// SetSetting upserts a runtime setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// SetSettings upserts several runtime settings atomically, so a credential or
// proxy change is never persisted half-applied.
func (s *Store) SetSettings(ctx context.Context, values map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for k, v := range values {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

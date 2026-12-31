package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SessionUser is the identity attached to an authenticated web session.
type SessionUser struct {
	Subject  string `json:"-"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

// PutSession creates or refreshes a persistent web session.
func (s *Store) PutSession(ctx context.Context, id string, expiry time.Time, user SessionUser) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO web_sessions (id, expiry, subject, email, name, username, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET expiry=excluded.expiry, subject=excluded.subject,
			email=excluded.email, name=excluded.name, username=excluded.username`,
		id, expiry.Unix(), user.Subject, user.Email, user.Name, user.Username, formatTime(time.Now()))
	return err
}

// GetSession loads a non-expired web session. Expired rows are removed on read.
func (s *Store) GetSession(ctx context.Context, id string) (SessionUser, time.Time, bool, error) {
	var user SessionUser
	var expiryUnix int64
	err := s.db.QueryRowContext(ctx, `SELECT expiry, subject, email, name, username FROM web_sessions WHERE id = ?`, id).
		Scan(&expiryUnix, &user.Subject, &user.Email, &user.Name, &user.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionUser{}, time.Time{}, false, nil
	}
	if err != nil {
		return SessionUser{}, time.Time{}, false, err
	}
	expiry := time.Unix(expiryUnix, 0).UTC()
	if time.Now().After(expiry) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE id = ?`, id)
		return SessionUser{}, time.Time{}, false, nil
	}
	return user, expiry, true, nil
}

// DeleteSession removes a web session.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE id = ?`, id)
	return err
}

// DeleteExpiredSessions cleans expired rows (called opportunistically by the scheduler).
func (s *Store) DeleteExpiredSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE expiry < ?`, time.Now().Unix())
	return err
}

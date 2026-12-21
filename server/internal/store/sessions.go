package store

import (
	"context"
	"database/sql"
	"errors"
)

const sessionColumns = `session_id, user_id, device_id, created_at, revoked_at, access_token_hash, access_expires_at, refresh_token_hash, refresh_expires_at`

func scanSession(r rowScanner) (*Session, error) {
	var s Session
	var revoked sql.NullString
	if err := r.Scan(&s.SessionID, &s.UserID, &s.DeviceID, &s.CreatedAt, &revoked, &s.AccessTokenHash, &s.AccessExpiresAt, &s.RefreshTokenHash, &s.RefreshExpiresAt); err != nil {
		return nil, err
	}
	s.RevokedAt = nullStr(revoked)
	return &s, nil
}

// CreateSession inserts a session.
func (s *Store) CreateSession(ctx context.Context, sess *Session) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (session_id, user_id, device_id, created_at, revoked_at, access_token_hash, access_expires_at, refresh_token_hash, refresh_expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.SessionID, sess.UserID, sess.DeviceID, sess.CreatedAt, sess.RevokedAt,
		sess.AccessTokenHash, sess.AccessExpiresAt, sess.RefreshTokenHash, sess.RefreshExpiresAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

// GetSessionByAccessHash looks up a session by the current access token hash.
func (s *Store) GetSessionByAccessHash(ctx context.Context, hash string) (*Session, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE access_token_hash = ?`, hash)
	sess, err := scanSession(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return sess, nil
}

// GetSessionByRefreshHash looks up a session by the current refresh token hash.
func (s *Store) GetSessionByRefreshHash(ctx context.Context, hash string) (*Session, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE refresh_token_hash = ?`, hash)
	sess, err := scanSession(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return sess, nil
}

// RotateSession replaces the token hashes/expiries of an active session and
// records oldRefreshHash in the reuse-detection history.
func (s *Store) RotateSession(ctx context.Context, sessionID, oldRefreshHash, newAccessHash, newAccessExp, newRefreshHash, newRefreshExp, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`UPDATE sessions SET access_token_hash = ?, access_expires_at = ?, refresh_token_hash = ?, refresh_expires_at = ?
		 WHERE session_id = ? AND revoked_at IS NULL`,
		newAccessHash, newAccessExp, newRefreshHash, newRefreshExp, sessionID,
	)
	if err != nil {
		if isUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO refresh_token_history (token_hash, session_id, replaced_at) VALUES (?, ?, ?)`,
		oldRefreshHash, sessionID, now,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// RefreshTokenWasUsed reports whether a refresh token hash appears in the
// rotation history, returning the owning session ID.
func (s *Store) RefreshTokenWasUsed(ctx context.Context, hash string) (string, bool, error) {
	var sessionID string
	err := s.db.QueryRowContext(ctx, `SELECT session_id FROM refresh_token_history WHERE token_hash = ?`, hash).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return sessionID, true, nil
}

// RevokeSession revokes a session by ID.
func (s *Store) RevokeSession(ctx context.Context, sessionID, now string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE session_id = ?`, now, sessionID)
	return err
}

// ListSessionsByDevice returns all sessions for a device ordered by creation.
func (s *Store) ListSessionsByDevice(ctx context.Context, deviceID string) ([]*Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE device_id = ? ORDER BY created_at, session_id`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// RevokeAllSessions revokes all sessions of a user (used by password change/recovery later).
func (s *Store) RevokeAllSessions(ctx context.Context, userID, now string, exceptSessionID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE user_id = ? AND session_id != ?`,
		now, userID, exceptSessionID,
	)
	return err
}

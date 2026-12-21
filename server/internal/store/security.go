package store

import (
	"context"
	"database/sql"
	"time"
)

// ---- Account security ----

// UpdateUserPassword replaces a user's password hash.
func (s *Store) UpdateUserPassword(ctx context.Context, userID, passwordHash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE user_id = ?`, passwordHash, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SoftDeleteUser tombstones an account while keeping the handle reserved.
func (s *Store) SoftDeleteUser(ctx context.Context, userID, now string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET deleted_at = ?, password_hash = '!', display_name = 'Deleted user', bio = '',
		 avatar_json = NULL, identity_key_json = NULL, email = NULL, email_verified = 0, is_admin = 0
		 WHERE user_id = ?`, now, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteDevicesForUser removes all devices (and cascades sessions) for a user.
func (s *Store) DeleteDevicesForUser(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE user_id = ?`, userID)
	return err
}

// CountOwnedCommunities returns how many communities list userHandle as owner.
func (s *Store) CountOwnedCommunities(ctx context.Context, userHandle string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM communities WHERE owner_handle = ?`, userHandle).Scan(&n)
	return n, err
}

// ReplaceRecoveryCodes deletes existing recovery codes and stores new hashes.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, hashes []string, now string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO recovery_codes (user_id, code_hash, created_at) VALUES (?, ?, ?)`,
				userID, h, now,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

// ConsumeRecoveryCode marks a matching unused recovery code as used.
func (s *Store) ConsumeRecoveryCode(ctx context.Context, userID, codeHash, now string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`,
		now, userID, codeHash,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *Store) DeleteRecoveryCodes(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID)
	return err
}

// ---- TOTP MFA ----

type MFA struct {
	UserID    string
	Secret    string
	Enabled   bool
	CreatedAt string
	EnabledAt *string
}

func (s *Store) UpsertPendingTOTP(ctx context.Context, userID, secret, now string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO user_mfa (user_id, totp_secret, enabled, created_at, enabled_at) VALUES (?, ?, 0, ?, NULL)
		 ON CONFLICT(user_id) DO UPDATE SET totp_secret = excluded.totp_secret, enabled = 0, created_at = excluded.created_at, enabled_at = NULL`,
		userID, secret, now,
	)
	return err
}

func (s *Store) GetMFA(ctx context.Context, userID string) (*MFA, error) {
	row := s.db.QueryRowContext(ctx, `SELECT user_id, totp_secret, enabled, created_at, enabled_at FROM user_mfa WHERE user_id = ?`, userID)
	var m MFA
	var enabled int
	var enabledAt sql.NullString
	if err := row.Scan(&m.UserID, &m.Secret, &enabled, &m.CreatedAt, &enabledAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	m.Enabled = enabled != 0
	m.EnabledAt = nullStr(enabledAt)
	return &m, nil
}

func (s *Store) EnableTOTP(ctx context.Context, userID, now string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE user_mfa SET enabled = 1, enabled_at = ? WHERE user_id = ? AND enabled = 0`, now, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteMFA(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_mfa WHERE user_id = ?`, userID)
	return err
}

type MFAChallenge struct {
	TokenHash  string
	UserID     string
	DeviceID   *string
	DeviceName *string
	CreatedAt  string
	ExpiresAt  string
	UsedAt     *string
}

func (s *Store) CreateMFAChallenge(ctx context.Context, c *MFAChallenge) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO mfa_challenges (token_hash, user_id, device_id, device_name, created_at, expires_at, used_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.TokenHash, c.UserID, nullablePtr(c.DeviceID), nullablePtr(c.DeviceName), c.CreatedAt, c.ExpiresAt, nullablePtr(c.UsedAt),
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetMFAChallenge(ctx context.Context, tokenHash string) (*MFAChallenge, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT token_hash, user_id, device_id, device_name, created_at, expires_at, used_at FROM mfa_challenges WHERE token_hash = ?`, tokenHash)
	var c MFAChallenge
	var deviceID, deviceName, usedAt sql.NullString
	if err := row.Scan(&c.TokenHash, &c.UserID, &deviceID, &deviceName, &c.CreatedAt, &c.ExpiresAt, &usedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	c.DeviceID = nullStr(deviceID)
	c.DeviceName = nullStr(deviceName)
	c.UsedAt = nullStr(usedAt)
	return &c, nil
}

// ConsumeMFAChallenge marks a challenge used if it was still unused.
func (s *Store) ConsumeMFAChallenge(ctx context.Context, tokenHash, now string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE mfa_challenges SET used_at = ? WHERE token_hash = ? AND used_at IS NULL`, now, tokenHash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ChallengeExpired reports whether an RFC3339 timestamp is in the past.
func ChallengeExpired(rfc3339 string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, rfc3339)
	if err != nil {
		return true
	}
	return !now.Before(t)
}

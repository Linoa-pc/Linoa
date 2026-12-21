package store

import (
	"context"
	"database/sql"
)

// EmailVerification is a pending email verification code for a user.
type EmailVerification struct {
	UserID    string
	Email     string
	CodeHash  string
	Attempts  int
	ExpiresAt string
	CreatedAt string
}

func (s *Store) UpsertEmailVerification(ctx context.Context, v *EmailVerification) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO email_verifications (user_id, email, code_hash, attempts, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET email = excluded.email, code_hash = excluded.code_hash,
		   attempts = excluded.attempts, expires_at = excluded.expires_at, created_at = excluded.created_at`,
		v.UserID, v.Email, v.CodeHash, v.Attempts, v.ExpiresAt, v.CreatedAt,
	)
	return err
}

func (s *Store) GetEmailVerification(ctx context.Context, userID string) (*EmailVerification, error) {
	var v EmailVerification
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id, email, code_hash, attempts, expires_at, created_at FROM email_verifications WHERE user_id = ?`,
		userID,
	).Scan(&v.UserID, &v.Email, &v.CodeHash, &v.Attempts, &v.ExpiresAt, &v.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) IncrementEmailVerificationAttempts(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE email_verifications SET attempts = attempts + 1 WHERE user_id = ?`, userID)
	return err
}

func (s *Store) DeleteEmailVerification(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM email_verifications WHERE user_id = ?`, userID)
	return err
}

// MarkEmailVerified stores the verified email address and flips email_verified.
func (s *Store) MarkEmailVerified(ctx context.Context, userID, email string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET email = ?, email_verified = 1 WHERE user_id = ?`, email, userID)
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

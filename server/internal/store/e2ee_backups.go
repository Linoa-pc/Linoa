package store

import (
	"context"
	"database/sql"
)

// E2EEBackup is an opaque, passphrase-encrypted backup of a user's E2EE state.
type E2EEBackup struct {
	UserID        string
	Payload       []byte
	SizeBytes     int64
	SHA256        string
	KDF           string
	Iterations    int
	FormatVersion int
	UpdatedAt     string
}

const e2eeBackupMetaColumns = `user_id, size_bytes, sha256, kdf, iterations, format_version, updated_at`

// UpsertE2EEBackup stores or replaces a user's encrypted backup blob.
func (s *Store) UpsertE2EEBackup(ctx context.Context, b *E2EEBackup) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO e2ee_backups (user_id, payload, size_bytes, sha256, kdf, iterations, format_version, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET
		   payload = excluded.payload, size_bytes = excluded.size_bytes, sha256 = excluded.sha256,
		   kdf = excluded.kdf, iterations = excluded.iterations, format_version = excluded.format_version,
		   updated_at = excluded.updated_at`,
		b.UserID, b.Payload, b.SizeBytes, b.SHA256, b.KDF, b.Iterations, b.FormatVersion, b.UpdatedAt,
	)
	return err
}

// GetE2EEBackupMeta returns metadata without loading the ciphertext blob.
func (s *Store) GetE2EEBackupMeta(ctx context.Context, userID string) (*E2EEBackup, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+e2eeBackupMetaColumns+` FROM e2ee_backups WHERE user_id = ?`, userID)
	var b E2EEBackup
	err := row.Scan(&b.UserID, &b.SizeBytes, &b.SHA256, &b.KDF, &b.Iterations, &b.FormatVersion, &b.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// GetE2EEBackup returns the full backup including ciphertext.
func (s *Store) GetE2EEBackup(ctx context.Context, userID string) (*E2EEBackup, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+e2eeBackupMetaColumns+`, payload FROM e2ee_backups WHERE user_id = ?`, userID)
	var b E2EEBackup
	err := row.Scan(&b.UserID, &b.SizeBytes, &b.SHA256, &b.KDF, &b.Iterations, &b.FormatVersion, &b.UpdatedAt, &b.Payload)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Store) DeleteE2EEBackup(ctx context.Context, userID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM e2ee_backups WHERE user_id = ?`, userID)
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

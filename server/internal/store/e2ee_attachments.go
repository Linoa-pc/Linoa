package store

import (
	"context"
	"database/sql"
)

// E2EEAttachment is an opaque, client-side-encrypted blob uploaded for DM use.
type E2EEAttachment struct {
	AttachmentID   string
	UploaderHandle string
	SizeBytes      int64
	SHA256         string
	Status         string
	CreatedAt      string
	ExpiresAt      *string
}

const e2eeAttachmentColumns = `attachment_id, uploader_handle, size_bytes, sha256, status, created_at, expires_at`

func scanE2EEAttachment(r rowScanner) (*E2EEAttachment, error) {
	var a E2EEAttachment
	var expires sql.NullString
	if err := r.Scan(&a.AttachmentID, &a.UploaderHandle, &a.SizeBytes, &a.SHA256, &a.Status, &a.CreatedAt, &expires); err != nil {
		return nil, err
	}
	a.ExpiresAt = nullStr(expires)
	return &a, nil
}

func (s *Store) CreateE2EEAttachment(ctx context.Context, a *E2EEAttachment) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO e2ee_attachments (attachment_id, uploader_handle, size_bytes, sha256, status, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.AttachmentID, a.UploaderHandle, a.SizeBytes, a.SHA256, a.Status, a.CreatedAt, nullablePtr(a.ExpiresAt),
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetE2EEAttachment(ctx context.Context, attachmentID string) (*E2EEAttachment, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+e2eeAttachmentColumns+` FROM e2ee_attachments WHERE attachment_id = ?`, attachmentID)
	a, err := scanE2EEAttachment(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return a, nil
}

func (s *Store) MarkE2EEAttachmentUploaded(ctx context.Context, attachmentID string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE e2ee_attachments SET status = 'uploaded', expires_at = NULL WHERE attachment_id = ? AND status = 'pending'`, attachmentID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

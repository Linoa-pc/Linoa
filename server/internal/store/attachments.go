package store

import (
	"context"
	"database/sql"
)

type Attachment struct {
	AttachmentID   string
	UploaderHandle string
	Filename       string
	ContentType    string
	SizeBytes      int64
	SHA256         string
	Status         string
	CommunityID    *string
	MessageEventID *string
	CreatedAt      string
	ExpiresAt      *string
}

const attachmentColumns = `attachment_id, uploader_handle, filename, content_type, size_bytes, sha256, status, community_id, message_event_id, created_at, expires_at`

func scanAttachment(r rowScanner) (*Attachment, error) {
	var a Attachment
	var communityID, messageEventID, expires sql.NullString
	if err := r.Scan(&a.AttachmentID, &a.UploaderHandle, &a.Filename, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.Status, &communityID, &messageEventID, &a.CreatedAt, &expires); err != nil {
		return nil, err
	}
	a.CommunityID = nullStr(communityID)
	a.MessageEventID = nullStr(messageEventID)
	a.ExpiresAt = nullStr(expires)
	return &a, nil
}

func (s *Store) CreateAttachment(ctx context.Context, a *Attachment) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO attachments (attachment_id, uploader_handle, filename, content_type, size_bytes, sha256, status, community_id, message_event_id, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.AttachmentID, a.UploaderHandle, a.Filename, a.ContentType, a.SizeBytes, a.SHA256, a.Status,
		nullablePtr(a.CommunityID), nullablePtr(a.MessageEventID), a.CreatedAt, nullablePtr(a.ExpiresAt),
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetAttachment(ctx context.Context, attachmentID string) (*Attachment, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+attachmentColumns+` FROM attachments WHERE attachment_id = ?`, attachmentID)
	a, err := scanAttachment(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return a, nil
}

// MarkAttachmentUploaded flips a pending attachment to uploaded.
func (s *Store) MarkAttachmentUploaded(ctx context.Context, attachmentID string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE attachments SET status = 'uploaded' WHERE attachment_id = ? AND status = 'pending'`, attachmentID)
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

// SetAttachmentStatus updates the status of an attachment row.
func (s *Store) SetAttachmentStatus(ctx context.Context, attachmentID, status string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE attachments SET status = ? WHERE attachment_id = ?`, status, attachmentID)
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

// SetUserAvatar updates or clears a user's avatar MediaRef JSON.
func (s *Store) SetUserAvatar(ctx context.Context, userID string, avatarJSON *string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET avatar_json = ? WHERE user_id = ?`, nullablePtr(avatarJSON), userID)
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

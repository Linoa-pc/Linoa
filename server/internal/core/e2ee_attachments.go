package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

// CreateE2EEAttachment registers a pending opaque ciphertext blob for DM use.
func (s *Service) CreateE2EEAttachment(ctx context.Context, uploader *store.User, sizeBytes int64, sha string) (*AttachmentUpload, error) {
	if uploader == nil {
		return nil, ErrForbidden
	}
	if sizeBytes < 0 || sizeBytes > maxAttachmentBytes {
		return nil, fmt.Errorf("%w: attachment size out of range", ErrInvalid)
	}
	if !sha256HexRe.MatchString(sha) {
		return nil, fmt.Errorf("%w: sha256 must be 64 lowercase hex characters", ErrInvalid)
	}
	now := time.Now().UTC()
	id := ulid.New("eat")
	expires := now.Add(attachmentPendingLifetime).Format(timeLayout)
	a := &store.E2EEAttachment{
		AttachmentID: id, UploaderHandle: s.userHandle(uploader),
		SizeBytes: sizeBytes, SHA256: sha, Status: "pending",
		CreatedAt: now.Format(timeLayout), ExpiresAt: &expires,
	}
	if err := s.st.CreateE2EEAttachment(ctx, a); err != nil {
		return nil, mapStoreErr(err)
	}
	return &AttachmentUpload{
		AttachmentID: id,
		UploadURL:    "/api/v1/e2ee/attachments/" + id + "/content",
		ExpiresAt:    expires,
	}, nil
}

// UploadE2EEAttachmentContent stores the encrypted bytes after verifying size and hash.
func (s *Service) UploadE2EEAttachmentContent(ctx context.Context, uploader *store.User, attachmentID string, data []byte) error {
	a, err := s.st.GetE2EEAttachment(ctx, attachmentID)
	if err != nil {
		return mapStoreErr(err)
	}
	if a.UploaderHandle != s.userHandle(uploader) {
		return ErrForbidden
	}
	if a.Status == "uploaded" {
		if int64(len(data)) == a.SizeBytes && sha256HexBytes(data) == a.SHA256 {
			return nil
		}
		return fmt.Errorf("%w: attachment content already uploaded", ErrConflict)
	}
	if a.ExpiresAt != nil && *a.ExpiresAt != "" {
		if t, perr := time.Parse(time.RFC3339Nano, *a.ExpiresAt); perr == nil && time.Now().After(t) {
			return fmt.Errorf("%w: attachment upload expired", ErrConflict)
		}
	}
	if int64(len(data)) != a.SizeBytes || sha256HexBytes(data) != a.SHA256 {
		return fmt.Errorf("%w: attachment content does not match registered metadata", ErrInvalid)
	}
	if err := s.writeBlob(attachmentID, data); err != nil {
		return err
	}
	if err := s.st.MarkE2EEAttachmentUploaded(ctx, attachmentID); err != nil {
		s.removeBlob(attachmentID)
		return mapStoreErr(err)
	}
	return nil
}

// GetE2EEAttachmentContent returns the opaque ciphertext blob. Access is
// capability-based: attachment IDs are unguessable ULIDs shared only inside
// MLS plaintext, and the server never sees the decryption key.
func (s *Service) GetE2EEAttachmentContent(ctx context.Context, user *store.User, attachmentID string) (*store.E2EEAttachment, []byte, error) {
	if user == nil {
		return nil, nil, ErrForbidden
	}
	a, err := s.st.GetE2EEAttachment(ctx, attachmentID)
	if err != nil {
		return nil, nil, mapStoreErr(err)
	}
	if a.Status != "uploaded" {
		return nil, nil, ErrNotFound
	}
	data, err := s.readBlob(attachmentID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	return a, data, nil
}

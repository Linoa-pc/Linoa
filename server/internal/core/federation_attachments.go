package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
)

// HostRegisterAttachment registers attachment metadata from a participant server.
func (s *Service) HostRegisterAttachment(ctx context.Context, caller, communityID string, req federation.AttachmentRegisterRequest) error {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return ErrNotFound
	}
	if serverDomain(req.Actor) != caller {
		return fmt.Errorf("%w: actor does not belong to calling server", ErrForbidden)
	}
	if !attachmentIDRe.MatchString(req.AttachmentID) {
		return fmt.Errorf("%w: invalid attachment_id", ErrInvalid)
	}
	if err := validateAttachmentMetadata(req.Filename, req.ContentType, req.SizeBytes, req.SHA256); err != nil {
		return err
	}
	if existing, gerr := s.st.GetAttachment(ctx, req.AttachmentID); gerr == nil {
		if existing.UploaderHandle == req.Actor && existing.Filename == strings.TrimSpace(req.Filename) &&
			existing.ContentType == req.ContentType && existing.SizeBytes == req.SizeBytes && existing.SHA256 == req.SHA256 {
			return nil
		}
		return fmt.Errorf("%w: attachment id already in use", ErrConflict)
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return gerr
	}
	now := time.Now().UTC()
	expires := now.Add(attachmentPendingLifetime).Format(timeLayout)
	a := &store.Attachment{
		AttachmentID: req.AttachmentID, UploaderHandle: req.Actor,
		Filename: strings.TrimSpace(req.Filename), ContentType: req.ContentType,
		SizeBytes: req.SizeBytes, SHA256: req.SHA256, Status: "pending",
		CreatedAt: now.Format(timeLayout), ExpiresAt: &expires,
	}
	if err := s.st.CreateAttachment(ctx, a); err != nil {
		return mapStoreErr(err)
	}
	return nil
}

// HostUploadAttachmentContent verifies and stores attachment bytes from a participant server.
func (s *Service) HostUploadAttachmentContent(ctx context.Context, caller, communityID, attachmentID string, data []byte) error {
	a, err := s.st.GetAttachment(ctx, attachmentID)
	if err != nil {
		return mapStoreErr(err)
	}
	if serverDomain(a.UploaderHandle) != caller {
		return ErrForbidden
	}
	if a.Status == "deleted" || a.Status == "pending" && a.ExpiresAt != nil && expiredAt(*a.ExpiresAt) {
		if a.Status == "deleted" {
			return ErrNotFound
		}
		return fmt.Errorf("%w: attachment upload expired", ErrConflict)
	}
	if a.Status == "uploaded" {
		if int64(len(data)) == a.SizeBytes && sha256HexBytes(data) == a.SHA256 {
			return nil
		}
		return fmt.Errorf("%w: attachment content already uploaded", ErrConflict)
	}
	if int64(len(data)) != a.SizeBytes || sha256HexBytes(data) != a.SHA256 {
		return fmt.Errorf("%w: attachment content does not match registered metadata", ErrInvalid)
	}
	if err := s.writeBlob(attachmentID, data); err != nil {
		return err
	}
	if err := s.st.MarkAttachmentUploaded(ctx, attachmentID); err != nil {
		s.removeBlob(attachmentID)
		return mapStoreErr(err)
	}
	return nil
}

func expiredAt(rfc3339 string) bool {
	t, err := time.Parse(time.RFC3339Nano, rfc3339)
	return err != nil || time.Now().After(t)
}

// HostAttachmentContent authorizes and serves a stored attachment to a participant server.
func (s *Service) HostAttachmentContent(ctx context.Context, caller, communityID, attachmentID string) (*store.Attachment, []byte, error) {
	a, err := s.st.GetAttachment(ctx, attachmentID)
	if err != nil {
		return nil, nil, mapStoreErr(err)
	}
	if a.CommunityID == nil || *a.CommunityID != communityID {
		return nil, nil, ErrNotFound
	}
	if a.Status != "uploaded" {
		return nil, nil, ErrNotFound
	}
	allowed := false
	if a.MessageEventID != nil {
		ev, err := s.st.GetEvent(ctx, *a.MessageEventID)
		if err == nil && ev.Type == "message.created" && !event.IsRedacted(ev.Payload) && ev.ChannelID != nil {
			if ok, cerr := s.serverCanViewChannel(ctx, communityID, *ev.ChannelID, caller); cerr == nil && ok {
				allowed = true
			}
		}
	} else if serverDomain(a.UploaderHandle) == caller {
		allowed = true
	}
	if !allowed {
		return nil, nil, ErrForbidden
	}
	data, err := s.readBlob(attachmentID)
	if err != nil {
		return nil, nil, err
	}
	return a, data, nil
}

type submittedAttachment struct {
	AttachmentID string `json:"attachment_id"`
	Filename     string `json:"filename"`
	ContentType  string `json:"content_type"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
}

// validateSubmittedAttachments checks attachment references in a submitted message.
func (s *Service) validateSubmittedAttachments(ctx context.Context, actorHandle string, attachments []submittedAttachment) ([]string, error) {
	if len(attachments) > maxAttachmentsPerMessage {
		return nil, fmt.Errorf("%w: too many attachments", ErrInvalid)
	}
	ids := make([]string, 0, len(attachments))
	seen := map[string]bool{}
	for _, ref := range attachments {
		if err := validateAttachmentMetadata(ref.Filename, ref.ContentType, ref.SizeBytes, ref.SHA256); err != nil {
			return nil, err
		}
		if !attachmentIDRe.MatchString(ref.AttachmentID) || seen[ref.AttachmentID] {
			return nil, fmt.Errorf("%w: invalid attachment_id", ErrInvalid)
		}
		seen[ref.AttachmentID] = true
		a, err := s.st.GetAttachment(ctx, ref.AttachmentID)
		if err != nil {
			return nil, fmt.Errorf("%w: attachment not found", ErrInvalid)
		}
		if a.Status != "uploaded" || a.UploaderHandle != actorHandle || a.Filename != strings.TrimSpace(ref.Filename) ||
			a.ContentType != ref.ContentType || a.SizeBytes != ref.SizeBytes || a.SHA256 != ref.SHA256 {
			return nil, fmt.Errorf("%w: attachment metadata mismatch or not uploaded", ErrInvalid)
		}
		if a.MessageEventID != nil {
			return nil, fmt.Errorf("%w: attachment already used", ErrInvalid)
		}
		ids = append(ids, ref.AttachmentID)
	}
	return ids, nil
}

func bindAttachmentsTx(ctx context.Context, tx *sql.Tx, communityID, eventID string, ids []string) error {
	for _, id := range ids {
		res, err := tx.ExecContext(ctx,
			`UPDATE attachments SET community_id = ?, message_event_id = ? WHERE attachment_id = ? AND status = 'uploaded' AND message_event_id IS NULL`,
			communityID, eventID, id,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%w: attachment %s is no longer available", ErrConflict, id)
		}
	}
	return nil
}

func registerReplicaAttachmentsTx(ctx context.Context, tx *sql.Tx, evCommunityID, eventID, actor, createdAt string, attachments []submittedAttachment) error {
	for _, ref := range attachments {
		if !attachmentIDRe.MatchString(ref.AttachmentID) {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO attachments (attachment_id, uploader_handle, filename, content_type, size_bytes, sha256, status, community_id, message_event_id, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, 'remote', ?, ?, ?, NULL)`,
			ref.AttachmentID, actor, strings.TrimSpace(ref.Filename), ref.ContentType, ref.SizeBytes, ref.SHA256,
			evCommunityID, eventID, createdAt,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE attachments SET community_id = ?, message_event_id = ? WHERE attachment_id = ? AND message_event_id IS NULL`,
			evCommunityID, eventID, ref.AttachmentID,
		); err != nil {
			return err
		}
	}
	return nil
}

func parseSubmittedAttachments(payload json.RawMessage) []submittedAttachment {
	var p struct {
		Attachments []submittedAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil
	}
	return p.Attachments
}

func (s *Service) fetchRemoteAttachment(ctx context.Context, c *store.Community, a *store.Attachment) ([]byte, error) {
	host := s.communityHost(c)
	data, err := s.fed.FetchAttachmentContent(ctx, host, c.CommunityID, a.AttachmentID)
	if err != nil {
		return nil, mapFederationError(err)
	}
	if int64(len(data)) != a.SizeBytes || sha256HexBytes(data) != a.SHA256 {
		return nil, fmt.Errorf("%w: remote attachment failed integrity check", ErrInvalid)
	}
	if err := s.writeBlob(a.AttachmentID, data); err != nil {
		return nil, err
	}
	_ = s.st.SetAttachmentStatus(ctx, a.AttachmentID, "uploaded")
	a.Status = "uploaded"
	return data, nil
}

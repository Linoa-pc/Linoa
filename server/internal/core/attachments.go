package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const (
	maxAttachmentBytes        = 26214400 // 25 MiB
	maxAttachmentsPerMessage  = 10
	maxAvatarBytes            = 2 * 1024 * 1024
	attachmentPendingLifetime = time.Hour
)

var (
	sha256HexRe    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	attachmentIDRe = regexp.MustCompile(`^att_[0-9A-HJKMNP-TV-Z]{26}$`)
	allowedImage   = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true}
)

// MediaRef is the reference stored on users (avatar) and communities (icon).
type MediaRef struct {
	AttachmentID string `json:"attachment_id"`
	ContentType  string `json:"content_type"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
}

// AttachmentView is the attachment metadata embedded in message payloads.
type AttachmentView struct {
	AttachmentID string `json:"attachment_id"`
	Filename     string `json:"filename"`
	ContentType  string `json:"content_type"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
}

// AttachmentRefInput is the client/protocol metadata submitted with a message.
type AttachmentRefInput struct {
	AttachmentID string `json:"attachment_id"`
	Filename     string `json:"filename"`
	ContentType  string `json:"content_type"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
}

type AttachmentUpload struct {
	AttachmentID string `json:"attachment_id"`
	UploadURL    string `json:"upload_url"`
	ExpiresAt    string `json:"expires_at"`
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validateAttachmentMetadata(filename, contentType string, sizeBytes int64, sha string) error {
	name := strings.TrimSpace(filename)
	if n := utf8.RuneCountInString(name); n < 1 || n > 255 {
		return fmt.Errorf("%w: filename must be 1-255 characters", ErrInvalid)
	}
	if strings.ContainsAny(filename, "\x00\r\n") {
		return fmt.Errorf("%w: invalid filename", ErrInvalid)
	}
	if contentType == "" {
		return fmt.Errorf("%w: content_type is required", ErrInvalid)
	}
	if _, _, err := mime.ParseMediaType(contentType); err != nil {
		return fmt.Errorf("%w: invalid content_type", ErrInvalid)
	}
	if sizeBytes < 0 || sizeBytes > maxAttachmentBytes {
		return fmt.Errorf("%w: attachment size out of range", ErrInvalid)
	}
	if !sha256HexRe.MatchString(sha) {
		return fmt.Errorf("%w: sha256 must be 64 lowercase hex characters", ErrInvalid)
	}
	return nil
}

func (s *Service) blobPath(attachmentID string) string {
	return filepath.Join(s.mediaDir, attachmentID+".bin")
}

var blobMagic = []byte{'L', 'N', 'B', '1'}

const (
	blobEncodingRaw  byte = 'R'
	blobEncodingGzip byte = 'G'
	blobMinCompress       = 256
)

// writeBlob stores data with transparent gzip compression when it saves space.
// File layout: "LNB1" + encoding byte ('R' raw / 'G' gzip) + payload.
func (s *Service) writeBlob(attachmentID string, data []byte) error {
	if s.mediaDir == "" {
		return errors.New("core: media directory not configured")
	}
	if err := os.MkdirAll(s.mediaDir, 0o700); err != nil {
		return err
	}
	payload := data
	enc := blobEncodingRaw
	if len(data) >= blobMinCompress {
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err == nil {
			if _, werr := zw.Write(data); werr == nil {
				if cerr := zw.Close(); cerr == nil && buf.Len()+len(blobMagic)+1 < len(data) {
					payload = buf.Bytes()
					enc = blobEncodingGzip
				}
			}
		}
	}
	file := make([]byte, 0, len(blobMagic)+1+len(payload))
	file = append(file, blobMagic...)
	file = append(file, enc)
	file = append(file, payload...)
	tmp := s.blobPath(attachmentID) + ".tmp"
	if err := os.WriteFile(tmp, file, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.blobPath(attachmentID))
}

// readBlob returns the original (decompressed) attachment bytes. Files without
// the LNB1 header are treated as legacy raw blobs.
func (s *Service) readBlob(attachmentID string) ([]byte, error) {
	raw, err := os.ReadFile(s.blobPath(attachmentID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(raw) >= len(blobMagic)+1 && bytes.Equal(raw[:len(blobMagic)], blobMagic) {
		enc := raw[len(blobMagic)]
		payload := raw[len(blobMagic)+1:]
		switch enc {
		case blobEncodingRaw:
			return payload, nil
		case blobEncodingGzip:
			zr, err := gzip.NewReader(bytes.NewReader(payload))
			if err != nil {
				return nil, fmt.Errorf("core: open compressed blob: %w", err)
			}
			defer zr.Close()
			out, err := io.ReadAll(zr)
			if err != nil {
				return nil, fmt.Errorf("core: decompress blob: %w", err)
			}
			return out, nil
		default:
			return nil, fmt.Errorf("core: unknown blob encoding %q", enc)
		}
	}
	return raw, nil
}

func (s *Service) removeBlob(attachmentID string) {
	if s.mediaDir == "" {
		return
	}
	_ = os.Remove(s.blobPath(attachmentID))
}

// CreateAttachment registers pending attachment metadata for the uploader.
func (s *Service) CreateAttachment(ctx context.Context, uploader *store.User, filename, contentType string, sizeBytes int64, sha string) (*AttachmentUpload, error) {
	if err := validateAttachmentMetadata(filename, contentType, sizeBytes, sha); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	id := ulid.New("att")
	expires := now.Add(attachmentPendingLifetime).Format(timeLayout)
	a := &store.Attachment{
		AttachmentID: id, UploaderHandle: s.userHandle(uploader),
		Filename: strings.TrimSpace(filename), ContentType: contentType,
		SizeBytes: sizeBytes, SHA256: sha, Status: "pending",
		CreatedAt: now.Format(timeLayout), ExpiresAt: &expires,
	}
	if err := s.st.CreateAttachment(ctx, a); err != nil {
		return nil, mapStoreErr(err)
	}
	return &AttachmentUpload{
		AttachmentID: id,
		UploadURL:    "/api/v1/attachments/" + id + "/content",
		ExpiresAt:    expires,
	}, nil
}

// UploadAttachmentContent verifies and stores the bytes of a pending attachment.
func (s *Service) UploadAttachmentContent(ctx context.Context, uploader *store.User, attachmentID string, data []byte) error {
	a, err := s.st.GetAttachment(ctx, attachmentID)
	if err != nil {
		return mapStoreErr(err)
	}
	if a.UploaderHandle != s.userHandle(uploader) {
		return ErrForbidden
	}
	if a.Status == "deleted" {
		return ErrNotFound
	}
	if a.Status == "uploaded" {
		// Idempotent repeat with identical content.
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
	if err := s.st.MarkAttachmentUploaded(ctx, attachmentID); err != nil {
		s.removeBlob(attachmentID)
		return mapStoreErr(err)
	}
	return nil
}

// GetAttachmentContent authorizes and returns the stored bytes of an attachment.
func (s *Service) GetAttachmentContent(ctx context.Context, user *store.User, attachmentID string) (*store.Attachment, []byte, error) {
	a, err := s.st.GetAttachment(ctx, attachmentID)
	if err != nil {
		return nil, nil, mapStoreErr(err)
	}
	if a.Status != "uploaded" && a.Status != "remote" {
		return nil, nil, ErrNotFound
	}
	allowed := false
	if a.MessageEventID != nil {
		ev, err := s.st.GetEvent(ctx, *a.MessageEventID)
		if err == nil && ev.Type == "message.created" && !event.IsRedacted(ev.Payload) && ev.ChannelID != nil {
			if ok, cerr := s.CanUserViewChannelByID(ctx, user, *ev.ChannelID); cerr == nil && ok {
				allowed = true
			}
		}
	} else if a.UploaderHandle == s.userHandle(user) || user.IsAdmin {
		allowed = true
	}
	if !allowed {
		return nil, nil, ErrForbidden
	}
	data, err := s.readBlob(attachmentID)
	if err != nil {
		if errors.Is(err, ErrNotFound) && a.CommunityID != nil {
			if c, cerr := s.st.GetCommunity(ctx, *a.CommunityID); cerr == nil && s.isRemoteCommunity(c) {
				data, err = s.fetchRemoteAttachment(ctx, c, a)
				if err != nil {
					return nil, nil, err
				}
				return a, data, nil
			}
		}
		return nil, nil, err
	}
	return a, data, nil
}

// UpdateUserAvatar sets (or, for an empty attachmentID, clears) the user's avatar.
func (s *Service) UpdateUserAvatar(ctx context.Context, user *store.User, attachmentID string) (*store.User, error) {
	attachmentID = strings.TrimSpace(attachmentID)
	if attachmentID == "" {
		if err := s.st.SetUserAvatar(ctx, user.UserID, nil); err != nil {
			return nil, mapStoreErr(err)
		}
		return s.st.GetUserByID(ctx, user.UserID)
	}
	if !attachmentIDRe.MatchString(attachmentID) {
		return nil, fmt.Errorf("%w: invalid avatar_attachment_id", ErrInvalid)
	}
	a, err := s.st.GetAttachment(ctx, attachmentID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if a.UploaderHandle != s.userHandle(user) {
		return nil, ErrForbidden
	}
	if a.Status != "uploaded" {
		return nil, fmt.Errorf("%w: avatar attachment is not uploaded", ErrInvalid)
	}
	if !allowedImage[a.ContentType] || a.SizeBytes > maxAvatarBytes {
		return nil, fmt.Errorf("%w: avatar must be image/png, image/jpeg, or image/webp up to 2 MiB", ErrInvalid)
	}
	if _, err := os.Stat(s.blobPath(attachmentID)); err != nil {
		return nil, ErrNotFound
	}
	ref := MediaRef{AttachmentID: a.AttachmentID, ContentType: a.ContentType, SizeBytes: a.SizeBytes, SHA256: a.SHA256}
	raw, err := json.Marshal(ref)
	if err != nil {
		return nil, err
	}
	str := string(raw)
	if err := s.st.SetUserAvatar(ctx, user.UserID, &str); err != nil {
		return nil, mapStoreErr(err)
	}
	return s.st.GetUserByID(ctx, user.UserID)
}

type AvatarContent struct {
	ContentType string
	Data        []byte
}

// GetLocalUserAvatar returns the avatar bytes for a local user handle.
func (s *Service) GetLocalUserAvatar(ctx context.Context, handleRaw string) (*AvatarContent, error) {
	lp, srv, ok := handle.Split(strings.TrimSpace(handleRaw))
	if !ok || srv != s.serverName {
		return nil, ErrNotFound
	}
	lp = handle.NormalizeLocalpart(lp)
	u, err := s.st.GetUserByLocalpart(ctx, lp)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if u.DeletedAt != nil {
		return nil, ErrNotFound
	}
	if u.AvatarJSON == nil || *u.AvatarJSON == "" {
		return nil, ErrNotFound
	}
	var ref MediaRef
	if err := json.Unmarshal([]byte(*u.AvatarJSON), &ref); err != nil || !attachmentIDRe.MatchString(ref.AttachmentID) {
		return nil, ErrNotFound
	}
	data, err := s.readBlob(ref.AttachmentID)
	if err != nil {
		return nil, err
	}
	return &AvatarContent{ContentType: ref.ContentType, Data: data}, nil
}

func attachmentIDsFromPayload(payload json.RawMessage) []string {
	var p struct {
		Attachments []struct {
			AttachmentID string `json:"attachment_id"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil
	}
	out := make([]string, 0, len(p.Attachments))
	for _, a := range p.Attachments {
		if a.AttachmentID != "" {
			out = append(out, a.AttachmentID)
		}
	}
	return out
}

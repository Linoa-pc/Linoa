package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/store"
)

type UpdateCommunityInput struct {
	Name             *string `json:"name"`
	Description      *string `json:"description"`
	Visibility       *string `json:"visibility"`
	JoinPolicy       *string `json:"join_policy"`
	IconAttachmentID *string `json:"icon_attachment_id"`
}

// UpdateCommunity applies community setting changes and emits community.updated.
func (s *Service) UpdateCommunity(ctx context.Context, actor *store.User, communityID string, in UpdateCommunityInput) (*event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteUpdateCommunity(ctx, actor, c, in)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_community") {
		return nil, fmt.Errorf("%w: missing permission manage_community", ErrForbidden)
	}
	updated := *c
	changes := map[string]any{}
	actorHandle := s.userHandle(actor)

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
			return nil, fmt.Errorf("%w: name must be 1-100 characters", ErrInvalid)
		}
		updated.Name = name
		changes["name"] = name
	}
	if in.Description != nil {
		if utf8.RuneCountInString(*in.Description) > 1000 {
			return nil, fmt.Errorf("%w: description must be at most 1000 characters", ErrInvalid)
		}
		updated.Description = *in.Description
		changes["description"] = *in.Description
	}
	if in.Visibility != nil {
		v := *in.Visibility
		if v != "public" && v != "unlisted" {
			return nil, fmt.Errorf("%w: visibility must be public or unlisted", ErrInvalid)
		}
		updated.Visibility = v
		changes["visibility"] = v
	}
	if in.JoinPolicy != nil {
		v := *in.JoinPolicy
		if v != "open" && v != "invite" && v != "approval" {
			return nil, fmt.Errorf("%w: invalid join_policy", ErrInvalid)
		}
		updated.JoinPolicy = v
		changes["join_policy"] = v
	}
	if in.IconAttachmentID != nil {
		attID := strings.TrimSpace(*in.IconAttachmentID)
		if attID == "" {
			updated.IconJSON = nil
			changes["icon"] = nil
		} else {
			if !attachmentIDRe.MatchString(attID) {
				return nil, fmt.Errorf("%w: invalid icon_attachment_id", ErrInvalid)
			}
			a, err := s.st.GetAttachment(ctx, attID)
			if err != nil {
				return nil, fmt.Errorf("%w: icon attachment not found", ErrInvalid)
			}
			if a.UploaderHandle != actorHandle {
				return nil, ErrForbidden
			}
			if a.Status != "uploaded" {
				return nil, fmt.Errorf("%w: icon attachment is not uploaded", ErrInvalid)
			}
			if !allowedImage[a.ContentType] || a.SizeBytes > maxAvatarBytes {
				return nil, fmt.Errorf("%w: icon must be image/png, image/jpeg, or image/webp up to 2 MiB", ErrInvalid)
			}
			if _, err := os.Stat(s.blobPath(attID)); err != nil {
				return nil, ErrNotFound
			}
			ref := MediaRef{AttachmentID: a.AttachmentID, ContentType: a.ContentType, SizeBytes: a.SizeBytes, SHA256: a.SHA256}
			raw, err := json.Marshal(ref)
			if err != nil {
				return nil, err
			}
			str := string(raw)
			updated.IconJSON = &str
			changes["icon"] = ref
		}
	}
	if len(changes) == 0 {
		return nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE communities SET name = ?, description = ?, icon_json = ?, visibility = ?, join_policy = ? WHERE community_id = ?`,
			updated.Name, updated.Description, nullableStr(updated.IconJSON), updated.Visibility, updated.JoinPolicy, communityID,
		); err != nil {
			return err
		}
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, communityID, "community.updated", actorHandle, nil,
			map[string]any{"changes": changes}, now)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

// GetCommunityIcon returns the stored icon bytes for a community.
func (s *Service) GetCommunityIcon(ctx context.Context, communityID string) (*AvatarContent, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if c.IconJSON == nil || *c.IconJSON == "" {
		return nil, ErrNotFound
	}
	var ref MediaRef
	if err := json.Unmarshal([]byte(*c.IconJSON), &ref); err != nil || !attachmentIDRe.MatchString(ref.AttachmentID) {
		return nil, ErrNotFound
	}
	data, err := s.readBlob(ref.AttachmentID)
	if err != nil {
		return nil, err
	}
	return &AvatarContent{ContentType: ref.ContentType, Data: data}, nil
}

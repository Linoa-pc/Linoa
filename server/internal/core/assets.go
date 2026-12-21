package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const (
	assetKindEmoji   = "emoji"
	assetKindSticker = "sticker"
	maxAssetBytes    = 512 * 1024
)

var (
	assetNameRe        = regexp.MustCompile(`^[a-z0-9_]{2,32}$`)
	allowedAssetImages = map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/webp": true,
		"image/gif":  true,
	}
)

// AssetImage is the image metadata stored in custom asset events. Filename is
// included so the attachment pipeline can validate the uploaded blob.
type AssetImage struct {
	AttachmentID string `json:"attachment_id"`
	Filename     string `json:"filename"`
	ContentType  string `json:"content_type"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
}

type CustomAssetView struct {
	AssetID   string     `json:"asset_id"`
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	Image     AssetImage `json:"image"`
	CreatedBy string     `json:"created_by"`
	CreatedAt string     `json:"created_at"`
}

type CommunityAssetsView struct {
	Emojis   []CustomAssetView `json:"emojis"`
	Stickers []CustomAssetView `json:"stickers"`
}

type AssetContent struct {
	ContentType string
	Data        []byte
}

func assetKindPrefix(kind string) string {
	if kind == assetKindSticker {
		return "stk"
	}
	return "emo"
}

func validateAssetKindAndName(kind, name string) error {
	if kind != assetKindEmoji && kind != assetKindSticker {
		return fmt.Errorf("%w: kind must be emoji or sticker", ErrInvalid)
	}
	if !assetNameRe.MatchString(name) {
		return fmt.Errorf("%w: name must be 2-32 lowercase letters, digits, or underscores", ErrInvalid)
	}
	return nil
}

func validateAssetImageMeta(contentType string, size int64, sha string, attachmentID string) error {
	if !attachmentIDRe.MatchString(attachmentID) {
		return fmt.Errorf("%w: invalid image attachment_id", ErrInvalid)
	}
	if !allowedAssetImages[contentType] {
		return fmt.Errorf("%w: image must be png, jpeg, webp, or gif", ErrInvalid)
	}
	if size <= 0 || size > maxAssetBytes {
		return fmt.Errorf("%w: image must be at most 512 KiB", ErrInvalid)
	}
	if !sha256HexRe.MatchString(sha) {
		return fmt.Errorf("%w: invalid image sha256", ErrInvalid)
	}
	return nil
}

func (s *Service) communityAssetsState(ctx context.Context, communityID string) (map[string]CustomAssetView, error) {
	events, err := s.st.ListEventsByTypes(ctx, communityID, []string{"x-linoa-assets.created", "x-linoa-assets.deleted"})
	if err != nil {
		return nil, err
	}
	state := map[string]CustomAssetView{}
	for _, ev := range events {
		switch ev.Type {
		case "x-linoa-assets.created":
			if event.IsRedacted(ev.Payload) {
				continue
			}
			var p struct {
				Asset struct {
					AssetID string     `json:"asset_id"`
					Kind    string     `json:"kind"`
					Name    string     `json:"name"`
					Image   AssetImage `json:"image"`
				} `json:"asset"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			a := p.Asset
			if a.AssetID == "" || validateAssetKindAndName(a.Kind, a.Name) != nil {
				continue
			}
			state[a.AssetID] = CustomAssetView{
				AssetID: a.AssetID, Kind: a.Kind, Name: a.Name, Image: a.Image,
				CreatedBy: ev.Actor, CreatedAt: ev.CreatedAt,
			}
		case "x-linoa-assets.deleted":
			var p struct {
				AssetID string `json:"asset_id"`
			}
			if json.Unmarshal(ev.Payload, &p) == nil && p.AssetID != "" {
				delete(state, p.AssetID)
			}
		}
	}
	return state, nil
}

func (s *Service) assetNameExists(state map[string]CustomAssetView, kind, name string) bool {
	for _, a := range state {
		if a.Kind == kind && strings.EqualFold(a.Name, name) {
			return true
		}
	}
	return false
}

// ListCommunityAssets returns active custom emojis and stickers visible to members.
func (s *Service) ListCommunityAssets(ctx context.Context, actor *store.User, communityID string) (*CommunityAssetsView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	if _, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, actor); err != nil {
		return nil, err
	}
	state, err := s.communityAssetsState(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := &CommunityAssetsView{Emojis: []CustomAssetView{}, Stickers: []CustomAssetView{}}
	for _, a := range state {
		if a.Kind == assetKindSticker {
			out.Stickers = append(out.Stickers, a)
		} else {
			out.Emojis = append(out.Emojis, a)
		}
	}
	sort.Slice(out.Emojis, func(i, j int) bool { return out.Emojis[i].Name < out.Emojis[j].Name })
	sort.Slice(out.Stickers, func(i, j int) bool { return out.Stickers[i].Name < out.Stickers[j].Name })
	return out, nil
}

func (s *Service) localAssetAttachment(ctx context.Context, actorHandle, attachmentID string) (*store.Attachment, error) {
	if !attachmentIDRe.MatchString(attachmentID) {
		return nil, fmt.Errorf("%w: invalid image attachment_id", ErrInvalid)
	}
	a, err := s.st.GetAttachment(ctx, attachmentID)
	if err != nil {
		return nil, fmt.Errorf("%w: image attachment not found", ErrInvalid)
	}
	if a.UploaderHandle != actorHandle || a.Status != "uploaded" || a.MessageEventID != nil {
		return nil, fmt.Errorf("%w: image attachment is unavailable", ErrInvalid)
	}
	if err := validateAssetImageMeta(a.ContentType, a.SizeBytes, a.SHA256, a.AttachmentID); err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.blobPath(a.AttachmentID)); err != nil {
		return nil, ErrNotFound
	}
	return a, nil
}

// CreateCommunityAsset creates a custom emoji or sticker from an uploaded image.
func (s *Service) CreateCommunityAsset(ctx context.Context, actor *store.User, communityID, kind, name, attachmentID string) (*CustomAssetView, *event.Event, error) {
	if actor == nil {
		return nil, nil, ErrForbidden
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	name = strings.ToLower(strings.TrimSpace(name))
	attachmentID = strings.TrimSpace(attachmentID)
	if err := validateAssetKindAndName(kind, name); err != nil {
		return nil, nil, err
	}
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return nil, nil, ErrForbidden
	}
	if s.isRemoteCommunity(c) {
		return s.createRemoteAsset(ctx, actor, c, kind, name, attachmentID)
	}
	actorHandle := s.userHandle(actor)
	a, err := s.localAssetAttachment(ctx, actorHandle, attachmentID)
	if err != nil {
		return nil, nil, err
	}
	state, err := s.communityAssetsState(ctx, communityID)
	if err != nil {
		return nil, nil, err
	}
	if s.assetNameExists(state, kind, name) {
		return nil, nil, fmt.Errorf("%w: an asset with that name already exists", ErrConflict)
	}
	assetID := ulid.New(assetKindPrefix(kind))
	image := AssetImage{
		AttachmentID: a.AttachmentID, Filename: a.Filename, ContentType: a.ContentType,
		SizeBytes: a.SizeBytes, SHA256: a.SHA256,
	}
	payload := map[string]any{"asset": map[string]any{
		"asset_id": assetID, "kind": kind, "name": name, "image": image,
	}}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, c.CommunityID, "x-linoa-assets.created", actorHandle, nil, payload, now)
		if aerr != nil {
			return aerr
		}
		return bindAttachmentsTx(ctx, tx, c.CommunityID, ev.EventID, []string{a.AttachmentID})
	})
	if err != nil {
		return nil, nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	view := &CustomAssetView{
		AssetID: assetID, Kind: kind, Name: name, Image: image,
		CreatedBy: actorHandle, CreatedAt: ev.CreatedAt,
	}
	return view, ev, nil
}

func (s *Service) createRemoteAsset(ctx context.Context, actor *store.User, c *store.Community, kind, name, attachmentID string) (*CustomAssetView, *event.Event, error) {
	actorHandle := s.userHandle(actor)
	a, err := s.localAssetAttachment(ctx, actorHandle, attachmentID)
	if err != nil {
		return nil, nil, err
	}
	state, err := s.communityAssetsState(ctx, c.CommunityID)
	if err != nil {
		return nil, nil, err
	}
	if s.assetNameExists(state, kind, name) {
		return nil, nil, fmt.Errorf("%w: an asset with that name already exists", ErrConflict)
	}
	assetID := ulid.New(assetKindPrefix(kind))
	image := AssetImage{
		AttachmentID: a.AttachmentID, Filename: a.Filename, ContentType: a.ContentType,
		SizeBytes: a.SizeBytes, SHA256: a.SHA256,
	}
	payload := map[string]any{"asset": map[string]any{
		"asset_id": assetID, "kind": kind, "name": name, "image": image,
	}}
	host := s.communityHost(c)
	if err := s.fed.RegisterAttachment(ctx, host, c.CommunityID, federation.AttachmentRegisterRequest{
		AttachmentID: a.AttachmentID, Actor: actorHandle, Filename: a.Filename,
		ContentType: a.ContentType, SizeBytes: a.SizeBytes, SHA256: a.SHA256,
	}); err != nil {
		return nil, nil, mapFederationError(err)
	}
	data, err := s.readBlob(a.AttachmentID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.fed.UploadAttachmentContent(ctx, host, c.CommunityID, a.AttachmentID, data); err != nil {
		return nil, nil, mapFederationError(err)
	}
	ev, err := s.submitCandidate(ctx, c.CommunityID, actorHandle, "x-linoa-assets.created", nil, payload)
	if err != nil {
		return nil, nil, err
	}
	if ev != nil {
		_, _ = s.st.DB().ExecContext(ctx,
			`UPDATE attachments SET community_id = ?, message_event_id = ? WHERE attachment_id = ? AND message_event_id IS NULL`,
			c.CommunityID, ev.EventID, a.AttachmentID,
		)
	}
	createdAt := nowStamp()
	if ev != nil {
		createdAt = ev.CreatedAt
	}
	return &CustomAssetView{
		AssetID: assetID, Kind: kind, Name: name, Image: image,
		CreatedBy: actorHandle, CreatedAt: createdAt,
	}, ev, nil
}

// DeleteCommunityAsset deletes a custom emoji or sticker (moderators only).
func (s *Service) DeleteCommunityAsset(ctx context.Context, actor *store.User, communityID, assetID string) (*event.Event, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	assetID = strings.TrimSpace(assetID)
	if assetID == "" {
		return nil, ErrInvalid
	}
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return nil, ErrForbidden
	}
	state, err := s.communityAssetsState(ctx, communityID)
	if err != nil {
		return nil, err
	}
	if _, ok := state[assetID]; !ok {
		return nil, ErrNotFound
	}
	payload := map[string]any{"asset_id": assetID}
	if s.isRemoteCommunity(c) {
		return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "x-linoa-assets.deleted", nil, payload)
	}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, c.CommunityID, "x-linoa-assets.deleted", s.userHandle(actor), nil, payload, nowStamp())
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

// GetCommunityAssetImage proxies or reads an active custom asset's image bytes.
func (s *Service) GetCommunityAssetImage(ctx context.Context, actor *store.User, communityID, assetID string) (*AssetContent, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	c, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	state, err := s.communityAssetsState(ctx, communityID)
	if err != nil {
		return nil, err
	}
	asset, ok := state[assetID]
	if !ok {
		return nil, ErrNotFound
	}
	if s.isRemoteCommunity(c) {
		data, contentType, err := s.fed.GetCommunityAssetImage(ctx, s.communityHost(c), communityID, assetID)
		if err != nil {
			return nil, mapFederationError(err)
		}
		return &AssetContent{ContentType: contentType, Data: data}, nil
	}
	data, err := s.readBlob(asset.Image.AttachmentID)
	if err != nil {
		return nil, ErrNotFound
	}
	return &AssetContent{ContentType: asset.Image.ContentType, Data: data}, nil
}

// HostCommunityAssetImage serves an asset image to a participant server.
func (s *Service) HostCommunityAssetImage(ctx context.Context, caller, communityID, assetID string) (*AssetContent, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrNotFound
	}
	ok, err := hasParticipantServer(ctx, s.st, communityID, caller)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrForbidden
	}
	state, err := s.communityAssetsState(ctx, communityID)
	if err != nil {
		return nil, err
	}
	asset, ok := state[assetID]
	if !ok {
		return nil, ErrNotFound
	}
	data, err := s.readBlob(asset.Image.AttachmentID)
	if err != nil {
		return nil, ErrNotFound
	}
	return &AssetContent{ContentType: asset.Image.ContentType, Data: data}, nil
}

// hostValidateAssetCreated validates a participant-submitted custom asset event.
func (s *Service) hostValidateAssetCreated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return nil, ErrForbidden
	}
	var p struct {
		Asset struct {
			AssetID string              `json:"asset_id"`
			Kind    string              `json:"kind"`
			Name    string              `json:"name"`
			Image   submittedAttachment `json:"image"`
		} `json:"asset"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		return nil, fmt.Errorf("%w: malformed asset payload", ErrInvalid)
	}
	asset := p.Asset
	if err := validateAssetKindAndName(asset.Kind, asset.Name); err != nil {
		return nil, err
	}
	if !ulid.ValidID(assetKindPrefix(asset.Kind), asset.AssetID) {
		return nil, fmt.Errorf("%w: invalid asset_id", ErrInvalid)
	}
	if err := validateAssetImageMeta(asset.Image.ContentType, asset.Image.SizeBytes, asset.Image.SHA256, asset.Image.AttachmentID); err != nil {
		return nil, err
	}
	ids, err := s.validateSubmittedAttachments(ctx, req.Actor, []submittedAttachment{asset.Image})
	if err != nil {
		return nil, err
	}
	if len(ids) != 1 {
		return nil, fmt.Errorf("%w: one image attachment is required", ErrInvalid)
	}
	state, err := s.communityAssetsState(ctx, c.CommunityID)
	if err != nil {
		return nil, err
	}
	if _, exists := state[asset.AssetID]; exists || s.assetNameExists(state, asset.Kind, asset.Name) {
		return nil, fmt.Errorf("%w: asset id or name already exists", ErrConflict)
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, func(tx *sql.Tx, ev *event.Event) error {
		return bindAttachmentsTx(ctx, tx, c.CommunityID, ev.EventID, ids)
	})
}

func (s *Service) hostValidateAssetDeleted(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return nil, ErrForbidden
	}
	var p struct {
		AssetID string `json:"asset_id"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.AssetID == "" {
		return nil, fmt.Errorf("%w: malformed asset deletion payload", ErrInvalid)
	}
	state, err := s.communityAssetsState(ctx, c.CommunityID)
	if err != nil {
		return nil, err
	}
	if _, ok := state[p.AssetID]; !ok {
		return nil, ErrNotFound
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func normalizeAnyMemberHandle(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	lp, srv, ok := handle.Split(raw)
	if !ok || lp == "" || srv == "" {
		return "", fmt.Errorf("%w: handle is required", ErrInvalid)
	}
	return handle.Format(handle.NormalizeLocalpart(lp), srv), nil
}

var remoteRoleColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// ---- Channels ----

func (s *Service) remoteCreateChannel(ctx context.Context, actor *store.User, c *store.Community, in CreateChannelInput) (*ChannelView, *event.Event, error) {
	name := strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return nil, nil, fmt.Errorf("%w: channel name must be 1-64 characters", ErrInvalid)
	}
	visibility := in.Visibility
	if visibility == "" {
		visibility = "public"
	}
	if visibility != "public" && visibility != "restricted" {
		return nil, nil, fmt.Errorf("%w: visibility must be public or restricted", ErrInvalid)
	}
	allowed := in.AllowedRoles
	if allowed == nil {
		allowed = []string{}
	}
	overrides := in.Overrides
	if overrides == nil {
		overrides = []store.ChannelOverride{}
	}
	existing, err := s.st.ListChannels(ctx, c.CommunityID)
	if err != nil {
		return nil, nil, err
	}
	position := len(existing)
	if in.Position != nil {
		if *in.Position < 0 {
			return nil, nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
		}
		position = *in.Position
	}
	slowmode := 0
	if in.SlowmodeSeconds != nil {
		if err := validateSlowmodeSeconds(*in.SlowmodeSeconds); err != nil {
			return nil, nil, err
		}
		slowmode = *in.SlowmodeSeconds
	}
	now := nowStamp()
	channelID := ulid.New("chn")
	ch := &store.Channel{
		ChannelID: channelID, CommunityID: c.CommunityID, Name: name, Topic: in.Topic, Category: in.Category,
		Position: position, Visibility: visibility, AllowedRoles: allowed, Overrides: overrides,
		SlowmodeSeconds: slowmode, CreatedAt: now,
	}
	ev, err := s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "channel.created", &channelID,
		map[string]any{"channel": channelView(ch)})
	if err != nil {
		return nil, nil, err
	}
	if ev == nil {
		return nil, nil, fmt.Errorf("%w: channel was not created", ErrConflict)
	}
	if stored, gerr := s.st.GetChannel(ctx, channelID); gerr == nil {
		v := channelView(stored)
		return &v, ev, nil
	}
	v := channelView(ch)
	return &v, ev, nil
}

func (s *Service) remoteUpdateChannel(ctx context.Context, actor *store.User, c *store.Community, ch *store.Channel, in UpdateChannelInput) (*ChannelView, *event.Event, error) {
	changes := map[string]any{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
			return nil, nil, fmt.Errorf("%w: channel name must be 1-64 characters", ErrInvalid)
		}
		changes["name"] = name
	}
	if in.Topic != nil {
		changes["topic"] = *in.Topic
	}
	if in.Category != nil {
		changes["category"] = *in.Category
	}
	if in.Visibility != nil {
		if *in.Visibility != "public" && *in.Visibility != "restricted" {
			return nil, nil, fmt.Errorf("%w: visibility must be public or restricted", ErrInvalid)
		}
		changes["visibility"] = *in.Visibility
	}
	if in.AllowedRoles != nil {
		allowed := *in.AllowedRoles
		if allowed == nil {
			allowed = []string{}
		}
		changes["allowed_roles"] = allowed
	}
	if in.Overrides != nil {
		overrides := *in.Overrides
		if overrides == nil {
			overrides = []store.ChannelOverride{}
		}
		changes["overrides"] = overrides
	}
	if in.Position != nil {
		if *in.Position < 0 {
			return nil, nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
		}
		changes["position"] = *in.Position
	}
	if in.SlowmodeSeconds != nil {
		if err := validateSlowmodeSeconds(*in.SlowmodeSeconds); err != nil {
			return nil, nil, err
		}
		changes["slowmode_seconds"] = *in.SlowmodeSeconds
	}
	if len(changes) == 0 {
		return nil, nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	ev, err := s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "channel.updated", &ch.ChannelID,
		map[string]any{"changes": changes})
	if err != nil {
		return nil, nil, err
	}
	if stored, gerr := s.st.GetChannel(ctx, ch.ChannelID); gerr == nil {
		v := channelView(stored)
		return &v, ev, nil
	}
	v := channelView(ch)
	return &v, ev, nil
}

func (s *Service) remoteDeleteChannel(ctx context.Context, actor *store.User, c *store.Community, ch *store.Channel) (*event.Event, error) {
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "channel.deleted", &ch.ChannelID, map[string]any{})
}

// ---- Roles ----

func (s *Service) remoteCreateRole(ctx context.Context, actor *store.User, c *store.Community, in RoleInput) (*RoleView, *event.Event, error) {
	if in.Name == nil {
		return nil, nil, fmt.Errorf("%w: role name is required", ErrInvalid)
	}
	name := strings.TrimSpace(*in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return nil, nil, fmt.Errorf("%w: role name must be 1-64 characters", ErrInvalid)
	}
	var color *string
	if in.Color != nil && *in.Color != "" {
		if !remoteRoleColorRe.MatchString(*in.Color) {
			return nil, nil, fmt.Errorf("%w: color must be #RRGGBB", ErrInvalid)
		}
		v := *in.Color
		color = &v
	}
	perms := []string{}
	if in.Permissions != nil {
		var err error
		perms, err = validatePermissionsList(*in.Permissions)
		if err != nil {
			return nil, nil, err
		}
	}
	roles, err := s.st.ListRoles(ctx, c.CommunityID)
	if err != nil {
		return nil, nil, err
	}
	position := 1
	for _, r := range roles {
		if r.Position >= position {
			position = r.Position + 1
		}
	}
	if in.Position != nil {
		if *in.Position < 0 {
			return nil, nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
		}
		position = *in.Position
	}
	mentionable := true
	if in.Mentionable != nil {
		mentionable = *in.Mentionable
	}
	now := nowStamp()
	roleID := ulid.New("rol")
	role := &store.Role{
		RoleID: roleID, CommunityID: c.CommunityID, Name: name, Color: color, Position: position,
		Permissions: perms, Mentionable: mentionable, CreatedAt: now,
	}
	ev, err := s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "role.created", nil,
		map[string]any{"role": roleView(role)})
	if err != nil {
		return nil, nil, err
	}
	if stored, gerr := s.st.GetRole(ctx, roleID); gerr == nil {
		v := roleView(stored)
		return &v, ev, nil
	}
	v := roleView(role)
	return &v, ev, nil
}

func (s *Service) remoteUpdateRole(ctx context.Context, actor *store.User, c *store.Community, role *store.Role, in RoleInput) (*RoleView, *event.Event, error) {
	changes := map[string]any{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
			return nil, nil, fmt.Errorf("%w: role name must be 1-64 characters", ErrInvalid)
		}
		changes["name"] = name
	}
	if in.Color != nil {
		if *in.Color == "" {
			changes["color"] = nil
		} else {
			if !remoteRoleColorRe.MatchString(*in.Color) {
				return nil, nil, fmt.Errorf("%w: color must be #RRGGBB", ErrInvalid)
			}
			changes["color"] = *in.Color
		}
	}
	if in.Position != nil {
		if *in.Position < 0 {
			return nil, nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
		}
		if role.IsEveryone && *in.Position != 0 {
			return nil, nil, fmt.Errorf("%w: @everyone position is fixed at 0", ErrInvalid)
		}
		changes["position"] = *in.Position
	}
	if in.Permissions != nil {
		perms, err := validatePermissionsList(*in.Permissions)
		if err != nil {
			return nil, nil, err
		}
		changes["permissions"] = perms
	}
	if in.Mentionable != nil {
		changes["mentionable"] = *in.Mentionable
	}
	if len(changes) == 0 {
		return nil, nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	ev, err := s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "role.updated", nil,
		map[string]any{"role_id": role.RoleID, "changes": changes})
	if err != nil {
		return nil, nil, err
	}
	if stored, gerr := s.st.GetRole(ctx, role.RoleID); gerr == nil {
		v := roleView(stored)
		return &v, ev, nil
	}
	v := roleView(role)
	return &v, ev, nil
}

func (s *Service) remoteDeleteRole(ctx context.Context, actor *store.User, c *store.Community, role *store.Role) (*event.Event, error) {
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "role.deleted", nil,
		map[string]any{"role_id": role.RoleID})
}

// ---- Members ----

func (s *Service) remoteUpdateMemberRoles(ctx context.Context, actor *store.User, c *store.Community, targetRaw string, roleIDs []string) (*event.Event, error) {
	target, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	if roleIDs == nil {
		roleIDs = []string{}
	}
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "member.roles_updated", nil,
		map[string]any{"user": target, "roles": roleIDs})
}

func (s *Service) remoteKickMember(ctx context.Context, actor *store.User, c *store.Community, targetRaw string, reason *string) (*event.Event, error) {
	target, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "member.kicked", nil,
		map[string]any{"user": target, "reason": nullableStr(reason)})
}

func (s *Service) remoteBanMember(ctx context.Context, actor *store.User, c *store.Community, targetRaw string, reason *string) (*event.Event, error) {
	target, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "member.banned", nil,
		map[string]any{"user": target, "reason": nullableStr(reason)})
}

func (s *Service) remoteUnbanMember(ctx context.Context, actor *store.User, c *store.Community, targetRaw string) (*event.Event, error) {
	target, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "member.unbanned", nil,
		map[string]any{"user": target})
}

func (s *Service) remoteTimeoutMember(ctx context.Context, actor *store.User, c *store.Community, targetRaw string, until, reason *string) (*event.Event, error) {
	target, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	if until != nil {
		if _, perr := time.Parse(time.RFC3339Nano, *until); perr != nil {
			return nil, fmt.Errorf("%w: until must be an RFC 3339 timestamp or null", ErrInvalid)
		}
	}
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "member.timed_out", nil,
		map[string]any{"user": target, "until": nullableStr(until), "reason": nullableStr(reason)})
}

// ---- Community settings ----

func (s *Service) remoteUpdateCommunity(ctx context.Context, actor *store.User, c *store.Community, in UpdateCommunityInput) (*event.Event, error) {
	changes := map[string]any{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
			return nil, fmt.Errorf("%w: name must be 1-100 characters", ErrInvalid)
		}
		changes["name"] = name
	}
	if in.Description != nil {
		if utf8.RuneCountInString(*in.Description) > 1000 {
			return nil, fmt.Errorf("%w: description must be at most 1000 characters", ErrInvalid)
		}
		changes["description"] = *in.Description
	}
	if in.Visibility != nil {
		if *in.Visibility != "public" && *in.Visibility != "unlisted" {
			return nil, fmt.Errorf("%w: visibility must be public or unlisted", ErrInvalid)
		}
		changes["visibility"] = *in.Visibility
	}
	if in.JoinPolicy != nil {
		if *in.JoinPolicy != "open" && *in.JoinPolicy != "invite" && *in.JoinPolicy != "approval" {
			return nil, fmt.Errorf("%w: invalid join_policy", ErrInvalid)
		}
		changes["join_policy"] = *in.JoinPolicy
	}
	if in.IconAttachmentID != nil {
		attID := strings.TrimSpace(*in.IconAttachmentID)
		if attID == "" {
			changes["icon"] = nil
		} else {
			if !attachmentIDRe.MatchString(attID) {
				return nil, fmt.Errorf("%w: invalid icon_attachment_id", ErrInvalid)
			}
			actorHandle := s.userHandle(actor)
			a, err := s.st.GetAttachment(ctx, attID)
			if err != nil {
				return nil, fmt.Errorf("%w: icon attachment not found", ErrInvalid)
			}
			if a.UploaderHandle != actorHandle {
				return nil, ErrForbidden
			}
			if a.Status != "uploaded" || !allowedImage[a.ContentType] || a.SizeBytes > maxAvatarBytes {
				return nil, fmt.Errorf("%w: icon must be image/png, image/jpeg, or image/webp up to 2 MiB", ErrInvalid)
			}
			if _, err := os.Stat(s.blobPath(attID)); err != nil {
				return nil, ErrNotFound
			}
			host := s.communityHost(c)
			if err := s.fed.RegisterAttachment(ctx, host, c.CommunityID, federation.AttachmentRegisterRequest{
				AttachmentID: a.AttachmentID, Actor: actorHandle, Filename: a.Filename,
				ContentType: a.ContentType, SizeBytes: a.SizeBytes, SHA256: a.SHA256,
			}); err != nil {
				return nil, mapFederationError(err)
			}
			data, err := s.readBlob(attID)
			if err != nil {
				return nil, err
			}
			if err := s.fed.UploadAttachmentContent(ctx, host, c.CommunityID, attID, data); err != nil {
				return nil, mapFederationError(err)
			}
			changes["icon"] = MediaRef{AttachmentID: a.AttachmentID, ContentType: a.ContentType, SizeBytes: a.SizeBytes, SHA256: a.SHA256}
		}
	}
	if len(changes) == 0 {
		return nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), "community.updated", nil,
		map[string]any{"changes": changes})
}

// keep encoding/json imported if helpers evolve
var _ = json.Marshal

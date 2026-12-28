package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/servername"
	"github.com/studio-nosa/linoa/server/internal/store"
)

func decodeOptionalJSON(raw *string) any {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(*raw), &v); err != nil {
		return nil
	}
	return v
}

func decodeRawJSON(raw json.RawMessage) any {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return nil
	}
	return v
}

func localProfileJSON(u *store.User, fullHandle string) map[string]any {
	return map[string]any{
		"user_id":      u.UserID,
		"handle":       fullHandle,
		"display_name": u.DisplayName,
		"avatar":       decodeAvatar(u.AvatarJSON),
		"bio":          u.Bio,
		"identity_key": decodeOptionalJSON(u.IdentityKeyJSON),
		"status_text":  u.StatusText,
		"status_emoji": u.StatusEmoji,
		"created_at":   u.CreatedAt,
	}
}

// GetFederationUserProfile returns the public profile of a local user for the
// signed federation endpoint GET /federation/v1/users/{localpart}.
func (s *Service) GetFederationUserProfile(ctx context.Context, localpartRaw string) (map[string]any, error) {
	lp := handle.NormalizeLocalpart(localpartRaw)
	if err := handle.ValidateUserLocalpart(lp); err != nil {
		return nil, ErrNotFound
	}
	u, err := s.st.GetUserByLocalpart(ctx, lp)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if u.DeletedAt != nil {
		return nil, ErrNotFound
	}
	return localProfileJSON(u, handle.Format(lp, s.serverName)), nil
}

// GetUserProfile resolves a user profile for a client. Remote profiles are
// fetched from the user's home server; local profiles are served from the store.
func (s *Service) GetUserProfile(ctx context.Context, handleRaw string) (map[string]any, error) {
	raw := strings.TrimSpace(handleRaw)
	lp, srv, ok := handle.Split(raw)
	if !ok {
		return nil, ErrNotFound
	}
	lp = handle.NormalizeLocalpart(lp)
	server, err := servername.Normalize(srv)
	if err != nil {
		return nil, ErrNotFound
	}
	if server == s.serverName {
		if err := handle.ValidateUserLocalpart(lp); err != nil {
			return nil, ErrNotFound
		}
		u, err := s.st.GetUserByLocalpart(ctx, lp)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		if u.DeletedAt != nil {
			return nil, ErrNotFound
		}
		m := localProfileJSON(u, s.userHandle(u))
		m["home_server"] = s.serverName
		return m, nil
	}
	profile, err := s.fed.GetUserProfile(ctx, server, lp)
	if err != nil {
		return nil, mapFederationError(err)
	}
	fullHandle := profile.Handle
	if fullHandle == "" {
		fullHandle = handle.Format(lp, server)
	}
	return map[string]any{
		"user_id":      profile.UserID,
		"handle":       fullHandle,
		"display_name": profile.DisplayName,
		"avatar":       decodeRawJSON(profile.Avatar),
		"bio":          profile.Bio,
		"identity_key": decodeRawJSON(profile.IdentityKey),
		"status_text":  profile.StatusText,
		"status_emoji": profile.StatusEmoji,
		"created_at":   profile.CreatedAt,
		"home_server":  server,
	}, nil
}

// GetUserAvatar returns avatar bytes for a local or remote user. Remote avatars
// are fetched from the user's home server and proxied through the caller's
// home server so clients never talk to foreign origins.
func (s *Service) GetUserAvatar(ctx context.Context, handleRaw string) (*AvatarContent, error) {
	lp, srv, ok := handle.Split(strings.TrimSpace(handleRaw))
	if !ok {
		return nil, ErrNotFound
	}
	lp = handle.NormalizeLocalpart(lp)
	server, err := servername.Normalize(srv)
	if err != nil {
		return nil, ErrNotFound
	}
	if server == s.serverName {
		if err := handle.ValidateUserLocalpart(lp); err != nil {
			return nil, ErrNotFound
		}
		return s.GetLocalUserAvatar(ctx, handle.Format(lp, server))
	}
	data, contentType, err := s.fed.GetUserAvatar(ctx, server, lp)
	if err != nil {
		return nil, mapFederationError(err)
	}
	return &AvatarContent{ContentType: contentType, Data: data}, nil
}

// PropagateProfileUpdate emits member.profile_updated events for communities
// the user belongs to. Hosted communities are updated synchronously; remote
// hosts are notified in the background (best-effort, matching the protocol).
func (s *Service) PropagateProfileUpdate(ctx context.Context, u *store.User, displayChanged, avatarChanged bool, statusChanged ...bool) error {
	status := len(statusChanged) > 0 && statusChanged[0]
	if u == nil || (!displayChanged && !avatarChanged && !status) {
		return nil
	}
	actorHandle := s.userHandle(u)
	avatarRaw := json.RawMessage("null")
	if u.AvatarJSON != nil && strings.TrimSpace(*u.AvatarJSON) != "" {
		avatarRaw = json.RawMessage(*u.AvatarJSON)
	}
	payload := struct {
		User    string             `json:"user"`
		Profile federation.Profile `json:"profile"`
	}{
		User: actorHandle,
		Profile: federation.Profile{
			DisplayName: u.DisplayName,
			Avatar:      avatarRaw,
			StatusText:  u.StatusText,
			StatusEmoji: u.StatusEmoji,
		},
	}
	communities, err := s.st.ListCommunitiesByMember(ctx, actorHandle)
	if err != nil {
		return err
	}
	var firstErr error
	var remoteIDs []string
	for _, c := range communities {
		if s.isRemoteCommunity(c) {
			remoteIDs = append(remoteIDs, c.CommunityID)
			continue
		}
		var ev *event.Event
		err := s.st.WithTx(ctx, func(tx *sql.Tx) error {
			var aerr error
			ev, aerr = s.appendEventTx(ctx, tx, c.CommunityID, "member.profile_updated", actorHandle, nil, payload, nowStamp())
			if aerr != nil {
				return aerr
			}
			return s.applyReplicaStateTx(ctx, tx, ev)
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		s.publishEvent(c.CommunityID, ev)
	}
	if len(remoteIDs) > 0 {
		go func() {
			bctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			for _, communityID := range remoteIDs {
				_, _ = s.submitCandidate(bctx, communityID, actorHandle, "member.profile_updated", nil, payload)
			}
		}()
	}
	return firstErr
}

// hostValidateProfileUpdated validates a member.profile_updated submitted by
// the user's home server. The actor must be the profile owner and the origin
// must belong to the actor's home server.
func (s *Service) hostValidateProfileUpdated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		User    string             `json:"user"`
		Profile federation.Profile `json:"profile"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.User == "" {
		return nil, fmt.Errorf("%w: malformed member.profile_updated payload", ErrInvalid)
	}
	if p.User != req.Actor {
		return nil, fmt.Errorf("%w: actor must match profile user", ErrForbidden)
	}
	userLocal, userServer, ok := handle.Split(p.User)
	if !ok || userServer != caller {
		return nil, fmt.Errorf("%w: profile user does not belong to calling server", ErrForbidden)
	}
	normalizedUser := handle.Format(handle.NormalizeLocalpart(userLocal), userServer)
	if _, err := s.st.GetMember(ctx, c.CommunityID, normalizedUser); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: user is not a member of this community", ErrForbidden)
		}
		return nil, err
	}
	if strings.TrimSpace(p.Profile.DisplayName) == "" || utf8.RuneCountInString(p.Profile.DisplayName) > 64 {
		return nil, fmt.Errorf("%w: display_name must be 1-64 characters", ErrInvalid)
	}
	if utf8.RuneCountInString(p.Profile.StatusText) > 128 || utf8.RuneCountInString(p.Profile.StatusEmoji) > 32 {
		return nil, fmt.Errorf("%w: status is too long", ErrInvalid)
	}
	rawAvatar := strings.TrimSpace(string(p.Profile.Avatar))
	if rawAvatar != "" && rawAvatar != "null" {
		var ref MediaRef
		if err := json.Unmarshal([]byte(rawAvatar), &ref); err != nil ||
			!attachmentIDRe.MatchString(ref.AttachmentID) ||
			!allowedImage[ref.ContentType] ||
			ref.SizeBytes < 0 || ref.SizeBytes > maxAvatarBytes ||
			!sha256HexRe.MatchString(ref.SHA256) {
			return nil, fmt.Errorf("%w: invalid profile avatar", ErrInvalid)
		}
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

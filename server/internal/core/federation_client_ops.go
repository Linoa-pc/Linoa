package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

// ResolveRemoteCommunity resolves a community handle (localpart@host), caching
// a remote descriptor replica when the host is another server.
func (s *Service) ResolveRemoteCommunity(ctx context.Context, viewer *store.User, localpart, host string) (*CommunityView, bool, error) {
	if host == s.serverName {
		c, err := s.st.GetCommunityByLocalpart(ctx, localpart)
		if errors.Is(err, store.ErrNotFound) {
			if m, merr := s.st.GetCommittedMigrationByOldHandle(ctx, s.serverName, localpart); merr == nil {
				c, err = s.st.GetCommunity(ctx, m.CommunityID)
			}
		}
		if err != nil {
			return nil, false, mapStoreErr(err)
		}
		view, membership, err := s.GetCommunityView(ctx, c.CommunityID, viewer)
		if err != nil {
			return nil, false, err
		}
		return view, membership != nil, nil
	}
	desc, err := s.fed.GetCommunityByHandle(ctx, host, localpart)
	if err != nil {
		return nil, false, mapFederationError(err)
	}
	if err := s.upsertRemoteCommunityFromDescriptor(ctx, desc); err != nil {
		return nil, false, err
	}
	view, membership, err := s.GetCommunityView(ctx, desc.CommunityID, viewer)
	if err != nil {
		return nil, false, err
	}
	if membership == nil {
		view.MemberCount = desc.MemberCount
		view.LatestSeq = desc.LatestSeq
	}
	return view, membership != nil, nil
}

func (s *Service) upsertRemoteCommunityFromDescriptor(ctx context.Context, desc *federation.CommunityDescriptor) error {
	if desc == nil || desc.CommunityID == "" {
		return fmt.Errorf("%w: empty community descriptor", ErrInvalid)
	}
	_, host, ok := handle.Split(desc.Handle)
	if !ok {
		return fmt.Errorf("%w: malformed community handle %q", ErrInvalid, desc.Handle)
	}
	if desc.Authority.Host != "" {
		host = desc.Authority.Host
	}
	if host == "" || host == s.serverName {
		return fmt.Errorf("%w: descriptor is not from a remote host", ErrInvalid)
	}
	var iconJSON *string
	if len(desc.Icon) > 0 && strings.TrimSpace(string(desc.Icon)) != "null" {
		v := string(desc.Icon)
		iconJSON = &v
	}
	storedLocalpart := desc.Handle // full handle keeps uniqueness across remote hosts
	return s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM communities WHERE community_id = ?`, desc.CommunityID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			_, err := tx.ExecContext(ctx,
				`INSERT INTO communities (community_id, localpart, authority_host, name, description, icon_json, visibility, join_policy, owner_handle, history_floor_seq, latest_seq, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
				desc.CommunityID, storedLocalpart, host, desc.Name, desc.Description, nullableStr(iconJSON),
				desc.Visibility, desc.JoinPolicy, desc.Owner, desc.HistoryFloorSeq, desc.CreatedAt,
			)
			if err != nil {
				return mapStoreErr(err)
			}
		} else {
			if _, err := tx.ExecContext(ctx,
				`UPDATE communities SET localpart = ?, authority_host = ?, name = ?, description = ?, icon_json = ?, visibility = ?, join_policy = ?, owner_handle = ?, history_floor_seq = ?
				 WHERE community_id = ?`,
				storedLocalpart, host, desc.Name, desc.Description, nullableStr(iconJSON), desc.Visibility, desc.JoinPolicy, desc.Owner, desc.HistoryFloorSeq, desc.CommunityID,
			); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM channels WHERE community_id = ?`, desc.CommunityID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE community_id = ?`, desc.CommunityID); err != nil {
			return err
		}
		for _, ch := range desc.Channels {
			allowed, _ := json.Marshal(nonNilStrings(ch.AllowedRoles))
			overrides := make([]store.ChannelOverride, 0, len(ch.Overrides))
			for _, o := range ch.Overrides {
				overrides = append(overrides, store.ChannelOverride{RoleID: o.RoleID, Allow: nonNilStrings(o.Allow), Deny: nonNilStrings(o.Deny)})
			}
			overridesJSON, _ := json.Marshal(overrides)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO channels (channel_id, community_id, name, topic, category, position, visibility, allowed_roles_json, overrides_json, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ch.ChannelID, desc.CommunityID, ch.Name, nullableStr(ch.Topic), nullableStr(ch.Category), ch.Position, ch.Visibility, string(allowed), string(overridesJSON), desc.CreatedAt,
			); err != nil {
				return err
			}
		}
		for _, r := range desc.Roles {
			perms, _ := json.Marshal(nonNilStrings(r.Permissions))
			isEveryone := 0
			if r.RoleID == desc.EveryoneRoleID {
				isEveryone = 1
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO roles (role_id, community_id, name, color, position, permissions_json, mentionable, is_everyone, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.RoleID, desc.CommunityID, r.Name, nullableStr(r.Color), r.Position, string(perms), boolInt(r.Mentionable), isEveryone, desc.CreatedAt,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) syncRemoteCommunityEvents(ctx context.Context, communityID string) error {
	for page := 0; page < 200; page++ {
		c, err := s.st.GetCommunity(ctx, communityID)
		if err != nil {
			return mapStoreErr(err)
		}
		if !s.isRemoteCommunity(c) {
			return nil
		}
		host := s.communityHost(c)
		resp, err := s.fed.PullEvents(ctx, host, communityID, c.LatestSeq, 200)
		if err != nil {
			return mapFederationError(err)
		}
		if len(resp.Events) == 0 {
			return nil
		}
		for _, raw := range resp.Events {
			var probe struct {
				Type    string `json:"type"`
				EventID string `json:"event_id"`
			}
			if err := json.Unmarshal(raw, &probe); err != nil {
				return fmt.Errorf("%w: malformed stream item", ErrInvalid)
			}
			if probe.EventID == "" && probe.Type == "redacted" {
				var stub federation.Stub
				if err := json.Unmarshal(raw, &stub); err != nil {
					return fmt.Errorf("%w: malformed stub", ErrInvalid)
				}
				if err := s.applyStubSeq(ctx, communityID, stub.Seq); err != nil {
					return err
				}
				continue
			}
			var ev event.Event
			if err := json.Unmarshal(raw, &ev); err != nil {
				return fmt.Errorf("%w: malformed event", ErrInvalid)
			}
			if err := s.verifyFederatedEvent(ctx, &ev, host); err != nil {
				return fmt.Errorf("%w: %v", ErrForbidden, err)
			}
			if _, err := s.applyIncomingEvent(ctx, &ev); err != nil {
				return err
			}
		}
		if !resp.HasMore {
			return nil
		}
	}
	return nil
}

func (s *Service) fetchAndUpsertRemoteMembers(ctx context.Context, communityID string) error {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return mapStoreErr(err)
	}
	if !s.isRemoteCommunity(c) {
		return nil
	}
	resp, err := s.fed.GetMembers(ctx, s.communityHost(c), communityID)
	if err != nil {
		return mapFederationError(err)
	}
	return s.st.WithTx(ctx, func(tx *sql.Tx) error {
		for _, m := range resp.Members {
			if m.User.Handle == "" {
				continue
			}
			displayName := m.User.Profile.DisplayName
			if displayName == "" {
				displayName = m.User.Handle
			}
			var avatarJSON *string
			if len(m.User.Profile.Avatar) > 0 && strings.TrimSpace(string(m.User.Profile.Avatar)) != "null" {
				v := string(m.User.Profile.Avatar)
				avatarJSON = &v
			}
			rolesJSON, _ := json.Marshal(nonNilStrings(m.Roles))
			if _, err := tx.ExecContext(ctx,
				`INSERT OR REPLACE INTO members (community_id, user_handle, user_id, display_name, avatar_json, roles_json, joined_at, timed_out_until)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				communityID, m.User.Handle, m.User.UserID, displayName, nullableStr(avatarJSON), string(rolesJSON), m.JoinedAt, nullableStr(m.TimedOutUntil),
			); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) joinRemoteCommunity(ctx context.Context, user *store.User, c *store.Community, inviteCode, message string) (*JoinOutcome, error) {
	host := s.communityHost(c)
	var avatarRaw json.RawMessage
	if user.AvatarJSON != nil {
		avatarRaw = json.RawMessage(*user.AvatarJSON)
	}
	jreq := federation.JoinRequest{
		RequestID: ulid.New("req"),
		User: federation.JoinUser{
			UserID: user.UserID, Handle: s.userHandle(user),
			Profile: federation.Profile{DisplayName: user.DisplayName, Avatar: avatarRaw},
		},
	}
	if v := strings.TrimSpace(inviteCode); v != "" {
		jreq.InviteCode = &v
	}
	if v := strings.TrimSpace(message); v != "" {
		jreq.Message = &v
	}
	resp, err := s.fed.Join(ctx, host, c.CommunityID, jreq)
	if err != nil {
		return nil, mapFederationError(err)
	}
	switch resp.Status {
	case "pending":
		_, _ = s.st.DB().ExecContext(ctx,
			`INSERT OR IGNORE INTO join_requests (request_id, community_id, user_handle, user_id, display_name, avatar_json, message, status, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
			resp.RequestID, c.CommunityID, s.userHandle(user), user.UserID, user.DisplayName,
			nullableStr(user.AvatarJSON), nullableStr(jreq.Message), nowStamp(),
		)
		return &JoinOutcome{Status: "pending", RequestID: resp.RequestID}, nil

	case "joined":
		desc := resp.Community
		if desc == nil {
			desc, err = s.fed.GetCommunity(ctx, host, c.CommunityID)
			if err != nil {
				return nil, mapFederationError(err)
			}
		}
		if err := s.upsertRemoteCommunityFromDescriptor(ctx, desc); err != nil {
			return nil, err
		}
		if err := s.syncRemoteCommunityEvents(ctx, c.CommunityID); err != nil {
			return nil, err
		}
		if err := s.fetchAndUpsertRemoteMembers(ctx, c.CommunityID); err != nil {
			return nil, err
		}
		view, _, err := s.GetCommunityView(ctx, c.CommunityID, user)
		if err != nil {
			return nil, err
		}
		return &JoinOutcome{Status: "joined", Community: view}, nil

	default:
		return nil, fmt.Errorf("%w: unexpected join status %q", ErrInvalid, resp.Status)
	}
}

func (s *Service) leaveRemoteCommunity(ctx context.Context, user *store.User, c *store.Community) error {
	host := s.communityHost(c)
	err := s.fed.Leave(ctx, host, c.CommunityID, federation.LeaveRequest{
		User: federation.LeaveUser{UserID: user.UserID, Handle: s.userHandle(user)},
	})
	if err != nil {
		return mapFederationError(err)
	}
	if err := s.syncRemoteCommunityEvents(ctx, c.CommunityID); err != nil {
		// Best-effort local cleanup if catch-up fails.
		_, _ = s.st.DB().ExecContext(ctx, `DELETE FROM members WHERE community_id = ? AND user_handle = ?`, c.CommunityID, s.userHandle(user))
	}
	return nil
}

// submitCandidate sends a candidate event to the remote host, then verifies and
// applies the returned canonical event to the local replica.
func (s *Service) submitCandidate(ctx context.Context, communityID, actorHandle, typ string, channelID *string, payload any) (*event.Event, error) {
	return s.submitCandidateWithActor(ctx, communityID, actorHandle, typ, channelID, payload, nil)
}

func (s *Service) submitCandidateWithActor(ctx context.Context, communityID, actorHandle, typ string, channelID *string, payload any, actorSig *event.ActorSignature) (*event.Event, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	host := s.communityHost(c)
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	payloadHash, err := event.PayloadHash(payloadBytes)
	if err != nil {
		return nil, err
	}
	var epoch string
	var originSeq uint64
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT epoch, next_seq FROM origin_state WHERE id = 1`).Scan(&epoch, &originSeq); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE origin_state SET next_seq = ? WHERE id = 1`, originSeq+1)
		return err
	})
	if err != nil {
		return nil, err
	}
	createdAt := nowStamp()
	temp := &event.Event{
		Type: typ, Actor: actorHandle, OriginServer: s.serverName, OriginEpoch: epoch, OriginSeq: originSeq,
		ChannelID: channelID, CreatedAt: createdAt, Payload: payloadBytes, PayloadSHA256: payloadHash,
		ActorSignature: actorSig,
	}
	if err := event.SignOrigin(temp, s.keyID, s.priv); err != nil {
		return nil, err
	}
	req := federation.SubmitEventRequest{
		Type: typ, Actor: actorHandle, OriginEpoch: epoch, OriginSeq: originSeq, ChannelID: channelID,
		CreatedAt: createdAt, Payload: payloadBytes, PayloadSHA256: payloadHash, OriginSignature: temp.OriginSignature,
		ActorSignature: actorSig,
	}
	ev, err := s.fed.SubmitEvent(ctx, host, communityID, req)
	if err != nil {
		return nil, mapFederationError(err)
	}
	if ev == nil {
		return nil, nil
	}
	if err := s.verifyFederatedEvent(ctx, ev, host); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrForbidden, err)
	}
	if _, err := s.applyIncomingEvent(ctx, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

func (s *Service) sendRemoteMessage(ctx context.Context, actor *store.User, c *store.Community, ch *store.Channel, in SendMessageInput) (*event.Event, error) {
	if err := validateMessageContent(in.Content, len(in.Attachments) > 0); err != nil {
		return nil, err
	}
	forwardedFrom, err := normalizeForwardedFrom(in.ForwardedFrom)
	if err != nil {
		return nil, err
	}
	actorHandle := s.userHandle(actor)
	attachments := make([]AttachmentView, 0, len(in.Attachments))
	seenAtt := map[string]bool{}
	for _, ref := range in.Attachments {
		if err := validateAttachmentMetadata(ref.Filename, ref.ContentType, ref.SizeBytes, ref.SHA256); err != nil {
			return nil, err
		}
		if !attachmentIDRe.MatchString(ref.AttachmentID) || seenAtt[ref.AttachmentID] {
			return nil, fmt.Errorf("%w: invalid attachment_id", ErrInvalid)
		}
		seenAtt[ref.AttachmentID] = true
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
		attachments = append(attachments, AttachmentView{
			AttachmentID: a.AttachmentID, Filename: a.Filename, ContentType: a.ContentType,
			SizeBytes: a.SizeBytes, SHA256: a.SHA256,
		})
	}
	mentions := make([]string, 0, len(in.Mentions))
	for _, h := range in.Mentions {
		lp, srv, ok := handle.Split(strings.TrimSpace(h))
		if !ok {
			return nil, fmt.Errorf("%w: invalid mention handle", ErrInvalid)
		}
		mentions = append(mentions, handle.NormalizeLocalpart(lp)+"@"+srv)
	}
	payload := struct {
		Content         string           `json:"content"`
		ReplyTo         *string          `json:"reply_to"`
		Attachments     []AttachmentView `json:"attachments"`
		Mentions        []string         `json:"mentions"`
		MentionRoles    []string         `json:"mention_roles"`
		MentionEveryone bool             `json:"mention_everyone"`
		ForwardedFrom   *ForwardedFrom   `json:"forwarded_from,omitempty"`
	}{
		Content: in.Content, ReplyTo: in.ReplyTo, Attachments: attachments,
		Mentions: mentions, MentionRoles: nonNilStrings(in.MentionRoles), MentionEveryone: in.MentionEveryone,
		ForwardedFrom: forwardedFrom,
	}
	if err := s.verifyActorSignatureForPayload(ctx, "message.created", actorHandle, &ch.ChannelID, payload, in.ActorSignature); err != nil {
		return nil, err
	}
	host := s.communityHost(c)
	for _, att := range attachments {
		if err := s.fed.RegisterAttachment(ctx, host, c.CommunityID, federation.AttachmentRegisterRequest{
			AttachmentID: att.AttachmentID, Actor: actorHandle, Filename: att.Filename,
			ContentType: att.ContentType, SizeBytes: att.SizeBytes, SHA256: att.SHA256,
		}); err != nil {
			return nil, mapFederationError(err)
		}
		data, err := s.readBlob(att.AttachmentID)
		if err != nil {
			return nil, err
		}
		if err := s.fed.UploadAttachmentContent(ctx, host, c.CommunityID, att.AttachmentID, data); err != nil {
			return nil, mapFederationError(err)
		}
	}
	return s.submitCandidateWithActor(ctx, c.CommunityID, actorHandle, "message.created", &ch.ChannelID, payload, in.ActorSignature)
}

func (s *Service) editRemoteMessage(ctx context.Context, actor *store.User, c *store.Community, target *event.Event, content string, actorSig *event.ActorSignature) (*event.Event, error) {
	if err := validateMessageContent(content, false); err != nil {
		return nil, err
	}
	payload := struct {
		TargetEventID string `json:"target_event_id"`
		Content       string `json:"content"`
	}{target.EventID, content}
	actorHandle := s.userHandle(actor)
	if err := s.verifyActorSignatureForPayload(ctx, "message.edited", actorHandle, target.ChannelID, payload, actorSig); err != nil {
		return nil, err
	}
	return s.submitCandidateWithActor(ctx, c.CommunityID, actorHandle, "message.edited", target.ChannelID, payload, actorSig)
}

func (s *Service) deleteRemoteMessage(ctx context.Context, actor *store.User, c *store.Community, target *event.Event, messageEventID string, actorSig *event.ActorSignature) (*event.Event, error) {
	payload := map[string]any{"target_event_id": messageEventID}
	actorHandle := s.userHandle(actor)
	if err := s.verifyActorSignatureForPayload(ctx, "message.deleted", actorHandle, target.ChannelID, payload, actorSig); err != nil {
		return nil, err
	}
	return s.submitCandidateWithActor(ctx, c.CommunityID, actorHandle, "message.deleted", target.ChannelID, payload, actorSig)
}

func (s *Service) addRemoteReaction(ctx context.Context, actor *store.User, c *store.Community, ch *store.Channel, messageEventID, emoji string, actorSig *event.ActorSignature) (*event.Event, error) {
	if err := validateEmoji(emoji); err != nil {
		return nil, err
	}
	payload := map[string]any{"target_event_id": messageEventID, "emoji": emoji}
	actorHandle := s.userHandle(actor)
	if err := s.verifyActorSignatureForPayload(ctx, "reaction.added", actorHandle, &ch.ChannelID, payload, actorSig); err != nil {
		return nil, err
	}
	return s.submitCandidateWithActor(ctx, c.CommunityID, actorHandle, "reaction.added", &ch.ChannelID, payload, actorSig)
}

func (s *Service) removeRemoteReaction(ctx context.Context, actor *store.User, c *store.Community, ch *store.Channel, messageEventID, emoji string, actorSig *event.ActorSignature) (*event.Event, error) {
	if err := validateEmoji(emoji); err != nil {
		return nil, err
	}
	payload := map[string]any{"target_event_id": messageEventID, "emoji": emoji}
	actorHandle := s.userHandle(actor)
	if err := s.verifyActorSignatureForPayload(ctx, "reaction.removed", actorHandle, &ch.ChannelID, payload, actorSig); err != nil {
		return nil, err
	}
	return s.submitCandidateWithActor(ctx, c.CommunityID, actorHandle, "reaction.removed", &ch.ChannelID, payload, actorSig)
}

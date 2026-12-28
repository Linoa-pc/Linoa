package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/descriptor"
	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

// mapFederationError converts federation client errors into core sentinel errors.
func mapFederationError(err error) error {
	if err == nil {
		return nil
	}
	var ae *federation.APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "not_found":
			return ErrNotFound
		case "forbidden", "join_denied":
			return ErrForbidden
		case "server_blocked":
			return ErrServerBlocked
		case "moved":
			return ErrMoved
		case "community_frozen":
			return ErrFrozen
		case "dm_blocked":
			return ErrDMBlocked
		case "rate_limited":
			return ErrRateLimited
		case "key_packages_unavailable":
			return ErrKeyPackagesUnavailable
		case "not_member":
			return ErrNotMember
		case "user_banned":
			return ErrBanned
		case "invite_required":
			return ErrInviteRequired
		case "invite_invalid":
			return ErrInviteInvalid
		case "timed_out":
			return ErrTimedOut
		case "conflict":
			return ErrConflict
		case "origin_seq_conflict":
			return ErrOriginSeqConflict
		case "owner_cannot_leave":
			return ErrOwnerCannotLeave
		case "host_unavailable":
			return ErrHostUnavailable
		case "invalid_request", "payload_too_large":
			return fmt.Errorf("%w: %s", ErrInvalid, ae.Message)
		}
		if ae.Status >= 500 {
			return ErrHostUnavailable
		}
		return fmt.Errorf("%w: %s", ErrInvalid, ae.Message)
	}
	return fmt.Errorf("%w: %v", ErrHostUnavailable, err)
}

func serverDomain(h string) string {
	_, srv, ok := handle.Split(strings.TrimSpace(h))
	if !ok {
		return ""
	}
	return srv
}

// ---- Outbox enqueueing ----

func (s *Service) deliveryTargetsTx(ctx context.Context, tx *sql.Tx, communityID string, ev *event.Event) ([]string, error) {
	var authHost string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(authority_host,'') FROM communities WHERE community_id = ?`, communityID).Scan(&authHost); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if authHost != "" && authHost != s.serverName {
		return nil, nil
	}
	set := map[string]bool{}
	add := func(h string) {
		srv := serverDomain(h)
		if srv != "" && srv != s.serverName {
			set[srv] = true
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT user_handle FROM members WHERE community_id = ?`, communityID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return nil, err
		}
		add(h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	add(ev.Actor)
	var payload struct {
		User    string `json:"user"`
		Changes struct {
			Owner string `json:"owner"`
		} `json:"changes"`
	}
	if json.Unmarshal(ev.Payload, &payload) == nil {
		add(payload.User)
		add(payload.Changes.Owner)
	}
	out := make([]string, 0, len(set))
	for srv := range set {
		out = append(out, srv)
	}
	sort.Strings(out)
	return out, nil
}

func (s *Service) enqueueDeliveriesTx(ctx context.Context, tx *sql.Tx, communityID string, ev *event.Event) error {
	targets, err := s.deliveryTargetsTx(ctx, tx, communityID, ev)
	if err != nil {
		return err
	}
	now := nowStamp()
	for _, target := range targets {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO federation_deliveries (community_id, event_id, target_server, created_at, next_attempt_at)
			 VALUES (?, ?, ?, ?, ?)`,
			communityID, ev.EventID, target, now, now,
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) appendSubmittedEventTx(ctx context.Context, tx *sql.Tx, communityID, typ, actor string, channelID *string, createdAt string, payload json.RawMessage, payloadSHA string, originServer, originEpoch string, originSeq uint64, originSig event.Signature, actorSig *event.ActorSignature) (*event.Event, error) {
	var latest uint64
	if err := tx.QueryRowContext(ctx, `SELECT latest_seq FROM communities WHERE community_id = ?`, communityID).Scan(&latest); err != nil {
		return nil, fmt.Errorf("core: read community seq: %w", err)
	}
	seq := latest + 1
	ev := &event.Event{
		EventID:         ulid.New("evt"),
		CommunityID:     communityID,
		Seq:             seq,
		Type:            typ,
		Actor:           actor,
		OriginServer:    originServer,
		OriginEpoch:     originEpoch,
		OriginSeq:       originSeq,
		ChannelID:       channelID,
		CreatedAt:       createdAt,
		Payload:         payload,
		PayloadSHA256:   payloadSHA,
		OriginSignature: originSig,
		ActorSignature:  actorSig,
	}
	if err := event.SignAuthority(ev, s.serverName, s.keyID, s.priv); err != nil {
		return nil, err
	}
	originSigJSON, err := json.Marshal(ev.OriginSignature)
	if err != nil {
		return nil, err
	}
	var actorSigJSON any
	if ev.ActorSignature != nil {
		b, err := json.Marshal(ev.ActorSignature)
		if err != nil {
			return nil, err
		}
		actorSigJSON = string(b)
	}
	sigsJSON, err := json.Marshal(ev.Signatures)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events (event_id, community_id, seq, type, actor, origin_server, origin_epoch, origin_seq, channel_id, created_at, payload_json, payload_sha256, origin_signature_json, actor_signature_json, signatures_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.EventID, ev.CommunityID, ev.Seq, ev.Type, ev.Actor, ev.OriginServer, ev.OriginEpoch, ev.OriginSeq,
		nullableStr(ev.ChannelID), ev.CreatedAt, string(ev.Payload), ev.PayloadSHA256, string(originSigJSON), actorSigJSON, string(sigsJSON),
	); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE communities SET latest_seq = ? WHERE community_id = ?`, seq, communityID); err != nil {
		return nil, err
	}
	if err := s.enqueueDeliveriesTx(ctx, tx, communityID, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

// ---- Host-side federation API logic ----

// CommunityDescriptorForPeer builds the host's full descriptor for federation peers.
func (s *Service) CommunityDescriptorForPeer(ctx context.Context, communityID string) (*CommunityView, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrNotFound
	}
	view, _, err := s.GetCommunityView(ctx, communityID, nil)
	if err != nil {
		return nil, err
	}
	channels, err := s.st.ListChannels(ctx, communityID)
	if err != nil {
		return nil, err
	}
	views := make([]ChannelView, 0, len(channels))
	for _, ch := range channels {
		views = append(views, channelView(ch))
	}
	view.Channels = views
	return view, nil
}

// FederationMembers returns the authoritative member list for a peer participant server.
func (s *Service) FederationMembers(ctx context.Context, caller, communityID string) ([]MemberView, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrNotFound
	}
	member, err := hasParticipantServer(ctx, s.st, communityID, caller)
	if err != nil {
		return nil, err
	}
	if !member {
		return nil, ErrNotMember
	}
	members, err := s.st.ListMembers(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]MemberView, 0, len(members))
	for _, m := range members {
		out = append(out, s.memberView(m))
	}
	return out, nil
}

// CommunityDescriptorByLocalpart resolves a locally hosted community by localpart.
func (s *Service) CommunityDescriptorByLocalpart(ctx context.Context, localpart string) (*CommunityView, error) {
	c, err := s.st.GetCommunityByLocalpart(ctx, localpart)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrNotFound
	}
	return s.CommunityDescriptorForPeer(ctx, c.CommunityID)
}

func hasParticipantServer(ctx context.Context, st *store.Store, communityID, server string) (bool, error) {
	members, err := st.ListMembers(ctx, communityID)
	if err != nil {
		return false, err
	}
	for _, m := range members {
		if serverDomain(m.UserHandle) == server {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) serverCanViewChannel(ctx context.Context, communityID, channelID, targetServer string) (bool, error) {
	ch, err := s.st.GetChannel(ctx, channelID)
	if err != nil {
		return false, nil
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return false, err
	}
	roles, err := s.st.ListRoles(ctx, communityID)
	if err != nil {
		return false, err
	}
	members, err := s.st.ListMembers(ctx, communityID)
	if err != nil {
		return false, err
	}
	for _, m := range members {
		if serverDomain(m.UserHandle) != targetServer {
			continue
		}
		if canViewChannel(c, m, ch, roles) {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) streamItemForTarget(ctx context.Context, ev *event.Event, targetServer string) (json.RawMessage, error) {
	if ev.ChannelID != nil && isContentEvent(ev) {
		ok, err := s.serverCanViewChannel(ctx, ev.CommunityID, *ev.ChannelID, targetServer)
		if err != nil {
			return nil, err
		}
		if !ok {
			return json.Marshal(federation.Stub{CommunityID: ev.CommunityID, Seq: ev.Seq, Type: "redacted"})
		}
	}
	return json.Marshal(ev)
}

func (s *Service) HostJoin(ctx context.Context, caller, communityID string, req federation.JoinRequest) (*federation.JoinResponse, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrNotFound
	}
	if c.Frozen {
		return nil, ErrFrozen
	}
	userHandle := strings.TrimSpace(req.User.Handle)
	domain := serverDomain(userHandle)
	if domain == "" || domain != caller {
		return nil, fmt.Errorf("%w: user handle does not belong to calling server", ErrForbidden)
	}
	if existing, err := s.st.GetMember(ctx, communityID, userHandle); err == nil {
		desc, derr := s.peerDescriptorFromView(ctx, communityID)
		if derr != nil {
			return nil, derr
		}
		_ = existing
		return &federation.JoinResponse{Status: "joined", Community: desc}, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	banned, err := s.st.IsBanned(ctx, communityID, userHandle)
	if err != nil {
		return nil, err
	}
	if banned {
		return nil, ErrBanned
	}
	displayName := strings.TrimSpace(req.User.Profile.DisplayName)
	if displayName == "" {
		if lp, _, ok := handle.Split(userHandle); ok {
			displayName = lp
		} else {
			displayName = userHandle
		}
	}
	var avatarJSON *string
	if len(req.User.Profile.Avatar) > 0 && strings.TrimSpace(string(req.User.Profile.Avatar)) != "null" {
		v := string(req.User.Profile.Avatar)
		avatarJSON = &v
	}

	switch c.JoinPolicy {
	case "open":
		ev, err := s.hostJoinRemoteNow(ctx, c, userHandle, req.User.UserID, displayName, avatarJSON, "open", "")
		if err != nil {
			return nil, err
		}
		_ = ev
		desc, err := s.peerDescriptorFromView(ctx, communityID)
		if err != nil {
			return nil, err
		}
		return &federation.JoinResponse{Status: "joined", Community: desc}, nil

	case "invite":
		code := ""
		if req.InviteCode != nil {
			code = strings.TrimSpace(*req.InviteCode)
		}
		if code == "" {
			return nil, ErrInviteRequired
		}
		inv, err := s.st.GetInviteByCode(ctx, code)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ErrInviteInvalid
			}
			return nil, err
		}
		if inv.CommunityID != communityID || !inviteUsable(inv, time.Now()) {
			return nil, ErrInviteInvalid
		}
		if _, err := s.hostJoinRemoteNow(ctx, c, userHandle, req.User.UserID, displayName, avatarJSON, "invite", inv.InviteID); err != nil {
			return nil, err
		}
		desc, err := s.peerDescriptorFromView(ctx, communityID)
		if err != nil {
			return nil, err
		}
		return &federation.JoinResponse{Status: "joined", Community: desc}, nil

	case "approval":
		if jr, err := s.st.FindPendingJoinRequest(ctx, communityID, userHandle); err == nil {
			return &federation.JoinResponse{Status: "pending", RequestID: jr.RequestID}, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		requestID := strings.TrimSpace(req.RequestID)
		if requestID == "" {
			requestID = ulid.New("req")
		}
		var msgPtr *string
		if req.Message != nil {
			msg := strings.TrimSpace(*req.Message)
			if msg != "" {
				msgPtr = &msg
			}
		}
		if _, err := s.st.DB().ExecContext(ctx,
			`INSERT INTO join_requests (request_id, community_id, user_handle, user_id, display_name, avatar_json, message, status, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
			requestID, communityID, userHandle, req.User.UserID, displayName, nullableStr(avatarJSON), nullableStr(msgPtr), nowStamp(),
		); err != nil {
			return nil, mapStoreErr(err)
		}
		return &federation.JoinResponse{Status: "pending", RequestID: requestID}, nil

	default:
		return nil, ErrForbidden
	}
}

func (s *Service) hostJoinRemoteNow(ctx context.Context, c *store.Community, userHandle, userID, displayName string, avatarJSON *string, via, inviteID string) (*event.Event, error) {
	now := nowStamp()
	var ev *event.Event
	err := s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if inviteID != "" {
			res, err := tx.ExecContext(ctx,
				`UPDATE invites SET uses = uses + 1 WHERE invite_id = ? AND revoked_at IS NULL AND (max_uses IS NULL OR uses < max_uses)`,
				inviteID,
			)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrInviteInvalid
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO members (community_id, user_handle, user_id, display_name, avatar_json, roles_json, joined_at, timed_out_until)
			 VALUES (?, ?, ?, ?, ?, '[]', ?, NULL)`,
			c.CommunityID, userHandle, userID, displayName, nullableStr(avatarJSON), now,
		); err != nil {
			return mapStoreErr(err)
		}
		payload := struct {
			User    string      `json:"user"`
			Profile ProfileView `json:"profile"`
			Via     string      `json:"via"`
		}{userHandle, ProfileView{DisplayName: displayName, Avatar: decodeAvatar(avatarJSON)}, via}
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, c.CommunityID, "member.joined", userHandle, nil, payload, now)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) HostLeave(ctx context.Context, caller, communityID string, req federation.LeaveRequest) error {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return ErrNotFound
	}
	if c.Frozen {
		return ErrFrozen
	}
	userHandle := strings.TrimSpace(req.User.Handle)
	if serverDomain(userHandle) != caller {
		return ErrForbidden
	}
	if _, err := s.st.GetMember(ctx, communityID, userHandle); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	if c.OwnerHandle == userHandle {
		return ErrOwnerCannotLeave
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, communityID, "member.left", userHandle, nil, map[string]any{"user": userHandle}, now)
		if aerr != nil {
			return aerr
		}
		_, derr := tx.ExecContext(ctx, `DELETE FROM members WHERE community_id = ? AND user_handle = ?`, communityID, userHandle)
		return derr
	})
	if err != nil {
		return err
	}
	s.publishEvent(communityID, ev)
	return nil
}

func (s *Service) HostJoinRequestStatus(ctx context.Context, caller, communityID, requestID string) (*federation.JoinResponse, error) {
	jr, err := s.st.GetJoinRequest(ctx, requestID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if jr.CommunityID != communityID || serverDomain(jr.UserHandle) != caller {
		return nil, ErrNotFound
	}
	resp := &federation.JoinResponse{RequestID: jr.RequestID, Status: "pending"}
	switch jr.Status {
	case "approved":
		resp.Status = "joined"
		if desc, derr := s.peerDescriptorFromView(ctx, communityID); derr == nil {
			resp.Community = desc
		}
	case "denied":
		resp.Status = "denied"
	}
	return resp, nil
}

func (s *Service) peerDescriptorFromView(ctx context.Context, communityID string) (*federation.CommunityDescriptor, error) {
	view, err := s.CommunityDescriptorForPeer(ctx, communityID)
	if err != nil {
		return nil, err
	}
	return coreViewToFederation(view), nil
}

func coreViewToFederation(v *CommunityView) *federation.CommunityDescriptor {
	out := &federation.CommunityDescriptor{
		CommunityID: v.CommunityID, Handle: v.Handle, Name: v.Name, Description: v.Description,
		Visibility: v.Visibility, JoinPolicy: v.JoinPolicy, Owner: v.Owner,
		Authority:       federation.Authority{Mode: v.Authority.Mode, Host: v.Authority.Host, Replicas: v.Authority.Replicas},
		LatestSeq:       v.LatestSeq,
		HistoryFloorSeq: v.HistoryFloorSeq,
		MemberCount:     v.MemberCount,
		EveryoneRoleID:  v.EveryoneRoleID,
		MigratedFrom:    v.MigratedFrom,
		CreatedAt:       v.CreatedAt,
	}
	if v.Icon != nil {
		if b, err := json.Marshal(v.Icon); err == nil {
			out.Icon = b
		}
	} else {
		out.Icon = json.RawMessage("null")
	}
	for _, ch := range v.Channels {
		fc := federation.Channel{
			ChannelID: ch.ChannelID, Name: ch.Name, Topic: ch.Topic, Category: ch.Category,
			Position: ch.Position, Visibility: ch.Visibility, AllowedRoles: ch.AllowedRoles,
		}
		for _, o := range ch.Overrides {
			fc.Overrides = append(fc.Overrides, federation.ChannelOverride{RoleID: o.RoleID, Allow: o.Allow, Deny: o.Deny})
		}
		out.Channels = append(out.Channels, fc)
	}
	for _, r := range v.Roles {
		out.Roles = append(out.Roles, federation.Role{
			RoleID: r.RoleID, Name: r.Name, Color: r.Color, Position: r.Position,
			Permissions: r.Permissions, Mentionable: r.Mentionable,
		})
	}
	return out
}

func (s *Service) verifyOriginSubmission(ctx context.Context, caller string, req federation.SubmitEventRequest) error {
	if serverDomain(req.Actor) != caller {
		return fmt.Errorf("%w: actor does not belong to calling server", ErrForbidden)
	}
	if req.OriginSignature.Signer != caller {
		return fmt.Errorf("%w: origin signature signer mismatch", ErrForbidden)
	}
	hash, err := event.PayloadHash(req.Payload)
	if err != nil || hash != req.PayloadSHA256 {
		return fmt.Errorf("%w: payload_sha256 mismatch", ErrInvalid)
	}
	temp := &event.Event{
		Type: req.Type, Actor: req.Actor, OriginServer: caller, OriginEpoch: req.OriginEpoch, OriginSeq: req.OriginSeq,
		ChannelID: req.ChannelID, CreatedAt: req.CreatedAt, Payload: req.Payload, PayloadSHA256: req.PayloadSHA256,
		OriginSignature: req.OriginSignature, ActorSignature: req.ActorSignature,
	}
	pub, key, err := s.fed.PublicKeyFor(ctx, caller, req.OriginSignature.KeyID)
	if err != nil {
		return fmt.Errorf("%w: cannot verify origin key", ErrForbidden)
	}
	if at, perr := time.Parse(time.RFC3339Nano, req.CreatedAt); perr == nil {
		if kerr := descriptor.KeyValidForEvent(*key, at); kerr != nil {
			return fmt.Errorf("%w: origin key not valid", ErrForbidden)
		}
	}
	if err := event.VerifyOrigin(temp, pub); err != nil {
		return fmt.Errorf("%w: invalid origin signature", ErrForbidden)
	}
	if req.ActorSignature != nil {
		if err := s.verifyActorSignature(ctx, req.Type, req.Actor, req.ChannelID, req.PayloadSHA256, req.ActorSignature); err != nil {
			return err
		}
	}
	return nil
}

// HostSubmitEvent validates and finalizes a participant-submitted candidate event.
func (s *Service) HostSubmitEvent(ctx context.Context, caller, communityID string, req federation.SubmitEventRequest) (*event.Event, bool, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, false, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, false, ErrNotFound
	}
	if err := s.verifyOriginSubmission(ctx, caller, req); err != nil {
		return nil, false, err
	}
	if existing, ferr := s.st.FindEventByOrigin(ctx, caller, req.OriginEpoch, req.OriginSeq); ferr == nil {
		same := existing.Type == req.Type && existing.Actor == req.Actor && existing.PayloadSHA256 == req.PayloadSHA256 &&
			existing.CreatedAt == req.CreatedAt &&
			((existing.ChannelID == nil && req.ChannelID == nil) || (existing.ChannelID != nil && req.ChannelID != nil && *existing.ChannelID == *req.ChannelID))
		if same {
			return existing, false, nil
		}
		return nil, false, ErrOriginSeqConflict
	} else if !errors.Is(ferr, store.ErrNotFound) {
		return nil, false, ferr
	}

	var ev *event.Event
	created := true
	switch req.Type {
	case "message.created":
		ev, err = s.hostValidateMessageCreated(ctx, c, caller, req)
	case "message.edited":
		ev, err = s.hostValidateMessageEdited(ctx, c, caller, req)
	case "message.deleted":
		ev, err = s.hostValidateMessageDeleted(ctx, c, caller, req)
	case "reaction.added", "reaction.removed":
		ev, err = s.hostValidateReaction(ctx, c, caller, req)
	case "channel.created":
		ev, err = s.hostValidateChannelCreated(ctx, c, caller, req)
	case "channel.updated":
		ev, err = s.hostValidateChannelUpdated(ctx, c, caller, req)
	case "channel.deleted":
		ev, err = s.hostValidateChannelDeleted(ctx, c, caller, req)
	case "role.created":
		ev, err = s.hostValidateRoleCreated(ctx, c, caller, req)
	case "role.updated":
		ev, err = s.hostValidateRoleUpdated(ctx, c, caller, req)
	case "role.deleted":
		ev, err = s.hostValidateRoleDeleted(ctx, c, caller, req)
	case "member.roles_updated":
		ev, err = s.hostValidateMemberRolesUpdated(ctx, c, caller, req)
	case "member.kicked":
		ev, err = s.hostValidateKick(ctx, c, caller, req)
	case "member.banned":
		ev, err = s.hostValidateBan(ctx, c, caller, req)
	case "member.unbanned":
		ev, err = s.hostValidateUnban(ctx, c, caller, req)
	case "member.timed_out":
		ev, err = s.hostValidateTimeout(ctx, c, caller, req)
	case "member.profile_updated":
		ev, err = s.hostValidateProfileUpdated(ctx, c, caller, req)
	case "community.updated":
		ev, err = s.hostValidateCommunityUpdated(ctx, c, caller, req)
	case "x-linoa-pins.pinned", "x-linoa-pins.unpinned":
		ev, err = s.hostValidatePinEvent(ctx, c, caller, req)
	case "x-linoa-assets.created":
		ev, err = s.hostValidateAssetCreated(ctx, c, caller, req)
	case "x-linoa-assets.deleted":
		ev, err = s.hostValidateAssetDeleted(ctx, c, caller, req)
	default:
		return nil, false, fmt.Errorf("%w: unsupported submitted event type %q", ErrInvalid, req.Type)
	}
	if err != nil {
		return nil, false, err
	}
	if ev == nil {
		return nil, false, nil
	}
	return ev, created, nil
}

func (s *Service) hostChannelContext(ctx context.Context, communityID string, channelID *string, actorHandle string) (*store.Channel, *store.Community, *store.Member, []*store.Role, error) {
	if channelID == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: channel_id is required", ErrInvalid)
	}
	ch, err := s.st.GetChannel(ctx, *channelID)
	if err != nil {
		return nil, nil, nil, nil, mapStoreErr(err)
	}
	if ch.CommunityID != communityID {
		return nil, nil, nil, nil, ErrNotFound
	}
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return ch, c, m, roles, err
	}
	return ch, c, m, roles, nil
}

func (s *Service) hostValidateMessageCreated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	ch, _, m, roles, err := s.hostChannelContext(ctx, c.CommunityID, req.ChannelID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if !hasPerm(channelPermissions(c, m, ch, roles), "send_messages") {
		return nil, fmt.Errorf("%w: missing permission send_messages", ErrForbidden)
	}
	if isTimedOut(m) {
		return nil, ErrTimedOut
	}
	if err := s.checkSlowmode(ctx, ch, req.Actor, canBypassSlowmode(c, m, roles)); err != nil {
		return nil, err
	}
	var p struct {
		Content         string                `json:"content"`
		ReplyTo         *string               `json:"reply_to"`
		Attachments     []submittedAttachment `json:"attachments"`
		Mentions        []string              `json:"mentions"`
		MentionRoles    []string              `json:"mention_roles"`
		MentionEveryone bool                  `json:"mention_everyone"`
		ForwardedFrom   *ForwardedFrom        `json:"forwarded_from,omitempty"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		return nil, fmt.Errorf("%w: malformed message payload", ErrInvalid)
	}
	if err := validateMessageContent(p.Content, len(p.Attachments) > 0); err != nil {
		return nil, err
	}
	if _, err := normalizeForwardedFrom(p.ForwardedFrom); err != nil {
		return nil, err
	}
	if p.ReplyTo != nil {
		target, err := s.st.GetEvent(ctx, *p.ReplyTo)
		if err != nil || target.Type != "message.created" || target.ChannelID == nil || *target.ChannelID != ch.ChannelID {
			return nil, fmt.Errorf("%w: invalid reply_to", ErrInvalid)
		}
	}
	if len(p.Mentions) > 25 || len(p.MentionRoles) > 25 {
		return nil, fmt.Errorf("%w: too many mentions", ErrInvalid)
	}
	if len(p.MentionRoles) > 0 {
		roleByID := map[string]*store.Role{}
		for _, r := range roles {
			roleByID[r.RoleID] = r
		}
		cperms := communityPermissions(c, m, roles)
		for _, rid := range p.MentionRoles {
			r, ok := roleByID[rid]
			if !ok || r.IsEveryone {
				return nil, fmt.Errorf("%w: invalid role mention", ErrInvalid)
			}
			if !r.Mentionable && !hasPerm(cperms, "manage_roles") {
				return nil, fmt.Errorf("%w: role is not mentionable", ErrInvalid)
			}
		}
	}
	if p.MentionEveryone && !hasPerm(communityPermissions(c, m, roles), "mention_everyone") {
		return nil, fmt.Errorf("%w: missing permission mention_everyone", ErrForbidden)
	}
	attachIDs, err := s.validateSubmittedAttachments(ctx, req.Actor, p.Attachments)
	if err != nil {
		return nil, err
	}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendSubmittedEventTx(ctx, tx, c.CommunityID, req.Type, req.Actor, req.ChannelID, req.CreatedAt, req.Payload, req.PayloadSHA256, caller, req.OriginEpoch, req.OriginSeq, req.OriginSignature, req.ActorSignature)
		if aerr != nil {
			return aerr
		}
		if len(attachIDs) > 0 {
			return bindAttachmentsTx(ctx, tx, c.CommunityID, ev.EventID, attachIDs)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) hostValidateMessageEdited(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		TargetEventID string `json:"target_event_id"`
		Content       string `json:"content"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.TargetEventID == "" {
		return nil, fmt.Errorf("%w: malformed message.edited payload", ErrInvalid)
	}
	target, err := s.st.GetEvent(ctx, p.TargetEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if target.Type != "message.created" || target.ChannelID == nil {
		return nil, ErrNotFound
	}
	if req.ChannelID == nil || *req.ChannelID != *target.ChannelID {
		return nil, fmt.Errorf("%w: channel mismatch", ErrInvalid)
	}
	ch, _, m, roles, err := s.hostChannelContext(ctx, c.CommunityID, target.ChannelID, req.Actor)
	if err != nil {
		return nil, err
	}
	if target.Actor != req.Actor {
		return nil, fmt.Errorf("%w: only the author can edit a message", ErrForbidden)
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if event.IsRedacted(target.Payload) {
		return nil, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	if isTimedOut(m) {
		return nil, ErrTimedOut
	}
	if err := validateMessageContent(p.Content, false); err != nil {
		return nil, err
	}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendSubmittedEventTx(ctx, tx, c.CommunityID, req.Type, req.Actor, target.ChannelID, req.CreatedAt, req.Payload, req.PayloadSHA256, caller, req.OriginEpoch, req.OriginSeq, req.OriginSignature, req.ActorSignature)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) hostValidateMessageDeleted(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		TargetEventID string `json:"target_event_id"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.TargetEventID == "" {
		return nil, fmt.Errorf("%w: malformed message.deleted payload", ErrInvalid)
	}
	target, err := s.st.GetEvent(ctx, p.TargetEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if target.Type != "message.created" || target.ChannelID == nil {
		return nil, ErrNotFound
	}
	if req.ChannelID == nil || *req.ChannelID != *target.ChannelID {
		return nil, fmt.Errorf("%w: channel mismatch", ErrInvalid)
	}
	if event.IsRedacted(target.Payload) {
		return nil, fmt.Errorf("%w: message is already deleted", ErrConflict)
	}
	ch, _, m, roles, err := s.hostChannelContext(ctx, c.CommunityID, target.ChannelID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if target.Actor != req.Actor {
		if !hasPerm(channelPermissions(c, m, ch, roles), "manage_messages") {
			return nil, fmt.Errorf("%w: missing permission manage_messages", ErrForbidden)
		}
		if !isOwner(c, m) {
			if author, aerr := s.st.GetMember(ctx, c.CommunityID, target.Actor); aerr == nil {
				if memberRank(author, roles) >= memberRank(m, roles) {
					return nil, fmt.Errorf("%w: cannot delete a message from a member at or above your rank", ErrForbidden)
				}
			}
		}
	}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendSubmittedEventTx(ctx, tx, c.CommunityID, req.Type, req.Actor, target.ChannelID, req.CreatedAt, req.Payload, req.PayloadSHA256, caller, req.OriginEpoch, req.OriginSeq, req.OriginSignature, req.ActorSignature)
		if aerr != nil {
			return aerr
		}
		if rerr := s.redactTargetTx(ctx, tx, c.CommunityID, p.TargetEventID); rerr != nil {
			return rerr
		}
		_, derr := tx.ExecContext(ctx, `UPDATE attachments SET status = 'deleted' WHERE message_event_id = ?`, p.TargetEventID)
		return derr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) hostValidateReaction(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		TargetEventID string `json:"target_event_id"`
		Emoji         string `json:"emoji"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.TargetEventID == "" {
		return nil, fmt.Errorf("%w: malformed reaction payload", ErrInvalid)
	}
	if err := validateEmoji(p.Emoji); err != nil {
		return nil, err
	}
	target, err := s.st.GetEvent(ctx, p.TargetEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if target.Type != "message.created" || target.ChannelID == nil {
		return nil, ErrNotFound
	}
	if req.ChannelID == nil || *req.ChannelID != *target.ChannelID {
		return nil, fmt.Errorf("%w: channel mismatch", ErrInvalid)
	}
	if event.IsRedacted(target.Payload) {
		return nil, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	ch, _, m, roles, err := s.hostChannelContext(ctx, c.CommunityID, target.ChannelID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if req.Type == "reaction.added" && !hasPerm(channelPermissions(c, m, ch, roles), "add_reactions") {
		return nil, fmt.Errorf("%w: missing permission add_reactions", ErrForbidden)
	}
	if isTimedOut(m) {
		return nil, ErrTimedOut
	}
	active, err := s.reactionActive(ctx, ch.ChannelID, p.TargetEventID, req.Actor, p.Emoji)
	if err != nil {
		return nil, err
	}
	if req.Type == "reaction.added" && active {
		return nil, nil
	}
	if req.Type == "reaction.removed" && !active {
		return nil, nil
	}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendSubmittedEventTx(ctx, tx, c.CommunityID, req.Type, req.Actor, target.ChannelID, req.CreatedAt, req.Payload, req.PayloadSHA256, caller, req.OriginEpoch, req.OriginSeq, req.OriginSignature, req.ActorSignature)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) BuildFederationStream(ctx context.Context, caller, communityID string, since uint64, limit int) (*federation.EventsResponse, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrNotFound
	}
	member, err := hasParticipantServer(ctx, s.st, communityID, caller)
	if err != nil {
		return nil, err
	}
	if !member {
		return nil, ErrNotMember
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > eventsPageMax {
		limit = eventsPageMax
	}
	events, err := s.st.ListEventsAfter(ctx, communityID, since, limit+1)
	if err != nil {
		return nil, err
	}
	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
	}
	items := make([]json.RawMessage, 0, len(events))
	for _, ev := range events {
		raw, err := s.streamItemForTarget(ctx, ev, caller)
		if err != nil {
			return nil, err
		}
		items = append(items, raw)
	}
	return &federation.EventsResponse{
		Events: items, LatestSeq: c.LatestSeq, HistoryFloorSeq: c.HistoryFloorSeq, HasMore: hasMore,
	}, nil
}

func (s *Service) HandleInbox(ctx context.Context, caller string, req federation.InboxRequest) error {
	if len(req.Events) > 0 {
		if req.CommunityID == "" {
			return fmt.Errorf("%w: community_id is required", ErrInvalid)
		}
		c, err := s.st.GetCommunity(ctx, req.CommunityID)
		if err != nil {
			return mapStoreErr(err)
		}
		if s.communityHost(c) != caller {
			return fmt.Errorf("%w: caller is not the community authority host", ErrForbidden)
		}
		latest := c.LatestSeq
		fillGap := func(nextSeq uint64) error {
			if nextSeq <= latest+1 {
				return nil
			}
			if err := s.syncRemoteCommunityEvents(ctx, req.CommunityID); err != nil {
				return err
			}
			if cc, cerr := s.st.GetCommunity(ctx, req.CommunityID); cerr == nil {
				latest = cc.LatestSeq
			}
			return nil
		}
		for _, raw := range req.Events {
			var probe struct {
				Type    string `json:"type"`
				EventID string `json:"event_id"`
				Seq     uint64 `json:"seq"`
			}
			if err := json.Unmarshal(raw, &probe); err != nil {
				return fmt.Errorf("%w: malformed stream item", ErrInvalid)
			}
			if probe.EventID == "" && probe.Type == "redacted" {
				var stub federation.Stub
				if err := json.Unmarshal(raw, &stub); err != nil {
					return fmt.Errorf("%w: malformed stub", ErrInvalid)
				}
				if err := fillGap(stub.Seq); err != nil {
					return err
				}
				if err := s.applyStubSeq(ctx, req.CommunityID, stub.Seq); err != nil {
					return err
				}
				if stub.Seq > latest {
					latest = stub.Seq
				}
				continue
			}
			if err := fillGap(probe.Seq); err != nil {
				return err
			}
			var ev event.Event
			if err := json.Unmarshal(raw, &ev); err != nil {
				return fmt.Errorf("%w: malformed event", ErrInvalid)
			}
			if err := s.verifyFederatedEvent(ctx, &ev, caller); err != nil {
				return fmt.Errorf("%w: %v", ErrForbidden, err)
			}
			if _, err := s.applyIncomingEvent(ctx, &ev); err != nil {
				return err
			}
			if ev.Seq > latest {
				latest = ev.Seq
			}
		}
	}
	return nil
}

func (s *Service) applyStubSeq(ctx context.Context, communityID string, seq uint64) error {
	_, err := s.st.DB().ExecContext(ctx,
		`UPDATE communities SET latest_seq = CASE WHEN latest_seq < ? THEN ? ELSE latest_seq END
		 WHERE community_id = ? AND authority_host != '' AND authority_host != ?`,
		seq, seq, communityID, s.serverName,
	)
	return err
}

// ---- Replica application ----

func (s *Service) applyIncomingEvent(ctx context.Context, ev *event.Event) (bool, error) {
	if existing, err := s.st.GetEvent(ctx, ev.EventID); err == nil && existing != nil {
		return false, nil
	}
	if ev.Type == "community.authority_changed" {
		c, err := s.st.GetCommunity(ctx, ev.CommunityID)
		if err != nil {
			return false, mapStoreErr(err)
		}
		if err := s.verifyAuthorityChangedEvent(ctx, ev, s.communityHost(c)); err != nil {
			return false, err
		}
	}
	applied := false
	err := s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var authHost string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(authority_host,'') FROM communities WHERE community_id = ?`, ev.CommunityID).Scan(&authHost); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var existing string
		if err := tx.QueryRowContext(ctx, `SELECT event_id FROM events WHERE event_id = ?`, ev.EventID).Scan(&existing); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT event_id FROM events WHERE community_id = ? AND seq = ?`, ev.CommunityID, ev.Seq).Scan(&existing); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		originSigJSON, err := json.Marshal(ev.OriginSignature)
		if err != nil {
			return err
		}
		var actorSigJSON any
		if ev.ActorSignature != nil {
			b, err := json.Marshal(ev.ActorSignature)
			if err != nil {
				return err
			}
			actorSigJSON = string(b)
		}
		sigsJSON, err := json.Marshal(ev.Signatures)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO events (event_id, community_id, seq, type, actor, origin_server, origin_epoch, origin_seq, channel_id, created_at, payload_json, payload_sha256, origin_signature_json, actor_signature_json, signatures_json)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ev.EventID, ev.CommunityID, ev.Seq, ev.Type, ev.Actor, ev.OriginServer, ev.OriginEpoch, ev.OriginSeq,
			nullableStr(ev.ChannelID), ev.CreatedAt, string(ev.Payload), ev.PayloadSHA256, string(originSigJSON), actorSigJSON, string(sigsJSON),
		); err != nil {
			if strings.Contains(strings.ToUpper(err.Error()), "UNIQUE") {
				return nil
			}
			return err
		}
		if ev.Type == "community.deleted" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM communities WHERE community_id = ?`, ev.CommunityID); err != nil {
				return err
			}
			applied = true
			return nil
		}
		if err := s.applyReplicaStateTx(ctx, tx, ev); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE communities SET latest_seq = CASE WHEN latest_seq < ? THEN ? ELSE latest_seq END WHERE community_id = ?`,
			ev.Seq, ev.Seq, ev.CommunityID,
		); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if applied {
		s.publishEvent(ev.CommunityID, ev)
		if ev.Type == "community.authority_changed" {
			// Participant switch: pull any events already published on the new host.
			_ = s.syncRemoteCommunityEvents(ctx, ev.CommunityID)
		}
	}
	return applied, nil
}

type fieldSpec struct {
	column string
	conv   func(json.RawMessage) (any, error)
}

func rawStringValue(raw json.RawMessage) (any, error) {
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return v, nil
}

func rawNullableStringValue(raw json.RawMessage) (any, error) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	return rawStringValue(raw)
}

func rawIntValue(raw json.RawMessage) (any, error) {
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return v, nil
}

func rawBoolIntValue(raw json.RawMessage) (any, error) {
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return boolInt(v), nil
}

func rawJSONTextValue(raw json.RawMessage) (any, error) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	return string(raw), nil
}

func applyFieldChangesTx(ctx context.Context, tx *sql.Tx, table, idColumn, id string, changes map[string]json.RawMessage, specs map[string]fieldSpec) error {
	parts := []string{}
	args := []any{}
	for key, raw := range changes {
		spec, ok := specs[key]
		if !ok {
			continue
		}
		val, err := spec.conv(raw)
		if err != nil {
			return err
		}
		parts = append(parts, spec.column+" = ?")
		args = append(args, val)
	}
	if len(parts) == 0 {
		return nil
	}
	args = append(args, id)
	_, err := tx.ExecContext(ctx, `UPDATE `+table+` SET `+strings.Join(parts, ", ")+` WHERE `+idColumn+` = ?`, args...)
	return err
}

func (s *Service) applyReplicaStateTx(ctx context.Context, tx *sql.Tx, ev *event.Event) error {
	communityID := ev.CommunityID
	switch ev.Type {
	case "community.updated":
		var p struct {
			Changes map[string]json.RawMessage `json:"changes"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return nil
		}
		specs := map[string]fieldSpec{
			"name":        {"name", rawStringValue},
			"description": {"description", rawStringValue},
			"visibility":  {"visibility", rawStringValue},
			"join_policy": {"join_policy", rawStringValue},
			"owner":       {"owner_handle", rawStringValue},
			"icon":        {"icon_json", rawJSONTextValue},
		}
		return applyFieldChangesTx(ctx, tx, "communities", "community_id", communityID, p.Changes, specs)

	case "channel.created":
		var p struct {
			Channel federation.Channel `json:"channel"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return nil
		}
		ch := p.Channel
		allowed, _ := json.Marshal(nonNilStrings(ch.AllowedRoles))
		overrides := make([]store.ChannelOverride, 0, len(ch.Overrides))
		for _, o := range ch.Overrides {
			overrides = append(overrides, store.ChannelOverride{RoleID: o.RoleID, Allow: nonNilStrings(o.Allow), Deny: nonNilStrings(o.Deny)})
		}
		overridesJSON, _ := json.Marshal(overrides)
		_, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO channels (channel_id, community_id, name, topic, category, position, visibility, allowed_roles_json, overrides_json, slowmode_seconds, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ch.ChannelID, communityID, ch.Name, nullableStr(ch.Topic), nullableStr(ch.Category), ch.Position, ch.Visibility, string(allowed), string(overridesJSON), ch.SlowmodeSeconds, ev.CreatedAt,
		)
		return err

	case "channel.updated":
		if ev.ChannelID == nil {
			return nil
		}
		var p struct {
			Changes map[string]json.RawMessage `json:"changes"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return nil
		}
		specs := map[string]fieldSpec{
			"name":             {"name", rawStringValue},
			"topic":            {"topic", rawNullableStringValue},
			"category":         {"category", rawNullableStringValue},
			"position":         {"position", rawIntValue},
			"visibility":       {"visibility", rawStringValue},
			"allowed_roles":    {"allowed_roles_json", rawJSONTextValue},
			"overrides":        {"overrides_json", rawJSONTextValue},
			"slowmode_seconds": {"slowmode_seconds", rawIntValue},
		}
		return applyFieldChangesTx(ctx, tx, "channels", "channel_id", *ev.ChannelID, p.Changes, specs)

	case "channel.deleted":
		if ev.ChannelID == nil {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM channels WHERE channel_id = ?`, *ev.ChannelID)
		return err

	case "role.created":
		var p struct {
			Role federation.Role `json:"role"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return nil
		}
		r := p.Role
		perms, _ := json.Marshal(nonNilStrings(r.Permissions))
		_, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO roles (role_id, community_id, name, color, position, permissions_json, mentionable, is_everyone, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			r.RoleID, communityID, r.Name, nullableStr(r.Color), r.Position, string(perms), boolInt(r.Mentionable), ev.CreatedAt,
		)
		return err

	case "role.updated":
		var p struct {
			RoleID  string                     `json:"role_id"`
			Changes map[string]json.RawMessage `json:"changes"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.RoleID == "" {
			return nil
		}
		specs := map[string]fieldSpec{
			"name":        {"name", rawStringValue},
			"color":       {"color", rawNullableStringValue},
			"position":    {"position", rawIntValue},
			"permissions": {"permissions_json", rawJSONTextValue},
			"mentionable": {"mentionable", rawBoolIntValue},
		}
		return applyFieldChangesTx(ctx, tx, "roles", "role_id", p.RoleID, p.Changes, specs)

	case "role.deleted":
		var p struct {
			RoleID string `json:"role_id"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.RoleID == "" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE role_id = ?`, p.RoleID)
		return err

	case "member.joined":
		var p struct {
			User    string             `json:"user"`
			Profile federation.Profile `json:"profile"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.User == "" {
			return nil
		}
		var avatarJSON *string
		if len(p.Profile.Avatar) > 0 && strings.TrimSpace(string(p.Profile.Avatar)) != "null" {
			v := string(p.Profile.Avatar)
			avatarJSON = &v
		}
		_, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO members (community_id, user_handle, user_id, display_name, avatar_json, roles_json, joined_at, timed_out_until)
			 VALUES (?, ?, '', ?, ?, '[]', ?, NULL)`,
			communityID, p.User, p.Profile.DisplayName, nullableStr(avatarJSON), ev.CreatedAt,
		)
		return err

	case "member.left", "member.kicked":
		var p struct {
			User string `json:"user"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.User == "" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM members WHERE community_id = ? AND user_handle = ?`, communityID, p.User)
		return err

	case "member.banned":
		var p struct {
			User   string  `json:"user"`
			Reason *string `json:"reason"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.User == "" {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE community_id = ? AND user_handle = ?`, communityID, p.User); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO bans (community_id, user_handle, reason, created_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(community_id, user_handle) DO UPDATE SET reason = excluded.reason, created_at = excluded.created_at`,
			communityID, p.User, nullableStr(p.Reason), ev.CreatedAt,
		)
		return err

	case "member.unbanned":
		var p struct {
			User string `json:"user"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.User == "" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM bans WHERE community_id = ? AND user_handle = ?`, communityID, p.User)
		return err

	case "member.profile_updated":
		var p struct {
			User    string             `json:"user"`
			Profile federation.Profile `json:"profile"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.User == "" {
			return nil
		}
		var avatarJSON *string
		if len(p.Profile.Avatar) > 0 && strings.TrimSpace(string(p.Profile.Avatar)) != "null" {
			v := string(p.Profile.Avatar)
			avatarJSON = &v
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE members SET display_name = ?, avatar_json = ?, status_text = ?, status_emoji = ? WHERE community_id = ? AND user_handle = ?`,
			p.Profile.DisplayName, nullableStr(avatarJSON), p.Profile.StatusText, p.Profile.StatusEmoji, communityID, p.User,
		)
		return err

	case "community.authority_changed":
		var p struct {
			NewAuthority federation.Authority `json:"new_authority"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.NewAuthority.Host == "" {
			return nil
		}
		var localpart, oldAuthority string
		if err := tx.QueryRowContext(ctx, `SELECT localpart, COALESCE(authority_host,'') FROM communities WHERE community_id = ?`, communityID).Scan(&localpart, &oldAuthority); err != nil {
			return err
		}
		lp := localpart
		if idx := strings.LastIndex(lp, "@"); idx > 0 {
			lp = lp[:idx]
		}
		newFull := handle.Format(lp, p.NewAuthority.Host)
		migratedFrom := oldAuthority
		if migratedFrom == "" {
			migratedFrom = s.serverName
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE communities SET authority_host = ?, localpart = ?, migrated_from = CASE WHEN migrated_from = '' THEN ? ELSE migrated_from END, frozen = 0 WHERE community_id = ?`,
			p.NewAuthority.Host, newFull, migratedFrom, communityID,
		)
		return err

	case "member.roles_updated":
		var p struct {
			User  string   `json:"user"`
			Roles []string `json:"roles"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.User == "" {
			return nil
		}
		rolesJSON, _ := json.Marshal(nonNilStrings(p.Roles))
		_, err := tx.ExecContext(ctx, `UPDATE members SET roles_json = ? WHERE community_id = ? AND user_handle = ?`, string(rolesJSON), communityID, p.User)
		return err

	case "member.timed_out":
		var p struct {
			User  string  `json:"user"`
			Until *string `json:"until"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.User == "" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE members SET timed_out_until = ? WHERE community_id = ? AND user_handle = ?`, nullableStr(p.Until), communityID, p.User)
		return err

	case "message.created":
		atts := parseSubmittedAttachments(ev.Payload)
		if len(atts) > 0 {
			return registerReplicaAttachmentsTx(ctx, tx, communityID, ev.EventID, ev.Actor, ev.CreatedAt, atts)
		}
		return nil

	case "message.deleted":
		var p struct {
			TargetEventID string `json:"target_event_id"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil || p.TargetEventID == "" {
			return nil
		}
		if err := s.redactTargetTx(ctx, tx, communityID, p.TargetEventID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE attachments SET status = 'deleted' WHERE message_event_id = ?`, p.TargetEventID)
		return err
	}
	return nil
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// ---- Delivery worker ----

func (s *Service) ProcessDeliveriesOnce(ctx context.Context) error {
	now := nowStamp()
	rows, err := s.st.DB().QueryContext(ctx,
		`SELECT id, community_id, event_id, target_server, attempts FROM federation_deliveries WHERE next_attempt_at <= ? ORDER BY id LIMIT 20`, now)
	if err != nil {
		return err
	}
	type delivery struct {
		id        int64
		community string
		eventID   string
		target    string
		attempts  int
	}
	var due []delivery
	for rows.Next() {
		var d delivery
		if err := rows.Scan(&d.id, &d.community, &d.eventID, &d.target, &d.attempts); err != nil {
			rows.Close()
			return err
		}
		due = append(due, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, d := range due {
		ev, err := s.st.GetEvent(ctx, d.eventID)
		if err != nil {
			_, _ = s.st.DB().ExecContext(ctx, `DELETE FROM federation_deliveries WHERE id = ?`, d.id)
			continue
		}
		item, err := s.streamItemForTarget(ctx, ev, d.target)
		if err != nil {
			continue
		}
		req := federation.InboxRequest{
			DeliveryID:  ulid.New("dlv"),
			CommunityID: d.community,
			Events:      []json.RawMessage{item},
		}
		if err := s.fed.SendInbox(ctx, d.target, req); err == nil {
			_, _ = s.st.DB().ExecContext(ctx, `DELETE FROM federation_deliveries WHERE id = ?`, d.id)
			continue
		}
		attempts := d.attempts + 1
		shift := attempts
		if shift > 6 {
			shift = 6
		}
		backoff := time.Duration(1<<uint(shift)) * time.Second
		next := time.Now().UTC().Add(backoff).Format(timeLayout)
		_, _ = s.st.DB().ExecContext(ctx, `UPDATE federation_deliveries SET attempts = ?, next_attempt_at = ? WHERE id = ?`, attempts, next, d.id)
	}
	return nil
}

// RunFederationWorker processes the delivery outbox until ctx is cancelled.
func (s *Service) RunFederationWorker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	tick := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick++
			_ = s.ProcessDeliveriesOnce(ctx)
			_ = s.ProcessE2EEDeliveriesOnce(ctx)
			_ = s.ProcessOutboundWebhooksOnce(ctx)
			_ = s.ProcessScheduledMessagesOnce(ctx)
			if tick%60 == 0 && s.checkpointSyncMu.TryLock() {
				go func() {
					defer s.checkpointSyncMu.Unlock()
					syncCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
					defer cancel()
					_, _ = s.SyncCheckpointsOnce(syncCtx)
				}()
			}
		}
	}
}

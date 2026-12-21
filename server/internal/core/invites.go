package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

// ---- Invites ----

type CreateInviteInput struct {
	MaxUses   *int64  `json:"max_uses"`
	ExpiresAt *string `json:"expires_at"`
}

type InviteView struct {
	InviteID      string  `json:"invite_id"`
	Code          string  `json:"code"`
	CommunityID   string  `json:"community_id"`
	CreatorHandle string  `json:"creator_handle"`
	MaxUses       *int64  `json:"max_uses"`
	Uses          int64   `json:"uses"`
	ExpiresAt     *string `json:"expires_at"`
	Revoked       bool    `json:"revoked"`
	CreatedAt     string  `json:"created_at"`
	URL           string  `json:"url"`
}

func (s *Service) inviteView(inv *store.Invite) InviteView {
	scheme := "https"
	if federation.IsLocalDevServer(s.serverName) {
		scheme = "http"
	}
	return InviteView{
		InviteID: inv.InviteID, Code: inv.Code, CommunityID: inv.CommunityID,
		CreatorHandle: inv.CreatorHandle, MaxUses: inv.MaxUses, Uses: inv.Uses,
		ExpiresAt: inv.ExpiresAt, Revoked: inv.RevokedAt != nil, CreatedAt: inv.CreatedAt,
		URL: scheme + "://" + s.serverName + "/invite/" + inv.Code,
	}
}

func inviteViewFromFederation(inv *federation.InviteView) InviteView {
	return InviteView{
		InviteID: inv.InviteID, Code: inv.Code, CommunityID: inv.CommunityID,
		CreatorHandle: inv.CreatorHandle, MaxUses: inv.MaxUses, Uses: inv.Uses,
		ExpiresAt: inv.ExpiresAt, Revoked: inv.Revoked, CreatedAt: inv.CreatedAt, URL: inv.URL,
	}
}

func generateInviteCode() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func inviteUsable(inv *store.Invite, now time.Time) bool {
	if inv == nil || inv.RevokedAt != nil {
		return false
	}
	if inv.MaxUses != nil && inv.Uses >= *inv.MaxUses {
		return false
	}
	if inv.ExpiresAt != nil && *inv.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339Nano, *inv.ExpiresAt)
		if err != nil || !now.Before(t) {
			return false
		}
	}
	return true
}

func validateCreateInviteInput(in CreateInviteInput) (*int64, *string, error) {
	var maxUses *int64
	if in.MaxUses != nil {
		if *in.MaxUses < 1 {
			return nil, nil, fmt.Errorf("%w: max_uses must be at least 1", ErrInvalid)
		}
		v := *in.MaxUses
		maxUses = &v
	}
	var expiresAt *string
	if in.ExpiresAt != nil && strings.TrimSpace(*in.ExpiresAt) != "" {
		trimmed := strings.TrimSpace(*in.ExpiresAt)
		t, err := time.Parse(time.RFC3339Nano, trimmed)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: expires_at must be an RFC 3339 timestamp", ErrInvalid)
		}
		if !time.Now().Before(t) {
			return nil, nil, fmt.Errorf("%w: expires_at must be in the future", ErrInvalid)
		}
		v := trimmed
		expiresAt = &v
	}
	return maxUses, expiresAt, nil
}

func (s *Service) createInviteForHandle(ctx context.Context, actorHandle, communityID string, in CreateInviteInput) (*InviteView, error) {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return nil, err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return nil, err
	}
	if c.Frozen {
		return nil, ErrFrozen
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "create_invites") {
		return nil, fmt.Errorf("%w: missing permission create_invites", ErrForbidden)
	}
	maxUses, expiresAt, err := validateCreateInviteInput(in)
	if err != nil {
		return nil, err
	}
	now := nowStamp()
	inv := &store.Invite{
		CommunityID: communityID, CreatorHandle: actorHandle,
		MaxUses: maxUses, Uses: 0, ExpiresAt: expiresAt, CreatedAt: now,
	}
	for attempt := 0; attempt < 5; attempt++ {
		code, err := generateInviteCode()
		if err != nil {
			return nil, err
		}
		inv.InviteID = ulid.New("inv")
		inv.Code = code
		err = s.st.CreateInvite(ctx, inv)
		if err == nil {
			view := s.inviteView(inv)
			return &view, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return nil, err
		}
	}
	return nil, errors.New("core: failed to generate a unique invite code")
}

func (s *Service) CreateInvite(ctx context.Context, actor *store.User, communityID string, in CreateInviteInput) (*InviteView, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		inv, ferr := s.fed.CreateInvite(ctx, s.communityHost(c), communityID, federation.InviteCreateRequest{
			Actor: s.userHandle(actor), MaxUses: in.MaxUses, ExpiresAt: in.ExpiresAt,
		})
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		view := inviteViewFromFederation(inv)
		return &view, nil
	}
	return s.createInviteForHandle(ctx, s.userHandle(actor), communityID, in)
}

func (s *Service) listInvitesForHandle(ctx context.Context, actorHandle, communityID string) ([]InviteView, error) {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrForbidden
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "create_invites") && !hasPerm(perms, "manage_community") {
		return nil, ErrForbidden
	}
	list, err := s.st.ListInvites(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]InviteView, 0, len(list))
	for _, inv := range list {
		out = append(out, s.inviteView(inv))
	}
	return out, nil
}

func (s *Service) ListInvites(ctx context.Context, actor *store.User, communityID string) ([]InviteView, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		resp, ferr := s.fed.ListInvites(ctx, s.communityHost(c), communityID, s.userHandle(actor))
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		out := make([]InviteView, 0, len(resp.Invites))
		for i := range resp.Invites {
			out = append(out, inviteViewFromFederation(&resp.Invites[i]))
		}
		return out, nil
	}
	return s.listInvitesForHandle(ctx, s.userHandle(actor), communityID)
}

func (s *Service) revokeInviteForHandle(ctx context.Context, actorHandle, communityID, inviteID string) error {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return err
	}
	if c.Frozen {
		return ErrFrozen
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "create_invites") && !hasPerm(perms, "manage_community") {
		return ErrForbidden
	}
	return mapStoreErr(s.st.RevokeInvite(ctx, communityID, inviteID, nowStamp()))
}

func (s *Service) RevokeInvite(ctx context.Context, actor *store.User, communityID, inviteID string) error {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return mapFederationError(s.fed.RevokeInvite(ctx, s.communityHost(c), communityID, inviteID, s.userHandle(actor)))
	}
	return s.revokeInviteForHandle(ctx, s.userHandle(actor), communityID, inviteID)
}

// HostCreateInvite handles POST /federation/v1/communities/{id}/invites.
func (s *Service) HostCreateInvite(ctx context.Context, caller, communityID string, req federation.InviteCreateRequest) (*InviteView, error) {
	if serverPartOfHandle(req.Actor) != caller {
		return nil, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.createInviteForHandle(ctx, req.Actor, communityID, CreateInviteInput{MaxUses: req.MaxUses, ExpiresAt: req.ExpiresAt})
}

// HostListInvites handles GET /federation/v1/communities/{id}/invites?actor=.
func (s *Service) HostListInvites(ctx context.Context, caller, communityID, actorHandle string) ([]InviteView, error) {
	if serverPartOfHandle(actorHandle) != caller {
		return nil, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.listInvitesForHandle(ctx, actorHandle, communityID)
}

// HostRevokeInvite handles DELETE /federation/v1/communities/{id}/invites/{invite_id}?actor=.
func (s *Service) HostRevokeInvite(ctx context.Context, caller, communityID, inviteID, actorHandle string) error {
	if serverPartOfHandle(actorHandle) != caller {
		return fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.revokeInviteForHandle(ctx, actorHandle, communityID, inviteID)
}

func (s *Service) localUsableInvite(ctx context.Context, code string) (*store.Invite, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, ErrInviteInvalid
	}
	inv, err := s.st.GetInviteByCode(ctx, code)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrInviteInvalid
		}
		return nil, err
	}
	if !inviteUsable(inv, time.Now()) {
		return nil, ErrInviteInvalid
	}
	return inv, nil
}

// HostResolveInvite handles GET /federation/v1/invites/{code} on the host.
func (s *Service) HostResolveInvite(ctx context.Context, caller, code string) (*CommunityView, error) {
	inv, err := s.localUsableInvite(ctx, code)
	if err != nil {
		return nil, err
	}
	c, err := s.st.GetCommunity(ctx, inv.CommunityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrNotFound
	}
	view, _, err := s.GetCommunityView(ctx, inv.CommunityID, nil)
	if err != nil {
		return nil, err
	}
	return view, nil
}

type InviteResolveResult struct {
	Community   *CommunityView `json:"community"`
	InviteValid bool           `json:"invite_valid"`
}

func (s *Service) ResolveInvite(ctx context.Context, viewer *store.User, host, code string) (*InviteResolveResult, error) {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, ErrInviteInvalid
	}
	if host == s.serverName {
		inv, err := s.localUsableInvite(ctx, code)
		if err != nil {
			return nil, err
		}
		view, _, err := s.GetCommunityView(ctx, inv.CommunityID, viewer)
		if err != nil {
			return nil, err
		}
		return &InviteResolveResult{Community: view, InviteValid: true}, nil
	}
	if host == "" {
		return nil, fmt.Errorf("%w: host is required", ErrInvalid)
	}
	resp, err := s.fed.ResolveInvite(ctx, host, code)
	if err != nil {
		return nil, mapFederationError(err)
	}
	desc := resp.Community
	if !resp.InviteValid || desc.CommunityID == "" {
		return nil, ErrInviteInvalid
	}
	if err := s.upsertRemoteCommunityFromDescriptor(ctx, &desc); err != nil {
		return nil, err
	}
	view, membership, err := s.GetCommunityView(ctx, desc.CommunityID, viewer)
	if err != nil {
		return nil, err
	}
	if membership == nil {
		view.MemberCount = desc.MemberCount
		view.LatestSeq = desc.LatestSeq
	}
	return &InviteResolveResult{Community: view, InviteValid: true}, nil
}

// ---- Join flow (open / invite / approval) ----

type JoinOutcome struct {
	Status    string         `json:"status"`
	Community *CommunityView `json:"community,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
	Event     *event.Event   `json:"-"`
}

func (s *Service) JoinCommunity(ctx context.Context, user *store.User, communityID, inviteCode, message string) (*JoinOutcome, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return s.joinRemoteCommunity(ctx, user, c, inviteCode, message)
	}
	userHandle := s.userHandle(user)
	if _, err := s.st.GetMember(ctx, communityID, userHandle); err == nil {
		view, _, err := s.GetCommunityView(ctx, communityID, user)
		if err != nil {
			return nil, err
		}
		return &JoinOutcome{Status: "joined", Community: view}, nil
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

	switch c.JoinPolicy {
	case "open":
		return s.joinNow(ctx, user, c, "", "open")

	case "invite":
		inviteCode = strings.TrimSpace(inviteCode)
		if inviteCode == "" {
			return nil, ErrInviteRequired
		}
		inv, err := s.st.GetInviteByCode(ctx, inviteCode)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ErrInviteInvalid
			}
			return nil, err
		}
		if inv.CommunityID != communityID || !inviteUsable(inv, time.Now()) {
			return nil, ErrInviteInvalid
		}
		return s.joinNow(ctx, user, c, inv.InviteID, "invite")

	case "approval":
		if jr, err := s.st.FindPendingJoinRequest(ctx, communityID, userHandle); err == nil {
			return &JoinOutcome{Status: "pending", RequestID: jr.RequestID}, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		msg := strings.TrimSpace(message)
		if utf8.RuneCountInString(msg) > 500 {
			return nil, fmt.Errorf("%w: message must be at most 500 characters", ErrInvalid)
		}
		var msgPtr *string
		if msg != "" {
			msgPtr = &msg
		}
		requestID := ulid.New("req")
		now := nowStamp()
		if _, err := s.st.DB().ExecContext(ctx,
			`INSERT INTO join_requests (request_id, community_id, user_handle, user_id, display_name, avatar_json, message, status, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
			requestID, communityID, userHandle, user.UserID, user.DisplayName,
			nullableStr(user.AvatarJSON), nullableStr(msgPtr), now,
		); err != nil {
			return nil, err
		}
		return &JoinOutcome{Status: "pending", RequestID: requestID}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported join policy", ErrForbidden)
	}
}

func (s *Service) joinNow(ctx context.Context, user *store.User, c *store.Community, inviteID, via string) (*JoinOutcome, error) {
	userHandle := s.userHandle(user)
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
			c.CommunityID, userHandle, user.UserID, user.DisplayName, nullableStr(user.AvatarJSON), now,
		); err != nil {
			return mapStoreErr(err)
		}
		payload := struct {
			User    string      `json:"user"`
			Profile ProfileView `json:"profile"`
			Via     string      `json:"via"`
		}{userHandle, ProfileView{DisplayName: user.DisplayName, Avatar: decodeAvatar(user.AvatarJSON)}, via}
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, c.CommunityID, "member.joined", userHandle, nil, payload, now)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	view, _, err := s.GetCommunityView(ctx, c.CommunityID, user)
	if err != nil {
		return nil, err
	}
	return &JoinOutcome{Status: "joined", Community: view, Event: ev}, nil
}

// ---- Join requests ----

type JoinRequestUserView struct {
	Handle  string      `json:"handle"`
	Profile ProfileView `json:"profile"`
}

type JoinRequestView struct {
	RequestID   string              `json:"request_id"`
	CommunityID string              `json:"community_id"`
	User        JoinRequestUserView `json:"user"`
	Message     *string             `json:"message"`
	Status      string              `json:"status"`
	CreatedAt   string              `json:"created_at"`
	Community   *CommunityView      `json:"community,omitempty"`
}

func joinRequestView(jr *store.JoinRequest) JoinRequestView {
	return JoinRequestView{
		RequestID: jr.RequestID, CommunityID: jr.CommunityID,
		User: JoinRequestUserView{
			Handle:  jr.UserHandle,
			Profile: ProfileView{DisplayName: jr.DisplayName, Avatar: decodeAvatar(jr.AvatarJSON)},
		},
		Message: jr.Message, Status: jr.Status, CreatedAt: jr.CreatedAt,
	}
}

func (s *Service) ListJoinRequests(ctx context.Context, actor *store.User, communityID string) ([]JoinRequestView, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_join_requests") && !hasPerm(perms, "moderate_members") {
		return nil, ErrForbidden
	}
	list, err := s.st.ListPendingJoinRequests(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]JoinRequestView, 0, len(list))
	for _, jr := range list {
		out = append(out, joinRequestView(jr))
	}
	return out, nil
}

func (s *Service) ApproveJoinRequest(ctx context.Context, actor *store.User, communityID, requestID string) (*event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_join_requests") && !hasPerm(perms, "moderate_members") {
		return nil, ErrForbidden
	}
	jr, err := s.st.GetJoinRequest(ctx, requestID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if jr.CommunityID != communityID {
		return nil, ErrNotFound
	}
	if jr.Status != "pending" {
		return nil, fmt.Errorf("%w: join request is not pending", ErrConflict)
	}
	if _, err := s.st.GetMember(ctx, communityID, jr.UserHandle); err == nil {
		return nil, fmt.Errorf("%w: user is already a member", ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE join_requests SET status = 'approved', resolved_at = ?, resolved_by = ? WHERE request_id = ? AND status = 'pending'`,
			now, s.userHandle(actor), requestID,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%w: join request is no longer pending", ErrConflict)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO members (community_id, user_handle, user_id, display_name, avatar_json, roles_json, joined_at, timed_out_until)
			 VALUES (?, ?, ?, ?, ?, '[]', ?, NULL)`,
			communityID, jr.UserHandle, jr.UserID, jr.DisplayName, nullableStr(jr.AvatarJSON), now,
		); err != nil {
			return mapStoreErr(err)
		}
		payload := struct {
			User    string      `json:"user"`
			Profile ProfileView `json:"profile"`
			Via     string      `json:"via"`
		}{jr.UserHandle, ProfileView{DisplayName: jr.DisplayName, Avatar: decodeAvatar(jr.AvatarJSON)}, "approval"}
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, communityID, "member.joined", s.userHandle(actor), nil, payload, now)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

func (s *Service) DenyJoinRequest(ctx context.Context, actor *store.User, communityID, requestID string, reason *string) error {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return err
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_join_requests") && !hasPerm(perms, "moderate_members") {
		return ErrForbidden
	}
	jr, err := s.st.GetJoinRequest(ctx, requestID)
	if err != nil {
		return mapStoreErr(err)
	}
	if jr.CommunityID != communityID {
		return ErrNotFound
	}
	if jr.Status != "pending" {
		return fmt.Errorf("%w: join request is not pending", ErrConflict)
	}
	res, err := s.st.DB().ExecContext(ctx,
		`UPDATE join_requests SET status = 'denied', resolved_at = ?, resolved_by = ? WHERE request_id = ? AND status = 'pending'`,
		nowStamp(), s.userHandle(actor), requestID,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: join request is no longer pending", ErrConflict)
	}
	return nil
}

func (s *Service) GetJoinRequestStatus(ctx context.Context, user *store.User, requestID string) (*JoinRequestView, error) {
	jr, err := s.st.GetJoinRequest(ctx, requestID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if jr.UserHandle != s.userHandle(user) {
		return nil, ErrNotFound
	}
	if gr, gerr := s.st.GetCommunity(ctx, jr.CommunityID); gerr == nil && s.isRemoteCommunity(gr) {
		host := s.communityHost(gr)
		if jr.Status == "pending" {
			if resp, ferr := s.fed.GetJoinRequestStatus(ctx, host, jr.CommunityID, requestID); ferr == nil {
				switch resp.Status {
				case "joined":
					if resp.Community != nil {
						_ = s.upsertRemoteCommunityFromDescriptor(ctx, resp.Community)
					}
					_ = s.syncRemoteCommunityEvents(ctx, jr.CommunityID)
					_ = s.fetchAndUpsertRemoteMembers(ctx, jr.CommunityID)
					_, _ = s.st.DB().ExecContext(ctx, `UPDATE join_requests SET status = 'approved', resolved_at = ? WHERE request_id = ?`, nowStamp(), requestID)
					jr.Status = "approved"
				case "denied":
					_, _ = s.st.DB().ExecContext(ctx, `UPDATE join_requests SET status = 'denied', resolved_at = ? WHERE request_id = ?`, nowStamp(), requestID)
					jr.Status = "denied"
				}
			}
		}
	}
	view := joinRequestView(jr)
	if jr.Status == "approved" {
		if cv, _, err := s.GetCommunityView(ctx, jr.CommunityID, user); err == nil {
			view.Community = cv
		}
	}
	return &view, nil
}

package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
)

var (
	channelIDPattern = regexp.MustCompile(`^chn_[0-9A-HJKMNP-TV-Z]{26}$`)
	roleIDPattern    = regexp.MustCompile(`^rol_[0-9A-HJKMNP-TV-Z]{26}$`)
	roleNameColorRe  = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

func (s *Service) hostCommitAdminEvent(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest, extra func(tx *sql.Tx, ev *event.Event) error) (*event.Event, error) {
	var ev *event.Event
	err := s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendSubmittedEventTx(ctx, tx, c.CommunityID, req.Type, req.Actor, req.ChannelID, req.CreatedAt, req.Payload, req.PayloadSHA256, caller, req.OriginEpoch, req.OriginSeq, req.OriginSignature, req.ActorSignature)
		if aerr != nil {
			return aerr
		}
		if aerr := s.applyReplicaStateTx(ctx, tx, ev); aerr != nil {
			return aerr
		}
		if extra != nil {
			return extra(tx, ev)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) hostValidateChannelCreated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_channels") {
		return nil, ErrForbidden
	}
	var p struct {
		Channel federation.Channel `json:"channel"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		return nil, fmt.Errorf("%w: malformed channel payload", ErrInvalid)
	}
	ch := p.Channel
	if !channelIDPattern.MatchString(ch.ChannelID) || req.ChannelID == nil || *req.ChannelID != ch.ChannelID {
		return nil, fmt.Errorf("%w: invalid channel_id", ErrInvalid)
	}
	name := strings.TrimSpace(ch.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return nil, fmt.Errorf("%w: channel name must be 1-64 characters", ErrInvalid)
	}
	if ch.Position < 0 {
		return nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
	}
	if err := validateSlowmodeSeconds(ch.SlowmodeSeconds); err != nil {
		return nil, err
	}
	if err := validateChannelConfig(roles, ch.Visibility, nonNilStrings(ch.AllowedRoles), convertFederationOverrides(ch.Overrides)); err != nil {
		return nil, err
	}
	if _, gerr := s.st.GetChannel(ctx, ch.ChannelID); gerr == nil {
		return nil, fmt.Errorf("%w: channel_id already exists", ErrConflict)
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return nil, gerr
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func convertFederationOverrides(in []federation.ChannelOverride) []store.ChannelOverride {
	out := make([]store.ChannelOverride, 0, len(in))
	for _, o := range in {
		out = append(out, store.ChannelOverride{RoleID: o.RoleID, Allow: nonNilStrings(o.Allow), Deny: nonNilStrings(o.Deny)})
	}
	return out
}

func (s *Service) hostValidateChannelUpdated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	if req.ChannelID == nil {
		return nil, fmt.Errorf("%w: channel_id is required", ErrInvalid)
	}
	ch, err := s.st.GetChannel(ctx, *req.ChannelID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if ch.CommunityID != c.CommunityID {
		return nil, ErrNotFound
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_channels") {
		return nil, ErrForbidden
	}
	var p struct {
		Changes map[string]json.RawMessage `json:"changes"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || len(p.Changes) == 0 {
		return nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	roleSet := map[string]bool{}
	for _, r := range roles {
		roleSet[r.RoleID] = true
	}
	for key, raw := range p.Changes {
		switch key {
		case "name":
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, fmt.Errorf("%w: invalid name", ErrInvalid)
			}
			if n := utf8.RuneCountInString(strings.TrimSpace(v)); n < 1 || n > 64 {
				return nil, fmt.Errorf("%w: channel name must be 1-64 characters", ErrInvalid)
			}
		case "topic", "category":
			if string(raw) != "null" {
				var v string
				if err := json.Unmarshal(raw, &v); err != nil {
					return nil, fmt.Errorf("%w: invalid %s", ErrInvalid, key)
				}
			}
		case "position":
			var v int
			if err := json.Unmarshal(raw, &v); err != nil || v < 0 {
				return nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
			}
		case "visibility":
			var v string
			if err := json.Unmarshal(raw, &v); err != nil || (v != "public" && v != "restricted") {
				return nil, fmt.Errorf("%w: visibility must be public or restricted", ErrInvalid)
			}
		case "allowed_roles":
			var ids []string
			if err := json.Unmarshal(raw, &ids); err != nil {
				return nil, fmt.Errorf("%w: invalid allowed_roles", ErrInvalid)
			}
			for _, rid := range ids {
				if !roleSet[rid] {
					return nil, fmt.Errorf("%w: unknown role in allowed_roles", ErrInvalid)
				}
			}
		case "overrides":
			var ovs []federation.ChannelOverride
			if err := json.Unmarshal(raw, &ovs); err != nil {
				return nil, fmt.Errorf("%w: invalid overrides", ErrInvalid)
			}
			for _, o := range ovs {
				if !roleSet[o.RoleID] {
					return nil, fmt.Errorf("%w: unknown role in overrides", ErrInvalid)
				}
				for _, perm := range append(append([]string{}, o.Allow...), o.Deny...) {
					if !channelScopedPermissions[perm] {
						return nil, fmt.Errorf("%w: permission %q is not allowed in channel overrides", ErrInvalid, perm)
					}
				}
			}
		case "slowmode_seconds":
			var v int
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, fmt.Errorf("%w: invalid slowmode_seconds", ErrInvalid)
			}
			if err := validateSlowmodeSeconds(v); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("%w: unknown channel change %q", ErrInvalid, key)
		}
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func (s *Service) hostValidateChannelDeleted(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	if req.ChannelID == nil {
		return nil, fmt.Errorf("%w: channel_id is required", ErrInvalid)
	}
	ch, err := s.st.GetChannel(ctx, *req.ChannelID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if ch.CommunityID != c.CommunityID {
		return nil, ErrNotFound
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_channels") {
		return nil, ErrForbidden
	}
	channels, err := s.st.ListChannels(ctx, c.CommunityID)
	if err != nil {
		return nil, err
	}
	if len(channels) <= 1 {
		return nil, fmt.Errorf("%w: cannot delete the last channel", ErrConflict)
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func (s *Service) hostValidateRoleCreated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	actorPerms := communityPermissions(c, m, roles)
	if !hasPerm(actorPerms, "manage_roles") {
		return nil, ErrForbidden
	}
	var p struct {
		Role federation.Role `json:"role"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		return nil, fmt.Errorf("%w: malformed role payload", ErrInvalid)
	}
	r := p.Role
	if !roleIDPattern.MatchString(r.RoleID) {
		return nil, fmt.Errorf("%w: invalid role_id", ErrInvalid)
	}
	name := strings.TrimSpace(r.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return nil, fmt.Errorf("%w: role name must be 1-64 characters", ErrInvalid)
	}
	if r.Color != nil && *r.Color != "" && !roleNameColorRe.MatchString(*r.Color) {
		return nil, fmt.Errorf("%w: color must be #RRGGBB", ErrInvalid)
	}
	if r.Position < 0 {
		return nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
	}
	perms, err := validatePermissionsList(nonNilStrings(r.Permissions))
	if err != nil {
		return nil, err
	}
	owner := isOwner(c, m)
	actorRank := memberRank(m, roles)
	if !owner {
		if r.Position >= actorRank {
			return nil, fmt.Errorf("%w: role position must be below your highest role", ErrForbidden)
		}
		if !subsetOf(permissionSet(perms), actorPerms) {
			return nil, fmt.Errorf("%w: cannot grant permissions you do not hold", ErrForbidden)
		}
	}
	if _, gerr := s.st.GetRole(ctx, r.RoleID); gerr == nil {
		return nil, fmt.Errorf("%w: role_id already exists", ErrConflict)
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return nil, gerr
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func (s *Service) hostValidateRoleUpdated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		RoleID  string                     `json:"role_id"`
		Changes map[string]json.RawMessage `json:"changes"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.RoleID == "" || len(p.Changes) == 0 {
		return nil, fmt.Errorf("%w: malformed role.updated payload", ErrInvalid)
	}
	role, err := s.st.GetRole(ctx, p.RoleID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if role.CommunityID != c.CommunityID {
		return nil, ErrNotFound
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	actorPerms := communityPermissions(c, m, roles)
	if !hasPerm(actorPerms, "manage_roles") {
		return nil, ErrForbidden
	}
	owner := isOwner(c, m)
	actorRank := memberRank(m, roles)
	if role.IsEveryone && !owner {
		return nil, fmt.Errorf("%w: only the owner can modify @everyone", ErrForbidden)
	}
	if !owner && role.Position >= actorRank {
		return nil, fmt.Errorf("%w: cannot modify a role at or above your rank", ErrForbidden)
	}
	updated := *role
	for key, raw := range p.Changes {
		switch key {
		case "name":
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, fmt.Errorf("%w: invalid role name", ErrInvalid)
			}
			v = strings.TrimSpace(v)
			if n := utf8.RuneCountInString(v); n < 1 || n > 64 {
				return nil, fmt.Errorf("%w: role name must be 1-64 characters", ErrInvalid)
			}
			updated.Name = v
		case "color":
			if string(raw) == "null" {
				updated.Color = nil
			} else {
				var v string
				if err := json.Unmarshal(raw, &v); err != nil {
					return nil, fmt.Errorf("%w: invalid color", ErrInvalid)
				}
				if v != "" && !roleNameColorRe.MatchString(v) {
					return nil, fmt.Errorf("%w: color must be #RRGGBB", ErrInvalid)
				}
				if v == "" {
					updated.Color = nil
				} else {
					vv := v
					updated.Color = &vv
				}
			}
		case "position":
			var v int
			if err := json.Unmarshal(raw, &v); err != nil || v < 0 {
				return nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
			}
			if role.IsEveryone && v != 0 {
				return nil, fmt.Errorf("%w: @everyone position is fixed at 0", ErrInvalid)
			}
			if !owner && v >= actorRank {
				return nil, fmt.Errorf("%w: role position must be below your highest role", ErrForbidden)
			}
			updated.Position = v
		case "permissions":
			var list []string
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, fmt.Errorf("%w: invalid permissions", ErrInvalid)
			}
			perms, err := validatePermissionsList(list)
			if err != nil {
				return nil, err
			}
			if !owner && !subsetOf(permissionSet(perms), actorPerms) {
				return nil, fmt.Errorf("%w: cannot grant permissions you do not hold", ErrForbidden)
			}
			updated.Permissions = perms
		case "mentionable":
			var v bool
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, fmt.Errorf("%w: invalid mentionable", ErrInvalid)
			}
			updated.Mentionable = v
		default:
			return nil, fmt.Errorf("%w: unknown role change %q", ErrInvalid, key)
		}
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func (s *Service) hostValidateRoleDeleted(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		RoleID string `json:"role_id"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.RoleID == "" {
		return nil, fmt.Errorf("%w: malformed role.deleted payload", ErrInvalid)
	}
	role, err := s.st.GetRole(ctx, p.RoleID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if role.CommunityID != c.CommunityID {
		return nil, ErrNotFound
	}
	if role.IsEveryone {
		return nil, fmt.Errorf("%w: @everyone cannot be deleted", ErrForbidden)
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_roles") {
		return nil, ErrForbidden
	}
	if !isOwner(c, m) && role.Position >= memberRank(m, roles) {
		return nil, fmt.Errorf("%w: cannot delete a role at or above your rank", ErrForbidden)
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, func(tx *sql.Tx, ev *event.Event) error {
		return cleanupRoleRefsTx(ctx, tx, c.CommunityID, role.RoleID)
	})
}

func cleanupRoleRefsTx(ctx context.Context, tx *sql.Tx, communityID, roleID string) error {
	mrows, err := tx.QueryContext(ctx, `SELECT user_handle, roles_json FROM members WHERE community_id = ?`, communityID)
	if err != nil {
		return err
	}
	type mupd struct{ handle, roles string }
	var mups []mupd
	for mrows.Next() {
		var h, rj string
		if err := mrows.Scan(&h, &rj); err != nil {
			mrows.Close()
			return err
		}
		var ids []string
		_ = json.Unmarshal([]byte(rj), &ids)
		if containsString(ids, roleID) {
			ids = removeString(ids, roleID)
			b, _ := json.Marshal(nonNilStrings(ids))
			mups = append(mups, mupd{h, string(b)})
		}
	}
	if err := mrows.Err(); err != nil {
		mrows.Close()
		return err
	}
	mrows.Close()
	for _, mu := range mups {
		if _, err := tx.ExecContext(ctx, `UPDATE members SET roles_json = ? WHERE community_id = ? AND user_handle = ?`, mu.roles, communityID, mu.handle); err != nil {
			return err
		}
	}
	crows, err := tx.QueryContext(ctx, `SELECT channel_id, allowed_roles_json, overrides_json FROM channels WHERE community_id = ?`, communityID)
	if err != nil {
		return err
	}
	type cupd struct{ id, allowed, overrides string }
	var cups []cupd
	for crows.Next() {
		var id, aj, oj string
		if err := crows.Scan(&id, &aj, &oj); err != nil {
			crows.Close()
			return err
		}
		var allowed []string
		_ = json.Unmarshal([]byte(aj), &allowed)
		var overrides []store.ChannelOverride
		_ = json.Unmarshal([]byte(oj), &overrides)
		changed := false
		if containsString(allowed, roleID) {
			allowed = removeString(allowed, roleID)
			changed = true
		}
		filtered := make([]store.ChannelOverride, 0, len(overrides))
		for _, o := range overrides {
			if o.RoleID == roleID {
				changed = true
				continue
			}
			filtered = append(filtered, o)
		}
		if changed {
			ab, _ := json.Marshal(nonNilStrings(allowed))
			ob, _ := json.Marshal(filtered)
			cups = append(cups, cupd{id, string(ab), string(ob)})
		}
	}
	if err := crows.Err(); err != nil {
		crows.Close()
		return err
	}
	crows.Close()
	for _, cu := range cups {
		if _, err := tx.ExecContext(ctx, `UPDATE channels SET allowed_roles_json = ?, overrides_json = ? WHERE channel_id = ?`, cu.allowed, cu.overrides, cu.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) hostValidateMemberRolesUpdated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		User  string   `json:"user"`
		Roles []string `json:"roles"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.User == "" || p.Roles == nil {
		return nil, fmt.Errorf("%w: malformed member.roles_updated payload", ErrInvalid)
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	actorPerms := communityPermissions(c, m, roles)
	if !hasPerm(actorPerms, "manage_roles") {
		return nil, ErrForbidden
	}
	if p.User == c.OwnerHandle {
		return nil, fmt.Errorf("%w: the owner cannot be modified", ErrForbidden)
	}
	target, err := s.st.GetMember(ctx, c.CommunityID, p.User)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	owner := isOwner(c, m)
	actorRank := memberRank(m, roles)
	if !owner && memberRank(target, roles) >= actorRank {
		return nil, fmt.Errorf("%w: cannot modify a member at or above your rank", ErrForbidden)
	}
	roleByID := map[string]*store.Role{}
	for _, r := range roles {
		roleByID[r.RoleID] = r
	}
	seen := map[string]bool{}
	for _, rid := range p.Roles {
		r, ok := roleByID[rid]
		if !ok || r.IsEveryone {
			return nil, fmt.Errorf("%w: unknown or invalid role", ErrInvalid)
		}
		if !owner {
			if r.Position >= actorRank {
				return nil, fmt.Errorf("%w: cannot assign a role at or above your rank", ErrForbidden)
			}
			if !subsetOf(permissionSet(r.Permissions), actorPerms) {
				return nil, fmt.Errorf("%w: cannot assign a role with permissions you do not hold", ErrForbidden)
			}
		}
		if seen[rid] {
			return nil, fmt.Errorf("%w: duplicate role", ErrInvalid)
		}
		seen[rid] = true
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func (s *Service) hostValidateKick(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		User   string  `json:"user"`
		Reason *string `json:"reason"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.User == "" {
		return nil, fmt.Errorf("%w: malformed member.kicked payload", ErrInvalid)
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "moderate_members") {
		return nil, ErrForbidden
	}
	if p.User == c.OwnerHandle || p.User == m.UserHandle {
		return nil, fmt.Errorf("%w: cannot kick this member", ErrForbidden)
	}
	target, err := s.st.GetMember(ctx, c.CommunityID, p.User)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if !isOwner(c, m) && memberRank(target, roles) >= memberRank(m, roles) {
		return nil, fmt.Errorf("%w: cannot moderate a member at or above your rank", ErrForbidden)
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func (s *Service) hostValidateBan(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		User   string  `json:"user"`
		Reason *string `json:"reason"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.User == "" {
		return nil, fmt.Errorf("%w: malformed member.banned payload", ErrInvalid)
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "moderate_members") {
		return nil, ErrForbidden
	}
	if p.User == c.OwnerHandle || p.User == m.UserHandle {
		return nil, fmt.Errorf("%w: cannot ban this member", ErrForbidden)
	}
	if target, gerr := s.st.GetMember(ctx, c.CommunityID, p.User); gerr == nil {
		if !isOwner(c, m) && memberRank(target, roles) >= memberRank(m, roles) {
			return nil, fmt.Errorf("%w: cannot moderate a member at or above your rank", ErrForbidden)
		}
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return nil, gerr
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, func(tx *sql.Tx, ev *event.Event) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO bans (community_id, user_handle, reason, created_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(community_id, user_handle) DO UPDATE SET reason = excluded.reason, created_at = excluded.created_at`,
			c.CommunityID, p.User, nullableStr(p.Reason), req.CreatedAt,
		)
		return err
	})
}

func (s *Service) hostValidateUnban(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		User string `json:"user"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.User == "" {
		return nil, fmt.Errorf("%w: malformed member.unbanned payload", ErrInvalid)
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "moderate_members") {
		return nil, ErrForbidden
	}
	banned, err := s.st.IsBanned(ctx, c.CommunityID, p.User)
	if err != nil {
		return nil, err
	}
	if !banned {
		return nil, ErrNotFound
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, func(tx *sql.Tx, ev *event.Event) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM bans WHERE community_id = ? AND user_handle = ?`, c.CommunityID, p.User)
		return err
	})
}

func (s *Service) hostValidateTimeout(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	var p struct {
		User   string  `json:"user"`
		Until  *string `json:"until"`
		Reason *string `json:"reason"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.User == "" {
		return nil, fmt.Errorf("%w: malformed member.timed_out payload", ErrInvalid)
	}
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "moderate_members") {
		return nil, ErrForbidden
	}
	if p.User == c.OwnerHandle || p.User == m.UserHandle {
		return nil, fmt.Errorf("%w: cannot time out this member", ErrForbidden)
	}
	target, err := s.st.GetMember(ctx, c.CommunityID, p.User)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if !isOwner(c, m) && memberRank(target, roles) >= memberRank(m, roles) {
		return nil, fmt.Errorf("%w: cannot moderate a member at or above your rank", ErrForbidden)
	}
	if p.Until != nil {
		if _, perr := time.Parse(time.RFC3339Nano, *p.Until); perr != nil {
			return nil, fmt.Errorf("%w: until must be an RFC 3339 timestamp or null", ErrInvalid)
		}
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

func (s *Service) hostValidateCommunityUpdated(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	_, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, c.CommunityID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return nil, ErrForbidden
	}
	var p struct {
		Changes map[string]json.RawMessage `json:"changes"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || len(p.Changes) == 0 {
		return nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	for key, raw := range p.Changes {
		switch key {
		case "name":
			var v string
			if err := json.Unmarshal(raw, &v); err != nil || func() bool { n := utf8.RuneCountInString(strings.TrimSpace(v)); return n < 1 || n > 100 }() {
				return nil, fmt.Errorf("%w: name must be 1-100 characters", ErrInvalid)
			}
		case "description":
			var v string
			if err := json.Unmarshal(raw, &v); err != nil || utf8.RuneCountInString(v) > 1000 {
				return nil, fmt.Errorf("%w: description must be at most 1000 characters", ErrInvalid)
			}
		case "visibility":
			var v string
			if err := json.Unmarshal(raw, &v); err != nil || (v != "public" && v != "unlisted") {
				return nil, fmt.Errorf("%w: visibility must be public or unlisted", ErrInvalid)
			}
		case "join_policy":
			var v string
			if err := json.Unmarshal(raw, &v); err != nil || (v != "open" && v != "invite" && v != "approval") {
				return nil, fmt.Errorf("%w: invalid join_policy", ErrInvalid)
			}
		case "icon":
			if string(raw) == "null" {
				continue
			}
			var ref MediaRef
			if err := json.Unmarshal(raw, &ref); err != nil || !attachmentIDRe.MatchString(ref.AttachmentID) {
				return nil, fmt.Errorf("%w: invalid icon", ErrInvalid)
			}
			a, gerr := s.st.GetAttachment(ctx, ref.AttachmentID)
			if gerr != nil {
				return nil, fmt.Errorf("%w: icon attachment not found", ErrInvalid)
			}
			if a.UploaderHandle != req.Actor {
				return nil, fmt.Errorf("%w: icon attachment belongs to another user", ErrForbidden)
			}
			if a.Status != "uploaded" || !allowedImage[a.ContentType] || a.SizeBytes > maxAvatarBytes ||
				a.ContentType != ref.ContentType || a.SizeBytes != ref.SizeBytes || a.SHA256 != ref.SHA256 {
				return nil, fmt.Errorf("%w: invalid icon attachment", ErrInvalid)
			}
			if _, serr := os.Stat(s.blobPath(ref.AttachmentID)); serr != nil {
				return nil, ErrNotFound
			}
		default:
			return nil, fmt.Errorf("%w: change %q is not allowed remotely", ErrForbidden, key)
		}
	}
	return s.hostCommitAdminEvent(ctx, c, caller, req, nil)
}

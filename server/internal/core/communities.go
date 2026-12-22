package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (s *Service) normalizeMemberHandle(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("%w: handle is required", ErrInvalid)
	}
	var lp, srv string
	if l, r, ok := handle.Split(raw); ok {
		lp, srv = l, r
	} else {
		lp, srv = raw, s.serverName
	}
	lp = handle.NormalizeLocalpart(lp)
	if srv != s.serverName {
		return "", "", ErrNotFound
	}
	if err := handle.ValidateUserLocalpart(lp); err != nil && lp != "system" {
		return "", "", ErrNotFound
	}
	if lp == "system" {
		return "", "", ErrNotFound
	}
	return handle.Format(lp, srv), lp, nil
}

func slugify(name string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 32 {
		out = strings.Trim(out[:32], "-")
	}
	return out
}

func fallbackLocalpart() string {
	u := strings.ToLower(ulid.NewULID())
	return "community-" + u[len(u)-6:]
}

// ---- Community views / descriptors ----

func (s *Service) GetCommunityView(ctx context.Context, communityID string, viewer *store.User) (*CommunityView, *MemberView, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, nil, mapStoreErr(err)
	}
	roles, err := s.st.ListRoles(ctx, communityID)
	if err != nil {
		return nil, nil, err
	}
	channels, err := s.st.ListChannels(ctx, communityID)
	if err != nil {
		return nil, nil, err
	}
	memberCount, err := s.st.CountMembers(ctx, communityID)
	if err != nil {
		return nil, nil, err
	}
	var member *store.Member
	if viewer != nil {
		m, err := s.st.GetMember(ctx, communityID, s.userHandle(viewer))
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, nil, err
		}
		if err == nil {
			member = m
		}
	}

	roleViews := make([]RoleView, 0, len(roles))
	everyoneID := ""
	for _, r := range roles {
		if r.IsEveryone {
			everyoneID = r.RoleID
		}
		roleViews = append(roleViews, roleView(r))
	}
	channelViews := make([]ChannelView, 0, len(channels))
	for _, ch := range channels {
		if member == nil && ch.Visibility != "public" {
			continue
		}
		channelViews = append(channelViews, channelView(ch))
	}
	permissionList := make([]string, 0)
	if member != nil {
		perms := communityPermissions(c, member, roles)
		for _, p := range allPermissions {
			if perms[p] {
				permissionList = append(permissionList, p)
			}
		}
	}
	var migratedFrom *string
	if c.MigratedFrom != "" {
		v := c.MigratedFrom
		migratedFrom = &v
	}
	view := &CommunityView{
		CommunityID:     c.CommunityID,
		Handle:          s.communityHandle(c),
		Name:            c.Name,
		Description:     c.Description,
		Icon:            decodeAvatar(c.IconJSON),
		Visibility:      c.Visibility,
		JoinPolicy:      c.JoinPolicy,
		Owner:           c.OwnerHandle,
		Authority:       s.communityAuthority(c),
		LatestSeq:       c.LatestSeq,
		HistoryFloorSeq: c.HistoryFloorSeq,
		MemberCount:     memberCount,
		EveryoneRoleID:  everyoneID,
		Channels:        channelViews,
		Roles:           roleViews,
		Permissions:     permissionList,
		MigratedFrom:    migratedFrom,
		CreatedAt:       c.CreatedAt,
	}
	if member != nil {
		mv := s.memberView(member)
		return view, &mv, nil
	}
	return view, nil, nil
}

func (s *Service) summaryForCommunity(ctx context.Context, c *store.Community) (CommunitySummary, error) {
	count, err := s.st.CountMembers(ctx, c.CommunityID)
	if err != nil {
		return CommunitySummary{}, err
	}
	return CommunitySummary{
		CommunityID:      c.CommunityID,
		Handle:           s.communityHandle(c),
		Name:             c.Name,
		Description:      c.Description,
		JoinPolicy:       c.JoinPolicy,
		Icon:             decodeAvatar(c.IconJSON),
		Authority:        s.communityAuthority(c),
		MemberCount:      count,
		LatestSeq:        c.LatestSeq,
		LocalLastApplied: c.LatestSeq,
		IsRemote:         s.isRemoteCommunity(c),
	}, nil
}

// ListUserCommunities returns communities the user is a member of.
func (s *Service) ListUserCommunities(ctx context.Context, user *store.User) ([]CommunitySummary, error) {
	list, err := s.st.ListCommunitiesByMember(ctx, s.userHandle(user))
	if err != nil {
		return nil, err
	}
	out := make([]CommunitySummary, 0, len(list))
	for _, c := range list {
		sum, err := s.summaryForCommunity(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, nil
}

// DiscoverCommunities lists public communities hosted on this server.
func (s *Service) DiscoverCommunities(ctx context.Context, query string, limit int) ([]CommunitySummary, error) {
	list, err := s.st.ListPublicCommunities(ctx, strings.TrimSpace(query), limit)
	if err != nil {
		return nil, err
	}
	out := make([]CommunitySummary, 0, len(list))
	for _, c := range list {
		sum, err := s.summaryForCommunity(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, nil
}

// AdminCommunityView is the server-admin listing shape for a hosted community.
type AdminCommunityView struct {
	CommunityID string `json:"community_id"`
	Handle      string `json:"handle"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
	JoinPolicy  string `json:"join_policy"`
	Owner       string `json:"owner"`
	MemberCount int    `json:"member_count"`
	CreatedAt   string `json:"created_at"`
}

// AdminListCommunities lists all communities hosted on this server for its administrator.
func (s *Service) AdminListCommunities(ctx context.Context, actor *store.User, query string, limit int) ([]AdminCommunityView, int, error) {
	if actor == nil || !actor.IsAdmin {
		return nil, 0, ErrForbidden
	}
	list, total, err := s.st.ListHostedCommunitiesForAdmin(ctx, s.serverName, query, limit)
	if err != nil {
		return nil, 0, err
	}
	out := make([]AdminCommunityView, 0, len(list))
	for _, c := range list {
		count, err := s.st.CountMembers(ctx, c.CommunityID)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, AdminCommunityView{
			CommunityID: c.CommunityID,
			Handle:      s.communityHandle(c),
			Name:        c.Name,
			Description: c.Description,
			Visibility:  c.Visibility,
			JoinPolicy:  c.JoinPolicy,
			Owner:       c.OwnerHandle,
			MemberCount: count,
			CreatedAt:   c.CreatedAt,
		})
	}
	return out, total, nil
}

// ---- Community lifecycle ----

type CreateCommunityInput struct {
	Name        string `json:"name"`
	Localpart   string `json:"localpart"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
	JoinPolicy  string `json:"join_policy"`
}

func (s *Service) CreateCommunity(ctx context.Context, user *store.User, in CreateCommunityInput) (*CommunityView, *event.Event, error) {
	name := strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
		return nil, nil, fmt.Errorf("%w: name must be 1-100 characters", ErrInvalid)
	}
	if utf8.RuneCountInString(in.Description) > 1000 {
		return nil, nil, fmt.Errorf("%w: description must be at most 1000 characters", ErrInvalid)
	}
	visibility := in.Visibility
	if visibility == "" {
		visibility = "public"
	}
	if visibility != "public" && visibility != "unlisted" {
		return nil, nil, fmt.Errorf("%w: visibility must be public or unlisted", ErrInvalid)
	}
	joinPolicy := in.JoinPolicy
	if joinPolicy == "" {
		joinPolicy = "invite"
	}
	if joinPolicy != "open" && joinPolicy != "invite" && joinPolicy != "approval" {
		return nil, nil, fmt.Errorf("%w: invalid join_policy", ErrInvalid)
	}

	localpart := strings.ToLower(strings.TrimSpace(in.Localpart))
	if localpart == "" {
		if slug := slugify(name); slug != "" && handle.ValidateCommunityLocalpart(slug) == nil {
			localpart = slug
		} else {
			localpart = fallbackLocalpart()
		}
	}
	if err := handle.ValidateCommunityLocalpart(localpart); err != nil {
		return nil, nil, fmt.Errorf("%w: invalid or reserved community localpart", ErrInvalid)
	}
	if _, err := s.st.GetCommunityByLocalpart(ctx, localpart); err == nil {
		return nil, nil, fmt.Errorf("%w: community handle already exists", ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, nil, err
	}

	now := nowStamp()
	ownerHandle := s.userHandle(user)
	communityID := ulid.New("com")
	everyoneRoleID := ulid.New("rol")
	channelID := ulid.New("chn")
	everyonePerms, _ := json.Marshal(defaultEveryonePermissions)

	var evCommunity, evChannel *event.Event
	err := s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO communities (community_id, localpart, authority_host, name, description, visibility, join_policy, owner_handle, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			communityID, localpart, s.serverName, name, in.Description, visibility, joinPolicy, ownerHandle, now,
		); err != nil {
			return mapStoreErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO roles (role_id, community_id, name, color, position, permissions_json, mentionable, is_everyone, created_at)
			 VALUES (?, ?, ?, NULL, 0, ?, 0, 1, ?)`,
			everyoneRoleID, communityID, "@everyone", string(everyonePerms), now,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO members (community_id, user_handle, user_id, display_name, avatar_json, roles_json, joined_at, timed_out_until)
			 VALUES (?, ?, ?, ?, ?, '[]', ?, NULL)`,
			communityID, ownerHandle, user.UserID, user.DisplayName, nullableStr(user.AvatarJSON), now,
		); err != nil {
			return err
		}

		var err error
		evCommunity, err = s.appendEventTx(ctx, tx, communityID, "community.created", ownerHandle, nil, struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Visibility  string `json:"visibility"`
			JoinPolicy  string `json:"join_policy"`
		}{name, in.Description, visibility, joinPolicy}, now)
		if err != nil {
			return err
		}

		general := &store.Channel{
			ChannelID: channelID, CommunityID: communityID, Name: "general", Position: 0,
			Visibility: "public", AllowedRoles: []string{}, Overrides: []store.ChannelOverride{}, CreatedAt: now,
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO channels (channel_id, community_id, name, topic, category, position, visibility, allowed_roles_json, overrides_json, created_at)
			 VALUES (?, ?, ?, NULL, NULL, 0, 'public', '[]', '[]', ?)`,
			channelID, communityID, "general", now,
		); err != nil {
			return err
		}
		evChannel, err = s.appendEventTx(ctx, tx, communityID, "channel.created", ownerHandle, &channelID,
			map[string]any{"channel": channelView(general)}, now)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	s.publishEvents(communityID, []*event.Event{evCommunity, evChannel})

	view, _, err := s.GetCommunityView(ctx, communityID, user)
	if err != nil {
		return nil, nil, err
	}
	return view, evCommunity, nil
}

func (s *Service) LeaveCommunity(ctx context.Context, user *store.User, communityID string) error {
	c, m, _, err := s.loadCommunityMemberRoles(ctx, communityID, user)
	if err != nil {
		return err
	}
	userHandle := s.userHandle(user)
	if m.UserHandle == c.OwnerHandle {
		return ErrOwnerCannotLeave
	}
	if s.isRemoteCommunity(c) {
		return s.leaveRemoteCommunity(ctx, user, c)
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "member.left", userHandle, nil, map[string]any{"user": userHandle}, now)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM members WHERE community_id = ? AND user_handle = ?`, communityID, userHandle)
		return err
	})
	if err != nil {
		return err
	}
	s.publishEvent(communityID, ev)
	return nil
}

func (s *Service) ListMembersView(ctx context.Context, communityID string, viewer *store.User) ([]MemberView, error) {
	if _, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, viewer); err != nil {
		return nil, err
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

// ---- Channels ----

type CreateChannelInput struct {
	Name            string                  `json:"name"`
	Topic           *string                 `json:"topic"`
	Category        *string                 `json:"category"`
	Visibility      string                  `json:"visibility"`
	AllowedRoles    []string                `json:"allowed_roles"`
	Overrides       []store.ChannelOverride `json:"overrides"`
	Position        *int                    `json:"position"`
	SlowmodeSeconds *int                    `json:"slowmode_seconds"`
}

type UpdateChannelInput struct {
	Name            *string                  `json:"name"`
	Topic           *string                  `json:"topic"`
	Category        *string                  `json:"category"`
	Visibility      *string                  `json:"visibility"`
	AllowedRoles    *[]string                `json:"allowed_roles"`
	Overrides       *[]store.ChannelOverride `json:"overrides"`
	Position        *int                     `json:"position"`
	SlowmodeSeconds *int                     `json:"slowmode_seconds"`
}

const maxSlowmodeSeconds = 21600

func validateSlowmodeSeconds(v int) error {
	if v < 0 || v > maxSlowmodeSeconds {
		return fmt.Errorf("%w: slowmode_seconds must be between 0 and %d", ErrInvalid, maxSlowmodeSeconds)
	}
	return nil
}

func validateChannelConfig(roles []*store.Role, visibility string, allowedRoles []string, overrides []store.ChannelOverride) error {
	if visibility != "public" && visibility != "restricted" {
		return fmt.Errorf("%w: visibility must be public or restricted", ErrInvalid)
	}
	roleSet := map[string]bool{}
	for _, r := range roles {
		roleSet[r.RoleID] = true
	}
	for _, rid := range allowedRoles {
		if !roleSet[rid] {
			return fmt.Errorf("%w: unknown role in allowed_roles", ErrInvalid)
		}
	}
	for _, o := range overrides {
		if !roleSet[o.RoleID] {
			return fmt.Errorf("%w: unknown role in overrides", ErrInvalid)
		}
		for _, p := range append(append([]string{}, o.Allow...), o.Deny...) {
			if !channelScopedPermissions[p] {
				return fmt.Errorf("%w: permission %q is not allowed in channel overrides", ErrInvalid, p)
			}
		}
	}
	return nil
}

func (s *Service) CreateChannel(ctx context.Context, actor *store.User, communityID string, in CreateChannelInput) (*ChannelView, *event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteCreateChannel(ctx, actor, c, in)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_channels") {
		return nil, nil, ErrForbidden
	}
	name := strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return nil, nil, fmt.Errorf("%w: channel name must be 1-64 characters", ErrInvalid)
	}
	visibility := in.Visibility
	if visibility == "" {
		visibility = "public"
	}
	allowed := in.AllowedRoles
	if allowed == nil {
		allowed = []string{}
	}
	overrides := in.Overrides
	if overrides == nil {
		overrides = []store.ChannelOverride{}
	}
	if err := validateChannelConfig(roles, visibility, allowed, overrides); err != nil {
		return nil, nil, err
	}
	position := 0
	existing, err := s.st.ListChannels(ctx, communityID)
	if err != nil {
		return nil, nil, err
	}
	position = len(existing)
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
		ChannelID: channelID, CommunityID: communityID, Name: name, Topic: in.Topic, Category: in.Category,
		Position: position, Visibility: visibility, AllowedRoles: allowed, Overrides: overrides,
		SlowmodeSeconds: slowmode, CreatedAt: now,
	}
	allowedJSON, _ := json.Marshal(allowed)
	overridesJSON, _ := json.Marshal(overrides)
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO channels (channel_id, community_id, name, topic, category, position, visibility, allowed_roles_json, overrides_json, slowmode_seconds, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ch.ChannelID, ch.CommunityID, ch.Name, nullableStr(ch.Topic), nullableStr(ch.Category), ch.Position, ch.Visibility, string(allowedJSON), string(overridesJSON), ch.SlowmodeSeconds, now,
		); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "channel.created", s.userHandle(actor), &channelID,
			map[string]any{"channel": channelView(ch)}, now)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	s.publishEvent(communityID, ev)
	view := channelView(ch)
	return &view, ev, nil
}

func (s *Service) UpdateChannel(ctx context.Context, actor *store.User, channelID string, in UpdateChannelInput) (*ChannelView, *event.Event, error) {
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, channelID)
	if err != nil {
		return nil, nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteUpdateChannel(ctx, actor, c, ch, in)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_channels") {
		return nil, nil, ErrForbidden
	}
	updated := *ch
	changes := map[string]any{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
			return nil, nil, fmt.Errorf("%w: channel name must be 1-64 characters", ErrInvalid)
		}
		updated.Name = name
		changes["name"] = name
	}
	if in.Topic != nil {
		v := *in.Topic
		updated.Topic = &v
		changes["topic"] = v
	}
	if in.Category != nil {
		v := *in.Category
		updated.Category = &v
		changes["category"] = v
	}
	if in.Visibility != nil {
		updated.Visibility = *in.Visibility
		changes["visibility"] = *in.Visibility
	}
	if in.AllowedRoles != nil {
		allowed := *in.AllowedRoles
		if allowed == nil {
			allowed = []string{}
		}
		updated.AllowedRoles = allowed
		changes["allowed_roles"] = allowed
	}
	if in.Overrides != nil {
		overrides := *in.Overrides
		if overrides == nil {
			overrides = []store.ChannelOverride{}
		}
		updated.Overrides = overrides
		changes["overrides"] = overrides
	}
	if in.Position != nil {
		if *in.Position < 0 {
			return nil, nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
		}
		updated.Position = *in.Position
		changes["position"] = *in.Position
	}
	if in.SlowmodeSeconds != nil {
		if err := validateSlowmodeSeconds(*in.SlowmodeSeconds); err != nil {
			return nil, nil, err
		}
		updated.SlowmodeSeconds = *in.SlowmodeSeconds
		changes["slowmode_seconds"] = *in.SlowmodeSeconds
	}
	if len(changes) == 0 {
		return nil, nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	if err := validateChannelConfig(roles, updated.Visibility, updated.AllowedRoles, updated.Overrides); err != nil {
		return nil, nil, err
	}
	allowedJSON, _ := json.Marshal(updated.AllowedRoles)
	overridesJSON, _ := json.Marshal(updated.Overrides)
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE channels SET name = ?, topic = ?, category = ?, position = ?, visibility = ?, allowed_roles_json = ?, overrides_json = ?, slowmode_seconds = ? WHERE channel_id = ?`,
			updated.Name, nullableStr(updated.Topic), nullableStr(updated.Category), updated.Position, updated.Visibility, string(allowedJSON), string(overridesJSON), updated.SlowmodeSeconds, channelID,
		); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, ch.CommunityID, "channel.updated", s.userHandle(actor), &channelID,
			map[string]any{"changes": changes}, now)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	s.publishEvent(ch.CommunityID, ev)
	view := channelView(&updated)
	return &view, ev, nil
}

func (s *Service) DeleteChannel(ctx context.Context, actor *store.User, channelID string) (*event.Event, error) {
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, channelID)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteDeleteChannel(ctx, actor, c, ch)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_channels") {
		return nil, ErrForbidden
	}
	channels, err := s.st.ListChannels(ctx, ch.CommunityID)
	if err != nil {
		return nil, err
	}
	if len(channels) <= 1 {
		return nil, fmt.Errorf("%w: cannot delete the last channel", ErrConflict)
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		ev, err = s.appendEventTx(ctx, tx, ch.CommunityID, "channel.deleted", s.userHandle(actor), &channelID, map[string]any{}, now)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM channels WHERE channel_id = ?`, channelID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(ch.CommunityID, ev)
	return ev, nil
}

// ---- Roles ----

type RoleInput struct {
	Name        *string   `json:"name"`
	Color       *string   `json:"color"`
	Position    *int      `json:"position"`
	Permissions *[]string `json:"permissions"`
	Mentionable *bool     `json:"mentionable"`
}

func validatePermissionsList(perms []string) ([]string, error) {
	out := make([]string, 0, len(perms))
	seen := map[string]bool{}
	for _, p := range perms {
		if !knownPermissions[p] {
			return nil, fmt.Errorf("%w: unknown permission %q", ErrInvalid, p)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Service) ListRolesView(ctx context.Context, viewer *store.User, communityID string) ([]RoleView, error) {
	if _, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, viewer); err != nil {
		return nil, err
	}
	roles, err := s.st.ListRoles(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]RoleView, 0, len(roles))
	for _, r := range roles {
		out = append(out, roleView(r))
	}
	return out, nil
}

func (s *Service) CreateRole(ctx context.Context, actor *store.User, communityID string, in RoleInput) (*RoleView, *event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteCreateRole(ctx, actor, c, in)
	}
	actorPerms := communityPermissions(c, m, roles)
	if !hasPerm(actorPerms, "manage_roles") {
		return nil, nil, ErrForbidden
	}
	owner := isOwner(c, m)
	actorRank := memberRank(m, roles)

	if in.Name == nil {
		return nil, nil, fmt.Errorf("%w: role name is required", ErrInvalid)
	}
	name := strings.TrimSpace(*in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return nil, nil, fmt.Errorf("%w: role name must be 1-64 characters", ErrInvalid)
	}
	var color *string
	if in.Color != nil && *in.Color != "" {
		if !colorRe.MatchString(*in.Color) {
			return nil, nil, fmt.Errorf("%w: color must be #RRGGBB", ErrInvalid)
		}
		v := *in.Color
		color = &v
	}
	perms := []string{}
	if in.Permissions != nil {
		perms, err = validatePermissionsList(*in.Permissions)
		if err != nil {
			return nil, nil, err
		}
	}
	if !owner {
		if !subsetOf(permissionSet(perms), actorPerms) {
			return nil, nil, fmt.Errorf("%w: cannot grant permissions you do not hold", ErrForbidden)
		}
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
	if !owner && position >= actorRank {
		return nil, nil, fmt.Errorf("%w: role position must be below your highest role", ErrForbidden)
	}
	mentionable := true
	if in.Mentionable != nil {
		mentionable = *in.Mentionable
	}
	now := nowStamp()
	roleID := ulid.New("rol")
	role := &store.Role{
		RoleID: roleID, CommunityID: communityID, Name: name, Color: color, Position: position,
		Permissions: perms, Mentionable: mentionable, IsEveryone: false, CreatedAt: now,
	}
	permsJSON, _ := json.Marshal(perms)
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO roles (role_id, community_id, name, color, position, permissions_json, mentionable, is_everyone, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			role.RoleID, communityID, role.Name, nullableStr(role.Color), role.Position, string(permsJSON), boolInt(role.Mentionable), now,
		); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "role.created", s.userHandle(actor), nil,
			map[string]any{"role": roleView(role)}, now)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	s.publishEvent(communityID, ev)
	view := roleView(role)
	return &view, ev, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Service) UpdateRole(ctx context.Context, actor *store.User, roleID string, in RoleInput) (*RoleView, *event.Event, error) {
	role, err := s.st.GetRole(ctx, roleID)
	if err != nil {
		return nil, nil, mapStoreErr(err)
	}
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, role.CommunityID, actor)
	if err != nil {
		return nil, nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteUpdateRole(ctx, actor, c, role, in)
	}
	actorPerms := communityPermissions(c, m, roles)
	if !hasPerm(actorPerms, "manage_roles") {
		return nil, nil, ErrForbidden
	}
	owner := isOwner(c, m)
	actorRank := memberRank(m, roles)
	if role.IsEveryone && !owner {
		return nil, nil, fmt.Errorf("%w: only the owner can modify @everyone", ErrForbidden)
	}
	if !owner && role.Position >= actorRank {
		return nil, nil, fmt.Errorf("%w: cannot modify a role at or above your rank", ErrForbidden)
	}
	updated := *role
	changes := map[string]any{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
			return nil, nil, fmt.Errorf("%w: role name must be 1-64 characters", ErrInvalid)
		}
		updated.Name = name
		changes["name"] = name
	}
	if in.Color != nil {
		if *in.Color == "" {
			updated.Color = nil
			changes["color"] = nil
		} else {
			if !colorRe.MatchString(*in.Color) {
				return nil, nil, fmt.Errorf("%w: color must be #RRGGBB", ErrInvalid)
			}
			v := *in.Color
			updated.Color = &v
			changes["color"] = v
		}
	}
	if in.Position != nil {
		if *in.Position < 0 {
			return nil, nil, fmt.Errorf("%w: position must be >= 0", ErrInvalid)
		}
		if role.IsEveryone && *in.Position != 0 {
			return nil, nil, fmt.Errorf("%w: @everyone position is fixed at 0", ErrInvalid)
		}
		if !owner && *in.Position >= actorRank {
			return nil, nil, fmt.Errorf("%w: role position must be below your highest role", ErrForbidden)
		}
		updated.Position = *in.Position
		changes["position"] = *in.Position
	}
	if in.Permissions != nil {
		perms, err := validatePermissionsList(*in.Permissions)
		if err != nil {
			return nil, nil, err
		}
		if !owner && !subsetOf(permissionSet(perms), actorPerms) {
			return nil, nil, fmt.Errorf("%w: cannot grant permissions you do not hold", ErrForbidden)
		}
		updated.Permissions = perms
		changes["permissions"] = perms
	}
	if in.Mentionable != nil {
		updated.Mentionable = *in.Mentionable
		changes["mentionable"] = *in.Mentionable
	}
	if len(changes) == 0 {
		return nil, nil, fmt.Errorf("%w: no changes supplied", ErrInvalid)
	}
	permsJSON, _ := json.Marshal(updated.Permissions)
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE roles SET name = ?, color = ?, position = ?, permissions_json = ?, mentionable = ? WHERE role_id = ?`,
			updated.Name, nullableStr(updated.Color), updated.Position, string(permsJSON), boolInt(updated.Mentionable), roleID,
		); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, role.CommunityID, "role.updated", s.userHandle(actor), nil,
			map[string]any{"role_id": roleID, "changes": changes}, now)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	s.publishEvent(role.CommunityID, ev)
	view := roleView(&updated)
	return &view, ev, nil
}

func removeString(list []string, target string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != target {
			out = append(out, v)
		}
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func (s *Service) DeleteRole(ctx context.Context, actor *store.User, roleID string) (*event.Event, error) {
	role, err := s.st.GetRole(ctx, roleID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if role.IsEveryone {
		return nil, fmt.Errorf("%w: @everyone cannot be deleted", ErrForbidden)
	}
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, role.CommunityID, actor)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteDeleteRole(ctx, actor, c, role)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "manage_roles") {
		return nil, ErrForbidden
	}
	if !isOwner(c, m) && role.Position >= memberRank(m, roles) {
		return nil, fmt.Errorf("%w: cannot delete a role at or above your rank", ErrForbidden)
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE role_id = ?`, roleID); err != nil {
			return err
		}
		// Remove from members.
		mrows, err := tx.QueryContext(ctx, `SELECT user_handle, roles_json FROM members WHERE community_id = ?`, role.CommunityID)
		if err != nil {
			return err
		}
		type mupd struct {
			handle string
			roles  string
		}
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
				b, _ := json.Marshal(ids)
				mups = append(mups, mupd{h, string(b)})
			}
		}
		mrows.Close()
		for _, mu := range mups {
			if _, err := tx.ExecContext(ctx, `UPDATE members SET roles_json = ? WHERE community_id = ? AND user_handle = ?`, mu.roles, role.CommunityID, mu.handle); err != nil {
				return err
			}
		}
		// Remove from channels.
		crows, err := tx.QueryContext(ctx, `SELECT channel_id, allowed_roles_json, overrides_json FROM channels WHERE community_id = ?`, role.CommunityID)
		if err != nil {
			return err
		}
		type cupd struct {
			id, allowed, overrides string
		}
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
				ab, _ := json.Marshal(allowed)
				ob, _ := json.Marshal(filtered)
				cups = append(cups, cupd{id, string(ab), string(ob)})
			}
		}
		crows.Close()
		for _, cu := range cups {
			if _, err := tx.ExecContext(ctx, `UPDATE channels SET allowed_roles_json = ?, overrides_json = ? WHERE channel_id = ?`, cu.allowed, cu.overrides, cu.id); err != nil {
				return err
			}
		}
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, role.CommunityID, "role.deleted", s.userHandle(actor), nil,
			map[string]any{"role_id": roleID}, now)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(role.CommunityID, ev)
	return ev, nil
}

// ---- Member moderation ----

func (s *Service) UpdateMemberRoles(ctx context.Context, actor *store.User, communityID, targetRaw string, roleIDs []string) (*event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteUpdateMemberRoles(ctx, actor, c, targetRaw, roleIDs)
	}
	actorPerms := communityPermissions(c, m, roles)
	if !hasPerm(actorPerms, "manage_roles") {
		return nil, ErrForbidden
	}
	targetHandle, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	if targetHandle == c.OwnerHandle {
		return nil, fmt.Errorf("%w: the owner cannot be modified", ErrForbidden)
	}
	target, err := s.st.GetMember(ctx, communityID, targetHandle)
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
	clean := make([]string, 0, len(roleIDs))
	for _, rid := range roleIDs {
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
		if !seen[rid] {
			seen[rid] = true
			clean = append(clean, rid)
		}
	}
	rolesJSON, _ := json.Marshal(clean)
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE members SET roles_json = ? WHERE community_id = ? AND user_handle = ?`, string(rolesJSON), communityID, targetHandle); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "member.roles_updated", s.userHandle(actor), nil,
			map[string]any{"user": targetHandle, "roles": clean}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

func (s *Service) KickMember(ctx context.Context, actor *store.User, communityID, targetRaw string, reason *string) (*event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteKickMember(ctx, actor, c, targetRaw, reason)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "moderate_members") {
		return nil, ErrForbidden
	}
	targetHandle, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	if targetHandle == c.OwnerHandle || targetHandle == m.UserHandle {
		return nil, fmt.Errorf("%w: cannot kick this member", ErrForbidden)
	}
	target, err := s.st.GetMember(ctx, communityID, targetHandle)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if !isOwner(c, m) && memberRank(target, roles) >= memberRank(m, roles) {
		return nil, fmt.Errorf("%w: cannot moderate a member at or above your rank", ErrForbidden)
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE community_id = ? AND user_handle = ?`, communityID, targetHandle); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "member.kicked", s.userHandle(actor), nil,
			map[string]any{"user": targetHandle, "reason": nullableStr(reason)}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

func (s *Service) BanMember(ctx context.Context, actor *store.User, communityID, targetRaw string, reason *string) (*event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteBanMember(ctx, actor, c, targetRaw, reason)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "moderate_members") {
		return nil, ErrForbidden
	}
	targetHandle, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	if targetHandle == c.OwnerHandle || targetHandle == m.UserHandle {
		return nil, fmt.Errorf("%w: cannot ban this member", ErrForbidden)
	}
	if target, err := s.st.GetMember(ctx, communityID, targetHandle); err == nil {
		if !isOwner(c, m) && memberRank(target, roles) >= memberRank(m, roles) {
			return nil, fmt.Errorf("%w: cannot moderate a member at or above your rank", ErrForbidden)
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE community_id = ? AND user_handle = ?`, communityID, targetHandle); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO bans (community_id, user_handle, reason, created_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(community_id, user_handle) DO UPDATE SET reason = excluded.reason, created_at = excluded.created_at`,
			communityID, targetHandle, nullableStr(reason), now,
		); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "member.banned", s.userHandle(actor), nil,
			map[string]any{"user": targetHandle, "reason": nullableStr(reason)}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

type BanView struct {
	User      string  `json:"user"`
	Reason    *string `json:"reason"`
	CreatedAt string  `json:"created_at"`
}

func (s *Service) ListBans(ctx context.Context, actor *store.User, communityID string) ([]BanView, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "moderate_members") {
		return nil, ErrForbidden
	}
	bans, err := s.st.ListBans(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]BanView, 0, len(bans))
	for _, b := range bans {
		out = append(out, BanView{User: b.UserHandle, Reason: b.Reason, CreatedAt: b.CreatedAt})
	}
	return out, nil
}

func (s *Service) UnbanMember(ctx context.Context, actor *store.User, communityID, targetRaw string) (*event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteUnbanMember(ctx, actor, c, targetRaw)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "moderate_members") {
		return nil, ErrForbidden
	}
	targetHandle, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	banned, err := s.st.IsBanned(ctx, communityID, targetHandle)
	if err != nil {
		return nil, err
	}
	if !banned {
		return nil, ErrNotFound
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM bans WHERE community_id = ? AND user_handle = ?`, communityID, targetHandle); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "member.unbanned", s.userHandle(actor), nil,
			map[string]any{"user": targetHandle}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

func (s *Service) TimeoutMember(ctx context.Context, actor *store.User, communityID, targetRaw string, until *string, reason *string) (*event.Event, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.remoteTimeoutMember(ctx, actor, c, targetRaw, until, reason)
	}
	perms := communityPermissions(c, m, roles)
	if !hasPerm(perms, "moderate_members") {
		return nil, ErrForbidden
	}
	targetHandle, err := normalizeAnyMemberHandle(targetRaw)
	if err != nil {
		return nil, err
	}
	if targetHandle == c.OwnerHandle || targetHandle == m.UserHandle {
		return nil, fmt.Errorf("%w: cannot time out this member", ErrForbidden)
	}
	target, err := s.st.GetMember(ctx, communityID, targetHandle)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if !isOwner(c, m) && memberRank(target, roles) >= memberRank(m, roles) {
		return nil, fmt.Errorf("%w: cannot moderate a member at or above your rank", ErrForbidden)
	}
	if until != nil {
		if _, err := time.Parse(time.RFC3339Nano, *until); err != nil {
			return nil, fmt.Errorf("%w: until must be an RFC 3339 timestamp or null", ErrInvalid)
		}
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE members SET timed_out_until = ? WHERE community_id = ? AND user_handle = ?`, nullableStr(until), communityID, targetHandle); err != nil {
			return err
		}
		var err error
		ev, err = s.appendEventTx(ctx, tx, communityID, "member.timed_out", s.userHandle(actor), nil,
			map[string]any{"user": targetHandle, "until": nullableStr(until), "reason": nullableStr(reason)}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

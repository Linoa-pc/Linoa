package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func (s *Store) ensureOriginState() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM origin_state WHERE id = 1`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO origin_state (id, epoch, next_seq) VALUES (1, ?, 1)`, ulid.New("ep"))
	return err
}

// WithTx runs fn inside a database transaction.
func (s *Store) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func marshalStrings(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func unmarshalStrings(s string) []string {
	var v []string
	if s != "" {
		_ = json.Unmarshal([]byte(s), &v)
	}
	if v == nil {
		v = []string{}
	}
	return v
}

const communityColumns = `community_id, localpart, authority_host, name, description, icon_json, visibility, join_policy, owner_handle, history_floor_seq, latest_seq, created_at, migrated_from, frozen`

func scanCommunity(r rowScanner) (*Community, error) {
	var c Community
	var icon sql.NullString
	var frozen int
	if err := r.Scan(&c.CommunityID, &c.Localpart, &c.AuthorityHost, &c.Name, &c.Description, &icon, &c.Visibility, &c.JoinPolicy, &c.OwnerHandle, &c.HistoryFloorSeq, &c.LatestSeq, &c.CreatedAt, &c.MigratedFrom, &frozen); err != nil {
		return nil, err
	}
	c.IconJSON = nullStr(icon)
	c.Frozen = frozen != 0
	return &c, nil
}

// ListAllCommunities returns every community known to this server (hosted or replicated).
func (s *Store) ListAllCommunities(ctx context.Context) ([]*Community, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+communityColumns+` FROM communities ORDER BY created_at, community_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Community
	for rows.Next() {
		c, err := scanCommunity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetCommunity(ctx context.Context, communityID string) (*Community, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+communityColumns+` FROM communities WHERE community_id = ?`, communityID)
	c, err := scanCommunity(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return c, nil
}

func (s *Store) GetCommunityByLocalpart(ctx context.Context, localpart string) (*Community, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+communityColumns+` FROM communities WHERE localpart = ?`, localpart)
	c, err := scanCommunity(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return c, nil
}

func (s *Store) ListCommunitiesByMember(ctx context.Context, userHandle string) ([]*Community, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.`+`community_id, c.localpart, c.authority_host, c.name, c.description, c.icon_json, c.visibility, c.join_policy, c.owner_handle, c.history_floor_seq, c.latest_seq, c.created_at, c.migrated_from, c.frozen
		 FROM communities c JOIN members m ON m.community_id = c.community_id
		 WHERE m.user_handle = ? ORDER BY c.created_at, c.community_id`, userHandle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Community
	for rows.Next() {
		c, err := scanCommunity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ListPublicCommunities(ctx context.Context, query string, limit int) ([]*Community, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if query == "" {
		rows, err = s.db.QueryContext(ctx, `SELECT `+communityColumns+` FROM communities WHERE visibility = 'public' ORDER BY created_at DESC, community_id LIMIT ?`, limit)
	} else {
		q := "%" + query + "%"
		rows, err = s.db.QueryContext(ctx, `SELECT `+communityColumns+` FROM communities WHERE visibility = 'public' AND (name LIKE ? OR localpart LIKE ?) ORDER BY created_at DESC, community_id LIMIT ?`, q, q, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Community
	for rows.Next() {
		c, err := scanCommunity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CountMembers(ctx context.Context, communityID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM members WHERE community_id = ?`, communityID).Scan(&n)
	return n, err
}

// Roles

const roleColumns = `role_id, community_id, name, color, position, permissions_json, mentionable, is_everyone, created_at`

func scanRole(r rowScanner) (*Role, error) {
	var role Role
	var color sql.NullString
	var perms string
	var mentionable, isEveryone int
	if err := r.Scan(&role.RoleID, &role.CommunityID, &role.Name, &color, &role.Position, &perms, &mentionable, &isEveryone, &role.CreatedAt); err != nil {
		return nil, err
	}
	role.Color = nullStr(color)
	role.Permissions = unmarshalStrings(perms)
	role.Mentionable = mentionable != 0
	role.IsEveryone = isEveryone != 0
	return &role, nil
}

func (s *Store) GetRole(ctx context.Context, roleID string) (*Role, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+roleColumns+` FROM roles WHERE role_id = ?`, roleID)
	role, err := scanRole(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return role, nil
}

func (s *Store) ListRoles(ctx context.Context, communityID string) ([]*Role, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+roleColumns+` FROM roles WHERE community_id = ? ORDER BY position, role_id`, communityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Role
	for rows.Next() {
		role, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, role)
	}
	return out, rows.Err()
}

// Channels

const channelColumns = `channel_id, community_id, name, topic, category, position, visibility, allowed_roles_json, overrides_json, slowmode_seconds, created_at`

func scanChannel(r rowScanner) (*Channel, error) {
	var ch Channel
	var topic, category sql.NullString
	var allowed, overrides string
	if err := r.Scan(&ch.ChannelID, &ch.CommunityID, &ch.Name, &topic, &category, &ch.Position, &ch.Visibility, &allowed, &overrides, &ch.SlowmodeSeconds, &ch.CreatedAt); err != nil {
		return nil, err
	}
	ch.Topic = nullStr(topic)
	ch.Category = nullStr(category)
	ch.AllowedRoles = unmarshalStrings(allowed)
	if overrides != "" {
		_ = json.Unmarshal([]byte(overrides), &ch.Overrides)
	}
	if ch.Overrides == nil {
		ch.Overrides = []ChannelOverride{}
	}
	return &ch, nil
}

func (s *Store) GetChannel(ctx context.Context, channelID string) (*Channel, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+channelColumns+` FROM channels WHERE channel_id = ?`, channelID)
	ch, err := scanChannel(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return ch, nil
}

func (s *Store) ListChannels(ctx context.Context, communityID string) ([]*Channel, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+channelColumns+` FROM channels WHERE community_id = ? ORDER BY position, channel_id`, communityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Channel
	for rows.Next() {
		ch, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// LatestChannelMessageAt returns the created_at of the actor's latest message
// event in a channel, used to enforce slow mode.
func (s *Store) LatestChannelMessageAt(ctx context.Context, channelID, actorHandle string) (string, bool, error) {
	var createdAt string
	err := s.db.QueryRowContext(ctx,
		`SELECT created_at FROM events WHERE channel_id = ? AND actor = ? AND type = 'message.created' ORDER BY seq DESC LIMIT 1`,
		channelID, actorHandle,
	).Scan(&createdAt)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return createdAt, true, nil
}

// Members

const memberColumns = `m.community_id, m.user_handle, m.user_id, m.display_name, m.avatar_json, m.roles_json, m.joined_at, m.timed_out_until, COALESCE(u.is_bot, 0), COALESCE(u.presence_status, 'online'), m.status_text, m.status_emoji`

func scanMember(r rowScanner) (*Member, error) {
	var m Member
	var userID, avatar, timedOut sql.NullString
	var roles string
	var isBot int
	if err := r.Scan(&m.CommunityID, &m.UserHandle, &userID, &m.DisplayName, &avatar, &roles, &m.JoinedAt, &timedOut, &isBot, &m.PresenceStatus, &m.StatusText, &m.StatusEmoji); err != nil {
		return nil, err
	}
	m.UserID = userID.String
	m.AvatarJSON = nullStr(avatar)
	m.Roles = unmarshalStrings(roles)
	m.TimedOutUntil = nullStr(timedOut)
	m.IsBot = isBot != 0
	return &m, nil
}

func (s *Store) GetMember(ctx context.Context, communityID, userHandle string) (*Member, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+memberColumns+` FROM members m LEFT JOIN users u ON u.user_id = m.user_id WHERE m.community_id = ? AND m.user_handle = ?`, communityID, userHandle)
	m, err := scanMember(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return m, nil
}

func (s *Store) ListMembers(ctx context.Context, communityID string) ([]*Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+memberColumns+` FROM members m LEFT JOIN users u ON u.user_id = m.user_id WHERE m.community_id = ? ORDER BY m.joined_at, m.user_handle`, communityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Member
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) IsBanned(ctx context.Context, communityID, userHandle string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM bans WHERE community_id = ? AND user_handle = ?`, communityID, userHandle).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Read states

func (s *Store) UpsertReadState(ctx context.Context, userID, channelID string, seq uint64, now string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO read_states (user_id, channel_id, last_read_seq, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(user_id, channel_id) DO UPDATE SET last_read_seq = excluded.last_read_seq, updated_at = excluded.updated_at`,
		userID, channelID, seq, now,
	)
	return err
}

func (s *Store) ListReadStatesForCommunity(ctx context.Context, userID, communityID string) ([]*ReadState, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.user_id, r.channel_id, r.last_read_seq, r.updated_at
		 FROM read_states r JOIN channels c ON c.channel_id = r.channel_id
		 WHERE r.user_id = ? AND c.community_id = ? ORDER BY r.channel_id`, userID, communityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ReadState
	for rows.Next() {
		var rs ReadState
		if err := rows.Scan(&rs.UserID, &rs.ChannelID, &rs.LastReadSeq, &rs.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &rs)
	}
	return out, rows.Err()
}

// ListHostedCommunitiesForAdmin lists communities hosted on authorityHost for
// server administration, including unlisted communities.
func (s *Store) ListHostedCommunitiesForAdmin(ctx context.Context, authorityHost, query string, limit int) ([]*Community, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM communities WHERE authority_host = ?`, authorityHost).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	sqlText := `SELECT ` + communityColumns + ` FROM communities WHERE authority_host = ?`
	args := []any{authorityHost}
	if q != "" {
		sqlText += ` AND (instr(lower(community_id), ?) > 0 OR instr(lower(localpart), ?) > 0 OR instr(lower(name), ?) > 0 OR instr(lower(owner_handle), ?) > 0)`
		args = append(args, q, q, q, q)
	}
	sqlText += ` ORDER BY created_at ASC, community_id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*Community{}
	for rows.Next() {
		c, err := scanCommunity(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, c)
	}
	return out, total, rows.Err()
}

func (s *Store) ListBans(ctx context.Context, communityID string) ([]*Ban, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT community_id, user_handle, reason, created_at FROM bans WHERE community_id = ? ORDER BY created_at DESC, user_handle`,
		communityID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Ban{}
	for rows.Next() {
		var b Ban
		var reason sql.NullString
		if err := rows.Scan(&b.CommunityID, &b.UserHandle, &reason, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.Reason = nullStr(reason)
		out = append(out, &b)
	}
	return out, rows.Err()
}

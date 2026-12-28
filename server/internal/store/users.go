package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

const userColumns = `user_id, localpart, display_name, bio, avatar_json, identity_key_json, dm_policy, email, email_verified, password_hash, created_at, is_admin, is_bot, presence_status, status_text, status_emoji, deleted_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(r rowScanner) (*User, error) {
	var u User
	var avatar, identityKey, email, deletedAt sql.NullString
	var verified, isAdmin, isBot int
	if err := r.Scan(&u.UserID, &u.Localpart, &u.DisplayName, &u.Bio, &avatar, &identityKey, &u.DMPolicy, &email, &verified, &u.PasswordHash, &u.CreatedAt, &isAdmin, &isBot, &u.PresenceStatus, &u.StatusText, &u.StatusEmoji, &deletedAt); err != nil {
		return nil, err
	}
	u.AvatarJSON = nullStr(avatar)
	u.IdentityKeyJSON = nullStr(identityKey)
	u.Email = nullStr(email)
	u.EmailVerified = verified != 0
	u.IsAdmin = isAdmin != 0
	u.IsBot = isBot != 0
	u.DeletedAt = nullStr(deletedAt)
	return &u, nil
}

// CreateUser inserts a new user. Duplicate localpart yields ErrConflict.
func (s *Store) CreateUser(ctx context.Context, u *User) error {
	presence := u.PresenceStatus
	if presence == "" {
		presence = "online"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO users (user_id, localpart, display_name, bio, avatar_json, identity_key_json, dm_policy, email, email_verified, password_hash, created_at, is_admin, is_bot, presence_status, status_text, status_emoji, deleted_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.UserID, u.Localpart, u.DisplayName, u.Bio, u.AvatarJSON, u.IdentityKeyJSON, u.DMPolicy, u.Email, boolInt(u.EmailVerified), u.PasswordHash, u.CreatedAt, boolInt(u.IsAdmin), boolInt(u.IsBot), presence, u.StatusText, u.StatusEmoji, nullablePtr(u.DeletedAt),
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// GetUserByLocalpart returns a user by localpart.
func (s *Store) GetUserByLocalpart(ctx context.Context, localpart string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE localpart = ?`, localpart)
	u, err := scanUser(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return u, nil
}

// GetUserByID returns a user by user ID.
func (s *Store) GetUserByID(ctx context.Context, userID string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE user_id = ?`, userID)
	u, err := scanUser(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return u, nil
}

// UpdateUserProfile updates the editable profile fields.
func (s *Store) UpdateUserProfile(ctx context.Context, userID, displayName, bio, dmPolicy string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET display_name = ?, bio = ?, dm_policy = ? WHERE user_id = ?`,
		displayName, bio, dmPolicy, userID,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateUserStatus updates the user's presence preference and custom status.
func (s *Store) UpdateUserStatus(ctx context.Context, userID, presence, statusText, statusEmoji string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET presence_status = ?, status_text = ?, status_emoji = ? WHERE user_id = ?`,
		presence, statusText, statusEmoji, userID,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserIdentityKey stores or clears the JSON identity key (null clears).
func (s *Store) SetUserIdentityKey(ctx context.Context, userID string, keyJSON *string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET identity_key_json = ? WHERE user_id = ?`, keyJSON, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CountUsers returns the number of local users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count users: %w", err)
	}
	return n, nil
}

// ListUsersForAdmin lists local accounts oldest-first for server administration.
// It returns the filtered page and the total number of active local accounts.
func (s *Store) ListUsersForAdmin(ctx context.Context, query string, limit int) ([]*User, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE deleted_at IS NULL`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: count users: %w", err)
	}
	q := strings.ToLower(strings.TrimSpace(query))
	sqlText := `SELECT ` + userColumns + ` FROM users WHERE deleted_at IS NULL`
	args := []any{}
	if q != "" {
		sqlText += ` AND (instr(lower(user_id), ?) > 0 OR instr(lower(localpart), ?) > 0 OR instr(lower(display_name), ?) > 0)`
		args = append(args, q, q, q)
	}
	sqlText += ` ORDER BY created_at ASC, user_id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

// ListBotUsers lists active local bot accounts oldest-first.
func (s *Store) ListBotUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users WHERE is_bot = 1 AND deleted_at IS NULL ORDER BY created_at ASC, user_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

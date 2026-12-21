package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrInviteInvalid is returned when a server (registration) invite cannot be used.
var ErrInviteInvalid = errors.New("store: invite invalid")

// ServerInvite is a registration invite for the server itself.
type ServerInvite struct {
	InviteID      string
	Code          string
	CreatorUserID *string
	CreatorHandle string
	Note          string
	MaxUses       *int64
	Uses          int64
	ExpiresAt     *string
	RevokedAt     *string
	CreatedAt     string
}

// ServerInviteUsable reports whether the invite can still be redeemed at now.
func ServerInviteUsable(inv *ServerInvite, now time.Time) bool {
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

const serverInviteColumns = `invite_id, code, creator_user_id, creator_handle, note, max_uses, uses, expires_at, revoked_at, created_at`

func scanServerInvite(r rowScanner) (*ServerInvite, error) {
	var inv ServerInvite
	var creatorUserID, expiresAt, revokedAt sql.NullString
	var maxUses sql.NullInt64
	if err := r.Scan(&inv.InviteID, &inv.Code, &creatorUserID, &inv.CreatorHandle, &inv.Note, &maxUses, &inv.Uses, &expiresAt, &revokedAt, &inv.CreatedAt); err != nil {
		return nil, err
	}
	inv.CreatorUserID = nullStr(creatorUserID)
	if maxUses.Valid {
		v := maxUses.Int64
		inv.MaxUses = &v
	}
	inv.ExpiresAt = nullStr(expiresAt)
	inv.RevokedAt = nullStr(revokedAt)
	return &inv, nil
}

// CreateServerInvite inserts a registration invite.
func (s *Store) CreateServerInvite(ctx context.Context, inv *ServerInvite) error {
	var maxUses any
	if inv.MaxUses != nil {
		maxUses = *inv.MaxUses
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO server_invites (invite_id, code, creator_user_id, creator_handle, note, max_uses, uses, expires_at, revoked_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		inv.InviteID, inv.Code, nullablePtr(inv.CreatorUserID), inv.CreatorHandle, inv.Note, maxUses, inv.Uses,
		nullablePtr(inv.ExpiresAt), nullablePtr(inv.RevokedAt), inv.CreatedAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

// GetServerInviteByCode looks up a registration invite by its code.
func (s *Store) GetServerInviteByCode(ctx context.Context, code string) (*ServerInvite, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+serverInviteColumns+` FROM server_invites WHERE code = ?`, code)
	inv, err := scanServerInvite(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return inv, nil
}

// GetServerInvite looks up a registration invite by ID.
func (s *Store) GetServerInvite(ctx context.Context, inviteID string) (*ServerInvite, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+serverInviteColumns+` FROM server_invites WHERE invite_id = ?`, inviteID)
	inv, err := scanServerInvite(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return inv, nil
}

// ListServerInvites returns all registration invites, newest first.
func (s *Store) ListServerInvites(ctx context.Context) ([]*ServerInvite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+serverInviteColumns+` FROM server_invites ORDER BY created_at DESC, invite_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ServerInvite{}
	for rows.Next() {
		inv, err := scanServerInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// RevokeServerInvite marks a registration invite as revoked.
func (s *Store) RevokeServerInvite(ctx context.Context, inviteID, now string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE server_invites SET revoked_at = COALESCE(revoked_at, ?) WHERE invite_id = ?`,
		now, inviteID,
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

// CreateUserWithServerInvite creates a user and, when inviteCode is non-empty,
// atomically consumes a usable registration invite in the same transaction.
func (s *Store) CreateUserWithServerInvite(ctx context.Context, u *User, inviteCode, now string) error {
	if inviteCode == "" {
		return s.CreateUser(ctx, u)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `SELECT `+serverInviteColumns+` FROM server_invites WHERE code = ?`, inviteCode)
	inv, err := scanServerInvite(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInviteInvalid
		}
		return err
	}
	nowTime, perr := time.Parse(time.RFC3339Nano, now)
	if perr != nil {
		nowTime = time.Now().UTC()
	}
	if !ServerInviteUsable(inv, nowTime) {
		return ErrInviteInvalid
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE server_invites SET uses = uses + 1 WHERE invite_id = ? AND revoked_at IS NULL AND (max_uses IS NULL OR uses < max_uses)`,
		inv.InviteID,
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
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO users (user_id, localpart, display_name, bio, avatar_json, identity_key_json, dm_policy, email, email_verified, password_hash, created_at, is_admin, deleted_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.UserID, u.Localpart, u.DisplayName, u.Bio, u.AvatarJSON, u.IdentityKeyJSON, u.DMPolicy, u.Email, boolInt(u.EmailVerified), u.PasswordHash, u.CreatedAt, boolInt(u.IsAdmin), nullablePtr(u.DeletedAt),
	); err != nil {
		if isUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

package store

import (
	"context"
	"database/sql"
)

type Invite struct {
	InviteID      string
	CommunityID   string
	Code          string
	CreatorHandle string
	MaxUses       *int64
	Uses          int64
	ExpiresAt     *string
	RevokedAt     *string
	CreatedAt     string
}

type JoinRequest struct {
	RequestID   string
	CommunityID string
	UserHandle  string
	UserID      string
	DisplayName string
	AvatarJSON  *string
	Message     *string
	Status      string
	CreatedAt   string
	ResolvedAt  *string
	ResolvedBy  *string
}

const inviteColumns = `invite_id, community_id, code, creator_handle, max_uses, uses, expires_at, revoked_at, created_at`

func scanInvite(r rowScanner) (*Invite, error) {
	var inv Invite
	var maxUses sql.NullInt64
	var expires, revoked sql.NullString
	if err := r.Scan(&inv.InviteID, &inv.CommunityID, &inv.Code, &inv.CreatorHandle, &maxUses, &inv.Uses, &expires, &revoked, &inv.CreatedAt); err != nil {
		return nil, err
	}
	if maxUses.Valid {
		v := maxUses.Int64
		inv.MaxUses = &v
	}
	inv.ExpiresAt = nullStr(expires)
	inv.RevokedAt = nullStr(revoked)
	return &inv, nil
}

func (s *Store) CreateInvite(ctx context.Context, inv *Invite) error {
	var maxUses any
	if inv.MaxUses != nil {
		maxUses = *inv.MaxUses
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO invites (invite_id, community_id, code, creator_handle, max_uses, uses, expires_at, revoked_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		inv.InviteID, inv.CommunityID, inv.Code, inv.CreatorHandle, maxUses, inv.Uses,
		nullablePtr(inv.ExpiresAt), nullablePtr(inv.RevokedAt), inv.CreatedAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func nullablePtr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func (s *Store) GetInviteByCode(ctx context.Context, code string) (*Invite, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+inviteColumns+` FROM invites WHERE code = ?`, code)
	inv, err := scanInvite(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return inv, nil
}

func (s *Store) GetInvite(ctx context.Context, inviteID string) (*Invite, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+inviteColumns+` FROM invites WHERE invite_id = ?`, inviteID)
	inv, err := scanInvite(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return inv, nil
}

func (s *Store) ListInvites(ctx context.Context, communityID string) ([]*Invite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+inviteColumns+` FROM invites WHERE community_id = ? ORDER BY created_at DESC, invite_id`, communityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Invite
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s *Store) RevokeInvite(ctx context.Context, communityID, inviteID, now string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE invites SET revoked_at = COALESCE(revoked_at, ?) WHERE invite_id = ? AND community_id = ?`,
		now, inviteID, communityID,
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

const joinRequestColumns = `request_id, community_id, user_handle, user_id, display_name, avatar_json, message, status, created_at, resolved_at, resolved_by`

func scanJoinRequest(r rowScanner) (*JoinRequest, error) {
	var jr JoinRequest
	var userID, avatar, message, resolvedAt, resolvedBy sql.NullString
	if err := r.Scan(&jr.RequestID, &jr.CommunityID, &jr.UserHandle, &userID, &jr.DisplayName, &avatar, &message, &jr.Status, &jr.CreatedAt, &resolvedAt, &resolvedBy); err != nil {
		return nil, err
	}
	jr.UserID = userID.String
	jr.AvatarJSON = nullStr(avatar)
	jr.Message = nullStr(message)
	jr.ResolvedAt = nullStr(resolvedAt)
	jr.ResolvedBy = nullStr(resolvedBy)
	return &jr, nil
}

func (s *Store) GetJoinRequest(ctx context.Context, requestID string) (*JoinRequest, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+joinRequestColumns+` FROM join_requests WHERE request_id = ?`, requestID)
	jr, err := scanJoinRequest(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return jr, nil
}

func (s *Store) ListPendingJoinRequests(ctx context.Context, communityID string) ([]*JoinRequest, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+joinRequestColumns+` FROM join_requests WHERE community_id = ? AND status = 'pending' ORDER BY created_at, request_id`,
		communityID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*JoinRequest
	for rows.Next() {
		jr, err := scanJoinRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, jr)
	}
	return out, rows.Err()
}

func (s *Store) FindPendingJoinRequest(ctx context.Context, communityID, userHandle string) (*JoinRequest, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+joinRequestColumns+` FROM join_requests WHERE community_id = ? AND user_handle = ? AND status = 'pending' ORDER BY created_at DESC LIMIT 1`,
		communityID, userHandle,
	)
	jr, err := scanJoinRequest(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return jr, nil
}

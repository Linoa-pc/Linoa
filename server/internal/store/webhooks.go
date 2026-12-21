package store

import (
	"context"
	"database/sql"
)

// Webhook is an incoming webhook bound to a community channel.
type Webhook struct {
	WebhookID   string
	CommunityID string
	ChannelID   string
	Name        string
	TokenHash   string
	CreatedBy   string
	CreatedAt   string
	RevokedAt   *string
}

const webhookColumns = `webhook_id, community_id, channel_id, name, token_hash, created_by, created_at, revoked_at`

func scanWebhook(r rowScanner) (*Webhook, error) {
	var w Webhook
	var revoked sql.NullString
	if err := r.Scan(
		&w.WebhookID, &w.CommunityID, &w.ChannelID, &w.Name,
		&w.TokenHash, &w.CreatedBy, &w.CreatedAt, &revoked,
	); err != nil {
		return nil, err
	}
	w.RevokedAt = nullStr(revoked)
	return &w, nil
}

func (s *Store) CreateWebhook(ctx context.Context, w *Webhook) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO webhooks (`+webhookColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		w.WebhookID, w.CommunityID, w.ChannelID, w.Name, w.TokenHash, w.CreatedBy, w.CreatedAt, nullablePtr(w.RevokedAt),
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetWebhook(ctx context.Context, webhookID string) (*Webhook, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE webhook_id = ?`, webhookID)
	w, err := scanWebhook(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return w, nil
}

func (s *Store) GetWebhookByTokenHash(ctx context.Context, tokenHash string) (*Webhook, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE token_hash = ?`, tokenHash)
	w, err := scanWebhook(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return w, nil
}

func (s *Store) ListWebhooks(ctx context.Context, communityID string) ([]*Webhook, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+webhookColumns+` FROM webhooks WHERE community_id = ? AND revoked_at IS NULL ORDER BY created_at DESC, webhook_id`,
		communityID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) RevokeWebhook(ctx context.Context, communityID, webhookID, now string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE webhooks SET revoked_at = ? WHERE webhook_id = ? AND community_id = ? AND revoked_at IS NULL`,
		now, webhookID, communityID,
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

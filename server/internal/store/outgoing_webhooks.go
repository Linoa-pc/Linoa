package store

import (
	"context"
	"database/sql"
)

// OutboundWebhook posts channel message events to an external URL.
type OutboundWebhook struct {
	WebhookID   string
	CommunityID string
	ChannelID   string
	Name        string
	URL         string
	Secret      string
	CreatedBy   string
	CreatedAt   string
	RevokedAt   *string
}

const outboundWebhookColumns = `webhook_id, community_id, channel_id, name, url, secret, created_by, created_at, revoked_at`

func scanOutboundWebhook(r rowScanner) (*OutboundWebhook, error) {
	var w OutboundWebhook
	var revoked sql.NullString
	if err := r.Scan(
		&w.WebhookID, &w.CommunityID, &w.ChannelID, &w.Name, &w.URL, &w.Secret,
		&w.CreatedBy, &w.CreatedAt, &revoked,
	); err != nil {
		return nil, err
	}
	w.RevokedAt = nullStr(revoked)
	return &w, nil
}

func (s *Store) CreateOutboundWebhook(ctx context.Context, w *OutboundWebhook) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO outbound_webhooks (`+outboundWebhookColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.WebhookID, w.CommunityID, w.ChannelID, w.Name, w.URL, w.Secret,
		w.CreatedBy, w.CreatedAt, nullablePtr(w.RevokedAt),
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetOutboundWebhook(ctx context.Context, webhookID string) (*OutboundWebhook, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+outboundWebhookColumns+` FROM outbound_webhooks WHERE webhook_id = ?`, webhookID)
	w, err := scanOutboundWebhook(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return w, nil
}

func (s *Store) ListOutboundWebhooks(ctx context.Context, communityID string) ([]*OutboundWebhook, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+outboundWebhookColumns+` FROM outbound_webhooks
		 WHERE community_id = ? AND revoked_at IS NULL ORDER BY created_at DESC, webhook_id`,
		communityID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OutboundWebhook
	for rows.Next() {
		w, err := scanOutboundWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) ListOutboundWebhooksForChannel(ctx context.Context, communityID, channelID string) ([]*OutboundWebhook, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+outboundWebhookColumns+` FROM outbound_webhooks
		 WHERE community_id = ? AND channel_id = ? AND revoked_at IS NULL ORDER BY created_at, webhook_id`,
		communityID, channelID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OutboundWebhook
	for rows.Next() {
		w, err := scanOutboundWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) RevokeOutboundWebhook(ctx context.Context, communityID, webhookID, now string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE outbound_webhooks SET revoked_at = ? WHERE webhook_id = ? AND community_id = ? AND revoked_at IS NULL`,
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

// OutboundDelivery is a pending delivery of a channel event to an outgoing webhook.
type OutboundDelivery struct {
	DeliveryID    string
	WebhookID     string
	EventID       string
	Attempts      int
	NextAttemptAt string
	CreatedAt     string
}

func (s *Store) EnqueueOutboundDelivery(ctx context.Context, deliveryID, webhookID, eventID, now string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO outbound_webhook_deliveries (delivery_id, webhook_id, event_id, attempts, next_attempt_at, created_at)
		 VALUES (?, ?, ?, 0, ?, ?)`,
		deliveryID, webhookID, eventID, now, now,
	)
	return err
}

func (s *Store) ListDueOutboundDeliveries(ctx context.Context, now string, limit int) ([]*OutboundDelivery, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT delivery_id, webhook_id, event_id, attempts, next_attempt_at, created_at
		 FROM outbound_webhook_deliveries WHERE next_attempt_at <= ? ORDER BY next_attempt_at, delivery_id LIMIT ?`,
		now, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OutboundDelivery
	for rows.Next() {
		var d OutboundDelivery
		if err := rows.Scan(&d.DeliveryID, &d.WebhookID, &d.EventID, &d.Attempts, &d.NextAttemptAt, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &d)
	}
	return out, rows.Err()
}

func (s *Store) RetryOutboundDelivery(ctx context.Context, deliveryID string, attempts int, nextAttemptAt string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE outbound_webhook_deliveries SET attempts = ?, next_attempt_at = ? WHERE delivery_id = ?`,
		attempts, nextAttemptAt, deliveryID,
	)
	return err
}

func (s *Store) DeleteOutboundDelivery(ctx context.Context, deliveryID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM outbound_webhook_deliveries WHERE delivery_id = ?`, deliveryID)
	return err
}

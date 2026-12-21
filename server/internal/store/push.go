package store

import (
	"context"
	"database/sql"
)

type PushSubscription struct {
	SubscriptionID string
	UserID         string
	DeviceID       string
	Provider       string
	Endpoint       string
	P256dh         string
	Auth           string
	Token          string
	CreatedAt      string
	UpdatedAt      string
}

const pushSubColumns = `subscription_id, user_id, device_id, provider, endpoint, p256dh, auth, token, created_at, updated_at`

func scanPushSub(r rowScanner) (*PushSubscription, error) {
	var s PushSubscription
	if err := r.Scan(&s.SubscriptionID, &s.UserID, &s.DeviceID, &s.Provider, &s.Endpoint, &s.P256dh, &s.Auth, &s.Token, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return nil, err
	}
	return &s, nil
}

// UpsertPushSubscription stores a device push subscription, refreshing keys if it already exists.
func (s *Store) UpsertPushSubscription(ctx context.Context, sub *PushSubscription) (*PushSubscription, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+pushSubColumns+` FROM push_subscriptions WHERE user_id = ? AND device_id = ? AND endpoint = ?`,
		sub.UserID, sub.DeviceID, sub.Endpoint,
	)
	existing, err := scanPushSub(row)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if existing != nil {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE push_subscriptions SET provider = ?, p256dh = ?, auth = ?, token = ?, updated_at = ? WHERE subscription_id = ?`,
			sub.Provider, sub.P256dh, sub.Auth, sub.Token, sub.UpdatedAt, existing.SubscriptionID,
		); err != nil {
			return nil, err
		}
		existing.Provider = sub.Provider
		existing.P256dh = sub.P256dh
		existing.Auth = sub.Auth
		existing.Token = sub.Token
		existing.UpdatedAt = sub.UpdatedAt
		return existing, nil
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO push_subscriptions (subscription_id, user_id, device_id, provider, endpoint, p256dh, auth, token, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sub.SubscriptionID, sub.UserID, sub.DeviceID, sub.Provider, sub.Endpoint, sub.P256dh, sub.Auth, sub.Token, sub.CreatedAt, sub.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return sub, nil
}

func (s *Store) ListPushSubscriptionsByUser(ctx context.Context, userID string) ([]*PushSubscription, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+pushSubColumns+` FROM push_subscriptions WHERE user_id = ? ORDER BY created_at`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*PushSubscription{}
	for rows.Next() {
		sub, err := scanPushSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *Store) DeletePushSubscription(ctx context.Context, userID, subscriptionID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE user_id = ? AND subscription_id = ?`, userID, subscriptionID)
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

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type IdempotencyRecord struct {
	Actor        string
	Key          string
	Method       string
	Path         string
	RequestHash  string
	Status       int
	ResponseJSON string
	CreatedAt    string
}

const idempotencyRetention = 7 * 24 * time.Hour

// TryBeginIdempotency registers an idempotency key or returns the existing record.
// created is true when the caller owns the key and should execute the request.
func (s *Store) TryBeginIdempotency(ctx context.Context, actor, key, method, path, requestHash, now string) (rec *IdempotencyRecord, created bool, err error) {
	// Opportunistically expire old records for this actor/key.
	if t, perr := time.Parse(time.RFC3339Nano, now); perr == nil {
		cutoff := t.Add(-idempotencyRetention).UTC().Format("2006-01-02T15:04:05.000Z")
		_, _ = s.db.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE actor = ? AND key = ? AND created_at < ?`, actor, key, cutoff)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO idempotency_keys (actor, key, method, path, request_hash, status, response_json, created_at)
		 VALUES (?, ?, ?, ?, ?, 0, '', ?)`,
		actor, key, method, path, requestHash, now,
	)
	if err != nil {
		return nil, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	if n == 1 {
		return nil, true, nil
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT actor, key, method, path, request_hash, status, response_json, created_at
		 FROM idempotency_keys WHERE actor = ? AND key = ?`, actor, key)
	var r IdempotencyRecord
	if err := row.Scan(&r.Actor, &r.Key, &r.Method, &r.Path, &r.RequestHash, &r.Status, &r.ResponseJSON, &r.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, ErrNotFound
		}
		return nil, false, err
	}
	return &r, false, nil
}

// CompleteIdempotency stores the response for later replay.
func (s *Store) CompleteIdempotency(ctx context.Context, actor, key string, status int, responseJSON string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE idempotency_keys SET status = ?, response_json = ? WHERE actor = ? AND key = ?`,
		status, responseJSON, actor, key,
	)
	return err
}

// DeleteIdempotency removes a placeholder key (used when a request fails with 5xx).
func (s *Store) DeleteIdempotency(ctx context.Context, actor, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM idempotency_keys WHERE actor = ? AND key = ?`, actor, key)
	return err
}

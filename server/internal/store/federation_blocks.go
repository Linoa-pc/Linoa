package store

import (
	"context"
	"database/sql"
)

type FederationBlock struct {
	Server    string
	Reason    string
	CreatedAt string
}

func (s *Store) ListFederationBlocks(ctx context.Context) ([]*FederationBlock, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT server, reason, created_at FROM federation_blocks ORDER BY created_at DESC, server`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FederationBlock{}
	for rows.Next() {
		var b FederationBlock
		if err := rows.Scan(&b.Server, &b.Reason, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &b)
	}
	return out, rows.Err()
}

func (s *Store) UpsertFederationBlock(ctx context.Context, server, reason, now string) (*FederationBlock, error) {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO federation_blocks (server, reason, created_at) VALUES (?, ?, ?)
		 ON CONFLICT(server) DO UPDATE SET reason = excluded.reason`,
		server, reason, now,
	); err != nil {
		return nil, err
	}
	var b FederationBlock
	err := s.db.QueryRowContext(ctx, `SELECT server, reason, created_at FROM federation_blocks WHERE server = ?`, server).
		Scan(&b.Server, &b.Reason, &b.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Store) DeleteFederationBlock(ctx context.Context, server string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM federation_blocks WHERE server = ?`, server)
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

func (s *Store) IsServerBlocked(ctx context.Context, server string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM federation_blocks WHERE server = ?`, server).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

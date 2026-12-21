package store

import (
	"context"
	"database/sql"
)

// CommunityMigration records an authority transfer for a community, either
// outgoing (this server was the old host) or incoming (this server imported it).
type CommunityMigration struct {
	CommunityID         string
	FromHost            string
	NewHost             string
	OldHandle           string
	OldLocalpart        string
	NewHandle           string
	NewLocalpart        string
	LastSeqBefore       uint64
	LastEventIDBefore   string
	AcceptSignatureJSON string
	CommitEventID       string
	ExportJSON          string
	Status              string
	LastError           string
	CreatedAt           string
	CompletedAt         *string
}

const communityMigrationColumns = `community_id, from_host, new_host, old_handle, old_localpart, new_handle, new_localpart, last_seq_before, last_event_id_before, accept_signature_json, commit_event_id, export_json, status, last_error, created_at, completed_at`

func scanCommunityMigration(r rowScanner) (*CommunityMigration, error) {
	var m CommunityMigration
	var completed sql.NullString
	if err := r.Scan(&m.CommunityID, &m.FromHost, &m.NewHost, &m.OldHandle, &m.OldLocalpart, &m.NewHandle, &m.NewLocalpart,
		&m.LastSeqBefore, &m.LastEventIDBefore, &m.AcceptSignatureJSON, &m.CommitEventID, &m.ExportJSON, &m.Status, &m.LastError, &m.CreatedAt, &completed); err != nil {
		return nil, err
	}
	m.CompletedAt = nullStr(completed)
	return &m, nil
}

func (s *Store) GetCommunityMigration(ctx context.Context, communityID string) (*CommunityMigration, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+communityMigrationColumns+` FROM community_migrations WHERE community_id = ?`, communityID)
	m, err := scanCommunityMigration(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return m, nil
}

// GetCommittedMigrationByOldHandle finds a migration where oldLocalpart was
// migrated away from fromHost.
func (s *Store) GetCommittedMigrationByOldHandle(ctx context.Context, fromHost, oldLocalpart string) (*CommunityMigration, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+communityMigrationColumns+` FROM community_migrations
		 WHERE from_host = ? AND old_localpart = ? AND status IN ('committed', 'imported') LIMIT 1`,
		fromHost, oldLocalpart,
	)
	m, err := scanCommunityMigration(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return m, nil
}

func (s *Store) UpsertCommunityMigration(ctx context.Context, m *CommunityMigration) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO community_migrations (`+communityMigrationColumns+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(community_id) DO UPDATE SET
		   from_host = excluded.from_host, new_host = excluded.new_host,
		   old_handle = excluded.old_handle, old_localpart = excluded.old_localpart,
		   new_handle = excluded.new_handle, new_localpart = excluded.new_localpart,
		   last_seq_before = excluded.last_seq_before, last_event_id_before = excluded.last_event_id_before,
		   accept_signature_json = excluded.accept_signature_json, commit_event_id = excluded.commit_event_id,
		   export_json = excluded.export_json, status = excluded.status, last_error = excluded.last_error,
		   created_at = excluded.created_at, completed_at = excluded.completed_at`,
		m.CommunityID, m.FromHost, m.NewHost, m.OldHandle, m.OldLocalpart, m.NewHandle, m.NewLocalpart,
		m.LastSeqBefore, m.LastEventIDBefore, m.AcceptSignatureJSON, m.CommitEventID, m.ExportJSON, m.Status, m.LastError, m.CreatedAt, nullablePtr(m.CompletedAt),
	)
	return err
}

func (s *Store) UpdateCommunityMigrationStatus(ctx context.Context, communityID, status, commitEventID, lastError string, completedAt *string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE community_migrations SET status = ?, commit_event_id = ?, last_error = ?, completed_at = ? WHERE community_id = ?`,
		status, commitEventID, lastError, nullablePtr(completedAt), communityID,
	)
	return err
}

func (s *Store) UpdateCommunityMigrationExport(ctx context.Context, communityID, acceptSigJSON, exportJSON, status string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE community_migrations SET accept_signature_json = ?, export_json = ?, status = ? WHERE community_id = ?`,
		acceptSigJSON, exportJSON, status, communityID,
	)
	return err
}

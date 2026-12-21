package store

import (
	"context"
	"database/sql"
)

type CommunityCheckpointRecord struct {
	Hash           string
	CommunityID    string
	Signer         string
	KeyID          string
	Seq            uint64
	EventID        string
	EventHash      string
	CreatedAt      string
	CheckpointJSON string
	SourceServer   string
	ObservedAt     string
}

type EquivocationProofRecord struct {
	ProofID         string
	CommunityID     string
	Host            string
	Seq             uint64
	EventIDA        string
	EventHashA      string
	EventIDB        string
	EventHashB      string
	CheckpointAJSON string
	CheckpointBJSON string
	DetectedAt      string
	SourceServer    string
}

func (s *Store) InsertCommunityCheckpoint(ctx context.Context, r *CommunityCheckpointRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO community_checkpoints
		 (checkpoint_hash, community_id, signer, key_id, seq, event_id, event_hash, created_at, checkpoint_json, source_server, observed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Hash, r.CommunityID, r.Signer, r.KeyID, r.Seq, r.EventID, r.EventHash, r.CreatedAt, r.CheckpointJSON, r.SourceServer, r.ObservedAt,
	)
	return err
}

func (s *Store) FindConflictingCheckpoint(ctx context.Context, communityID, signer string, seq uint64, eventID, eventHash string) (*CommunityCheckpointRecord, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT checkpoint_hash, community_id, signer, key_id, seq, event_id, event_hash, created_at, checkpoint_json, source_server, observed_at
		 FROM community_checkpoints
		 WHERE community_id = ? AND signer = ? AND seq = ? AND (event_id <> ? OR event_hash <> ?)
		 ORDER BY observed_at ASC LIMIT 1`,
		communityID, signer, seq, eventID, eventHash,
	)
	var r CommunityCheckpointRecord
	if err := row.Scan(&r.Hash, &r.CommunityID, &r.Signer, &r.KeyID, &r.Seq, &r.EventID, &r.EventHash, &r.CreatedAt, &r.CheckpointJSON, &r.SourceServer, &r.ObservedAt); err != nil {
		return nil, errOrNotFound(err)
	}
	return &r, nil
}

func (s *Store) ListCommunityCheckpoints(ctx context.Context, communityID string, limit int) ([]*CommunityCheckpointRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT checkpoint_hash, community_id, signer, key_id, seq, event_id, event_hash, created_at, checkpoint_json, source_server, observed_at
		 FROM community_checkpoints WHERE community_id = ? ORDER BY observed_at DESC, checkpoint_hash LIMIT ?`,
		communityID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CommunityCheckpointRecord{}
	for rows.Next() {
		var r CommunityCheckpointRecord
		if err := rows.Scan(&r.Hash, &r.CommunityID, &r.Signer, &r.KeyID, &r.Seq, &r.EventID, &r.EventHash, &r.CreatedAt, &r.CheckpointJSON, &r.SourceServer, &r.ObservedAt); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

func (s *Store) InsertEquivocationProof(ctx context.Context, p *EquivocationProofRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO equivocation_proofs
		 (proof_id, community_id, host, seq, event_id_a, event_hash_a, event_id_b, event_hash_b, checkpoint_a_json, checkpoint_b_json, detected_at, source_server)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ProofID, p.CommunityID, p.Host, p.Seq, p.EventIDA, p.EventHashA, p.EventIDB, p.EventHashB,
		p.CheckpointAJSON, p.CheckpointBJSON, p.DetectedAt, p.SourceServer,
	)
	return err
}

func (s *Store) ListEquivocationProofs(ctx context.Context, communityID string) ([]*EquivocationProofRecord, error) {
	var rows *sql.Rows
	var err error
	if communityID == "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT proof_id, community_id, host, seq, event_id_a, event_hash_a, event_id_b, event_hash_b, checkpoint_a_json, checkpoint_b_json, detected_at, source_server
			 FROM equivocation_proofs ORDER BY detected_at DESC, proof_id`)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT proof_id, community_id, host, seq, event_id_a, event_hash_a, event_id_b, event_hash_b, checkpoint_a_json, checkpoint_b_json, detected_at, source_server
			 FROM equivocation_proofs WHERE community_id = ? ORDER BY detected_at DESC, proof_id`, communityID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*EquivocationProofRecord{}
	for rows.Next() {
		var p EquivocationProofRecord
		if err := rows.Scan(&p.ProofID, &p.CommunityID, &p.Host, &p.Seq, &p.EventIDA, &p.EventHashA, &p.EventIDB, &p.EventHashB,
			&p.CheckpointAJSON, &p.CheckpointBJSON, &p.DetectedAt, &p.SourceServer); err != nil {
			return nil, err
		}
		out = append(out, &p)
	}
	return out, rows.Err()
}

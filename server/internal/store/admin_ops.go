package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AuditLog is an administrator/moderation action record.
type AuditLog struct {
	ID          int64  `json:"id"`
	ActorUserID string `json:"actor_user_id"`
	ActorHandle string `json:"actor_handle"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Detail      string `json:"detail"`
	CreatedAt   string `json:"created_at"`
}

func (s *Store) AddAuditLog(ctx context.Context, entry *AuditLog) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_logs (actor_user_id, actor_handle, action, target, detail, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		entry.ActorUserID, entry.ActorHandle, entry.Action, entry.Target, entry.Detail, entry.CreatedAt,
	)
	return err
}

func (s *Store) ListAuditLogs(ctx context.Context, limit int, action, actor string) ([]*AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT id, actor_user_id, actor_handle, action, target, detail, created_at FROM audit_logs WHERE 1=1`
	args := []any{}
	if action = strings.TrimSpace(action); action != "" {
		query += ` AND action LIKE ?`
		args = append(args, "%"+action+"%")
	}
	if actor = strings.TrimSpace(actor); actor != "" {
		query += ` AND actor_handle LIKE ?`
		args = append(args, "%"+actor+"%")
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AuditLog{}
	for rows.Next() {
		var e AuditLog
		if err := rows.Scan(&e.ID, &e.ActorUserID, &e.ActorHandle, &e.Action, &e.Target, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

// ServerMetrics is a point-in-time summary for the admin dashboard.
type ServerMetrics struct {
	Users          int64 `json:"users"`
	Communities    int64 `json:"communities"`
	Channels       int64 `json:"channels"`
	Roles          int64 `json:"roles"`
	Members        int64 `json:"members"`
	Messages       int64 `json:"messages"`
	Events         int64 `json:"events"`
	Attachments    int64 `json:"attachments"`
	E2EEEnvelopes  int64 `json:"e2ee_envelopes"`
	SessionsActive int64 `json:"sessions_active"`
	DevicesActive  int64 `json:"devices_active"`
	Invites        int64 `json:"invites"`
	AuditLogs      int64 `json:"audit_logs"`
}

func (s *Store) GetServerMetrics(ctx context.Context) (*ServerMetrics, error) {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	m := &ServerMetrics{}
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM users WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM communities),
		(SELECT COUNT(*) FROM channels),
		(SELECT COUNT(*) FROM roles),
		(SELECT COUNT(*) FROM members),
		(SELECT COUNT(*) FROM events WHERE type = 'message.created'),
		(SELECT COUNT(*) FROM events),
		(SELECT COUNT(*) FROM attachments),
		(SELECT COUNT(*) FROM e2ee_envelopes),
		(SELECT COUNT(*) FROM sessions WHERE revoked_at IS NULL AND access_expires_at > ?),
		(SELECT COUNT(*) FROM devices WHERE revoked_at IS NULL),
		(SELECT COUNT(*) FROM invites WHERE revoked_at IS NULL),
		(SELECT COUNT(*) FROM audit_logs)`, now).Scan(
		&m.Users, &m.Communities, &m.Channels, &m.Roles, &m.Members, &m.Messages, &m.Events,
		&m.Attachments, &m.E2EEEnvelopes, &m.SessionsActive, &m.DevicesActive, &m.Invites, &m.AuditLogs,
	)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// BackupDatabase creates a consistent SQLite snapshot at destPath using VACUUM INTO.
func (s *Store) BackupDatabase(ctx context.Context, destPath string) error {
	clean := strings.ReplaceAll(destPath, "'", "''")
	_, err := s.db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", clean))
	return err
}

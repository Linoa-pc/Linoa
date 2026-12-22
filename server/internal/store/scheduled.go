package store

import (
	"context"
	"database/sql"
)

// ScheduledMessage is a pending client-composed message stored for later delivery.
type ScheduledMessage struct {
	ScheduleID    string
	UserID        string
	ActorHandle   string
	ChannelID     string
	CommunityID   string
	RequestJSON   string
	ScheduledFor  string
	CreatedAt     string
	Attempts      int
	LastError     string
	LastAttemptAt *string
}

const scheduledMessageColumns = `schedule_id, user_id, actor_handle, channel_id, community_id, request_json, scheduled_for, created_at, attempts, last_error, last_attempt_at`

func scanScheduledMessage(r rowScanner) (*ScheduledMessage, error) {
	var m ScheduledMessage
	var lastAttempt sql.NullString
	if err := r.Scan(&m.ScheduleID, &m.UserID, &m.ActorHandle, &m.ChannelID, &m.CommunityID,
		&m.RequestJSON, &m.ScheduledFor, &m.CreatedAt, &m.Attempts, &m.LastError, &lastAttempt); err != nil {
		return nil, err
	}
	m.LastAttemptAt = nullStr(lastAttempt)
	return &m, nil
}

func (s *Store) CreateScheduledMessage(ctx context.Context, m *ScheduledMessage) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO scheduled_messages (schedule_id, user_id, actor_handle, channel_id, community_id, request_json, scheduled_for, created_at, attempts, last_error, last_attempt_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ScheduleID, m.UserID, m.ActorHandle, m.ChannelID, m.CommunityID, m.RequestJSON,
		m.ScheduledFor, m.CreatedAt, m.Attempts, m.LastError, m.LastAttemptAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) ListScheduledMessagesForUser(ctx context.Context, userID string) ([]*ScheduledMessage, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+scheduledMessageColumns+` FROM scheduled_messages WHERE user_id = ? ORDER BY scheduled_for ASC, schedule_id ASC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScheduledMessage{}
	for rows.Next() {
		m, err := scanScheduledMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetScheduledMessage(ctx context.Context, scheduleID string) (*ScheduledMessage, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+scheduledMessageColumns+` FROM scheduled_messages WHERE schedule_id = ?`, scheduleID)
	m, err := scanScheduledMessage(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return m, nil
}

func (s *Store) DeleteScheduledMessage(ctx context.Context, scheduleID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM scheduled_messages WHERE schedule_id = ?`, scheduleID)
	return err
}

func (s *Store) DeleteScheduledMessageForUser(ctx context.Context, scheduleID, userID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM scheduled_messages WHERE schedule_id = ? AND user_id = ?`, scheduleID, userID)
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

func (s *Store) ListDueScheduledMessages(ctx context.Context, now string, limit int) ([]*ScheduledMessage, error) {
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+scheduledMessageColumns+` FROM scheduled_messages WHERE scheduled_for <= ? ORDER BY scheduled_for ASC, schedule_id ASC LIMIT ?`,
		now, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScheduledMessage{}
	for rows.Next() {
		m, err := scanScheduledMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RescheduleScheduledMessage records a retry attempt and moves the due time.
func (s *Store) RescheduleScheduledMessage(ctx context.Context, scheduleID string, attempts int, nextFor, lastError, now string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE scheduled_messages SET attempts = ?, scheduled_for = ?, last_error = ?, last_attempt_at = ? WHERE schedule_id = ?`,
		attempts, nextFor, lastError, now, scheduleID,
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

// CountScheduledMessagesForUser counts a user's pending scheduled messages.
func (s *Store) CountScheduledMessagesForUser(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_messages WHERE user_id = ?`, userID).Scan(&n)
	return n, err
}

// DeleteExpiredScheduledMessages removes scheduled rows whose due time is far
// past (for example after long downtime) beyond the retry window.
func (s *Store) DeleteExpiredScheduledMessages(ctx context.Context, cutoff string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM scheduled_messages WHERE scheduled_for < ? AND attempts >= 10`, cutoff)
	return err
}

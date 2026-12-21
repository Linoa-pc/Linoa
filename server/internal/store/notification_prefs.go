package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// QuietHours suppresses push wake-ups during a daily local-time window.
type QuietHours struct {
	Enabled               bool   `json:"enabled"`
	Start                 string `json:"start"`
	End                   string `json:"end"`
	TimezoneOffsetMinutes int    `json:"timezone_offset_minutes"`
	AllowMentions         bool   `json:"allow_mentions"`
}

// NotificationPrefs holds per-community, per-channel, and per-thread
// notification levels plus optional quiet hours.
type NotificationPrefs struct {
	Communities map[string]string
	Channels    map[string]string
	Threads     map[string]string
	QuietHours  QuietHours
}

func (s *Store) GetNotificationPrefs(ctx context.Context, userID string) (*NotificationPrefs, error) {
	prefs := &NotificationPrefs{
		Communities: map[string]string{},
		Channels:    map[string]string{},
		Threads:     map[string]string{},
	}
	rows, err := s.db.QueryContext(ctx, `SELECT scope, target_id, level FROM notification_prefs WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var scope, target, level string
		if err := rows.Scan(&scope, &target, &level); err != nil {
			_ = rows.Close()
			return nil, err
		}
		switch scope {
		case "community":
			prefs.Communities[target] = level
		case "channel":
			prefs.Channels[target] = level
		case "thread":
			prefs.Threads[target] = level
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var raw sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT quiet_hours_json FROM notification_settings WHERE user_id = ?`, userID).Scan(&raw)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if raw.Valid && raw.String != "" {
		_ = json.Unmarshal([]byte(raw.String), &prefs.QuietHours)
	}
	return prefs, nil
}

func (s *Store) ReplaceNotificationPrefs(ctx context.Context, userID string, prefs *NotificationPrefs) error {
	quietJSON, err := json.Marshal(prefs.QuietHours)
	if err != nil {
		return err
	}
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_prefs WHERE user_id = ?`, userID); err != nil {
			return err
		}
		insert := func(scope string, entries map[string]string) error {
			for target, level := range entries {
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO notification_prefs (user_id, scope, target_id, level) VALUES (?, ?, ?, ?)`,
					userID, scope, target, level,
				); err != nil {
					return err
				}
			}
			return nil
		}
		if err := insert("community", prefs.Communities); err != nil {
			return err
		}
		if err := insert("channel", prefs.Channels); err != nil {
			return err
		}
		if err := insert("thread", prefs.Threads); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO notification_settings (user_id, quiet_hours_json) VALUES (?, ?)
			 ON CONFLICT(user_id) DO UPDATE SET quiet_hours_json = excluded.quiet_hours_json`,
			userID, string(quietJSON),
		)
		return err
	})
}

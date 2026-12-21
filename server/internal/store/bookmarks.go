package store

import "context"

// Bookmark is a user's saved message reference.
type Bookmark struct {
	UserID    string
	EventID   string
	CreatedAt string
}

// AddBookmark saves a message for a user (idempotent).
func (s *Store) AddBookmark(ctx context.Context, userID, eventID, createdAt string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO bookmarks (user_id, event_id, created_at) VALUES (?, ?, ?)`,
		userID, eventID, createdAt,
	)
	return err
}

// RemoveBookmark removes a saved message (idempotent).
func (s *Store) RemoveBookmark(ctx context.Context, userID, eventID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM bookmarks WHERE user_id = ? AND event_id = ?`, userID, eventID)
	return err
}

// ListBookmarks returns a user's bookmarks, newest saved first.
func (s *Store) ListBookmarks(ctx context.Context, userID string, limit int) ([]*Bookmark, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id, event_id, created_at FROM bookmarks WHERE user_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?`,
		userID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Bookmark
	for rows.Next() {
		var b Bookmark
		if err := rows.Scan(&b.UserID, &b.EventID, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &b)
	}
	return out, rows.Err()
}

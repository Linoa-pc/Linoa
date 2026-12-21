package store

import (
	"context"
	"database/sql"
)

const botCommandColumns = `bc.command_id, bc.bot_user_id, bc.name, bc.description, bc.args_hint, bc.created_at, bc.updated_at`

func scanBotCommand(r rowScanner) (*BotCommand, error) {
	var c BotCommand
	if err := r.Scan(&c.CommandID, &c.BotUserID, &c.Name, &c.Description, &c.ArgsHint, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) GetBotCommand(ctx context.Context, botUserID, name string) (*BotCommand, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+botCommandColumns+` FROM bot_commands bc WHERE bc.bot_user_id = ? AND bc.name = ?`,
		botUserID, name)
	c, err := scanBotCommand(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return c, nil
}

func (s *Store) CreateBotCommand(ctx context.Context, c *BotCommand) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO bot_commands (command_id, bot_user_id, name, description, args_hint, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.CommandID, c.BotUserID, c.Name, c.Description, c.ArgsHint, c.CreatedAt, c.UpdatedAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdateBotCommand(ctx context.Context, commandID, description, argsHint, updatedAt string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE bot_commands SET description = ?, args_hint = ?, updated_at = ? WHERE command_id = ?`,
		description, argsHint, updatedAt, commandID,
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

func (s *Store) DeleteBotCommand(ctx context.Context, botUserID, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM bot_commands WHERE bot_user_id = ? AND name = ?`, botUserID, name)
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

func (s *Store) ListBotCommandsByBot(ctx context.Context, botUserID string) ([]*BotCommand, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+botCommandColumns+` FROM bot_commands bc WHERE bc.bot_user_id = ? ORDER BY bc.name`, botUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*BotCommand
	for rows.Next() {
		c, err := scanBotCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListBotCommandsForCommunity returns commands registered by active bot
// accounts that are members of the community. Local bot members are matched by
// user ID, which is populated from join payloads on both host and replicas.
func (s *Store) ListBotCommandsForCommunity(ctx context.Context, communityID string) ([]*BotCommand, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+botCommandColumns+`, u.localpart, u.display_name, u.avatar_json
		 FROM bot_commands bc
		 JOIN users u ON u.user_id = bc.bot_user_id
		 JOIN members m ON m.community_id = ? AND m.user_id = bc.bot_user_id
		 WHERE u.is_bot = 1 AND u.deleted_at IS NULL
		 ORDER BY bc.name, u.localpart`, communityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*BotCommand
	for rows.Next() {
		var c BotCommand
		var avatar sql.NullString
		if err := rows.Scan(&c.CommandID, &c.BotUserID, &c.Name, &c.Description, &c.ArgsHint, &c.CreatedAt, &c.UpdatedAt, &c.BotLocalpart, &c.BotDisplayName, &avatar); err != nil {
			return nil, err
		}
		c.BotAvatarJSON = nullStr(avatar)
		out = append(out, &c)
	}
	return out, rows.Err()
}

package store

import (
	"context"
	"database/sql"
	"time"
)

const serverSettingsTimeLayout = "2006-01-02T15:04:05.000Z"

// EnsureServerSettings creates the singleton server settings row on first boot.
// On an existing database with users, the earliest account is promoted to server
// administrator and setup is treated as already completed.
func (s *Store) EnsureServerSettings(ctx context.Context, displayName, description, registrationMode string, directoryEnabled bool) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_settings WHERE id = 1`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	var users int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
		return err
	}
	setupCompleted := 0
	if users > 0 {
		setupCompleted = 1
	}
	now := time.Now().UTC().Format(serverSettingsTimeLayout)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO server_settings (id, display_name, description, registration_mode, directory_enabled, setup_completed, updated_at)
		 VALUES (1, ?, ?, ?, ?, ?, ?)`,
		displayName, description, registrationMode, boolInt(directoryEnabled), setupCompleted, now,
	); err != nil {
		return err
	}
	if users > 0 {
		var admins int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE is_admin = 1`).Scan(&admins); err != nil {
			return err
		}
		if admins == 0 {
			if _, err := s.db.ExecContext(ctx,
				`UPDATE users SET is_admin = 1 WHERE user_id = (SELECT user_id FROM users ORDER BY created_at, user_id LIMIT 1)`,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func scanServerSettings(r rowScanner) (*ServerSettings, error) {
	var s ServerSettings
	var directory, pow, emailVerification, completed int
	if err := r.Scan(&s.DisplayName, &s.Description, &s.RegistrationMode, &directory, &pow, &emailVerification, &completed, &s.UpdatedAt); err != nil {
		return nil, err
	}
	s.DirectoryEnabled = directory != 0
	s.PowEnabled = pow != 0
	s.EmailVerificationRequired = emailVerification != 0
	s.SetupCompleted = completed != 0
	return &s, nil
}

// GetServerSettings returns the singleton server settings.
func (s *Store) GetServerSettings(ctx context.Context) (*ServerSettings, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT display_name, description, registration_mode, directory_enabled, pow_enabled, email_verification_required, setup_completed, updated_at FROM server_settings WHERE id = 1`)
	settings, err := scanServerSettings(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return settings, nil
}

// UpdateServerSettings persists new server settings and setup completion.
func (s *Store) UpdateServerSettings(ctx context.Context, settings *ServerSettings) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE server_settings SET display_name = ?, description = ?, registration_mode = ?, directory_enabled = ?, pow_enabled = ?, email_verification_required = ?, setup_completed = ?, updated_at = ? WHERE id = 1`,
		settings.DisplayName, settings.Description, settings.RegistrationMode, boolInt(settings.DirectoryEnabled), boolInt(settings.PowEnabled), boolInt(settings.EmailVerificationRequired), boolInt(settings.SetupCompleted), settings.UpdatedAt,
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

package store

import (
	"context"
	"database/sql"
	"errors"
)

const deviceColumns = `device_id, user_id, name, created_at, revoked_at, device_key_id, device_key, identity_cert_json`

func scanDevice(r rowScanner) (*Device, error) {
	var d Device
	var revoked, keyID, key, cert sql.NullString
	if err := r.Scan(&d.DeviceID, &d.UserID, &d.Name, &d.CreatedAt, &revoked, &keyID, &key, &cert); err != nil {
		return nil, err
	}
	d.RevokedAt = nullStr(revoked)
	d.DeviceKeyID = nullStr(keyID)
	d.DeviceKey = nullStr(key)
	d.IdentityCertJSON = nullStr(cert)
	return &d, nil
}

// CreateDevice inserts a device.
func (s *Store) CreateDevice(ctx context.Context, d *Device) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO devices (device_id, user_id, name, created_at, revoked_at) VALUES (?, ?, ?, ?, ?)`,
		d.DeviceID, d.UserID, d.Name, d.CreatedAt, d.RevokedAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

// GetDevice returns a device by ID.
func (s *Store) GetDevice(ctx context.Context, deviceID string) (*Device, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE device_id = ?`, deviceID)
	d, err := scanDevice(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return d, nil
}

// ListDevicesByUser returns all devices of a user ordered by creation time.
func (s *Store) ListDevicesByUser(ctx context.Context, userID string) ([]*Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE user_id = ? ORDER BY created_at, device_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RevokeDevice revokes a device and all of its active sessions. It returns
// ErrNotFound if the device does not exist or does not belong to userID.
func (s *Store) RevokeDevice(ctx context.Context, userID, deviceID, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists string
	err = tx.QueryRowContext(ctx, `SELECT device_id FROM devices WHERE device_id = ? AND user_id = ?`, deviceID, userID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE devices SET revoked_at = COALESCE(revoked_at, ?), identity_cert_json = NULL WHERE device_id = ?`, now, deviceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM key_packages WHERE device_id = ?`, deviceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE device_id = ?`, now, deviceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE device_id = ?`, now, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

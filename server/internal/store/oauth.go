package store

import (
	"context"
	"database/sql"
	"errors"
)

const oauthAppColumns = `app_id, owner_user_id, name, description, client_id, client_secret_hash, redirect_uris_json, scopes_json, created_at, revoked_at`

func scanOAuthApp(r rowScanner) (*OAuthApp, error) {
	var a OAuthApp
	var secret, revoked sql.NullString
	var redirects, scopes string
	if err := r.Scan(&a.AppID, &a.OwnerUserID, &a.Name, &a.Description, &a.ClientID, &secret, &redirects, &scopes, &a.CreatedAt, &revoked); err != nil {
		return nil, err
	}
	a.ClientSecretHash = nullStr(secret)
	a.RedirectURIs = unmarshalStrings(redirects)
	a.Scopes = unmarshalStrings(scopes)
	a.RevokedAt = nullStr(revoked)
	return &a, nil
}

func (s *Store) CreateOAuthApp(ctx context.Context, a *OAuthApp) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO oauth_apps (app_id, owner_user_id, name, description, client_id, client_secret_hash, redirect_uris_json, scopes_json, created_at, revoked_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.AppID, a.OwnerUserID, a.Name, a.Description, a.ClientID, a.ClientSecretHash,
		marshalStrings(a.RedirectURIs), marshalStrings(a.Scopes), a.CreatedAt, a.RevokedAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetOAuthApp(ctx context.Context, appID string) (*OAuthApp, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+oauthAppColumns+` FROM oauth_apps WHERE app_id = ?`, appID)
	a, err := scanOAuthApp(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return a, nil
}

func (s *Store) GetOAuthAppByClientID(ctx context.Context, clientID string) (*OAuthApp, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+oauthAppColumns+` FROM oauth_apps WHERE client_id = ?`, clientID)
	a, err := scanOAuthApp(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return a, nil
}

func (s *Store) ListOAuthAppsByOwner(ctx context.Context, ownerUserID string) ([]*OAuthApp, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+oauthAppColumns+` FROM oauth_apps WHERE owner_user_id = ? AND revoked_at IS NULL ORDER BY created_at DESC, app_id`,
		ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*OAuthApp{}
	for rows.Next() {
		a, err := scanOAuthApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RevokeOAuthApp marks an owned app revoked, revokes all credentials and
// devices created through it, and removes pending authorization codes.
func (s *Store) RevokeOAuthApp(ctx context.Context, appID, ownerUserID, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var existing string
	err = tx.QueryRowContext(ctx, `SELECT app_id FROM oauth_apps WHERE app_id = ? AND owner_user_id = ? AND revoked_at IS NULL`, appID, ownerUserID).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_apps SET revoked_at = ? WHERE app_id = ?`, now, appID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE app_id = ?`, now, appID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE devices SET revoked_at = COALESCE(revoked_at, ?), identity_cert_json = NULL
		WHERE device_id IN (SELECT device_id FROM oauth_tokens WHERE app_id = ?)`, now, appID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM key_packages WHERE device_id IN (SELECT device_id FROM oauth_tokens WHERE app_id = ?)`, appID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes WHERE app_id = ?`, appID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateOAuthCode(ctx context.Context, c *OAuthCode) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO oauth_codes (code_hash, app_id, user_id, redirect_uri, scope, code_challenge, code_challenge_method, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.CodeHash, c.AppID, c.UserID, c.RedirectURI, c.Scope, c.CodeChallenge, c.CodeChallengeMethod, c.ExpiresAt, c.CreatedAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

// TakeOAuthCode atomically reads and deletes an authorization code so it can
// only be redeemed once.
func (s *Store) TakeOAuthCode(ctx context.Context, codeHash string) (*OAuthCode, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var c OAuthCode
	err = tx.QueryRowContext(ctx,
		`SELECT code_hash, app_id, user_id, redirect_uri, scope, code_challenge, code_challenge_method, expires_at, created_at
		 FROM oauth_codes WHERE code_hash = ?`, codeHash,
	).Scan(&c.CodeHash, &c.AppID, &c.UserID, &c.RedirectURI, &c.Scope, &c.CodeChallenge, &c.CodeChallengeMethod, &c.ExpiresAt, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes WHERE code_hash = ?`, codeHash); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &c, nil
}

const oauthTokenColumns = `token_id, app_id, user_id, device_id, access_token_hash, refresh_token_hash, scope, access_expires_at, refresh_expires_at, created_at, revoked_at, last_used_at`

func scanOAuthToken(r rowScanner) (*OAuthToken, error) {
	var t OAuthToken
	var revoked, lastUsed sql.NullString
	if err := r.Scan(&t.TokenID, &t.AppID, &t.UserID, &t.DeviceID, &t.AccessTokenHash, &t.RefreshTokenHash, &t.Scope, &t.AccessExpiresAt, &t.RefreshExpiresAt, &t.CreatedAt, &revoked, &lastUsed); err != nil {
		return nil, err
	}
	t.RevokedAt = nullStr(revoked)
	t.LastUsedAt = nullStr(lastUsed)
	return &t, nil
}

func (s *Store) CreateOAuthToken(ctx context.Context, t *OAuthToken) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO oauth_tokens (token_id, app_id, user_id, device_id, access_token_hash, refresh_token_hash, scope, access_expires_at, refresh_expires_at, created_at, revoked_at, last_used_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.TokenID, t.AppID, t.UserID, t.DeviceID, t.AccessTokenHash, t.RefreshTokenHash, t.Scope,
		t.AccessExpiresAt, t.RefreshExpiresAt, t.CreatedAt, t.RevokedAt, t.LastUsedAt,
	)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetOAuthTokenByAccessHash(ctx context.Context, hash string) (*OAuthToken, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+oauthTokenColumns+` FROM oauth_tokens WHERE access_token_hash = ?`, hash)
	t, err := scanOAuthToken(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return t, nil
}

func (s *Store) GetOAuthTokenByRefreshHash(ctx context.Context, hash string) (*OAuthToken, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+oauthTokenColumns+` FROM oauth_tokens WHERE refresh_token_hash = ?`, hash)
	t, err := scanOAuthToken(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return t, nil
}

func (s *Store) GetOAuthToken(ctx context.Context, tokenID string) (*OAuthToken, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+oauthTokenColumns+` FROM oauth_tokens WHERE token_id = ?`, tokenID)
	t, err := scanOAuthToken(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return t, nil
}

func (s *Store) TouchOAuthToken(ctx context.Context, tokenID, now string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE oauth_tokens SET last_used_at = ? WHERE token_id = ?`, now, tokenID)
	return err
}

func (s *Store) RotateOAuthToken(ctx context.Context, tokenID, oldRefreshHash, newAccessHash, newAccessExp, newRefreshHash, newRefreshExp, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE oauth_tokens SET access_token_hash = ?, access_expires_at = ?, refresh_token_hash = ?, refresh_expires_at = ?, last_used_at = ?
		 WHERE token_id = ? AND revoked_at IS NULL`,
		newAccessHash, newAccessExp, newRefreshHash, newRefreshExp, now, tokenID,
	)
	if err != nil {
		if isUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO oauth_refresh_history (token_hash, token_id, replaced_at) VALUES (?, ?, ?)`,
		oldRefreshHash, tokenID, now,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) OAuthRefreshWasUsed(ctx context.Context, hash string) (string, bool, error) {
	var tokenID string
	err := s.db.QueryRowContext(ctx, `SELECT token_id FROM oauth_refresh_history WHERE token_hash = ?`, hash).Scan(&tokenID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return tokenID, true, nil
}

// RevokeOAuthToken revokes a token pair and its associated device.
func (s *Store) RevokeOAuthToken(ctx context.Context, tokenID, now string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var userID, deviceID string
	err = tx.QueryRowContext(ctx, `SELECT user_id, device_id FROM oauth_tokens WHERE token_id = ?`, tokenID).Scan(&userID, &deviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE token_id = ?`, now, tokenID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE devices SET revoked_at = COALESCE(revoked_at, ?), identity_cert_json = NULL WHERE device_id = ? AND user_id = ?`, now, deviceID, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM key_packages WHERE device_id = ?`, deviceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE device_id = ?`, now, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeOAuthTokenForUser revokes an active token belonging to the given user.
func (s *Store) RevokeOAuthTokenForUser(ctx context.Context, tokenID, userID, now string) error {
	var owner string
	err := s.db.QueryRowContext(ctx, `SELECT user_id FROM oauth_tokens WHERE token_id = ? AND revoked_at IS NULL`, tokenID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.RevokeOAuthToken(ctx, tokenID, now)
}

func (s *Store) ListOAuthTokensByUser(ctx context.Context, userID string) ([]*OAuthToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+oauthTokenColumns+` FROM oauth_tokens WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at DESC, token_id`,
		userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*OAuthToken{}
	for rows.Next() {
		t, err := scanOAuthToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const e2eeTimeLayout = "2006-01-02T15:04:05.000Z"

var (
	ErrRateLimited            = errors.New("store: rate limited")
	ErrKeyPackagesUnavailable = errors.New("store: key packages unavailable")
)

func e2eeTime(t time.Time) string { return t.UTC().Format(e2eeTimeLayout) }

// E2EEDevice is the public device record exposed by E2EE listing endpoints.
type E2EEDevice struct {
	DeviceID            string
	Name                string
	CreatedAt           string
	Revoked             bool
	DeviceKeyID         *string
	IdentityKey         *string
	IdentityCert        *string
	KeyPackageCount     int
	LastResortAvailable bool
}

// SetDeviceKey stores the device's public signing key and mints-assigned key id.
func (s *Store) SetDeviceKey(ctx context.Context, userID, deviceID, keyID, identityKey string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE devices SET device_key_id = ?, device_key = ?, identity_cert_json = NULL WHERE device_id = ? AND user_id = ? AND revoked_at IS NULL`,
		keyID, identityKey, deviceID, userID,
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

// SetDeviceCertificate stores the identity-key cross-signature certificate JSON.
func (s *Store) SetDeviceCertificate(ctx context.Context, userID, deviceID, certJSON string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE devices SET identity_cert_json = ? WHERE device_id = ? AND user_id = ? AND revoked_at IS NULL`,
		certJSON, deviceID, userID,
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

// ListE2EEDevices returns devices with E2EE key metadata and KeyPackage counts.
func (s *Store) ListE2EEDevices(ctx context.Context, userID string) ([]E2EEDevice, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.device_id, d.name, d.created_at, d.revoked_at, d.device_key_id, d.device_key, d.identity_cert_json,
			COALESCE((SELECT COUNT(*) FROM key_packages k WHERE k.device_id = d.device_id AND k.last_resort = 0), 0),
			EXISTS(SELECT 1 FROM key_packages k WHERE k.device_id = d.device_id AND k.last_resort = 1)
		FROM devices d WHERE d.user_id = ? ORDER BY d.created_at, d.device_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []E2EEDevice{}
	for rows.Next() {
		var d E2EEDevice
		var revoked, keyID, key, cert sql.NullString
		var lastResort int
		if err := rows.Scan(&d.DeviceID, &d.Name, &d.CreatedAt, &revoked, &keyID, &key, &cert, &d.KeyPackageCount, &lastResort); err != nil {
			return nil, err
		}
		d.Revoked = revoked.Valid
		d.DeviceKeyID = nullStr(keyID)
		d.IdentityKey = nullStr(key)
		d.IdentityCert = nullStr(cert)
		d.LastResortAvailable = lastResort != 0
		if d.Revoked {
			d.KeyPackageCount = 0
			d.LastResortAvailable = false
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// AddKeyPackages stores one-time KeyPackages and optionally replaces the device's last-resort package.
func (s *Store) AddKeyPackages(ctx context.Context, userID, deviceID string, oneTime []string, lastResort *string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var revoked sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT revoked_at FROM devices WHERE device_id = ? AND user_id = ?`, deviceID, userID).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if revoked.Valid {
		return ErrNotFound
	}
	ts := e2eeTime(now)
	for _, pkg := range oneTime {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO key_packages (device_id, package, last_resort, created_at) VALUES (?, ?, 0, ?)`, deviceID, pkg, ts); err != nil {
			return err
		}
	}
	if lastResort != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM key_packages WHERE device_id = ? AND last_resort = 1`, deviceID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO key_packages (device_id, package, last_resort, created_at) VALUES (?, ?, 1, ?)`, deviceID, *lastResort, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClaimedKeyPackages is the idempotent claim response.
type ClaimedKeyPackages struct {
	ClaimID     string   `json:"claim_id"`
	DeviceID    string   `json:"device_id"`
	KeyPackages []string `json:"key_packages"`
	LastResort  bool     `json:"last_resort"`
}

// ClaimKeyPackages atomically consumes one-time KeyPackages (or falls back to
// the last-resort package), deduplicating by (claimingServer, claimID) for 24h
// and enforcing claim rate limits.
func (s *Store) ClaimKeyPackages(ctx context.Context, claimingServer, targetHandle, userID, claimID, deviceID string, count int, now time.Time) (*ClaimedKeyPackages, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	nowStr := e2eeTime(now)
	cutoff24 := e2eeTime(now.Add(-24 * time.Hour))
	if _, err := tx.ExecContext(ctx, `DELETE FROM e2ee_key_claims WHERE created_at < ?`, cutoff24); err != nil {
		return nil, err
	}
	var existingStatus int
	var existingResp string
	err = tx.QueryRowContext(ctx, `SELECT status, response_json FROM e2ee_key_claims WHERE claiming_server = ? AND claim_id = ?`, claimingServer, claimID).Scan(&existingStatus, &existingResp)
	if err == nil {
		if existingStatus == 200 {
			var out ClaimedKeyPackages
			if jerr := json.Unmarshal([]byte(existingResp), &out); jerr != nil {
				return nil, jerr
			}
			return &out, nil
		}
		return nil, ErrKeyPackagesUnavailable
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	cutoffHour := e2eeTime(now.Add(-time.Hour))
	if _, err := tx.ExecContext(ctx, `DELETE FROM e2ee_claim_rate WHERE claimed_at < ?`, cutoffHour); err != nil {
		return nil, err
	}
	cutoffMin := e2eeTime(now.Add(-time.Minute))
	var byServer, byTarget int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM e2ee_claim_rate WHERE claiming_server = ? AND claimed_at >= ?`, claimingServer, cutoffMin).Scan(&byServer); err != nil {
		return nil, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM e2ee_claim_rate WHERE target_handle = ? AND claimed_at >= ?`, targetHandle, cutoffMin).Scan(&byTarget); err != nil {
		return nil, err
	}
	if byServer >= 10 || byTarget >= 20 {
		return nil, ErrRateLimited
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO e2ee_claim_rate (claiming_server, target_handle, claimed_at) VALUES (?, ?, ?)`, claimingServer, targetHandle, nowStr); err != nil {
		return nil, err
	}

	recordMiss := func() (*ClaimedKeyPackages, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO e2ee_key_claims (claiming_server, claim_id, target_handle, device_id, status, response_json, created_at) VALUES (?, ?, ?, ?, 404, '', ?)`, claimingServer, claimID, targetHandle, deviceID, nowStr); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, ErrKeyPackagesUnavailable
	}

	var revoked sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT revoked_at FROM devices WHERE device_id = ? AND user_id = ?`, deviceID, userID).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && revoked.Valid) {
		return recordMiss()
	}
	if err != nil {
		return nil, err
	}

	rows, err := tx.QueryContext(ctx, `SELECT kp_id, package FROM key_packages WHERE device_id = ? AND last_resort = 0 ORDER BY kp_id LIMIT ?`, deviceID, count)
	if err != nil {
		return nil, err
	}
	var ids []int64
	packages := []string{}
	for rows.Next() {
		var id int64
		var pkg string
		if err := rows.Scan(&id, &pkg); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
		packages = append(packages, pkg)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM key_packages WHERE kp_id = ?`, id); err != nil {
			return nil, err
		}
	}
	lastResort := false
	if len(packages) == 0 {
		var pkg string
		err := tx.QueryRowContext(ctx, `SELECT package FROM key_packages WHERE device_id = ? AND last_resort = 1 LIMIT 1`, deviceID).Scan(&pkg)
		if errors.Is(err, sql.ErrNoRows) {
			return recordMiss()
		}
		if err != nil {
			return nil, err
		}
		packages = append(packages, pkg)
		lastResort = true
	}
	out := &ClaimedKeyPackages{ClaimID: claimID, DeviceID: deviceID, KeyPackages: packages, LastResort: lastResort}
	respJSON, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO e2ee_key_claims (claiming_server, claim_id, target_handle, device_id, status, response_json, created_at) VALUES (?, ?, ?, ?, 200, ?, ?)`,
		claimingServer, claimID, targetHandle, deviceID, string(respJSON), nowStr); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// SequencedEnvelope is the canonical sequencer envelope shape.
type SequencedEnvelope struct {
	EnvelopeID     string   `json:"envelope_id"`
	ConversationID string   `json:"conversation_id"`
	Sequencer      string   `json:"sequencer"`
	EnvelopeSeq    int64    `json:"envelope_seq"`
	Sender         string   `json:"sender"`
	SenderDeviceID string   `json:"sender_device_id"`
	Recipients     []string `json:"recipients"`
	Epoch          int64    `json:"epoch"`
	ContentType    string   `json:"content_type"`
	Ciphertext     string   `json:"ciphertext"`
	CreatedAt      string   `json:"created_at"`
}

func splitHandle(h string) (localpart, server string) {
	if i := strings.LastIndex(h, "@"); i > 0 {
		return h[:i], h[i+1:]
	}
	return h, ""
}

// SequenceEnvelope assigns the next contiguous envelope_seq for the
// conversation, stores the envelope, delivers to local recipients and enqueues
// remote deliveries. It deduplicates by envelope_id.
func (s *Store) SequenceEnvelope(ctx context.Context, env *SequencedEnvelope, now time.Time) (duplicate bool, localStored int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	recipientsJSON, err := json.Marshal(env.Recipients)
	if err != nil {
		return false, 0, err
	}
	var ex SequencedEnvelope
	var exRecipients string
	err = tx.QueryRowContext(ctx, `
		SELECT envelope_id, conversation_id, sequencer, envelope_seq, sender, sender_device_id, recipients_json, epoch, content_type, ciphertext, created_at
		FROM e2ee_envelopes WHERE envelope_id = ?`, env.EnvelopeID).Scan(
		&ex.EnvelopeID, &ex.ConversationID, &ex.Sequencer, &ex.EnvelopeSeq, &ex.Sender, &ex.SenderDeviceID, &exRecipients, &ex.Epoch, &ex.ContentType, &ex.Ciphertext, &ex.CreatedAt)
	if err == nil {
		if ex.ConversationID != env.ConversationID || ex.Sequencer != env.Sequencer || ex.Sender != env.Sender ||
			ex.SenderDeviceID != env.SenderDeviceID || exRecipients != string(recipientsJSON) || ex.Epoch != env.Epoch ||
			ex.ContentType != env.ContentType || ex.Ciphertext != env.Ciphertext {
			return false, 0, ErrConflict
		}
		env.EnvelopeSeq = ex.EnvelopeSeq
		return true, 0, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, 0, err
	}
	var convSeqr string
	var nextSeq int64
	err = tx.QueryRowContext(ctx, `SELECT sequencer, next_seq FROM e2ee_conversations WHERE conversation_id = ?`, env.ConversationID).Scan(&convSeqr, &nextSeq)
	nowStr := e2eeTime(now)
	if errors.Is(err, sql.ErrNoRows) {
		convSeqr = env.Sequencer
		nextSeq = 1
		if _, err := tx.ExecContext(ctx, `INSERT INTO e2ee_conversations (conversation_id, sequencer, next_seq, created_at) VALUES (?, ?, 1, ?)`, env.ConversationID, env.Sequencer, nowStr); err != nil {
			return false, 0, err
		}
	} else if err != nil {
		return false, 0, err
	} else if convSeqr != env.Sequencer {
		return false, 0, ErrConflict
	}
	env.EnvelopeSeq = nextSeq
	if _, err := tx.ExecContext(ctx, `UPDATE e2ee_conversations SET next_seq = ? WHERE conversation_id = ?`, nextSeq+1, env.ConversationID); err != nil {
		return false, 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO e2ee_envelopes (envelope_id, conversation_id, sequencer, envelope_seq, sender, sender_device_id, recipients_json, epoch, content_type, ciphertext, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		env.EnvelopeID, env.ConversationID, env.Sequencer, env.EnvelopeSeq, env.Sender, env.SenderDeviceID, string(recipientsJSON), env.Epoch, env.ContentType, env.Ciphertext, env.CreatedAt); err != nil {
		return false, 0, err
	}
	// Group recipients by home server.
	local := []string{}
	remote := map[string][]string{}
	for _, r := range env.Recipients {
		_, srv := splitHandle(r)
		if srv == env.Sequencer {
			local = append(local, r)
		} else if srv != "" {
			remote[srv] = append(remote[srv], r)
		}
	}
	if len(local) > 0 {
		localEnv := *env
		localEnv.Recipients = local
		stored, _, derr := deliverEnvelopeLocalRowsTx(ctx, tx, &localEnv, env.Sequencer, now)
		if derr != nil {
			return false, 0, derr
		}
		localStored = stored
		if stored > 0 {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO e2ee_local_deliveries (envelope_id, received_at) VALUES (?, ?)`, env.EnvelopeID, nowStr); err != nil {
				return false, 0, err
			}
		}
	}
	for dest, recips := range remote {
		rj, _ := json.Marshal(recips)
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO e2ee_deliveries (envelope_id, destination, recipients_json, status, attempts, next_attempt_at, last_error, created_at)
			VALUES (?, ?, ?, 'pending', 0, ?, '', ?)`, env.EnvelopeID, dest, string(rj), nowStr, nowStr); err != nil {
			return false, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, 0, err
	}
	return false, localStored, nil
}

func deliverEnvelopeLocalRowsTx(ctx context.Context, tx *sql.Tx, env *SequencedEnvelope, serverName string, now time.Time) (stored, blocked int, err error) {
	nowStr := e2eeTime(now)
	envelopeJSON, err := json.Marshal(env)
	if err != nil {
		return 0, 0, err
	}
	for _, recipient := range env.Recipients {
		localpart, srv := splitHandle(recipient)
		if srv != serverName {
			continue
		}
		var userID, policy string
		var deleted sql.NullString
		uerr := tx.QueryRowContext(ctx, `SELECT user_id, dm_policy, deleted_at FROM users WHERE localpart = ?`, localpart).Scan(&userID, &policy, &deleted)
		if errors.Is(uerr, sql.ErrNoRows) || (uerr == nil && deleted.Valid) {
			blocked++
			continue
		}
		if uerr != nil {
			return 0, 0, uerr
		}
		recipientHandle := localpart + "@" + serverName
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM e2ee_peer_block WHERE recipient_handle = ? AND peer_handle = ?`, recipientHandle, env.Sender).Scan(&n); err != nil {
			return 0, 0, err
		}
		if n > 0 {
			blocked++
			continue
		}
		known := false
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM e2ee_peer_allow WHERE recipient_handle = ? AND peer_handle = ?`, recipientHandle, env.Sender).Scan(&n); err != nil {
			return 0, 0, err
		}
		if n > 0 {
			known = true
		}
		if !known {
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM e2ee_outbound_peers WHERE sender_handle = ? AND peer_handle = ?`, recipientHandle, env.Sender).Scan(&n); err != nil {
				return 0, 0, err
			}
			known = n > 0
		}
		if policy == "closed" && !known {
			blocked++
			continue
		}
		status := "mailbox"
		expires := now.Add(30 * 24 * time.Hour)
		if policy == "requests" && !known {
			status = "request"
			expires = now.Add(14 * 24 * time.Hour)
		}
		res, ierr := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO e2ee_mailbox (recipient_handle, sender_handle, envelope_id, envelope_json, status, received_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			recipientHandle, env.Sender, env.EnvelopeID, string(envelopeJSON), status, nowStr, e2eeTime(expires))
		if ierr != nil {
			return 0, 0, ierr
		}
		if aff, _ := res.RowsAffected(); aff > 0 {
			stored++
		}
	}
	return stored, blocked, nil
}

// DeliverEnvelopeLocally stores an envelope delivered by its sequencer to
// local recipients, enforcing dm_policy, request quarantine and blocklists.
func (s *Store) DeliverEnvelopeLocally(ctx context.Context, env *SequencedEnvelope, serverName string, now time.Time) (stored int, duplicate bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var cnt int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM e2ee_local_deliveries WHERE envelope_id = ?`, env.EnvelopeID).Scan(&cnt); err != nil {
		return 0, false, err
	}
	if cnt > 0 {
		return 0, true, nil
	}
	stored, _, err = deliverEnvelopeLocalRowsTx(ctx, tx, env, serverName, now)
	if err != nil {
		return 0, false, err
	}
	if stored > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO e2ee_local_deliveries (envelope_id, received_at) VALUES (?, ?)`, env.EnvelopeID, e2eeTime(now)); err != nil {
			return 0, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return stored, false, nil
}

// MailboxRow is one accepted inbound envelope for a local user.
type MailboxRow struct {
	ID           int64
	EnvelopeJSON string
}

// ListMailbox returns accepted mailbox envelopes newer than afterID, in insertion order.
func (s *Store) ListMailbox(ctx context.Context, recipientHandle string, afterID int64, limit int, now time.Time) ([]MailboxRow, error) {
	nowStr := e2eeTime(now)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM e2ee_mailbox WHERE expires_at <= ?`, nowStr); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, envelope_json FROM e2ee_mailbox
		WHERE recipient_handle = ? AND status = 'mailbox' AND id > ? AND expires_at > ?
		ORDER BY id LIMIT ?`, recipientHandle, afterID, nowStr, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MailboxRow{}
	for rows.Next() {
		var r MailboxRow
		if err := rows.Scan(&r.ID, &r.EnvelopeJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AckMailboxEnvelopes records per-device acknowledgements and deletes
// envelopes once every active device of the user has acknowledged them.
func (s *Store) AckMailboxEnvelopes(ctx context.Context, userID, recipientHandle, deviceID string, envelopeIDs []string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	nowStr := e2eeTime(now)
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE user_id = ? AND revoked_at IS NULL`, userID).Scan(&active); err != nil {
		return err
	}
	for _, eid := range envelopeIDs {
		var mailboxID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM e2ee_mailbox WHERE recipient_handle = ? AND envelope_id = ? AND status = 'mailbox'`, recipientHandle, eid).Scan(&mailboxID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO e2ee_acks (mailbox_id, device_id, acked_at) VALUES (?, ?, ?)`, mailboxID, deviceID, nowStr); err != nil {
			return err
		}
		var acked int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM e2ee_acks a JOIN devices d ON d.device_id = a.device_id
			WHERE a.mailbox_id = ? AND d.user_id = ? AND d.revoked_at IS NULL`, mailboxID, userID).Scan(&acked); err != nil {
			return err
		}
		if active > 0 && acked >= active {
			if _, err := tx.ExecContext(ctx, `DELETE FROM e2ee_mailbox WHERE id = ?`, mailboxID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// RequestSummary is a quarantined DM request sender summary.
type RequestSummary struct {
	Handle, SenderServer string
	EnvelopeCount        int
	FirstReceivedAt      string
}

// ListE2EERequests lists quarantined senders for a recipient.
func (s *Store) ListE2EERequests(ctx context.Context, recipientHandle string) ([]RequestSummary, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sender_handle, COUNT(*), MIN(received_at) FROM e2ee_mailbox
		WHERE recipient_handle = ? AND status = 'request'
		GROUP BY sender_handle ORDER BY MIN(received_at)`, recipientHandle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RequestSummary{}
	for rows.Next() {
		var r RequestSummary
		if err := rows.Scan(&r.Handle, &r.EnvelopeCount, &r.FirstReceivedAt); err != nil {
			return nil, err
		}
		_, r.SenderServer = splitHandle(r.Handle)
		out = append(out, r)
	}
	return out, rows.Err()
}

// AcceptRequest moves quarantined envelopes from senderHandle to the mailbox and allowlists it.
func (s *Store) AcceptRequest(ctx context.Context, recipientHandle, senderHandle string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	nowStr := e2eeTime(now)
	if _, err := tx.ExecContext(ctx, `
		UPDATE e2ee_mailbox SET status = 'mailbox', expires_at = ?
		WHERE recipient_handle = ? AND sender_handle = ? AND status = 'request'`, e2eeTime(now.Add(30*24*time.Hour)), recipientHandle, senderHandle); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO e2ee_peer_allow (recipient_handle, peer_handle, created_at) VALUES (?, ?, ?)`, recipientHandle, senderHandle, nowStr); err != nil {
		return err
	}
	return tx.Commit()
}

// RejectRequest deletes quarantined envelopes from senderHandle and blocks it.
func (s *Store) RejectRequest(ctx context.Context, recipientHandle, senderHandle string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	nowStr := e2eeTime(now)
	if _, err := tx.ExecContext(ctx, `DELETE FROM e2ee_mailbox WHERE recipient_handle = ? AND sender_handle = ? AND status = 'request'`, recipientHandle, senderHandle); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO e2ee_peer_block (recipient_handle, peer_handle, created_at) VALUES (?, ?, ?)`, recipientHandle, senderHandle, nowStr); err != nil {
		return err
	}
	return tx.Commit()
}

// SetPeerBlock inserts or removes a peer blocklist entry.
func (s *Store) SetPeerBlock(ctx context.Context, recipientHandle, peerHandle string, blocked bool, now time.Time) error {
	if blocked {
		_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO e2ee_peer_block (recipient_handle, peer_handle, created_at) VALUES (?, ?, ?)`, recipientHandle, peerHandle, e2eeTime(now))
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM e2ee_peer_block WHERE recipient_handle = ? AND peer_handle = ?`, recipientHandle, peerHandle)
	return err
}

// RecordOutboundPeers records that a local user has written to the given peers.
func (s *Store) RecordOutboundPeers(ctx context.Context, senderHandle string, recipients []string, now time.Time) error {
	ts := e2eeTime(now)
	for _, peer := range recipients {
		if peer == senderHandle || peer == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO e2ee_outbound_peers (sender_handle, peer_handle, created_at) VALUES (?, ?, ?)`, senderHandle, peer, ts); err != nil {
			return err
		}
	}
	return nil
}

// E2EEDelivery is a pending sequencer → recipient-server fan-out job.
type E2EEDelivery struct {
	ID             int64
	EnvelopeID     string
	Destination    string
	RecipientsJSON string
	Attempts       int
	CreatedAt      string
	NextAttemptAt  string
}

// ListPendingE2EEDeliveries returns due sequencer fan-out deliveries.
func (s *Store) ListPendingE2EEDeliveries(ctx context.Context, now time.Time, limit int) ([]E2EEDelivery, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, envelope_id, destination, recipients_json, attempts, created_at, next_attempt_at
		FROM e2ee_deliveries WHERE status = 'pending' AND next_attempt_at <= ?
		ORDER BY id LIMIT ?`, e2eeTime(now), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []E2EEDelivery{}
	for rows.Next() {
		var d E2EEDelivery
		if err := rows.Scan(&d.ID, &d.EnvelopeID, &d.Destination, &d.RecipientsJSON, &d.Attempts, &d.CreatedAt, &d.NextAttemptAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetEnvelopeByID loads a sequenced envelope.
func (s *Store) GetEnvelopeByID(ctx context.Context, envelopeID string) (*SequencedEnvelope, error) {
	var env SequencedEnvelope
	var recipientsJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT envelope_id, conversation_id, sequencer, envelope_seq, sender, sender_device_id, recipients_json, epoch, content_type, ciphertext, created_at
		FROM e2ee_envelopes WHERE envelope_id = ?`, envelopeID).Scan(
		&env.EnvelopeID, &env.ConversationID, &env.Sequencer, &env.EnvelopeSeq, &env.Sender, &env.SenderDeviceID, &recipientsJSON, &env.Epoch, &env.ContentType, &env.Ciphertext, &env.CreatedAt)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	if err := json.Unmarshal([]byte(recipientsJSON), &env.Recipients); err != nil {
		return nil, err
	}
	return &env, nil
}

// MarkE2EEDeliveryDone marks a fan-out delivery as completed.
func (s *Store) MarkE2EEDeliveryDone(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE e2ee_deliveries SET status = 'done', last_error = '' WHERE id = ?`, id)
	return err
}

// MarkE2EEDeliveryFailed marks a fan-out delivery as permanently failed.
func (s *Store) MarkE2EEDeliveryFailed(ctx context.Context, id int64, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE e2ee_deliveries SET status = 'failed', last_error = ? WHERE id = ?`, reason, id)
	return err
}

// MarkE2EEDeliveryRetry schedules a retry for a fan-out delivery.
func (s *Store) MarkE2EEDeliveryRetry(ctx context.Context, id int64, attempts int, next time.Time, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE e2ee_deliveries SET attempts = ?, next_attempt_at = ?, last_error = ? WHERE id = ?`, attempts, e2eeTime(next), reason, id)
	return err
}

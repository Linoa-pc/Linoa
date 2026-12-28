// Package store is the SQLite-backed persistence layer for Linoa Server.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound = errors.New("store: not found")
	ErrConflict = errors.New("store: conflict")
)

type Store struct {
	db *sql.DB
}

// Open opens (creating if necessary) the SQLite database at path and applies migrations.
func Open(path string) (*Store, error) {
	var dsn string
	if path == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=foreign_keys(1)"
	} else {
		dsn = "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.ensureOriginState(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the underlying handle for tests and future packages.
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		return fmt.Errorf("store: create migrations table: %w", err)
	}
	current := 0
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("store: read migration version: %w", err)
	}
	for i := current; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return fmt.Errorf("store: begin migration %d: %w", i+1, err)
		}
		for _, stmt := range migrations[i] {
			if _, err := tx.Exec(stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: migration %d: %w", i+1, err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version) VALUES (?)`, i+1); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: record migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit migration %d: %w", i+1, err)
		}
	}
	return nil
}

func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToUpper(err.Error()), "UNIQUE CONSTRAINT FAILED")
}

func nullStr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func errOrNotFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

var migrations = [][]string{
	// Version 1: users, devices, sessions
	{
		`CREATE TABLE users (
			user_id TEXT PRIMARY KEY,
			localpart TEXT NOT NULL UNIQUE,
			display_name TEXT NOT NULL,
			bio TEXT NOT NULL DEFAULT '',
			avatar_json TEXT,
			identity_key_json TEXT,
			dm_policy TEXT NOT NULL DEFAULT 'open',
			email TEXT,
			email_verified INTEGER NOT NULL DEFAULT 0,
			password_hash TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE devices (
			device_id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			created_at TEXT NOT NULL,
			revoked_at TEXT
		)`,
		`CREATE INDEX idx_devices_user ON devices(user_id)`,
		`CREATE TABLE sessions (
			session_id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			device_id TEXT NOT NULL REFERENCES devices(device_id) ON DELETE CASCADE,
			created_at TEXT NOT NULL,
			revoked_at TEXT,
			access_token_hash TEXT NOT NULL UNIQUE,
			access_expires_at TEXT NOT NULL,
			refresh_token_hash TEXT NOT NULL UNIQUE,
			refresh_expires_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_sessions_user ON sessions(user_id)`,
		`CREATE INDEX idx_sessions_device ON sessions(device_id)`,
		`CREATE TABLE refresh_token_history (
			token_hash TEXT PRIMARY KEY,
			session_id TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
			replaced_at TEXT NOT NULL
		)`,
	},
	// Version 2: communities, roles, channels, members, bans, events, origin state, read states
	{
		`CREATE TABLE communities (
			community_id TEXT PRIMARY KEY,
			localpart TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			icon_json TEXT,
			visibility TEXT NOT NULL DEFAULT 'public',
			join_policy TEXT NOT NULL DEFAULT 'invite',
			owner_handle TEXT NOT NULL,
			history_floor_seq INTEGER NOT NULL DEFAULT 0,
			latest_seq INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE roles (
			role_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL REFERENCES communities(community_id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			color TEXT,
			position INTEGER NOT NULL DEFAULT 0,
			permissions_json TEXT NOT NULL DEFAULT '[]',
			mentionable INTEGER NOT NULL DEFAULT 1,
			is_everyone INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_roles_community ON roles(community_id)`,
		`CREATE TABLE channels (
			channel_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL REFERENCES communities(community_id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			topic TEXT,
			category TEXT,
			position INTEGER NOT NULL DEFAULT 0,
			visibility TEXT NOT NULL DEFAULT 'public',
			allowed_roles_json TEXT NOT NULL DEFAULT '[]',
			overrides_json TEXT NOT NULL DEFAULT '[]',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_channels_community ON channels(community_id)`,
		`CREATE TABLE members (
			community_id TEXT NOT NULL REFERENCES communities(community_id) ON DELETE CASCADE,
			user_handle TEXT NOT NULL,
			user_id TEXT,
			display_name TEXT NOT NULL DEFAULT '',
			avatar_json TEXT,
			roles_json TEXT NOT NULL DEFAULT '[]',
			joined_at TEXT NOT NULL,
			timed_out_until TEXT,
			PRIMARY KEY (community_id, user_handle)
		)`,
		`CREATE TABLE bans (
			community_id TEXT NOT NULL REFERENCES communities(community_id) ON DELETE CASCADE,
			user_handle TEXT NOT NULL,
			reason TEXT,
			created_at TEXT NOT NULL,
			PRIMARY KEY (community_id, user_handle)
		)`,
		`CREATE TABLE events (
			event_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL REFERENCES communities(community_id) ON DELETE CASCADE,
			seq INTEGER NOT NULL,
			type TEXT NOT NULL,
			actor TEXT NOT NULL,
			origin_server TEXT NOT NULL,
			origin_epoch TEXT NOT NULL,
			origin_seq INTEGER NOT NULL,
			channel_id TEXT,
			created_at TEXT NOT NULL,
			payload_json TEXT NOT NULL,
			payload_sha256 TEXT NOT NULL,
			origin_signature_json TEXT NOT NULL,
			actor_signature_json TEXT,
			signatures_json TEXT NOT NULL,
			UNIQUE (community_id, seq),
			UNIQUE (origin_server, origin_epoch, origin_seq)
		)`,
		`CREATE INDEX idx_events_community_seq ON events(community_id, seq)`,
		`CREATE INDEX idx_events_channel_seq ON events(community_id, channel_id, seq)`,
		`CREATE TABLE origin_state (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			epoch TEXT NOT NULL,
			next_seq INTEGER NOT NULL
		)`,
		`CREATE TABLE read_states (
			user_id TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			last_read_seq INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (user_id, channel_id)
		)`,
	},
	// Version 3: server administration and first-run setup
	{
		`ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE server_settings (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			display_name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			registration_mode TEXT NOT NULL DEFAULT 'open',
			directory_enabled INTEGER NOT NULL DEFAULT 1,
			setup_completed INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
	},
	// Version 4: idempotency keys, invites, join requests, attachments
	{
		`CREATE TABLE idempotency_keys (
			actor TEXT NOT NULL,
			key TEXT NOT NULL,
			method TEXT NOT NULL,
			path TEXT NOT NULL,
			request_hash TEXT NOT NULL,
			status INTEGER NOT NULL DEFAULT 0,
			response_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			PRIMARY KEY (actor, key)
		)`,
		`CREATE TABLE invites (
			invite_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL REFERENCES communities(community_id) ON DELETE CASCADE,
			code TEXT NOT NULL UNIQUE,
			creator_handle TEXT NOT NULL,
			max_uses INTEGER,
			uses INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT,
			revoked_at TEXT,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_invites_community ON invites(community_id)`,
		`CREATE TABLE join_requests (
			request_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL REFERENCES communities(community_id) ON DELETE CASCADE,
			user_handle TEXT NOT NULL,
			user_id TEXT,
			display_name TEXT NOT NULL DEFAULT '',
			avatar_json TEXT,
			message TEXT,
			status TEXT NOT NULL DEFAULT 'pending',
			created_at TEXT NOT NULL,
			resolved_at TEXT,
			resolved_by TEXT
		)`,
		`CREATE INDEX idx_join_requests_community ON join_requests(community_id, status)`,
		`CREATE TABLE attachments (
			attachment_id TEXT PRIMARY KEY,
			uploader_handle TEXT NOT NULL,
			filename TEXT NOT NULL,
			content_type TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			community_id TEXT,
			message_event_id TEXT,
			created_at TEXT NOT NULL,
			expires_at TEXT
		)`,
	},
	// Version 5: account security (deletion, recovery codes, TOTP MFA) and community settings
	{
		`ALTER TABLE users ADD COLUMN deleted_at TEXT`,
		`CREATE TABLE recovery_codes (
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			code_hash TEXT NOT NULL,
			created_at TEXT NOT NULL,
			used_at TEXT,
			PRIMARY KEY (user_id, code_hash)
		)`,
		`CREATE TABLE user_mfa (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			totp_secret TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			enabled_at TEXT
		)`,
		`CREATE TABLE mfa_challenges (
			token_hash TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			device_id TEXT,
			device_name TEXT,
			created_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			used_at TEXT
		)`,
	},
	// Version 6: federation (remote authority host + delivery outbox)
	{
		`ALTER TABLE communities ADD COLUMN authority_host TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE federation_deliveries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			community_id TEXT NOT NULL,
			event_id TEXT NOT NULL,
			target_server TEXT NOT NULL,
			created_at TEXT NOT NULL,
			next_attempt_at TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			UNIQUE (event_id, target_server)
		)`,
		`CREATE INDEX idx_federation_deliveries_due ON federation_deliveries(next_attempt_at)`,
	},
	// Version 7: E2EE (MLS) relay profile — device keys, KeyPackages, envelopes, sequencer, mailbox, DM consent
	{
		`ALTER TABLE devices ADD COLUMN device_key_id TEXT`,
		`ALTER TABLE devices ADD COLUMN device_key TEXT`,
		`ALTER TABLE devices ADD COLUMN identity_cert_json TEXT`,
		`CREATE TABLE key_packages (
			kp_id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL REFERENCES devices(device_id) ON DELETE CASCADE,
			package TEXT NOT NULL,
			last_resort INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			UNIQUE (device_id, package)
		)`,
		`CREATE INDEX idx_key_packages_device ON key_packages(device_id, last_resort)`,
		`CREATE TABLE e2ee_key_claims (
			claiming_server TEXT NOT NULL,
			claim_id TEXT NOT NULL,
			target_handle TEXT NOT NULL,
			device_id TEXT NOT NULL,
			status INTEGER NOT NULL,
			response_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			PRIMARY KEY (claiming_server, claim_id)
		)`,
		`CREATE INDEX idx_e2ee_claim_target ON e2ee_key_claims(target_handle, created_at)`,
		`CREATE TABLE e2ee_claim_rate (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			claiming_server TEXT NOT NULL,
			target_handle TEXT NOT NULL,
			claimed_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_e2ee_claim_rate_time ON e2ee_claim_rate(claimed_at)`,
		`CREATE TABLE e2ee_conversations (
			conversation_id TEXT PRIMARY KEY,
			sequencer TEXT NOT NULL,
			next_seq INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE e2ee_envelopes (
			envelope_id TEXT PRIMARY KEY,
			conversation_id TEXT NOT NULL,
			sequencer TEXT NOT NULL,
			envelope_seq INTEGER NOT NULL,
			sender TEXT NOT NULL,
			sender_device_id TEXT NOT NULL,
			recipients_json TEXT NOT NULL,
			epoch INTEGER NOT NULL,
			content_type TEXT NOT NULL,
			ciphertext TEXT NOT NULL,
			created_at TEXT NOT NULL,
			UNIQUE (conversation_id, envelope_seq)
		)`,
		`CREATE INDEX idx_e2ee_envelopes_conv ON e2ee_envelopes(conversation_id, envelope_seq)`,
		`CREATE TABLE e2ee_deliveries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			envelope_id TEXT NOT NULL REFERENCES e2ee_envelopes(envelope_id) ON DELETE CASCADE,
			destination TEXT NOT NULL,
			recipients_json TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			attempts INTEGER NOT NULL DEFAULT 0,
			next_attempt_at TEXT NOT NULL,
			last_error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			UNIQUE (envelope_id, destination)
		)`,
		`CREATE INDEX idx_e2ee_deliveries_due ON e2ee_deliveries(status, next_attempt_at)`,
		`CREATE TABLE e2ee_mailbox (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			recipient_handle TEXT NOT NULL,
			sender_handle TEXT NOT NULL,
			envelope_id TEXT NOT NULL,
			envelope_json TEXT NOT NULL,
			status TEXT NOT NULL,
			received_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			UNIQUE (recipient_handle, envelope_id)
		)`,
		`CREATE INDEX idx_e2ee_mailbox_recipient ON e2ee_mailbox(recipient_handle, status, id)`,
		`CREATE INDEX idx_e2ee_mailbox_envelope ON e2ee_mailbox(envelope_id)`,
		`CREATE TABLE e2ee_acks (
			mailbox_id INTEGER NOT NULL REFERENCES e2ee_mailbox(id) ON DELETE CASCADE,
			device_id TEXT NOT NULL,
			acked_at TEXT NOT NULL,
			PRIMARY KEY (mailbox_id, device_id)
		)`,
		`CREATE TABLE e2ee_local_deliveries (
			envelope_id TEXT PRIMARY KEY,
			received_at TEXT NOT NULL
		)`,
		`CREATE TABLE e2ee_peer_allow (
			recipient_handle TEXT NOT NULL,
			peer_handle TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (recipient_handle, peer_handle)
		)`,
		`CREATE TABLE e2ee_peer_block (
			recipient_handle TEXT NOT NULL,
			peer_handle TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (recipient_handle, peer_handle)
		)`,
		`CREATE TABLE e2ee_outbound_peers (
			sender_handle TEXT NOT NULL,
			peer_handle TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (sender_handle, peer_handle)
		)`,
	},
	// Version 8: server registration invites
	{
		`CREATE TABLE server_invites (
			invite_id TEXT PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			creator_user_id TEXT,
			creator_handle TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			max_uses INTEGER,
			uses INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT,
			revoked_at TEXT,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_server_invites_created ON server_invites(created_at DESC)`,
	},
	// Version 9: push notification subscriptions
	{
		`CREATE TABLE push_subscriptions (
			subscription_id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			device_id TEXT NOT NULL,
			provider TEXT NOT NULL,
			endpoint TEXT NOT NULL,
			p256dh TEXT NOT NULL DEFAULT '',
			auth TEXT NOT NULL DEFAULT '',
			token TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE (user_id, device_id, endpoint)
		)`,
		`CREATE INDEX idx_push_subscriptions_user ON push_subscriptions(user_id)`,
	},
	// Version 10: federation blocklist
	{
		`CREATE TABLE federation_blocks (
			server TEXT PRIMARY KEY,
			reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
	},
	// Version 11: host migration (authority transfer)
	{
		`ALTER TABLE communities ADD COLUMN migrated_from TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE communities ADD COLUMN frozen INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE community_migrations (
			community_id TEXT PRIMARY KEY,
			from_host TEXT NOT NULL,
			new_host TEXT NOT NULL,
			old_handle TEXT NOT NULL,
			old_localpart TEXT NOT NULL DEFAULT '',
			new_handle TEXT NOT NULL,
			new_localpart TEXT NOT NULL,
			last_seq_before INTEGER NOT NULL,
			last_event_id_before TEXT NOT NULL,
			accept_signature_json TEXT NOT NULL DEFAULT '',
			commit_event_id TEXT NOT NULL DEFAULT '',
			export_json TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'frozen',
			last_error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			completed_at TEXT
		)`,
		`CREATE INDEX idx_community_migrations_old ON community_migrations(from_host, old_localpart)`,
	},
	// Version 12: E2EE DM encrypted attachment blobs (opaque ciphertext)
	{
		`CREATE TABLE e2ee_attachments (
			attachment_id TEXT PRIMARY KEY,
			uploader_handle TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			created_at TEXT NOT NULL,
			expires_at TEXT
		)`,
	},
	// Version 13: client-side-encrypted E2EE key/history backup blobs
	{
		`CREATE TABLE e2ee_backups (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			payload BLOB NOT NULL,
			size_bytes INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			kdf TEXT NOT NULL,
			iterations INTEGER NOT NULL,
			format_version INTEGER NOT NULL,
			updated_at TEXT NOT NULL
		)`,
	},
	// Version 14: server-synced notification preferences
	{
		`CREATE TABLE notification_prefs (
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			scope TEXT NOT NULL,
			target_id TEXT NOT NULL,
			level TEXT NOT NULL,
			PRIMARY KEY (user_id, scope, target_id)
		)`,
	},
	// Version 15: admin audit log
	{
		`CREATE TABLE audit_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			actor_user_id TEXT NOT NULL DEFAULT '',
			actor_handle TEXT NOT NULL,
			action TEXT NOT NULL,
			target TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_audit_logs_created ON audit_logs(created_at DESC, id DESC)`,
	},
	// Version 16: per-user saved messages (bookmarks)
	{
		`CREATE TABLE bookmarks (
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			event_id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (user_id, event_id)
		)`,
		`CREATE INDEX idx_bookmarks_user_created ON bookmarks(user_id, created_at DESC)`,
	},
	// Version 17: moderation reports
	{
		`CREATE TABLE message_reports (
			report_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			message_event_id TEXT NOT NULL,
			reporter_handle TEXT NOT NULL,
			reason TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'open',
			created_at TEXT NOT NULL,
			resolved_by TEXT,
			resolved_at TEXT,
			resolution_note TEXT,
			UNIQUE (community_id, message_event_id, reporter_handle)
		)`,
		`CREATE INDEX idx_message_reports_community_status ON message_reports(community_id, status, created_at DESC)`,
	},
	// Version 18: notification quiet hours
	{
		`CREATE TABLE notification_settings (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			quiet_hours_json TEXT NOT NULL DEFAULT '{}'
		)`,
	},
	// Version 19: incoming webhooks
	{
		`CREATE TABLE webhooks (
			webhook_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			name TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,
			created_by TEXT NOT NULL,
			created_at TEXT NOT NULL,
			revoked_at TEXT
		)`,
		`CREATE INDEX idx_webhooks_community ON webhooks(community_id, created_at DESC)`,
		`CREATE INDEX idx_webhooks_token ON webhooks(token_hash)`,
	},
	// Version 20: outgoing webhooks
	{
		`CREATE TABLE outbound_webhooks (
			webhook_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			name TEXT NOT NULL,
			url TEXT NOT NULL,
			secret TEXT NOT NULL,
			created_by TEXT NOT NULL,
			created_at TEXT NOT NULL,
			revoked_at TEXT
		)`,
		`CREATE INDEX idx_outbound_webhooks_community ON outbound_webhooks(community_id, created_at DESC)`,
		`CREATE INDEX idx_outbound_webhooks_channel ON outbound_webhooks(community_id, channel_id)`,
		`CREATE TABLE outbound_webhook_deliveries (
			delivery_id TEXT PRIMARY KEY,
			webhook_id TEXT NOT NULL,
			event_id TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			next_attempt_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			UNIQUE (webhook_id, event_id)
		)`,
		`CREATE INDEX idx_outbound_deliveries_due ON outbound_webhook_deliveries(next_attempt_at)`,
	},
	// Version 21: proof-of-work registration protection
	{
		`ALTER TABLE server_settings ADD COLUMN pow_enabled INTEGER NOT NULL DEFAULT 0`,
	},
	// Version 22: email verification
	{
		`ALTER TABLE server_settings ADD COLUMN email_verification_required INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE email_verifications (
			user_id TEXT PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
			email TEXT NOT NULL,
			code_hash TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
	},
	// Version 23: bot accounts
	{
		`ALTER TABLE users ADD COLUMN is_bot INTEGER NOT NULL DEFAULT 0`,
	},
	// Version 24: bot slash commands
	{
		`CREATE TABLE bot_commands (
			command_id TEXT PRIMARY KEY,
			bot_user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			description TEXT NOT NULL,
			args_hint TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE (bot_user_id, name)
		)`,
		`CREATE INDEX idx_bot_commands_bot ON bot_commands(bot_user_id)`,
	},
	// Version 25: signed community checkpoints and equivocation proofs
	{
		`CREATE TABLE community_checkpoints (
			checkpoint_hash TEXT PRIMARY KEY,
			community_id TEXT NOT NULL,
			signer TEXT NOT NULL,
			key_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			event_id TEXT NOT NULL,
			event_hash TEXT NOT NULL,
			created_at TEXT NOT NULL,
			checkpoint_json TEXT NOT NULL,
			source_server TEXT NOT NULL,
			observed_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_checkpoints_lookup ON community_checkpoints(community_id, signer, seq)`,
		`CREATE INDEX idx_checkpoints_community ON community_checkpoints(community_id, observed_at DESC)`,
		`CREATE TABLE equivocation_proofs (
			proof_id TEXT PRIMARY KEY,
			community_id TEXT NOT NULL,
			host TEXT NOT NULL,
			seq INTEGER NOT NULL,
			event_id_a TEXT NOT NULL,
			event_hash_a TEXT NOT NULL,
			event_id_b TEXT NOT NULL,
			event_hash_b TEXT NOT NULL,
			checkpoint_a_json TEXT NOT NULL,
			checkpoint_b_json TEXT NOT NULL,
			detected_at TEXT NOT NULL,
			source_server TEXT NOT NULL
		)`,
		`CREATE INDEX idx_equivocation_community ON equivocation_proofs(community_id, detected_at DESC)`,
	},
	// Version 26: OAuth 2.0 third-party app connections (PKCE)
	{
		`CREATE TABLE oauth_apps (
			app_id TEXT PRIMARY KEY,
			owner_user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			client_id TEXT NOT NULL UNIQUE,
			client_secret_hash TEXT,
			redirect_uris_json TEXT NOT NULL,
			scopes_json TEXT NOT NULL,
			created_at TEXT NOT NULL,
			revoked_at TEXT
		)`,
		`CREATE INDEX idx_oauth_apps_owner ON oauth_apps(owner_user_id)`,
		`CREATE TABLE oauth_codes (
			code_hash TEXT PRIMARY KEY,
			app_id TEXT NOT NULL REFERENCES oauth_apps(app_id) ON DELETE CASCADE,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			redirect_uri TEXT NOT NULL,
			scope TEXT NOT NULL,
			code_challenge TEXT NOT NULL,
			code_challenge_method TEXT NOT NULL DEFAULT 'S256',
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_oauth_codes_app ON oauth_codes(app_id)`,
		`CREATE TABLE oauth_tokens (
			token_id TEXT PRIMARY KEY,
			app_id TEXT NOT NULL REFERENCES oauth_apps(app_id) ON DELETE CASCADE,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			device_id TEXT NOT NULL,
			access_token_hash TEXT NOT NULL UNIQUE,
			refresh_token_hash TEXT NOT NULL UNIQUE,
			scope TEXT NOT NULL,
			access_expires_at TEXT NOT NULL,
			refresh_expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			revoked_at TEXT,
			last_used_at TEXT
		)`,
		`CREATE INDEX idx_oauth_tokens_app ON oauth_tokens(app_id, user_id)`,
		`CREATE INDEX idx_oauth_tokens_user ON oauth_tokens(user_id, created_at DESC)`,
		`CREATE TABLE oauth_refresh_history (
			token_hash TEXT PRIMARY KEY,
			token_id TEXT NOT NULL REFERENCES oauth_tokens(token_id) ON DELETE CASCADE,
			replaced_at TEXT NOT NULL
		)`,
	},
	// Version 27: channel slow mode and message throttling lookup
	{
		`ALTER TABLE channels ADD COLUMN slowmode_seconds INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX idx_events_channel_actor_seq ON events(channel_id, actor, seq)`,
		`CREATE TABLE scheduled_messages (
			schedule_id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			actor_handle TEXT NOT NULL,
			channel_id TEXT NOT NULL REFERENCES channels(channel_id) ON DELETE CASCADE,
			community_id TEXT NOT NULL,
			request_json TEXT NOT NULL,
			scheduled_for TEXT NOT NULL,
			created_at TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			last_attempt_at TEXT
		)`,
		`CREATE INDEX idx_scheduled_messages_due ON scheduled_messages(scheduled_for)`,
		`CREATE INDEX idx_scheduled_messages_user ON scheduled_messages(user_id, scheduled_for)`,
	},
	// Version 28: presence and custom status
	{
		`ALTER TABLE users ADD COLUMN presence_status TEXT NOT NULL DEFAULT 'online'`,
		`ALTER TABLE users ADD COLUMN status_text TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN status_emoji TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE members ADD COLUMN status_text TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE members ADD COLUMN status_emoji TEXT NOT NULL DEFAULT ''`,
	},
}

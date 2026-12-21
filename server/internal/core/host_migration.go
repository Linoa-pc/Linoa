package core

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/servername"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
)

// MoveInfo describes where a migrated community now lives.
type MoveInfo struct {
	CommunityID string `json:"community_id"`
	Handle      string `json:"handle"`
	Host        string `json:"host"`
}

func acceptanceCore(communityID, fromHost, newHost string, lastSeq uint64, lastEventID string) ([]byte, error) {
	return jcs.Canonicalize(map[string]any{
		"kind":                 "linoa.authority_accept.v1",
		"community_id":         communityID,
		"from_host":            fromHost,
		"new_host":             newHost,
		"last_seq_before":      lastSeq,
		"last_event_id_before": lastEventID,
	})
}

func (s *Service) publicKeyForAcceptance(ctx context.Context, server, keyID string) (ed25519.PublicKey, error) {
	if server == s.serverName {
		if keyID == s.keyID {
			return s.pub, nil
		}
		for _, k := range s.keyHistory {
			if k.KeyID == keyID {
				return signing.PublicKeyFromBase64(k.PublicKey)
			}
		}
		return nil, fmt.Errorf("authority acceptance key %q not found", keyID)
	}
	pub, _, err := s.fed.PublicKeyFor(ctx, server, keyID)
	return pub, err
}

func (s *Service) verifyAcceptSignature(ctx context.Context, newHost, communityID, fromHost string, lastSeq uint64, lastEventID string, sig event.Signature) error {
	if sig.Signer != newHost || sig.KeyID == "" || sig.Value == "" || sig.Alg != signing.AlgEd25519 {
		return fmt.Errorf("%w: invalid accept_signature", ErrInvalid)
	}
	pub, err := s.publicKeyForAcceptance(ctx, newHost, sig.KeyID)
	if err != nil {
		return fmt.Errorf("%w: cannot verify accept_signature: %v", ErrForbidden, err)
	}
	core, err := acceptanceCore(communityID, fromHost, newHost, lastSeq, lastEventID)
	if err != nil {
		return err
	}
	if err := signing.VerifyRaw(pub, core, sig.Value); err != nil {
		return fmt.Errorf("%w: accept_signature verification failed", ErrForbidden)
	}
	return nil
}

// AcceptHostMigration is called on the prospective new host. It validates the
// target localpart is free and returns the new host's signed acceptance.
func (s *Service) AcceptHostMigration(ctx context.Context, caller, communityID string, req federation.MigrationAcceptRequest) (*federation.MigrationAcceptResponse, error) {
	fromHost, err := servername.Normalize(req.FromHost)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid from_host", ErrInvalid)
	}
	if caller != fromHost {
		return nil, fmt.Errorf("%w: from_host must match the calling server", ErrForbidden)
	}
	if fromHost == s.serverName {
		return nil, fmt.Errorf("%w: cannot migrate a community to the same server", ErrInvalid)
	}
	localpart := handle.NormalizeLocalpart(req.NewLocalpart)
	if err := handle.ValidateCommunityLocalpart(localpart); err != nil {
		return nil, fmt.Errorf("%w: invalid or reserved new localpart", ErrInvalid)
	}
	if strings.TrimSpace(req.LastEventIDBefore) == "" {
		return nil, fmt.Errorf("%w: last_event_id_before is required", ErrInvalid)
	}
	if existing, err := s.st.GetCommunity(ctx, communityID); err == nil {
		if existing.AuthorityHost == s.serverName {
			return nil, fmt.Errorf("%w: community already exists on this server", ErrConflict)
		}
		// A cached participant replica is allowed; it will be replaced by the import.
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if _, err := s.st.GetCommunityByLocalpart(ctx, localpart); err == nil {
		return nil, fmt.Errorf("%w: target community handle already exists", ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if _, err := s.st.GetCommunityByLocalpart(ctx, handle.Format(localpart, s.serverName)); err == nil {
		return nil, fmt.Errorf("%w: target community handle already exists", ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	core, err := acceptanceCore(communityID, fromHost, s.serverName, req.LastSeqBefore, req.LastEventIDBefore)
	if err != nil {
		return nil, err
	}
	return &federation.MigrationAcceptResponse{
		AcceptSignature: event.Signature{
			Signer: s.serverName,
			KeyID:  s.keyID,
			Alg:    signing.AlgEd25519,
			Value:  signing.SignRaw(s.priv, core),
		},
	}, nil
}

func (s *Service) buildCommunityExport(ctx context.Context, c *store.Community) (*federation.CommunityExport, error) {
	view, err := s.CommunityDescriptorForPeer(ctx, c.CommunityID)
	if err != nil {
		return nil, err
	}
	events, err := s.st.ListEventsRange(ctx, c.CommunityID, c.HistoryFloorSeq, c.LatestSeq)
	if err != nil {
		return nil, err
	}
	rawEvents := make([]json.RawMessage, 0, len(events))
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			return nil, err
		}
		rawEvents = append(rawEvents, b)
	}
	invites, err := s.st.ListInvites(ctx, c.CommunityID)
	if err != nil {
		return nil, err
	}
	exportInvites := make([]federation.InviteExport, 0, len(invites))
	for _, inv := range invites {
		exportInvites = append(exportInvites, federation.InviteExport{
			InviteID: inv.InviteID, Code: inv.Code, CreatorHandle: inv.CreatorHandle,
			MaxUses: inv.MaxUses, Uses: inv.Uses, ExpiresAt: inv.ExpiresAt, RevokedAt: inv.RevokedAt, CreatedAt: inv.CreatedAt,
		})
	}
	return &federation.CommunityExport{
		Format:          "linoa-community-export/1",
		ExportedAt:      nowStamp(),
		Community:       *coreViewToFederation(view),
		HistoryFloorSeq: c.HistoryFloorSeq,
		LatestSeq:       c.LatestSeq,
		Events:          rawEvents,
		Invites:         exportInvites,
	}, nil
}

func insertImportedEventTx(ctx context.Context, tx *sql.Tx, ev *event.Event) error {
	originSigJSON, err := json.Marshal(ev.OriginSignature)
	if err != nil {
		return err
	}
	var actorSigJSON any
	if ev.ActorSignature != nil {
		b, err := json.Marshal(ev.ActorSignature)
		if err != nil {
			return err
		}
		actorSigJSON = string(b)
	}
	sigsJSON, err := json.Marshal(ev.Signatures)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO events (event_id, community_id, seq, type, actor, origin_server, origin_epoch, origin_seq, channel_id, created_at, payload_json, payload_sha256, origin_signature_json, actor_signature_json, signatures_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.EventID, ev.CommunityID, ev.Seq, ev.Type, ev.Actor, ev.OriginServer, ev.OriginEpoch, ev.OriginSeq,
		nullableStr(ev.ChannelID), ev.CreatedAt, string(ev.Payload), ev.PayloadSHA256, string(originSigJSON), actorSigJSON, string(sigsJSON),
	)
	return err
}

// ImportHostMigration imports a community export on the new host after
// verifying the authority change, acceptance signature, and event log.
func (s *Service) ImportHostMigration(ctx context.Context, caller, communityID string, req federation.MigrationImportRequest) error {
	exp := &req.Export
	if exp.Format != "linoa-community-export/1" {
		return fmt.Errorf("%w: unsupported export format", ErrInvalid)
	}
	oldHost := exp.Community.Authority.Host
	if oldHost == "" {
		return fmt.Errorf("%w: export is missing authority host", ErrInvalid)
	}
	if oldHost != caller {
		return fmt.Errorf("%w: export authority does not match calling server", ErrForbidden)
	}
	if oldHost == s.serverName {
		return fmt.Errorf("%w: cannot import from self", ErrInvalid)
	}
	if exp.Community.CommunityID != communityID {
		return fmt.Errorf("%w: community_id mismatch", ErrInvalid)
	}
	oldLocalpart, descHost, ok := handle.Split(exp.Community.Handle)
	if !ok {
		return fmt.Errorf("%w: malformed exported community handle", ErrInvalid)
	}
	if descHost != oldHost {
		return fmt.Errorf("%w: exported handle host mismatch", ErrInvalid)
	}
	newLocalpart := handle.NormalizeLocalpart(oldLocalpart)
	if err := handle.ValidateCommunityLocalpart(newLocalpart); err != nil {
		return fmt.Errorf("%w: invalid target localpart", ErrInvalid)
	}
	lastSeq := exp.LatestSeq
	commit := req.CommitEvent
	if commit == nil {
		return fmt.Errorf("%w: commit_event is required", ErrInvalid)
	}
	if commit.Type != "community.authority_changed" || commit.CommunityID != communityID || commit.Seq != lastSeq+1 {
		return fmt.Errorf("%w: invalid authority_changed commit event", ErrInvalid)
	}
	if commit.OriginServer != oldHost || commit.Actor != "system@"+oldHost {
		return fmt.Errorf("%w: authority_changed must be signed by the old host system actor", ErrInvalid)
	}
	if err := event.ValidatePayload(commit); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var cp struct {
		NewAuthority      federation.Authority `json:"new_authority"`
		LastSeqBefore     uint64               `json:"last_seq_before"`
		LastEventIDBefore string               `json:"last_event_id_before"`
		AcceptSignature   event.Signature      `json:"accept_signature"`
	}
	if err := json.Unmarshal(commit.Payload, &cp); err != nil {
		return fmt.Errorf("%w: malformed authority_changed payload", ErrInvalid)
	}
	if cp.NewAuthority.Host != s.serverName || cp.NewAuthority.Mode != "host" {
		return fmt.Errorf("%w: authority_changed does not target this server", ErrInvalid)
	}
	if cp.LastSeqBefore != lastSeq || cp.LastEventIDBefore == "" {
		return fmt.Errorf("%w: authority_changed snapshot does not match export", ErrInvalid)
	}
	if err := s.verifyAcceptSignature(ctx, s.serverName, communityID, oldHost, cp.LastSeqBefore, cp.LastEventIDBefore, cp.AcceptSignature); err != nil {
		return err
	}
	if err := s.fed.VerifyEvent(ctx, commit, oldHost); err != nil {
		return fmt.Errorf("%w: %v", ErrForbidden, err)
	}

	// Validate and verify every exported event before touching the database.
	expectedSeq := exp.HistoryFloorSeq + 1
	var events []*event.Event
	var lastExportEvent *event.Event
	seenIDs := map[string]bool{}
	for _, raw := range exp.Events {
		var ev event.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			return fmt.Errorf("%w: malformed exported event", ErrInvalid)
		}
		if ev.CommunityID != communityID {
			return fmt.Errorf("%w: exported event belongs to another community", ErrInvalid)
		}
		if ev.Seq != expectedSeq || ev.Seq > lastSeq {
			return fmt.Errorf("%w: non-contiguous export sequence (got %d, want %d)", ErrInvalid, ev.Seq, expectedSeq)
		}
		if seenIDs[ev.EventID] {
			return fmt.Errorf("%w: duplicate event id in export", ErrInvalid)
		}
		seenIDs[ev.EventID] = true
		if err := s.fed.VerifyEvent(ctx, &ev, oldHost); err != nil {
			return fmt.Errorf("%w: exported event %s verification failed: %v", ErrForbidden, ev.EventID, err)
		}
		events = append(events, &ev)
		lastExportEvent = &ev
		expectedSeq++
	}
	if lastExportEvent == nil || lastExportEvent.Seq != lastSeq {
		return fmt.Errorf("%w: export does not include the full event log through latest_seq", ErrInvalid)
	}
	if lastExportEvent.EventID != cp.LastEventIDBefore {
		return fmt.Errorf("%w: last_event_id_before does not match exported log", ErrInvalid)
	}
	if seenIDs[commit.EventID] {
		return fmt.Errorf("%w: duplicate commit event id", ErrInvalid)
	}

	// Idempotent retry: already imported? A cached remote replica is allowed
	// and is replaced by the imported authoritative copy.
	replaceReplica := false
	if existing, err := s.st.GetCommunity(ctx, communityID); err == nil {
		if existing.AuthorityHost == s.serverName && existing.MigratedFrom == oldHost && existing.LatestSeq >= commit.Seq {
			if _, gerr := s.st.GetEvent(ctx, commit.EventID); gerr == nil {
				return nil
			}
		}
		if existing.AuthorityHost == s.serverName {
			return fmt.Errorf("%w: community already exists on this server", ErrConflict)
		}
		replaceReplica = true
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if _, err := s.st.GetCommunityByLocalpart(ctx, newLocalpart); err == nil {
		return fmt.Errorf("%w: target community handle already exists", ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if _, err := s.st.GetCommunityByLocalpart(ctx, handle.Format(newLocalpart, s.serverName)); err == nil {
		return fmt.Errorf("%w: target community handle already exists", ErrConflict)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}

	desc := exp.Community
	now := nowStamp()
	var iconJSON *string
	if len(desc.Icon) > 0 && strings.TrimSpace(string(desc.Icon)) != "null" {
		v := string(desc.Icon)
		iconJSON = &v
	}
	creator := ""
	for _, ev := range events {
		if ev.Type == "community.created" {
			creator = ev.Actor
			break
		}
	}
	err := s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if replaceReplica {
			if _, err := tx.ExecContext(ctx, `DELETE FROM communities WHERE community_id = ? AND authority_host != ?`, communityID, s.serverName); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO communities (community_id, localpart, authority_host, name, description, icon_json, visibility, join_policy, owner_handle, history_floor_seq, latest_seq, created_at, migrated_from, frozen)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			communityID, newLocalpart, s.serverName, desc.Name, desc.Description, nullableStr(iconJSON),
			desc.Visibility, desc.JoinPolicy, desc.Owner, desc.HistoryFloorSeq, commit.Seq, desc.CreatedAt, oldHost,
		); err != nil {
			return mapStoreErr(err)
		}
		for _, r := range desc.Roles {
			perms, _ := json.Marshal(nonNilStrings(r.Permissions))
			isEveryone := 0
			if r.RoleID == desc.EveryoneRoleID {
				isEveryone = 1
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO roles (role_id, community_id, name, color, position, permissions_json, mentionable, is_everyone, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.RoleID, communityID, r.Name, nullableStr(r.Color), r.Position, string(perms), boolInt(r.Mentionable), isEveryone, desc.CreatedAt,
			); err != nil {
				return err
			}
		}
		for _, ch := range desc.Channels {
			allowed, _ := json.Marshal(nonNilStrings(ch.AllowedRoles))
			overrides := make([]store.ChannelOverride, 0, len(ch.Overrides))
			for _, o := range ch.Overrides {
				overrides = append(overrides, store.ChannelOverride{RoleID: o.RoleID, Allow: nonNilStrings(o.Allow), Deny: nonNilStrings(o.Deny)})
			}
			overridesJSON, _ := json.Marshal(overrides)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO channels (channel_id, community_id, name, topic, category, position, visibility, allowed_roles_json, overrides_json, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ch.ChannelID, communityID, ch.Name, nullableStr(ch.Topic), nullableStr(ch.Category), ch.Position, ch.Visibility, string(allowed), string(overridesJSON), desc.CreatedAt,
			); err != nil {
				return err
			}
		}
		for _, inv := range exp.Invites {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO invites (invite_id, community_id, code, creator_handle, max_uses, uses, expires_at, revoked_at, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				inv.InviteID, communityID, inv.Code, inv.CreatorHandle, nullablePtrInt(inv.MaxUses), inv.Uses,
				nullablePtrStr(inv.ExpiresAt), nullablePtrStr(inv.RevokedAt), inv.CreatedAt,
			); err != nil {
				return err
			}
		}
		// The creator has no member.joined event in the log; seed creator and
		// current owner before replaying membership events (which may later
		// remove or update them).
		var creatorJoinedAt string
		if creator != "" {
			creatorJoinedAt = desc.CreatedAt
			for _, ev := range events {
				if ev.Type == "community.created" {
					creatorJoinedAt = ev.CreatedAt
					break
				}
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO members (community_id, user_handle, user_id, display_name, avatar_json, roles_json, joined_at, timed_out_until)
				 VALUES (?, ?, '', ?, NULL, '[]', ?, NULL)`,
				communityID, creator, localFallbackDisplayName(creator), creatorJoinedAt,
			); err != nil {
				return err
			}
		}
		if desc.Owner != "" {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO members (community_id, user_handle, user_id, display_name, avatar_json, roles_json, joined_at, timed_out_until)
				 VALUES (?, ?, '', ?, NULL, '[]', ?, NULL)`,
				communityID, desc.Owner, localFallbackDisplayName(desc.Owner), desc.CreatedAt,
			); err != nil {
				return err
			}
		}
		for _, ev := range events {
			if err := insertImportedEventTx(ctx, tx, ev); err != nil {
				return err
			}
			switch ev.Type {
			case "member.joined", "member.left", "member.kicked", "member.banned", "member.unbanned",
				"member.roles_updated", "member.timed_out", "member.profile_updated",
				"message.created", "message.deleted":
				if err := s.applyReplicaStateTx(ctx, tx, ev); err != nil {
					return err
				}
			}
		}
		// Preserve local user IDs for members whose home server is this host.
		mrows, err := tx.QueryContext(ctx, `SELECT user_handle FROM members WHERE community_id = ?`, communityID)
		if err != nil {
			return err
		}
		var localHandles []string
		suffix := "@" + s.serverName
		for mrows.Next() {
			var h string
			if err := mrows.Scan(&h); err != nil {
				mrows.Close()
				return err
			}
			if strings.HasSuffix(strings.ToLower(h), strings.ToLower(suffix)) {
				localHandles = append(localHandles, h)
			}
		}
		if err := mrows.Err(); err != nil {
			mrows.Close()
			return err
		}
		mrows.Close()
		for _, h := range localHandles {
			lp, _, _ := handle.Split(h)
			var uid string
			if err := tx.QueryRowContext(ctx, `SELECT user_id FROM users WHERE localpart = ? AND deleted_at IS NULL`, handle.NormalizeLocalpart(lp)).Scan(&uid); err == nil {
				if _, err := tx.ExecContext(ctx, `UPDATE members SET user_id = ? WHERE community_id = ? AND user_handle = ?`, uid, communityID, h); err != nil {
					return err
				}
			}
		}
		if err := insertImportedEventTx(ctx, tx, commit); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO community_migrations (`+communityMigrationColumnsSQL+`)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 'imported', '', ?, ?)
			 ON CONFLICT(community_id) DO UPDATE SET
			   from_host = excluded.from_host, new_host = excluded.new_host,
			   old_handle = excluded.old_handle, old_localpart = excluded.old_localpart,
			   new_handle = excluded.new_handle, new_localpart = excluded.new_localpart,
			   last_seq_before = excluded.last_seq_before, last_event_id_before = excluded.last_event_id_before,
			   accept_signature_json = excluded.accept_signature_json, commit_event_id = excluded.commit_event_id,
			   status = excluded.status, last_error = excluded.last_error, created_at = excluded.created_at, completed_at = excluded.completed_at`,
			communityID, oldHost, s.serverName, desc.Handle, oldLocalpart, handle.Format(newLocalpart, s.serverName), newLocalpart,
			lastSeq, cp.LastEventIDBefore, mustJSON(cp.AcceptSignature), commit.EventID, now, now,
		)
		return err
	})
	if err != nil {
		return err
	}
	s.publishEvent(communityID, commit)
	return nil
}

const communityMigrationColumnsSQL = `community_id, from_host, new_host, old_handle, old_localpart, new_handle, new_localpart, last_seq_before, last_event_id_before, accept_signature_json, commit_event_id, export_json, status, last_error, created_at, completed_at`

func nullablePtrInt(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullablePtrStr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func localFallbackDisplayName(handleStr string) string {
	lp, _, ok := handle.Split(handleStr)
	if ok && lp != "" {
		return lp
	}
	return handleStr
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// MigrateCommunity orchestrates an operator-initiated authority transfer from
// this server to newHost, following the spec's freeze → accept → export →
// commit → cut-over → import sequence.
func (s *Service) MigrateCommunity(ctx context.Context, actor *store.User, communityID, newHostRaw, newLocalpartRaw string) (*store.CommunityMigration, *event.Event, error) {
	if actor == nil || !actor.IsAdmin {
		return nil, nil, fmt.Errorf("%w: server administrator required", ErrForbidden)
	}
	newHost, err := servername.Normalize(newHostRaw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid new_host", ErrInvalid)
	}
	if newHost == s.serverName {
		return nil, nil, fmt.Errorf("%w: target host is this server", ErrInvalid)
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, nil, fmt.Errorf("%w: community is not hosted on this server", ErrForbidden)
	}
	if c.Frozen {
		return nil, nil, ErrFrozen
	}
	newLocalpart := handle.NormalizeLocalpart(newLocalpartRaw)
	if newLocalpart == "" {
		newLocalpart = c.Localpart
	}
	if err := handle.ValidateCommunityLocalpart(newLocalpart); err != nil {
		return nil, nil, fmt.Errorf("%w: invalid target localpart", ErrInvalid)
	}
	now := nowStamp()
	var lastSeq uint64
	var lastEventID string
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT latest_seq FROM communities WHERE community_id = ?`, communityID).Scan(&lastSeq); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT event_id FROM events WHERE community_id = ? ORDER BY seq DESC LIMIT 1`, communityID).Scan(&lastEventID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: community has no events", ErrInvalid)
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE communities SET frozen = 1 WHERE community_id = ?`, communityID); err != nil {
			return err
		}
		oldHandle := handle.Format(c.Localpart, s.serverName)
		newHandle := handle.Format(newLocalpart, newHost)
		_, err := tx.ExecContext(ctx,
			`INSERT INTO community_migrations (`+communityMigrationColumnsSQL+`)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', '', 'frozen', '', ?, NULL)
			 ON CONFLICT(community_id) DO UPDATE SET
			   from_host = excluded.from_host, new_host = excluded.new_host,
			   old_handle = excluded.old_handle, old_localpart = excluded.old_localpart,
			   new_handle = excluded.new_handle, new_localpart = excluded.new_localpart,
			   last_seq_before = excluded.last_seq_before, last_event_id_before = excluded.last_event_id_before,
			   accept_signature_json = '', commit_event_id = '', export_json = '',
			   status = 'frozen', last_error = '', created_at = excluded.created_at, completed_at = NULL`,
			communityID, s.serverName, newHost, oldHandle, c.Localpart, newHandle, newLocalpart, lastSeq, lastEventID, now,
		)
		return err
	})
	if err != nil {
		return nil, nil, err
	}

	accept, err := s.fed.AcceptMigration(ctx, newHost, communityID, federation.MigrationAcceptRequest{
		FromHost: s.serverName, NewLocalpart: newLocalpart, LastSeqBefore: lastSeq, LastEventIDBefore: lastEventID,
	})
	if err != nil {
		_, _ = s.st.DB().ExecContext(ctx, `UPDATE communities SET frozen = 0 WHERE community_id = ?`, communityID)
		_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "failed", "", err.Error(), nil)
		return nil, nil, fmt.Errorf("migration acceptance failed: %w", mapFederationError(err))
	}
	if err := s.verifyAcceptSignature(ctx, newHost, communityID, s.serverName, lastSeq, lastEventID, accept.AcceptSignature); err != nil {
		_, _ = s.st.DB().ExecContext(ctx, `UPDATE communities SET frozen = 0 WHERE community_id = ?`, communityID)
		_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "failed", "", err.Error(), nil)
		return nil, nil, err
	}
	export, err := s.buildCommunityExport(ctx, c)
	if err != nil {
		_, _ = s.st.DB().ExecContext(ctx, `UPDATE communities SET frozen = 0 WHERE community_id = ?`, communityID)
		_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "failed", "", err.Error(), nil)
		return nil, nil, err
	}
	acceptJSON := mustJSON(accept.AcceptSignature)
	exportJSON := mustJSON(export)
	if err := s.st.UpdateCommunityMigrationExport(ctx, communityID, acceptJSON, exportJSON, "accepted"); err != nil {
		_, _ = s.st.DB().ExecContext(ctx, `UPDATE communities SET frozen = 0 WHERE community_id = ?`, communityID)
		return nil, nil, err
	}

	var commitEv *event.Event
	newHandleFull := handle.Format(newLocalpart, newHost)
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var curSeq uint64
		var curLastEvent string
		var frozen int
		var authHost string
		if err := tx.QueryRowContext(ctx, `SELECT latest_seq, COALESCE(authority_host,''), frozen FROM communities WHERE community_id = ?`, communityID).Scan(&curSeq, &authHost, &frozen); err != nil {
			return err
		}
		if frozen == 0 || authHost != s.serverName {
			return ErrFrozen
		}
		if curSeq != lastSeq {
			return fmt.Errorf("%w: community changed while frozen", ErrConflict)
		}
		if err := tx.QueryRowContext(ctx, `SELECT event_id FROM events WHERE community_id = ? ORDER BY seq DESC LIMIT 1`, communityID).Scan(&curLastEvent); err != nil {
			return err
		}
		if curLastEvent != lastEventID {
			return fmt.Errorf("%w: community event log changed while frozen", ErrConflict)
		}
		payload := map[string]any{
			"new_authority":        federation.Authority{Mode: "host", Host: newHost, Replicas: []string{}},
			"last_seq_before":      lastSeq,
			"last_event_id_before": lastEventID,
			"accept_signature":     accept.AcceptSignature,
		}
		var aerr error
		commitEv, aerr = s.appendEventAllowFrozenTx(ctx, tx, communityID, "community.authority_changed", "system@"+s.serverName, nil, payload, nowStamp())
		if aerr != nil {
			return aerr
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE communities SET authority_host = ?, localpart = ?, migrated_from = ?, frozen = 0 WHERE community_id = ?`,
			newHost, newHandleFull, s.serverName, communityID,
		); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE community_migrations SET accept_signature_json = ?, commit_event_id = ?, export_json = ?, status = 'committed' WHERE community_id = ?`,
			acceptJSON, commitEv.EventID, exportJSON, communityID,
		)
		return err
	})
	if err != nil {
		_, _ = s.st.DB().ExecContext(ctx, `UPDATE communities SET frozen = 0 WHERE community_id = ?`, communityID)
		_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "failed", "", err.Error(), nil)
		return nil, nil, err
	}
	s.publishEvent(communityID, commitEv)

	importErr := s.fed.ImportMigration(ctx, newHost, communityID, federation.MigrationImportRequest{
		Export: *export, CommitEvent: commitEv,
	})
	completed := nowStamp()
	if importErr != nil {
		_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "committed", commitEv.EventID, importErr.Error(), nil)
		m, _ := s.st.GetCommunityMigration(ctx, communityID)
		return m, commitEv, fmt.Errorf("authority changed but import on %s failed (retry with migration/retry): %w", newHost, mapFederationError(importErr))
	}
	_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "imported", commitEv.EventID, "", &completed)
	m, _ := s.st.GetCommunityMigration(ctx, communityID)
	return m, commitEv, nil
}

// RetryCommunityMigration retries the import step for a committed migration.
func (s *Service) RetryCommunityMigration(ctx context.Context, actor *store.User, communityID string) (*store.CommunityMigration, error) {
	if actor == nil || !actor.IsAdmin {
		return nil, fmt.Errorf("%w: server administrator required", ErrForbidden)
	}
	m, err := s.st.GetCommunityMigration(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if m.FromHost != s.serverName || m.Status == "imported" {
		return nil, fmt.Errorf("%w: no pending migration to retry", ErrConflict)
	}
	if m.CommitEventID == "" || m.ExportJSON == "" {
		return nil, fmt.Errorf("%w: migration has not reached commit", ErrConflict)
	}
	var export federation.CommunityExport
	if err := json.Unmarshal([]byte(m.ExportJSON), &export); err != nil {
		return nil, err
	}
	commitEv, err := s.st.GetEvent(ctx, m.CommitEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if err := s.fed.ImportMigration(ctx, m.NewHost, communityID, federation.MigrationImportRequest{Export: export, CommitEvent: commitEv}); err != nil {
		_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "committed", m.CommitEventID, err.Error(), nil)
		return nil, fmt.Errorf("import retry failed: %w", mapFederationError(err))
	}
	completed := nowStamp()
	_ = s.st.UpdateCommunityMigrationStatus(ctx, communityID, "imported", m.CommitEventID, "", &completed)
	return s.st.GetCommunityMigration(ctx, communityID)
}

// MovedCommunityByID returns redirect info when this server was the old host of
// a committed migration. New hosts do not redirect.
func (s *Service) MovedCommunityByID(ctx context.Context, communityID string) *MoveInfo {
	m, err := s.st.GetCommunityMigration(ctx, communityID)
	if err != nil {
		return nil
	}
	if m.FromHost != s.serverName || (m.Status != "committed" && m.Status != "imported") {
		return nil
	}
	return &MoveInfo{CommunityID: m.CommunityID, Handle: m.NewHandle, Host: m.NewHost}
}

// MovedCommunityByLocalpart resolves a moved community by its old localpart.
func (s *Service) MovedCommunityByLocalpart(ctx context.Context, localpart string) *MoveInfo {
	m, err := s.st.GetCommittedMigrationByOldHandle(ctx, s.serverName, handle.NormalizeLocalpart(localpart))
	if err != nil {
		return nil
	}
	return &MoveInfo{CommunityID: m.CommunityID, Handle: m.NewHandle, Host: m.NewHost}
}

func (s *Service) verifyAuthorityChangedEvent(ctx context.Context, ev *event.Event, oldHost string) error {
	if ev.Type != "community.authority_changed" {
		return nil
	}
	if err := event.ValidatePayload(ev); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var p struct {
		NewAuthority      federation.Authority `json:"new_authority"`
		LastSeqBefore     uint64               `json:"last_seq_before"`
		LastEventIDBefore string               `json:"last_event_id_before"`
		AcceptSignature   event.Signature      `json:"accept_signature"`
	}
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return fmt.Errorf("%w: malformed authority_changed payload", ErrInvalid)
	}
	newHost, err := servername.Normalize(p.NewAuthority.Host)
	if err != nil || newHost == "" || newHost == oldHost || p.NewAuthority.Mode != "host" {
		return fmt.Errorf("%w: invalid new authority", ErrInvalid)
	}
	if p.LastSeqBefore+1 != ev.Seq || p.LastEventIDBefore == "" {
		return fmt.Errorf("%w: invalid authority_changed sequence snapshot", ErrInvalid)
	}
	if err := s.verifyAcceptSignature(ctx, newHost, ev.CommunityID, oldHost, p.LastSeqBefore, p.LastEventIDBefore, p.AcceptSignature); err != nil {
		return err
	}
	desc, err := s.fed.GetCommunity(ctx, newHost, ev.CommunityID)
	if err != nil {
		return fmt.Errorf("%w: new host descriptor unavailable: %v", ErrHostUnavailable, err)
	}
	if desc.CommunityID != ev.CommunityID || desc.Authority.Host != newHost || desc.LatestSeq < ev.Seq {
		return fmt.Errorf("%w: new host does not serve the migrated community at the expected sequence", ErrInvalid)
	}
	return nil
}
